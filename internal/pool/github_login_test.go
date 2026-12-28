package pool

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nduwork/pengupool-ai/internal/store"
)

func TestGitHubDeviceCodeReadsBothWordings(t *testing.T) {
	cases := []struct {
		line, want string
	}{
		{"! First copy your one-time code: AB12-CD34", "AB12-CD34"},
		{"! One-time code (A678-2DCA) copied to clipboard", "A678-2DCA"},
		{"one-time code: ab12-cd34", ""},
		{"Open this URL to continue in your web browser: https://github.com/login/device", ""},
		{"session AB12-CD34 is waiting", ""},
		{"one-time code is missing", ""},
		{"copied AB12-CD34 to the clipboard", ""},
	}
	for _, c := range cases {
		if got := ghDeviceCode(c.line); got != c.want {
			t.Errorf("%q: got %q, want %q", c.line, got, c.want)
		}
	}
}

// Signing in returns at once (no wait on GitHub's code), the code reaches github.status as soon as
// gh prints it, and the host opens no page itself: the owner's window does. Signing in again while it
// waits keeps the same code instead of starting another sign-in. Cancel leaves no error and no code.
// gh here is a fake on a temp PATH, and it prints either wording.
func TestGitHubLoginHandsTheCodeToTheWindow(t *testing.T) {
	for _, wording := range []struct {
		name, line, code string
	}{
		{"colon", "! First copy your one-time code: AB12-CD34", "AB12-CD34"},
		{"parentheses", "! One-time code (AB12-CD34) copied to clipboard", "AB12-CD34"},
	} {
		t.Run(wording.name, func(t *testing.T) {
			p, starts := fakeGitHubLogin(t, wording.line)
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
			s := waitGitHubCode(t, p)
			if s["user_code"] != wording.code || s["verification_uri"] != "https://github.com/login/device" {
				t.Fatalf("the code never reached github.status: %v", s)
			}
			again, err := p.githubLogin(context.Background(), struct{}{})
			if err != nil {
				t.Fatal(err)
			}
			if a := again.(map[string]any); a["user_code"] != wording.code {
				t.Fatalf("signing in again: %v", a)
			}
			if b, _ := os.ReadFile(starts); string(b) != "x\n" {
				t.Fatalf("gh auth login ran %q times", b)
			}

			cancelled, err := p.githubCancel(context.Background(), struct{}{})
			if err != nil {
				t.Fatal(err)
			}
			if c := cancelled.(map[string]any); c["message"] != "" || c["user_code"] != "" {
				t.Fatalf("cancel returned gh's output: %v", c)
			}
			s = waitGitHubIdle(t, p)
			msg, _ := s["message"].(string)
			if s["state"] == "authorizing" || s["user_code"] != "" || msg != "" {
				t.Fatalf("after cancel: %v", s)
			}
			if strings.Contains(msg, wording.code) || strings.Contains(msg, "one-time") || strings.Contains(msg, "One-time") {
				t.Fatalf("cancel showed the code or gh's output: %v", s)
			}
		})
	}
}

func fakeGitHubLogin(t *testing.T, codeLine string) (*Pool, string) {
	t.Helper()
	dir := t.TempDir()
	starts := filepath.Join(dir, "starts")
	fake := `#!/bin/sh
case "$1 $2" in
"auth status") echo '{"hosts":{}}' ;;
"auth login") echo x >> ` + starts + `; sleep 0.2; echo '` + codeLine + `' >&2; echo 'Open this URL to continue in your web browser: https://github.com/login/device' >&2; exec sleep 30 ;;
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
		_ = waitGitHubIdle(t, p)
	})
	return p, starts
}

func waitGitHubCode(t *testing.T, p *Pool) map[string]any {
	t.Helper()
	var s map[string]any
	for i := 0; i < 100; i++ {
		if s = p.githubStatus(); s["user_code"] != "" {
			return s
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("the code never reached github.status: %v", s)
	return s
}

func waitGitHubIdle(t *testing.T, p *Pool) map[string]any {
	t.Helper()
	var s map[string]any
	for i := 0; i < 50; i++ {
		gh.mu.Lock()
		busy := gh.cmd != nil
		gh.mu.Unlock()
		s = p.githubStatus()
		if !busy {
			return s
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("sign-in still running after cancel: %v", s)
	return s
}
