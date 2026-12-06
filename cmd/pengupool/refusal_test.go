package main

import (
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nduwork/pengupool-ai/internal/protocol"
)

// fakeHost answers hello (and the session list, unless refuseList) and refuses every other request,
// as the host refuses an owner-only one.
func fakeHost(t *testing.T, refuseList bool) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "ppr") // unix socket paths are limited to 104 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if err := os.MkdirAll(filepath.Join(dir, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", hubSocket(dir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				for {
					f, err := protocol.ReadFrame(c)
					if err != nil {
						return
					}
					m, err := protocol.DecodeControl(f)
					if err != nil {
						return
					}
					reply := &protocol.Message{ID: m.ID, Type: protocol.TypeError, Code: protocol.CodeForbidden, Message: "this is for the owner, in the PenguPool app"}
					switch {
					case m.Type == protocol.TypeHello:
						reply = &protocol.Message{ID: m.ID, Type: protocol.TypeHello, V: protocol.Version}
					case m.Type == protocol.TypeSessionList && !refuseList:
						reply = &protocol.Message{ID: m.ID, Type: protocol.TypeSessionList, Sessions: []protocol.SessionView{{ID: "01abcdef", Name: "x", State: "running"}}}
					}
					if err := protocol.WriteControl(c, reply); err != nil {
						return
					}
				}
			}()
		}
	}()
	return dir
}

// A refused reply is a failure, never success: kill does not say "stopped", new does not print a
// session, and a refused list is not "no sessions".
func TestRefusedRepliesAreFailures(t *testing.T) {
	stdout := func(f func() error) (string, error) {
		r, w, _ := os.Pipe()
		old := os.Stdout
		os.Stdout = w
		err := f()
		os.Stdout = old
		w.Close()
		b, _ := io.ReadAll(r)
		return string(b), err
	}
	dir := fakeHost(t, false)
	if out, err := stdout(func() error { return cmdKill([]string{"--store", dir, "x"}) }); err == nil || strings.Contains(out, "stopped") || !strings.Contains(err.Error(), "for the owner") {
		t.Fatalf("kill refused: %q %v", out, err)
	}
	if out, err := stdout(func() error { return cmdNew([]string{"--store", dir, "--raw", "--name", "y", "--", "/bin/true"}) }); err == nil || out != "" {
		t.Fatalf("new refused: %q %v", out, err)
	}
	if _, err := rpc(t.Context(), dir, "experience.export", struct{}{}); err == nil {
		t.Fatal("rpc refused: no error")
	}
	dir = fakeHost(t, true)
	if out, err := stdout(func() error { return cmdList([]string{"--store", dir}) }); err == nil || strings.Contains(out, "no sessions") {
		t.Fatalf("ls refused: %q %v", out, err)
	}
}
