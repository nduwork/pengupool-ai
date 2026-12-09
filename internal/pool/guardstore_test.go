package pool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nduwork/pengupool-ai/internal/store"
)

// The store guard judges a file tool by the path it acts on and a command by the store paths it
// names: another project's file that merely mentions agents.db, or a command that only mentions a
// name, goes through. The store is a temp one, never the real store.
func TestGuardStoreOnlyTheStore(t *testing.T) {
	p, repo, agent := madeTestPool(t)
	dir := p.st.Dir()
	t.Setenv("HOME", filepath.Dir(dir)) // so ~/<store> names the temp store
	t.Setenv("PENGUPOOL_HOME", "")
	tilde := "~/" + filepath.Base(dir)
	denied := func(out string) bool {
		return strings.Contains(out, `"deny"`) && strings.Contains(out, "change only through PenguPool")
	}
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
		{"Write", map[string]any{"file_path": filepath.Join(dir, store.ConfigFile), "content": "{}"}, true},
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

func preToolAt(t *testing.T, p *Pool, id, cwd, tool string, input map[string]any) string {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"tool_name": tool, "tool_input": input, "tool_use_id": "use-" + tool, "cwd": cwd})
	out, err := p.hookEvent(context.Background(), hookIn{SessionID: id, Harness: "claude", Event: "PreToolUse", Payload: b})
	if err != nil {
		t.Fatal(err)
	}
	return out.(HookOut).Stdout
}

// The folder the call runs in is the hook's cwd (a shell's cd outlasts the call), every store is
// guarded (the default one and other running hosts' too), and a store spelled relative, in another
// case on macOS, quoted, or inside a patch is still a store. HOME is a temp folder: never the real one.
func TestGuardStoreSpellingsAndStores(t *testing.T) {
	p, repo, agent := madeTestPool(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PENGUPOOL_HOME", "")
	def := filepath.Join(home, ".pengupool-ai")
	other := t.TempDir()
	reg := filepath.Join(def, "run", "servers")
	if err := os.MkdirAll(filepath.Join(def, "v2"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(reg, 0o700); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{"pid": 1, "store": other})
	if err := os.WriteFile(filepath.Join(reg, "1.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	dir := p.st.Dir()
	denied := func(out string) bool {
		return strings.Contains(out, `"deny"`) && strings.Contains(out, "change only through PenguPool")
	}
	type tc struct {
		cwd, tool string
		input     map[string]any
		deny      bool
	}
	cases := []tc{
		// a cd in an earlier call: the hook's cwd is the store, the session's is the repo
		{dir, "Bash", map[string]any{"command": "sqlite3 agents.db 'delete from turns'"}, true},
		{dir, "Bash", map[string]any{"command": "rm state.json"}, true},
		{dir, "Write", map[string]any{"file_path": "config.json", "content": "{}"}, true},
		{repo, "Bash", map[string]any{"command": "sqlite3 agents.db .tables"}, false},
		// relative, quoted and patched spellings of a store
		{home, "Bash", map[string]any{"command": "sqlite3 .pengupool-ai/v2/agents.db 'delete from turns'"}, true},
		{repo, "Bash", map[string]any{"command": `cat > "$HOME"/.pengupool-ai/state.json`}, true},
		{repo, "Bash", map[string]any{"command": "rm ~/.pengupool-*/logs/daemon.log"}, true},
		{repo, "apply_patch", map[string]any{"input": "*** Begin Patch\n*** Update File: ../.pengupool-ai/agents.db\n*** End Patch"}, true},
		// the default store and another running host's store
		{repo, "Write", map[string]any{"file_path": filepath.Join(def, store.StateFile), "content": "{}"}, true},
		{repo, "Write", map[string]any{"file_path": filepath.Join(def, "v2", "agents.db"), "content": "x"}, true},
		{repo, "Edit", map[string]any{"file_path": filepath.Join(other, "agents.db"), "old_string": "a", "new_string": "b"}, true},
		{repo, "Bash", map[string]any{"command": "sqlite3 " + filepath.Join(other, "agents.db")}, true},
		// mentions only: no protected file, or no store
		{repo, "Bash", map[string]any{"command": "ls ~/.pengupool-ai/skills"}, false},
		{repo, "Bash", map[string]any{"command": "sqlite3 ribo-agents.db .tables && grep -rn state.json internal/"}, false},
		{repo, "Edit", map[string]any{"file_path": filepath.Join(repo, "internal/pool/sync.go"), "old_string": "ribo-agents.db", "new_string": "~/.pengupool-ai/agents.db"}, false},
		// prose: a shell call's description, a patch's body, a command naming a store and a name apart
		{repo, "Bash", map[string]any{"command": "git log -3", "description": "Show ~/.pengupool-ai/state.json"}, false},
		{repo, "apply_patch", map[string]any{"input": "*** Begin Patch\n*** Update File: CHANGELOG.md\n+ sqlite3 ~/.pengupool-ai/agents.db\n*** End Patch"}, false},
		{repo, "Bash", map[string]any{"command": "du -sh ~/.pengupool-ai && git diff -- state.json"}, false},
		// the whole data folder: deleting or moving a store, or a folder holding one
		{repo, "Bash", map[string]any{"command": "rm -rf ~/.pengupool-ai"}, true},
		{repo, "Bash", map[string]any{"command": "mv ~/.pengupool-ai ~/old"}, true},
		{repo, "Bash", map[string]any{"command": "rm -rf ~/.pengupool-ai/v2/*"}, true},
		{repo, "Bash", map[string]any{"command": "cd ~/.pengupool-ai && rm -rf v2"}, true},
		{repo, "Bash", map[string]any{"command": "find ~/.pengupool-ai -name x -delete"}, true},
		{repo, "Bash", map[string]any{"command": "rmdir " + home}, true},
		{def, "Bash", map[string]any{"command": "rm -rf *"}, true},
		{repo, "Bash", map[string]any{"command": "rm -rf build ~/.pengupool-ai/skills/x && mv notes.txt ~"}, false},
		{repo, "Bash", map[string]any{"command": "find . -name '*.o' -delete"}, false},
	}
	if runtime.GOOS == "darwin" { // its disks ignore case
		cases = append(cases,
			tc{repo, "Bash", map[string]any{"command": "sqlite3 ~/.PenguPool-AI/agents.db"}, true},
			tc{repo, "Write", map[string]any{"file_path": filepath.Join(home, ".PenguPool-AI", "State.json"), "content": "{}"}, true},
		)
	}
	for _, c := range cases {
		if got := denied(preToolAt(t, p, agent, c.cwd, c.tool, c.input)); got != c.deny {
			t.Errorf("%s in %s %v: denied=%v, want %v", c.tool, c.cwd, c.input, got, c.deny)
		}
	}
}

// PenguPool runs agents inside the store (worktrees, helper temp folders): a command there that only
// names a file like a protected one (kubectl logs, its own config.json) is not the store's. A symlink
// to a store, or a relative path climbing out of a worktree, still is. HOME is a temp folder.
func TestGuardStoreWorktreesAndAliases(t *testing.T) {
	p, repo, agent := madeTestPool(t)
	db := "agents" + ".db"
	dir := p.st.Dir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PENGUPOOL_HOME", "")
	wt := filepath.Join(dir, "worktrees", "sessions", "s1")
	tmp := filepath.Join(dir, "tmp", "h1")
	for _, d := range []string{wt, tmp} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	alias := filepath.Join(home, "x")
	if err := os.Symlink(dir, alias); err != nil {
		t.Fatal(err)
	}
	denied := func(out string) bool {
		return strings.Contains(out, `"deny"`) && strings.Contains(out, "change only through PenguPool")
	}
	cases := []struct {
		cwd, tool string
		input     map[string]any
		deny      bool
	}{
		// a worktree or temp folder inside the store: its own files, and commands that only say "logs"
		{wt, "Bash", map[string]any{"command": "cat config.json && kubectl logs web-1"}, false},
		{wt, "Bash", map[string]any{"command": "docker logs api; ls changelogs/ logs/; git diff -- state.json"}, false},
		{tmp, "Bash", map[string]any{"command": "sqlite3 " + db + " .tables"}, false},
		{wt, "Read", map[string]any{"file_path": filepath.Join(wt, "config.json")}, false},
		{wt, "Read", map[string]any{"file_path": filepath.Join(wt, "logs", "x.log")}, false},
		{wt, "Grep", map[string]any{"pattern": "logs", "path": wt}, false},
		// climbing out of the worktree to the store's own files
		{wt, "Bash", map[string]any{"command": "sqlite3 ../../../" + db + " 'delete from turns'"}, true},
		{wt, "Bash", map[string]any{"command": "cat ../../../logs/daemon.log"}, true},
		// a symlink to the store: as a path, as the call's folder, as a cd target, and a file not made yet
		{repo, "Bash", map[string]any{"command": "sqlite3 ~/x/" + db + " 'delete from turns'"}, true},
		{alias, "Bash", map[string]any{"command": "sqlite3 " + db}, true},
		{repo, "Bash", map[string]any{"command": "cd ~/x && rm state.json"}, true},
		{repo, "Bash", map[string]any{"command": `echo {} > "$HOME/x/state.json.tmp"`}, true},
		{repo, "Write", map[string]any{"file_path": filepath.Join(alias, "config.json"), "content": "{}"}, true},
		// backslash escapes the shell drops
		{repo, "Bash", map[string]any{"command": "sqlite3 " + dir + "/" + strings.Replace(db, ".", `\.`, 1)}, true},
		{repo, "Bash", map[string]any{"command": `cat ~/x/state\.json; rm -r ~/x/log\s/`}, true},
		// a variable or glob carrying a protected name, in a command that names a store or runs in one
		{repo, "Bash", map[string]any{"command": "D=" + dir + "; sqlite3 $D/" + db}, true},
		{dir, "Bash", map[string]any{"command": "rm -f $X/state.json"}, true},
		{repo, "Bash", map[string]any{"command": "D=" + repo + "; sqlite3 $D/" + db + " .tables"}, false},
		// a helper removing its own temp or worktree folder inside the store
		{tmp, "Bash", map[string]any{"command": "rm -rf " + tmp + " " + wt}, false},
		{repo, "Bash", map[string]any{"command": "rm -rf ~/x"}, false}, // the link itself, not the store
		{repo, "Bash", map[string]any{"command": "rm -rf ~/x/"}, true},
	}
	for _, c := range cases {
		if got := denied(preToolAt(t, p, agent, c.cwd, c.tool, c.input)); got != c.deny {
			t.Errorf("%s in %s %v: denied=%v, want %v", c.tool, c.cwd, c.input, got, c.deny)
		}
	}
}

// A command with more paths to look up than the guard can check before the CLI's hook deadline is
// refused, not left to time out (which would let it run unchecked). Fewer go through as usual.
func TestGuardStoreLookupBudget(t *testing.T) {
	p, repo, agent := madeTestPool(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PENGUPOOL_HOME", "")
	cmd := func(n int) string {
		var b strings.Builder
		b.WriteString("cat")
		for i := 0; i < n; i++ {
			b.WriteString(" d" + strconv.Itoa(i) + "/logs/x")
		}
		return b.String()
	}
	if out := preToolAt(t, p, agent, repo, "Bash", map[string]any{"command": cmd(resolveBudget)}); strings.Contains(out, `"deny"`) {
		t.Errorf("%d paths: refused: %s", resolveBudget, out)
	}
	if out := preToolAt(t, p, agent, repo, "Bash", map[string]any{"command": cmd(resolveBudget + 1)}); !strings.Contains(out, "split it into smaller commands") {
		t.Errorf("%d paths: not refused: %s", resolveBudget+1, out)
	}
}

// Round 4: a command that merely contains the patch marker is still a command; mv -t and find with
// leading options or -ok; run/ is protected; a helper's hub copy, clones and skill files, and a hub at
// a local folder, stay editable and deletable. HOME is a temp folder.
func TestGuardStoreRound4(t *testing.T) {
	p, repo, agent := madeTestPool(t)
	db := "agents" + ".db"
	dir := p.st.Dir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PENGUPOOL_HOME", "")
	def := filepath.Join(home, ".pengupool-ai")
	hub := filepath.Join(dir, "marketplaces", "github.com-acme-hub")
	clone := filepath.Join(dir, "helper-repos", "acme-tool")
	skill := filepath.Join(dir, "skills", "acme")
	localHub := t.TempDir()
	for _, d := range []string{filepath.Join(def, "v2"), hub, clone, skill} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	denied := func(out string) bool {
		return strings.Contains(out, `"deny"`) && strings.Contains(out, "change only through PenguPool")
	}
	cases := []struct {
		cwd, tool string
		input     map[string]any
		deny      bool
	}{
		// P1: the marker inside a shell command
		{repo, "Bash", map[string]any{"command": ": '*** Begin Patch'; sqlite3 ~/.pengupool-ai/" + db + " 'delete from turns'"}, true},
		{repo, "Bash", map[string]any{"command": "echo '*** Begin Patch'; rm -rf ~/.pengupool-ai"}, true},
		// P1b: shell text starting with the marker is still a command; Codex's argv form is a patch
		{repo, "Bash", map[string]any{"command": "*** Begin Patch\nrm -rf ~/.pengupool-ai\n*** End Patch"}, true},
		{repo, "Bash", map[string]any{"command": "*** Begin Patch\nsqlite3 ~/.pengupool-ai/" + db + " 'delete from turns'"}, true},
		{repo, "shell", map[string]any{"command": []any{"apply_patch", "*** Begin Patch\n*** Update File: CHANGELOG.md\n+ rm -rf ~/.pengupool-ai\n*** End Patch"}}, false},
		{repo, "shell", map[string]any{"command": []any{"apply_patch", "*** Begin Patch\n*** Update File: ../.pengupool-ai/state.json\n*** End Patch"}}, true},
		{repo, "Bash", map[string]any{"command": "mv -t~/old ~/.pengupool-ai"}, true},
		{repo, "Bash", map[string]any{"command": "mv -ft ~/old ~/.pengupool-ai"}, true},
		{repo, "Bash", map[string]any{"command": "mv -f notes.md ~"}, false},
		// an attached DEST ending in t: the source after it is still the store
		{repo, "Bash", map[string]any{"command": "mv -t/tmp/out ~/.pengupool-ai"}, true},
		{repo, "Bash", map[string]any{"command": "mv -t~/dist ~/.pengupool-ai"}, true},
		{repo, "Bash", map[string]any{"command": "mv -t/mnt ~/.pengupool-ai/v2"}, true},
		// R1, R2
		{repo, "Bash", map[string]any{"command": "mv -t ~/old ~/.pengupool-ai"}, true},
		{repo, "Bash", map[string]any{"command": "mv --target-directory=~/old ~/.pengupool-ai/v2"}, true},
		{repo, "Bash", map[string]any{"command": "mv -t ~/.pengupool-ai/skills notes.md"}, false},
		{repo, "Bash", map[string]any{"command": "find -L ~/.pengupool-ai -delete"}, true},
		{repo, "Bash", map[string]any{"command": "find -O2 -D tree ~/.pengupool-ai -ok rm {} ;"}, true},
		// run/ is the hosts' own
		{repo, "Bash", map[string]any{"command": "echo '{}' > ~/.pengupool-ai/run/servers/9.json"}, true},
		{repo, "Write", map[string]any{"file_path": filepath.Join(dir, "run", "servers", "9.json"), "content": "{}"}, true},
		{repo, "Bash", map[string]any{"command": "go run ./cmd/x && npm run test && ls running/"}, false},
		// hub copy, helper clones and skill files: not the store's own files
		{repo, "Bash", map[string]any{"command": "rm -rf " + hub + " && git clone https://example.invalid/acme/hub " + hub}, false},
		{repo, "Bash", map[string]any{"command": "rm -rf " + clone + " " + skill}, false},
		{repo, "Bash", map[string]any{"command": "cat " + filepath.Join(hub, "config.json") + " " + filepath.Join(clone, "logs", "x")}, false},
		{repo, "Edit", map[string]any{"file_path": filepath.Join(skill, "SKILL.md"), "old_string": "a", "new_string": "b"}, false},
		{repo, "Write", map[string]any{"file_path": filepath.Join(hub, "config.json"), "content": "{}"}, false},
		// a hub at a local folder outside the store, as a fork or a local path
		{localHub, "Bash", map[string]any{"command": "git pull && rm -rf logs run state.json config.json && mv x y"}, false},
		{repo, "Edit", map[string]any{"file_path": filepath.Join(localHub, "config.json"), "old_string": "a", "new_string": "b"}, false},
	}
	for _, c := range cases {
		if got := denied(preToolAt(t, p, agent, c.cwd, c.tool, c.input)); got != c.deny {
			t.Errorf("%s in %s %v: denied=%v, want %v", c.tool, c.cwd, c.input, got, c.deny)
		}
	}
	// A helper's clone is the store guard's to let through; guardSkill, a separate rule, keeps edits
	// out of helper-repos. So the store guard is asked directly here.
	if out, deny := p.guardStore(store.Session{Cwd: repo}, map[string]any{"tool_name": "Edit", "tool_input": map[string]any{"file_path": filepath.Join(clone, "config.json"), "old_string": "a", "new_string": "b"}}); deny {
		t.Errorf("store guard refused an edit in a helper clone: %s", out.Stdout)
	}
}

// T1: the guard answers in time or refuses. A registry flooded with entries is capped, and a disk
// that hangs is refused once storeGuardWait passes, never left to the CLI's deadline (which would let
// the call run unchecked).
func TestGuardStoreInTime(t *testing.T) {
	p, repo, agent := madeTestPool(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PENGUPOOL_HOME", "")
	reg := filepath.Join(home, ".pengupool-ai", "run", "servers")
	if err := os.MkdirAll(reg, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5000; i++ {
		b, _ := json.Marshal(map[string]any{"pid": i, "store": filepath.Join(home, "s"+strconv.Itoa(i))})
		if err := os.WriteFile(filepath.Join(reg, strconv.Itoa(i)+".json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Now()
	out := preToolAt(t, p, agent, repo, "Bash", map[string]any{"command": "cat state.json logs/x"})
	if took := time.Since(start); took > time.Second || strings.Contains(out, `"deny"`) {
		t.Errorf("5000 registry entries: took %v, out %s", took, out)
	}
	old, oldWait := guardLookup, storeGuardWait
	t.Cleanup(func() { guardLookup, storeGuardWait = old, oldWait })
	guardLookup = func(path string) string { time.Sleep(time.Second); return path }
	storeGuardWait = 100 * time.Millisecond
	start = time.Now()
	out = preToolAt(t, p, agent, repo, "Bash", map[string]any{"command": "cat state.json"})
	if took := time.Since(start); took > 800*time.Millisecond || !strings.Contains(out, "couldn't check this call in time") {
		t.Errorf("hung disk: took %v, out %s", took, out)
	}
}
