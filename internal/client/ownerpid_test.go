package client

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/nduwork/pengupool-ai/internal/protocol"
)

// The owner token goes only to the host the app started: a socket whose peer is another process (an
// agent that replaced the socket file) gets no token, and neither does an unknown host pid.
func TestOwnerTokenOnlyToTheHostPID(t *testing.T) {
	dir, err := os.MkdirTemp("", "ppc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close()
		}
	}()
	defer func(tok string, pid int) { OwnerToken, OwnerHostPID = tok, pid }(OwnerToken, OwnerHostPID)
	OwnerToken = "tok"
	for _, tc := range []struct {
		pid  int
		sent bool
	}{{0, false}, {os.Getpid() + 1, false}, {os.Getpid(), true}} { // the listener here is this process
		OwnerHostPID = tc.pid
		c, err := Dial(context.Background(), sock, protocol.KindCLI, "t")
		if err != nil {
			t.Fatal(err)
		}
		if (c.token == "tok") != tc.sent {
			t.Errorf("host pid %d: token sent %v, want %v", tc.pid, c.token == "tok", tc.sent)
		}
		c.Close()
	}
}
