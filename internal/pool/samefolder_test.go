package pool

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/nduwork/pengupool-ai/internal/protocol"
	"github.com/nduwork/pengupool-ai/internal/store"
)

// A second solo session in a folder a live session works in asks first: workspace_busy naming that
// session, and it starts once the owner says start anyway. A session that has exited doesn't count.
func TestASecondSessionInOneFolderAsksFirst(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := New(Options{Store: st, Exe: "pengupool"})
	spawned := 0
	p.testSpawn = func(r spawnReq) (store.Session, error) {
		spawned++
		return store.Session{ID: "s", Harness: r.Harness}, nil
	}
	dir := t.TempDir()
	put := func(state string) {
		if err := st.Update(func(s *store.State) error {
			s.Sessions = []store.Session{{ID: "a", Name: "alpha", Cwd: dir + "/", State: state}}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	launch := func(sameFolder bool) error {
		_, err := p.launch(context.Background(), launchIn{Harness: "claude", Source: sourceIn{Kind: "local", Path: dir}, SameFolder: sameFolder})
		return err
	}

	put("running")
	err = launch(false)
	var pe *protocol.Error
	if !errors.As(err, &pe) || pe.Code != protocol.CodeWorkspaceBusy || !strings.Contains(err.Error(), "alpha is already working in this folder") {
		t.Fatalf("second session in a busy folder: %v", err)
	}
	if spawned != 0 {
		t.Fatal("it started before the owner confirmed")
	}
	if err := launch(true); err != nil || spawned != 1 {
		t.Fatalf("start anyway: err %v, spawned %d", err, spawned)
	}
	put("exited")
	if err := launch(false); err != nil || spawned != 2 {
		t.Fatalf("a folder whose session exited: err %v, spawned %d", err, spawned)
	}
	// Still starting (its worker hasn't answered, so the record isn't running yet): the folder is busy too.
	mark := &startMark{id: "b", cwd: dir, name: "beta"}
	p.starting.Store(mark, true)
	if err := launch(false); err == nil || !strings.Contains(err.Error(), "beta is already working in this folder") || spawned != 2 {
		t.Fatalf("a session starting there: err %v, spawned %d", err, spawned)
	}
	p.starting.Delete(mark)
}
