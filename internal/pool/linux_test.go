package pool

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/nduwork/pengupool-ai/internal/store"
)

func setHostOS(t *testing.T, goos string) {
	old := hostOS
	hostOS = goos
	t.Cleanup(func() { hostOS = old })
}

// On a Linux server, Open in Terminal and Move to Trash are refused with what to do instead, and
// settings.get says which OS the host runs, so the page hides them.
func TestMacOnlyActionsOnLinux(t *testing.T) {
	setHostOS(t, "linux")
	p := testPool(t)
	_ = p.st.Update(func(s *store.State) error {
		s.Sessions = append(s.Sessions, store.Session{ID: "sess-linux-1", Name: "one", State: "running", Cwd: t.TempDir()})
		return nil
	})
	_, err := p.openTerminal(context.Background(), sessionIn{SessionID: "sess-linux-1"})
	if err == nil || !strings.Contains(err.Error(), "macOS-only: run `pengupool-ai attach sess-linux-1`") {
		t.Fatalf("open terminal on Linux: %v", err)
	}
	if got := jsonOf(t, mustCall(t, p, "settings.get", struct{}{})); !strings.Contains(got, `"os":"linux"`) {
		t.Fatalf("settings.get: %s", got)
	}
}

// On Linux the update check picks this architecture's tarball and the update is the install command:
// the host never downloads or replaces itself.
func TestALinuxUpdateIsNotifyOnly(t *testing.T) {
	setHostOS(t, "linux")
	names := []string{"PenguPool-AI-0.13.0-mac-arm64.dmg", "PenguPool-AI-0.13.0-linux-amd64.tar.gz", "PenguPool-AI-0.13.0-linux-arm64.tar.gz", "PenguPool-AI-0.13.0-linux-amd64.tar.gz.sha256"}
	if got, want := releaseImage(names), "PenguPool-AI-0.13.0-linux-"+runtime.GOARCH+".tar.gz"; got != want {
		t.Fatalf("linux asset %q, want %q", got, want)
	}
	if releaseImage([]string{"PenguPool-AI-0.13.0-mac-arm64.dmg"}) != "" {
		t.Fatal("a Linux host picked a disk image")
	}
	p := testPool(t)
	_, err := p.updateDownload(context.Background(), updateDownloadIn{Tag: "v0.13.0", Asset: "PenguPool-AI-0.13.0-linux-amd64.tar.gz"})
	if err == nil || !strings.Contains(err.Error(), linuxInstall) {
		t.Fatalf("update.download on Linux: %v", err)
	}
	setHostOS(t, "darwin")
	if got := releaseImage(names); got != "PenguPool-AI-0.13.0-mac-arm64.dmg" {
		t.Fatalf("mac asset %q", got)
	}
}

// The GitHub CLI hint names only this host's way to install gh.
func TestTheGhHintFollowsTheHost(t *testing.T) {
	setHostOS(t, "linux")
	if got := ghInstall(); strings.Contains(got, "brew") || !strings.Contains(got, "https://cli.github.com") {
		t.Fatalf("linux hint %q", got)
	}
	setHostOS(t, "darwin")
	old := brewPaths
	t.Cleanup(func() { brewPaths = old })
	brew := filepath.Join(t.TempDir(), "brew")
	if err := os.WriteFile(brew, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	brewPaths = []string{brew}
	if got := ghInstall(); got != "`brew install gh`" {
		t.Fatalf("mac hint %q", got)
	}
	brewPaths = []string{filepath.Join(t.TempDir(), "none")} // a new Mac: no Homebrew
	if got := ghInstall(); strings.Contains(got, "brew") || !strings.Contains(got, ghMacInstaller) {
		t.Fatalf("mac hint without Homebrew %q", got)
	}
}
