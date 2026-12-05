package node

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nduwork/pengupool-ai/internal/store"
)

// The macOS host binary is arm64 only: an Intel Mac SSH host is refused plainly.
func TestBinaryForMac(t *testing.T) {
	m := &Manager{bin: "/app/bin/pengupool"}
	if p, err := m.binaryFor("Darwin arm64"); err != nil || p != m.bin {
		t.Fatalf("Apple Silicon: %q %v", p, err)
	}
	if _, err := m.binaryFor("Darwin x86_64"); err == nil || err.Error() != "PenguPool's macOS host runs on Apple Silicon only" {
		t.Fatalf("Intel: %v", err)
	}
}

// A node's scripts decide the store as store.DefaultDir does: the same function as
// scripts/lib/store-dir.sh, verbatim, and the same answer in every case.
func TestStoreDirShMatchesTheScript(t *testing.T) {
	lib, err := os.ReadFile(filepath.Join("..", "..", "scripts", "lib", "store-dir.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(lib), storeDirSh+"\n") {
		t.Fatal("storeDirSh is not scripts/lib/store-dir.sh's store_dir")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	check := func(name string) {
		t.Helper()
		out, err := exec.Command("sh", "-c", storeDirSh+"\nstore_dir").Output()
		if got, want := strings.TrimSpace(string(out)), store.DefaultDir(); err != nil || got != want {
			t.Fatalf("%s: store_dir %q %v, store.DefaultDir %q", name, got, err, want)
		}
	}
	t.Setenv("PENGUPOOL_HOME", "")
	check("fresh home")
	os.MkdirAll(filepath.Join(home, ".pengupool-ai", "v2"), 0o700)
	check("empty v2")
	os.MkdirAll(filepath.Join(home, ".pengupool-ai", "v2", "state.json"), 0o700)
	check("state.json a folder")
	os.Remove(filepath.Join(home, ".pengupool-ai", "v2", "state.json"))
	os.WriteFile(filepath.Join(home, ".pengupool-ai", "v2", "state.json.bak"), []byte("{}"), 0o600)
	check("v2 with only the backup")
	os.WriteFile(filepath.Join(home, ".pengupool-ai", "v2", "state.json"), []byte("{}"), 0o600)
	check("existing v2 store")
	os.WriteFile(filepath.Join(home, ".pengupool-ai", "state.json"), []byte("{}"), 0o600)
	check("a store in ~/.pengupool-ai beside v2")
	t.Setenv("PENGUPOOL_HOME", filepath.Join(home, "x"))
	check("PENGUPOOL_HOME")
	t.Setenv("PENGUPOOL_HOME", filepath.Join(home, "x")+"/")
	check("PENGUPOOL_HOME with a trailing slash")
}
