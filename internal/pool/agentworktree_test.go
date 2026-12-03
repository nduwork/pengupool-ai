package pool

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nduwork/pengupool-ai/internal/protocol"
	"github.com/nduwork/pengupool-ai/internal/store"
)

func TestWorktreeAskOf(t *testing.T) {
	for _, c := range []struct {
		tool, cmd, name   string
		key, branch, from string
		newBranch, ok     bool
	}{
		{tool: "EnterWorktree", name: "fix login", key: "name:fix login", branch: "worktree-fix-login", newBranch: true, ok: true},
		{tool: "Bash", cmd: "git worktree add ../x -b feat", key: "path:/r/x", branch: "feat", newBranch: true, ok: true},
		{tool: "Bash", cmd: "git worktree add -b feat ../x main", key: "path:/r/x", branch: "feat", from: "main", newBranch: true, ok: true},
		{tool: "Bash", cmd: "cd sub && git -C /other worktree add y release; ls", key: "path:/other/y", branch: "release", ok: true},
		{tool: "Bash", cmd: "git worktree add '/tmp/wt one'", key: "path:/tmp/'/tmp/wt", ok: true, newBranch: true, branch: "'/tmp/wt"},
		{tool: "Bash", cmd: "git worktree add /tmp/z", key: "path:/tmp/z", branch: "z", newBranch: true, ok: true},
		{tool: "Bash", cmd: "git worktree list"},
		{tool: "Bash", cmd: "git log --oneline"},
		{tool: "Read"},
	} {
		in := map[string]any{"command": c.cmd}
		if c.tool == "EnterWorktree" {
			in = map[string]any{"name": c.name}
		}
		a, ok := worktreeAskOf(c.tool, in, "/r/repo")
		if ok != c.ok {
			t.Fatalf("%s %q: ok %v", c.tool, c.cmd, ok)
		}
		if !ok || strings.Contains(c.cmd, "wt one") { // a quoted path with a space: caught, best effort on its name
			continue
		}
		if a.key != c.key || a.branch != c.branch || a.from != c.from || a.newBranch != c.newBranch {
			t.Fatalf("%s %q: %+v", c.tool, c.cmd, a)
		}
	}
}

// madeTestPool starts sessions for real in the state (as spawn records them), and puts an agent in a
// repository's main checkout.
func madeTestPool(t *testing.T) (*Pool, string, string) {
	t.Helper()
	p := testPool(t)
	repo := t.TempDir()
	gitIn(t, repo, "init", "-q", "-b", "main")
	gitIn(t, repo, "commit", "-q", "--allow-empty", "-m", "base")
	p.testSpawn = func(r spawnReq) (store.Session, error) {
		s := store.Session{ID: r.ID, Name: r.Name, Harness: r.Harness, Cwd: r.Cwd, State: "running", StartedAt: time.Now().UTC()}
		if r.Decorate != nil {
			r.Decorate(&s)
		}
		return s, p.st.Update(func(st *store.State) error { // a restart replaces the record, as hub.Spawn does
			if i := sessionIndex(st, s.ID); i >= 0 {
				st.Sessions[i] = s
			} else {
				st.Sessions = append(st.Sessions, s)
			}
			return nil
		})
	}
	const agent = "agentaaaaaaa"
	_ = p.st.Update(func(st *store.State) error {
		st.Sessions = append(st.Sessions, store.Session{ID: agent, Name: "web", Harness: "claude", Cwd: repo, State: "running", Branch: "main"})
		return nil
	})
	return p, repo, agent
}

func preTool(t *testing.T, p *Pool, id, tool string, input map[string]any) string {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"tool_name": tool, "tool_input": input, "tool_use_id": "use-" + tool})
	out, err := p.hookEvent(context.Background(), hookIn{SessionID: id, Harness: "claude", Event: "PreToolUse", Payload: b})
	if err != nil {
		t.Fatal(err)
	}
	return out.(HookOut).Stdout
}

func madeBy(p *Pool, id string) []store.Session {
	var out []store.Session
	for _, s := range p.st.State().Sessions {
		if s.MadeBy == id && s.State == "running" {
			out = append(out, s)
		}
	}
	return out
}

// A worktree an agent asks for becomes a new card in its team, which PenguPool makes; the agent's
// call is refused with what happened, the same request returns the same card, and the new card
// makes no more.
func TestAWorktreeAnAgentAsksForIsANewCard(t *testing.T) {
	p, repo, agent := madeTestPool(t)
	out := preTool(t, p, agent, "Bash", map[string]any{"command": "git worktree add ../login -b fix-login"})
	if !strings.Contains(out, `"deny"`) || !strings.Contains(out, "started the card") {
		t.Fatalf("not made: %s", out)
	}
	cards := madeBy(p, agent)
	if len(cards) != 1 {
		t.Fatalf("cards %+v", cards)
	}
	c := cards[0]
	if !within(c.Cwd, filepath.Join(p.st.Dir(), "worktrees")) || gitBranch(c.Cwd) != "fix-login" {
		t.Fatalf("card in %s on %s", c.Cwd, gitBranch(c.Cwd))
	}
	if a, _ := p.session(agent); a.Cwd != repo {
		t.Fatalf("the agent moved to %s", a.Cwd)
	}
	d := p.st.State().Domain
	if tm := teamOf(&d, c.ID); tm == nil || teamOf(&d, agent) == nil || tm.ID != teamOf(&d, agent).ID || treeParent(tm, c.ID) != agent {
		t.Fatalf("the card is not under the agent in its team")
	}

	if out := preTool(t, p, agent, "Bash", map[string]any{"command": "git worktree add ../login -b fix-login"}); !strings.Contains(out, "already works in") || len(madeBy(p, agent)) != 1 {
		t.Fatalf("the same request made another card: %s", out)
	}
	if out := preTool(t, p, c.ID, "EnterWorktree", map[string]any{"name": "more"}); !strings.Contains(out, "makes no more") {
		t.Fatalf("a chain: %s", out)
	}
	// Restarted, it is still a made card: no chain, and the same request still finds it.
	if _, err := p.relaunch(context.Background(), c, ""); err != nil {
		t.Fatal(err)
	}
	if out := preTool(t, p, c.ID, "EnterWorktree", map[string]any{"name": "more"}); !strings.Contains(out, "makes no more") {
		t.Fatalf("a chain after a restart: %s", out)
	}
	if out := preTool(t, p, agent, "Bash", map[string]any{"command": "git worktree add ../login -b fix-login"}); !strings.Contains(out, "already works in") || len(madeBy(p, agent)) != 1 {
		t.Fatalf("after a restart the same request made another card: %s", out)
	}
	if out := preTool(t, p, agent, "Bash", map[string]any{"command": "git worktree list"}); out != "" {
		t.Fatalf("a list was caught: %s", out)
	}
}

// At most madeLivePerAgent running per agent, and madePerTeam per team in madeWindow.
func TestAgentMadeCardsHaveLimits(t *testing.T) {
	p, _, agent := madeTestPool(t)
	for i, name := range []string{"a", "b", "c"} {
		if out := preTool(t, p, agent, "EnterWorktree", map[string]any{"name": name}); !strings.Contains(out, "started the card") {
			t.Fatalf("card %d: %s", i, out)
		}
	}
	if out := preTool(t, p, agent, "EnterWorktree", map[string]any{"name": "d"}); !strings.Contains(out, "the most an agent may") {
		t.Fatalf("a fourth live card: %s", out)
	}
	// One ends: room for another live card, but the team's window holds 5 at most.
	ended := madeBy(p, agent)[0].ID
	_ = p.st.Update(func(st *store.State) error {
		st.Sessions[sessionIndex(st, ended)].State = "exited"
		return nil
	})
	defer func(n int) { madePerTeam = n }(madePerTeam)
	madePerTeam = 3
	if out := preTool(t, p, agent, "EnterWorktree", map[string]any{"name": "e"}); !strings.Contains(out, "Your team made 3") {
		t.Fatalf("past the team's window: %s", out)
	}
}

// The turn-end backstop: a worktree made this turn past the catch is offered on the agent's card,
// Claude's subagent isolation worktrees are not, and the owner adopts or dismisses the offer.
func TestAStrayWorktreeIsOfferedAsACard(t *testing.T) {
	p, repo, agent := madeTestPool(t)
	p.turnOpen(agent, "")
	time.Sleep(10 * time.Millisecond)
	stray := filepath.Join(t.TempDir(), "stray")
	gitIn(t, repo, "worktree", "add", "-q", "-b", "stray", stray)
	gitIn(t, repo, "worktree", "add", "-q", "-b", "iso", filepath.Join(repo, ".claude", "worktrees", "agent-1"))
	other := filepath.Join(t.TempDir(), "other")
	gitIn(t, repo, "worktree", "add", "-q", "-b", "other", other)
	pl, _ := json.Marshal(map[string]any{"cwd": repo})
	if _, err := p.hookEvent(context.Background(), hookIn{SessionID: agent, Harness: "claude", Event: "Stop", Payload: pl}); err != nil {
		t.Fatal(err)
	}
	a, _ := p.session(agent)
	if len(a.Stray) != 2 || !samePath(a.Stray[0], stray) && !samePath(a.Stray[1], stray) {
		t.Fatalf("offered %v", a.Stray)
	}
	if _, err := call(t, p, true, "worktree.adopt", map[string]any{"session_id": agent, "path": other, "dismiss": true}); err != nil {
		t.Fatal(err)
	}
	if _, err := call(t, p, true, "worktree.adopt", map[string]any{"session_id": agent, "path": stray}); err != nil {
		t.Fatal(err)
	}
	if a, _ := p.session(agent); len(a.Stray) != 0 || len(madeBy(p, agent)) != 1 || !samePath(madeBy(p, agent)[0].Cwd, stray) {
		t.Fatalf("after adopt and dismiss: %v, %+v", a.Stray, madeBy(p, agent))
	}
	if _, err := call(t, p, true, "worktree.adopt", map[string]any{"session_id": agent, "path": stray}); err == nil {
		t.Fatal("adopted the same worktree twice")
	}
}

// Where the hooks say the agent works, when outside its card's folder, is shown; the card stays.
func TestAnAgentOutsideItsCard(t *testing.T) {
	p, repo, agent := madeTestPool(t)
	away := t.TempDir()
	hook := func(cwd string) store.Session {
		pl, _ := json.Marshal(map[string]any{"cwd": cwd, "prompt": "x"})
		_, _ = p.hookEvent(context.Background(), hookIn{SessionID: agent, Harness: "claude", Event: "UserPromptSubmit", Payload: pl})
		s, _ := p.session(agent)
		return s
	}
	if s := hook(away); s.Outside != away || s.Cwd != repo {
		t.Fatalf("away: %+v", s)
	}
	_ = os.MkdirAll(filepath.Join(repo, "sub"), 0o755)
	if s := hook(filepath.Join(repo, "sub")); s.Outside != "" {
		t.Fatalf("back in its folder: %q", s.Outside)
	}
}

// A helper (a session the host started from the Skill library) stays in its folder on its branch:
// it starts by its agent alone, and the branch switch, a worktree request and an offered worktree
// all refuse for it. That is the host's record (Session.SkillID), not anything the agent says.
func TestAHelperStaysOnItsBranch(t *testing.T) {
	agentOnPath(t)
	p, local, _ := madeTestPool(t)
	gitIn(t, local, "switch", "-q", "-c", "feature")
	repo := filepath.Join(p.st.Dir(), "skills", "pr-review") // a clone PenguPool installed, on main
	_ = os.MkdirAll(repo, 0o755)
	gitIn(t, repo, "init", "-q", "-b", "main")
	gitIn(t, repo, "commit", "-q", "--allow-empty", "-m", "base")
	gitIn(t, repo, "branch", "other")
	_ = p.st.Update(func(st *store.State) error {
		st.Domain.Skills = []protocol.Skill{{ID: "sk1", Name: "pr-review", Path: repo, Source: "git"}, {ID: "sk2", Name: "design", Path: local, Source: "local"}}
		return nil
	})
	// A local skill's folder may be on any branch, or be a checkout someone else uses: the helper
	// starts in a scratch folder of its own, as a team helper does.
	res, err := call(t, p, true, "session.launch", map[string]any{"harness": "claude", "skill_id": "sk2"})
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := p.session(res.(protocol.SessionView).ID); s.SkillID != "sk2" || within(s.Cwd, local) || !within(s.Cwd, p.st.Dir()) {
		t.Fatalf("a local skill's helper in %s", s.Cwd)
	}

	if _, err := call(t, p, true, "session.launch", map[string]any{"harness": "claude", "skill_id": "sk1", "source": map[string]any{"kind": "worktree", "path": repo, "branch": "x", "new_branch": true}}); err == nil {
		t.Fatal("a helper started with a branch and a worktree")
	}
	res, err = call(t, p, true, "session.launch", map[string]any{"harness": "claude", "skill_id": "sk1"})
	if err != nil {
		t.Fatal(err)
	}
	helper, _ := p.session(res.(protocol.SessionView).ID)
	if helper.SkillID != "sk1" || helper.Cwd != p.helperCwd(helper.ID) || helper.View().Branch != "" {
		t.Fatalf("helper %+v", helper)
	}
	// A second copy gets a folder of its own too.
	if res2, err := call(t, p, true, "session.launch", map[string]any{"harness": "claude", "skill_id": "sk1"}); err != nil {
		t.Fatal(err)
	} else if c2, _ := p.session(res2.(protocol.SessionView).ID); within(c2.Cwd, repo) || c2.Cwd == helper.Cwd {
		t.Fatalf("two helpers share %s", c2.Cwd)
	} else {
		p.setSession(c2.ID, func(s *store.Session) { s.State = "exited" })
	}

	if _, err := call(t, p, true, "repo.checkout", map[string]any{"path": repo, "branch": "other"}); err == nil || !strings.Contains(err.Error(), "is a helper") || gitBranch(repo) != "main" {
		t.Fatalf("switched a helper's folder: %v, on %s", err, gitBranch(repo))
	}
	if out := preTool(t, p, helper.ID, "EnterWorktree", map[string]any{"name": "x"}); !strings.Contains(out, `"deny"`) || !strings.Contains(out, "a helper works") || !strings.Contains(out, "ask the owner") || len(madeBy(p, helper.ID)) != 0 {
		t.Fatalf("a helper's worktree request: %s", out)
	}

	stray := filepath.Join(t.TempDir(), "stray")
	gitIn(t, repo, "worktree", "add", "-q", "-b", "stray", stray)
	if got := p.strayWorktrees(helper, time.Now().Add(-time.Hour)); len(got) != 0 {
		t.Fatalf("offered a helper's worktree: %v", got)
	}
	p.setSession(helper.ID, func(s *store.Session) { s.Stray = []string{stray} }) // an offer from before this rule
	if _, err := call(t, p, true, "worktree.adopt", map[string]any{"session_id": helper.ID, "path": stray}); err == nil {
		t.Fatal("adopted a helper's worktree as a card")
	}
	if _, err := call(t, p, true, "worktree.adopt", map[string]any{"session_id": helper.ID, "path": stray, "dismiss": true}); err != nil {
		t.Fatalf("dismiss: %v", err)
	}

	// A helper's clone stays on main even when no session of it runs: helpers read their skills from main.
	p.setSession(helper.ID, func(s *store.Session) { s.State = "exited" })
	if _, err := call(t, p, true, "repo.checkout", map[string]any{"path": repo, "branch": "other"}); err == nil || gitBranch(repo) != "main" {
		t.Fatalf("after the helper: %v, on %s", err, gitBranch(repo))
	}
}

// A helper started on its own, in a scratch folder, still gets its skill in its context, on either agent.
func TestAStandaloneHelperKnowsItsSkill(t *testing.T) {
	agentOnPath(t)
	bin := t.TempDir()
	_ = os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\necho 0.50.0\n"), 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	p, local, _ := madeTestPool(t)
	_ = p.st.Update(func(st *store.State) error {
		st.Domain.Skills = []protocol.Skill{{ID: "sk2", Name: "design", Path: local, Source: "local"}}
		return nil
	})
	for _, h := range []string{"claude", "codex"} {
		res, err := call(t, p, true, "session.launch", map[string]any{"harness": h, "skill_id": "sk2"})
		if err != nil {
			t.Fatalf("%s: %v", h, err)
		}
		ctx := p.buildContext(res.(protocol.SessionView).ID)
		if !strings.Contains(ctx, "Your skills as the design helper") || !strings.Contains(ctx, local) || strings.Contains(ctx, "team session") {
			t.Fatalf("%s: %s", h, ctx)
		}
	}
}

// The review round on the catch: the repository `git -C` names, the agent's branch as it is now, a
// path another agent's card holds, an offer whose folder an agent works in by its hooks, and offers
// that a store snapshot keeps as they were.
func TestWorktreeRequestEdges(t *testing.T) {
	p, repo, agent := madeTestPool(t)
	gitIn(t, repo, "switch", "-q", "-c", "feature")
	gitIn(t, repo, "commit", "-q", "--allow-empty", "-m", "on feature")
	if out := preTool(t, p, agent, "Bash", map[string]any{"command": "git worktree add ../f2 -b f2"}); !strings.Contains(out, "started the card") {
		t.Fatalf("f2: %s", out)
	}
	f2 := madeBy(p, agent)[0]
	if err := exec.Command("git", "-C", f2.Cwd, "merge-base", "--is-ancestor", "feature", "HEAD").Run(); err != nil {
		t.Fatalf("the card started behind the agent's branch: %v", err)
	}

	other := t.TempDir()
	gitIn(t, other, "init", "-q", "-b", "main")
	gitIn(t, other, "commit", "-q", "--allow-empty", "-m", "base")
	if out := preTool(t, p, agent, "Bash", map[string]any{"command": "git -C " + other + " worktree add ../ox -b ox"}); !strings.Contains(out, "started the card") {
		t.Fatalf("-C: %s", out)
	}
	if err := exec.Command("git", "-C", other, "show-ref", "--verify", "--quiet", "refs/heads/ox").Run(); err != nil {
		t.Fatal("the -C request made its branch in the agent's repository, not the one it named")
	}

	const second = "agentbbbbbbb"
	_ = p.st.Update(func(st *store.State) error {
		st.Sessions = append(st.Sessions, store.Session{ID: second, Name: "api", Harness: "claude", Cwd: repo, State: "running", Branch: "feature"})
		return nil
	})
	if out := preTool(t, p, second, "Bash", map[string]any{"command": "git worktree add ../f2 -b f2b"}); !strings.Contains(out, "another agent's request") || len(madeBy(p, second)) != 0 {
		t.Fatalf("another agent's card was handed over: %s", out)
	}

	stray := filepath.Join(t.TempDir(), "stray")
	gitIn(t, repo, "worktree", "add", "-q", "-b", "stray", stray)
	p.setSession(agent, func(s *store.Session) { s.Stray = []string{stray, "/elsewhere"} })
	p.setSession(second, func(s *store.Session) { s.Outside = stray })
	if _, err := call(t, p, true, "worktree.adopt", map[string]any{"session_id": agent, "path": stray}); err == nil || !strings.Contains(err.Error(), "never share a folder") {
		t.Fatalf("opened a folder an agent works in: %v", err)
	}
	before := p.st.State()
	if _, err := call(t, p, true, "worktree.adopt", map[string]any{"session_id": agent, "path": stray, "dismiss": true}); err != nil {
		t.Fatal(err)
	}
	if got := before.Sessions[sessionIndex(&before, agent)].Stray; len(got) != 2 || got[0] != stray {
		t.Fatalf("an earlier snapshot changed with the offer: %v", got)
	}
}

// The team's window counts when a card was made, not when its worker last started: restarting old
// cards does not use it up.
func TestARestartDoesNotFillTheTeamWindow(t *testing.T) {
	p, _, agent := madeTestPool(t)
	defer func(n int) { madePerTeam = n }(madePerTeam)
	madePerTeam = 1
	if out := preTool(t, p, agent, "EnterWorktree", map[string]any{"name": "a"}); !strings.Contains(out, "started the card") {
		t.Fatalf("a: %s", out)
	}
	old := madeBy(p, agent)[0]
	// A record from before MadeAt was kept: only its first start says when it was made.
	p.setSession(old.ID, func(s *store.Session) { s.MadeAt, s.StartedAt = time.Time{}, time.Now().Add(-2*madeWindow) })
	old, _ = p.session(old.ID)
	if _, err := p.relaunch(context.Background(), old, ""); err != nil {
		t.Fatal(err)
	}
	if out := preTool(t, p, agent, "EnterWorktree", map[string]any{"name": "b"}); !strings.Contains(out, "started the card") {
		t.Fatalf("a restarted old card filled the window: %s", out)
	}
	// A card that keeps MadeAt: made long ago, restarted now.
	var nb store.Session
	for _, x := range madeBy(p, agent) {
		if x.ID != old.ID {
			nb = x
		}
	}
	p.setSession(nb.ID, func(s *store.Session) { s.MadeAt = time.Now().Add(-2 * madeWindow) })
	nb, _ = p.session(nb.ID)
	if _, err := p.relaunch(context.Background(), nb, ""); err != nil {
		t.Fatal(err)
	}
	if out := preTool(t, p, agent, "EnterWorktree", map[string]any{"name": "c"}); !strings.Contains(out, "started the card") {
		t.Fatalf("a restarted card that keeps MadeAt filled the window: %s", out)
	}
}

// A worktree request is about the folder the tool call runs in, never the card's: a hook cwd in
// another repository makes the card there, and a `cd` before `git worktree add` is refused, not guessed.
func TestAWorktreeRequestTargetsTheRepositoryItRunsIn(t *testing.T) {
	for _, mode := range []string{"hook-cwd", "inline-cd"} {
		t.Run(mode, func(t *testing.T) {
			p, repo, agent := madeTestPool(t)
			other := t.TempDir()
			gitIn(t, other, "init", "-q", "-b", "main")
			gitIn(t, other, "commit", "-q", "--allow-empty", "-m", "other")
			cmd, cwd := "git worktree add -b intended ../review-wt", other
			if mode == "inline-cd" {
				cmd, cwd = "cd "+other+" && "+cmd, repo
			}
			payload, _ := json.Marshal(map[string]any{"cwd": cwd, "tool_name": "Bash", "tool_input": map[string]any{"command": cmd}})
			out, err := p.hookEvent(context.Background(), hookIn{SessionID: agent, Harness: "claude", Event: "PreToolUse", Payload: payload})
			if err != nil {
				t.Fatal(err)
			}
			has := func(dir string) bool {
				return exec.Command("git", "-C", dir, "show-ref", "--verify", "--quiet", "refs/heads/intended").Run() == nil
			}
			said := out.(HookOut).Stdout
			if has(repo) {
				t.Fatalf("the branch was made in the card's repository: %s", said)
			}
			if mode == "hook-cwd" && (!has(other) || !strings.Contains(said, "started the card")) {
				t.Fatalf("no card in the repository the command ran in: %s", said)
			}
			if mode == "inline-cd" && (has(other) || !strings.Contains(said, "git -C")) {
				t.Fatalf("a cd was followed or not refused with git -C: %s", said)
			}
		})
	}
}
