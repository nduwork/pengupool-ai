package pool

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nduwork/pengupool-ai/internal/store"
)

// A closed team's lead keeps running; deleting the team keeps the folder it works in (it can still be
// resumed there) and removes the rest of the team's scratch folders.
func TestDeletingAClosedTeamKeepsTheLeadsFolder(t *testing.T) {
	p, st := startPool(t, nil)
	r, err := call(t, p, true, "team.start", map[string]any{"skill_ids": []string{}})
	if err != nil {
		t.Fatal(err)
	}
	out := r.(map[string]any)
	id, lead := out["team_id"].(string), out["lead"].(string)
	s, _ := p.session(lead)
	work := filepath.Join(s.Cwd, "notes.txt")
	if err := os.WriteFile(work, []byte("unfinished"), 0o600); err != nil {
		t.Fatal(err)
	}
	stray := filepath.Join(st.Dir(), "work", id, "old-helper")
	if err := os.MkdirAll(stray, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := call(t, p, true, "team.close", map[string]any{"team_id": id}); err != nil {
		t.Fatal(err)
	}
	if s, ok := p.session(lead); !ok || s.State != "running" {
		t.Fatal("the lead did not stay running")
	}
	if _, err := call(t, p, true, "team.delete", map[string]any{"team_id": id}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(work); err != nil {
		t.Fatalf("the running lead's folder was deleted: %v", err)
	}
	if _, err := os.Stat(stray); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a folder no session uses was kept: %v", err)
	}
}

// With no session left in it, a deleted team's scratch folder goes entirely.
func TestDeletingATeamWithNoSessionLeftRemovesItsFolder(t *testing.T) {
	p, st := startPool(t, nil)
	r, err := call(t, p, true, "team.start", map[string]any{"skill_ids": []string{}})
	if err != nil {
		t.Fatal(err)
	}
	id := r.(map[string]any)["team_id"].(string)
	if _, err := call(t, p, true, "team.close", map[string]any{"team_id": id}); err != nil {
		t.Fatal(err)
	}
	_ = st.Update(func(x *store.State) error { x.Sessions = nil; return nil })
	if _, err := call(t, p, true, "team.delete", map[string]any{"team_id": id}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(st.Dir(), "work", id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the team's folder was kept: %v", err)
	}
}

// A session that works in the team folder itself (a local-skill helper, ungrouped and still running)
// keeps all of it.
func TestDeletingATeamKeepsItsFolderWhenASessionWorksInIt(t *testing.T) {
	p, st := startPool(t, nil)
	r, err := call(t, p, true, "team.start", map[string]any{"skill_ids": []string{}})
	if err != nil {
		t.Fatal(err)
	}
	id := r.(map[string]any)["team_id"].(string)
	dir := filepath.Join(st.Dir(), "work", id)
	work := filepath.Join(dir, "helper-notes.txt")
	if err := os.WriteFile(work, []byte("unfinished"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := call(t, p, true, "team.close", map[string]any{"team_id": id}); err != nil {
		t.Fatal(err)
	}
	_ = st.Update(func(x *store.State) error {
		x.Sessions = []store.Session{{ID: "h1", Name: "local-helper", Cwd: dir, State: "running"}}
		return nil
	})
	if _, err := call(t, p, true, "team.delete", map[string]any{"team_id": id}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(work); err != nil {
		t.Fatalf("the running helper's files were deleted: %v", err)
	}
}

// A helper whose worker could not be stopped is not closed: its session and folder stay, so the close
// can be tried again, and it closes once the worker stops.
func TestClosingAHelperStopsAtAWorkerThatWontStop(t *testing.T) {
	p, _ := startPool(t, nil)
	r, err := call(t, p, true, "team.start", map[string]any{"skill_ids": []string{"sk-res"}, "folder": t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	out := r.(map[string]any)
	id := out["team_id"].(string)
	helper := out["members"].([]teamStartMember)[0].SessionID
	p.testKill = func(string) error { return errors.New("cannot check its worker") }
	_, err = call(t, p, true, "team.close_helper", map[string]any{"team_id": id, "session_id": helper})
	if err == nil || !strings.Contains(err.Error(), "could not be stopped") {
		t.Fatalf("close went on: %v", err)
	}
	s, ok := p.session(helper)
	if !ok {
		t.Fatal("the session record was removed")
	}
	if _, err := os.Stat(s.Cwd); err != nil {
		t.Fatalf("its folder: %v", err)
	}
	d := p.st.State().Domain
	for _, m := range findTeam(&d, id).Members {
		if m.SessionID == helper && m.State != "active" {
			t.Fatalf("member marked %s", m.State)
		}
	}
	p.testKill = func(string) error { return nil }
	if _, err := call(t, p, true, "team.close_helper", map[string]any{"team_id": id, "session_id": helper}); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if _, ok := p.session(helper); ok {
		t.Fatal("still recorded after the retry")
	}
}
