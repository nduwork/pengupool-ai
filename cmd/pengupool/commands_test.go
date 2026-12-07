package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nduwork/pengupool-ai/internal/store"
)

func TestWriteHostVersion(t *testing.T) {
	dir := t.TempDir()
	if err := writeHostVersion(dir, "pengupool 0.8.0+abc (protocol v1)"); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "run", "host.version"))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "pengupool 0.8.0+abc (protocol v1)\n" {
		t.Fatalf("host.version = %q", b)
	}
	if fi, err := os.Stat(filepath.Join(dir, "run", "host.version")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("host.version mode: %v %v", fi.Mode(), err)
	}
}

// A reader (the desktop app) never sees host.version empty or half written while the daemon rewrites it.
func TestHostVersionIsNeverReadHalfWritten(t *testing.T) {
	dir := t.TempDir()
	line := "pengupool 0.13.0 (protocol v1)"
	if err := writeHostVersion(dir, line); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 500 {
			if err := writeHostVersion(dir, line); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	file := filepath.Join(dir, "run", "host.version")
	for reading := true; reading; {
		select {
		case <-done:
			reading = false
		default:
		}
		if b, err := os.ReadFile(file); err != nil || string(b) != line+"\n" {
			t.Fatalf("read %q, %v", b, err)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "run", ".host.version-*")); len(left) != 0 {
		t.Fatalf("temp files left: %v", left)
	}
}

// noSecurity builds a daemon these tests run (a real binary, outside go test's guard) with security(1)
// at a path that doesn't exist, so it can never reach the real Keychain, whatever its store holds.
const noSecurity = "-X github.com/nduwork/pengupool-ai/internal/secrets.SecurityPath=/nonexistent/pengupool-no-security-in-tests"

// The desktop app keeps a running host only when run/host.version is the line its bundled binary
// prints for `version` (desktop/src/host.ts). A real daemon must write exactly that line, or every
// update leaves the old host running.
func TestDaemonWritesItsVersion(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the daemon")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "pengupool")
	if out, err := exec.Command("go", "build", "-ldflags", noSecurity, "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	want, err := exec.Command(bin, "version").Output()
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(dir, "home")
	cmd := exec.Command(bin, "daemon", "--http", "127.0.0.1:0")
	cmd.Env = append(os.Environ(), "PENGUPOOL_HOME="+home, "PENGUPOOL_SESSION_ID=", "PENGUPOOL_APP=test") // PENGUPOOL_APP: never the owner's login shell
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	file := filepath.Join(home, "v2", "run", "host.version")
	for range 200 {
		if b, err := os.ReadFile(file); err == nil {
			if strings.TrimSpace(string(b)) != strings.TrimSpace(string(want)) {
				t.Fatalf("host.version = %q, version prints %q", b, want)
			}
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("the daemon never wrote run/host.version")
}

// After a reboot (the host and the workers gone) the host offers the sessions that were running for
// restore; a session whose worker survived (the host alone restarted, an update) is adopted and
// never offered.
func TestHostOffersLostSessionsForRestore(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the daemon")
	}
	dir, err := os.MkdirTemp("/tmp", "pp") // unix socket paths are limited to 104 bytes
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "pengupool")
	t.Cleanup(func() {
		_ = exec.Command("pkill", "-f", bin).Run()
		_ = os.RemoveAll(dir)
	})
	if out, err := exec.Command("go", "build", "-ldflags", noSecurity, "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	env := append(os.Environ(), "PENGUPOOL_HOME="+filepath.Join(dir, "h"), "PENGUPOOL_SESSION_ID=", "PENGUPOOL_APP=test")
	store := filepath.Join(dir, "h", "v2")
	token := "" // the owner token, as the app gets it: once, on the daemon's inherited pipe
	hostPID := 0
	host := func() *exec.Cmd {
		_ = os.Remove(filepath.Join(store, "run", "hub.sock"))
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		d := exec.Command(bin, "daemon", "--http", "127.0.0.1:0", "--token-fd", "3")
		d.Env = env
		d.ExtraFiles = []*os.File{w}
		if err := d.Start(); err != nil {
			t.Fatal(err)
		}
		w.Close()
		line, err := bufio.NewReader(r).ReadString('\n')
		r.Close()
		if err != nil {
			t.Fatalf("no owner token on the pipe: %v", err)
		}
		var addr string
		token, addr, _ = strings.Cut(strings.TrimSpace(line), " ")
		if !strings.HasPrefix(addr, "127.0.0.1:") || token == "" {
			t.Fatalf("the pipe gave no token and bound address (address %q)", addr)
		}
		hostPID = d.Process.Pid
		for range 400 {
			if c, err := net.Dial("unix", filepath.Join(store, "run", "hub.sock")); err == nil {
				c.Close()
				return d
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatal("the host never listened")
		return nil
	}
	session := func(name string) string {
		nw := exec.Command(bin, "--owner-stdin", "--host-pid", strconv.Itoa(hostPID), "new", "--raw", "--name", name, "--cwd", dir, "--", "/bin/sh", "-c", "sleep 300")
		nw.Env = env
		nw.Stdin = strings.NewReader(token + "\n")
		out, err := nw.CombinedOutput()
		if err != nil {
			t.Fatalf("new: %v\n%s", err, out)
		}
		sid, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\t")
		return sid
	}
	worker := func(sid string) *exec.Cmd {
		return exec.Command("pkill", "-KILL", "-f", bin+" worker --session-id "+sid)
	}
	restore := func() []string {
		b, err := os.ReadFile(filepath.Join(store, "state.json"))
		if err != nil {
			t.Fatal(err)
		}
		var st struct {
			Restore []string `json:"restore"`
		}
		_ = json.Unmarshal(b, &st)
		return st.Restore
	}

	// A --token-fd that isn't the app's pipe or socket is refused before the token exists: a regular
	// file would keep it on disk, and an unopened fd may be the runtime's poller.
	reg, err := os.Create(filepath.Join(dir, "not-a-pipe"))
	if err != nil {
		t.Fatal(err)
	}
	for _, extra := range [][]*os.File{{reg}, nil} {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		bad := exec.CommandContext(ctx, bin, "daemon", "--http", "127.0.0.1:0", "--token-fd", "3")
		bad.Env = env
		bad.ExtraFiles = extra
		if out, err := bad.CombinedOutput(); err == nil || !strings.Contains(string(out), "--token-fd: 3 is not") {
			t.Fatalf("daemon took a --token-fd that isn't a pipe (err %v): %s", err, out)
		}
	}
	if b, _ := os.ReadFile(reg.Name()); len(b) != 0 {
		t.Fatal("the token was written to a regular file")
	}
	reg.Close()
	d := host()
	// A terminal's new without the token is refused: what an agent gets detached from its session
	// (`( cmd & )`), with no token file in the store to read.
	nw := exec.Command(bin, "new", "--raw", "--name", "x", "--cwd", dir, "--", "/bin/sh", "-c", "sleep 300")
	nw.Env = env
	if out, err := nw.CombinedOutput(); err == nil || !strings.Contains(string(out), "for the owner, in the PenguPool app") {
		t.Fatalf("new without the token: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(store, "run", "hub.token")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the store holds a token file: %v", err)
	}
	// The same, detached from this process tree as an agent would (`( cmd & )`): every owner-only request
	// is refused, since there is no token to send.
	for i, args := range [][]string{
		{"new", "--raw", "--name", "x", "--cwd", dir, "--", "/bin/sh", "-c", "sleep 300"},
		{"rpc", "session.launch", "{}"},
		{"rpc", "node.connect", `{"id":"x"}`},
		{"experience", "export", filepath.Join(dir, "exported.json")},
	} {
		out := filepath.Join(dir, fmt.Sprintf("detached-%d.out", i))
		sh := exec.Command("/bin/sh", append([]string{"-c", `( ( "$0" "$@" >"$OUT" 2>&1; echo "exit=$?" >>"$OUT" ) & )`, bin}, args...)...)
		sh.Env = append(env, "OUT="+out)
		if err := sh.Run(); err != nil {
			t.Fatal(err)
		}
		var b []byte
		for range 200 {
			if b, _ = os.ReadFile(out); strings.Contains(string(b), "exit=") {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		if !strings.Contains(string(b), "for the owner, in the PenguPool app") || strings.Contains(string(b), "exit=0") {
			t.Errorf("detached %s: %s", args[0], b)
		}
	}
	lost, kept := session("lost"), session("kept")
	_ = d.Process.Signal(syscall.SIGTERM) // the host stops; its workers keep running
	_ = d.Wait()
	_ = worker(lost).Run() // a reboot ends this one
	time.Sleep(200 * time.Millisecond)
	d = host()
	defer func() { _ = d.Process.Kill(); _ = d.Wait() }()
	if got := restore(); !slices.Equal(got, []string{lost}) {
		t.Fatalf("restore = %v, want only %s (kept %s)", got, lost, kept)
	}
}

// The Serve name is the only phone host.
func TestPhoneHosts(t *testing.T) {
	if got := phoneHosts("https://mac.tail1.ts.net/"); !slices.Equal(got, []string{"mac.tail1.ts.net"}) {
		t.Errorf("phoneHosts = %v", got)
	}
	if got := phoneHosts(""); !slices.Equal(got, []string{""}) {
		t.Errorf("phoneHosts without Serve = %v", got)
	}
}

// `ask "Q" --option A --option B`: options after the question are options, not words of it.
func TestParseInterspersed(t *testing.T) {
	fs := flag.NewFlagSet("ask", flag.ContinueOnError)
	var opts []string
	fs.Func("option", "", func(v string) error { opts = append(opts, v); return nil })
	words, err := parseInterspersed(fs, []string{"Force-push", "#65?", "--option", "Yes, force-push #65", "--option=Hold"})
	if err != nil || !slices.Equal(words, []string{"Force-push", "#65?"}) || !slices.Equal(opts, []string{"Yes, force-push #65", "Hold"}) {
		t.Fatalf("words %q, options %q, %v", words, opts, err)
	}
}

// Local network is gone: a config that still turns it on loads (and is reported for the log
// line), and a wildcard --http is refused before the host starts.
func TestLocalNetworkRemoved(t *testing.T) {
	dir := t.TempDir()
	if lanInConfig(dir) {
		t.Fatal("no config.json reads as Local network on")
	}
	if err := os.WriteFile(filepath.Join(dir, store.ConfigFile), []byte(`{"version":1,"network":{"lan":true,"lan_addr":"0.0.0.0:7787","tailscale":"mac.tail1.ts.net"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if !lanInConfig(dir) {
		t.Error("a config with network.lan on is not reported")
	}
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Config().Network.Tailscale; got != "mac.tail1.ts.net" {
		t.Errorf("config with network.lan did not load: tailscale = %q", got)
	}
	for _, addr := range []string{"0.0.0.0:7787", "[::]:7787", "0:7787", "192.168.1.5:7787", "mac.local:7787", "[::ffff:0.0.0.0]:7787"} {
		if err := cmdDaemon([]string{"--store", t.TempDir(), "--http", addr}); err == nil || !strings.Contains(err.Error(), "no listener on the local network") {
			t.Errorf("--http %s: %v, want refused", addr, err)
		}
	}
}

// A host started from a terminal takes the login shell's PATH, as the app's host does (Ribo #61): a shell whose profile adds a
// folder gives that folder; a shell that fails or prints nothing leaves PATH as it was ("").
func TestLoginShellPath(t *testing.T) {
	dir := t.TempDir()
	shell := filepath.Join(dir, "sh")
	// Stands in for zsh -l -i -c CMD: a profile's greeting and PATH, the command, then a .zlogout's goodbye.
	os.WriteFile(shell, []byte("#!/bin/sh\necho 'welcome'\nPATH=/opt/agents/bin:/usr/bin\neval \"$4\"\necho goodbye\n"), 0o755)
	if got := loginShellPath(shell); got != "/opt/agents/bin:/usr/bin" {
		t.Fatalf("login PATH %q", got)
	}
	bad := filepath.Join(dir, "bad")
	os.WriteFile(bad, []byte("#!/bin/sh\nexit 1\n"), 0o755)
	if got := loginShellPath(bad); got != "" {
		t.Fatalf("a failing shell gave %q", got)
	}
	// A startup file leaves a child holding the output pipe: the PATH still comes, without waiting for it.
	held := filepath.Join(dir, "held")
	os.WriteFile(held, []byte("#!/bin/sh\nsleep 30 &\nPATH=/held/bin\neval \"$4\"\n"), 0o755)
	start := time.Now()
	if got := loginShellPath(held); got != "/held/bin" || time.Since(start) > 10*time.Second {
		t.Fatalf("a held pipe gave %q after %v", got, time.Since(start))
	}
	// A shell that never answers gives up at the timeout, leaving PATH as it was.
	defer func(d time.Duration) { loginShellTimeout = d }(loginShellTimeout)
	loginShellTimeout = time.Second
	stuck := filepath.Join(dir, "stuck")
	os.WriteFile(stuck, []byte("#!/bin/sh\nsleep 30 &\nwait\n"), 0o755)
	start = time.Now()
	if got := loginShellPath(stuck); got != "" || time.Since(start) > 10*time.Second {
		t.Fatalf("a stuck shell gave %q after %v", got, time.Since(start))
	}
	quiet := filepath.Join(dir, "quiet")
	os.WriteFile(quiet, []byte("#!/bin/sh\necho hello\n"), 0o755)
	if got := loginShellPath(quiet); got != "" {
		t.Fatalf("a shell without the marker gave %q", got)
	}
}

// The real shells a Linux or Mac account may log in with all give their PATH (bash's "no job
// control" note goes to stderr, which is not read).
func TestLoginShellPathWithRealShells(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // no startup files of the machine's owner
	for _, sh := range []string{"/bin/bash", "/bin/zsh", "/bin/dash", "/bin/sh"} {
		if _, err := os.Stat(sh); err != nil {
			continue
		}
		if got := loginShellPath(sh); got == "" || !strings.Contains(got, "/") {
			t.Errorf("%s: PATH %q", sh, got)
		}
	}
}
