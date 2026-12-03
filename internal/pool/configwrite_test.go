package pool

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nduwork/pengupool-ai/internal/store"
)

// A sync setting saved while its repository is checked on GitHub keeps a decision model saved
// meanwhile: each writer edits only its own fields of the config as it is when it writes.
// (pr-review-agent-codex's repro; it failed while syncSet saved its earlier whole snapshot.)
func TestASyncSaveKeepsAModelSavedMeanwhile(t *testing.T) {
	noKeychain(t, nil)
	p := testPool(t)
	cfg := p.st.Config()
	cfg.Decision.Active = ""
	cfg.Sync.GitHub = false
	cfg.Decision.Providers = map[string]store.ProviderConfig{"jev": {Type: "jev", Format: "systemone", Address: "https://old.example/v1", KeyRef: "env:OLD_REVIEW"}}
	if err := p.st.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	d := t.TempDir()
	entered, release := filepath.Join(d, "entered"), filepath.Join(d, "release")
	script := fmt.Sprintf("#!/bin/sh\n: > %q\nwhile [ ! -f %q ]; do /bin/sleep 0.01; done\nprintf '%%s' '{\"viewerPermission\":\"ADMIN\",\"visibility\":\"PRIVATE\"}'\n", entered, release)
	if err := os.WriteFile(filepath.Join(d, "gh"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	p.env = []string{"PATH=" + d}
	repo := "review-owner/review-repo"
	done := make(chan error, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go func() { _, err := p.syncSet(ctx, syncSetIn{Repo: &repo}); done <- err }()
	defer os.WriteFile(release, nil, 0o600)
	for {
		if _, err := os.Stat(entered); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("the fake gh was never run")
		default:
			time.Sleep(time.Millisecond)
		}
	}
	updated := store.ProviderConfig{Type: "jev", Format: "systemone", Address: "https://new.example/v1", KeyRef: "env:NEW_REVIEW"}
	if _, err := p.providerSave(ctx, providerSaveIn{Provider: updated}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := p.st.Config().Decision.Providers["jev"]; got != updated {
		t.Fatalf("the sync save undid the model saved meanwhile: address=%s ref=%s", got.Address, got.KeyRef)
	}
	if p.st.Config().Sync.Repo != repo {
		t.Fatalf("sync repo = %q", p.st.Config().Sync.Repo)
	}
}
