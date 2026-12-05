package pool

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nduwork/pengupool-ai/internal/harness"
	"github.com/nduwork/pengupool-ai/internal/protocol"
	"github.com/nduwork/pengupool-ai/internal/store"
)

// oldClone makes a per-helper clone the way 0.12.1 and before installed one: <store>/skills/<group>/<name>,
// a full clone of the catalog repository, registered at its agents/<name> folder.
func oldClone(t *testing.T, c *testCatalog, name string) (clone string, sk protocol.Skill) {
	t.Helper()
	clone = filepath.Join(c.p.st.Dir(), "skills", "code", name)
	if out, err := exec.Command("git", "clone", "-q", c.url, clone).CombinedOutput(); err != nil {
		t.Fatalf("clone: %s", out)
	}
	sk = protocol.Skill{ID: "sk-" + name, Name: name, Path: filepath.Join(clone, "agents", name), Source: "git", Key: normRemote(c.url) + "/agents/" + name}
	_ = c.p.st.Update(func(s *store.State) error { s.Domain.Skills = append(s.Domain.Skills, sk); return nil })
	return clone, sk
}

// The move off per-helper clones: the helper points at its folder of the repository's shared clone on main;
// what a helper wrote in its old clone (an untracked folder, an ignored file) moves, never deleted, to the
// folder of the last session that worked there; that session works in its own folder from now on, its
// Claude transcript copied (the original kept) so it resumes; and the old clone, emptied, is removed.
func TestMigrateOffPerHelperClones(t *testing.T) {
	c := newTestCatalog(t)
	c.publish(map[string]string{"agents/x": ""})
	clone, sk := oldClone(t, c, "x")
	os.MkdirAll(filepath.Join(clone, "tmp-backup"), 0o755)
	os.WriteFile(filepath.Join(clone, "tmp-backup", "notes.md"), []byte("the helper's\n"), 0o644)
	os.WriteFile(filepath.Join(clone, ".git", "info", "exclude"), []byte("*.log\n"), 0o644)
	os.WriteFile(filepath.Join(clone, "run.log"), []byte("ignored, still the helper's\n"), 0o644)
	os.WriteFile(filepath.Join(clone, "agents", "x", "draft.md"), []byte("written from its folder\n"), 0o644)
	home, _ := os.UserHomeDir() // a throwaway home (TestMain)
	transcript := filepath.Join(harness.ClaudeProjectDir(home, clone), "conv-1.jsonl")
	os.MkdirAll(filepath.Dir(transcript), 0o700)
	os.WriteFile(transcript, []byte("{}\n"), 0o600)
	_ = c.p.st.Update(func(s *store.State) error {
		s.Sessions = append(s.Sessions,
			store.Session{ID: "older0000001", Name: "x-old", Harness: "claude", State: "exited", SkillID: sk.ID, Cwd: clone, StartedAt: time.Now().Add(-2 * time.Hour)},
			store.Session{ID: "latest000001", Name: "x", Harness: "claude", State: "exited", SkillID: sk.ID, Cwd: clone, ConvID: "conv-1", StartedAt: time.Now().Add(-time.Hour)})
		return nil
	})

	x := c.sync("x")
	shared, _ := c.p.repoCloneDir(c.url)
	if x.ID != sk.ID || x.Path != filepath.Join(shared, "agents", "x") {
		t.Fatalf("the helper after the migration: %+v", x)
	}
	if b, _ := c.p.gitIn(context.Background(), shared, "branch", "--show-current"); b != "main" {
		t.Fatalf("the shared clone is on %q", b)
	}
	dest := c.p.helperCwd("latest000001")
	for _, f := range []string{"tmp-backup/notes.md", "run.log", "draft.md"} { // draft.md: where the helper worked, agents/x/, is its folder now
		if _, err := os.Stat(filepath.Join(dest, f)); err != nil {
			t.Fatalf("%s was not moved to %s: %v", f, dest, err)
		}
	}
	if _, err := os.Stat(clone); !os.IsNotExist(err) {
		t.Fatalf("the emptied old clone stayed: %v (notices %v)", err, c.p.hubNotes.Load())
	}
	for _, id := range []string{"older0000001", "latest000001"} {
		if s, _ := c.p.session(id); s.Cwd != c.p.helperCwd(id) {
			t.Fatalf("%s still works in %s", id, s.Cwd)
		}
	}
	if _, err := os.Stat(filepath.Join(harness.ClaudeProjectDir(home, dest), "conv-1.jsonl")); err != nil {
		t.Fatalf("the transcript was not copied: %v", err)
	}
	if _, err := os.Stat(transcript); err != nil {
		t.Fatalf("the original transcript went: %v", err)
	}
}

// An old clone holding something that cannot be moved (a change to a file Git tracks) stays, and the Helper
// hub names it; the helper still moves to the shared clone and nothing is deleted.
func TestMigrationKeepsAnOldCloneItCannotEmpty(t *testing.T) {
	c := newTestCatalog(t)
	c.publish(map[string]string{"agents/x": ""})
	clone, sk := oldClone(t, c, "x")
	os.WriteFile(filepath.Join(clone, "agents", "x", "AGENTS.md"), []byte("# edited\n"), 0o644)
	x := c.sync("x")
	if !c.p.inRepoClones(x.Path) || x.ID != sk.ID {
		t.Fatalf("the helper did not move: %+v", x)
	}
	if b, err := os.ReadFile(filepath.Join(clone, "agents", "x", "AGENTS.md")); err != nil || string(b) != "# edited\n" {
		t.Fatalf("the edited file: %q %v", b, err)
	}
	// The note lasts as long as the clone: at every sync, and after a restart (read from disk, not remembered).
	for i := range 2 {
		if i == 1 {
			c.p.hubNotes.Store(nil) // as a restart finds it
			c.sync("x")
		}
		v, _ := c.p.marketplaceList(context.Background(), struct{}{})
		if n := v.(marketView).Notices; len(n) != 1 || !strings.Contains(n[0], "PenguPool kept ") || !strings.Contains(n[0], filepath.Join("skills", "code", "x")+": it can't move agents/x/AGENTS.md. Move or delete it yourself, then Refresh.") {
			t.Fatalf("sync %d: notices %v", i+1, n)
		}
	}
	if n := c.p.dropOrphans(context.Background()); len(n) != 1 { // the startup scan names it too
		t.Fatalf("the startup scan: %v", n)
	}
}

// A repository with no main branch is refused at install: PenguPool installs helpers from main only.
func TestAHelperRepositoryNeedsMain(t *testing.T) {
	src := t.TempDir()
	gitIn(t, src, "init", "-q", "-b", "trunk")
	gitIn(t, src, "commit", "-q", "--allow-empty", "-m", "x")
	t.Setenv("GIT_CONFIG_COUNT", "1") // before the pool: it keeps the environment it started with
	t.Setenv("GIT_CONFIG_KEY_0", "url."+src+".insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", "https://example.test/o/trunk.git")
	p, _, _ := madeTestPool(t)
	_, err := p.ensureRepoClone(context.Background(), "https://example.test/o/trunk.git")
	if err == nil || !strings.Contains(err.Error(), "has no main branch") {
		t.Fatalf("installed from a repository without main: %v", err)
	}
	if _, err := os.Stat(func() string { d, _ := p.repoCloneDir("https://example.test/o/trunk.git"); return d }()); !os.IsNotExist(err) {
		t.Fatalf("the refused clone stayed: %v", err)
	}
}

// Nothing a helper session leaves outlives its use: its folder 7 days after it stopped (never while it
// runs), a folder no session names, a folder of migrated files 7 days after the migration, and the system
// temp scratch of a session this store no longer has (only in this store's own folders there).
func TestHelperTempIsCleanedUp(t *testing.T) {
	p, _, _ := madeTestPool(t)
	now := time.Now()
	old, recent := now.Add(-8*24*time.Hour), now.Add(-24*time.Hour)
	_ = p.st.Update(func(s *store.State) error {
		s.Sessions = append(s.Sessions,
			store.Session{ID: "running00001", State: "running", SkillID: "sk", EndedAt: old},
			store.Session{ID: "stoppedold01", State: "exited", SkillID: "sk", EndedAt: old},
			store.Session{ID: "stoppednew01", State: "exited", SkillID: "sk", EndedAt: recent},
			store.Session{ID: "teamkept0001", State: "exited", TeamID: "team-live"})
		s.Domain.Teams = append(s.Domain.Teams, protocol.Team{ID: "team-live", Name: "t", State: "active"})
		return nil
	})
	mk := func(dir string, mod time.Time) string {
		os.MkdirAll(dir, 0o700)
		os.WriteFile(filepath.Join(dir, "f"), []byte("x"), 0o600)
		os.Chtimes(dir, mod, mod)
		return dir
	}
	tmp := p.helperTempDir()
	gone := map[string]bool{
		mk(filepath.Join(tmp, "running00001"), old):                        false,
		mk(filepath.Join(tmp, "stoppedold01"), old):                        true,
		mk(filepath.Join(tmp, "stoppednew01"), old):                        false,
		mk(filepath.Join(tmp, "orphanold001"), old):                        true,
		mk(filepath.Join(tmp, "orphannew001"), now):                        false,
		mk(filepath.Join(tmp, "migrated-x"), old):                          true,
		mk(filepath.Join(tmp, "migrated-y"), recent):                       false,
		mk(sessionTemp(p.helperScratchKey("", "sk"), "removed00001"), now): true,
		mk(sessionTemp(p.helperScratchKey("", "sk"), "running00001"), now): false,
		mk(sessionTemp("team-live", "removed00002"), now):                  true,
		mk(sessionTemp("team-live", "teamkept0001"), now):                  false,
		mk(sessionTemp("team-of-another-store", "x"), now):                 false,
	}
	p.cleanHelperTemp(now)
	for dir, want := range gone {
		if _, err := os.Stat(dir); os.IsNotExist(err) != want {
			t.Errorf("%s: removed %v, want %v", dir, os.IsNotExist(err), want)
		}
	}
	// A deleted team's scratch goes with it, except a session this store still has.
	mk(sessionTemp("team-gone", "teamkept0001"), now)
	mk(sessionTemp("team-gone", "removed00003"), now)
	p.removeTeamScratch("team-gone")
	if _, err := os.Stat(sessionTemp("team-gone", "removed00003")); !os.IsNotExist(err) {
		t.Errorf("a deleted team's scratch stayed: %v", err)
	}
	if _, err := os.Stat(sessionTemp("team-gone", "teamkept0001")); err != nil {
		t.Errorf("a remaining session's scratch went: %v", err)
	}
}

// No one writes in a helper clone: a write anywhere under helper-repos is refused, tracked file or new one,
// while the helper's own folder takes its files.
func TestNoWritesInHelperClones(t *testing.T) {
	p, _, _ := madeTestPool(t)
	clone := filepath.Join(p.repoClonesDir(), "o", "hub")
	os.MkdirAll(filepath.Join(clone, "agents", "x"), 0o755)
	_ = p.st.Update(func(s *store.State) error {
		s.Domain.Skills = append(s.Domain.Skills, protocol.Skill{ID: "skx", Name: "x", Path: filepath.Join(clone, "agents", "x"), Source: "git"})
		s.Sessions = append(s.Sessions, store.Session{ID: "helper000001", Name: "x", Harness: "claude", State: "running", SkillID: "skx", Cwd: p.helperCwd("helper000001")})
		return nil
	})
	for f, whose := range map[string]string{ // its own folder named by its name; another helper's by no one's
		filepath.Join(clone, "agents", "x", "new.md"):   "x's installed skill files are",
		filepath.Join(clone, "agents", "y", "SKILL.md"): "PenguPool: helper clones are",
	} {
		if out := preTool(t, p, "helper000001", "Write", map[string]any{"file_path": f, "content": "x"}); !strings.Contains(out, `"deny"`) || !strings.Contains(out, whose+" read-only") {
			t.Fatalf("a write to %s: %s", f, out)
		}
	}
	if out := preTool(t, p, "helper000001", "Write", map[string]any{"file_path": filepath.Join(p.helperCwd("helper000001"), "notes.md"), "content": "x"}); strings.Contains(out, `"deny"`) {
		t.Fatalf("a write to the helper's own folder: %s", out)
	}
}

// A Codex helper's skills load from its first turn: Codex reads <cwd>/.agents/skills, which links to the
// helper's skills/ folder; an entry already there is left alone.
func TestACodexHelperLoadsItsSkills(t *testing.T) {
	p, _, _ := madeTestPool(t)
	skill := filepath.Join(p.repoClonesDir(), "o", "hub", "agents", "x")
	os.MkdirAll(filepath.Join(skill, "skills", "s"), 0o755)
	cwd, _ := p.ensureHelperCwd("codexhelper1")
	p.linkCodexSkills(cwd, skill)
	if to, err := os.Readlink(filepath.Join(cwd, ".agents", "skills")); err != nil || to != filepath.Join(skill, "skills") {
		t.Fatalf("link %q %v", to, err)
	}
	other, _ := p.ensureHelperCwd("codexhelper2")
	os.MkdirAll(filepath.Join(other, ".agents", "skills"), 0o700)
	p.linkCodexSkills(other, skill)
	if fi, _ := os.Lstat(filepath.Join(other, ".agents", "skills")); fi == nil || fi.Mode()&os.ModeSymlink != 0 {
		t.Fatal("an existing .agents/skills was replaced")
	}
	// Never inside the skill's clone: neither its own folder nor elsewhere in the clone.
	clone := filepath.Join(p.repoClonesDir(), "o", "hub")
	for _, in := range []string{skill, clone, filepath.Join(clone, "agents")} {
		p.linkCodexSkills(in, skill)
		if _, err := os.Lstat(filepath.Join(in, ".agents")); !os.IsNotExist(err) {
			t.Fatalf("linked inside the skill's clone at %s: %v", in, err)
		}
	}
	// A link to where the skill used to be (a sync moved its clone) is replaced with the current one.
	moved := filepath.Join(p.repoClonesDir(), "o", "hub2", "agents", "x")
	os.MkdirAll(filepath.Join(moved, "skills"), 0o755)
	p.linkCodexSkills(cwd, moved)
	if to, err := os.Readlink(filepath.Join(cwd, ".agents", "skills")); err != nil || to != filepath.Join(moved, "skills") {
		t.Fatalf("a stale link stayed: %q %v", to, err)
	}
}

// A helper shows no branch: it reads its skills from main.
func TestAHelperShowsNoBranch(t *testing.T) {
	if b := (store.Session{SkillID: "sk", Branch: "main"}).View().Branch; b != "" {
		t.Fatalf("helper branch %q", b)
	}
	if b := (store.Session{Branch: "feature"}).View().Branch; b != "feature" {
		t.Fatalf("builder branch %q", b)
	}
}

// Greptile on Ribo #54 (#1): files the migration moves into the folder of a session that ended long ago
// get the full helperTempKeep from the migration, not from when that session ended.
func TestMigratedFilesOutliveAnOldSession(t *testing.T) {
	c := newTestCatalog(t)
	c.publish(map[string]string{"agents/x": ""})
	clone, sk := oldClone(t, c, "x")
	os.MkdirAll(filepath.Join(clone, "tmp-backup"), 0o755)
	os.WriteFile(filepath.Join(clone, "tmp-backup", "notes.md"), []byte("the helper's\n"), 0o644)
	ended := time.Now().Add(-30 * 24 * time.Hour)
	_ = c.p.st.Update(func(s *store.State) error {
		s.Sessions = append(s.Sessions, store.Session{ID: "ended0000001", Name: "x", Harness: "claude", State: "exited", SkillID: sk.ID, Cwd: clone, StartedAt: ended, EndedAt: ended})
		return nil
	})
	c.sync("x")
	notes := filepath.Join(c.p.helperCwd("ended0000001"), "tmp-backup", "notes.md")
	c.p.cleanHelperTemp(time.Now())
	if _, err := os.Stat(notes); err != nil {
		t.Fatalf("the moved files went at the first clean-up: %v", err)
	}
	c.p.cleanHelperTemp(time.Now().Add(helperTempKeep + time.Hour))
	if _, err := os.Stat(notes); !os.IsNotExist(err) {
		t.Fatalf("the moved files outlived helperTempKeep: %v", err)
	}
}

// Greptile on Ribo #54 (#2): when the catalog moves a helper's folder, a running Codex helper's
// .agents/skills link follows to the new folder.
func TestACatalogMoveRelinksARunningCodexHelper(t *testing.T) {
	c := newTestCatalog(t)
	c.publish(map[string]string{"agents/x": ""})
	x := c.sync("x")
	cwd, _ := c.p.ensureHelperCwd("codex0000001")
	_ = c.p.st.Update(func(s *store.State) error {
		s.Sessions = append(s.Sessions, store.Session{ID: "codex0000001", Name: "x", Harness: harness.Codex, State: "running", SkillID: x.ID, Cwd: cwd})
		return nil
	})
	c.p.linkCodexSkills(cwd, x.Path)
	c.publish(map[string]string{"agents/code/x": "code"})
	moved := c.sync("x")
	if got, _ := os.Readlink(filepath.Join(cwd, ".agents", "skills")); got != filepath.Join(moved.Path, "skills") {
		t.Fatalf("the link points at %q, the helper is at %s", got, moved.Path)
	}
}

// Greptile on Ribo #54 (#3): two installs of one repository at once share one clone; neither removes
// the other's.
func TestConcurrentInstallsShareOneClone(t *testing.T) {
	c := newTestCatalog(t)
	c.publish(map[string]string{"agents/x": ""})
	errs := make(chan error, 4)
	for range 4 {
		go func() { _, err := c.p.ensureRepoClone(context.Background(), c.url); errs <- err }()
	}
	for range 4 {
		if err := <-errs; err != nil {
			t.Fatalf("an install failed: %v", err)
		}
	}
	dir, _ := c.p.repoCloneDir(c.url)
	if _, err := os.Stat(filepath.Join(dir, "agents", "x", "AGENTS.md")); err != nil {
		t.Fatalf("the shared clone: %v", err)
	}
}

// Greptile on Ribo #54 (#4): a session whose conversation could not be copied keeps its folder, the
// Helper hub says so, and the next sync tries again.
func TestAFailedTranscriptCopyIsRetried(t *testing.T) {
	c := newTestCatalog(t)
	c.publish(map[string]string{"agents/x": ""})
	clone, sk := oldClone(t, c, "x")
	home, _ := os.UserHomeDir() // a throwaway home (TestMain)
	transcript := filepath.Join(harness.ClaudeProjectDir(home, clone), "conv-2.jsonl")
	os.MkdirAll(filepath.Dir(transcript), 0o700)
	os.WriteFile(transcript, []byte("{}\n"), 0o600)
	_ = c.p.st.Update(func(s *store.State) error {
		s.Sessions = append(s.Sessions, store.Session{ID: "retry0000001", Name: "x", Harness: "claude", State: "exited", SkillID: sk.ID, Cwd: clone, ConvID: "conv-2", StartedAt: time.Now()})
		return nil
	})
	blocker := harness.ClaudeProjectDir(home, c.p.helperCwd("retry0000001"))
	os.MkdirAll(filepath.Dir(blocker), 0o700)
	os.WriteFile(blocker, nil, 0o600) // a file where the project folder goes: the copy fails
	os.MkdirAll(filepath.Join(clone, "tmp-backup"), 0o700)
	os.WriteFile(filepath.Join(clone, "tmp-backup", "notes.md"), []byte("mine\n"), 0o600) // what the helper wrote
	os.WriteFile(filepath.Join(sk.Path, "draft.md"), []byte("draft\n"), 0o600)            // in its own folder
	c.sync("x")
	if s, _ := c.p.session("retry0000001"); s.Cwd != clone {
		t.Fatalf("moved without its conversation: %s", s.Cwd)
	}
	// m2: the files stay with the session that can't move, where a resume finds them.
	if _, err := os.Stat(filepath.Join(clone, "tmp-backup", "notes.md")); err != nil {
		t.Fatalf("the helper's files left the session that could not move: %v", err)
	}
	if _, err := os.Stat(clone); err != nil { // its folder, for a resume until the move succeeds
		t.Fatalf("the old clone went while a session still works from it: %v", err)
	}
	if n := c.p.hubNotes.Load(); n == nil || !slices.Contains(*n, "PenguPool did not move x to its own folder: it can't copy its conversation file. It tries again at the next Refresh.") {
		t.Fatalf("notices %v", n)
	}
	// m1: a Refresh while that session runs keeps saying why it is still there.
	_ = c.p.st.Update(func(s *store.State) error { s.Sessions[len(s.Sessions)-1].State = "running"; return nil })
	c.sync("x")
	if n := c.p.hubNotes.Load(); n == nil || !slices.Contains(*n, "PenguPool did not move x to its own folder: it is still running. It tries again at the next Refresh.") {
		t.Fatalf("a running unmoved session lost its note: %v", n)
	}
	_ = c.p.st.Update(func(s *store.State) error { s.Sessions[len(s.Sessions)-1].State = "exited"; return nil })
	os.Remove(blocker)
	c.sync("x")
	if s, _ := c.p.session("retry0000001"); s.Cwd != c.p.helperCwd("retry0000001") {
		t.Fatalf("not retried: %s", s.Cwd)
	}
	if _, err := os.Stat(filepath.Join(blocker, "conv-2.jsonl")); err != nil {
		t.Fatalf("the conversation was not copied on the retry: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(c.p.helperCwd("retry0000001"), "tmp-backup", "notes.md")); err != nil || string(b) != "mine\n" {
		t.Fatalf("the helper's files did not follow the moved session: %q %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(c.p.helperCwd("retry0000001"), "draft.md")); err != nil { // its folder stripped, as migrateClone does
		t.Fatalf("a file of the helper's own folder did not land at the top of the session's folder: %v", err)
	}
	if _, err := os.Stat(clone); !os.IsNotExist(err) {
		t.Fatalf("the emptied old clone stayed after the move: %v", err)
	}
}

// Review of Ribo #64: two sessions in an old clone that both could not move. The older one moving first
// leaves the helper's files with the latest, which still works there; they follow the latest when it moves.
func TestRetriedFilesFollowTheLatestSession(t *testing.T) {
	c := newTestCatalog(t)
	c.publish(map[string]string{"agents/x": ""})
	clone, sk := oldClone(t, c, "x")
	home, _ := os.UserHomeDir() // a throwaway home (TestMain)
	block := map[string]string{}
	for i, id := range []string{"older0000001", "latest000001"} {
		conv := "conv-" + id
		tr := filepath.Join(harness.ClaudeProjectDir(home, clone), conv+".jsonl")
		os.MkdirAll(filepath.Dir(tr), 0o700)
		os.WriteFile(tr, []byte("{}\n"), 0o600)
		_ = c.p.st.Update(func(s *store.State) error {
			s.Sessions = append(s.Sessions, store.Session{ID: id, Name: id, Harness: "claude", State: "exited", SkillID: sk.ID, Cwd: clone, ConvID: conv, StartedAt: time.Now().Add(time.Duration(i) * time.Minute)})
			return nil
		})
		block[id] = harness.ClaudeProjectDir(home, c.p.helperCwd(id))
		os.MkdirAll(filepath.Dir(block[id]), 0o700)
		os.WriteFile(block[id], nil, 0o600) // the copy fails for both
	}
	file := filepath.Join(clone, "tmp-backup", "notes.md")
	os.MkdirAll(filepath.Dir(file), 0o700)
	os.WriteFile(file, []byte("mine\n"), 0o600)
	c.sync("x")
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("the files left while no session could move: %v", err)
	}
	// As if the record could not be written: the latest session still there is the owner all the same (Ribo #64).
	if _, err := os.Stat(filesOwnerPath(clone)); err != nil {
		t.Fatalf("no record of the files' owner: %v", err)
	}
	os.Remove(filesOwnerPath(clone))
	// The older one can move now; the latest runs in the old clone.
	os.Remove(block["older0000001"])
	_ = c.p.st.Update(func(s *store.State) error {
		for i := range s.Sessions {
			if s.Sessions[i].ID == "latest000001" {
				s.Sessions[i].State = "running"
			}
		}
		return nil
	})
	c.sync("x")
	if s, _ := c.p.session("older0000001"); s.Cwd != c.p.helperCwd("older0000001") {
		t.Fatalf("the older session did not move: %s", s.Cwd)
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("the files left the running latest session for the older one: %v", err)
	}
	// The latest stops and can move: the files go with it.
	os.Remove(block["latest000001"])
	_ = c.p.st.Update(func(s *store.State) error {
		for i := range s.Sessions {
			if s.Sessions[i].ID == "latest000001" {
				s.Sessions[i].State = "exited"
			}
		}
		return nil
	})
	c.sync("x")
	if b, err := os.ReadFile(filepath.Join(c.p.helperCwd("latest000001"), "tmp-backup", "notes.md")); err != nil || string(b) != "mine\n" {
		t.Fatalf("the files did not follow the latest session: %q %v", b, err)
	}
}

// #172 review: a session that is not a helper's (a plain one, from a local folder) working in an old clone
// keeps it: the migration moves the helper and removes nothing that session needs.
func TestMigrationKeepsAnOldCloneAPlainSessionUses(t *testing.T) {
	c := newTestCatalog(t)
	c.publish(map[string]string{"agents/x": ""})
	clone, _ := oldClone(t, c, "x")
	_ = c.p.st.Update(func(s *store.State) error {
		s.Sessions = append(s.Sessions, store.Session{ID: "plain0000001", Name: "plain", Harness: "claude", State: "exited", Cwd: clone, StartedAt: time.Now()})
		return nil
	})
	if x := c.sync("x"); !c.p.inRepoClones(x.Path) {
		t.Fatalf("the helper did not move: %+v", x)
	}
	if _, err := os.Stat(clone); err != nil {
		t.Fatalf("the old clone went under a plain session: %v", err)
	}
}

// #172 review (F1): a session started in the old clone after the migration read its sessions (a Restore
// during the clone) is not moved: its folder stays, and with it the clone.
func TestASessionStartedDuringTheMigrationKeepsItsFolder(t *testing.T) {
	c := newTestCatalog(t)
	c.publish(map[string]string{"agents/x": ""})
	clone, sk := oldClone(t, c, "x")
	s := store.Session{ID: "late00000001", Name: "x", Harness: "claude", State: "exited", SkillID: sk.ID, Cwd: clone, StartedAt: time.Now()}
	_ = c.p.st.Update(func(st *store.State) error { st.Sessions = append(st.Sessions, s); return nil })
	_ = c.p.st.Update(func(st *store.State) error { st.Sessions[sessionIndex(st, s.ID)].State = "running"; return nil })
	if err := c.p.moveSessionCwd(s); err == nil || !strings.Contains(err.Error(), "still running") { // s: the snapshot, exited
		t.Fatalf("a running session was moved: %v", err)
	}
	if got, _ := c.p.session(s.ID); got.Cwd != clone {
		t.Fatalf("its folder changed under it: %s", got.Cwd)
	}
}

// pr-review-agent-4 (S1): the hub records a session running only once its worker checks in. While a
// resume is starting in the old clone, the migration neither moves its folder nor removes the clone.
func TestASessionStartingInTheOldCloneKeepsIt(t *testing.T) {
	c := newTestCatalog(t)
	c.publish(map[string]string{"agents/x": ""})
	clone, sk := oldClone(t, c, "x")
	s := store.Session{ID: "start0000001", Name: "x", Harness: "claude", State: "exited", SkillID: sk.ID, Cwd: clone, StartedAt: time.Now()}
	_ = c.p.st.Update(func(st *store.State) error { st.Sessions = append(st.Sessions, s); return nil })
	mark := &startMark{id: s.ID, cwd: clone}
	c.p.starting.Store(mark, true) // spawn has begun; the record still says exited
	if x := c.sync("x"); !c.p.inRepoClones(x.Path) {
		t.Fatalf("the helper did not move: %+v", x)
	}
	if got, _ := c.p.session(s.ID); got.Cwd != clone {
		t.Fatalf("a starting session's folder moved: %s", got.Cwd)
	}
	if _, err := os.Stat(clone); err != nil {
		t.Fatalf("the old clone went under a starting session: %v", err)
	}
	c.p.starting.Delete(mark) // it failed to start: the next pass moves it
	c.sync("x")
	if got, _ := c.p.session(s.ID); got.Cwd != c.p.helperCwd(s.ID) {
		t.Fatalf("the session did not move once it was no longer starting: %s", got.Cwd)
	}

	// A new session starting in an old clone no session record names yet keeps the clone too.
	c2 := newTestCatalog(t)
	c2.publish(map[string]string{"agents/y": ""})
	clone2, _ := oldClone(t, c2, "y")
	fresh := &startMark{id: "fresh0000001", cwd: clone2}
	c2.p.starting.Store(fresh, true)
	c2.sync("y")
	if _, err := os.Stat(clone2); err != nil {
		t.Fatalf("the old clone went while a session started in it: %v", err)
	}
	c2.p.starting.Delete(fresh)

	// pr-review-agent-4 on #174: an older session starting there keeps the files the latest one would
	// take; they follow the latest once it is no longer starting.
	c3 := newTestCatalog(t)
	c3.publish(map[string]string{"agents/z": ""})
	clone3, sk3 := oldClone(t, c3, "z")
	for i, id := range []string{"older0000001", "latest000001"} {
		_ = c3.p.st.Update(func(st *store.State) error {
			st.Sessions = append(st.Sessions, store.Session{ID: id, Name: id, Harness: "claude", State: "exited", SkillID: sk3.ID, Cwd: clone3, StartedAt: time.Now().Add(time.Duration(i) * time.Minute)})
			return nil
		})
	}
	file := filepath.Join(clone3, "tmp-backup", "notes.md")
	os.MkdirAll(filepath.Dir(file), 0o700)
	os.WriteFile(file, []byte("mine\n"), 0o600)
	older := &startMark{id: "older0000001", cwd: clone3}
	c3.p.starting.Store(older, true)
	c3.sync("z")
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("the files left a clone a session is starting in: %v", err)
	}
	if got, _ := c3.p.session("latest000001"); got.Cwd != clone3 {
		t.Fatalf("the files' owner moved without them while another session started there: %s", got.Cwd)
	}
	c3.p.starting.Delete(older)
	c3.sync("z")
	if b, err := os.ReadFile(filepath.Join(c3.p.helperCwd("latest000001"), "tmp-backup", "notes.md")); err != nil || string(b) != "mine\n" {
		t.Fatalf("the files did not follow their owner: %q %v", b, err)
	}
}

// pr-review-agent-4 on #174: two spawns of one session at once each hold their own mark, so the first to
// end leaves the second one's.
func TestTwoSpawnsOfOneSessionKeepTheirMarks(t *testing.T) {
	p := &Pool{}
	a, b := &startMark{id: "s1", cwd: "/x"}, &startMark{id: "s1", cwd: "/x"}
	p.starting.Store(a, true)
	p.starting.Store(b, true)
	p.starting.Delete(a)
	if !p.isStarting("s1") || p.startingOf("/x", "") != "s1" {
		t.Fatal("the second spawn lost its mark when the first ended")
	}
}

// Ribo #64 (Greptile on 8c602d7): the latest session is starting at the check, but its spawn fails before the
// move: it moves, and the files go with it rather than staying behind with an owner that left.
func TestAFailedStartAtTheMigrationTakesTheFilesAlong(t *testing.T) {
	c := newTestCatalog(t)
	c.publish(map[string]string{"agents/x": ""})
	clone, sk := oldClone(t, c, "x")
	s := store.Session{ID: "failed000001", Name: "x", Harness: "claude", State: "exited", SkillID: sk.ID, Cwd: clone, StartedAt: time.Now()}
	_ = c.p.st.Update(func(st *store.State) error { st.Sessions = append(st.Sessions, s); return nil })
	file := filepath.Join(clone, "tmp-backup", "notes.md")
	os.MkdirAll(filepath.Dir(file), 0o700)
	os.WriteFile(file, []byte("mine\n"), 0o600)
	mark := &startMark{id: s.ID, cwd: clone}
	c.p.starting.Store(mark, true)
	c.p.testAfterStartingCheck = func() { c.p.starting.Delete(mark) } // the spawn fails right after the check
	c.sync("x")
	if got, _ := c.p.session(s.ID); got.Cwd != c.p.helperCwd(s.ID) {
		t.Fatalf("the session did not move: %s", got.Cwd)
	}
	if b, err := os.ReadFile(filepath.Join(c.p.helperCwd(s.ID), "tmp-backup", "notes.md")); err != nil || string(b) != "mine\n" {
		t.Fatalf("the files stayed behind the session that moved: %q %v", b, err)
	}
}

// Ribo #64 (Greptile on 04d7339): two sessions starting there, the latest's start failing after the check: the
// older one still starting keeps the latest, and so the files, back.
func TestAnotherStartingSessionKeepsTheFilesWhenTheLatestFails(t *testing.T) {
	c := newTestCatalog(t)
	c.publish(map[string]string{"agents/x": ""})
	clone, sk := oldClone(t, c, "x")
	for i, id := range []string{"older0000001", "latest000001"} {
		_ = c.p.st.Update(func(st *store.State) error {
			st.Sessions = append(st.Sessions, store.Session{ID: id, Name: id, Harness: "claude", State: "exited", SkillID: sk.ID, Cwd: clone, StartedAt: time.Now().Add(time.Duration(i) * time.Minute)})
			return nil
		})
	}
	file := filepath.Join(clone, "tmp-backup", "notes.md")
	os.MkdirAll(filepath.Dir(file), 0o700)
	os.WriteFile(file, []byte("mine\n"), 0o600)
	older, latest := &startMark{id: "older0000001", cwd: clone}, &startMark{id: "latest000001", cwd: clone}
	c.p.starting.Store(older, true)
	c.p.starting.Store(latest, true)
	c.p.testAfterStartingCheck = func() { c.p.starting.Delete(latest) }
	c.sync("x")
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("the files left a clone a session is still starting in: %v", err)
	}
	if got, _ := c.p.session("latest000001"); got.Cwd != clone {
		t.Fatalf("the files' owner moved without them: %s", got.Cwd)
	}
	c.p.starting.Delete(older)
}

// Ribo #64 (Greptile on 04d7339): the files' move fails after their session moved; a later Refresh, led by
// the record, still brings them.
func TestAFailedFilesMoveIsRetried(t *testing.T) {
	c := newTestCatalog(t)
	c.publish(map[string]string{"agents/x": ""})
	clone, sk := oldClone(t, c, "x")
	s := store.Session{ID: "owner0000001", Name: "x", Harness: "claude", State: "exited", SkillID: sk.ID, Cwd: clone, StartedAt: time.Now()}
	_ = c.p.st.Update(func(st *store.State) error { st.Sessions = append(st.Sessions, s); return nil })
	file := filepath.Join(clone, "tmp-backup", "notes.md")
	os.MkdirAll(filepath.Dir(file), 0o700)
	os.WriteFile(file, []byte("mine\n"), 0o600)
	dest := c.p.helperCwd(s.ID)
	os.MkdirAll(dest, 0o700)
	os.Chmod(dest, 0o500) // the files can't land there this time
	c.sync("x")
	os.Chmod(dest, 0o700)
	if got, _ := c.p.session(s.ID); got.Cwd != dest {
		t.Fatalf("the session did not move: %s", got.Cwd)
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("the files were lost: %v", err)
	}
	// Ribo #64 (Greptile on da4e97a): a plain session running in the kept clone keeps the files there meanwhile.
	plain := store.Session{ID: "plain0000001", Name: "sh", State: "running", Cwd: clone, StartedAt: time.Now()}
	_ = c.p.st.Update(func(st *store.State) error { st.Sessions = append(st.Sessions, plain); return nil })
	c.sync("x")
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("the files left a clone a plain session runs in: %v", err)
	}
	_ = c.p.st.Update(func(st *store.State) error {
		st.Sessions = slices.DeleteFunc(st.Sessions, func(x store.Session) bool { return x.ID == plain.ID })
		return nil
	})
	c.sync("x")
	if b, err := os.ReadFile(filepath.Join(dest, "tmp-backup", "notes.md")); err != nil || string(b) != "mine\n" {
		t.Fatalf("the files did not follow on the next Refresh: %q %v", b, err)
	}
	if _, err := os.Stat(filesOwnerPath(clone)); err == nil {
		t.Fatal("the record stayed after the files moved")
	}
}

// Ribo #64 (Greptile): a move refused because the session was running left its conversation copied; the
// session went on writing to the original, and the next move copies it afresh, new turns and all.
func TestARetriedMoveCopiesTheConversationAfresh(t *testing.T) {
	c := newTestCatalog(t)
	c.publish(map[string]string{"agents/x": ""})
	clone, sk := oldClone(t, c, "x")
	home, _ := os.UserHomeDir() // a throwaway home (TestMain)
	s := store.Session{ID: "resumed00001", Name: "x", Harness: "claude", State: "exited", SkillID: sk.ID, Cwd: clone, ConvID: "conv-r", StartedAt: time.Now()}
	_ = c.p.st.Update(func(st *store.State) error { st.Sessions = append(st.Sessions, s); return nil })
	src := filepath.Join(harness.ClaudeProjectDir(home, clone), "conv-r.jsonl")
	os.MkdirAll(filepath.Dir(src), 0o700)
	os.WriteFile(src, []byte("turn 1\n"), 0o600)
	_ = c.p.st.Update(func(st *store.State) error { st.Sessions[sessionIndex(st, s.ID)].State = "running"; return nil })
	if err := c.p.moveSessionCwd(s); err == nil {
		t.Fatal("a running session was moved")
	}
	os.WriteFile(src, []byte("turn 1\nturn 2\n"), 0o600) // it went on in the old clone
	_ = c.p.st.Update(func(st *store.State) error { st.Sessions[sessionIndex(st, s.ID)].State = "exited"; return nil })
	if err := c.p.moveSessionCwd(s); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(harness.ClaudeProjectDir(home, c.p.helperCwd(s.ID)), "conv-r.jsonl")
	if b, _ := os.ReadFile(dst); string(b) != "turn 1\nturn 2\n" {
		t.Fatalf("the moved session's conversation is %q, not the one it went on writing", b)
	}
}

// Ribo #64 (Greptile): the session the files wait for does not move without them while another session
// in the old clone still runs; it moves, with them, once that one stops.
func TestTheFilesOwnerWaitsForARunningSession(t *testing.T) {
	c := newTestCatalog(t)
	c.publish(map[string]string{"agents/x": ""})
	clone, sk := oldClone(t, c, "x")
	home, _ := os.UserHomeDir() // a throwaway home (TestMain)
	block := map[string]string{}
	for i, id := range []string{"older0000001", "latest000001"} {
		conv := "conv-" + id
		tr := filepath.Join(harness.ClaudeProjectDir(home, clone), conv+".jsonl")
		os.MkdirAll(filepath.Dir(tr), 0o700)
		os.WriteFile(tr, []byte("{}\n"), 0o600)
		_ = c.p.st.Update(func(s *store.State) error {
			s.Sessions = append(s.Sessions, store.Session{ID: id, Name: id, Harness: "claude", State: "exited", SkillID: sk.ID, Cwd: clone, ConvID: conv, StartedAt: time.Now().Add(time.Duration(i) * time.Minute)})
			return nil
		})
		block[id] = harness.ClaudeProjectDir(home, c.p.helperCwd(id))
		os.MkdirAll(filepath.Dir(block[id]), 0o700)
		os.WriteFile(block[id], nil, 0o600) // the copy fails for both
	}
	file := filepath.Join(clone, "tmp-backup", "notes.md")
	os.MkdirAll(filepath.Dir(file), 0o700)
	os.WriteFile(file, []byte("mine\n"), 0o600)
	c.sync("x")
	state := func(id, st string) {
		_ = c.p.st.Update(func(s *store.State) error {
			for i := range s.Sessions {
				if s.Sessions[i].ID == id {
					s.Sessions[i].State = st
				}
			}
			return nil
		})
	}
	// The latest (the files' owner) could move now, but the older one runs in the old clone.
	os.Remove(block["latest000001"])
	state("older0000001", "running")
	c.sync("x")
	if s, _ := c.p.session("latest000001"); s.Cwd != clone {
		t.Fatalf("the files' owner moved without them while another session ran: %s", s.Cwd)
	}
	if n := c.p.hubNotes.Load(); n == nil || !slices.Contains(*n, "PenguPool did not move latest000001 to its own folder: its files wait for older0000001, still running there. It tries again at the next Refresh.") {
		t.Fatalf("notices %v", n)
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("the files left while a session ran with them: %v", err)
	}
	// The older one stops and can move: both move, and the files go with their owner.
	os.Remove(block["older0000001"])
	state("older0000001", "exited")
	c.sync("x")
	if b, err := os.ReadFile(filepath.Join(c.p.helperCwd("latest000001"), "tmp-backup", "notes.md")); err != nil || string(b) != "mine\n" {
		t.Fatalf("the files did not follow their owner: %q %v", b, err)
	}
	if s, _ := c.p.session("older0000001"); s.Cwd != c.p.helperCwd("older0000001") {
		t.Fatalf("the older session did not move: %s", s.Cwd)
	}
}

// Greptile on Ribo #54 (#5): repositories whose names slug alike, or that differ only by host, get
// folders of their own.
func TestRepoCloneDirsDoNotCollide(t *testing.T) {
	p, _, _ := madeTestPool(t)
	dir := func(u string) string {
		d, err := p.repoCloneDir(u)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	for _, pair := range [][2]string{
		{"https://github.com/o/my.repo", "https://github.com/o/my-repo"},
		{"https://github.com/o/r", "https://gitlab.com/o/r"},
	} {
		if dir(pair[0]) == dir(pair[1]) {
			t.Fatalf("%s and %s share %s", pair[0], pair[1], dir(pair[0]))
		}
	}
	if dir("https://github.com/o/r.git") != dir("git@github.com:o/r") {
		t.Fatal("one repository, two folders")
	}
}

// Greptile on Ribo #54 (#6): an unused clone is removed even when a used one sits under the same owner.
func TestUnusedSiblingCloneRemoved(t *testing.T) {
	c := newTestCatalog(t)
	c.publish(map[string]string{"agents/x": ""})
	c.sync("x")
	used, _ := c.p.repoCloneDir(c.url)
	sibling := filepath.Join(filepath.Dir(used), "unused")
	if out, err := exec.Command("git", "clone", "-q", c.work, sibling).CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	c.sync("x")
	if _, err := os.Stat(sibling); !os.IsNotExist(err) {
		t.Fatalf("the unused sibling stayed: %v", err)
	}
	if _, err := os.Stat(used); err != nil {
		t.Fatalf("the used clone went: %v", err)
	}
}
