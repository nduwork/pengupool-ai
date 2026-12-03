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
		if pc.KeyRef != "keyfile:jev" {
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
	for path, want := range map[string]os.FileMode{p.keyDir(): 0o700, filepath.Join(p.keyDir(), "jev"): 0o600} {
		if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != want {
			t.Fatalf("%s: %v %v, want %v", path, fi.Mode().Perm(), err, want)
		}
	}
	if es, _ := os.ReadDir(p.keyDir()); len(es) != 1 {
		t.Fatalf("keys folder holds %d files, want only jev (no temporary files left)", len(es))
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
	if ref := p.st.Config().Decision.Providers["jev"].KeyRef; ref != "keyfile:jev" {
		t.Fatalf("key_ref = %q", ref)
	}
	if got, _ := decision.ResolveKey(p.keyDir(), "keyfile:jev"); got != "sk-from-keychain" || reads != 1 {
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
	if _, err := os.Stat(filepath.Join(p.keyDir(), "jev")); !os.IsNotExist(err) {
		t.Fatalf("a key file was written: %v", err)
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
	if _, err := os.Stat(filepath.Join(p.keyDir(), "jev")); !os.IsNotExist(err) {
		t.Fatalf("keys/jev is still there: %v", err)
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
	if got, _ := decision.ResolveKey(p.keyDir(), "keyfile:jev"); got != "sk-in-use" {
		t.Fatalf("the refused save replaced the key: %q", got)
	}
}
