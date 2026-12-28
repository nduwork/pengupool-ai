package pool

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nduwork/pengupool-ai/internal/harness"
	"github.com/nduwork/pengupool-ai/internal/protocol"
	"github.com/nduwork/pengupool-ai/internal/store"
)

func exitCode(n int) *int { return &n }

// After a shutdown the harness is exited 143 (SIGTERM). Restart all resumes those, lost sessions,
// and every supported agent; it leaves a normal exit, a closed session, a shell, and another host.
func TestRestartAllResumesShutdownExits(t *testing.T) {
	rp := newRelaunchPool(t, nil, nil)
	shortRestart(t, rp.Pool, 20*time.Millisecond, 0)
	_ = rp.st.Update(func(x *store.State) error {
		x.Nodes = append(x.Nodes, store.Node{ID: "nd-remote", Name: "box", Kind: "ssh"})
		return nil
	})
	dirs := map[string]string{}
	killed := 143
	for _, s := range []store.Session{
		{ID: "claudeaaaaaa", Name: "claude", Harness: harness.Claude, State: "exited", Status: "ended", ExitCode: &killed, ConvID: "c-claude"},
		{ID: "grokaaaaaaaa", Name: "grok", Harness: harness.Grok, State: "exited", Status: "ended", ExitCode: &killed, ConvID: "c-grok"},
		{ID: "codexaaaaaaa", Name: "codex", Harness: harness.Codex, State: "exited", Status: "ended", ExitCode: &killed, ConvID: "c-codex"},
		{ID: "piaaaaaaaaaa", Name: "pi", Harness: harness.Pi, State: "lost", ConvID: "c-pi"},
		{ID: "ompaaaaaaaaa", Name: "omp", Harness: harness.OMP, State: "exited", Status: "ended", ConvID: "c-omp"}, // kill with no code
		{ID: "liveaaaaaaaa", Name: "live", Harness: harness.Claude, State: "running", Status: "idle", ConvID: "c-live"},
		{ID: "doneaaaaaaaa", Name: "done", Harness: harness.Claude, State: "exited", Status: "ended", ExitCode: exitCode(0), ConvID: "c-done"},
		{ID: "failaaaaaaaa", Name: "fail", Harness: harness.Claude, State: "exited", Status: "ended", ExitCode: exitCode(1), ConvID: "c-fail"},
		{ID: "shaaaaaaaaaa", Name: "sh", Harness: harness.Shell, State: "exited", Status: "ended", ExitCode: &killed},
		{ID: "remoteaaaaaa", Name: "remote", Harness: harness.Claude, State: "exited", Status: "ended", ExitCode: &killed, NodeID: "nd-remote", ConvID: "c-remote"},
	} {
		s.Cwd = t.TempDir()
		dirs[s.ID] = s.Cwd
		rp.add(t, s)
	}
	got, err := ownerRPC(rp.Pool, "run.restartAll", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	items := got.([]restartItem)
	queued := map[string]bool{}
	for _, it := range items {
		queued[it.SessionID] = true
	}
	for _, id := range []string{"claudeaaaaaa", "grokaaaaaaaa", "codexaaaaaaa", "piaaaaaaaaaa", "ompaaaaaaaaa", "liveaaaaaaaa"} {
		if !queued[id] {
			t.Fatalf("%s was not queued: %+v", id, items)
		}
	}
	for _, id := range []string{"doneaaaaaaaa", "failaaaaaaaa", "shaaaaaaaaaa", "remoteaaaaaa"} {
		if queued[id] {
			t.Fatalf("%s was queued", id)
		}
	}
	for _, id := range []string{"claudeaaaaaa", "grokaaaaaaaa", "codexaaaaaaa", "piaaaaaaaaaa", "ompaaaaaaaaa", "liveaaaaaaaa"} {
		waitItem(t, rp.Pool, id, "resumed")
	}
	waitRestartIdle(t, rp.Pool)
	if rp.killed("claudeaaaaaa") != 0 || rp.killed("liveaaaaaaaa") != 1 {
		t.Fatalf("kills: exited %d live %d", rp.killed("claudeaaaaaa"), rp.killed("liveaaaaaaaa"))
	}
	if r := rp.spawnsOf("claudeaaaaaa"); len(r) != 1 || r[0].Resume != "c-claude" || r[0].Cwd != dirs["claudeaaaaaa"] {
		t.Fatalf("claude spawned %+v", r)
	}
	if r := rp.spawnsOf("liveaaaaaaaa"); len(r) != 1 || r[0].Resume != "c-live" {
		t.Fatalf("live spawned %+v", r)
	}
	if s, _ := rp.session("doneaaaaaaaa"); s.State != "exited" {
		t.Fatalf("normal exit was restarted: %+v", s)
	}
	if _, err := ownerRPC(rp.Pool, "run.restartAll", map[string]any{"session_id": "doneaaaaaaaa"}); codeOf(err) != protocol.CodeInvalidArgument {
		t.Fatalf("named normal exit: %v", err)
	}
}

// A session that comes back to running while it waits is stopped and started once: Restart all
// never starts a second worker beside a live one.
func TestRestartAllLeavesALiveSessionAlone(t *testing.T) {
	rp := newRelaunchPool(t, nil, nil)
	shortRestart(t, rp.Pool, 20*time.Millisecond, 0)
	killed := 143
	hold := make(chan struct{})
	rp.testBeforeStop = func(id string) {
		if id == "liveaaaaaaaa" {
			<-hold
		}
	}
	rp.add(t, store.Session{ID: "liveaaaaaaaa", Name: "live", Harness: harness.Claude, State: "running", Status: "idle", ConvID: "c1", Cwd: t.TempDir()})
	rp.add(t, store.Session{ID: "backaaaaaaaa", Name: "back", Harness: harness.Claude, State: "exited", Status: "ended", ExitCode: &killed, ConvID: "c", Cwd: t.TempDir()})
	if _, err := ownerRPC(rp.Pool, "run.restartAll", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	waitItem(t, rp.Pool, "liveaaaaaaaa", "restarting")
	rp.setSession("backaaaaaaaa", func(x *store.Session) { x.State, x.Status, x.ExitCode = "running", "idle", nil })
	close(hold)
	waitItem(t, rp.Pool, "liveaaaaaaaa", "resumed")
	waitItem(t, rp.Pool, "backaaaaaaaa", "resumed")
	if rp.killed("backaaaaaaaa") != 1 || len(rp.spawnsOf("backaaaaaaaa")) != 1 {
		t.Fatalf("back: kills %d spawns %d, want one stop and one start", rp.killed("backaaaaaaaa"), len(rp.spawnsOf("backaaaaaaaa")))
	}
}

// One resume that fails does not keep the others from restarting.
func TestRestartAllContinuesAfterAFailedResume(t *testing.T) {
	rp := newRelaunchPool(t, nil, nil)
	shortRestart(t, rp.Pool, 20*time.Millisecond, 0)
	killed := 143
	rp.testSpawn = func(r spawnReq) (store.Session, error) {
		if r.ID == "badaaaaaaaaa" {
			return store.Session{}, errors.New("the agent is broken")
		}
		s := store.Session{ID: r.ID, Name: r.Name, Harness: r.Harness, Cwd: r.Cwd, State: "running", Status: "idle"}
		err := rp.st.Update(func(x *store.State) error {
			if i := sessionIndex(x, s.ID); i >= 0 {
				x.Sessions[i] = s
			} else {
				x.Sessions = append(x.Sessions, s)
			}
			return nil
		})
		rp.mu.Lock()
		rp.reqs = append(rp.reqs, r)
		rp.mu.Unlock()
		return s, err
	}
	rp.add(t, store.Session{ID: "badaaaaaaaaa", Name: "bad", Harness: harness.Claude, State: "exited", Status: "ended", ExitCode: &killed, ConvID: "c1", Cwd: t.TempDir()})
	rp.add(t, store.Session{ID: "goodaaaaaaaa", Name: "good", Harness: harness.Grok, State: "exited", Status: "ended", ExitCode: &killed, ConvID: "c2", Cwd: t.TempDir()})
	if _, err := ownerRPC(rp.Pool, "run.restartAll", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	bad := waitItem(t, rp.Pool, "badaaaaaaaaa", "failed")
	waitItem(t, rp.Pool, "goodaaaaaaaa", "resumed")
	waitRestartIdle(t, rp.Pool)
	if bad.Reason == "" {
		t.Fatalf("failed without a reason: %+v", bad)
	}
}

func TestSignalExit(t *testing.T) {
	killed := 143
	zero := 0
	for _, c := range []struct {
		s    store.Session
		want bool
	}{
		{store.Session{State: "lost"}, true},
		{store.Session{State: "exited", ExitCode: &killed}, true},
		{store.Session{State: "exited"}, true},
		{store.Session{State: "exited", ExitCode: &zero}, false},
		{store.Session{State: "running"}, false},
	} {
		if got := signalExit(c.s); got != c.want {
			t.Errorf("%+v: %v, want %v", c.s, got, c.want)
		}
	}
}

func TestRestartAllNamedShutdownExit(t *testing.T) {
	rp := newRelaunchPool(t, nil, nil)
	shortRestart(t, rp.Pool, 20*time.Millisecond, 0)
	killed := 143
	rp.add(t, store.Session{ID: "namedaaaaaaa", Name: "named", Harness: harness.Claude, State: "exited", Status: "ended", ExitCode: &killed, ConvID: "c", Cwd: t.TempDir()})
	got, err := ownerRPC(rp.Pool, "run.restartAll", map[string]any{"session_id": "namedaaaaaaa"})
	if err != nil || len(got.([]restartItem)) != 1 {
		t.Fatalf("%v %+v", err, got)
	}
	waitItem(t, rp.Pool, "namedaaaaaaa", "resumed")
}

// Closing a session forgets it, so Restart all cannot bring it back.
func TestRestartAllSkipsAClosedSession(t *testing.T) {
	rp := newRelaunchPool(t, nil, nil)
	shortRestart(t, rp.Pool, 20*time.Millisecond, 0)
	killed := 143
	rp.add(t, store.Session{ID: "goneaaaaaaaa", Name: "gone", Harness: harness.Claude, State: "exited", Status: "ended", ExitCode: &killed, ConvID: "c", Cwd: t.TempDir()})
	if _, err := rp.forget(context.Background(), sessionIn{SessionID: "goneaaaaaaaa"}); err != nil {
		t.Fatal(err)
	}
	got, err := ownerRPC(rp.Pool, "run.restartAll", map[string]any{})
	if err != nil || len(got.([]restartItem)) != 0 {
		t.Fatalf("%v %+v", err, got)
	}
}
