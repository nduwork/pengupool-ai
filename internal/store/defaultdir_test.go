package store

import (
	"os"
	"path/filepath"
	"testing"
)

// The store is ~/.pengupool-ai on a fresh install; a store already in ~/.pengupool-ai/v2 (its
// state.json) stays where it is; PENGUPOOL_HOME still wins. All in a throwaway HOME.
func TestDefaultDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PENGUPOOL_HOME", "")
	base := filepath.Join(home, ".pengupool-ai")
	if got := DefaultDir(); got != base {
		t.Fatalf("fresh home: %s, want %s", got, base)
	}
	os.MkdirAll(filepath.Join(base, "v2", "logs"), 0o700) // a folder without a store is not one
	if got := DefaultDir(); got != base {
		t.Fatalf("v2 without state.json: %s, want %s", got, base)
	}
	os.WriteFile(filepath.Join(base, "v2", "state.json"), []byte("{}"), 0o600)
	if got := DefaultDir(); got != filepath.Join(base, "v2") {
		t.Fatalf("existing v2 store: %s", got)
	}
	if !IsHomeDefault(filepath.Join(base, "v2")) || IsHomeDefault(base) {
		t.Fatal("IsHomeDefault does not follow DefaultDir")
	}
	// The choice sticks (#172 review): state.json moved aside (as ErrCorrupt suggests) leaves config.json,
	// still a store; a store in ~/.pengupool-ai wins over a v2 an older build makes later.
	os.Rename(filepath.Join(base, "v2", "state.json"), filepath.Join(base, "v2", "state.json.moved"))
	os.WriteFile(filepath.Join(base, "v2", "config.json"), []byte("{}"), 0o600)
	if got := DefaultDir(); got != filepath.Join(base, "v2") {
		t.Fatalf("v2 with state.json moved aside: %s", got)
	}
	os.WriteFile(filepath.Join(base, "config.json"), []byte("{}"), 0o600)
	if got := DefaultDir(); got != base {
		t.Fatalf("a store in ~/.pengupool-ai beside a later v2: %s, want %s", got, base)
	}
	t.Setenv("PENGUPOOL_HOME", filepath.Join(home, "elsewhere"))
	if got := DefaultDir(); got != filepath.Join(home, "elsewhere", "v2") {
		t.Fatalf("PENGUPOOL_HOME: %s", got)
	}
}
