package pool

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nduwork/pengupool-ai/internal/gateway"
	"github.com/nduwork/pengupool-ai/internal/protocol"
	"github.com/nduwork/pengupool-ai/internal/store"
)

// Claude Code (Ollama) is pickable wherever an agent is: starting a team, adding a helper, approving
// a member's add request, starting a helper alone. Each starts through the Ollama launcher, and a
// resume keeps it. Spawns are recorded, not run: no Ollama and no real store are touched.
func TestMembersStartOnOllama(t *testing.T) {
	p, st := startPool(t, nil)
	base := p.testSpawn
	var vias []string
	p.testSpawn = func(r spawnReq) (store.Session, error) {
		vias = append(vias, r.Via)
		s, err := base(r)
		if err == nil { // the hub's Decorate records the launcher on the session; the fake spawn does it here
			_ = st.Update(func(x *store.State) error {
				if i := sessionIndex(x, s.ID); i >= 0 {
					x.Sessions[i].Via = r.Via
				}
				return nil
			})
		}
		return s, err
	}
	allOllama := func(what string, n int) {
		t.Helper()
		if len(vias) != n || slices.ContainsFunc(vias, func(v string) bool { return v != ViaOllama }) {
			t.Fatalf("%s: launched via %q, want %d through Ollama", what, vias, n)
		}
		vias = nil
	}
	ctx := context.Background()

	r, err := call(t, p, true, "team.start", map[string]any{"skill_ids": []string{"sk-res"}, "folder": t.TempDir(), "harness": "claude", "via": ViaOllama})
	if err != nil {
		t.Fatal(err)
	}
	out := r.(map[string]any)
	teamID, lead := out["team_id"].(string), out["lead"].(string)
	allOllama("team.start (the lead and its helper)", 2)

	if _, err := p.placeHelperRPC(ctx, placeIn{TeamID: teamID, SkillID: "sk-rev", Harness: "claude", Via: ViaOllama}); err != nil {
		t.Fatal(err)
	}
	allOllama("adding a helper", 1)

	if _, err := p.teamRequest(ctx, requestIn{SessionID: lead, Op: "add", SkillID: "sk-res", Assignment: "a second look"}); err != nil {
		t.Fatal(err)
	}
	d := st.State().Domain
	i := slices.IndexFunc(d.Approvals, func(a protocol.Approval) bool { return a.Kind == "formation" && a.State == "pending" })
	if i < 0 {
		t.Fatalf("no pending add request: %+v", d.Approvals)
	}
	raw, _ := json.Marshal(decideIn{ID: d.Approvals[i].ID, Decision: "approve", Harness: "claude", Via: ViaOllama})
	if _, err := p.approvalDecide(ctx, gateway.Caller{}, raw); err != nil {
		t.Fatal(err)
	}
	allOllama("approving a member's add request", 1)

	res, err := p.launch(ctx, launchIn{Harness: "claude", Via: ViaOllama, SkillID: "sk-rev"})
	if err != nil {
		t.Fatal(err)
	}
	allOllama("starting a helper alone", 1)

	id := res.(protocol.SessionView).ID
	s, _ := p.session(id)
	if s.Via != ViaOllama {
		t.Fatalf("session records via %q", s.Via)
	}
	if _, err := p.relaunch(ctx, s, ""); err != nil {
		t.Fatal(err)
	}
	allOllama("resuming it", 1)
}

// The owner adds a builder on Claude Code (Ollama): its spawn goes through Ollama too.
func TestBuilderStartsOnOllama(t *testing.T) {
	p := testPool(t)
	repo := t.TempDir()
	gitIn(t, repo, "init", "-q", "-b", "main")
	gitIn(t, repo, "commit", "-q", "--allow-empty", "-m", "base")
	free := filepath.Join(t.TempDir(), "free")
	gitIn(t, repo, "worktree", "add", "-q", "-b", "picked", free)
	var vias []string
	p.testSpawn = func(r spawnReq) (store.Session, error) {
		vias = append(vias, r.Via)
		return store.Session{ID: r.ID, Name: r.Name, Cwd: r.Cwd, TeamID: r.TeamID}, nil
	}
	_ = p.update(func(st *store.State) error {
		st.Domain.Repos = append(st.Domain.Repos, protocol.Repo{ID: "r1", Name: "app", Path: repo, Git: true})
		st.Domain.Teams = append(st.Domain.Teams, protocol.Team{ID: "team1", Name: "build", State: "active", RepoID: "r1", Members: []protocol.Member{{SessionID: "lead", Name: "lead", Role: "main", State: "active"}}})
		return nil
	})
	change := map[string]any{"op": "add", "repo_id": "r1", "folder": free, "harness": "claude", "via": ViaOllama}
	if _, err := call(t, p, true, "team.formation", map[string]any{"team_id": "team1", "change": change}); err != nil {
		t.Fatal(err)
	}
	if len(vias) != 1 || vias[0] != ViaOllama {
		t.Fatalf("builder launched via %q", vias)
	}
}

// The launcher is only ever the owner's pick: a member's add request can't carry one, an approval
// without one starts the plain agent, and an agent can't call the owner's launches at all.
func TestAgentsCannotPickOllama(t *testing.T) {
	p, st := startPool(t, nil)
	base := p.testSpawn
	var vias []string
	p.testSpawn = func(r spawnReq) (store.Session, error) {
		vias = append(vias, r.Via)
		return base(r)
	}
	r, err := call(t, p, true, "team.start", map[string]any{"skill_ids": []string{}, "harness": "claude"})
	if err != nil {
		t.Fatal(err)
	}
	out := r.(map[string]any)
	teamID, lead := out["team_id"].(string), out["lead"].(string)
	vias = nil
	raw, _ := json.Marshal(map[string]any{"session_id": lead, "op": "add", "skill_id": "sk-res", "assignment": "look", "via": ViaOllama})
	var in requestIn
	_ = json.Unmarshal(raw, &in) // what the host reads of it: requestIn has no launcher
	if _, err := p.teamRequest(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	d := st.State().Domain
	i := slices.IndexFunc(d.Approvals, func(a protocol.Approval) bool { return a.Kind == "formation" && a.State == "pending" })
	if i < 0 || d.Approvals[i].Change.Via != "" {
		t.Fatalf("request %+v", d.Approvals)
	}
	// Even a proposal that somehow carries a launcher starts the plain agent unless the owner picks one.
	_ = p.update(func(st *store.State) error { st.Domain.Approvals[i].Change.Via = ViaOllama; return nil })
	ok, _ := json.Marshal(decideIn{ID: d.Approvals[i].ID, Decision: "approve"})
	if _, err := p.approvalDecide(context.Background(), gateway.Caller{}, ok); err != nil {
		t.Fatal(err)
	}
	if len(vias) != 1 || vias[0] != "" {
		t.Fatalf("approved without a launcher, started via %q", vias)
	}
	for typ, params := range map[string]any{
		"team.start":     map[string]any{"skill_ids": []string{}, "harness": "claude", "via": ViaOllama},
		"team.formation": map[string]any{"team_id": teamID, "change": map[string]any{"op": "add", "skill_id": "sk-rev", "harness": "claude", "via": ViaOllama}},
		"session.launch": map[string]any{"skill_id": "sk-rev", "harness": "claude", "via": ViaOllama},
	} {
		if _, err := call(t, p, false, typ, params); err == nil || !strings.Contains(err.Error(), "forbidden") {
			t.Errorf("an agent's %s with via: %v", typ, err)
		}
	}
}
