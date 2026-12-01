package pool

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nduwork/pengupool-ai/internal/protocol"
	"github.com/nduwork/pengupool-ai/internal/store"
)

// gitIn runs git in dir as a test author and fails the test on an error.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %s", args, out)
	}
	return strings.TrimSpace(string(out))
}

// lfsRepo is the owner's setup: hooks in .githooks inside the tree (core.hooksPath), Git LFS with its
// filter in the repository's config, LFS files in a nested folder, and a branch that tracks only some
// hooks. git-lfs then writes the missing .githooks/pre-push into every worktree checked out from it.
func lfsRepo(t *testing.T) string {
	t.Helper()
	if exec.Command("git", "lfs", "version").Run() != nil {
		t.Skip("git-lfs is not installed")
	}
	repo := t.TempDir()
	gitIn(t, repo, "init", "-q", "-b", "main")
	gitIn(t, repo, "config", "core.hooksPath", ".githooks")
	gitIn(t, repo, "lfs", "install", "--local")
	for name, body := range map[string]string{
		"sub/.gitattributes":      "*.bin filter=lfs diff=lfs merge=lfs -text\n",
		"sub/a.bin":               "data",
		".githooks/post-checkout": "#!/bin/sh\nexit 0\n",
	} {
		_ = os.MkdirAll(filepath.Dir(filepath.Join(repo, name)), 0o755)
		if err := os.WriteFile(filepath.Join(repo, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	gitIn(t, repo, "add", "sub", ".githooks/post-checkout")
	gitIn(t, repo, "commit", "-q", "-m", "base")
	return repo
}

// launchWorktree starts a New worktree session (not run) on a new branch and returns its folder.
func launchWorktree(t *testing.T, p *Pool, repo, branch string) string {
	t.Helper()
	var cwd string
	p.testSpawn = func(r spawnReq) (store.Session, error) { cwd = r.Cwd; return store.Session{ID: r.ID, Cwd: r.Cwd}, nil }
	if _, err := p.launch(context.Background(), launchIn{Name: "web", Harness: "claude", Source: sourceIn{Kind: "worktree", Path: repo, Branch: branch, NewBranch: true}}); err != nil {
		t.Fatal(err)
	}
	return cwd
}

// The owner's case: a fresh worktree of an LFS repository with hooks in the tree is removed at once.
// The pre-push git-lfs wrote there is not work; any other untracked hook is.
func TestRemovingAFreshLFSWorktree(t *testing.T) {
	p := testPool(t)
	repo := lfsRepo(t)
	wt := launchWorktree(t, p, repo, "pengupool/web")
	if st := gitIn(t, wt, "status", "--porcelain", "--untracked-files=all"); st != "?? .githooks/pre-push" {
		t.Fatalf("setup: the fresh worktree should hold only git-lfs's pre-push, has %q", st)
	}
	r, err := call(t, p, true, "worktree.changes", map[string]string{"repo": repo, "path": wt})
	if err != nil || len(r.(map[string]any)["changes"].([]string)) != 0 {
		t.Fatalf("changes %v, %v: git-lfs's hook counted as work", r, err)
	}
	if _, err := call(t, p, true, "worktree.remove", map[string]string{"repo": repo, "path": wt}); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := os.Stat(wt); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the worktree is still there: %v", err)
	}
	if gitIn(t, repo, "branch", "--list", "pengupool/web") == "" {
		t.Fatal("removing the worktree deleted its branch")
	}

	// A hook someone wrote and has not committed, and an edited LFS hook, are work: listed, refused,
	// and gone only with force.
	wt = launchWorktree(t, p, repo, "pengupool/two")
	_ = os.WriteFile(filepath.Join(wt, ".githooks/pre-commit"), []byte("#!/bin/sh\nmake lint\n"), 0o755)
	_ = os.WriteFile(filepath.Join(wt, ".githooks/pre-push"), []byte("#!/bin/sh\ncommand -v git-lfs >/dev/null 2>&1 || { exit 2; }\ngit lfs pre-push \"$@\"\nmake test\n"), 0o755)
	r, err = call(t, p, true, "worktree.changes", map[string]string{"repo": repo, "path": wt})
	if got := strings.Join(r.(map[string]any)["changes"].([]string), " "); err != nil || got != ".githooks/pre-commit .githooks/pre-push" {
		t.Fatalf("changes %q, %v", got, err)
	}
	if _, err := call(t, p, true, "worktree.remove", map[string]string{"repo": repo, "path": wt}); err == nil || !strings.Contains(err.Error(), ".githooks/pre-commit") {
		t.Fatalf("a worktree with an uncommitted hook was removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wt, ".githooks/pre-commit")); err != nil {
		t.Fatalf("a refused remove lost the hook: %v", err)
	}
	if _, err := call(t, p, true, "worktree.remove", map[string]any{"repo": repo, "path": wt, "force": true}); err != nil {
		t.Fatalf("Discard and remove: %v", err)
	}
	if _, err := os.Stat(wt); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("Discard and remove left the worktree")
	}
	// Owner only.
	if _, err := call(t, p, false, "worktree.changes", map[string]string{"repo": repo, "path": repo}); err == nil {
		t.Fatal("an agent read worktree.changes")
	}
}

// Removing a worktree keeps its branch, so commits on a branch never refuse it; a detached HEAD whose
// commits nothing else holds does.
func TestRemovingAWorktreeWithCommits(t *testing.T) {
	p := testPool(t)
	repo := t.TempDir()
	gitIn(t, repo, "init", "-q", "-b", "main")
	gitIn(t, repo, "commit", "-q", "--allow-empty", "-m", "base")
	wt := launchWorktree(t, p, repo, "pengupool/ahead")
	gitIn(t, wt, "commit", "-q", "--allow-empty", "-m", "work")
	if _, err := call(t, p, true, "worktree.remove", map[string]string{"repo": repo, "path": wt}); err != nil {
		t.Fatalf("a worktree whose branch is ahead of main: %v", err)
	}
	wt = launchWorktree(t, p, repo, "pengupool/detached")
	gitIn(t, wt, "checkout", "-q", "--detach")
	gitIn(t, wt, "commit", "-q", "--allow-empty", "-m", "loose")
	if _, err := call(t, p, true, "worktree.remove", map[string]any{"repo": repo, "path": wt, "force": true}); err == nil || !strings.Contains(err.Error(), "detached") {
		t.Fatalf("commits only a detached HEAD holds were dropped: %v", err)
	}
}

// A launch that fails in the owner's kind of repository takes its worktree and new branch with it.
func TestAFailedLaunchCleansUpAnLFSWorktree(t *testing.T) {
	p := testPool(t)
	repo := lfsRepo(t)
	var cwd string
	p.testSpawn = func(r spawnReq) (store.Session, error) { cwd = r.Cwd; return store.Session{}, errors.New("no agent") }
	if _, err := p.launch(context.Background(), launchIn{Name: "web", Harness: "claude", Source: sourceIn{Kind: "worktree", Path: repo, Branch: "pengupool/gone", NewBranch: true}}); err == nil {
		t.Fatal("the failed launch succeeded")
	}
	if _, err := os.Stat(cwd); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the failed launch left its worktree: %v", err)
	}
	if b := gitIn(t, repo, "branch", "--list", "pengupool/gone"); b != "" {
		t.Fatalf("the failed launch left its branch %q", b)
	}
}

// Switch branch in a worktree holding git-lfs's stray pre-push, to a branch that tracks pre-push; a
// switch git refuses puts the hook back.
func TestSwitchingBranchOverAGeneratedLFSHook(t *testing.T) {
	p := testPool(t)
	repo := lfsRepo(t)
	gitIn(t, repo, "checkout", "-q", "-b", "hooks")
	if err := os.WriteFile(filepath.Join(repo, ".githooks/pre-push"), []byte("#!/bin/sh\necho tracked\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, repo, "add", "-f", ".githooks/pre-push")
	gitIn(t, repo, "commit", "-q", "-m", "track pre-push")
	gitIn(t, repo, "checkout", "-q", "-b", "hooks2") // hooks, and a different sub/a.bin
	_ = os.WriteFile(filepath.Join(repo, "sub/a.bin"), []byte("other"), 0o644)
	gitIn(t, repo, "commit", "-q", "-am", "other a.bin")
	gitIn(t, repo, "checkout", "-q", "main")
	wt, wt2 := launchWorktree(t, p, repo, "pengupool/web"), launchWorktree(t, p, repo, "pengupool/two")
	// Not within the second git checked them out in: git would run the LFS filter over the racily clean
	// files during the switch, and git-lfs would write the hook again. The owner switches later than that.
	time.Sleep(1100 * time.Millisecond)
	if _, err := call(t, p, true, "repo.checkout", map[string]string{"path": wt, "branch": "hooks"}); err != nil {
		t.Fatalf("switch: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(wt, ".githooks/pre-push")); !strings.Contains(string(b), "echo tracked") {
		t.Fatalf("pre-push is not the branch's: %q", b)
	}
	_ = os.WriteFile(filepath.Join(wt2, "sub/a.bin"), []byte("edited"), 0o644)
	if _, err := call(t, p, true, "repo.checkout", map[string]string{"path": wt2, "branch": "hooks2"}); err == nil {
		t.Fatal("switched over an edited file")
	}
	if !lfsHook(filepath.Join(wt2, ".githooks/pre-push")) {
		t.Fatal("a refused switch did not put git-lfs's pre-push back")
	}
}

// Team close checks every helper's worktree before closing any: one holding work refuses the whole
// close, and the team stays as it was.
func TestTeamCloseChecksEveryHelperFirst(t *testing.T) {
	p := testPool(t)
	p.testKill = func(string) error { return nil } // no workers run in this test
	repo := t.TempDir()
	gitIn(t, repo, "init", "-q", "-b", "main")
	gitIn(t, repo, "commit", "-q", "--allow-empty", "-m", "base")
	base := gitIn(t, repo, "rev-parse", "HEAD")
	wt := func(name string) string {
		dir := filepath.Join(t.TempDir(), name)
		gitIn(t, repo, "worktree", "add", "-q", "-b", "pengupool/"+name, dir)
		return dir
	}
	clean, dirty := wt("clean"), wt("dirty")
	_ = os.WriteFile(filepath.Join(dirty, "notes.txt"), []byte("unfinished"), 0o644)
	_ = p.update(func(st *store.State) error {
		st.Domain.Repos = append(st.Domain.Repos, protocol.Repo{ID: "r1", Path: repo, Git: true})
		st.Domain.Teams = append(st.Domain.Teams, protocol.Team{ID: "team1", Name: "build", State: "active", RepoID: "r1", Members: []protocol.Member{
			{SessionID: "lead", Name: "lead", Role: "main", State: "active"},
			{SessionID: "a", Name: "first", Role: "builder", State: "active", Worktree: clean, Branch: "pengupool/clean", BaseCommit: base},
			{SessionID: "b", Name: "second", Role: "builder", State: "active", Worktree: dirty, Branch: "pengupool/dirty", BaseCommit: base},
		}})
		return nil
	})
	if _, err := call(t, p, true, "team.close", map[string]any{"team_id": "team1"}); err == nil || !strings.Contains(err.Error(), "second") {
		t.Fatalf("close went on past a worktree with work: %v", err)
	}
	d := p.st.State().Domain
	team := findTeam(&d, "team1")
	for _, m := range team.Members {
		if m.State != "active" {
			t.Fatalf("%s was closed by a refused team close", m.Name)
		}
	}
	if team.State != "active" {
		t.Fatalf("team %s", team.State)
	}
	if _, err := os.Stat(clean); err != nil {
		t.Fatalf("the clean helper's worktree went: %v", err)
	}
	if _, err := call(t, p, true, "team.close", map[string]any{"team_id": "team1", "keep_worktrees": true}); err != nil {
		t.Fatalf("keep worktrees: %v", err)
	}
}

// Only a hook exactly as git-lfs 3.x or 2.x writes it is generated; anything added to its guard line
// (a command after the brace, a substitution in the message) makes it someone's work.
func TestLFSHookIsMatchedWhole(t *testing.T) {
	d := t.TempDir()
	guard3 := `command -v git-lfs >/dev/null 2>&1 || { printf >&2 "\n%s\n\n" "This repository is configured for Git LFS but 'git-lfs' was not found on your path. If you no longer wish to use Git LFS, remove this hook by deleting the 'pre-push' file in the hooks directory (set by 'core.hookspath'; usually '.git/hooks')."; exit 2; }`
	guard2 := `command -v git-lfs >/dev/null 2>&1 || { echo >&2 "\nThis repository is configured for Git LFS but 'git-lfs' was not found on your path. If you no longer wish to use Git LFS, remove this hook by deleting .git/hooks/pre-push.\n"; exit 2; }`
	for name, c := range map[string]struct {
		guard string
		want  bool
	}{
		"git-lfs 3":                     {guard3, true},
		"git-lfs 2":                     {guard2, true},
		"a command after the brace":     {guard3 + "; ./check-policy", false},
		"a substitution in the message": {`command -v git-lfs >/dev/null 2>&1 || { echo >&2 "$(./x)"; exit 2; }`, false},
		"no message":                    {`command -v git-lfs >/dev/null 2>&1 || { exit 2; }`, false},
	} {
		f := filepath.Join(d, strings.ReplaceAll(name, " ", "-"), "pre-push")
		_ = os.MkdirAll(filepath.Dir(f), 0o755)
		if err := os.WriteFile(f, []byte("#!/bin/sh\n"+c.guard+"\ngit lfs pre-push \"$@\"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if got := lfsHook(f); got != c.want {
			t.Errorf("%s: generated %v, want %v", name, got, c.want)
		}
	}
}

// A card stays in the folder it started in. The agent may make another worktree and work there,
// or switch branches in its own folder; at the end of its turn the card still shows its own folder,
// with that folder's branch. A relaunch starts it in the same folder again.
func TestACardsFolderIsFixed(t *testing.T) {
	p := testPool(t)
	repo := t.TempDir()
	gitIn(t, repo, "init", "-q", "-b", "main")
	gitIn(t, repo, "commit", "-q", "--allow-empty", "-m", "base")
	wt := launchWorktree(t, p, repo, "pengupool/web")
	id := "card00000001"
	_ = p.update(func(st *store.State) error {
		st.Sessions = append(st.Sessions, store.Session{ID: id, Name: "web", Harness: "claude", Cwd: wt, State: "running", Branch: "pengupool/web"})
		return nil
	})
	// The agent makes a worktree of its own and moves there (EnterWorktree, or git worktree add and cd).
	elsewhere := filepath.Join(t.TempDir(), "agent-wt")
	gitIn(t, repo, "worktree", "add", "-q", "-b", "worktree-agent", elsewhere)
	gitIn(t, wt, "switch", "-q", "-c", "pengupool/web-2") // and switches its own folder's branch
	pl, _ := json.Marshal(map[string]any{"cwd": elsewhere})
	if _, err := p.hookEvent(context.Background(), hookIn{SessionID: id, Harness: "claude", Event: "Stop", Payload: pl}); err != nil {
		t.Fatal(err)
	}
	s, _ := p.session(id)
	if s.Cwd != wt {
		t.Fatalf("the card moved to %s", s.Cwd)
	}
	if s.Branch != "pengupool/web-2" {
		t.Fatalf("the card shows %q, not its own folder's branch", s.Branch)
	}
	var started string
	p.testSpawn = func(r spawnReq) (store.Session, error) {
		started = r.Cwd
		return store.Session{ID: r.ID, Cwd: r.Cwd}, nil
	}
	if _, err := p.relaunch(context.Background(), s, ""); err != nil {
		t.Fatal(err)
	}
	if started != wt {
		t.Fatalf("relaunched in %s", started)
	}
	// repo.worktrees says which worktrees PenguPool made, for New session's Existing worktree list.
	r, err := call(t, p, true, "repo.worktrees", map[string]string{"path": repo})
	if err != nil {
		t.Fatal(err)
	}
	made := map[string]bool{}
	for _, w := range r.([]Worktree) {
		made[filepath.Base(w.Path)] = w.Ours
	}
	if !made[filepath.Base(wt)] || made["agent-wt"] {
		t.Fatalf("made in PenguPool: %v", made)
	}
}

// git removes a worktree that holds only ignored files without a word, deleting them: a .env, build
// output. worktree.changes names them, a remove without force is refused, and force removes.
func TestRemovingAWorktreeWithOnlyIgnoredFiles(t *testing.T) {
	p := testPool(t)
	repo := t.TempDir()
	gitIn(t, repo, "init", "-q", "-b", "main")
	_ = os.WriteFile(filepath.Join(repo, ".gitignore"), []byte(".env\nbuild/\n"), 0o644)
	gitIn(t, repo, "add", ".gitignore")
	gitIn(t, repo, "commit", "-q", "-m", "base")
	wt := filepath.Join(t.TempDir(), "wt")
	gitIn(t, repo, "worktree", "add", "-q", "-b", "pengupool/env", wt)
	_ = os.WriteFile(filepath.Join(wt, ".env"), []byte("SECRET=1"), 0o600)
	_ = os.MkdirAll(filepath.Join(wt, "build", "deep"), 0o755)
	_ = os.WriteFile(filepath.Join(wt, "build", "deep", "out.bin"), []byte("x"), 0o644)

	r, err := call(t, p, true, "worktree.changes", map[string]string{"repo": repo, "path": wt})
	if err != nil {
		t.Fatal(err)
	}
	got := r.(map[string]any)
	if len(got["changes"].([]string)) != 0 || !slices.Equal(got["ignored"].([]string), []string{".env", "build/"}) {
		t.Fatalf("changes %v", got)
	}
	if _, err := call(t, p, true, "worktree.remove", map[string]string{"repo": repo, "path": wt}); err == nil || !strings.Contains(err.Error(), ".env") {
		t.Fatalf("removed a worktree with a .env unasked: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wt, ".env")); err != nil {
		t.Fatalf("the .env went: %v", err)
	}
	// The Close sheet tells the owner ignored files go with the folder: "ignored" lets those go, and
	// still refuses a file that is changed or untracked.
	_ = os.WriteFile(filepath.Join(wt, "new.txt"), []byte("x"), 0o644)
	if _, err := call(t, p, true, "worktree.remove", map[string]any{"repo": repo, "path": wt, "ignored": true}); err == nil || !strings.Contains(err.Error(), "new.txt") {
		t.Fatalf("an untracked file went with ignored: %v", err)
	}
	_ = os.Remove(filepath.Join(wt, "new.txt"))
	if _, err := call(t, p, true, "worktree.remove", map[string]any{"repo": repo, "path": wt, "ignored": true}); err != nil {
		t.Fatalf("ignored: %v", err)
	}
	if _, err := os.Stat(wt); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("still there: %v", err)
	}
}
