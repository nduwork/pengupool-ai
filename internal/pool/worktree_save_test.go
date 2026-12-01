package pool

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nduwork/pengupool-ai/internal/protocol"
	"github.com/nduwork/pengupool-ai/internal/store"
)

// savedRepo is a repository whose origin is a local bare repository, with a worktree of it on a new
// branch holding a change, a new file and an ignored one.
func savedRepo(t *testing.T, p *Pool) (repo, origin, wt string) {
	t.Helper()
	origin = filepath.Join(t.TempDir(), "origin.git")
	gitIn(t, t.TempDir(), "init", "-q", "--bare", "-b", "main", origin)
	repo = t.TempDir()
	gitIn(t, repo, "init", "-q", "-b", "main")
	gitIn(t, repo, "config", "user.name", "t")
	gitIn(t, repo, "config", "user.email", "t@t")
	_ = os.WriteFile(filepath.Join(repo, ".gitignore"), []byte(".env\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one\n"), 0o644)
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-q", "-m", "base")
	gitIn(t, repo, "remote", "add", "origin", origin)
	gitIn(t, repo, "push", "-q", "origin", "main")
	wt = launchWorktree(t, p, repo, "pengupool/save")
	_ = os.WriteFile(filepath.Join(wt, "a.txt"), []byte("two\n"), 0o644)
	_ = os.WriteFile(filepath.Join(wt, "new.txt"), []byte("new\n"), 0o644)
	_ = os.WriteFile(filepath.Join(wt, ".env"), []byte("SECRET=1\n"), 0o644)
	return repo, origin, wt
}

// Commit, push and remove: what it will commit and where it pushes are shown first; it commits the
// changed and untracked files but never the ignored one, pushes the branch (setting its upstream),
// and removes the worktree; the branch stays.
func TestCommitPushAndRemove(t *testing.T) {
	p := testPool(t)
	repo, origin, wt := savedRepo(t, p)
	r, err := call(t, p, true, "worktree.save_preview", map[string]string{"repo": repo, "path": wt})
	if err != nil {
		t.Fatal(err)
	}
	v := r.(saveView)
	if strings.Join(v.Changes, " ") != "a.txt new.txt" || v.Branch != "pengupool/save" || v.Target != "origin/pengupool/save" || v.Upstream {
		t.Fatalf("preview %+v", v)
	}
	if _, err := call(t, p, true, "worktree.save", map[string]string{"repo": repo, "path": wt}); err == nil {
		t.Fatal("committed with no message")
	}
	if _, err := call(t, p, true, "worktree.save", map[string]string{"repo": repo, "path": wt, "message": "wip"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wt); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the worktree stayed: %v", err)
	}
	files := gitIn(t, origin, "ls-tree", "-r", "--name-only", "pengupool/save")
	if !strings.Contains(files, "new.txt") || strings.Contains(files, ".env") {
		t.Fatalf("pushed files:\n%s", files)
	}
	if gitIn(t, origin, "show", "pengupool/save:a.txt") != "two" || gitIn(t, repo, "branch", "--list", "pengupool/save") == "" {
		t.Fatal("the change was not pushed, or the local branch went")
	}
}

// A push the remote rejects, no remote at all, a detached HEAD and a running session each refuse, and
// leave the worktree exactly as it was.
func TestCommitPushAndRemoveRefusals(t *testing.T) {
	p := testPool(t)
	repo, origin, wt := savedRepo(t, p)
	status := func() string {
		return gitIn(t, wt, "status", "--porcelain", "--untracked-files=all") + "|" + gitIn(t, wt, "rev-parse", "HEAD")
	}
	before := status()
	save := func() error {
		_, err := call(t, p, true, "worktree.save", map[string]string{"repo": repo, "path": wt, "message": "wip"})
		return err
	}
	_ = os.WriteFile(filepath.Join(origin, "hooks", "pre-receive"), []byte("#!/bin/sh\necho no pushes today >&2\nexit 1\n"), 0o755)
	if err := save(); err == nil || !strings.Contains(err.Error(), "no pushes today") {
		t.Fatalf("a rejected push: %v", err)
	}
	if after := status(); after != before {
		t.Fatalf("a rejected push changed the worktree:\n%s\n%s", before, after)
	}
	_ = os.Remove(filepath.Join(origin, "hooks", "pre-receive"))

	gitIn(t, repo, "remote", "remove", "origin")
	if err := save(); err == nil || !strings.Contains(err.Error(), "no remote") || status() != before {
		t.Fatalf("no remote: %v", err)
	}

	_ = p.update(func(st *store.State) error {
		st.Sessions = append(st.Sessions, store.Session{ID: "run000000001", Name: "busy", Cwd: wt, State: "running"})
		return nil
	})
	if err := save(); err == nil || !strings.Contains(err.Error(), "busy is running") {
		t.Fatalf("a running session: %v", err)
	}
	_ = p.update(func(st *store.State) error { st.Sessions = nil; return nil })

	gitIn(t, wt, "checkout", "-q", "--detach")
	if err := save(); err == nil || !strings.Contains(err.Error(), "detached") {
		t.Fatalf("a detached HEAD: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wt, ".env")); err != nil {
		t.Fatal("a refusal touched the files")
	}
}

// Adding a builder: the owner picks its folder, an existing linked worktree no session uses or a new
// one made there and then; never the main checkout, never none. Closing it keeps that folder.
func TestABuilderWorksInTheFolderTheOwnerPicked(t *testing.T) {
	p := testPool(t)
	repo := t.TempDir()
	gitIn(t, repo, "init", "-q", "-b", "main")
	gitIn(t, repo, "commit", "-q", "--allow-empty", "-m", "base")
	free := filepath.Join(t.TempDir(), "free")
	gitIn(t, repo, "worktree", "add", "-q", "-b", "picked", free)
	var started []string
	p.testSpawn = func(r spawnReq) (store.Session, error) {
		started = append(started, r.Cwd)
		return store.Session{ID: r.ID, Name: r.Name, Cwd: r.Cwd, TeamID: r.TeamID}, nil
	}
	_ = p.update(func(st *store.State) error {
		st.Domain.Repos = append(st.Domain.Repos, protocol.Repo{ID: "r1", Name: "app", Path: repo, Git: true})
		st.Domain.Teams = append(st.Domain.Teams, protocol.Team{ID: "team1", Name: "build", State: "active", RepoID: "r1", Members: []protocol.Member{{SessionID: "lead", Name: "lead", Role: "main", State: "active"}}})
		return nil
	})
	add := func(c map[string]any) error {
		c["op"], c["repo_id"] = "add", "r1"
		_, err := call(t, p, true, "team.formation", map[string]any{"team_id": "team1", "change": c})
		return err
	}
	if err := add(map[string]any{}); err == nil || !strings.Contains(err.Error(), "choose the builder's folder") {
		t.Fatalf("no folder: %v", err)
	}
	if err := add(map[string]any{"folder": repo}); err == nil || !strings.Contains(err.Error(), "main checkout") {
		t.Fatalf("the main checkout: %v", err)
	}
	_ = p.update(func(st *store.State) error {
		st.Sessions = append(st.Sessions, store.Session{ID: "busy00000001", Name: "busy", Cwd: free, State: "running"})
		return nil
	})
	if err := add(map[string]any{"folder": free}); err == nil || !strings.Contains(err.Error(), "busy is working") {
		t.Fatalf("a folder in use: %v", err)
	}
	// A helper may share the folder: it does not write there (its role as the host started it).
	_ = p.update(func(st *store.State) error {
		st.Sessions = []store.Session{{ID: "help00000001", Name: "reviewer", Cwd: free, State: "running", SkillID: "sk-rev"}}
		return nil
	})
	if err := add(map[string]any{"folder": free}); err != nil {
		t.Fatalf("a helper in the folder refused the builder: %v", err)
	}
	if err := add(map[string]any{"branch": "pengupool/second", "new_branch": true}); err != nil {
		t.Fatal(err)
	}
	_ = p.update(func(st *store.State) error { st.Sessions = nil; return nil })
	if len(started) != 2 || started[0] != free || !strings.Contains(started[1], filepath.Join("worktrees", "sessions")) {
		t.Fatalf("builders started in %v", started)
	}
	d := p.st.State().Domain
	b := findTeam(&d, "team1").Members[1]
	if !b.OwnerFolder || b.Worktree != free || b.Branch != "picked" {
		t.Fatalf("builder %+v", b)
	}
	if _, err := call(t, p, true, "team.close_helper", map[string]any{"team_id": "team1", "session_id": b.SessionID}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(free); err != nil {
		t.Fatalf("closing the builder removed the folder the owner picked: %v", err)
	}
}

// It pushes only to a remote branch of the local branch's own name: a worktree branched from
// origin/main, which git set up to track main, pushes to origin/<branch> and leaves main as it was.
// The remote's default branch itself is refused, and nothing changes.
func TestCommitPushAndRemoveNeverPushesToAnotherBranch(t *testing.T) {
	p := testPool(t)
	repo, origin, _ := savedRepo(t, p)
	gitIn(t, repo, "fetch", "-q", "origin")
	mainBefore := gitIn(t, origin, "rev-parse", "main")
	wt := filepath.Join(t.TempDir(), "danger")
	gitIn(t, repo, "worktree", "add", "-q", "--track", "-b", "feat/danger", wt, "origin/main")
	if up := gitIn(t, wt, "rev-parse", "--abbrev-ref", "@{u}"); up != "origin/main" {
		t.Fatalf("setup: upstream %s", up)
	}
	_ = os.WriteFile(filepath.Join(wt, "x.txt"), []byte("x\n"), 0o644)
	r, _ := call(t, p, true, "worktree.save_preview", map[string]string{"repo": repo, "path": wt})
	if v := r.(saveView); v.Target != "origin/feat/danger" || v.Upstream || v.Refused != "" {
		t.Fatalf("preview %+v", v)
	}
	if _, err := call(t, p, true, "worktree.save", map[string]string{"repo": repo, "path": wt, "message": "wip"}); err != nil {
		t.Fatal(err)
	}
	if gitIn(t, origin, "rev-parse", "main") != mainBefore {
		t.Fatal("the remote's main moved")
	}
	if !strings.Contains(gitIn(t, origin, "ls-tree", "-r", "--name-only", "feat/danger"), "x.txt") {
		t.Fatal("the work did not reach origin/feat/danger")
	}

	// On the default branch: refused, nothing pushed, the worktree as it was.
	onMain := filepath.Join(t.TempDir(), "onmain")
	gitIn(t, repo, "switch", "-q", "-c", "other")
	gitIn(t, repo, "worktree", "add", "-q", onMain, "main")
	_ = os.WriteFile(filepath.Join(onMain, "y.txt"), []byte("y\n"), 0o644)
	r, _ = call(t, p, true, "worktree.save_preview", map[string]string{"repo": repo, "path": onMain})
	if v := r.(saveView); v.Refused == "" {
		t.Fatalf("preview on main %+v", v)
	}
	if _, err := call(t, p, true, "worktree.save", map[string]string{"repo": repo, "path": onMain, "message": "wip"}); err == nil || !strings.Contains(err.Error(), "default branch") {
		t.Fatalf("pushing main: %v", err)
	}
	if gitIn(t, origin, "rev-parse", "main") != mainBefore || gitIn(t, onMain, "status", "--porcelain") != "?? y.txt" {
		t.Fatal("a refusal changed something")
	}
}

// The remote's default branch is asked of the remote itself: a remote whose HEAD is develop refuses a
// push of develop with no fetched HEAD to go by, and a remote that cannot be reached refuses with the
// reason. Whether the branch is already there comes from the same answer.
func TestCommitPushAndRemoveAsksTheRemote(t *testing.T) {
	p := testPool(t)
	repo, origin, wt := savedRepo(t, p)
	gitIn(t, repo, "push", "-q", "origin", "main:develop")
	gitIn(t, origin, "symbolic-ref", "HEAD", "refs/heads/develop")
	dev := filepath.Join(t.TempDir(), "dev")
	gitIn(t, repo, "worktree", "add", "-q", "-b", "develop", dev, "main")
	_ = os.WriteFile(filepath.Join(dev, "d.txt"), []byte("d\n"), 0o644)
	devBefore := gitIn(t, origin, "rev-parse", "develop")
	if _, err := call(t, p, true, "worktree.save", map[string]string{"repo": repo, "path": dev, "message": "wip"}); err == nil || !strings.Contains(err.Error(), "default branch") {
		t.Fatalf("pushing the remote's default develop: %v", err)
	}
	if gitIn(t, origin, "rev-parse", "develop") != devBefore {
		t.Fatal("the remote's default branch moved")
	}

	// The worktree's branch: not on the remote yet, then there.
	r, _ := call(t, p, true, "worktree.save_preview", map[string]string{"repo": repo, "path": wt})
	if v := r.(saveView); v.Exists || v.Refused != "" {
		t.Fatalf("before: %+v", v)
	}
	gitIn(t, repo, "push", "-q", "origin", "main:pengupool/save")
	r, _ = call(t, p, true, "worktree.save_preview", map[string]string{"repo": repo, "path": wt})
	if v := r.(saveView); !v.Exists {
		t.Fatalf("after: %+v", v)
	}

	gitIn(t, repo, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone.git"))
	if _, err := call(t, p, true, "worktree.save", map[string]string{"repo": repo, "path": wt, "message": "wip"}); err == nil || !strings.Contains(err.Error(), "could not reach origin") {
		t.Fatalf("an unreachable remote: %v", err)
	}
	if gitIn(t, wt, "status", "--porcelain", "--untracked-files=all") != "M a.txt\n?? new.txt" && !strings.Contains(gitIn(t, wt, "status", "--porcelain"), "new.txt") {
		t.Fatal("a refusal changed the worktree")
	}
}

// The repository asked is the one the commit goes to: with a push URL to another repository, its own
// default branch counts (and the fetch URL's does not); two push URLs refuse; a remote that never
// answers refuses within the limit instead of hanging.
func TestCommitPushAndRemoveAsksWhereThePushGoes(t *testing.T) {
	p := testPool(t)
	repo, _, wt := savedRepo(t, p)
	pushB := filepath.Join(t.TempDir(), "pushB.git")
	gitIn(t, t.TempDir(), "init", "-q", "--bare", "-b", "t-pb", pushB)
	gitIn(t, repo, "push", "-q", pushB, "main:t-pb")
	gitIn(t, repo, "config", "remote.origin.pushurl", pushB)
	onB := filepath.Join(t.TempDir(), "onB")
	gitIn(t, repo, "worktree", "add", "-q", "-b", "t-pb", onB, "main")
	_ = os.WriteFile(filepath.Join(onB, "b.txt"), []byte("b\n"), 0o644)
	before := gitIn(t, pushB, "rev-parse", "t-pb")
	r, _ := call(t, p, true, "worktree.save_preview", map[string]string{"repo": repo, "path": onB})
	if v := r.(saveView); v.Refused == "" || v.PushURL != pushB {
		t.Fatalf("the push URL's default branch: %+v", v)
	}
	if _, err := call(t, p, true, "worktree.save", map[string]string{"repo": repo, "path": onB, "message": "wip"}); err == nil || gitIn(t, pushB, "rev-parse", "t-pb") != before {
		t.Fatalf("pushed to the push URL's default branch: %v", err)
	}
	// The worktree's own branch goes to the push URL, and the sheet says so.
	r, _ = call(t, p, true, "worktree.save_preview", map[string]string{"repo": repo, "path": wt})
	if v := r.(saveView); v.Refused != "" || v.PushURL != pushB || v.Exists {
		t.Fatalf("preview to the push URL: %+v", v)
	}

	gitIn(t, repo, "config", "--add", "remote.origin.pushurl", filepath.Join(t.TempDir(), "pushC.git"))
	r, _ = call(t, p, true, "worktree.save_preview", map[string]string{"repo": repo, "path": wt})
	if v := r.(saveView); !strings.Contains(v.Refused, "2 places") {
		t.Fatalf("two push URLs: %+v", v)
	}
	gitIn(t, repo, "config", "--unset-all", "remote.origin.pushurl")

	// A remote that accepts the connection and never answers.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close()
		}
	}()
	gitIn(t, repo, "remote", "set-url", "origin", "http://"+ln.Addr().String()+"/r.git")
	old := remoteAskLimit
	remoteAskLimit = 2 * time.Second
	defer func() { remoteAskLimit = old }()
	start := time.Now()
	r, _ = call(t, p, true, "worktree.save_preview", map[string]string{"repo": repo, "path": wt})
	if v := r.(saveView); !strings.Contains(v.Refused, "could not reach") || time.Since(start) > 10*time.Second {
		t.Fatalf("a hanging remote: %+v after %s", v, time.Since(start))
	}
}

// One save at a time per worktree, held by the host: while a push is held up (a slow hook on the
// receiving side), a second save and a remove are refused. The push outlasts its limit, so the host
// keeps the commit and the worktree and says it may still arrive; it then lands, and the next save
// finds it there, pushes nothing new and removes the worktree.
func TestOneSaveAtATime(t *testing.T) {
	p := testPool(t)
	repo, origin, wt := savedRepo(t, p)
	_ = os.WriteFile(filepath.Join(origin, "hooks", "pre-receive"), []byte("#!/bin/sh\nsleep 5\nexit 0\n"), 0o755)
	old := pushLimit
	pushLimit = 2 * time.Second
	defer func() { pushLimit = old }()
	head := gitIn(t, wt, "rev-parse", "HEAD")
	first := make(chan error, 1)
	go func() {
		_, err := call(t, p, true, "worktree.save", map[string]string{"repo": repo, "path": wt, "message": "wip"})
		first <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, busy := p.saving.Load(realPath(wt)); busy || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := call(t, p, true, "worktree.save", map[string]string{"repo": repo, "path": wt, "message": "again"}); err == nil || !strings.Contains(err.Error(), "a save is still running") {
		t.Fatalf("a second save: %v", err)
	}
	if _, err := call(t, p, true, "worktree.remove", map[string]any{"repo": repo, "path": wt, "force": true}); err == nil || !strings.Contains(err.Error(), "a save is still running") {
		t.Fatalf("a remove during a save: %v", err)
	}
	if err := <-first; err == nil || !strings.Contains(err.Error(), "may still arrive") {
		t.Fatalf("a push that ran out of time: %v", err)
	}
	if gitIn(t, wt, "rev-parse", "HEAD") == head || gitIn(t, wt, "status", "--porcelain") != "" {
		t.Fatal("the commit of a push that may still arrive was undone")
	}
	if _, busy := p.saving.Load(realPath(wt)); busy {
		t.Fatal("the save was left marked running")
	}
	// It lands; the next save sees it there and removes the worktree.
	sha := gitIn(t, wt, "rev-parse", "HEAD")
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		if out, err := exec.Command("git", "-C", origin, "rev-parse", "pengupool/save").Output(); err == nil && strings.TrimSpace(string(out)) == sha {
			break
		}
	}
	_ = os.Remove(filepath.Join(origin, "hooks", "pre-receive"))
	if _, err := call(t, p, true, "worktree.save", map[string]string{"repo": repo, "path": wt}); err != nil {
		t.Fatalf("the save after it landed: %v", err)
	}
	if _, err := os.Stat(wt); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the worktree stayed after the push was there")
	}
}

// What the save decides from is what the remote holds now and what the owner saw:
//   - a branch deleted on the remote (no fetch since) still needs its push;
//   - git-lfs's generated hook, left out of the list, stays out of the commit;
//   - a push URL with a space is one place;
//   - nothing starts in a worktree while it is being saved.
func TestCommitPushAndRemoveFollowsTheRemote(t *testing.T) {
	p := testPool(t)
	repo, origin, wt := savedRepo(t, p)
	gitIn(t, wt, "add", "-A")
	gitIn(t, wt, "commit", "-q", "-m", "first")
	gitIn(t, wt, "push", "-q", "-u", "origin", "pengupool/save")
	gitIn(t, origin, "branch", "-q", "-D", "pengupool/save") // gone there; the worktree's @{u} still says pushed
	r, _ := call(t, p, true, "worktree.save_preview", map[string]string{"repo": repo, "path": wt})
	if v := r.(saveView); v.Ahead == 0 || v.Exists || len(v.Changes) != 0 {
		t.Fatalf("a branch deleted on the remote reads as pushed: %+v", v)
	}

	// The hook as git-lfs writes it into an in-tree hooksPath (not executable, so git never runs it).
	gitIn(t, repo, "config", "core.hooksPath", ".githooks")
	_ = os.MkdirAll(filepath.Join(wt, ".githooks"), 0o755)
	_ = os.WriteFile(filepath.Join(wt, ".githooks/post-commit"), []byte("#!/bin/sh\ncommand -v git-lfs >/dev/null 2>&1 || { printf >&2 \"\\n%s\\n\\n\" \"This repository is configured for Git LFS but 'git-lfs' was not found on your path. If you no longer wish to use Git LFS, remove this hook by deleting the 'post-commit' file in the hooks directory (set by 'core.hookspath'; usually '.git/hooks').\"; exit 2; }\ngit lfs post-commit \"$@\"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(wt, "more.txt"), []byte("more\n"), 0o644)
	r, _ = call(t, p, true, "worktree.save_preview", map[string]string{"repo": repo, "path": wt})
	if v := r.(saveView); strings.Join(v.Changes, " ") != "more.txt" {
		t.Fatalf("setup: the generated hook should not be listed: %+v", v)
	}

	// While a save of it runs, nothing starts there.
	p.saving.Store(realPath(wt), true)
	if _, err := p.spawn(context.Background(), spawnReq{Name: "late", Harness: "claude", Cwd: wt}); err == nil || !strings.Contains(err.Error(), "being committed") {
		t.Fatalf("a session started in a worktree being saved: %v", err)
	}
	p.saving.Delete(realPath(wt))

	spaced := filepath.Join(t.TempDir(), "My Projects", "origin.git")
	_ = os.MkdirAll(filepath.Dir(spaced), 0o755)
	gitIn(t, t.TempDir(), "clone", "-q", "--bare", origin, spaced)
	gitIn(t, repo, "remote", "set-url", "origin", spaced)
	if _, err := call(t, p, true, "worktree.save", map[string]string{"repo": repo, "path": wt, "message": "more"}); err != nil {
		t.Fatal(err)
	}
	files := gitIn(t, spaced, "ls-tree", "-r", "--name-only", "pengupool/save")
	if !strings.Contains(files, "more.txt") || !strings.Contains(files, "new.txt") || strings.Contains(files, ".githooks") {
		t.Fatalf("pushed files:\n%s", files)
	}
}

// The host's environment is one slice shared by every git call: a call adds its own variables to a
// copy, never into the slice's spare room, where concurrent previews and saves would overwrite each
// other's (run with -race).
func TestSavePreviewsDoNotShareTheHostEnvironment(t *testing.T) {
	p := testPool(t)
	repo, _, wt := savedRepo(t, p)
	p.env = append(make([]string, 0, len(p.env)+8), p.env...) // spare room, as the host's own has
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = call(t, p, true, "worktree.save_preview", map[string]string{"repo": repo, "path": wt})
		}()
	}
	wg.Wait()
	for _, kv := range p.env[len(p.env):cap(p.env)] { // the spare room: empty unless a call appended in place
		if kv != "" {
			t.Fatalf("a git call wrote %q into the host's environment", kv)
		}
	}
}
