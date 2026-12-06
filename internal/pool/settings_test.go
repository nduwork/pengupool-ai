package pool

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/nduwork/pengupool-ai/internal/decision"
	"github.com/nduwork/pengupool-ai/internal/store"
)

// A decision model of a kind or format no longer spoken is removed at start, and stops being active.
func TestRetiredProvidersDropAtStart(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := st.Config()
	cfg.Decision.Active = "openrouter"
	cfg.Decision.Providers = map[string]store.ProviderConfig{
		"openrouter": {Type: "openrouter", Format: "openai-chat", Address: "https://openrouter.ai/api/v1", Model: "m", KeyRef: "env:K"},
		"jev":        {Type: "jev", Format: "openai-responses", Address: "https://x/v1", Model: "m", KeyRef: "env:K"},
		"ollama":     {Type: "ollama", Format: "ollama-systemone", Address: "http://127.0.0.1:11434", Model: "m"},
	}
	_ = st.SaveConfig(cfg)
	New(Options{Store: st, Exe: "pengupool"})
	if d := st.Config().Decision; d.Active != "" || len(d.Providers) != 1 || d.Providers["ollama"].Model != "m" {
		t.Fatalf("decision = %+v", d)
	}
}

// A saved Muse Spark model (a kind no longer offered) is removed at start with a note, and saving any
// model clears the note; an earlier version's "spark" settings are dropped from config.json.
func TestMuseSparkRemovedWithANote(t *testing.T) {
	dir := t.TempDir()
	meta := `"meta":{"type":"meta","format":"meta-chat","address":"https://api.meta.ai/v1","model":"muse-spark-1.3","key_ref":"keychain:provider-meta"}`
	cfg := `{"version":` + strconv.Itoa(store.Version) + `,"decision":{"active":"meta","spark":{"model":"m","key_ref":"env:K"},"providers":{` + meta + `}}}`
	if err := os.WriteFile(filepath.Join(dir, store.ConfigFile), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	p := New(Options{Store: st, Exe: "pengupool"})
	d := st.Config().Decision
	want := store.RemovedProvider{Type: "meta", Format: "meta-chat", Model: "muse-spark-1.3", Active: true}
	if d.Active != "" || len(d.Providers) != 0 || len(d.Removed) != 1 || d.Removed[0] != want {
		t.Fatalf("decision = %+v", d)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, store.ConfigFile)); strings.Contains(string(b), `"spark"`) {
		t.Fatalf("config.json still has the old settings:\n%s", b)
	}
	r, _ := call(t, p, true, "triage.status", map[string]any{})
	if m := r.(map[string]any); m["status"] != "missing" || m["removed"] != want {
		t.Fatalf("triage.status = %+v", m)
	}
	if _, err := p.providerSave(context.Background(), providerSaveIn{Provider: store.ProviderConfig{Type: "meta", Format: "meta-chat", Address: "https://api.meta.ai/v1", Model: "m", KeyRef: "env:K"}}); err == nil {
		t.Fatal("a Muse Spark model was saved")
	}
	if _, err := p.providerSave(context.Background(), providerSaveIn{Provider: store.ProviderConfig{Type: "ollama", Format: "ollama-systemone", Address: "http://127.0.0.1:11434", Model: "m"}}); err != nil {
		t.Fatal(err)
	}
	if rm := st.Config().Decision.Removed; len(rm) != 0 {
		t.Fatalf("the note outlived a save: %+v", rm)
	}
}

// A saved chat-format triage model is removed at start, and the note says so until that type is saved again.
func TestChatTriageModelRemovedWithANote(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := st.Config()
	cfg.Decision.Active = "ollama"
	cfg.Decision.Providers = map[string]store.ProviderConfig{"ollama": {Type: "ollama", Format: "openai-chat", Address: "http://127.0.0.1:11434", Model: "llama3.1:8b"}}
	_ = st.SaveConfig(cfg)
	p := New(Options{Store: st, Exe: "pengupool"})
	d := st.Config().Decision
	want := store.RemovedProvider{Type: "ollama", Format: "openai-chat", Model: "llama3.1:8b", Active: true}
	if d.Active != "" || len(d.Providers) != 0 || len(d.Removed) != 1 || d.Removed[0] != want {
		t.Fatalf("decision = %+v", d)
	}
	r, _ := call(t, p, true, "triage.status", map[string]any{})
	if m := r.(map[string]any); m["status"] != "missing" || m["removed"] != want {
		t.Fatalf("triage.status = %+v", m)
	}
	r, _ = call(t, p, true, "decision.providers", map[string]any{})
	if rm := r.(map[string]any)["removed"].([]store.RemovedProvider); len(rm) != 1 {
		t.Fatalf("decision.providers removed = %+v", rm)
	}
	if _, err := p.providerSave(context.Background(), providerSaveIn{Provider: store.ProviderConfig{Type: "ollama", Format: "openai-chat", Address: "http://127.0.0.1:11434", Model: "m"}}); err == nil {
		t.Fatal("a chat-format triage model was saved")
	}
	if _, err := p.providerSave(context.Background(), providerSaveIn{Provider: store.ProviderConfig{Type: "ollama", Format: "ollama-systemone", Address: "http://127.0.0.1:11434", Model: "m"}}); err != nil {
		t.Fatal(err)
	}
	if rm := st.Config().Decision.Removed; len(rm) != 0 {
		t.Fatalf("the note outlived a save of its type: %+v", rm)
	}
	r, _ = call(t, p, true, "triage.status", map[string]any{})
	if _, ok := r.(map[string]any)["removed"]; ok {
		t.Fatal("triage.status still reports the removed model")
	}
}

// Only a retired kind or format retires a saved model (secrets v1, A7 step 1): one with a fault of its
// own (a bad address, a key that is empty or no longer valid) is kept, and shows why, rather than
// vanish; a retired type is still dropped.
func TestOnlyARetiredKindOrFormatDropsAModel(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := st.Config()
	cfg.Decision.Active = "jev"
	cfg.Decision.Providers = map[string]store.ProviderConfig{
		"ollama": {Type: "ollama", Format: "ollama-systemone", Address: "ftp://x", Model: "m"},
		"jev":    {Type: "jev", Format: "systemone", Address: "https://jev.example/v1", KeyRef: "keyfile:../nope"},
		"meta":   {Type: "meta", Format: "meta-chat", Address: "https://api.meta.ai/v1", Model: "m"},
	}
	_ = st.SaveConfig(cfg)
	New(Options{Store: st, Exe: "pengupool"})
	d := st.Config().Decision
	if _, ok := d.Providers["meta"]; ok {
		t.Fatal("a retired type was kept")
	}
	if _, ok := d.Providers["ollama"]; !ok {
		t.Fatal("a model with a bad address was dropped")
	}
	if jev, ok := d.Providers["jev"]; !ok || jev.KeyRef != "" || d.Active != "jev" {
		t.Fatalf("the keyless model was not kept with its key cleared: %+v", d)
	}
}

// A key goes only where a saved provider already sends it: the picked key_ref is never sent to an address the
// request names, nor a host variable no provider uses (security review of #179).
func TestProviderModelsKeepsTheKeyToItsAddress(t *testing.T) {
	var auths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auths = append(auths, r.Header.Get("Authorization"))
		io.WriteString(w, `{"data":[{"id":"m"}]}`)
	}))
	defer srv.Close()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PP_TEST_SAVED_KEY", "saved-key")
	t.Setenv("PP_TEST_PICKED_KEY", "typed")
	p := New(Options{Store: st, Exe: "pengupool"}) // (it drops online providers at start, so save after)
	cfg := st.Config()
	cfg.Decision.Providers = map[string]store.ProviderConfig{
		"other": {Type: "other", Format: "openai-chat", Address: srv.URL + "/v1", Model: "m", KeyRef: "env:PP_TEST_SAVED_KEY"},
		"jev":   {Type: "jev", Format: "systemone", Address: srv.URL + "/v3", Model: "m", KeyRef: "env:PP_TEST_PICKED_KEY"},
	}
	if err := st.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, in := range []providerModelsIn{
		{Type: "other"}, // the saved address
		{Type: "other", Address: srv.URL + "/v1/"},                                  // the same, with a slash
		{Type: "other", Address: srv.URL + "/v2"},                                   // another address
		{Type: "other", Address: srv.URL + "/v2", KeyRef: "env:PP_TEST_PICKED_KEY"}, // a picked key to an address the request names
		{Type: "other", KeyRef: "env:HOME"},                                         // a host variable no provider uses
		{Type: "other", Address: srv.URL + "/v3", KeyRef: "env:PP_TEST_PICKED_KEY"}, // where jev already sends it
		{Type: "other", KeyRef: "env:PP_TEST_PICKED_KEY"},                           // jev's key to other's address
	} {
		if _, err := p.providerModels(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	if want := []string{"Bearer saved-key", "Bearer saved-key", "", "", "", "Bearer typed", ""}; !slices.Equal(auths, want) {
		t.Fatalf("auth headers %q, want %q", auths, want)
	}
}

// A saved model is made the triage model only after the host's own connection check of exactly those
// settings passed; saving it again needs a new pass.
func TestActivateNeedsAPassingCheck(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"model":"m","answers":{"build_failed":{"noul":0.95},"next":{"choice":"fix_errors","probabilities":{"fix_errors":0.9,"push_now":0.05,"write_docs":0.05}},"errors":{"score":2}}}`))
	}))
	defer srv.Close()
	p, st := twoTeams(t)
	pc := map[string]any{"type": "ollama", "format": "ollama-systemone", "address": srv.URL, "model": "m"}
	checked := func() []string {
		r, _ := call(t, p, true, "decision.providers", map[string]any{})
		return r.(map[string]any)["checked"].([]string)
	}
	if _, err := call(t, p, true, "provider.save", map[string]any{"provider": pc}); err != nil {
		t.Fatal(err)
	}
	if _, err := call(t, p, true, "provider.activate", map[string]any{"type": "ollama"}); err == nil || !strings.Contains(err.Error(), "Run Check connection first") || st.Config().Decision.Active != "" {
		t.Fatalf("activated without a check: %v", err)
	}
	if r, err := call(t, p, true, "provider.check", map[string]any{"type": "ollama"}); err != nil || r.(map[string]any)["ok"] != true {
		t.Fatalf("check: %v %v", r, err)
	}
	if c := checked(); len(c) != 1 || c[0] != "ollama" {
		t.Fatalf("checked after a pass: %v", c)
	}
	if _, err := call(t, p, true, "provider.save", map[string]any{"provider": pc}); err != nil {
		t.Fatal(err)
	}
	if c := checked(); len(c) != 0 {
		t.Fatalf("checked after a re-save: %v", c)
	}
	if _, err := call(t, p, true, "provider.activate", map[string]any{"type": "ollama"}); err == nil || st.Config().Decision.Active != "" {
		t.Fatalf("activated after a re-save without a new check: %v", err)
	}
	_, _ = call(t, p, true, "provider.check", map[string]any{"type": "ollama"})
	if _, err := call(t, p, true, "provider.activate", map[string]any{"type": "ollama"}); err != nil || st.Config().Decision.Active != "ollama" {
		t.Fatalf("a checked model was not made active: %v", err)
	}
}

// A failed Ollama check names the Ollama the default model needs (0.40.4), not only System One's 0.35.
func TestOllamaCheckHintNamesTheDefaultModelsOllama(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close() // nothing answers
	p, _ := twoTeams(t)
	pc := map[string]any{"type": "ollama", "format": "ollama-systemone", "address": srv.URL, "model": defaultOllamaModel}
	if _, err := call(t, p, true, "provider.save", map[string]any{"provider": pc}); err != nil {
		t.Fatal(err)
	}
	r, err := call(t, p, true, "provider.check", map[string]any{"type": "ollama"})
	if err != nil {
		t.Fatal(err)
	}
	if h, _ := r.(map[string]any)["hint"].(string); !strings.Contains(h, "the default model, tev1:0.8b, needs 0.40.4 or later") {
		t.Fatalf("hint %q", h)
	}
}

// A save while a check runs (a new key under the same key reference looks the same in settings)
// keeps that check's pass from counting.
func TestSaveDuringCheckVoidsItsPass(t *testing.T) {
	asked, release := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(asked)
		<-release
		_, _ = w.Write([]byte(`{"model":"m","answers":{"build_failed":{"noul":0.95},"next":{"choice":"fix_errors","probabilities":{"fix_errors":0.9,"push_now":0.05,"write_docs":0.05}},"errors":{"score":2}}}`))
	}))
	defer srv.Close()
	p, st := twoTeams(t)
	pc := map[string]any{"type": "ollama", "format": "ollama-systemone", "address": srv.URL, "model": "m"}
	if _, err := call(t, p, true, "provider.save", map[string]any{"provider": pc}); err != nil {
		t.Fatal(err)
	}
	done := make(chan any, 1)
	go func() { r, _ := call(t, p, true, "provider.check", map[string]any{"type": "ollama"}); done <- r }()
	<-asked
	if _, err := call(t, p, true, "provider.save", map[string]any{"provider": pc}); err != nil {
		t.Fatal(err)
	}
	close(release)
	if r := <-done; r.(map[string]any)["ok"] != false || !strings.Contains(r.(map[string]any)["error"].(string), "saved again while it was checked") {
		t.Fatalf("a check that started before a save: %v", r)
	}
	if _, err := call(t, p, true, "provider.activate", map[string]any{"type": "ollama"}); err == nil || st.Config().Decision.Active != "" {
		t.Fatalf("a check that started before a save made the model active: %v", err)
	}
}

// Agents are told to run the CLI shell-quoted: the spelling the permission rules match.
func TestContextQuotesTheCLI(t *testing.T) {
	p, _ := twoTeams(t)
	p.exe = "/Applications/PenguPool AI.app/Contents/Resources/bin/pengupool"
	if c := p.renderContext("webaaaaaaaaa"); !strings.Contains(c, "`'"+p.exe+"' send --to ") {
		t.Fatalf("context does not quote the CLI:\n%s", c)
	}
}

// A saved jev model on the old defaults moves to the new ones only without a key: a key set for the old
// endpoint must never reach the new one. An edited one, or one with a key, stays as it is.
func TestOldJevDefaultsMoveOnlyWithoutAKey(t *testing.T) {
	old := store.ProviderConfig{Type: "jev", Format: "systemone", Address: oldJevAddress, Model: oldJevModel}
	keyed := old
	keyed.KeyRef = "secret:model/typesafe"
	edited := old
	edited.Model = "jev-pinned"
	for _, c := range []struct {
		name      string
		saved     store.ProviderConfig
		want      store.ProviderConfig
		logsMoved bool
		logsOld   bool
	}{
		{"keyless on the old defaults", old, store.ProviderConfig{Type: "jev", Format: "systemone", Address: jevAddress, Model: jevModel}, true, false},
		{"with a key", keyed, keyed, false, true},
		{"edited", edited, edited, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := testPool(t)
			var logs []string
			p.logf = func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
			cfg := p.st.Config()
			cfg.Decision.Providers = map[string]store.ProviderConfig{"jev": c.saved}
			if err := p.st.SaveConfig(cfg); err != nil {
				t.Fatal(err)
			}
			p.moveOldJevDefaults()
			if got := p.st.Config().Decision.Providers["jev"]; got != c.want {
				t.Fatalf("jev = %+v, want %+v", got, c.want)
			}
			all := strings.Join(logs, "\n")
			if strings.Contains(all, "moved to the new default") != c.logsMoved || strings.Contains(all, "still uses the old endpoint") != c.logsOld {
				t.Fatalf("logs = %q", all)
			}
			if strings.Contains(all, keyed.KeyRef) {
				t.Fatalf("the log names the key: %q", all)
			}
			if err := decision.ValidateSaved(p.st.Config().Decision.Providers["jev"]); err != nil {
				t.Fatalf("ValidateSaved: %v", err)
			}
		})
	}
}
