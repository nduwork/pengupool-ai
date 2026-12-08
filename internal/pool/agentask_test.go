package pool

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nduwork/pengupool-ai/internal/gateway"
	"github.com/nduwork/pengupool-ai/internal/protocol"
	"github.com/nduwork/pengupool-ai/internal/store"
)

// An agent's ask: the owner answers it in the app, and the waiting agent gets the answer as data.
// Nobody else answers it, and a second answer is refused.
func TestAgentAsk(t *testing.T) {
	p, _, _ := gateTeam(t)
	ctx := context.Background()
	const id, other = "leadaaaaaaaa", "webaaaaaaaaa"
	ask := func(q string, opts ...string) string {
		t.Helper()
		res, err := p.agentAsk(ctx, agentAskIn{SessionID: id, Question: q, Options: opts})
		if err != nil {
			t.Fatal(err)
		}
		return res.(map[string]string)["id"]
	}
	answer := func(askID, text string) error {
		raw, _ := json.Marshal(map[string]string{"id": askID, "answer": text})
		_, err := p.RPC(ctx, gateway.Caller{Owner: true}, "ask.answer", raw)
		return err
	}

	// An option, while the agent waits.
	a1 := ask("Which database for the cache?", "Postgres", "SQLite")
	if a, _ := p.approval(a1); strings.Join(a.Options, ",") != "Postgres,SQLite" {
		t.Fatalf("options = %q", a.Options)
	}
	if res, _ := p.askWait(ctx, askWaitIn{SessionID: id, ID: a1}); res.(map[string]string)["pending"] != a1 {
		t.Fatalf("unanswered wait = %+v", res)
	}
	done := make(chan map[string]string)
	go func() {
		res, err := p.askWait(ctx, askWaitIn{SessionID: id, ID: a1, Wait: 10})
		if err != nil {
			t.Error(err)
		}
		r, _ := res.(map[string]string)
		done <- r
	}()
	time.Sleep(100 * time.Millisecond)
	if err := answer(a1, " "); protocol.CodeOf(err) != protocol.CodeInvalidArgument {
		t.Fatalf("empty answer: %v", err)
	}
	if err := answer(a1, "SQLite"); err != nil {
		t.Fatal(err)
	}
	if r := <-done; r["answer"] != "SQLite" || r["by"] != "owner" {
		t.Fatalf("wait = %+v", r)
	}
	if err := answer(a1, "Postgres"); protocol.CodeOf(err) != protocol.CodeConflict {
		t.Fatalf("second answer: %v", err)
	}

	// The owner's own words, in the app, with nothing waiting: a notice brings it to the agent.
	a2 := ask("Ship it tonight?")
	raw, _ := json.Marshal(map[string]string{"id": a2, "answer": "Tomorrow morning, after the review."})
	if _, err := p.RPC(ctx, gateway.Caller{Unix: true}, "ask.answer", raw); protocol.CodeOf(err) != protocol.CodeForbidden {
		t.Fatalf("an agent answered: %v", err)
	}
	if _, err := p.RPC(ctx, gateway.Caller{Owner: true}, "ask.answer", raw); err != nil {
		t.Fatal(err)
	}
	if res, err := p.askWait(ctx, askWaitIn{SessionID: id, ID: a2}); err != nil || res.(map[string]string)["by"] != "owner" {
		t.Fatalf("answered wait = %+v %v", res, err)
	}
	noticed := false
	for _, m := range p.st.State().Domain.Messages {
		noticed = noticed || m.To == id && strings.Contains(m.Text, "Tomorrow morning")
	}
	if !noticed {
		t.Fatal("no notice for an answer nobody waited for")
	}

	// Another session never waits on it, and a session not running never asks.
	if _, err := p.askWait(ctx, askWaitIn{SessionID: other, ID: a2}); protocol.CodeOf(err) != protocol.CodeNotFound {
		t.Fatalf("another session waited: %v", err)
	}
	_ = p.st.Update(func(s *store.State) error { s.Sessions[sessionIndex(s, other)].State = "exited"; return nil })
	if _, err := p.agentAsk(ctx, agentAskIn{SessionID: other, Question: "?"}); protocol.CodeOf(err) != protocol.CodeForbidden {
		t.Fatalf("an exited session asked: %v", err)
	}
}

// An ask the owner leaves unanswered expires: its waiter is told to go on with a safe default, an
// agent not waiting gets a notice, and a late answer is refused (quietly in the app).
func TestAgentAskExpiry(t *testing.T) {
	p, _, _ := gateTeam(t)
	ctx := context.Background()
	const id = "leadaaaaaaaa"
	age := func(a string) {
		_ = p.st.Update(func(s *store.State) error { // asked longer ago than the owner has to answer
			for i := range s.Domain.Approvals {
				if s.Domain.Approvals[i].ID == a {
					s.Domain.Approvals[i].CreatedAt = time.Now().Add(-askExpiry - time.Minute).UTC().Format(time.RFC3339)
				}
			}
			return nil
		})
	}
	ask := func(q string) string {
		t.Helper()
		res, err := p.agentAsk(ctx, agentAskIn{SessionID: id, Question: q})
		if err != nil {
			t.Fatal(err)
		}
		return res.(map[string]string)["id"]
	}

	waited := ask("Waited on?")
	age(waited)
	res, err := p.askWait(ctx, askWaitIn{SessionID: id, ID: waited, Wait: 5})
	if err != nil || !strings.Contains(res.(map[string]string)["expired"], "safe default") {
		t.Fatalf("expired wait = %+v %v", res, err)
	}

	quiet := ask("Nobody waiting?")
	age(quiet)
	p.expireStaleAsks(time.Now())
	if a, _ := p.approval(quiet); a.State != "expired" {
		t.Fatalf("stale ask after the sweep = %+v", a)
	}
	notices := 0
	for _, m := range p.st.State().Domain.Messages {
		if m.To == id && strings.Contains(m.Text, "expired") {
			notices++
		}
	}
	if notices != 1 {
		t.Fatalf("%d expiry notices; want 1, for the ask nobody waited on", notices)
	}
	raw, _ := json.Marshal(map[string]string{"id": quiet, "answer": "late"})
	if res, err := p.RPC(ctx, gateway.Caller{Owner: true}, "ask.answer", raw); err != nil || res.(map[string]string)["expired"] == "" {
		t.Fatalf("late answer in the app = %+v %v", res, err)
	}
}

// A wait that went (the agent's shell tool stopped the CLI) leaves no grace: the answer comes as a
// notice. At most 3 asks wait per session, and an ask whose session ended expires.
func TestAgentAskLimits(t *testing.T) {
	p, _, _ := gateTeam(t)
	ctx := context.Background()
	const id = "leadaaaaaaaa"
	ask := func(q string) (string, error) {
		res, err := p.agentAsk(ctx, agentAskIn{SessionID: id, Question: q})
		if err != nil {
			return "", err
		}
		return res.(map[string]string)["id"], nil
	}
	a1, _ := ask("one?")
	wctx, cancel := context.WithCancel(ctx)
	go func() { time.Sleep(100 * time.Millisecond); cancel() }()
	if _, err := p.askWait(wctx, askWaitIn{SessionID: id, ID: a1, Wait: 10}); err == nil {
		t.Fatal("a cancelled wait returned")
	}
	if _, err := p.answerAsk(a1, "yes", "owner"); err != nil {
		t.Fatal(err)
	}
	noticed := false
	for _, m := range p.st.State().Domain.Messages {
		noticed = noticed || m.To == id && strings.Contains(m.Text, a1)
	}
	if !noticed {
		t.Fatal("the answer after a gone wait reached nobody")
	}

	for _, q := range []string{"two?", "three?", "four?"} {
		if _, err := ask(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ask("five?"); protocol.CodeOf(err) != protocol.CodeConflict {
		t.Fatalf("a fourth pending ask: %v", err)
	}

	// Nobody answers an ask whose session stopped: it expires instead.
	pending := ""
	for _, a := range p.st.State().Domain.Approvals {
		if a.Kind == "ask" && a.State == "pending" && a.SessionID == id {
			pending = a.ID
		}
	}
	_ = p.st.Update(func(s *store.State) error { s.Sessions[sessionIndex(s, id)].State = "exited"; return nil })
	if _, err := p.answerAsk(pending, "late", "owner"); protocol.CodeOf(err) != protocol.CodeConflict {
		t.Fatalf("answered a stopped session's ask: %v", err)
	}
	if a, _ := p.approval(pending); a.State != "expired" {
		t.Fatalf("stopped session's ask = %+v", a)
	}
	_ = p.st.Update(func(s *store.State) error { s.Sessions[sessionIndex(s, "webaaaaaaaaa")].Harness = "claude"; return nil })
	// Duplicate choices are one; resuming a session ends what it asked before.
	res, err := p.agentAsk(ctx, agentAskIn{SessionID: "webaaaaaaaaa", Question: "pick", Options: []string{"A", "A", " B "}})
	if err != nil {
		t.Fatal(err)
	}
	web, _ := p.approval(res.(map[string]string)["id"])
	if strings.Join(web.Options, ",") != "A,B" {
		t.Fatalf("options = %q", web.Options)
	}
	p.expireAsks("webaaaaaaaaa")
	if a, _ := p.approval(web.ID); a.State != "expired" {
		t.Fatalf("resumed session's ask = %+v", a)
	}
	if _, err := p.agentAsk(ctx, agentAskIn{SessionID: "webaaaaaaaaa", Question: "web?"}); err != nil {
		t.Fatal(err)
	}
	for _, a := range p.st.State().Domain.Approvals {
		if a.Kind == "ask" && a.SessionID == id && a.State == "pending" {
			t.Fatalf("an ask outlived its session: %+v", a)
		}
	}
}
