package pool

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nduwork/pengupool-ai/internal/protocol"
	"github.com/nduwork/pengupool-ai/internal/store"
)

// Switch branch: the owner switches a folder to another local branch and its sessions show it; an
// unknown branch, work that would be lost, a branch checked out elsewhere and a team builder's
// worktree are refused with nothing changed; an agent may not ask. A branch an agent switched to
// itself shows once its turn ends.
func TestRepoCheckout(t *testing.T) {
	p, _, _ := gateTeam(t)
	repo, wt := t.TempDir(), filepath.Join(t.TempDir(), "wt")
	git := func(dir string, args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	write := func(s string) { _ = os.WriteFile(filepath.Join(repo, "a.txt"), []byte(s), 0o644) }
	git(repo, "init", "-q", "-b", "main")
	write("main")
	git(repo, "add", ".")
	git(repo, "commit", "-q", "-m", "main")
	git(repo, "switch", "-q", "-c", "feat")
	write("feat")
	git(repo, "commit", "-q", "-am", "feat")
	git(repo, "switch", "-q", "main")
	git(repo, "branch", "other")
	git(repo, "worktree", "add", "-q", wt, "other")
	const id = "leadaaaaaaaa"
	p.setSession(id, func(s *store.Session) { s.Cwd, s.Branch = repo, "main" })
	branch := func() string { s, _ := p.session(id); return s.Branch }
	checkout := func(owner bool, path, b string) error {
		t.Helper()
		_, err := call(t, p, owner, "repo.checkout", map[string]string{"path": path, "branch": b})
		return err
	}

	if err := checkout(false, repo, "feat"); err == nil {
		t.Fatal("an agent switched the owner's branch")
	}
	if err := checkout(true, repo, "nope"); err == nil || branch() != "main" {
		t.Fatalf("an unknown branch: %v, on %s", err, branch())
	}
	if err := checkout(true, repo, "other"); err == nil || !strings.Contains(err.Error(), "git switch") || branch() != "main" {
		t.Fatalf("a branch checked out in another worktree: %v, on %s", err, branch())
	}
	if err := checkout(true, repo, "feat"); err != nil || branch() != "feat" || gitBranch(repo) != "feat" {
		t.Fatalf("switch to feat: %v, session on %s, folder on %s", err, branch(), gitBranch(repo))
	}
	write("dirty")
	if err := checkout(true, repo, "main"); err == nil || gitBranch(repo) != "feat" || branch() != "feat" {
		t.Fatalf("a dirty tree: %v, folder on %s", err, gitBranch(repo))
	}
	write("feat")

	_ = p.update(func(st *store.State) error {
		st.Domain.Teams = append(st.Domain.Teams, protocol.Team{ID: "team3", Name: "build", State: "active", Members: []protocol.Member{{SessionID: "x", Name: "builder", Worktree: wt, Branch: "other", State: "active"}}})
		return nil
	})
	if err := checkout(true, wt, "main"); err == nil || !strings.Contains(err.Error(), "belongs to the team") || gitBranch(wt) != "other" {
		t.Fatalf("a team builder's worktree: %v, on %s", err, gitBranch(wt))
	}
	sub := filepath.Join(wt, "sub")
	_ = os.MkdirAll(sub, 0o755)
	if err := checkout(true, sub, "main"); err == nil || gitBranch(wt) != "other" {
		t.Fatalf("a subfolder of a team builder's worktree: %v, on %s", err, gitBranch(wt))
	}

	// A subfolder stands for its checkout, and every session in that checkout shows the switch.
	repoSub := filepath.Join(repo, "sub")
	_ = os.MkdirAll(repoSub, 0o755)
	p.setSession(id, func(s *store.Session) { s.Cwd = repoSub })
	if err := checkout(true, repoSub, "main"); err != nil || branch() != "main" || gitBranch(repo) != "main" {
		t.Fatalf("switch from a subfolder: %v, session on %s, folder on %s", err, branch(), gitBranch(repo))
	}
	// A repository nested in the checkout keeps its own branch on its session.
	nested := filepath.Join(repo, "nested")
	git(repo, "init", "-q", "-b", "trunk", nested)
	p.setSession("webaaaaaaaaa", func(s *store.Session) { s.Cwd, s.Branch = nested, "trunk" })
	if err := checkout(true, repo, "feat"); err != nil {
		t.Fatal(err)
	}
	if s, _ := p.session("webaaaaaaaaa"); s.Branch != "trunk" {
		t.Fatalf("a session in a nested repository shows %s, not its own trunk", s.Branch)
	}
	p.setSession(id, func(s *store.Session) { s.Cwd, s.Branch = repo, "feat" })

	// A session in a folder only the current branch has still shows the switch.
	only := filepath.Join(repo, "only-feat")
	_ = os.MkdirAll(only, 0o755)
	_ = os.WriteFile(filepath.Join(only, "f"), []byte("x"), 0o644)
	git(repo, "add", "only-feat")
	git(repo, "commit", "-q", "-m", "only on feat")
	p.setSession("webaaaaaaaaa", func(s *store.Session) { s.Cwd, s.Branch = only, "feat" })
	if err := checkout(true, repo, "main"); err != nil {
		t.Fatal(err)
	}
	if s, _ := p.session("webaaaaaaaaa"); s.Branch != "main" {
		t.Fatalf("a session in a folder the new branch removes shows %s, not main", s.Branch)
	}
	git(repo, "switch", "-q", "feat")
	p.setSession(id, func(s *store.Session) { s.Branch = "feat" })

	git(repo, "switch", "-q", "main") // the agent switches itself
	pl, _ := json.Marshal(map[string]any{})
	if _, err := p.hookEvent(context.Background(), hookIn{SessionID: id, Harness: "claude", Event: "Stop", Payload: pl}); err != nil {
		t.Fatal(err)
	}
	if branch() != "main" {
		t.Fatalf("after the turn the session shows %s, not main", branch())
	}
	// A turn ending in a folder that is gone keeps the branch it showed.
	p.setSession(id, func(s *store.Session) { s.Cwd = filepath.Join(repo, "gone") })
	if _, err := p.hookEvent(context.Background(), hookIn{SessionID: id, Harness: "claude", Event: "Stop", Payload: pl}); err != nil {
		t.Fatal(err)
	}
	if branch() != "main" {
		t.Fatalf("a turn ending in a missing folder left the branch %q", branch())
	}
}
