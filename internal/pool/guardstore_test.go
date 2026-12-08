package pool

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/nduwork/pengupool-ai/internal/store"
)

// The store guard judges a file tool by the path it acts on and a command by the store paths it
// names: another project's file that merely mentions agents.db, or a command that only mentions a
// name, goes through. The store is a temp one, never the real store.
func TestGuardStoreOnlyTheStore(t *testing.T) {
	p, repo, agent := madeTestPool(t)
	dir := p.st.Dir()
	t.Setenv("HOME", filepath.Dir(dir)) // so ~/<store> names the temp store
	tilde := "~/" + filepath.Base(dir)
	denied := func(out string) bool { return strings.Contains(out, `"deny"`) && strings.Contains(out, "change only through PenguPool") }
	cases := []struct {
		tool  string
		input map[string]any
		deny  bool
	}{
		// another project's sync.go naming a same-suffix database: its edit is not the store's
		{"Edit", map[string]any{"file_path": filepath.Join(repo, "internal/pool/sync.go"), "old_string": "ribo-agents.db", "new_string": "agents.db"}, false},
		{"Write", map[string]any{"file_path": filepath.Join(repo, "notes.md"), "content": "see " + filepath.Join(dir, store.StateFile)}, false},
		{"Edit", map[string]any{"file_path": "internal/pool/sync.go", "old_string": "a", "new_string": "hub.token"}, false},
		// the store's own files, by any path
		{"Write", map[string]any{"file_path": filepath.Join(dir, "agents.db"), "content": "x"}, true},
		{"Edit", map[string]any{"file_path": filepath.Join(dir, "agents.db-wal"), "old_string": "a", "new_string": "b"}, true},
		{"Write", map[string]any{"file_path": filepath.Join(dir, store.StateFile), "content": "{}"}, true},
		{"Write", map[string]any{"file_path": filepath.Join(dir, store.LogsDir, "daemon.log"), "content": "x"}, true},
		{"Write", map[string]any{"file_path": filepath.Join(dir, store.RunDir, "hub.token"), "content": "x"}, true},
		{"Read", map[string]any{"file_path": filepath.Join(dir, store.StateFile)}, true},
		// commands that write into the store
		{"Bash", map[string]any{"command": "sqlite3 " + filepath.Join(dir, "agents.db") + " 'delete from turns'"}, true},
		{"Bash", map[string]any{"command": "echo x >> " + tilde + "/logs/daemon.log"}, true},
		{"Bash", map[string]any{"command": "cat > $HOME/" + filepath.Base(dir) + "/state.json"}, true},
		{"Bash", map[string]any{"command": "cd " + dir + " && rm state.json"}, true},
		// commands that only mention a name, or touch the store's other folders
		{"Bash", map[string]any{"command": "grep -rn agents.db internal/ && git diff -- state.json"}, false},
		{"Bash", map[string]any{"command": "ls " + filepath.Join(dir, "skills")}, false},
		{"Grep", map[string]any{"pattern": "hub.token", "path": repo}, false},
	}
	for _, c := range cases {
		if got := denied(preTool(t, p, agent, c.tool, c.input)); got != c.deny {
			t.Errorf("%s %v: denied=%v, want %v", c.tool, c.input, got, c.deny)
		}
	}
}
