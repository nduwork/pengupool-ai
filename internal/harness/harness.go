// Package harness hides what differs between agent programs: how each agent is launched, resumed
// and wired to PenguPool's hooks, and how a team message reaches it.
//
// Nothing here edits the user's global harness configuration; every hook arrives per launch.
// Claude gets hooks, status line and inbound-message policy through --settings; Grok loads a
// PenguPool plugin directory (--plugin-dir) whose hooks call back the same way; OMP and pi load
// PenguPool's extension (--hook / -e); Codex gets hooks through -c overrides; Copilot loads a
// PenguPool plugin directory (--plugin-dir). So v1 and v2 can be installed side by side.
package harness

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	Claude  = "claude"
	Grok    = "grok"
	OMP     = "omp"
	Pi      = "pi"
	Codex   = "codex"
	Copilot = "copilot"
	Gemini  = "gemini"
	Shell   = "shell"
	Custom  = "custom"
)

// Agent is an agent runtime PenguPool can run, watch and message. Shell and custom sessions are
// plain terminals and are not listed.
type Agent struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Hint    string `json:"hint"`
	Compact string `json:"-"` // slash command that compacts the context
	Clear   string `json:"-"` // slash command that starts a fresh context
	// Typed agents have no inbox PenguPool can write to: a team message is pasted into the
	// terminal (bracketed paste, then Enter) when the agent's Stop hook says it is idle.
	Typed bool `json:"typed"`
	// Hidden agents are not offered (New session, the install check) but still run and resume the
	// sessions already started on them.
	Hidden bool `json:"hidden,omitempty"`
	// EarlyStart agents fire SessionStart before their login and trust dialogs, so they count as
	// ready only after their first finished turn.
	EarlyStart bool `json:"-"`
}

// Agents are the supported runtimes, in menu order. Any of them can share a team with any other:
// team messages go through PenguPool, which delivers each in the recipient's own way.
var Agents = []Agent{
	{ID: Claude, Label: "Claude Code", Hint: "Anthropic's coding agent", Compact: "/compact", Clear: "/clear"},
	// Typed: Grok has no Claude-style messaging inbox; team messages paste when idle (like Codex).
	{ID: Grok, Label: "Grok", Hint: "xAI's coding agent", Compact: "/compact", Clear: "/new", Typed: true},
	{ID: Codex, Label: "Codex", Hint: "OpenAI's coding agent", Compact: "/compact", Clear: "/new", Typed: true},
	{ID: Pi, Label: "pi", Hint: "pi coding agent", Compact: "/compact", Clear: "/new"},
	{ID: OMP, Label: "OMP", Hint: "oh-my-pi agent", Compact: "/compact", Clear: "/new"},
	{ID: Copilot, Label: "GitHub Copilot", Hint: "GitHub Copilot CLI", Compact: "/compact", Clear: "/clear", Typed: true, Hidden: true},
	{ID: Gemini, Label: "Gemini CLI", Hint: "Google's agent (Google login)", Compact: "/compress", Clear: "/clear", Typed: true, EarlyStart: true, Hidden: true},
}

// Find returns the agent with this id.
func Find(id string) (Agent, bool) {
	for _, a := range Agents {
		if a.ID == id {
			return a, true
		}
	}
	return Agent{}, false
}

// Dropped returns the error for a session on a harness PenguPool no longer runs, or nil.
func Dropped(kind string) error {
	switch kind {
	case "opencode":
		return fmt.Errorf("OpenCode is no longer supported; start a new session on another agent")
	case "muse":
		return fmt.Errorf("Muse Code is no longer supported; start a new session on another agent")
	}
	return nil
}

// IsAgent reports whether id names a supported agent runtime.
func IsAgent(id string) bool { _, ok := Find(id); return ok }

// ClaudeEvents are the Claude Code hooks PenguPool listens to.
var ClaudeEvents = []string{
	"SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse",
	"PermissionRequest", "Stop", "Notification", "SessionEnd",
}

// GrokEvents are the Grok Build Terminal UI hooks PenguPool listens to. Same names as Claude's
// where they overlap; Grok has no PermissionRequest (approvals stay in its TUI).
var GrokEvents = []string{
	"SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse",
	"Stop", "Notification", "SessionEnd",
}

//go:embed omp_extension.ts
var ompExtension []byte

// Params describe one launch.
type Params struct {
	SessionID string
	Name      string
	Cwd       string
	Exe       string // this pengupool executable, for hooks and the extension
	StoreDir  string
	Model     string
	Resume    string   // harness conversation id or OMP session file to resume
	Command   []string // custom command
	Env       []string // base environment
	// Wrap is a launcher that starts this agent (`ollama launch claude --model m --yes --`): the
	// agent's own arguments follow it.
	Wrap string
	// SkillRepo is a helper's skill repository: its skills/ load natively for this one session
	// (Claude and Grok --plugin-dir, pi --skill, OMP a per-run config overlay); nothing is installed. A helper
	// works outside it (a worktree or a scratch folder), so the agents that ask before reading
	// outside their working directory are given read access to it (Claude and Copilot --add-dir,
	// Gemini --include-directories); Codex, Grok, OMP and pi read anywhere.
	SkillRepo string
	// ReadDirs are folders an agent may use outside its working directory (a helper's team
	// repositories to read, and a team session's own temp folder to write), given where a clean flag
	// exists: Claude and Copilot --add-dir, Gemini --include-directories.
	// ponytail: Codex, Grok, OMP and pi read anywhere already (Grok has no add-dir flag; its default
	// sandbox is off).
	ReadDirs []string
	// Effort is "" or a level the agent takes; Claude, Grok, Codex, omp and pi take it,
	// the others ignore it.
	Effort string
}

// Spec returns the command and environment for a launch.
func Spec(kind string, p Params) ([]string, []string, error) {
	cmd, env, err := spec(kind, p)
	if err != nil || p.Wrap == "" || kind == Shell || kind == Custom || kind == "" {
		return cmd, env, err
	}
	// A launcher starts the agent and passes it the agent's own arguments (it ends with "--"). The
	// agent's folder leads PATH, so the launcher finds the same one.
	env = append(env, "PATH="+filepath.Dir(cmd[0])+string(filepath.ListSeparator)+firstNonEmptyEnv(p.Env, "PATH"))
	return append([]string{"/bin/sh", "-c", "exec env " + p.Wrap + ` "$@"`, "pengupool"}, cmd[1:]...), env, nil
}

func spec(kind string, p Params) ([]string, []string, error) {
	env := append(append([]string(nil), p.Env...),
		"PENGUPOOL_SESSION_ID="+p.SessionID,
		"PENGUPOOL_SESSION="+p.SessionID, // steps.sh keys its workflow tracker by this when the harness sets nothing
		"PENGUPOOL_STORE="+p.StoreDir,
		"PENGUPOOL_CLI="+p.Exe,
		"PENGUPOOL_SESSION_NAME="+p.Name,
		"PENGUPOOL_HARNESS="+kind,
	)
	switch kind {
	case Claude:
		bin, err := Lookup(Claude, p.Env)
		if err != nil {
			return nil, nil, err
		}
		cmd := []string{bin, "--teammate-mode", "in-process", "--name", p.Name, "--settings", ClaudeSettings(p.Exe)}
		if p.Model != "" {
			cmd = append(cmd, "--model", p.Model)
		}
		if p.Effort != "" {
			cmd = append(cmd, "--effort", p.Effort)
		}
		if p.Resume != "" {
			cmd = append(cmd, "--resume", p.Resume)
		}
		if p.SkillRepo != "" {
			cmd = append(cmd, "--add-dir", p.SkillRepo, "--plugin-dir", p.SkillRepo)
		}
		for _, d := range p.ReadDirs {
			cmd = append(cmd, "--add-dir", d)
		}
		return cmd, env, nil
	case Grok:
		bin, err := Lookup(Grok, p.Env)
		if err != nil {
			return nil, nil, err
		}
		dir, err := WriteGrokPlugin(p.StoreDir, p.Exe)
		if err != nil {
			return nil, nil, err
		}
		// ReadDirs: Grok has no --add-dir (a Claude alias is a no-op); with sandbox off it reads
		// anywhere, like Codex. SkillRepo loads as a second --plugin-dir when set.
		cmd := []string{bin, "--plugin-dir", dir}
		if p.Resume != "" {
			cmd = append(cmd, "--resume", p.Resume)
		} else {
			cmd = append(cmd, "--session-id", p.SessionID)
		}
		if p.Model != "" {
			cmd = append(cmd, "--model", p.Model)
		}
		if p.Effort != "" {
			cmd = append(cmd, "--effort", p.Effort)
		}
		if p.SkillRepo != "" {
			cmd = append(cmd, "--plugin-dir", p.SkillRepo)
		}
		return cmd, env, nil
	case OMP:
		bin, err := Lookup(OMP, p.Env)
		if err != nil {
			return nil, nil, err
		}
		ext, err := WriteExtension(p.StoreDir)
		if err != nil {
			return nil, nil, err
		}
		cmd := []string{bin, "--hook=" + ext}
		if p.Model != "" {
			cmd = append(cmd, "--model="+p.Model)
		}
		if p.Effort != "" {
			cmd = append(cmd, "--thinking", p.Effort)
		}
		if p.Resume != "" {
			cmd = append(cmd, "--resume="+p.Resume)
		}
		if p.SkillRepo != "" {
			overlay, err := writeOMPSkills(p.StoreDir, p.SessionID, filepath.Join(p.SkillRepo, "skills"))
			if err != nil {
				return nil, nil, err
			}
			cmd = append(cmd, "--config="+overlay)
		}
		return cmd, env, nil
	case Pi:
		bin, err := Lookup(Pi, p.Env)
		if err != nil {
			return nil, nil, err
		}
		ext, err := WriteExtension(p.StoreDir)
		if err != nil {
			return nil, nil, err
		}
		cmd := []string{bin, "-e", ext}
		if p.Model != "" {
			cmd = append(cmd, "--model", p.Model)
		}
		if p.Effort != "" {
			cmd = append(cmd, "--thinking", p.Effort)
		}
		if p.Resume != "" {
			cmd = append(cmd, "--session", p.Resume)
		}
		if p.SkillRepo != "" {
			cmd = append(cmd, "--skill", filepath.Join(p.SkillRepo, "skills"))
		}
		return cmd, env, nil
	case Codex:
		bin, err := Lookup(Codex, p.Env)
		if err != nil {
			return nil, nil, err
		}
		cmd := []string{bin}
		if p.Resume != "" {
			cmd = append(cmd, "resume", p.Resume)
		}
		// Hooks given with -c are not in Codex's persisted trust list, so they need the bypass;
		// project hooks still load only from a trusted project layer.
		cmd = append(cmd, "--dangerously-bypass-hook-trust")
		for _, ev := range codexEvents {
			hook := shellQuote(p.Exe) + " hook codex " + ev[1]
			cmd = append(cmd, "-c", fmt.Sprintf("hooks.%s=[{hooks=[{type=\"command\",command=%s,timeout=15}]}]", ev[0], strconv.Quote(hook)))
		}
		if p.Model != "" {
			cmd = append(cmd, "-m", p.Model)
		}
		if p.Effort != "" {
			cmd = append(cmd, "-c", fmt.Sprintf("model_reasoning_effort=%q", p.Effort))
		}
		return cmd, env, nil
	case Copilot:
		bin, err := Lookup(Copilot, p.Env)
		if err != nil {
			return nil, nil, err
		}
		dir, err := WriteCopilotPlugin(p.StoreDir, p.Exe)
		if err != nil {
			return nil, nil, err
		}
		cmd := []string{bin, "--plugin-dir", dir}
		if p.Resume != "" {
			cmd = append(cmd, "--resume="+p.Resume)
		} else {
			cmd = append(cmd, "--session-id", p.SessionID, "--name", p.Name)
		}
		if p.Model != "" {
			cmd = append(cmd, "--model", p.Model)
		}
		if p.SkillRepo != "" {
			cmd = append(cmd, "--add-dir", p.SkillRepo)
		}
		for _, d := range p.ReadDirs {
			cmd = append(cmd, "--add-dir", d)
		}
		return cmd, env, nil
	case Gemini:
		bin, err := Lookup(Gemini, p.Env)
		if err != nil {
			return nil, nil, err
		}
		home, err := GeminiHome(p.StoreDir, p.Exe, EnvValue(p.Env, "HOME"))
		if err != nil {
			return nil, nil, err
		}
		cmd := []string{bin}
		if p.Resume != "" {
			cmd = append(cmd, "--resume", p.Resume)
		} else {
			cmd = append(cmd, "--session-id", p.SessionID)
		}
		if p.Model != "" {
			cmd = append(cmd, "--model", p.Model)
		}
		if p.SkillRepo != "" {
			cmd = append(cmd, "--include-directories", p.SkillRepo)
		}
		for _, d := range p.ReadDirs {
			cmd = append(cmd, "--include-directories", d)
		}
		return cmd, append(env, "GEMINI_CLI_HOME="+home), nil
	case Shell, "":
		return []string{LoginShell(EnvValue(p.Env, "SHELL")), "-l"}, env, nil
	case Custom:
		if len(p.Command) == 0 {
			return nil, nil, fmt.Errorf("a custom session needs a command")
		}
		return p.Command, env, nil
	}
	if err := Dropped(kind); err != nil {
		return nil, nil, err
	}
	return nil, nil, fmt.Errorf("unknown harness %q", kind)
}

// ClaudeSettings is the --settings JSON: hooks that call back into PenguPool, the context-percent
// status line, and accept for cross-session messages so a team message starts a turn when idle.
func ClaudeSettings(exe string) string {
	q := shellQuote(exe)
	hooks := map[string]any{}
	for _, ev := range ClaudeEvents {
		entry := map[string]any{"type": "command", "command": q + " hook claude " + ev, "timeout": 15}
		group := map[string]any{"hooks": []any{entry}}
		// no matcher on PreToolUse: every tool reaches the hook (triage's hold, the floor, the guards)
		hooks[ev] = []any{group}
	}
	b, _ := json.Marshal(map[string]any{
		"crossSessionInbound": "accept",
		"hooks":               hooks,
		"statusLine":          map[string]any{"type": "command", "command": q + " statusline"},
	})
	return string(b)
}

// WriteExtension places PenguPool's OMP / pi extension under the store, replacing an older copy.
func WriteExtension(storeDir string) (string, error) {
	return writeFile(filepath.Join(storeDir, "harness", "pengupool-omp.ts"), ompExtension)
}

// writeFile replaces path with b atomically unless it already holds b.
func writeFile(path string, b []byte) (string, error) {
	if old, err := os.ReadFile(path); err == nil && string(old) == string(b) {
		return path, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return "", err
	}
	return path, os.Rename(tmp, path)
}

// codexEvents maps Codex hook events to PenguPool's. PermissionRequest fires "when permission is
// requested" (Codex's approval prompt; it names no tool call id); Interrupt "right before an
// interrupted turn is aborted" (Esc, which also refuses a waiting approval), with no Stop.
var codexEvents = [][2]string{
	{"SessionStart", "SessionStart"}, {"UserPromptSubmit", "UserPromptSubmit"}, {"PreToolUse", "PreToolUse"},
	{"PostToolUse", "PostToolUse"}, {"PermissionRequest", "PermissionRequest"}, {"Stop", "Stop"},
	{"Interrupt", "Interrupted"},
}

// geminiEvents maps Gemini CLI hook events to PenguPool's.
var geminiEvents = [][2]string{
	{"SessionStart", "SessionStart"}, {"BeforeAgent", "UserPromptSubmit"}, {"BeforeTool", "PreToolUse"},
	{"AfterTool", "PostToolUse"}, {"AfterAgent", "Stop"}, {"SessionEnd", "SessionEnd"},
}

// GeminiHome builds the home PenguPool gives Gemini CLI (GEMINI_CLI_HOME): Gemini reads hooks only
// from settings files, and a per-launch system settings file must be root-owned. So .gemini here
// links to everything in the user's ~/.gemini (login, history, trust) except settings.json, which
// is the user's settings plus PenguPool's hooks, rebuilt at every launch.
func GeminiHome(storeDir, exe, userHome string) (string, error) {
	if userHome == "" {
		userHome, _ = os.UserHomeDir()
	}
	home := filepath.Join(storeDir, "harness", "gemini-home")
	dir := filepath.Join(home, ".gemini")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	src := filepath.Join(userHome, ".gemini")
	entries, _ := os.ReadDir(src)
	for _, e := range entries {
		if e.Name() == "settings.json" {
			continue
		}
		link := filepath.Join(dir, e.Name())
		if _, err := os.Lstat(link); err == nil {
			continue
		}
		_ = os.Symlink(filepath.Join(src, e.Name()), link)
	}
	settings := map[string]any{}
	if b, err := os.ReadFile(filepath.Join(src, "settings.json")); err == nil {
		_ = json.Unmarshal(b, &settings)
	}
	hooks, _ := settings["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
	}
	for _, e := range geminiEvents {
		group := map[string]any{"hooks": []any{map[string]any{
			"type": "command", "name": "pengupool", "command": shellQuote(exe) + " hook gemini " + e[1], "timeout": 15000}}}
		list, _ := hooks[e[0]].([]any)
		hooks[e[0]] = append(list, group)
	}
	settings["hooks"] = hooks
	b, _ := json.MarshalIndent(settings, "", "  ")
	if _, err := writeFile(filepath.Join(dir, "settings.json"), b); err != nil {
		return "", err
	}
	return home, nil
}

// copilotEvents maps Copilot CLI hook events to PenguPool's.
var copilotEvents = [][2]string{
	{"sessionStart", "SessionStart"}, {"userPromptSubmitted", "UserPromptSubmit"}, {"preToolUse", "PreToolUse"},
	{"postToolUse", "PostToolUse"}, {"agentStop", "Stop"}, {"sessionEnd", "SessionEnd"},
}

// WriteGrokPlugin places a Grok Build plugin under the store whose hooks call back into PenguPool.
// It is loaded per launch with --plugin-dir, never installed into ~/.grok.
func WriteGrokPlugin(storeDir, exe string) (string, error) {
	dir := filepath.Join(storeDir, "harness", "grok-plugin")
	hooks := map[string]any{}
	for _, ev := range GrokEvents {
		hooks[ev] = []any{map[string]any{"hooks": []any{map[string]any{
			"type": "command", "command": shellQuote(exe) + " hook grok " + ev, "timeout": 15,
		}}}}
	}
	files := map[string]any{
		"plugin.json":      map[string]any{"name": "pengupool", "version": "2.0.0", "description": "PenguPool session status and team context"},
		"hooks/hooks.json": map[string]any{"hooks": hooks},
	}
	for name, v := range files {
		b, _ := json.MarshalIndent(v, "", "  ")
		path := filepath.Join(dir, name)
		if old, err := os.ReadFile(path); err == nil && string(old) == string(b) {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return "", err
		}
		if err := os.WriteFile(path+".tmp", b, 0o600); err != nil {
			return "", err
		}
		if err := os.Rename(path+".tmp", path); err != nil {
			return "", err
		}
	}
	return dir, nil
}

// WriteCopilotPlugin places a Copilot plugin under the store whose hooks call back into PenguPool.
// It is loaded per launch with --plugin-dir, never installed into ~/.copilot.
func WriteCopilotPlugin(storeDir, exe string) (string, error) {
	dir := filepath.Join(storeDir, "harness", "copilot-plugin")
	hooks := map[string]any{}
	for _, e := range copilotEvents {
		hooks[e[0]] = []any{map[string]any{"type": "command", "bash": shellQuote(exe) + " hook copilot " + e[1], "timeoutSec": 15}}
	}
	files := map[string]any{
		"plugin.json":      map[string]any{"name": "pengupool", "version": "2.0.0", "description": "PenguPool session status and team context"},
		"hooks/hooks.json": map[string]any{"version": 1, "hooks": hooks},
	}
	for name, v := range files {
		b, _ := json.MarshalIndent(v, "", "  ")
		path := filepath.Join(dir, name)
		if old, err := os.ReadFile(path); err == nil && string(old) == string(b) {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return "", err
		}
		if err := os.WriteFile(path+".tmp", b, 0o600); err != nil {
			return "", err
		}
		if err := os.Rename(path+".tmp", path); err != nil {
			return "", err
		}
	}
	return dir, nil
}

// Lookup finds a harness binary on the given environment's PATH.
func Lookup(kind string, env []string) (string, error) {
	path := EnvValue(env, "PATH")
	if path == "" {
		path = os.Getenv("PATH")
	}
	for _, dir := range filepath.SplitList(path) {
		p := filepath.Join(dir, kind)
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	// Installers (claude) put binaries in ~/.local/bin, which a GUI-launched daemon's PATH
	// often lacks. Grok's installer links into ~/.grok/bin.
	if home, err := os.UserHomeDir(); err == nil {
		for _, p := range []string{
			filepath.Join(home, ".local", "bin", kind),
			filepath.Join(home, ".grok", "bin", kind),
		} {
			if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
				return p, nil
			}
		}
	}
	return "", fmt.Errorf("harness_unavailable: %s is not on PATH", kind)
}

// LookupOllama finds the ollama CLI on PATH, else where its installers put it.
func LookupOllama(env []string) (string, error) {
	if bin, err := Lookup("ollama", env); err == nil {
		return bin, nil
	}
	for _, p := range []string{"/opt/homebrew/bin/ollama", "/usr/local/bin/ollama", "/Applications/Ollama.app/Contents/Resources/ollama"} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	return "", fmt.Errorf("harness_unavailable: Claude Code (Ollama) needs the ollama CLI (https://ollama.com/download)")
}

// probeTimeout bounds one agent's --version (tests shorten it).
var probeTimeout = 10 * time.Second

// Probe reports the harness version, or why it is unavailable. A --version that has not even
// started in time (macOS scanning a new binary) is killed by its context: there is no process
// handle to race for.
func Probe(kind string, env []string) (string, error) {
	bin, err := Lookup(kind, env)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--version")
	cmd.Env = env
	cmd.WaitDelay = time.Second // a child that keeps stdout open cannot hold the probe
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", fmt.Errorf("%s --version timed out", kind)
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// ActionBytes maps a named terminal action to the bytes a keypad sends.
func ActionBytes(action string) ([]byte, bool) {
	m := map[string]string{
		"enter": "\r", "escape": "\x1b", "tab": "\t", "backspace": "\x7f",
		"ctrl-c": "\x03", "ctrl-d": "\x04", "up": "\x1b[A", "down": "\x1b[B",
		"right": "\x1b[C", "left": "\x1b[D", "shift-tab": "\x1b[Z",
	}
	s, ok := m[action]
	return []byte(s), ok
}

// ClaudeProjectDir is Claude's hashed transcript directory for a cwd: every non-alphanumeric
// character becomes '-'.
func ClaudeProjectDir(home, cwd string) string {
	var b strings.Builder
	for _, r := range cwd {
		if r < 128 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return filepath.Join(home, ".claude", "projects", b.String())
}

// firstNonEmptyEnv is env's value for key, else this process's.
func firstNonEmptyEnv(env []string, key string) string {
	if v := EnvValue(env, key); v != "" {
		return v
	}
	return os.Getenv(key)
}

func EnvValue(env []string, key string) string {
	for i := len(env) - 1; i >= 0; i-- {
		if k, v, ok := strings.Cut(env[i], "="); ok && k == key {
			return v
		}
	}
	return ""
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// writeOMPSkills writes a per-session OMP config overlay (JSON is valid YAML) that adds one skill
// directory; OMP has no per-launch skill flag, and its user config is never edited.
func writeOMPSkills(storeDir, sessionID, dir string) (string, error) {
	path := filepath.Join(storeDir, "harness", "omp-skills-"+sessionID+".yml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	b, _ := json.Marshal(map[string]any{"skills": map[string]any{"customDirectories": []string{dir}}})
	return path, os.WriteFile(path, b, 0o600)
}

// Subagents are what a helper's own subagents can be told per start: the kinds, the models and the
// effort levels its harness takes (none for a harness with no native subagents; a nil models list
// means the subagent inherits the parent's). Kept here beside the launch flags; the owner sets none of it.
// ponytail: Codex 0.155 has native subagents (multi_agent on, spawn_agent with agent_type) but its role
// names come from the user's config and are not readable from the binary, so only "default" is
// offered and no model; add roles and models once they can be listed. Skill-defined Claude agents
// (agents/*.md) are not read; add their names to kinds when a skill ships them.
func Subagents(name string) (kinds, models, efforts []string) {
	switch name {
	case Claude:
		return []string{"Explore", "general-purpose", "Plan"}, []string{"haiku", "sonnet", "opus", "fable"}, []string{"low", "medium", "high", "xhigh", "max"}
	case Codex:
		return []string{"default"}, nil, []string{"low", "medium", "high"}
	}
	return nil, nil, nil
}

var getentLimit = 5 * time.Second // a test shortens it

// LoginShell is the owner's login shell: shell ($SHELL) when set, else the account's own from the
// user database (getent passwd, Linux), else the system's default (/bin/zsh on macOS, /bin/sh).
func LoginShell(shell string) string {
	if shell != "" {
		return shell
	}
	// getent may ask a directory service (LDAP, sssd) that hangs: give it getentLimit, then fall back.
	ctx, cancel := context.WithTimeout(context.Background(), getentLimit)
	defer cancel()
	cmd := exec.CommandContext(ctx, "getent", "passwd", strconv.Itoa(os.Getuid()))
	cmd.WaitDelay = time.Second
	if out, err := cmd.Output(); err == nil {
		if f := strings.Split(strings.TrimSpace(string(out)), ":"); len(f) >= 7 && strings.HasPrefix(f[6], "/") {
			return f[6]
		}
	}
	if runtime.GOOS == "darwin" {
		return "/bin/zsh"
	}
	return "/bin/sh"
}
