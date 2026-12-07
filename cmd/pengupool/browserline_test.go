package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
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
	if b := bannerText("PenguPool is already running", "127.0.0.1:7787", "", false, "", ""); !strings.Contains(b, "pengupool-ai server stop 7787") || !strings.Contains(b, "run pengupool-ai serve") {
		t.Fatalf("banner = %q", b)
	}
	want := "pengupool-ai serve"
	if runtime.GOOS == "darwin" {
		want = "pengupool-ai daemon"
	}
	if got := startCommand(); got != want {
		t.Fatalf("startCommand() = %q, want %q", got, want)
	}
}

// web prints the running host's address and never a token.
func TestWebPrintsTheAddressOnly(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "run", "hub.addr"), []byte("127.0.0.1:7787\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r, w, _ := os.Pipe()
	old := os.Stdout
	os.Stdout = w
	err := cmdWeb([]string{"--store", dir})
	os.Stdout = old
	w.Close()
	out, _ := io.ReadAll(r)
	if err != nil || string(out) != "http://127.0.0.1:7787/\n" {
		t.Fatalf("web = %q, %v", out, err)
	}
}

// The daemon hands the owner token to the app's pipe once and closes its end: the app reads it, then
// end of file.
func TestHandOverTokenWritesOnceAndCloses(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	fd, err := syscall.Dup(int(w.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	w.Close()
	if err := handOverToken(fd, "tok-abc"); err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(r) // returns only once every write end is closed
	if !bytes.Equal(got, []byte("tok-abc\n")) {
		t.Fatalf("pipe = %q", got)
	}
}
