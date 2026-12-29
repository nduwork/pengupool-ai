package hub

import (
	"os/exec"
	"slices"
	"testing"
	"time"

	"github.com/nduwork/pengupool-ai/internal/protocol"
	"github.com/nduwork/pengupool-ai/internal/session"
	"github.com/nduwork/pengupool-ai/internal/store"
)

// TestAWorkerGoneBeforeSupervisionKeepsHowItEnded: a shutdown SIGTERM can stop a worker before the
// host hears its session.exit, so supervision only finds the pid gone (loseSession). The handshake
// still says how it ended, and the host records that, offered for restore, instead of a plain lost.
func TestAWorkerGoneBeforeSupervisionKeepsHowItEnded(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	h, err := New(Options{Store: st, Executable: "/bin/true", Logf: t.Logf})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	gone := exec.Command("/bin/sh", "-c", "exit 0")
	if err := gone.Run(); err != nil {
		t.Fatalf("dead pid: %v", err)
	}
	pid := gone.Process.Pid
	const id = "session-whose-worker-went-before-supervision"
	code := 143
	ended := time.Now().Add(-time.Second).UTC()
	if err := session.WriteHandshake(session.HandshakePath(st.Dir(), id), session.Handshake{
		SessionID: id, Pid: pid, Socket: session.SocketPath(st.Dir(), id), Protocol: protocol.Version,
		Cols: 80, Rows: 24, ExitCode: &code, EndedAt: ended, Signal: "terminated",
	}); err != nil {
		t.Fatalf("WriteHandshake: %v", err)
	}
	node := st.NodeID() // not inside Update: both take the store's lock
	if err := st.Update(func(s *store.State) error {
		s.Sessions = append(s.Sessions, store.Session{ID: id, NodeID: node, State: stateRunning, Pid: pid})
		return nil
	}); err != nil {
		t.Fatalf("seed record: %v", err)
	}

	if err := h.loseSession(id, workerRef{status: procGone}); err != nil {
		t.Fatalf("loseSession: %v", err)
	}
	got, _ := h.lookup(id)
	if got.State != stateLost || got.ExitCode == nil || *got.ExitCode != code {
		t.Errorf("record = %s(%v), want lost(143)", got.State, got.ExitCode)
	}
	if r := st.State().Restore; !slices.Contains(r, id) {
		t.Errorf("restore list = %v, want %s on it", r, id)
	}
}
