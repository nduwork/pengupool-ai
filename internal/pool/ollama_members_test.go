package pool

import (
	"context"
	"encoding/json"
	"slices"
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
