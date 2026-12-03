package pool

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nduwork/pengupool-ai/internal/decision"
	"github.com/nduwork/pengupool-ai/internal/store"
)

// noKeychain makes any keychain read in this test fail loudly: tests never call security(1).
func noKeychain(t *testing.T, read func(string) (string, error)) {
	old := decision.ReadKeychain
	t.Cleanup(func() { decision.ReadKeychain = old })
	if read == nil {
		read = func(string) (string, error) { t.Error("a test read the Keychain"); return "", errors.New("no") }
	}
	decision.ReadKeychain = read
}

// A pasted key goes to keys/<type>, 0600 in a 0700 folder, and config.json keeps only keyfile:<type>.
func TestASavedKeyIsAPrivateFile(t *testing.T) {
	noKeychain(t, nil)
	p := testPool(t)
	jev := store.ProviderConfig{Type: "jev", Format: "systemone", Address: "https://jev.example/v1"}
	for _, key := range []string{"sk-first-secret", "sk-second-secret"} {
		if _, err := p.providerSave(context.Background(), providerSaveIn{Provider: jev, Key: key}); err != nil {
			t.Fatal(err)
		}
		pc := p.st.Config().Decision.Providers["jev"]
		if !strings.HasPrefix(pc.KeyRef, "keyfile:jev-") {
			t.Fatalf("key_ref = %q", pc.KeyRef)
		}
		if got, err := decision.ResolveKey(p.keyDir(), pc.KeyRef); err != nil || got != key {
			t.Fatalf("read back %q, %v; want %q", got, err, key)
		}
		cfg, _ := os.ReadFile(filepath.Join(p.st.Dir(), store.ConfigFile))
		if strings.Contains(string(cfg), "secret") {
			t.Fatalf("config.json has the key:\n%s", cfg)
		}
	}
	p.sweepKeyFiles() // what the save schedules a minute later
	file := strings.TrimPrefix(p.st.Config().Decision.Providers["jev"].KeyRef, "keyfile:")
	for path, want := range map[string]os.FileMode{p.keyDir(): 0o700, filepath.Join(p.keyDir(), file): 0o600} {
		if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != want {
			t.Fatalf("%s: %v %v, want %v", path, fi.Mode().Perm(), err, want)
		}
	}
	if es, _ := os.ReadDir(p.keyDir()); len(es) != 1 {
		t.Fatalf("keys folder holds %d files, want only the key in use (the earlier one removed, no temporary files left)", len(es))
	}
}

// An earlier version's keychain: key moves to a key file the first time it is read, once a run.
func TestAKeychainKeyMovesToAFile(t *testing.T) {
	reads := 0
	noKeychain(t, func(account string) (string, error) {
		reads++
		if account != "provider-jev" {
			t.Errorf("read account %q", account)
		}
		return "sk-from-keychain", nil
	})
	p := testPool(t)
	cfg := p.st.Config()
	cfg.Decision.Active = "jev"
	cfg.Decision.Providers = map[string]store.ProviderConfig{"jev": {Type: "jev", Format: "systemone", Address: "https://jev.example/v1", KeyRef: "keychain:provider-jev"}}
	if err := p.st.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	p.moveKeychainKeys()
	p.moveKeychainKeys()
	ref := p.st.Config().Decision.Providers["jev"].KeyRef
	if !strings.HasPrefix(ref, "keyfile:jev-") {
		t.Fatalf("key_ref = %q", ref)
	}
	if got, _ := decision.ResolveKey(p.keyDir(), ref); got != "sk-from-keychain" || reads != 1 {
		t.Fatalf("key %q after %d keychain reads", got, reads)
	}
}

// A key the Keychain will not give stays a keychain: reference, tried once a run.
func TestAnUnreadableKeychainKeyStays(t *testing.T) {
	reads := 0
	noKeychain(t, func(string) (string, error) { reads++; return "", errors.New("exit 36") })
	p := testPool(t)
	cfg := p.st.Config()
	cfg.Decision.Active = "jev"
	cfg.Decision.Providers = map[string]store.ProviderConfig{"jev": {Type: "jev", Format: "systemone", Address: "https://jev.example/v1", KeyRef: "keychain:provider-jev"}}
	if err := p.st.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	p.moveKeychainKeys()
	p.moveKeychainKeys()
	if ref := p.st.Config().Decision.Providers["jev"].KeyRef; ref != "keychain:provider-jev" || reads != 1 {
		t.Fatalf("key_ref = %q after %d reads", ref, reads)
	}
	if es, _ := os.ReadDir(p.keyDir()); len(es) != 0 {
		t.Fatalf("a key file was written: %d files", len(es))
	}
}

// A keyfile: reference names a file in the keys folder, never a path out of it.
func TestAKeyFileReferenceIsNotAPath(t *testing.T) {
	pc := store.ProviderConfig{Type: "jev", Format: "systemone", Address: "https://jev.example/v1", KeyRef: "keyfile:../config"}
	if decision.Validate(pc) == nil {
		t.Fatal("keyfile:../config was accepted")
	}
	if _, err := decision.ResolveKey(t.TempDir(), "keyfile:../config"); err == nil {
		t.Fatal("keyfile:../config was read")
	}
	if _, err := decision.StoreKeyFile(t.TempDir(), "jev", "two\nlines"); err == nil {
		t.Fatal("a two-line key was saved")
	}
}

// A provider that echoes the key in its refusal never gets it onto the screen: a 401 or 403 shows
// only a plain message, and any other refusal shows the key, whole or as a printed prefix, as [key].
func TestACheckNeverShowsTheKey(t *testing.T) {
	noKeychain(t, nil)
	const key = "sk-audit-PASTE-1234567890"
	for _, c := range []struct {
		code int
		want string
	}{{401, "rejected the API key"}, {403, "rejected the API key"}, {500, "[key]"}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(c.code)
			_, _ = io.WriteString(w, `{"error":{"message":"Incorrect API key provided: `+key+` (shown as `+key[:12]+`…)"}}`)
		}))
		p := testPool(t)
		if _, err := p.providerSave(context.Background(), providerSaveIn{Provider: store.ProviderConfig{Type: "jev", Format: "systemone", Address: srv.URL}, Key: key}); err != nil {
			t.Fatal(err)
		}
		r, err := p.providerCheck(context.Background(), providerTypeIn{Type: "jev"})
		srv.Close()
		if err != nil {
			t.Fatal(err)
		}
		m := r.(map[string]any)
		shown := m["error"].(string) + " " + m["hint"].(string)
		if strings.Contains(shown, key[:12]) || strings.Contains(shown, "provider_refused") || !strings.Contains(shown, c.want) {
			t.Fatalf("HTTP %d showed %q", c.code, shown)
		}
	}
}

// Switching from a pasted key to an env: reference removes the pasted key's file.
func TestASwitchedReferenceRemovesTheKeyFile(t *testing.T) {
	noKeychain(t, nil)
	p := testPool(t)
	jev := store.ProviderConfig{Type: "jev", Format: "systemone", Address: "https://jev.example/v1"}
	if _, err := p.providerSave(context.Background(), providerSaveIn{Provider: jev, Key: "sk-pasted"}); err != nil {
		t.Fatal(err)
	}
	jev.KeyRef = "env:JEV_KEY"
	if _, err := p.providerSave(context.Background(), providerSaveIn{Provider: jev}); err != nil {
		t.Fatal(err)
	}
	p.sweepKeyFiles() // what the save schedules a minute later
	if es, _ := os.ReadDir(p.keyDir()); len(es) != 0 {
		t.Fatalf("the pasted key's file is still there: %d files", len(es))
	}
}

// The decider never waits for a keychain move: a Keychain that hangs on a prompt nobody answers
// cannot hold a hook past its deadline, and a provider save is not held behind it.
func TestALegacyKeyMoveNeverBlocksTheDecider(t *testing.T) {
	entered, release, left := make(chan struct{}), make(chan struct{}), make(chan struct{})
	noKeychain(t, func(string) (string, error) {
		close(entered)
		<-release
		defer close(left)
		return "", errors.New("no")
	})
	defer func() { <-entered; close(release); <-left }() // the move has read the stub before the cleanup puts it back
	p := testPool(t)
	cfg := p.st.Config()
	cfg.Decision.Active = "ollama"
	cfg.Decision.Providers = map[string]store.ProviderConfig{
		"ollama": {Type: "ollama", Format: "ollama-systemone", Address: "http://127.0.0.1:1", Model: "m"},
		"jev":    {Type: "jev", Format: "systemone", Address: "https://jev.example/v1", KeyRef: "keychain:provider-jev"},
	}
	if err := p.st.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { p.decider(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("decider() waited for the keychain move")
	}
}

// A save the host refuses (here a Jev model with no address) leaves the key in use as it was: the
// key file is written only after the settings are valid and saved.
func TestARefusedSaveKeepsTheKeyInUse(t *testing.T) {
	noKeychain(t, nil)
	p := testPool(t)
	jev := store.ProviderConfig{Type: "jev", Format: "systemone", Address: "https://jev.example/v1"}
	if _, err := p.providerSave(context.Background(), providerSaveIn{Provider: jev, Key: "sk-in-use"}); err != nil {
		t.Fatal(err)
	}
	bad := jev
	bad.Address = ""
	if _, err := p.providerSave(context.Background(), providerSaveIn{Provider: bad, Key: "sk-refused"}); err == nil {
		t.Fatal("a Jev model with no address was saved")
	}
	if got, _ := decision.ResolveKey(p.keyDir(), p.st.Config().Decision.Providers["jev"].KeyRef); got != "sk-in-use" {
		t.Fatalf("the refused save replaced the key: %q", got)
	}
	if es, _ := os.ReadDir(p.keyDir()); len(es) != 1 {
		t.Fatalf("the refused save left a key file: %d files", len(es))
	}
}

// A new address and a new key change together: whenever the saved settings name the new address,
// the key they name is the new key, so the old key is never sent to the new service.
func TestANewAddressNeverGetsTheOldKey(t *testing.T) {
	noKeychain(t, nil)
	p := testPool(t)
	old := store.ProviderConfig{Type: "jev", Format: "systemone", Address: "https://old.example/v1"}
	if _, err := p.providerSave(context.Background(), providerSaveIn{Provider: old, Key: "sk-old-service"}); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	bad := make(chan string, 1)
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			pc := p.st.Config().Decision.Providers["jev"]
			key, err := decision.ResolveKey(p.keyDir(), pc.KeyRef)
			if err == nil && pc.Address == "https://new.example/v1" && key != "sk-new-service" {
				select {
				case bad <- key:
				default:
				}
				return
			}
		}
	}()
	updated := old
	updated.Address = "https://new.example/v1"
	if _, err := p.providerSave(context.Background(), providerSaveIn{Provider: updated, Key: "sk-new-service"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	close(stop)
	select {
	case k := <-bad:
		t.Fatalf("the new address was paired with the key %q", k)
	default:
	}
}

// A tab opened before another one replaced the key saves an edit without pasting a key: the key
// saved now stays, and its file is kept.
func TestAnOlderTabKeepsTheReplacedKey(t *testing.T) {
	noKeychain(t, nil)
	p := testPool(t)
	jev := store.ProviderConfig{Type: "jev", Format: "systemone", Address: "https://jev.example/v1"}
	if _, err := p.providerSave(context.Background(), providerSaveIn{Provider: jev, Key: "sk-first"}); err != nil {
		t.Fatal(err)
	}
	tabB := p.st.Config().Decision.Providers["jev"] // loaded before tab A's new key
	if _, err := p.providerSave(context.Background(), providerSaveIn{Provider: jev, Key: "sk-second"}); err != nil {
		t.Fatal(err)
	}
	tabB.Model = "edited"
	if _, err := p.providerSave(context.Background(), providerSaveIn{Provider: tabB}); err != nil {
		t.Fatal(err)
	}
	p.sweepKeyFiles()
	pc := p.st.Config().Decision.Providers["jev"]
	if got, err := decision.ResolveKey(p.keyDir(), pc.KeyRef); err != nil || got != "sk-second" || pc.Model != "edited" {
		t.Fatalf("after the older tab's save: key %q (%v), model %q", got, err, pc.Model)
	}
}

// A decision that read its settings before a key save still finds its key: the replaced file is
// removed only by the sweep, a minute later.
func TestAReplacedKeyStaysForADecisionUnderWay(t *testing.T) {
	noKeychain(t, nil)
	p := testPool(t)
	jev := store.ProviderConfig{Type: "jev", Format: "systemone", Address: "https://jev.example/v1"}
	if _, err := p.providerSave(context.Background(), providerSaveIn{Provider: jev, Key: "sk-first"}); err != nil {
		t.Fatal(err)
	}
	underWay := p.st.Config().Decision.Providers["jev"].KeyRef
	if _, err := p.providerSave(context.Background(), providerSaveIn{Provider: jev, Key: "sk-second"}); err != nil {
		t.Fatal(err)
	}
	if got, err := decision.ResolveKey(p.keyDir(), underWay); err != nil || got != "sk-first" {
		t.Fatalf("the decision under way lost its key: %q, %v", got, err)
	}
}

// A tab opened before another save changed the address and key cannot pair the key saved now with
// the old address it still shows: that save is refused, and the saved address keeps its own key.
func TestAStaleAddressNeverGetsTheCurrentKey(t *testing.T) {
	noKeychain(t, nil)
	p := testPool(t)
	a := store.ProviderConfig{Type: "jev", Format: "systemone", Address: "https://a.example/v1"}
	if _, err := p.providerSave(context.Background(), providerSaveIn{Provider: a, Key: "sk-a"}); err != nil {
		t.Fatal(err)
	}
	stale := p.st.Config().Decision.Providers["jev"]
	b := a
	b.Address = "https://b.example/v1"
	if _, err := p.providerSave(context.Background(), providerSaveIn{Provider: b, Key: "sk-b"}); err != nil {
		t.Fatal(err)
	}
	stale.Model = "edited"
	if _, err := p.providerSave(context.Background(), providerSaveIn{Provider: stale}); err == nil {
		t.Fatal("a stale tab's save with the old address was taken")
	}
	got := p.st.Config().Decision.Providers["jev"]
	if key, _ := decision.ResolveKey(p.keyDir(), got.KeyRef); got.Address != b.Address || key != "sk-b" {
		t.Fatalf("saved %s with key %q", got.Address, key)
	}
}

// A replaced key keeps its full grace period from when it stopped being used, not from an earlier
// save's timer.
func TestAKeyRetiredLateKeepsItsGracePeriod(t *testing.T) {
	noKeychain(t, nil)
	p := testPool(t)
	p.keySweepDelay = 300 * time.Millisecond
	jev := store.ProviderConfig{Type: "jev", Format: "systemone", Address: "https://jev.example/v1"}
	save := func(k string) string {
		if _, err := p.providerSave(context.Background(), providerSaveIn{Provider: jev, Key: k}); err != nil {
			t.Fatal(err)
		}
		return p.st.Config().Decision.Providers["jev"].KeyRef
	}
	save("sk-1")
	save("sk-2") // retires sk-1: a sweep at +300ms
	second := p.st.Config().Decision.Providers["jev"].KeyRef
	time.Sleep(250 * time.Millisecond)
	save("sk-3")                       // retires sk-2 at +250ms
	time.Sleep(150 * time.Millisecond) // +400ms: the first timer has fired
	if got, err := decision.ResolveKey(p.keyDir(), second); err != nil || got != "sk-2" {
		t.Fatalf("a key retired 150ms ago was swept: %q, %v", got, err)
	}
	time.Sleep(400 * time.Millisecond) // +800ms: sk-2's own minute is up
	if _, err := decision.ResolveKey(p.keyDir(), second); err == nil {
		t.Fatal("the retired key was never swept")
	}
}
