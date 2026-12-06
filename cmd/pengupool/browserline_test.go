package main

import (
	"runtime"
	"strings"
	"testing"
)

// The daemon log names the browser app's address, never the owner token.
func TestBrowserAppLineHasNoToken(t *testing.T) {
	line := browserAppLine("127.0.0.1:7787")
	if strings.Contains(line, "token") || !strings.Contains(line, "http://127.0.0.1:7787/") {
		t.Fatalf("line = %q", line)
	}
}

// Messages name the command as it was run (pengupool-ai through the installed link) and, off macOS,
// serve as the way to start a host.
func TestMessagesNameTheCommandAsRun(t *testing.T) {
	defer func(c string) { cli = c }(cli)
	cli = "pengupool-ai"
	if line := browserAppLine("127.0.0.1:7787"); !strings.Contains(line, "signed-in link: pengupool-ai web") {
		t.Fatalf("line = %q", line)
	}
	want := "pengupool-ai serve"
	if runtime.GOOS == "darwin" {
		want = "pengupool-ai daemon"
	}
	if got := startCommand(); got != want {
		t.Fatalf("startCommand() = %q, want %q", got, want)
	}
}
