package pool

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nduwork/pengupool-ai/internal/decision"
	"github.com/nduwork/pengupool-ai/internal/gateway"
	"github.com/nduwork/pengupool-ai/internal/harness"
	"github.com/nduwork/pengupool-ai/internal/protocol"
	"github.com/nduwork/pengupool-ai/internal/store"
)

// Decision model settings: two kinds of decision model, each saved separately; saving one does not
// activate it. Online is Jev (System One); local is a model Ollama serves on this machine. A pasted key
// lives in a file only this account can read (keys/<type>, 0600) or behind an env: reference;
// config.json keeps only the reference.

var providerTypes = map[string]bool{"ollama": true, "jev": true}

// errNothingRetired ends dropRetiredProviders' update without writing.
var errNothingRetired = errors.New("no retired decision models")

// dropRetiredProviders removes saved decision models of a kind or API format PenguPool no longer
// speaks (online chat services, the formats an earlier version had), so triage never fails on them
// call after call; the active one goes to "no model" and the log says so.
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
			if !providerTypes[pc.Type] || decision.Validate(pc) != nil {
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
		"jev":    {Type: "jev", Format: "systemone", Address: "https://api.typesafe.ai/v1/systemone", Model: "jev-latest"},
	}
	checked := []string{}
	p.mu.Lock()
	for t, pc := range c.Providers {
		if p.passed[t] == pc {
			checked = append(checked, t)
		}
	}
	p.mu.Unlock()
	return map[string]any{
		"active": c.Active, "providers": c.Providers, "checked": checked, "removed": c.Removed,
		"formats": decision.Formats, "thresholds": decision.Thresholds,
		"defaults": defaults, "key_dir": tildePath(p.keyDir()),
	}, nil
}

type providerSaveIn struct {
	Provider store.ProviderConfig `json:"provider"`
	Key      string               `json:"key,omitempty"` // new key; stored in the vault, never in config
}

func (p *Pool) providerSave(ctx context.Context, in providerSaveIn) (any, error) {
	pc := in.Provider
	if !providerTypes[pc.Type] {
		return nil, invalid("unknown provider type %q", pc.Type)
	}
	p.keySaveMu.Lock()
	defer p.keySaveMu.Unlock()
	// Each pasted key gets a file of its own, written before the settings that name it: the address
	// and its key change together in one config write, so a decision call never pairs a new address
	// with the old key, and a refused save never touches the key in use.
	var newFile string
	if in.Key != "" {
		if strings.ContainsAny(in.Key, "\r\n") {
			return nil, invalid("the key must be one line")
		}
		newFile = keyFileName(pc.Type)
		pc.KeyRef = "keyfile:" + newFile
	}
	if err := decision.Validate(pc); err != nil {
		return nil, invalid("%v", err)
	}
	if newFile != "" {
		if _, err := decision.StoreKeyFile(p.keyDir(), newFile, in.Key); err != nil {
			return nil, protocol.Errorf(protocol.CodeUnavailable, "%v", err)
		}
	}
	var old string
	var cfg store.Config
	if err := p.st.UpdateConfig(func(c *store.Config) error {
		if c.Decision.Providers == nil {
			c.Decision.Providers = map[string]store.ProviderConfig{}
		}
		cur := c.Decision.Providers[pc.Type]
		old = cur.KeyRef
		if newFile == "" && strings.HasPrefix(pc.KeyRef, "keyfile:") && pc.KeyRef != old {
			// No key pasted, from a tab opened before another save replaced the key. The key saved now
			// belongs to the address saved with it: keep it only when this save keeps that address, and
			// never pair it with the old address this tab still shows.
			if strings.TrimRight(pc.Address, "/") != strings.TrimRight(cur.Address, "/") {
				return conflict("the %s model was saved from another window with a different address and key: reload Settings and save again", pc.Type)
			}
			pc.KeyRef = old
		}
		c.Decision.Providers[pc.Type] = pc
		c.Decision.Removed = slices.DeleteFunc(c.Decision.Removed, func(r store.RemovedProvider) bool { return r.Type == pc.Type || !providerTypes[r.Type] })
		cfg = *c
		return nil
	}); err != nil {
		p.removeKeyFile("keyfile:" + newFile)
		return nil, err
	}
	if old != pc.KeyRef && strings.HasPrefix(old, "keyfile:") { // the earlier pasted key is no longer used
		p.sweepKeyFilesSoon()
	}
	p.mu.Lock()
	delete(p.passed, pc.Type) // saved again (maybe a new key under the same reference): check it again
	if p.saves == nil {
		p.saves = map[string]int{}
	}
	p.saves[pc.Type]++
	p.mu.Unlock()
	if cfg.Decision.Active == pc.Type { // the active model changed: check it again before trusting it
		p.mu.Lock()
		p.triageErr = triageUnchecked
		p.mu.Unlock()
		go p.checkTriage(context.WithoutCancel(ctx))
	}
	return pc, nil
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

// settingsTailscale is the Tailscale checklist, on its own: it runs the CLI and a probe (seconds when
// Tailscale is slow), so only the Tailscale panel asks for it, never every settings read.
func (p *Pool) settingsTailscale(_ context.Context, _ struct{}) (any, error) {
	return p.tailscaleChecks(), nil
}

func (p *Pool) settingsGet(_ context.Context, _ struct{}) (any, error) {
	cfg := p.st.Config()
	out := map[string]any{"network": cfg.Network, "store": p.st.Dir(), "executable": p.exe, "ollama_default": cfg.OllamaDefault, "agents": harness.Agents, "version": p.version}
	if HTTPAddr != nil {
		out["bound"] = HTTPAddr()
	}
	if ts, err := tailscaleName(); err == nil {
		out["tailscale_name"] = ts
	} else {
		out["tailscale_error"] = err.Error()
	}
	out["github"] = p.githubStatus()
	out["agent_permissions"] = p.agentPermissionsView()
	out["sync"] = p.syncView()
	out["backup"] = out["sync"] // the old name, kept one release
	return out, nil
}

type settingsIn struct {
	Tailscale *string `json:"tailscale,omitempty"`
	// AgentPermissions is the owner's consent, "allowed" or "off", to PenguPool's rules in each agent's
	// own config: from the app only (agents' CLI calls never reach settings.save).
	AgentPermissions string `json:"agent_permissions,omitempty"`
	EnableServe      bool   `json:"enable_serve,omitempty"`
	// EnableServeHTTP serves plain HTTP on :80, whatever the tailnet's certificates (the Settings
	// "Serve over HTTP" button). Its results come back under the serve_http keys.
	EnableServeHTTP bool `json:"enable_serve_http,omitempty"`
	// EnableServeHTTPS is the Settings "Serve over HTTPS" button: HTTPS on :443, then PenguPool's
	// own :80 route off. Its results come back under the serve keys.
	EnableServeHTTPS bool `json:"enable_serve_https,omitempty"`
}

func (p *Pool) settingsSave(ctx context.Context, in settingsIn) (any, error) {
	// One locked read-modify-write: a Muse device revoked meanwhile stays revoked.
	oldTailscale := ""
	err := p.st.UpdateConfig(func(cfg *store.Config) error {
		oldTailscale = cfg.Network.Tailscale
		if in.Tailscale != nil {
			cfg.Network.Tailscale = strings.TrimRight(strings.TrimSpace(*in.Tailscale), "/")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	res := map[string]any{"saved": true}
	if in.AgentPermissions != "" {
		if in.AgentPermissions != "allowed" && in.AgentPermissions != "off" {
			return nil, invalid("agent_permissions is allowed or off")
		}
		res["agent_permissions"] = p.setAgentPermissions(in.AgentPermissions)
	}
	// runServe points Tailscale Serve (tailnet only; never Funnel) at the bound port in each mode
	// the plan names and reports under key; only when all of them took, it turns off the plan's
	// off modes (PenguPool's own route in the mode a switch leaves), and when the new address does
	// not answer, its undo modes instead (a new mode that had no PenguPool route before the click).
	// Never guess a port: Serve at a port nothing listens on fails silently for every remote client.
	runServe := func(key string, click bool, plan func(port string) (modes, off, undo []serveMode, err error)) {
		p.serveMu.Lock() // one Serve change at a time: a click never interleaves with the heal
		defer p.serveMu.Unlock()
		port := boundPort()
		if port == "" {
			res[key+"_error"] = "daemon HTTP port is not bound yet; try again in a moment"
			return
		}
		var outs, errs []string
		approve := ""
		modes, off, undo, perr := plan(port)
		if perr != nil {
			errs = append(errs, perr.Error())
		}
		for _, mode := range modes {
			out, url, err := serveOnce(ctx, mode, port)
			switch {
			case url != "":
				approve = url
			case err != nil:
				errs = append(errs, string(mode)+": "+err.Error())
				outs = append(outs, out)
			default:
				outs = append(outs, out)
				p.recordServePort(port)
			}
		}
		if approve != "" {
			res["serve_approve_url"] = approve
			return
		}
		if len(errs) == 0 && len(off) > 0 {
			// The old mode goes only once the new address answers: a 502 (Serve pointing at a port
			// nothing listens on), a refused connection or a TLS error keeps the old mode up.
			if err := probeServeMode(ctx, modes[0]); err != nil {
				errs = append(errs, "the new "+string(modes[0])+" address did not answer ("+err.Error()+"); the "+string(off[0])+" mode stays on")
				for _, mode := range undo { // never two modes up with one of them answering 502
					if out, err := serveOff(ctx, mode); err != nil {
						errs = append(errs, string(mode)+" off: "+err.Error()+" "+out)
					}
				}
			}
		}
		if len(errs) == 0 {
			for _, mode := range off {
				out, err := serveOff(ctx, mode)
				outs = append(outs, out)
				if err != nil {
					errs = append(errs, string(mode)+" off: "+err.Error())
				}
			}
		} else if click && in.Tailscale != nil {
			// A mode click failed: the old mode stays up, and so does the address it is reached at.
			_ = p.st.UpdateConfig(func(cfg *store.Config) error { cfg.Network.Tailscale = oldTailscale; return nil })
		}
		res[key] = strings.Join(outs, "\n")
		if len(errs) > 0 {
			res[key+"_error"] = strings.Join(errs, "; ")
		}
	}
	if in.EnableServe {
		// Stale modes keep their mode; a fresh setup gets HTTPS, or an error without certificates.
		runServe("serve", false, func(port string) ([]serveMode, []serveMode, []serveMode, error) {
			modes, err := servePlan(ctx, port, p.st.Config().Network.ServePort)
			return modes, nil, nil, err
		})
	}
	if in.EnableServeHTTPS {
		runServe("serve", true, func(port string) ([]serveMode, []serveMode, []serveMode, error) {
			return serveHTTPSPlan(ctx, port, p.st.Config().Network.ServePort)
		})
	}
	if in.EnableServeHTTP {
		runServe("serve_http", true, func(port string) ([]serveMode, []serveMode, []serveMode, error) {
			return serveHTTPPlan(ctx, port, p.st.Config().Network.ServePort)
		})
	}
	return res, nil
}

// tailscaleLookPath, tailscaleAppBundle and tailscaleCmd are the exec
// seams for Tailscale: tests stub them, production uses the real CLI.
var tailscaleLookPath = exec.LookPath

var tailscaleAppBundle = "/Applications/Tailscale.app/Contents/MacOS/Tailscale"

var tailscaleCmd = func(ctx context.Context, bin string, args ...string) ([]byte, error) {
	return tailscaleExec(ctx, bin, args...).CombinedOutput()
}

// tailscaleExec runs the Tailscale CLI as a CLI. The macOS app bundle's binary is both the app and
// its CLI and picks by the environment: started by the host, which has no TERM, it tries to be the
// app, prints "The Tailscale GUI failed to start" and exits 0. TAILSCALE_BE_CLI makes it the CLI.
func tailscaleExec(ctx context.Context, bin string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = append(os.Environ(), "TAILSCALE_BE_CLI=1")
	return cmd
}

// tailscaleBin finds the Tailscale CLI: PATH first, then the userBins
// agent CLIs install into, then the macOS app bundle's CLI. A
// GUI-launched daemon's PATH misses all but /usr/bin:/bin.
func tailscaleBin() string {
	if p, err := tailscaleLookPath("tailscale"); err == nil {
		return p
	}
	home, _ := os.UserHomeDir()
	for _, d := range userBins {
		if rest, ok := strings.CutPrefix(d, "~/"); ok {
			if home == "" {
				continue
			}
			d = filepath.Join(home, rest)
		}
		p := filepath.Join(d, "tailscale")
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return p
		}
	}
	if st, err := os.Stat(tailscaleAppBundle); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
		return tailscaleAppBundle
	}
	return ""
}

func tailscaleName() (string, error) {
	bin := tailscaleBin()
	if bin == "" {
		return "", errors.New("tailscale is not running or not installed")
	}
	// Bounded: every settings read asks, and a hung tailscaled must not hold the Settings page.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := tailscaleExec(ctx, bin, "status", "--json").Output()
	if err != nil {
		return "", errors.New("tailscale is not running or not installed")
	}
	var st struct {
		Self struct{ DNSName string } `json:"Self"`
	}
	if json.Unmarshal(out, &st) != nil || st.Self.DNSName == "" {
		return "", errors.New("no tailnet name")
	}
	return strings.TrimSuffix(st.Self.DNSName, "."), nil
}

// tailscaleFix is the one fix a failing checklist row offers: a link to
// open, or a button that runs an action.
type tailscaleFix struct {
	Kind   string `json:"kind"` // link | button
	Label  string `json:"label"`
	URL    string `json:"url,omitempty"`
	Action string `json:"action,omitempty"` // serve | retry
}

// tailscaleCheck is one row of the Tailscale checklist.
type tailscaleCheck struct {
	ID     string        `json:"id"`
	Label  string        `json:"label"`
	OK     bool          `json:"ok"`
	Detail string        `json:"detail"`
	Fix    *tailscaleFix `json:"fix,omitempty"`
}

type tailscaleStatus struct {
	BackendState string   `json:"BackendState"`
	CertDomains  []string `json:"CertDomains"`
	Self         struct {
		DNSName     string   `json:"DNSName"`
		CertDomains []string `json:"CertDomains"`
	} `json:"Self"`
}

type tailscaleServeStatus struct {
	Web map[string]struct {
		Handlers map[string]struct {
			Proxy string `json:"Proxy"`
		} `json:"Handlers"`
	} `json:"Web"`
}

// serveMode is how Tailscale Serve publishes the app: HTTPS on :443 or plain HTTP on :80.
// The companion reaches either (PENGUPOOL_TRANSPORT serve or serve-http); the default is HTTPS
// on a tailnet with HTTPS certificates, else plain HTTP.
type serveMode string

const (
	serveHTTPS serveMode = "https"
	serveHTTP  serveMode = "http"
)

// flag is the tailscale serve flag enabling this mode.
func (m serveMode) flag() string {
	if m == serveHTTP {
		return "--http=80"
	}
	return "--https=443"
}

// serveTargets returns what each Serve mode proxies to ("127.0.0.1:port" for a local app), or ""
// when that mode is not configured. A route to anything else is returned as its proxy (or
// "another handler"), so it is never mistaken for a free mode. A tailnet may serve both modes.
func serveTargets(s tailscaleServeStatus) (httpsTarget, httpTarget string) {
	for name, web := range s.Web {
		var dst *string
		switch {
		case strings.HasSuffix(name, ":443"):
			dst = &httpsTarget
		case strings.HasSuffix(name, ":80"):
			dst = &httpTarget
		default:
			continue
		}
		for _, h := range web.Handlers {
			switch {
			case strings.HasPrefix(h.Proxy, "http://127.0.0.1:"):
				*dst = strings.TrimPrefix(h.Proxy, "http://")
			case *dst == "" && h.Proxy != "":
				*dst = h.Proxy
			case *dst == "":
				*dst = "another handler"
			}
		}
	}
	return httpsTarget, httpTarget
}

// serveCerts reports whether the tailnet has HTTPS certificates: Serve --https needs them.
func serveCerts(st tailscaleStatus) bool {
	return len(st.Self.CertDomains) > 0 || len(st.CertDomains) > 0
}

// currentServeTargets asks Tailscale what Serve points at the app per mode. ok is false when the
// status could not be read.
func currentServeTargets(ctx context.Context, bin string) (httpsTarget, httpTarget string, ok bool) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	raw, err := tailscaleCmd(ctx, bin, "serve", "status", "--json")
	if err != nil {
		return "", "", false
	}
	var ss tailscaleServeStatus
	if json.Unmarshal(raw, &ss) != nil {
		return "", "", false
	}
	httpsTarget, httpTarget = serveTargets(ss)
	return httpsTarget, httpTarget, true
}

// ownServeTargets keeps only PenguPool's own Serve targets: those at port (this daemon) or at
// servePort (the port it last served). With no port recorded (a setup older than the record),
// a local :443 route counts as PenguPool's, as it always did.
func ownServeTargets(httpsTarget, httpTarget, servePort, port string) (string, string) {
	mine := func(t string) bool {
		return t == "127.0.0.1:"+port || (servePort != "" && t == "127.0.0.1:"+servePort)
	}
	if !mine(httpsTarget) && (servePort != "" || !strings.HasPrefix(httpsTarget, "127.0.0.1:")) {
		httpsTarget = ""
	}
	if !mine(httpTarget) {
		httpTarget = ""
	}
	return httpsTarget, httpTarget
}

// recordServePort remembers the port PenguPool just pointed Serve at.
func (p *Pool) recordServePort(port string) {
	if err := p.st.UpdateConfig(func(c *store.Config) error { c.Network.ServePort = port; return nil }); err != nil {
		p.logf("pool: record serve port: %v", err)
	}
}

// servePlan is the Serve modes settingsSave (re-)points at port: every mode PenguPool configured
// whose target is stale, in its own mode; when it configured none, HTTPS. It never switches a
// mode and never falls back to plain HTTP (that is the explicit, warned HTTP action): a tailnet
// without certificates, or another app's route on :443, is an error instead.
func servePlan(ctx context.Context, port, servePort string) ([]serveMode, error) {
	bin := tailscaleBin()
	want := "127.0.0.1:" + port
	if bin == "" {
		return []serveMode{serveHTTPS}, nil // serveOnce reports that Tailscale is missing
	}
	rawHTTPS, rawHTTP, ok := currentServeTargets(ctx, bin)
	if ok {
		httpsTarget, httpTarget := ownServeTargets(rawHTTPS, rawHTTP, servePort, port)
		if httpsTarget != "" || httpTarget != "" {
			var plan []serveMode
			if httpsTarget != "" && httpsTarget != want {
				plan = append(plan, serveHTTPS)
			}
			if httpTarget != "" && httpTarget != want {
				plan = append(plan, serveHTTP)
			}
			return plan, nil // possibly empty: everything already points here
		}
	}
	if st, err := runTailscaleStatus(ctx, bin); err == nil && !serveCerts(st) {
		return nil, errors.New("HTTPS certificates are not enabled on this tailnet; enable HTTPS in Tailscale, or use Serve over HTTP")
	}
	if rawHTTPS != "" {
		return nil, errors.New("Serve on :443 already points at " + rawHTTPS + " (another app); PenguPool leaves it alone")
	}
	return []serveMode{serveHTTPS}, nil
}

// ownServeRoute reports whether a Serve target is provably PenguPool's: this daemon's port, or
// the port it last served. A switch turns off only such a route, never another app's.
func ownServeRoute(target, servePort, port string) bool {
	return target != "" && (target == "127.0.0.1:"+port || (servePort != "" && target == "127.0.0.1:"+servePort))
}

// serveHTTPPlan is the explicit HTTP click: serve :80, then turn off PenguPool's own :443 route,
// so the two never both serve; undo is :80 when it had no route before. Another app's :80 route
// is refused; another app's :443 is left alone.
func serveHTTPPlan(ctx context.Context, port, servePort string) (modes, off, undo []serveMode, err error) {
	bin := tailscaleBin()
	if bin == "" {
		return []serveMode{serveHTTP}, nil, nil, nil // serveOnce reports that Tailscale is missing
	}
	rawHTTPS, rawHTTP, ok := currentServeTargets(ctx, bin)
	if !ok {
		return []serveMode{serveHTTP}, nil, nil, nil
	}
	if rawHTTP != "" && !ownServeRoute(rawHTTP, servePort, port) {
		return nil, nil, nil, errors.New("Serve on :80 already points at " + rawHTTP + " (another app); PenguPool leaves it alone")
	}
	if ownServeRoute(rawHTTPS, servePort, port) {
		off = []serveMode{serveHTTPS}
	}
	if rawHTTP == "" {
		undo = []serveMode{serveHTTP}
	}
	return []serveMode{serveHTTP}, off, undo, nil
}

// serveHTTPSPlan is the explicit HTTPS click: serve :443, then turn off PenguPool's own :80 route.
// Without certificates, or with another app on :443, it is an error and the HTTP mode stays up;
// undo is :443 when it had no route before.
func serveHTTPSPlan(ctx context.Context, port, servePort string) (modes, off, undo []serveMode, err error) {
	bin := tailscaleBin()
	if bin == "" {
		return []serveMode{serveHTTPS}, nil, nil, nil // serveOnce reports that Tailscale is missing
	}
	if st, err := runTailscaleStatus(ctx, bin); err == nil && !serveCerts(st) {
		return nil, nil, nil, errors.New("HTTPS certificates are not enabled on this tailnet; enable HTTPS in Tailscale, or use Serve over HTTP")
	}
	rawHTTPS, rawHTTP, ok := currentServeTargets(ctx, bin)
	if !ok {
		return []serveMode{serveHTTPS}, nil, nil, nil
	}
	if own, _ := ownServeTargets(rawHTTPS, "", servePort, port); rawHTTPS != "" && own == "" {
		return nil, nil, nil, errors.New("Serve on :443 already points at " + rawHTTPS + " (another app); PenguPool leaves it alone")
	}
	if ownServeRoute(rawHTTP, servePort, port) {
		off = []serveMode{serveHTTP}
	}
	if rawHTTPS == "" {
		undo = []serveMode{serveHTTPS}
	}
	return []serveMode{serveHTTPS}, off, undo, nil
}

// serveProbe GETs url and fails on no answer or a 5xx (Serve answers 502 when the port it points
// at has no listener). Tests stub it.
var serveProbe = func(ctx context.Context, url string) error {
	budget := 20 * time.Second
	if strings.HasPrefix(url, "https://") {
		// The first HTTPS request waits for the certificate to be issued. 45 s keeps a whole switch
		// (status 2×10 s, serve 20 s, this, off 20 s) inside the client's 120 s call: 115 s of 120 s.
		// Any step added to a switch must fit the 5 s left, or take time from this budget.
		budget = 45 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode >= 500 {
		return errors.New("HTTP " + resp.Status)
	}
	return nil
}

// probeServeMode probes this machine's tailnet address in mode.
func probeServeMode(ctx context.Context, mode serveMode) error {
	st, err := runTailscaleStatus(ctx, tailscaleBin())
	if err != nil {
		return err
	}
	name := strings.TrimSuffix(st.Self.DNSName, ".")
	if name == "" {
		return errors.New("no tailnet name")
	}
	return serveProbe(ctx, string(mode)+"://"+name+"/")
}

// serveOff turns off Serve in one mode (20 s of its own). It outlives a cancelled click (a page
// reload mid-switch): stopping halfway would leave both modes up.
func serveOff(ctx context.Context, mode serveMode) (string, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	raw, err := tailscaleCmd(ctx, tailscaleBin(), "serve", mode.flag(), "off")
	return strings.TrimSpace(string(raw)), err
}

func boundPort() string {
	if HTTPAddr == nil {
		return ""
	}
	if i := strings.LastIndex(HTTPAddr(), ":"); i >= 0 {
		return HTTPAddr()[i+1:]
	}
	return ""
}

// runTailscaleStatus runs status --json (10 s) and parses what the checklist needs.
func runTailscaleStatus(ctx context.Context, bin string) (tailscaleStatus, error) {
	var st tailscaleStatus
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := tailscaleCmd(ctx, bin, "status", "--json")
	if err != nil {
		return st, err
	}
	i := bytes.IndexByte(out, '{')
	if i < 0 {
		// Not JSON at all: the CLI's own words say more than the decoder's.
		return st, errors.New(firstNonEmpty(strings.TrimSpace(string(out)), "tailscale status printed nothing"))
	}
	out = out[i:] // the CLI may print a version-skew warning before the JSON
	if err := json.Unmarshal(out, &st); err != nil {
		return st, err
	}
	return st, nil
}

// tailscaleChecks builds the checklist, in order. Every failing row
// carries exactly one fix.
func (p *Pool) tailscaleChecks() []tailscaleCheck {
	bin := tailscaleBin()
	if bin == "" {
		return []tailscaleCheck{{
			ID: "installed", Label: "Installed", Detail: "The Tailscale CLI was not found.",
			Fix: &tailscaleFix{Kind: "link", Label: "Install Tailscale", URL: "https://tailscale.com/download"},
		}}
	}
	ctx := context.Background()
	st, serr := runTailscaleStatus(ctx, bin)
	checks := []tailscaleCheck{{ID: "installed", Label: "Installed", OK: true, Detail: bin}}
	if serr != nil {
		return append(checks, tailscaleCheck{
			ID: "login", Label: "Logged in", Detail: strings.TrimSpace(serr.Error()),
			Fix: &tailscaleFix{Kind: "button", Label: "Check again", Action: "retry"},
		})
	}
	if st.BackendState == "Running" {
		checks = append(checks, tailscaleCheck{ID: "login", Label: "Logged in", OK: true, Detail: "Backend running"})
	} else {
		checks = append(checks, tailscaleCheck{
			ID: "login", Label: "Logged in", Detail: "Backend state: " + firstNonEmpty(st.BackendState, "not running"),
			Fix: &tailscaleFix{Kind: "button", Label: "Check again", Action: "retry"},
		})
		return checks
	}
	name := strings.TrimSuffix(st.Self.DNSName, ".")
	certs := append(append([]string{}, st.Self.CertDomains...), st.CertDomains...)
	if len(certs) > 0 {
		checks = append(checks, tailscaleCheck{ID: "https", Label: "HTTPS on the tailnet", OK: true, Detail: strings.Join(certs, ", ")})
	} else {
		checks = append(checks, tailscaleCheck{
			ID: "https", Label: "HTTPS on the tailnet", Detail: "No HTTPS certificate on the tailnet.",
			Fix: &tailscaleFix{Kind: "link", Label: "Enable HTTPS in the admin console", URL: "https://login.tailscale.com/admin/dns"},
		})
	}
	port := boundPort()
	httpsTarget, httpTarget, _ := currentServeTargets(ctx, bin)
	want := "127.0.0.1:" + port
	serving := ""
	if port != "" {
		switch {
		case httpsTarget == want && httpTarget == want:
			serving = "https://" + name + " and http://" + name + " serve this app"
		case httpsTarget == want:
			serving = "https://" + name + " serves this app"
		case httpTarget == want:
			serving = "http://" + name + " serves this app"
		}
	}
	switch {
	case serving != "":
		checks = append(checks, tailscaleCheck{ID: "serve", Label: "Serve points at this app", OK: true, Detail: serving})
	case httpsTarget != "" || httpTarget != "":
		target := firstNonEmpty(httpsTarget, httpTarget)
		checks = append(checks, tailscaleCheck{
			ID: "serve", Label: "Serve points at this app", Detail: "Serve points at " + target + ", not this app.",
			Fix: &tailscaleFix{Kind: "button", Label: "Serve", Action: "serve"},
		})
	default:
		checks = append(checks, tailscaleCheck{
			ID: "serve", Label: "Serve points at this app", Detail: "Serve is not pointing at this app.",
			Fix: &tailscaleFix{Kind: "button", Label: "Serve", Action: "serve"},
		})
	}
	if name == "" {
		return append(checks, tailscaleCheck{
			ID: "reachable", Label: "Reachable", Detail: "No tailnet name.",
			Fix: &tailscaleFix{Kind: "button", Label: "Retry", Action: "retry"},
		})
	}
	client := http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(reachableURL(name, want, httpsTarget, httpTarget))
	if err == nil {
		resp.Body.Close()
		checks = append(checks, tailscaleCheck{ID: "reachable", Label: "Reachable", OK: true, Detail: "HTTP " + resp.Status})
	} else {
		checks = append(checks, tailscaleCheck{
			ID: "reachable", Label: "Reachable", Detail: strings.TrimSpace(err.Error()),
			Fix: &tailscaleFix{Kind: "button", Label: "Retry", Action: "retry"},
		})
	}
	return checks
}

// reachableURL is the tailnet URL the Reachable check probes: HTTPS, unless only plain HTTP
// serves this app (want).
func reachableURL(name, want, httpsTarget, httpTarget string) string {
	if httpsTarget != want && httpTarget == want {
		return "http://" + name + "/"
	}
	return "https://" + name + "/"
}

var tailscaleApproveRe = regexp.MustCompile(`https://login\.tailscale\.com/[^\s"']*`)

// serveOnce runs Tailscale Serve at this daemon's bound port in the given mode (20 s). A
// login.tailscale.com approval URL in the output is returned, not an error.
func serveOnce(ctx context.Context, mode serveMode, port string) (out, approveURL string, err error) {
	bin := tailscaleBin()
	if bin == "" {
		return "", "", errors.New("tailscale is not installed")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	raw, err := tailscaleCmd(ctx, bin, "serve", "--bg", mode.flag(), "http://127.0.0.1:"+port)
	out = strings.TrimSpace(string(raw))
	if approveURL = tailscaleApproveRe.FindString(out); approveURL != "" {
		return out, approveURL, nil
	}
	return out, "", err
}

// healBudget bounds how long HealTailscaleServe waits, in wall time, for the listener and
// tailscaled; healNow and healSleep are its clock. Tests fake both.
var (
	healBudget = 2 * time.Minute
	healNow    = time.Now
	healSleep  = func(ctx context.Context, d time.Duration) {
		select {
		case <-ctx.Done():
		case <-time.After(d):
		}
	}
)

// HealTailscaleServe re-runs Serve when a Serve target PenguPool configured is
// not this daemon's bound port (e.g. after a restart onto a new port). Each mode
// keeps its mode; another app's route is never touched; when nothing is
// configured there is nothing to heal. Only for the
// owner's real home; never for throwaway stores. It stops when ctx ends.
func (p *Pool) HealTailscaleServe(ctx context.Context) {
	if cfg := p.st.Config(); cfg.Network.Tailscale == "" || !store.IsHomeDefault(p.st.Dir()) {
		return
	}
	// cmdDaemon launches this before the gateway listener exists, and at login tailscaled may not
	// be up yet. Either way a stale route answers 502 until something re-points it, so wait, with
	// backoff, for both the bound port and a readable Serve status, up to healBudget of wall time.
	// Heal runs in its own goroutine, so the wait blocks nothing.
	var port, bin string
	start := healNow()
	for delay := 50 * time.Millisecond; ; delay = min(delay*2, 10*time.Second) {
		if ctx.Err() != nil {
			return
		}
		ok := false
		if port, bin = boundPort(), tailscaleBin(); port != "" && bin != "" {
			_, _, ok = currentServeTargets(ctx, bin)
		}
		if ok {
			break
		}
		if healNow().Sub(start)+delay > healBudget {
			switch {
			case port == "":
				p.logf("pool: tailscale serve heal skipped: daemon HTTP port not bound")
			case bin == "":
				p.logf("pool: tailscale serve heal skipped: tailscale not found")
			default:
				p.logf("pool: tailscale serve heal skipped: tailscale serve status unreadable for %s", healBudget)
			}
			return
		}
		healSleep(ctx, delay)
	}
	_, _, _ = p.healServeOnce(ctx, bin, port)
}

// healServeOnce re-points PenguPool's own Serve routes that point elsewhere at port. It reports
// whether a route moved, whether PenguPool owns a route at all, and the re-point's error. Under the
// Serve lock, from a fresh read: a click meanwhile may have switched the mode, and the heal must not
// bring the old one back. A route that is gone stays gone: the owner may have turned Serve off.
func (p *Pool) healServeOnce(ctx context.Context, bin, port string) (changed, owned bool, err error) {
	p.serveMu.Lock()
	defer p.serveMu.Unlock()
	httpsTarget, httpTarget, ok := currentServeTargets(ctx, bin)
	if !ok {
		return false, false, errors.New("tailscale serve status unreadable")
	}
	servePort := p.st.Config().Network.ServePort
	httpsTarget, httpTarget = ownServeTargets(httpsTarget, httpTarget, servePort, port)
	if httpsTarget == "" && httpTarget == "" {
		return false, false, nil
	}
	want := "127.0.0.1:" + port
	if servePort == "" && (httpsTarget == want || httpTarget == want) {
		// A setup older than the record: the route already points here, so remember it, and from
		// now on only that port counts as PenguPool's, never any other local app's.
		p.recordServePort(port)
	}
	for _, mode := range []serveMode{serveHTTPS, serveHTTP} {
		target := httpsTarget
		if mode == serveHTTP {
			target = httpTarget
		}
		if target == "" || target == want {
			continue
		}
		if out, approve, serr := serveOnce(ctx, mode, port); serr != nil && approve == "" {
			p.logf("pool: tailscale serve re-point failed: %v (%s)", serr, out)
			err = serr
		} else if approve != "" {
			p.logf("pool: tailscale serve needs approval in the admin console")
			err = errors.New("tailscale serve needs approval in the admin console")
		} else {
			p.recordServePort(port)
			p.logf("pool: tailscale serve re-pointed at 127.0.0.1:%s", port)
			changed = true
		}
	}
	return changed, true, err
}

// serveWatchEvery is how often WatchTailscaleServe looks; serveWatchAfter is its timer (tests fake it).
var (
	serveWatchEvery = time.Minute
	serveWatchAfter = time.After
)

// WatchTailscaleServe keeps the Muse app's address working after start-up: every serveWatchEvery,
// and at once when Settings › Tailscale or › Muse app opens (settings.serveCheck), it re-points a
// stale PenguPool route and follows a tailnet rename. Owner's home only, as the heal; a store with
// no Serve name set is left alone each round. It stops when ctx ends.
func (p *Pool) WatchTailscaleServe(ctx context.Context) {
	if !store.IsHomeDefault(p.st.Dir()) {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-p.serveKick:
		case <-serveWatchAfter(serveWatchEvery):
		}
		p.serveWatchRound(ctx)
	}
}

// serveWatchRound is one look: is tailscaled up, re-point a stale route, follow a rename.
func (p *Pool) serveWatchRound(ctx context.Context) {
	saved := p.st.Config().Network.Tailscale
	if saved == "" || ctx.Err() != nil {
		return
	}
	res := serveWatchResult{At: healNow()}
	defer func() {
		p.serveWatchMu.Lock()
		p.serveWatch = res
		p.serveWatchMu.Unlock()
	}()
	bin, port := tailscaleBin(), boundPort()
	if bin == "" {
		res.Problem = "Tailscale isn't installed"
		return
	}
	st, err := runTailscaleStatus(ctx, bin)
	if err != nil || st.BackendState != "Running" {
		res.Problem = "Tailscale isn't running"
		return
	}
	if port == "" {
		return
	}
	changed, owned, err := p.healServeOnce(ctx, bin, port)
	res.Repointed = changed
	if err != nil {
		res.HealFailed = err.Error()
	}
	// Follow a machine or tailnet rename, only while a PenguPool route is served: phoneHosts reads
	// the saved name on every request, so devices reach the new name without a restart.
	name := strings.TrimSuffix(st.Self.DNSName, ".")
	if !owned || name == "" {
		return
	}
	_ = p.st.UpdateConfig(func(cfg *store.Config) error {
		scheme, old := "", cfg.Network.Tailscale
		for _, s := range []string{"https://", "http://"} {
			if rest, ok := strings.CutPrefix(old, s); ok {
				scheme, old = s, rest
			}
		}
		// Only a saved MagicDNS name follows (machine.tailnet.ts.net): a short name or a tailnet IP the
		// owner saved still works after a rename, and rewriting it would refuse devices paired at it.
		if old = strings.TrimRight(old, "/"); old == "" || old == name || !magicDNS(old) || !magicDNS(name) {
			return nil
		}
		cfg.Network.Tailscale = scheme + name
		res.RenamedTo = name
		return nil
	})
	if res.RenamedTo != "" {
		p.logf("pool: tailscale name changed; Serve name saved as %s", res.RenamedTo)
	}
}

// magicDNS reports a full MagicDNS name: machine.tailnet.ts.net.
func magicDNS(host string) bool {
	return strings.HasSuffix(host, ".ts.net") && strings.Count(host, ".") >= 3
}

// settingsServeCheck wakes the watchdog now: Settings › Tailscale and › Muse app call it on open.
func (p *Pool) settingsServeCheck(_ context.Context, _ struct{}) (any, error) {
	select {
	case p.serveKick <- struct{}{}:
	default: // a round is already due
	}
	return nil, nil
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
// is dropped. A phone may read it, so nothing secret leaves the host.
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
	Type string `json:"type"`
	Key  string `json:"key,omitempty"` // a key typed but not saved yet
	// Address is the form's, which may not be saved yet; else the saved provider's.
	Address string `json:"address,omitempty"`
	// Capability keeps only the Ollama models that declare it: decision, completion or tools.
	Capability string `json:"capability,omitempty"`
}

// providerModels lists the models a provider offers, so the model is picked rather than typed:
// GET {address}/models (the OpenAI-compatible data[].id shape) or
// Ollama's /api/tags. Uses the typed key, else the saved one.
func (p *Pool) providerModels(ctx context.Context, in providerModelsIn) (any, error) {
	cfg := p.st.Config()
	pc := cfg.Decision.Providers[in.Type]
	// The saved key goes only to the saved address: a half-typed or other address gets a typed key or none.
	savedKey := in.Address == "" || strings.TrimRight(in.Address, "/") == strings.TrimRight(pc.Address, "/")
	if in.Address != "" {
		pc.Address = in.Address
	}
	if pc.Address == "" {
		return []string{}, nil
	}
	key := in.Key
	if key == "" && savedKey && pc.KeyRef != "" {
		key, _ = decision.ResolveKey(p.keyDir(), pc.KeyRef)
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

// keyDir is where pasted provider keys live: one file per provider, only this account can read it.
func (p *Pool) keyDir() string {
	if p.keysDir != "" {
		return p.keysDir
	}
	return filepath.Join(p.st.Dir(), "keys")
}

// moveKeychainKeys moves an earlier version's keychain: key to a key file and switches the
// reference, the first time it is read this run. A key the Keychain will not give stays where it
// is (saving the key again moves it); the Keychain item itself is left alone. The decider runs it
// in the background, so no hook waits on a Keychain read.
func (p *Pool) moveKeychainKeys() {
	if p.keysDir != "" { // an evaluation reads the owner's keys; it never moves them
		return
	}
	for t, pc := range p.st.Config().Decision.Providers {
		if !strings.HasPrefix(pc.KeyRef, "keychain:") || !providerTypes[t] {
			continue
		}
		if _, tried := p.keyMoveTried.LoadOrStore(t, true); tried {
			continue
		}
		p.moveKeychainKey(t)
	}
}

func (p *Pool) moveKeychainKey(t string) {
	p.keySaveMu.Lock()
	defer p.keySaveMu.Unlock()
	pc := p.st.Config().Decision.Providers[t] // read again under the lock: a save may have come first
	if !strings.HasPrefix(pc.KeyRef, "keychain:") {
		return
	}
	key, err := decision.ResolveKey("", pc.KeyRef)
	if err != nil || key == "" {
		p.logf("decision: the %s key stays in the Keychain: it could not be read", t)
		return
	}
	ref, err := decision.StoreKeyFile(p.keyDir(), keyFileName(t), key)
	if err != nil {
		p.logf("decision: the %s key stays in the Keychain: %v", t, err)
		return
	}
	old, switched := pc.KeyRef, false
	err = p.st.UpdateConfig(func(c *store.Config) error {
		if cur, ok := c.Decision.Providers[t]; ok && cur.KeyRef == old { // not saved again meanwhile
			cur.KeyRef = ref
			c.Decision.Providers[t] = cur
			switched = true
		}
		return nil
	})
	if err != nil || !switched {
		p.removeKeyFile(ref)
	}
	if err != nil {
		p.logf("decision: the %s key stays in the Keychain: the setting was not switched: %v", t, err)
	}
}

// keyFileName is a new key file's name: the provider type and a random suffix, so each saved key has
// its own file and the setting that names it is the one switch from one key to the next.
func keyFileName(t string) string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return t + "-" + hex.EncodeToString(b)
}

// keySweepDelay is how long an unused key file is kept, so a decision that read its settings before
// a save still finds its key. ponytail: a fixed grace period; a decision held up longer than this
// fails once and is asked again.
const keySweepDelay = time.Minute

// sweepKeyFilesSoon removes the key files no saved model names, after keySweepDelay.
// Each retirement schedules its own sweep, and a sweep runs only once keySweepDelay has passed since
// the latest one: a key retired just before an earlier save's timer fires still gets its full minute.
func (p *Pool) sweepKeyFilesSoon() {
	p.keyRetired.Store(time.Now().UnixNano())
	time.AfterFunc(p.keySweepDelay, func() { p.sweepKeys(true) })
}

// sweepKeyFiles sweeps now: at startup, before any save can retire a key.
func (p *Pool) sweepKeyFiles() { p.sweepKeys(false) }

// sweepKeyFiles removes every file in the keys folder that no saved model's keyfile: reference names
// (a replaced key, a reference switched to env:, one left by a save that stopped half-way). Under
// keySaveMu: a save writes its file and the setting that names it under the same lock. A timed sweep
// skips while the latest retired key is younger than keySweepDelay; that key's own timer sweeps later.
func (p *Pool) sweepKeys(timed bool) {
	if p.keysDir != "" { // an evaluation reads the owner's keys; it never removes them
		return
	}
	p.keySaveMu.Lock()
	defer p.keySaveMu.Unlock()
	if timed && time.Since(time.Unix(0, p.keyRetired.Load())) < p.keySweepDelay {
		return
	}
	used := map[string]bool{}
	for _, pc := range p.st.Config().Decision.Providers {
		if name, ok := strings.CutPrefix(pc.KeyRef, "keyfile:"); ok {
			used[name] = true
		}
	}
	es, _ := os.ReadDir(p.keyDir())
	for _, e := range es {
		if !used[e.Name()] && e.Type().IsRegular() {
			p.removeKeyFile("keyfile:" + e.Name())
		}
	}
}

// removeKeyFile removes the key file a keyfile: reference names; any other reference is left alone.
func (p *Pool) removeKeyFile(ref string) {
	name, ok := strings.CutPrefix(ref, "keyfile:")
	if !ok || name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return
	}
	if err := os.Remove(filepath.Join(p.keyDir(), name)); err != nil && !os.IsNotExist(err) {
		p.logf("decision: an unused key file was not removed: %v", err)
	}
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
