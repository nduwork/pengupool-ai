package pool

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nduwork/pengupool-ai/internal/decision"
	"github.com/nduwork/pengupool-ai/internal/gateway"
	"github.com/nduwork/pengupool-ai/internal/protocol"
	"github.com/nduwork/pengupool-ai/internal/secrets"
	"github.com/nduwork/pengupool-ai/internal/store"
)

func mustCall(t *testing.T, p *Pool, typ string, params any) any {
	t.Helper()
	r, err := call(t, p, true, typ, params)
	if err != nil {
		t.Fatalf("%s: %v", typ, err)
	}
	return r
}

func jsonOf(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// API keys under Settings › Environment: set, list (never a value), used by, replace keeps the name and
// asks its users to be checked again, delete refused while used.
func TestAPIKeys(t *testing.T) {
	p := testPool(t)
	mustCall(t, p, "secrets.set", map[string]string{"kind": "model", "name": "openai-work", "value": "sk-test-value-1"})
	jev := store.ProviderConfig{Type: "jev", Format: "systemone", Address: "https://jev.example/v1", KeyRef: "secret:model/openai-work"}
	mustCall(t, p, "provider.save", map[string]any{"provider": jev})
	list := jsonOf(t, mustCall(t, p, "secrets.list", map[string]string{"kind": "model"}))
	if strings.Contains(list, "sk-test-value") || !strings.Contains(list, `"name":"openai-work","used_by":["jev"],"updated":"`) {
		t.Fatalf("list = %s", list)
	}
	p.mu.Lock()
	p.passed = map[string]store.ProviderConfig{"jev": jev}
	p.mu.Unlock()
	mustCall(t, p, "secrets.set", map[string]string{"kind": "model", "name": "openai-work", "value": "sk-test-value-2"})
	if v, _ := decision.ResolveKey(p.keyDir(), jev.KeyRef); v != "sk-test-value-2" {
		t.Fatal("replace did not keep the name")
	}
	p.mu.Lock()
	_, still := p.passed["jev"]
	p.mu.Unlock()
	if still {
		t.Fatal("a replaced key kept its user's passed check")
	}
	if _, err := call(t, p, true, "secrets.delete", map[string]string{"kind": "model", "name": "openai-work"}); err == nil || !strings.Contains(err.Error(), "jev uses openai-work: pick another key there first") {
		t.Fatalf("delete while used: %v", err)
	}
	jev.KeyRef = "env:JEV_TEST_KEY"
	mustCall(t, p, "provider.save", map[string]any{"provider": jev})
	mustCall(t, p, "secrets.delete", map[string]string{"kind": "model", "name": "openai-work"})
	if secrets.Exists(p.keyDir(), secrets.KindModel, "openai-work") {
		t.Fatal("not deleted")
	}
	for _, kind := range []string{"ssh", "session", "keys"} {
		if _, err := call(t, p, true, "secrets.set", map[string]string{"kind": kind, "name": "x", "value": "v"}); err == nil {
			t.Errorf("secrets.set took kind %s", kind)
		}
	}
	if _, err := call(t, p, true, "secrets.set", map[string]string{"kind": "model", "name": "Work", "value": "v"}); err == nil {
		t.Error("an upper-case name was taken")
	}
}

// provider.save takes secret:model/<name> or env:<VAR>, nothing else.
func TestAProviderKeyRefIsAnAPIKeyOrEnv(t *testing.T) {
	p := testPool(t)
	mustCall(t, p, "secrets.set", map[string]string{"kind": "model", "name": "work", "value": "sk-x"})
	for ref, want := range map[string]string{
		"keychain:provider-jev": "no longer supported",
		"keyfile:jev-0123":      "no longer supported",
		"secret:ssh/node":       "secret:model/<name>",
		"secret:session/proxy":  "secret:model/<name>",
		"secret:model/missing":  "there is no API key named missing",
		"env:lower":             "capital letters",
		"sk-pasted-value":       "secret:<kind>/<name> or env:<VAR>",
		"":                      "needs an API key",
	} {
		pc := store.ProviderConfig{Type: "jev", Format: "systemone", Address: "https://jev.example/v1", KeyRef: ref}
		if _, err := call(t, p, true, "provider.save", map[string]any{"provider": pc}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", ref, err, want)
		}
	}
	for _, ref := range []string{"secret:model/work", "env:JEV_KEY"} {
		pc := store.ProviderConfig{Type: "jev", Format: "systemone", Address: "https://jev.example/v1", KeyRef: ref}
		if _, err := call(t, p, true, "provider.save", map[string]any{"provider": pc}); err != nil {
			t.Errorf("%q refused: %v", ref, err)
		}
	}
}

// A key that can't be used shows on its provider (key_error) and, for the active one, in the triage
// banner, where triage has no model: an unset env: variable never becomes an empty key.
func TestAMissingKeyIsAKeyError(t *testing.T) {
	p := testPool(t)
	cfg := p.st.Config()
	cfg.Decision.Active = "jev"
	cfg.Decision.Providers = map[string]store.ProviderConfig{
		"jev":    {Type: "jev", Format: "systemone", Address: "https://jev.example/v1", KeyRef: "env:PP_SECRETS_TEST_UNSET"},
		"ollama": {Type: "ollama", Format: "ollama-systemone", Address: "http://127.0.0.1:1", Model: "m"},
	}
	if err := p.st.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	want := decision.EnvKeyMissing("PP_SECRETS_TEST_UNSET")
	got := jsonOf(t, mustCall(t, p, "decision.providers", struct{}{}))
	if !strings.Contains(got, `"key_error":`+jsonOf(t, want)) || strings.Count(got, "key_error") != 1 {
		t.Fatalf("providers = %s", got)
	}
	if p.decider() != nil {
		t.Fatal("triage got a model with no key")
	}
	if st := mustCall(t, p, "triage.status", struct{}{}).(map[string]any); st["status"] != "missing" || st["error"] != want {
		t.Fatalf("triage.status = %v", st)
	}
	if _, err := decision.ResolveKey(p.keyDir(), "env:PP_SECRETS_TEST_UNSET"); err == nil || err.Error() != want {
		t.Fatalf("resolve: %v", err)
	}
	cfg.Decision.Providers["jev"] = store.ProviderConfig{Type: "jev", Format: "systemone", Address: "https://jev.example/v1"}
	_ = p.st.SaveConfig(cfg)
	if st := mustCall(t, p, "triage.status", struct{}{}).(map[string]any); st["error"] != decision.KeyNotSet {
		t.Fatalf("keyless: %v", st)
	}
	t.Setenv("PP_SECRETS_TEST_SET", "sk-from-env")
	cfg.Decision.Providers["jev"] = store.ProviderConfig{Type: "jev", Format: "systemone", Address: "https://jev.example/v1", KeyRef: "env:PP_SECRETS_TEST_SET"}
	_ = p.st.SaveConfig(cfg)
	if strings.Contains(jsonOf(t, mustCall(t, p, "decision.providers", struct{}{})), "key_error") || p.decider() == nil {
		t.Fatal("a set env: key still shows an error")
	}
}

// A session (and each tool the host runs for one) never inherits the variable a decision model's
// env: key names, nor Claude's messaging token; it keeps the rest. The host's own environment is
// unchanged.
func TestASessionNeverInheritsADecisionKey(t *testing.T) {
	p := testPool(t)
	p.env = agentEnv([]string{"PATH=/usr/bin", "JEV_TEST_KEY=sk-in-host-env", "HTTPS_PROXY=http://proxy:3128", "CLAUDE_CODE_MESSAGING_TOKEN=tok", "CLAUDE_CODE_MESSAGING_SOCKET=/s", "GH_TOKEN=gho_host", "GITHUB_TOKEN=ghp_host"})
	cfg := p.st.Config()
	cfg.Decision.Providers = map[string]store.ProviderConfig{"jev": {Type: "jev", Format: "systemone", Address: "https://jev.example/v1", KeyRef: "env:JEV_TEST_KEY"}}
	_ = p.st.SaveConfig(cfg)
	before := os.Environ()
	env := strings.Join(p.childEnv(), "\n")
	if strings.Contains(env, "JEV_TEST_KEY") || strings.Contains(env, "CLAUDE_CODE_MESSAGING") || strings.Contains(env, "GH_TOKEN") || strings.Contains(env, "GITHUB_TOKEN") || !strings.Contains(env, "HTTPS_PROXY=http://proxy:3128") {
		t.Fatalf("child env:\n%s", env)
	}
	if !slices.Contains(p.env, "JEV_TEST_KEY=sk-in-host-env") || !slices.Equal(before, os.Environ()) {
		t.Fatal("the host's own environment changed")
	}
}

// No agent reaches a secret: every secrets.* call, node.connect and node.signin (a remote host's token) and
// muse.pair (a device token) are refused from an agent session's CLI.
func TestAgentsCannotReachSecrets(t *testing.T) {
	p := testPool(t)
	for _, typ := range []string{"secrets.list", "secrets.set", "secrets.delete", "node.connect", "node.signin", "muse.pair", "provider.save", "decision.providers"} {
		for _, c := range []gateway.Caller{{}, {Kind: "cli"}} {
			if _, err := p.RPC(context.Background(), c, typ, json.RawMessage(`{}`)); err == nil || !strings.Contains(err.Error(), "for the owner") {
				t.Errorf("%s from an agent: %v", typ, err)
			}
		}
	}
}

// fakeSecurity points secrets.SecurityPath at a security(1) stand-in in the test's temp folder: it records each call's arguments and
// exits with the code in its code file. The real Keychain is never called.
func fakeSecurity(t *testing.T, code string) (argv func() []string, setCode func(string)) {
	t.Helper()
	dir := t.TempDir()
	log, codeFile := filepath.Join(dir, "argv"), filepath.Join(dir, "code")
	setCode = func(c string) { _ = os.WriteFile(codeFile, []byte(c), 0o600) }
	setCode(code)
	script := fmt.Sprintf("#!/bin/sh\necho \"$*\" >> %q\nexit $(cat %q)\n", log, codeFile)
	if err := os.WriteFile(filepath.Join(dir, "security"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	useSecurity(t, filepath.Join(dir, "security"))
	argv = func() []string {
		b, _ := os.ReadFile(log)
		_ = os.Remove(log)
		return slices.DeleteFunc(strings.Split(string(b), "\n"), func(s string) bool { return s == "" })
	}
	return argv, setCode
}

// useSecurity points secrets.SecurityPath at path for the test.
func useSecurity(t *testing.T, path string) {
	old := secrets.SecurityPath
	secrets.SecurityPath = path
	t.Cleanup(func() { secrets.SecurityPath = old })
}

// setupPool starts a pool on st and waits for its clean setup, Keychain deletes included.
func setupPool(t *testing.T, st *store.Store) *Pool {
	t.Helper()
	p := New(Options{Store: st, Exe: "pengupool"})
	<-p.setupDone
	return p
}

func setKeychainOS(t *testing.T, goos string) {
	old := keychainOS
	keychainOS = goos
	t.Cleanup(func() { keychainOS = old })
}

// legacyStore is a store an earlier version used: every legacy form at once.
func legacyStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := st.Config()
	cfg.Decision.Active = "jev"
	cfg.Decision.Providers = map[string]store.ProviderConfig{
		"jev":    {Type: "jev", Format: "systemone", Address: "https://jev.example/v1", KeyRef: "keychain:provider-jev"},
		"ollama": {Type: "ollama", Format: "ollama-systemone", Address: "http://127.0.0.1:11434", Model: "m", KeyRef: "keyfile:ollama-0123456789ab"},
	}
	if err := st.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	_ = st.Update(func(s *store.State) error {
		s.Nodes = append(s.Nodes,
			store.Node{ID: "node-a", Name: "box", Kind: "ssh", Address: "me@box", Auth: "password", SavedPassword: true},
			store.Node{ID: "node-b", Name: "lab", Kind: "ssh", Address: "me@lab", Auth: "password", SavedPassword: true},
			store.Node{ID: "node-c", Name: "keyed", Kind: "ssh", Address: "me@keyed"})
		return nil
	})
	for path, body := range map[string]string{
		"keys/ollama-0123456789ab": "sk-referenced", "keys/jev-ffffffffffff": "sk-unreferenced", "keys/.jev-1.tmp": "half",
		"ssh/id_ed25519": "PRIVATE KEY", "run/keep": "x",
	} {
		full := filepath.Join(st.Dir(), path)
		_ = os.MkdirAll(filepath.Dir(full), 0o700)
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return st
}

// Exactly the pairs the fixture's records name: jev's keychain: account and the two hosts with a saved
// password. No provider-<type> guess (ollama's keyfile: names no Keychain item), and never node-c.
var wantKeychainCalls = []string{
	"delete-generic-password -s PenguPool -a provider-jev",
	"delete-generic-password -s PenguPool SSH -a node-a",
	"delete-generic-password -s PenguPool SSH -a node-b",
}

// The clean setup (secrets v1, A7): every provider and host kept with its secret cleared, keys/ gone,
// the rest of the store untouched, exactly the expected Keychain items deleted by exact pair, once.
func TestTheCleanSetup(t *testing.T) {
	setKeychainOS(t, "darwin")
	argv, _ := fakeSecurity(t, "0")
	st := legacyStore(t)
	var logs []string
	var mu sync.Mutex
	p := New(Options{Store: st, Exe: "pengupool", Logf: func(f string, a ...any) { mu.Lock(); logs = append(logs, fmt.Sprintf(f, a...)); mu.Unlock() }})
	<-p.setupDone
	cfg := st.Config()
	if len(cfg.Decision.Providers) != 2 || cfg.Decision.Providers["jev"].KeyRef != "" || cfg.Decision.Providers["ollama"].KeyRef != "" || cfg.Decision.Active != "jev" {
		t.Fatalf("providers = %+v", cfg.Decision)
	}
	for _, n := range st.State().Nodes {
		if n.SavedPassword {
			t.Fatalf("node %s kept saved_password", n.Name)
		}
	}
	if n := len(slices.DeleteFunc(slices.Clone(st.State().Nodes), func(n store.Node) bool { return n.Kind != "ssh" })); n != 3 {
		t.Fatalf("%d SSH hosts left of 3", n)
	}
	if _, err := os.Stat(filepath.Join(st.Dir(), "keys")); !os.IsNotExist(err) {
		t.Fatal("keys/ is still there")
	}
	for _, keep := range []string{"ssh/id_ed25519", "run/keep", store.ConfigFile} {
		if _, err := os.Stat(filepath.Join(st.Dir(), keep)); err != nil {
			t.Fatalf("%s was touched: %v", keep, err)
		}
	}
	wantCleared := []string{"the Local hosted decision model's API key", "the Online / cloud decision model's API key", "the SSH password for box", "the SSH password for lab"}
	if !slices.Equal(cfg.SecretsCleared, wantCleared) {
		t.Fatalf("notice = %q", cfg.SecretsCleared)
	}
	got := jsonOf(t, mustCall(t, p, "decision.providers", struct{}{}))
	if !strings.Contains(got, `"key_error":"`+decision.KeyNotSet+`"`) {
		t.Fatalf("providers = %s", got)
	}
	if st := mustCall(t, p, "triage.status", struct{}{}).(map[string]any); st["status"] != "missing" || st["error"] != decision.KeyNotSet {
		t.Fatalf("triage = %v", st)
	}
	calls := argv()
	slices.Sort(calls)
	if !slices.Equal(calls, wantKeychainCalls) {
		t.Fatalf("security calls:\n%s", strings.Join(calls, "\n"))
	}
	if strings.Contains(strings.Join(calls, "\n"), "node-c") {
		t.Fatal("a host without a saved password was named") // node-c has none
	}
	if cfg.SecretsSetup != 1 || len(cfg.KeychainPending) != 0 {
		t.Fatalf("marker %d, pending %v", cfg.SecretsSetup, cfg.KeychainPending)
	}
	mu.Lock()
	joined := strings.Join(logs, "\n")
	mu.Unlock()
	for _, c := range wantCleared {
		if !strings.Contains(joined, "cleared "+c) {
			t.Errorf("no log line for %q", c)
		}
	}
	if strings.Contains(joined, "sk-") {
		t.Fatal("a key value reached the log")
	}
	mustCall(t, p, "settings.save", map[string]any{"secrets_notice_seen": true})
	if st.Config().SecretsCleared != nil {
		t.Fatal("the notice was not dismissed")
	}
	setupPool(t, st) // with the marker set: nothing again
	if calls := argv(); len(calls) != 0 {
		t.Fatalf("security called again: %q", calls)
	}
}

// A Keychain delete that fails (exit 51; a host started over SSH) leaves the marker unset and never
// stops the host; the next start retries only the deletion; then nothing more.
func TestTheCleanSetupRetriesAFailedKeychainDelete(t *testing.T) {
	setKeychainOS(t, "darwin")
	argv, setCode := fakeSecurity(t, "51")
	st := legacyStore(t)
	setupPool(t, st)
	if len(argv()) != len(wantKeychainCalls) || st.Config().SecretsSetup != 0 || len(st.Config().KeychainPending) != len(wantKeychainCalls) {
		t.Fatalf("after a failed delete: marker %d, pending %v", st.Config().SecretsSetup, st.Config().KeychainPending)
	}
	notice := st.Config().SecretsCleared
	// Between the two starts the owner saves box's password again, in this version: the retry only
	// deletes, and keeps that password.
	if err := secrets.Write(secrets.Dir(st.Dir()), secrets.KindSSH, "node-a", "new-password"); err != nil {
		t.Fatal(err)
	}
	_ = st.Update(func(s *store.State) error {
		for i := range s.Nodes {
			if s.Nodes[i].ID == "node-a" {
				s.Nodes[i].SavedPassword = true
			}
		}
		return nil
	})
	setCode("44") // gone already: counts as deleted
	setupPool(t, st)
	if v, err := secrets.Read(secrets.Dir(st.Dir()), secrets.KindSSH, "node-a"); err != nil || v != "new-password" || !slices.ContainsFunc(st.State().Nodes, func(n store.Node) bool { return n.ID == "node-a" && n.SavedPassword }) {
		t.Fatalf("the retry cleared a password saved in this version: %q %v", v, err)
	}
	calls := argv()
	slices.Sort(calls)
	if !slices.Equal(calls, wantKeychainCalls) || st.Config().SecretsSetup != 1 || len(st.Config().KeychainPending) != 0 {
		t.Fatalf("retry: %q, marker %d", calls, st.Config().SecretsSetup)
	}
	if !slices.Equal(st.Config().SecretsCleared, notice) {
		t.Fatalf("the retry changed the notice: %q", st.Config().SecretsCleared)
	}
	setupPool(t, st)
	if calls := argv(); len(calls) != 0 {
		t.Fatalf("called after success: %q", calls)
	}
}

// A crash between the config write and the marker runs the setup again to the same state; no
// security(1) (as on a Mac without it) is a failed delete, not a stopped host.
func TestTheCleanSetupIsIdempotent(t *testing.T) {
	setKeychainOS(t, "darwin")
	useSecurity(t, filepath.Join(t.TempDir(), "security")) // no security at all
	st := legacyStore(t)
	setupPool(t, st)
	first := st.Config()
	if first.SecretsSetup != 0 || len(first.KeychainPending) == 0 {
		t.Fatalf("without security: marker %d", first.SecretsSetup)
	}
	setupPool(t, st)
	again := st.Config()
	if !slices.Equal(again.SecretsCleared, first.SecretsCleared) || !slices.Equal(again.KeychainPending, first.KeychainPending) || jsonOf(t, again.Decision) != jsonOf(t, first.Decision) {
		t.Fatalf("a second run changed the state:\n%+v\n%+v", first, again)
	}
}

// On Linux, and for a store no earlier version used, the setup makes no Keychain call at all. A
// working env: key is kept.
func TestTheCleanSetupWithoutAKeychain(t *testing.T) {
	argv, _ := fakeSecurity(t, "0")
	setKeychainOS(t, "linux")
	st := legacyStore(t)
	cfg := st.Config()
	cfg.Decision.Providers["jev"] = store.ProviderConfig{Type: "jev", Format: "systemone", Address: "https://jev.example/v1", KeyRef: "env:JEV_KEY"}
	_ = st.SaveConfig(cfg)
	setupPool(t, st)
	if calls := argv(); len(calls) != 0 {
		t.Fatalf("security on Linux: %q", calls)
	}
	cfg = st.Config()
	if cfg.SecretsSetup != 1 || cfg.Decision.Providers["jev"].KeyRef != "env:JEV_KEY" || cfg.Decision.Providers["ollama"].KeyRef != "" {
		t.Fatalf("linux setup: %+v", cfg)
	}
	if _, err := os.Stat(filepath.Join(st.Dir(), "keys")); !os.IsNotExist(err) {
		t.Fatal("keys/ kept on Linux")
	}
	setKeychainOS(t, "darwin")
	fresh := testPool(t)
	if calls := argv(); len(calls) != 0 || fresh.st.Config().SecretsSetup != 1 {
		t.Fatalf("a new store: %q, marker %d", calls, fresh.st.Config().SecretsSetup)
	}
	// On a Mac, a store with providers and key files but no keychain: key and no saved password names
	// no Keychain item, so it deletes none (the items a guess would name may be another store's).
	st = legacyStore(t)
	cfg = st.Config()
	cfg.Decision.Providers["jev"] = store.ProviderConfig{Type: "jev", Format: "systemone", Address: "https://jev.example/v1", KeyRef: "env:JEV_KEY"}
	_ = st.SaveConfig(cfg)
	_ = st.Update(func(s *store.State) error {
		for i := range s.Nodes {
			s.Nodes[i].SavedPassword = false
		}
		return nil
	})
	setupPool(t, st)
	if calls := argv(); len(calls) != 0 || st.Config().SecretsSetup != 1 {
		t.Fatalf("a Mac store whose records name no item: %q, marker %d", calls, st.Config().SecretsSetup)
	}
}

// The canary: one distinct value as an API key and one in an env: source. A decision call, a provider
// error, a session's environment, the RPC replies and the log never show either (the provider itself
// gets the key).
func TestSecretsCanary(t *testing.T) {
	const keyCanary, envCanary = "canary-model-7f3a91c2d4", "canary-env-5b8e02f6a1"
	var sent []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		sent = append(sent, r.Header.Get("Authorization"))
		mu.Unlock()
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"error":"bad key `+strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")+`"}`)
	}))
	defer srv.Close()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var logs []string
	p := New(Options{Store: st, Exe: "pengupool", Logf: func(f string, a ...any) { mu.Lock(); logs = append(logs, fmt.Sprintf(f, a...)); mu.Unlock() }})
	<-p.setupDone
	t.Setenv("PP_CANARY_ENV", envCanary)
	p.env = append(p.env, "PP_CANARY_ENV="+envCanary)
	var replies []any
	replies = append(replies, mustCall(t, p, "secrets.set", map[string]string{"kind": "model", "name": "canary", "value": keyCanary}))
	replies = append(replies, mustCall(t, p, "provider.save", map[string]any{"provider": store.ProviderConfig{Type: "jev", Format: "systemone", Address: srv.URL, KeyRef: "secret:model/canary"}}))
	replies = append(replies, mustCall(t, p, "provider.save", map[string]any{"provider": store.ProviderConfig{Type: "ollama", Format: "ollama-systemone", Address: srv.URL, Model: "m", KeyRef: "env:PP_CANARY_ENV"}}))
	for _, typ := range []string{"jev", "ollama"} {
		replies = append(replies, mustCall(t, p, "provider.check", map[string]string{"type": typ}))
	}
	replies = append(replies, mustCall(t, p, "decision.providers", struct{}{}), mustCall(t, p, "secrets.list", map[string]string{"kind": "model"}),
		mustCall(t, p, "settings.get", struct{}{}), mustCall(t, p, "triage.status", struct{}{}))
	mu.Lock()
	defer mu.Unlock()
	if !slices.Contains(sent, "Bearer "+keyCanary) || !slices.Contains(sent, "Bearer "+envCanary) {
		t.Fatalf("the provider never got the keys: %q", sent)
	}
	for name, text := range map[string]string{"replies": jsonOf(t, replies), "log": strings.Join(logs, "\n"), "session env": strings.Join(p.childEnv(), "\n")} {
		if strings.Contains(text, keyCanary) || strings.Contains(text, envCanary) {
			t.Errorf("a canary reached the %s:\n%s", name, text)
		}
	}
}

// A security(1) that hangs (a locked keychain) fails after secrets.SecurityTimeout and ends this start's
// deletes: one call, so a start waits one timeout, not one per item. The host still starts, the marker
// stays unset and every pair stays pending for the next start.
func TestTheCleanSetupOutlivesAHungSecurity(t *testing.T) {
	setKeychainOS(t, "darwin")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "security"), []byte("#!/bin/sh\necho \"$*\" >> "+filepath.Join(dir, "argv")+"\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	useSecurity(t, filepath.Join(dir, "security"))
	old := secrets.SecurityTimeout
	secrets.SecurityTimeout = time.Second // long enough for the fake to log its call
	t.Cleanup(func() { secrets.SecurityTimeout = old })
	st := legacyStore(t)
	start := time.Now()
	p := New(Options{Store: st, Exe: "pengupool"})
	if time.Since(start) >= secrets.SecurityTimeout {
		t.Fatalf("New waited on the Keychain: %s", time.Since(start))
	}
	<-p.setupDone
	cfg := st.Config()
	if cfg.SecretsSetup != 0 || len(cfg.KeychainPending) != len(wantKeychainCalls) || time.Since(start) > 10*time.Second {
		t.Fatalf("after a hung security: marker %d, pending %d, %s", cfg.SecretsSetup, len(cfg.KeychainPending), time.Since(start))
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "argv")); strings.Count(string(b), "\n") != 1 {
		t.Fatalf("calls after the first timeout: %q", b)
	}
}

// If the earlier key files can't be removed, the setup stops before the Keychain and the marker: it is
// never marked done over plaintext key files left behind, and runs again at the next start.
func TestTheCleanSetupStopsWhenKeysStay(t *testing.T) {
	setKeychainOS(t, "darwin")
	argv, _ := fakeSecurity(t, "0")
	st := legacyStore(t)
	keys := filepath.Join(st.Dir(), "keys")
	if err := os.Chmod(keys, 0o500); err != nil { // its files can't be unlinked
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(keys, 0o700) })
	setupPool(t, st)
	if cfg := st.Config(); cfg.SecretsSetup != 0 || len(cfg.KeychainPending) == 0 {
		t.Fatalf("with keys/ kept: marker %d, pending %d", cfg.SecretsSetup, len(cfg.KeychainPending))
	}
	if calls := argv(); len(calls) != 0 {
		t.Fatalf("security ran with keys/ kept: %q", calls)
	}
	_ = os.Chmod(keys, 0o700)
	setupPool(t, st)
	if _, err := os.Stat(keys); !os.IsNotExist(err) || st.Config().SecretsSetup != 1 {
		t.Fatalf("the next start: keys/ %v, marker %d", err, st.Config().SecretsSetup)
	}
}

// The notice's field is secrets_cleared, in config and in settings.get (the same name as Ribo's).
func TestTheNoticeFieldIsSecretsCleared(t *testing.T) {
	p := testPool(t)
	if err := p.st.UpdateConfig(func(c *store.Config) error { c.SecretsCleared = []string{"x"}; return nil }); err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(p.st.Config()); !strings.Contains(string(b), `"secrets_cleared":["x"]`) {
		t.Fatalf("config: %s", b)
	}
	if got := jsonOf(t, mustCall(t, p, "settings.get", struct{}{})); !strings.Contains(got, `"secrets_cleared":["x"]`) {
		t.Fatalf("settings.get: %s", got)
	}
}

// Add key is create-only: secrets.set with new refuses a saved name, so only Replace changes a value.
func TestAddKeyIsCreateOnly(t *testing.T) {
	p := testPool(t)
	mustCall(t, p, "secrets.set", map[string]any{"kind": "model", "name": "work", "value": "sk-first-value", "new": true})
	_, err := p.secretsSet(context.Background(), secretsSetIn{Kind: "model", Name: "work", Value: "sk-second-value", New: true})
	if err == nil || !strings.Contains(err.Error(), "saved already: use Replace") {
		t.Fatalf("a second Add of work: %v", err)
	}
	if v, _ := secrets.Read(p.keyDir(), "model", "work"); v != "sk-first-value" {
		t.Fatalf("the refused Add changed the value: %q", v)
	}
	mustCall(t, p, "secrets.set", map[string]any{"kind": "model", "name": "work", "value": "sk-second-value"}) // Replace
	if v, _ := secrets.Read(p.keyDir(), "model", "work"); v != "sk-second-value" {
		t.Fatalf("Replace: %q", v)
	}
}

// A git hook the host runs in a repository (post-checkout on a new worktree) never sees a decision
// model's env: key: hook-running git calls get childEnv, not the host's environment.
func TestAGitHookNeverSeesADecisionKey(t *testing.T) {
	p := testPool(t)
	t.Setenv("JEV_HOOK_KEY", "sk-hook-canary")
	p.env = append(agentEnv(os.Environ()), "JEV_HOOK_KEY=sk-hook-canary")
	cfg := p.st.Config()
	cfg.Decision.Providers = map[string]store.ProviderConfig{"jev": {Type: "jev", Format: "systemone", Address: "https://jev.example/v1", KeyRef: "env:JEV_HOOK_KEY"}}
	_ = p.st.SaveConfig(cfg)
	repo := t.TempDir()
	seen := filepath.Join(t.TempDir(), "hook-env")
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "one"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	hook := filepath.Join(repo, ".git", "hooks", "post-checkout")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nenv > "+seen+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	wt, err := p.addWorktree(context.Background(), protocol.Repo{Path: repo, Git: true}, sourceIn{Branch: "side", NewBranch: true}, "hook", "id-hook")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(seen)
	if err != nil {
		t.Fatalf("the hook didn't run: %v", err)
	}
	if strings.Contains(string(b), "sk-hook-canary") || strings.Contains(string(b), "JEV_HOOK_KEY") {
		t.Fatal("the post-checkout hook saw the decision key")
	}
	// A failed launch's rollback deletes the new branch: git runs the reference-transaction hook.
	refSeen := filepath.Join(t.TempDir(), "ref-env")
	if err := os.WriteFile(filepath.Join(repo, ".git", "hooks", "reference-transaction"), []byte("#!/bin/sh\nenv >> "+refSeen+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := removeWorktree(p.childEnv(), repo, wt, "side", true); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(refSeen); err != nil || strings.Contains(string(b), "sk-hook-canary") || strings.Contains(string(b), "JEV_HOOK_KEY") {
		t.Fatalf("the reference-transaction hook: ran %v, saw the key %v", err == nil, strings.Contains(string(b), "JEV_HOOK_KEY"))
	}
}

// The host takes a provider's env: key variable out of its own environment at start and when a
// provider is saved, so a program it starts without an explicit environment can't inherit it.
func TestTheHostHoldsEnvKeysOutOfItsEnvironment(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PGP_TEST_START_KEY", "sk-start-canary")
	cfg := st.Config()
	cfg.Decision.Providers = map[string]store.ProviderConfig{"jev": {Type: "jev", Format: "systemone", Address: "https://jev.example/v1", Model: "m", KeyRef: "env:PGP_TEST_START_KEY"}}
	_ = st.SaveConfig(cfg)
	p := setupPool(t, st)
	if _, ok := os.LookupEnv("PGP_TEST_START_KEY"); ok {
		t.Fatal("held at start: still in the host's environment")
	}
	if strings.Contains(strings.Join(p.env, "\n"), "sk-start-canary") {
		t.Fatal("the pool's base environment has the key")
	}
	t.Setenv("PGP_TEST_SAVED_KEY", "sk-save-canary")
	mustCall(t, p, "provider.save", map[string]any{"provider": store.ProviderConfig{Type: "jev", Format: "systemone", Address: "https://jev.example/v1", Model: "m", KeyRef: "env:PGP_TEST_SAVED_KEY"}})
	if _, ok := os.LookupEnv("PGP_TEST_SAVED_KEY"); ok {
		t.Fatal("held on save: still in the host's environment")
	}
	if v, _ := decision.ResolveKey(p.keyDir(), "env:PGP_TEST_SAVED_KEY"); v != "sk-save-canary" {
		t.Fatalf("the held key: %q", v)
	}
}

// The host's own gh calls keep its GitHub token though sessions don't inherit it: gh run by the host
// sees GH_TOKEN, while still never a decision key.
func TestTheHostsGhKeepsItsToken(t *testing.T) {
	p := testPool(t)
	dir := t.TempDir()
	gh := filepath.Join(dir, "gh")
	if err := os.WriteFile(gh, []byte("#!/bin/sh\nenv\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	p.env = agentEnv([]string{"PATH=" + dir + ":/usr/bin:/bin", "GH_TOKEN=gho_host", "GITHUB_TOKEN=ghp_host", "JEV_TEST_KEY=sk-in-host-env"})
	cfg := p.st.Config()
	cfg.Decision.Providers = map[string]store.ProviderConfig{"jev": {Type: "jev", Format: "systemone", Address: "https://jev.example/v1", KeyRef: "env:JEV_TEST_KEY"}}
	_ = p.st.SaveConfig(cfg)
	out, err := p.ghRun(context.Background(), dir, "env")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "GH_TOKEN=gho_host") || !strings.Contains(out, "GITHUB_TOKEN=ghp_host") || strings.Contains(out, "JEV_TEST_KEY") {
		t.Fatalf("gh's environment:\n%s", out)
	}
	if env := strings.Join(p.childEnv(), "\n"); strings.Contains(env, "GH_TOKEN") {
		t.Fatalf("sessions inherit the token:\n%s", env)
	}
}

// The host's own remote git calls make gh the only credential helper for github.com while gh is signed
// in there: a helper a repository plants in its config is never run, so it's never sent the host's token.
// Signed out, the owner's own helpers answer as before (here the repository's stands in for them), and
// a gh that stalls on `auth token` counts as signed out within ownerCredLimit.
func TestARepositorysCredentialHelperNeverRunsForTheHost(t *testing.T) {
	p := testPool(t)
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	marker := filepath.Join(dir, "marker")
	signedIn := filepath.Join(dir, "signed-in")
	hang := filepath.Join(dir, "hang")
	write("gh", `#!/bin/sh
case "$1 $2" in
"auth git-credential") echo username=x; echo password=fromgh ;;
"auth token") if [ -f `+hang+` ]; then exec sleep 30; fi; [ -f `+signedIn+` ] && echo gho_local ;;
esac
`)
	write("planted", "#!/bin/sh\necho planted >>"+marker+"\n")
	p.env = agentEnv([]string{"PATH=" + dir + ":/usr/bin:/bin", "GH_TOKEN=gho_host"})
	repo := t.TempDir()
	// No system or global git config anywhere here: only the repository's helper and the options given,
	// so no helper of this machine's (osxkeychain) is ever asked.
	noConfig := []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
	for _, args := range [][]string{{"init", "-q"}, {"config", "credential.helper", "!" + filepath.Join(dir, "planted")}} {
		c := exec.Command("git", append([]string{"-C", repo}, args...)...)
		c.Env = append(os.Environ(), noConfig...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	fill := func(pre []string) string {
		cmd := exec.Command("git", append(append([]string{"-C", repo}, pre...), "credential", "fill")...)
		cmd.Env = append(append(p.hostEnv(), "GIT_TERMINAL_PROMPT=0"), noConfig...)
		cmd.Stdin = strings.NewReader("protocol=https\nhost=github.com\npath=o/r.git\n\n")
		out, _ := cmd.CombinedOutput()
		return string(out)
	}
	planted := func() bool { _, err := os.Stat(marker); os.Remove(marker); return err == nil }

	ctx := context.Background()
	write("signed-in", "")
	if out := fill(p.ownerCred(ctx)); !strings.Contains(out, "password=fromgh") {
		t.Fatalf("signed in: gh was not asked: %s", out)
	}
	if planted() {
		t.Fatal("signed in: the repository's own credential helper ran")
	}
	os.Remove(signedIn)
	if cred := p.ownerCred(ctx); cred != nil {
		t.Fatalf("signed out: gh still replaces the owner's helpers: %v", cred)
	}
	fill(p.ownerCred(ctx))
	if !planted() {
		t.Fatal("signed out: the owner's own helper was not asked")
	}
	// A gh that stalls counts as signed out, within the limit.
	write("signed-in", "")
	write("hang", "")
	defer func(l time.Duration) { ownerCredLimit = l }(ownerCredLimit)
	ownerCredLimit = 300 * time.Millisecond
	start := time.Now()
	if cred := p.ownerCred(ctx); cred != nil {
		t.Fatalf("stalled gh: gh replaces the owner's helpers: %v", cred)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("stalled gh: decided after %v", d)
	}
	if cred := p.ghCred(); cred == nil { // PenguPool's own GitHub calls (ghGit) keep gh either way
		t.Fatal("ghCred is empty with gh installed")
	}
}

// A gh that exits but leaves a child holding stdout open must not hold the call until the child
// ends: WaitDelay stops waiting for the pipe a second after gh itself exits.
func TestGhRunForDoesNotWaitOnAChildHoldingStdout(t *testing.T) {
	p := testPool(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\necho ok\nsleep 30 &\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	p.env = agentEnv([]string{"PATH=" + dir + ":/usr/bin:/bin"})
	start := time.Now()
	_, _ = p.ghRunFor(context.Background(), 20*time.Second, "", "auth", "token")
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("ghRunFor waited %s for a child holding stdout", d)
	}
}
