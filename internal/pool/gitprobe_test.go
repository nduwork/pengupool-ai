package pool

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// On a Mac, Git is there when the Command Line Tools are (xcode-select -p) or a git outside /usr/bin
// is on PATH; /usr/bin/git alone is Apple's stub, which would pop up the install dialog if run.
func TestGitProbeNeverRunsTheMacStub(t *testing.T) {
	setHostOS(t, "darwin")
	old := xcodeSelect
	t.Cleanup(func() { xcodeSelect = old })
	dir := t.TempDir()
	fake := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	xcodeSelect = fake("no-clt", "exit 2")
	if _, err := gitProbe([]string{"PATH=/usr/bin:/bin"}); err == nil || !strings.Contains(err.Error(), "Command Line Tools") {
		t.Fatalf("no Command Line Tools: %v", err)
	}
	xcodeSelect = fake("clt", "echo /Library/Developer/CommandLineTools")
	if v, err := gitProbe([]string{"PATH=/usr/bin:/bin"}); err != nil || v != "/usr/bin/git" {
		t.Fatalf("with the tools: %q %v", v, err)
	}
	xcodeSelect = fake("no-clt2", "exit 2")
	brew := filepath.Join(dir, "brewbin")
	if err := os.MkdirAll(brew, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(brew, "git"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if v, err := gitProbe([]string{"PATH=/usr/bin:" + brew}); err != nil || v != filepath.Join(brew, "git") {
		t.Fatalf("Homebrew's git: %q %v", v, err)
	}
	setHostOS(t, "linux")
	if _, err := gitProbe([]string{"PATH=" + filepath.Join(dir, "empty")}); err == nil {
		t.Fatal("linux without git")
	}
}
