package hub

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nduwork/pengupool-ai/internal/protocol"
	"github.com/nduwork/pengupool-ai/internal/session"
	"github.com/nduwork/pengupool-ai/internal/store"
)

// TestPsFailureIsNotAForeignWorker is the identity rule that has no happy path to test: when the
// process table cannot be read, a pid is unknown — never "not ours". Nothing may be removed and
// nothing may be signalled on a look that failed, or a broken ps would cost a live worker its socket.
func TestPsFailureIsNotAForeignWorker(t *testing.T) {
	// A process table that can't be read, the way a broken or missing ps (or an unreadable /proc) is.
	old := psField
	psField = func(int, string) (string, error) { return "", errors.New("the process table can't be read") }
	t.Cleanup(func() { psField = old })

	storeDir := t.TempDir()
	st, err := store.Open(storeDir)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	const id = "session-whose-process-table-cannot-be-read"
	handle := session.HandshakePath(storeDir, id)
	if err := session.WriteHandshake(handle, session.Handshake{
		SessionID: id, Pid: os.Getpid(), Socket: session.SocketPath(storeDir, id),
		Protocol: protocol.Version, Cols: 80, Rows: 24,
	}); err != nil {
		t.Fatalf("WriteHandshake: %v", err)
	}
	nodeID := st.NodeID()
	if err := st.Update(func(s *store.State) error {
		s.Sessions = append(s.Sessions, store.Session{
			ID: id, NodeID: nodeID, Name: "unreadable", Cwd: t.TempDir(), State: stateRunning,
			Pid: os.Getpid(), Cols: 80, Rows: 24, StartedAt: time.Now().UTC(),
		})
		return nil
	}); err != nil {
		t.Fatalf("seed record: %v", err)
	}

	h, err := New(Options{Store: st, Executable: "/bin/true"})
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	defer h.Close()

	if chk := h.checkWorker(os.Getpid(), id, time.Time{}); chk.status != procUnknown {
		t.Errorf("a failed ps was read as %q (%s), want unknown", chk.status, chk.detail)
	}
	if err := h.Kill(context.Background(), id); protocol.CodeOf(err) != protocol.CodeUnavailable {
		t.Errorf("Kill = %v, want unavailable: it must refuse rather than guess", err)
	}
	if got, ok := h.lookup(id); !ok || got.State != stateRunning {
		t.Errorf("the record was settled on an unreadable process table: %+v", got)
	}
	if _, err := os.Stat(handle); err != nil {
		t.Errorf("the handshake was removed without proof the worker is gone: %v", err)
	}
}

// A program that exits at once takes its worker with it before the hub reads the handshake: the
// error names the program's exit code, which the worker leaves in its handshake file on the way out.
func TestWaitHandshakeNamesTheExitCodeOfAProgramThatExitsAtOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.json")
	exited := make(chan error, 1)
	go func() {
		time.Sleep(50 * time.Millisecond)
		code := 3
		if err := session.WriteHandshake(path, session.Handshake{SessionID: "s", Pid: 4242, ExitCode: &code}); err != nil {
			t.Error(err)
		}
		exited <- nil
	}()
	_, err := (&Hub{}).waitHandshake(context.Background(), path, 4242, exited)
	if err == nil || !strings.Contains(err.Error(), "it exited right after starting (exit code 3)") {
		t.Fatalf("waitHandshake: %v", err)
	}

	// The poll can read the exit-code handshake before the exit itself is seen: still the same
	// error, never a handshake for a session whose program already ended.
	path = filepath.Join(t.TempDir(), "early.json")
	code := 3
	if err := session.WriteHandshake(path, session.Handshake{SessionID: "s", Pid: 4242, ExitCode: &code}); err != nil {
		t.Fatal(err)
	}
	_, err = (&Hub{}).waitHandshake(context.Background(), path, 4242, make(chan error))
	if err == nil || !strings.Contains(err.Error(), "it exited right after starting (exit code 3)") {
		t.Fatalf("waitHandshake with the exit code already written: %v", err)
	}

	// No handshake at all, and a worker that exited cleanly: no "<nil>" in the message.
	exited <- nil
	_, err = (&Hub{}).waitHandshake(context.Background(), filepath.Join(t.TempDir(), "none.json"), 4242, exited)
	if err == nil || strings.Contains(err.Error(), "<nil>") {
		t.Fatalf("waitHandshake without a handshake: %v", err)
	}
}

// A worker on a slow or busy machine records its start seconds after the exec ps reports: still
// ours. A start recorded before the process existed, or long after, is another process's.
func TestAWorkerThatStartedSlowlyIsStillOurs(t *testing.T) {
	exec := time.Date(2026, 12, 14, 10, 48, 34, 0, time.Local) // ps: whole seconds
	for _, late := range []time.Duration{0, 400 * time.Millisecond, 2500 * time.Millisecond, 9 * time.Second} {
		if !sameStartTime(exec, exec.Add(late)) {
			t.Errorf("a worker that recorded its start %v after its exec was taken for a reused pid", late)
		}
	}
	if !sameStartTime(exec, exec.Add(-900*time.Millisecond)) {
		t.Error("ps's whole second against the recorded instant")
	}
	for _, off := range []time.Duration{-3 * time.Second, -time.Hour, 30 * time.Second, 24 * time.Hour} {
		if sameStartTime(exec, exec.Add(off)) {
			t.Errorf("a start recorded %v from the process's own passed as the same process", off)
		}
	}
}
