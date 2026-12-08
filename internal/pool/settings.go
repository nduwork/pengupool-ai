package pool

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nduwork/pengupool-ai/internal/decision"
	"github.com/nduwork/pengupool-ai/internal/gateway"
	"github.com/nduwork/pengupool-ai/internal/harness"
	"github.com/nduwork/pengupool-ai/internal/protocol"
	"github.com/nduwork/pengupool-ai/internal/secrets"
	"github.com/nduwork/pengupool-ai/internal/store"
)

// Decision model settings: two kinds of decision model, each saved separately; saving one does not
// activate it. Online is Jev (System One); local is a model Ollama serves on this machine. A model's key
// is an API key in the secrets store (secret:model/<name>, Settings › Environment) or a variable of
// the host's own environment (env:<VAR>); config.json keeps only that reference.

var providerTypes = map[string]bool{"ollama": true, "jev": true}

// errNothingRetired ends dropRetiredProviders' update without writing.
var errNothingRetired = errors.New("no retired decision models")

// dropRetiredProviders removes saved decision models of a kind or API format PenguPool no longer
// speaks (online chat services, the formats an earlier version had), so triage never fails on them
// call after call; the active one goes to "no model" and the log says so. Only the kind and the
// format retire a model: one whose key is missing or whose address was edited is kept, and shows why.
func (p *Pool) dropRetiredProviders() {
	if p.st.Config().Decision.RulesFallback { // removed: the triage model is required, there is no rules mode
		if err := p.st.UpdateConfig(func(c *store.Config) error { c.Decision.RulesFallback = false; return nil }); err == nil {
			p.logf("pool: \"If the model fails, use simple matching\" is removed; PenguPool needs a working triage model (Settings → Decision model)")
		}
	}
	var gone []string
	err := p.st.UpdateConfig(func(cfg *store.Config) error {
		gone = nil
		for k, pc := range cfg.Decision.Providers {
			if !providerTypes[pc.Type] || !slices.Contains(decision.Formats, pc.Format) {
				gone = append(gone, k)
				delete(cfg.Decision.Providers, k)
				// The note says triage no longer speaks the format. Saving that type clears it, and for a kind no
				// longer offered (Muse Spark, an old online kind) saving any model does.
				if !slices.Contains(decision.Formats, pc.Format) {
					cfg.Decision.Removed = slices.DeleteFunc(cfg.Decision.Removed, func(r store.RemovedProvider) bool { return r.Type == pc.Type })
					cfg.Decision.Removed = append(cfg.Decision.Removed, store.RemovedProvider{Type: pc.Type, Format: pc.Format, Model: pc.Model, Active: k == cfg.Decision.Active})
				}
			}
		}
		if len(gone) == 0 {
			return errNothingRetired
		}
		if _, ok := cfg.Decision.Providers[cfg.Decision.Active]; !ok {
			cfg.Decision.Active = ""
		}
		return nil
	})
	if errors.Is(err, errNothingRetired) {
		return
	}
	if err != nil {
		p.logf("pool: decision models no longer supported (%s): %v", strings.Join(gone, ", "), err)
		return
	}
	p.logf("pool: removed decision models no longer supported: %s; set one in Settings → Decision model", strings.Join(gone, ", "))
}

// defaultOllamaModel is the decision model Settings offers for Ollama; its model record (the registry's
// config blob) says "requires": "0.40.4".
const defaultOllamaModel = "tev1:0.8b"

func (p *Pool) providers(_ context.Context, _ struct{}) (any, error) {
	c := p.st.Config().Decision
	defaults := map[string]store.ProviderConfig{
		"ollama": {Type: "ollama", Format: "ollama-systemone", Address: "http://127.0.0.1:11434", Model: defaultOllamaModel},
		"jev":    {Type: "jev", Format: "systemone", Address: "https://openrouter.ai/api/alpha/decisions", Model: "~typesafe/jev-latest"},
	}
	checked := []string{}
	p.mu.Lock()
	for t, pc := range c.Providers {
		if p.passed[t] == pc {
			checked = append(checked, t)
		}
	}
	p.mu.Unlock()
	var providers map[string]providerView
	if c.Providers != nil {
		providers = map[string]providerView{}
		for t, pc := range c.Providers {
			v := providerView{ProviderConfig: pc}
			if err := decision.KeyError(pc, p.keyDir()); err != nil {
				v.KeyError = err.Error()
			}
			providers[t] = v
		}
	}
	keys := []string{}
	for _, e := range secrets.List(p.keyDir(), secrets.KindModel) {
		keys = append(keys, e.Name)
	}
	return map[string]any{
		"active": c.Active, "providers": providers, "checked": checked, "removed": c.Removed,
		"formats": decision.Formats, "thresholds": decision.Thresholds,
		"defaults": defaults, "keys": keys,
	}, nil
}

// providerView is a saved model as Settings shows it, with key_error when its key can't be used now
// (none set, an API key deleted, an env: variable the host lacks).
type providerView struct {
	store.ProviderConfig
	KeyError string `json:"key_error,omitempty"`
}

type providerSaveIn struct {
	// Provider's key_ref picks the key: secret:model/<name> (an API key saved under Settings ›
	// Environment) or env:<VAR>. The key itself never comes with a provider save.
	Provider store.ProviderConfig `json:"provider"`
}

func (p *Pool) providerSave(ctx context.Context, in providerSaveIn) (any, error) {
	pc := in.Provider
	if !providerTypes[pc.Type] {
		return nil, invalid("unknown provider type %q", pc.Type)
	}
	if err := decision.Validate(pc); err != nil {
		return nil, invalid("%v", err)
	}
	p.keySaveMu.Lock() // a key deleted meanwhile is either refused here or refused its delete
	defer p.keySaveMu.Unlock()
	if r, err := secrets.ParseRef(pc.KeyRef); err == nil && r.Env == "" && !secrets.Exists(p.keyDir(), r.Kind, r.Name) {
		return nil, invalid("there is no API key named %s: add it under Settings › Environment", r.Name)
	}
	var cfg store.Config
	if err := p.st.UpdateConfig(func(c *store.Config) error {
		if c.Decision.Providers == nil {
			c.Decision.Providers = map[string]store.ProviderConfig{}
		}
		c.Decision.Providers[pc.Type] = pc
		c.Decision.Removed = slices.DeleteFunc(c.Decision.Removed, func(r store.RemovedProvider) bool { return r.Type == pc.Type || !providerTypes[r.Type] })
		cfg = *c
		return nil
	}); err != nil {
		return nil, err
	}
	decision.HoldEnv(decision.EnvKeyNames(cfg.Decision.Providers)...) // a new env: key leaves the host's environment
	p.providerChanged(ctx, pc.Type, cfg.Decision.Active == pc.Type)
	return pc, nil
}

// providerChanged forgets a provider's passed check after its settings or its key changed: it is
// checked again before it can be made active, and the active one is checked again before it is trusted.
func (p *Pool) providerChanged(ctx context.Context, t string, active bool) {
	p.mu.Lock()
	delete(p.passed, t)
	if p.saves == nil {
		p.saves = map[string]int{}
	}
	p.saves[t]++
	if active {
		p.triageErr = triageUnchecked
	}
	p.mu.Unlock()
	if active {
		go p.checkTriage(context.WithoutCancel(ctx))
	}
}

type providerTypeIn struct {
	Type string `json:"type"`
}

// providerCheck is the explicit host-side connection check; a saved form is not a working
// connection until this passes.
func (p *Pool) providerCheck(ctx context.Context, in providerTypeIn) (any, error) {
	p.mu.Lock()
	saves := p.saves[in.Type]
	p.mu.Unlock()
	pc, ok := p.st.Config().Decision.Providers[in.Type]
	if !ok {
		return nil, notFound("save the %s provider first", in.Type)
	}
	res, items, err := decision.Check(ctx, pc, p.keyDir())
	pass := err == nil && !slices.ContainsFunc(items, func(c decision.CheckItem) bool { return !c.OK })
	p.mu.Lock()
	stale := p.saves[in.Type] != saves // saved while it ran: its answer is about what was there before
	if pass && !stale {
		if p.passed == nil {
			p.passed = map[string]store.ProviderConfig{}
		}
		p.passed[in.Type] = pc
	} else {
		delete(p.passed, in.Type)
	}
	p.mu.Unlock()
	if stale {
		return map[string]any{"ok": false, "error": "The provider was saved again while it was checked: run Check connection again."}, nil
	}
	if err != nil {
		hint, msg := "", strings.TrimPrefix(err.Error(), decision.ErrRefused.Error()+": ")
		if errors.Is(err, decision.ErrKeyRejected) {
			msg = "The provider rejected the API key: check the key and address."
		} else if decision.AnsweredOffFormat(err) {
			hint = "The model answered, but not in the decision format: pick a System One decision model."
		} else if pc.Type == "ollama" {
			hint = "Is Ollama running (`ollama serve`) and is the model pulled (`ollama pull " + pc.Model + "`)? System One needs Ollama 0.35 or later; the default model, " + defaultOllamaModel + ", needs 0.40.4 or later. PenguPool never installs Ollama or pulls weights."
		}
		return map[string]any{"ok": false, "error": msg, "hint": hint}, nil
	}
	out := map[string]any{"ok": pass, "model": res.Model, "latency_ms": res.Latency.Milliseconds(), "calibrated": res.Calibrated, "checks": items}
	if !pass {
		out["error"] = "The model answered in the decision format but got plain questions wrong; it is not fit to decide."
	}
	return out, nil
}

// providerActivate makes a saved model the triage model. PenguPool needs one: it cannot be set to
// none, and a model is made active only once the host's last connection check of exactly its saved
// settings passed.
func (p *Pool) providerActivate(_ context.Context, in providerTypeIn) (any, error) {
	if in.Type == "" {
		return nil, invalid("a triage model is required: PenguPool's memory and check-ins need one; pick a local (Ollama) or remote model")
	}
	cfg := p.st.Config()
	pc, ok := cfg.Decision.Providers[in.Type]
	if !ok {
		return nil, notFound("save the %s provider first", in.Type)
	}
	p.mu.Lock()
	checked := p.passed[in.Type] == pc
	p.mu.Unlock()
	if !checked {
		return nil, invalid("Run Check connection first: the %s model's saved settings have not passed their check", in.Type)
	}
	// The check's pass is for exactly these settings: one saved again meanwhile must be checked again.
	if err := p.st.UpdateConfig(func(c *store.Config) error {
		if c.Decision.Providers[in.Type] != pc {
			return invalid("Run Check connection first: the %s model was saved again after its check", in.Type)
		}
		c.Decision.Active = in.Type
		return nil
	}); err != nil {
		return nil, err
	}
	p.mu.Lock()
	p.triageErr = ""
	p.mu.Unlock()
	return nil, nil
}

// HTTPAddr reports the gateway's bound address.
var HTTPAddr func() string

func (p *Pool) settingsGet(_ context.Context, _ struct{}) (any, error) {
	cfg := p.st.Config()
	out := map[string]any{"store": p.st.Dir(), "executable": p.exe, "ollama_default": cfg.OllamaDefault, "agents": harness.Agents, "version": p.version}
	if HTTPAddr != nil {
		out["bound"] = HTTPAddr()
	}
	out["github"] = p.githubStatus()
	out["agent_permissions"] = p.agentPermissionsView()
	out["sync"] = p.syncView()
	out["backup"] = out["sync"]                 // the old name, kept one release
	out["os"] = hostOS                          // darwin or linux: the page hides what only macOS can do
	out["secrets_cleared"] = cfg.SecretsCleared // the clean setup's one-time notice; null once dismissed
	return out, nil
}

type settingsIn struct {
	// AgentPermissions is the owner's consent, "allowed" or "off", to PenguPool's rules in each agent's
	// own config: from the app only (agents' CLI calls never reach settings.save).
	AgentPermissions string `json:"agent_permissions,omitempty"`
	// SecretsClearedSeen dismisses the clean setup's notice of what to re-enter.
	SecretsClearedSeen bool `json:"secrets_notice_seen,omitempty"`
}

func (p *Pool) settingsSave(_ context.Context, in settingsIn) (any, error) {
	if in.SecretsClearedSeen {
		if err := p.st.UpdateConfig(func(cfg *store.Config) error { cfg.SecretsCleared = nil; return nil }); err != nil {
			return nil, err
		}
	}
	res := map[string]any{"saved": true}
	if in.AgentPermissions != "" {
		if in.AgentPermissions != "allowed" && in.AgentPermissions != "off" {
			return nil, invalid("agent_permissions is allowed or off")
		}
		res["agent_permissions"] = p.setAgentPermissions(in.AgentPermissions)
	}
	return res, nil
}

// Node handlers delegate to the SSH layer.
func (p *Pool) nodeAdd(ctx context.Context, in protocol.NodeAdd) (any, error) {
	if p.nodes == nil {
		return nil, protocol.Errorf(protocol.CodeUnavailable, "SSH nodes are not available")
	}
	v, err := p.nodes.Add(ctx, in)
	if err != nil {
		return v, err
	}
	p.refreshNodes()
	return v, nil
}

func (p *Pool) nodeRemove(_ context.Context, in idIn) (any, error) {
	if p.nodes == nil {
		return nil, protocol.Errorf(protocol.CodeUnavailable, "SSH nodes are not available")
	}
	return nil, p.nodes.Remove(in.ID)
}

func (p *Pool) nodeCheck(ctx context.Context, in idIn) (any, error) {
	if p.nodes == nil {
		return nil, protocol.Errorf(protocol.CodeUnavailable, "SSH nodes are not available")
	}
	return p.nodes.Check(ctx, in.ID), nil
}

type nodeUnlockIn struct {
	ID       string `json:"id"`
	Password string `json:"password"`
	Save     bool   `json:"save"`
}

func (p *Pool) nodeUnlock(ctx context.Context, in nodeUnlockIn) (any, error) {
	if p.nodes == nil {
		return nil, protocol.Errorf(protocol.CodeUnavailable, "SSH nodes are not available")
	}
	v, err := p.nodes.Unlock(ctx, in.ID, in.Password, in.Save)
	p.refreshNodes()
	return v, err
}

func (p *Pool) nodeForgetPassword(_ context.Context, in idIn) (any, error) {
	if p.nodes == nil {
		return nil, protocol.Errorf(protocol.CodeUnavailable, "SSH nodes are not available")
	}
	err := p.nodes.ForgetPassword(in.ID)
	p.refreshNodes()
	return nil, err
}

func (p *Pool) nodeKeys(_ context.Context, _ struct{}) (any, error) {
	if p.nodes == nil {
		return nil, protocol.Errorf(protocol.CodeUnavailable, "SSH nodes are not available")
	}
	return p.nodes.Keys(), nil
}

// nodeConnect readies an SSH host as the app's environment and returns where to reach its host.
type nodeSignInIn struct {
	ID   string `json:"id"`
	Link string `json:"link"`
}

// nodeSignIn keeps an SSH host's owner token, from the signed-in link the owner pasted in the app, in
// this daemon's memory for node.connect. The owner's own: it comes over the app's /ws, never argv.
func (p *Pool) nodeSignIn(_ context.Context, in nodeSignInIn) (any, error) {
	if p.nodes == nil {
		return nil, protocol.Errorf(protocol.CodeUnavailable, "SSH nodes are not available")
	}
	if err := p.nodes.SignIn(in.ID, in.Link); err != nil {
		return nil, err
	}
	p.refreshNodes()
	return map[string]bool{"signed_in": true}, nil
}

func (p *Pool) nodeConnect(ctx context.Context, in idIn) (any, error) {
	if p.nodes == nil {
		return nil, protocol.Errorf(protocol.CodeUnavailable, "SSH nodes are not available")
	}
	c, err := p.nodes.Connect(ctx, in.ID)
	p.refreshNodes()
	if err != nil {
		return nil, err
	}
	return c, nil
}

// nodeList lists the environments: this machine and the SSH hosts, for the app's switcher.
func (p *Pool) nodeList(_ context.Context, _ struct{}) (any, error) {
	if p.nodes == nil {
		return []protocol.NodeView{}, nil
	}
	return p.nodes.Status(), nil
}

type nodeKeySetupIn struct {
	ID  string `json:"id"`
	Key string `json:"key"` // a private key path, or "" for PenguPool's own key
}

func (p *Pool) nodeKeySetup(ctx context.Context, in nodeKeySetupIn) (any, error) {
	if p.nodes == nil {
		return nil, protocol.Errorf(protocol.CodeUnavailable, "SSH nodes are not available")
	}
	steps, err := p.nodes.KeySetup(ctx, in.ID, in.Key)
	p.refreshNodes()
	return map[string]any{"steps": steps}, err
}

// historyRead returns a session's agent history from its harness transcript: Claude's JSONL
// records or OMP's session events. Only user and assistant text, credentials left out; tool noise
// is dropped, so nothing secret leaves the host.
func (p *Pool) historyRead(_ context.Context, c gateway.Caller, raw json.RawMessage) (any, error) {
	var in struct {
		SessionID string `json:"session_id"`
		Limit     int    `json:"limit"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, invalid("params: %v", err)
	}
	s, ok := p.session(in.SessionID)
	if !ok {
		return nil, notFound("no session")
	}
	if s.Transcript == "" {
		return map[string]any{"items": []any{}, "note": "no transcript recorded; the live screen is the only history"}, nil
	}
	f, err := os.Open(s.Transcript)
	if err != nil {
		return map[string]any{"items": []any{}, "note": err.Error()}, nil
	}
	defer f.Close()
	if in.Limit <= 0 || in.Limit > 500 {
		in.Limit = 200
	}
	type item struct {
		Role string `json:"role"`
		Text string `json:"text"`
		At   string `json:"at,omitempty"`
	}
	var items []item
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		var rec struct {
			Type      string `json:"type"`
			Timestamp string `json:"timestamp"`
			Message   struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &rec) != nil {
			continue
		}
		role := rec.Message.Role
		if role != "user" && role != "assistant" {
			continue
		}
		text := contentText(rec.Message.Content)
		if strings.TrimSpace(text) == "" {
			continue
		}
		items = append(items, item{Role: role, Text: redact(text), At: rec.Timestamp})
	}
	if len(items) > in.Limit {
		items = items[len(items)-in.Limit:]
	}
	return map[string]any{"items": items}, nil
}

func contentText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	var b strings.Builder
	for _, p := range parts {
		if p.Type == "text" {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

// refreshNodes copies node status into the domain so clients see it through state.subscribe.
func (p *Pool) refreshNodes() {
	if p.nodes == nil {
		return
	}
	views := p.nodes.Status()
	if reflect.DeepEqual(views, p.st.State().Domain.Nodes) {
		return // no write: state.json changes only when something did
	}
	_ = p.update(func(st *store.State) error {
		st.Domain.Nodes = views
		return nil
	})
}

// endScribes ends the hidden scribe sessions an earlier version ran and forgets them: the writer
// does their work now, and read as ordinary sessions they would show in the session list.
func (p *Pool) endScribes(ctx context.Context) {
	found := false
	for _, s := range p.st.State().Sessions {
		if s.Role != "scribe" {
			continue
		}
		found = true
		if s.State == "running" && p.hub != nil {
			if err := p.hub.Kill(ctx, s.ID); err != nil {
				p.logf("pool: end scribe session %s: %v", s.Name, err)
			}
		}
	}
	if found {
		_ = p.update(func(st *store.State) error {
			st.Sessions = slices.DeleteFunc(st.Sessions, func(s store.Session) bool { return s.Role == "scribe" })
			return nil
		})
	}
}

// Run keeps node status fresh in the domain and runs the daily backup and the sync.
func (p *Pool) Run(ctx context.Context) {
	p.endScribes(ctx)
	go p.checkTriage(ctx) // the triage model's state is known before work asks it
	go p.syncLoop(ctx)
	go p.updateLoop(ctx)
	go p.readyLoop(ctx)
	go p.cleanupLoop(ctx)
	go func() { // the Skill library follows the marketplace: a minute after start, then every 6 hours
		p.syncMu.Lock() // the move to the Helper hub, before any sync reads the catalog
		p.unlockClones()
		p.migrateHub(ctx)
		notes := append(p.migrateHelperClones(ctx), p.dropOrphans(ctx)...) // off the per-helper clones of 0.12.1 and before; what stays, named
		p.hubNotes.Store(&notes)
		p.syncMu.Unlock()
		p.lockClonesIdle(ctx) // helpers' skills read-only, also those installed before 0.8.4
		wait := time.Minute
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
				p.refreshLibrary(ctx)
			}
			wait = 6 * time.Hour
		}
	}()
	t := time.NewTicker(3 * time.Second)
	defer t.Stop()
	for {
		p.refreshNodes()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

type providerModelsIn struct {
	Type   string `json:"type"`
	KeyRef string `json:"key_ref,omitempty"` // the key picked in the form; sent only where a saved provider already sends it
	// Address is the form's, which may not be saved yet; else the saved provider's.
	Address string `json:"address,omitempty"`
	// Capability keeps only the Ollama models that declare it: decision, completion or tools.
	Capability string `json:"capability,omitempty"`
}

// providerModels lists the models a provider offers, so the model is picked rather than typed:
// GET {address}/models (the OpenAI-compatible data[].id shape) or
// Ollama's /api/tags. A key goes only where a saved provider already sends it: the picked key_ref when
// some saved provider at exactly this address uses it, else this provider's saved key at its saved
// address. Any other address, or a key or host variable no provider at it uses, gets no key.
func (p *Pool) providerModels(ctx context.Context, in providerModelsIn) (any, error) {
	cfg := p.st.Config()
	pc := cfg.Decision.Providers[in.Type]
	if in.Address != "" {
		pc.Address = in.Address
	}
	if pc.Address == "" {
		return []string{}, nil
	}
	ref := cfg.Decision.Providers[in.Type].KeyRef
	if in.KeyRef != "" {
		ref = in.KeyRef
	}
	sent := false
	for _, o := range cfg.Decision.Providers {
		sent = sent || ref != "" && o.KeyRef == ref && strings.TrimRight(o.Address, "/") == strings.TrimRight(pc.Address, "/")
	}
	var key string
	if sent {
		key, _ = decision.ResolveKey(p.keyDir(), ref)
	}
	list, err := listProviderModels(ctx, in.Type, pc, key)
	if err != nil || in.Type != "ollama" || in.Capability == "" {
		return list, err
	}
	return ollamaCapable(ctx, pc.Address, list, in.Capability), nil
}

// ollamaCapable keeps the models whose /api/show lists the capability: what the model itself
// declares, not a guess from its name. A model Ollama cannot load or serve declares nothing.
func ollamaCapable(ctx context.Context, address string, models []string, capability string) []string {
	models = models[:min(len(models), 200)] // a picker past that is no use, and each costs a request
	ok := make([]bool, len(models))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i, m := range models {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			ok[i] = slices.Contains(ollamaCapabilities(ctx, address, m), capability)
		}()
	}
	wg.Wait()
	out := []string{}
	for i, m := range models {
		if ok[i] {
			out = append(out, m)
		}
	}
	return out
}

// ollamaCapabilities is what Ollama says a model can do, or nil when it cannot show the model.
func ollamaCapabilities(ctx context.Context, address, model string) []string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	b, _ := json.Marshal(map[string]string{"model": model})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(address, "/")+"/api/show", bytes.NewReader(b))
	if err != nil {
		return nil
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	var out struct {
		Capabilities []string `json:"capabilities"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&out) != nil {
		return nil
	}
	return out.Capabilities
}

func listProviderModels(ctx context.Context, typ string, pc store.ProviderConfig, key string) ([]string, error) {
	u := strings.TrimRight(pc.Address, "/") + "/models"
	if typ == "ollama" {
		u = strings.TrimRight(pc.Address, "/") + "/api/tags"
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, invalid("%v", err)
	}
	if key != "" {
		if pc.Format == "anthropic-messages" {
			req.Header.Set("x-api-key", key)
			req.Header.Set("anthropic-version", "2023-06-01")
		} else {
			req.Header.Set("Authorization", "Bearer "+key)
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, protocol.Errorf(protocol.CodeUnavailable, "could not reach %s: %v", pc.Address, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, protocol.Errorf(protocol.CodeUnavailable, "%s answered %s; check the API key", pc.Address, resp.Status)
	}
	var body struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, protocol.Errorf(protocol.CodeUnavailable, "unexpected model list: %v", err)
	}
	out := []string{}
	for _, m := range body.Data {
		out = append(out, strings.TrimPrefix(m.ID, "models/"))
	}
	for _, m := range body.Models {
		out = append(out, m.Name)
	}
	slices.Sort(out)
	return out, nil
}

// keyDir is the secrets store (secrets.Dir): an evaluation reads the owner's store's instead.
func (p *Pool) keyDir() string {
	if p.keysDir != "" {
		return p.keysDir
	}
	return secrets.Dir(p.st.Dir())
}

// tildePath shows a path under the home folder as ~/…, the way the owner would type it.
func tildePath(path string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if rest, ok := strings.CutPrefix(path, home+string(filepath.Separator)); ok {
			return "~/" + rest
		}
	}
	return path
}
