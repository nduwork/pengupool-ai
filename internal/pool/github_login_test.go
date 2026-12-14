package pool

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nduwork/pengupool-ai/internal/store"
)

// Signing in returns at once (no wait on GitHub's code), the code reaches github.status as soon as
// gh prints it, and the host opens no page itself: the owner's window does. Signing in again while it
// waits keeps the same code instead of starting another sign-in. gh here is a fake on a temp PATH.
func TestGitHubLoginHandsTheCodeToTheWindow(t *testing.T) {
	dir := t.TempDir()
	starts := filepath.Join(dir, "starts")
	fake := `#!/bin/sh
case "$1 $2" in
"auth status") echo '{"hosts":{}}' ;;
"auth login") echo x >> ` + starts + `; sleep 2; echo '! First copy your one-time code: AB12-CD34' >&2; echo 'Open this URL to continue in your web browser: https://github.com/login/device' >&2; exec sleep 30 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := New(Options{Store: st, Exe: "pengupool", Env: []string{"PATH=" + dir + ":/usr/bin:/bin", "HOME=" + t.TempDir()}})
	t.Cleanup(func() {
		_, _ = p.githubCancel(context.Background(), struct{}{})
		for i := 0; i < 50 && func() bool { gh.mu.Lock(); defer gh.mu.Unlock(); return gh.cmd != nil }(); i++ {
			time.Sleep(100 * time.Millisecond)
		}
	})

	began := time.Now()
	r, err := p.githubLogin(context.Background(), struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Since(began); d > time.Second {
		t.Fatalf("sign-in waited %v for the code", d)
	}
	if s := r.(map[string]any); s["state"] != "authorizing" || s["user_code"] != "" {
		t.Fatalf("at once: %v", s)
	}
	var s map[string]any
	for i := 0; i < 100; i++ {
		if s = p.githubStatus(); s["user_code"] != "" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if s["user_code"] != "AB12-CD34" || s["verification_uri"] != "https://github.com/login/device" {
		t.Fatalf("the code never reached github.status: %v", s)
	}
	again, err := p.githubLogin(context.Background(), struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	if a := again.(map[string]any); a["user_code"] != "AB12-CD34" {
		t.Fatalf("signing in again: %v", a)
	}
	if b, _ := os.ReadFile(starts); string(b) != "x\n" {
		t.Fatalf("gh auth login ran %q times", b)
	}
}
