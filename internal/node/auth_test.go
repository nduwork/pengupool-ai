package node

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/nduwork/pengupool-ai/internal/protocol"
	"github.com/nduwork/pengupool-ai/internal/secrets"
	"github.com/nduwork/pengupool-ai/internal/store"
)

// The test binary doubles as the askpass program, as the daemon's executable does.
func TestMain(m *testing.M) {
	if fifo := os.Getenv(AskpassEnv); fifo != "" {
		os.Exit(Askpass(fifo, os.Args[1:]))
	}
	os.Exit(m.Run())
}

const testPassword = `p"a ss\wörd`

// fakePenguPool answers version and the claim; ls succeeds once daemon has run, so every probe
// goes through starting the daemon.
const fakePenguPool = "#!/bin/sh\ncase \"$1\" in version) echo 'pengupool test (protocol v1)';; bridge) [ \"$2\" = --claim ] || exit 1;; ls) [ -f \"$HOME/.daemon\" ];; daemon) touch \"$HOME/.daemon\";; web) cat \"$HOME/.webaddr\";; workspace) printf '200\\n{\"route\":\"%s\",\"cwd\":\"%s\",\"q\":\"%s\"}' \"$2\" \"$4\" \"$5\";; *) echo \"pengupool: unknown command \\\"$1\\\"\" >&2; exit 2;; esac\n"

// sshHost runs an SSH server that takes testPassword or a key in its home's authorized_keys, and
// runs commands with sh in that home, where a fake pengupool-ai answers version and the claim. The
// real ssh client reaches it as "testhost" through a wrapper that adds a private ssh config, so
// the user's own config and known_hosts are never read or written.
func sshHost(t *testing.T) (home string) {
	return sshHostWith(t, true)
}

func sshHostWith(t *testing.T, installed bool) (home string) {
	t.Helper()
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh client")
	}
	dir := t.TempDir()
	home = filepath.Join(dir, "home")
	bin := filepath.Join(dir, "bin")
	for _, d := range []string{home, bin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, body string) {
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// The fake host shares this machine's /Applications: look for the app under dir instead.
	orig := locateScript
	locateScript = strings.ReplaceAll(orig, `"/Applications/`, `"`+dir+`/Applications/`)
	t.Cleanup(func() { locateScript = orig })
	// Installed where make install puts it, which a non-login shell's PATH does not include.
	if installed {
		if err := os.MkdirAll(filepath.Join(home, ".local", "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		write(filepath.Join(home, ".local", "bin", "pengupool-ai"), fakePenguPool)
	}

	_, hostKey, _ := ed25519.GenerateKey(rand.Reader)
	signer, err := ssh.NewSignerFromKey(hostKey)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(_ ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
			if string(pw) == testPassword {
				return nil, nil
			}
			return nil, errors.New("wrong password")
		},
		PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			b, _ := os.ReadFile(filepath.Join(home, ".ssh", "authorized_keys"))
			for len(b) > 0 {
				k, _, _, rest, err := ssh.ParseAuthorizedKey(b)
				if err != nil {
					break
				}
				if bytes.Equal(k.Marshal(), key.Marshal()) {
					return nil, nil
				}
				b = rest
			}
			return nil, errors.New("unknown key")
		},
	}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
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
			go serveSSH(c, cfg, home, bin)
		}
	}()

	port := ln.Addr().(*net.TCPAddr).Port
	conf := filepath.Join(dir, "ssh_config")
	write(conf, fmt.Sprintf("Host testhost\n  HostName 127.0.0.1\n  Port %d\n  User tester\n  UserKnownHostsFile %s\n  GlobalKnownHostsFile /dev/null\n  IdentityAgent none\n  IdentitiesOnly yes\n", port, filepath.Join(dir, "known_hosts")))
	real, _ := exec.LookPath("ssh")
	wrap := filepath.Join(dir, "client")
	if err := os.MkdirAll(wrap, 0o755); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(wrap, "ssh"), fmt.Sprintf("#!/bin/sh\nexec %s -F %s \"$@\"\n", real, conf))
	t.Setenv("PATH", wrap+string(os.PathListSeparator)+os.Getenv("PATH"))
	return home
}

func serveSSH(c net.Conn, cfg *ssh.ServerConfig, home, bin string) {
	_, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		if nc.ChannelType() == "direct-tcpip" {
			go forwardTCP(nc)
			continue
		}
		if nc.ChannelType() != "session" {
			_ = nc.Reject(ssh.UnknownChannelType, "session only")
			continue
		}
		ch, in, err := nc.Accept()
		if err != nil {
			continue
		}
		go func() {
			defer ch.Close()
			for req := range in {
				if req.Type != "exec" {
					_ = req.Reply(false, nil)
					continue
				}
				var p struct{ Command string }
				_ = ssh.Unmarshal(req.Payload, &p)
				_ = req.Reply(true, nil)
				cmd := exec.Command("sh", "-c", p.Command)
				cmd.Dir = home
				cmd.Env = []string{"HOME=" + home, "PATH=" + bin + ":/usr/bin:/bin"}
				cmd.Stdin, cmd.Stdout, cmd.Stderr = ch, ch, ch.Stderr()
				code := 0
				if err := cmd.Run(); err != nil {
					code = 1
					var ee *exec.ExitError
					if errors.As(err, &ee) {
						code = ee.ExitCode()
					}
				}
				_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{uint32(code)}))
				return
			}
		}()
	}
}

// forwardTCP serves a client's -L forward: dial the target and pipe both ways.
func forwardTCP(nc ssh.NewChannel) {
	var p struct {
		Host     string
		Port     uint32
		OrigHost string
		OrigPort uint32
	}
	if ssh.Unmarshal(nc.ExtraData(), &p) != nil {
		_ = nc.Reject(ssh.ConnectionFailed, "bad request")
		return
	}
	c, err := net.Dial("tcp", net.JoinHostPort(p.Host, fmt.Sprint(p.Port)))
	if err != nil {
		_ = nc.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	ch, reqs, err := nc.Accept()
	if err != nil {
		c.Close()
		return
	}
	go ssh.DiscardRequests(reqs)
	go func() { _, _ = io.Copy(ch, c); ch.Close() }()
	_, _ = io.Copy(c, ch)
	c.Close()
}

func testManager(t *testing.T, ctx context.Context) *Manager {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// A short store path, so the master socket stays under the Unix socket limit.
	dir, err := os.MkdirTemp("", "ppn")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	m := New(st, exe, func(string, ...any) {})
	t.Cleanup(func() {
		for _, n := range st.State().Nodes {
			if n.Kind == "ssh" {
				m.closeMaster(n)
			}
		}
	})
	return m
}

func TestPasswordLoginAndKeySetup(t *testing.T) {
	home := sshHost(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := testManager(t, ctx)

	if _, err := m.Add(ctx, protocol.NodeAdd{Address: "testhost", Auth: "password", Password: "nope", TrustHostKey: true}); err == nil {
		t.Fatal("a wrong password added the host")
	}
	if len(m.st.State().Nodes) != 1 {
		t.Fatal("a failed add left a node behind")
	}

	v, err := m.Add(ctx, protocol.NodeAdd{Name: "box", Address: "testhost", Auth: "password", Password: testPassword, TrustHostKey: true})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	if v.Status != "up" || v.Auth != "password" || v.SavedPassword {
		t.Fatalf("add view = %+v", v)
	}
	n, _ := m.node(v.ID)
	if n.Command != filepath.Join(home, ".local", "bin", "pengupool-ai") {
		t.Fatalf("remote command = %q", n.Command)
	}
	if !m.masterUp(ctx, n) {
		t.Fatal("no master connection after a password login")
	}

	// A fresh daemon with the master gone and nothing saved is locked, not retrying.
	m.closeMaster(n)
	m2 := New(m.st, m.exe, func(string, ...any) {})
	if got := m2.Check(ctx, v.ID); got.Status != "locked" {
		t.Fatalf("after restart without a password: %+v", got)
	}
	if _, err := m2.Unlock(ctx, v.ID, "nope", false); err == nil {
		t.Fatal("unlock took a wrong password")
	}
	if got, err := m2.Unlock(ctx, v.ID, testPassword, false); err != nil || got.Status != "up" {
		t.Fatalf("unlock: %+v %v", got, err)
	}

	steps, err := m2.KeySetup(ctx, v.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range steps {
		if !s.OK {
			t.Fatalf("key setup step %s failed: %s", s.Name, s.Detail)
		}
	}
	if len(steps) != 4 {
		t.Fatalf("steps = %+v", steps)
	}
	b, _ := os.ReadFile(filepath.Join(home, ".ssh", "authorized_keys"))
	if !strings.Contains(string(b), "pengupool@") {
		t.Fatalf("authorized_keys = %q", b)
	}
	n, _ = m2.node(v.ID)
	if n.Auth != "" || n.IdentityFile != m2.ownKey() || n.SavedPassword {
		t.Fatalf("node after key setup = %+v", n)
	}
	if got := m2.Check(ctx, v.ID); got.Status != "up" || got.Auth != "key" {
		t.Fatalf("key login: %+v", got)
	}
	// Running it again finds the key already installed.
	steps, _ = m2.KeySetup(ctx, v.ID, "")
	if len(steps) < 2 || !strings.Contains(steps[1].Detail, "already") {
		t.Fatalf("second key setup = %+v", steps)
	}
}

func TestAskpassRefusesOtherPrompts(t *testing.T) {
	if Askpass("/nonexistent", []string{"Are you sure you want to continue connecting (yes/no)?"}) == 0 {
		t.Fatal("answered a host key question")
	}
}

func TestServePasswordOnce(t *testing.T) {
	fifo, done, err := servePassword(t.TempDir(), testPassword)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	f, err := os.Open(fifo)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(f)
	f.Close()
	if string(b) != testPassword {
		t.Fatalf("read %q", b)
	}
}

// A saved password is the secret ssh/<node id>, a 0600 file, on every OS (Linux included): a fresh
// daemon logs in with it, the file holds the raw password (no hex), and forgetting it removes it.
func TestASavedPasswordIsAPrivateFile(t *testing.T) {
	sshHost(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := testManager(t, ctx)
	v, err := m.Add(ctx, protocol.NodeAdd{Name: "box", Address: "testhost", Auth: "password", Password: testPassword, Save: true, TrustHostKey: true})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	if !v.SavedPassword {
		t.Fatalf("view = %+v", v)
	}
	file := filepath.Join(secrets.Dir(m.st.Dir()), secrets.KindSSH, v.ID)
	fi, err := os.Stat(file)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("%s: %v %v", file, fi, err)
	}
	if b, _ := os.ReadFile(file); string(b) != testPassword {
		t.Fatal("the saved file does not hold the password as typed")
	}
	n, _ := m.node(v.ID)
	m.closeMaster(n)
	m2 := New(m.st, m.exe, func(string, ...any) {})
	if got := m2.Check(ctx, v.ID); got.Status != "up" {
		t.Fatalf("a fresh daemon with the saved password: %+v", got)
	}
	if err := m2.ForgetPassword(v.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("the forgotten password's file is still there: %v", err)
	}
}

// The askpass answers only a password prompt: a host key question or a one-time code stops ssh.
func TestAskpassRefusesAnythingButAPassword(t *testing.T) {
	if Askpass("/nonexistent", []string{"Are you sure you want to continue connecting (yes/no)?"}) == 0 {
		t.Fatal("answered a host key question")
	}
	if Askpass("/nonexistent", []string{"Verification code:"}) == 0 {
		t.Fatal("answered a one-time code")
	}
}

// remoteHost serves the host's HTTP side for Connect: healthz says owner only to tok. It returns
// the signed-in link that host's serve would print.
func remoteHost(t *testing.T, tok string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/healthz" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `{"owner":%v}`, r.Header.Get("X-PenguPool-Token") == tok)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/#token=" + tok
}

// Connect signs in with the link the owner pasted, kept in memory only, and never installs, starts
// or restarts PenguPool on the host nor asks it for a token.
func TestConnectSignsInWithThePastedLink(t *testing.T) {
	needLsof(t)
	home := sshHost(t)
	const tok = "canary-node-token-5f1e"
	link := remoteHost(t, tok)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := testManager(t, ctx)
	m.Version = "pengupool test (protocol v1)"
	v, err := m.Add(ctx, protocol.NodeAdd{Address: "testhost", Auth: "password", Password: testPassword, TrustHostKey: true})
	if err != nil || v.Status != "up" {
		t.Fatalf("add: %+v %v", v, err)
	}
	if _, err := m.Connect(ctx, v.ID); protocol.CodeOf(err) != protocol.CodeUnauthorized || !strings.Contains(err.Error(), "paste the signed-in link again") {
		t.Fatalf("connect before a sign-in: %v", err)
	}
	for _, bad := range []string{"http://127.0.0.1:7787/", "http://127.0.0.1/#token=x", "https://127.0.0.1:7787/#token=", "not a link"} {
		if err := m.SignIn(v.ID, bad); protocol.CodeOf(err) != protocol.CodeInvalidArgument {
			t.Fatalf("sign-in with %q: %v", bad, err)
		}
	}
	if err := m.SignIn(v.ID, "  "+link+"\n"); err != nil {
		t.Fatal(err)
	}
	if got := m.Status(); len(got) != 2 || !got[1].SignedIn {
		t.Fatalf("status = %+v", got)
	}
	c, err := m.Connect(ctx, v.ID)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if c.Token != tok || !strings.HasPrefix(c.URL, "http://127.0.0.1:") {
		t.Fatalf("connection = %+v", c)
	}
	if _, err := os.Stat(filepath.Join(home, ".daemon")); err == nil {
		t.Fatal("connect started a daemon on the host")
	}
	if c2, err := m.Connect(ctx, v.ID); err != nil || c2.URL != c.URL {
		t.Fatalf("reconnect = %+v %v", c2, err)
	}
	// The token is never written to disk: not in this daemon's store, nor anywhere on the host.
	for _, root := range []string{m.st.Dir(), home} {
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if b, _ := os.ReadFile(path); bytes.Contains(b, []byte(tok)) {
				t.Errorf("%s holds the token", path)
			}
			return nil
		})
	}
	// The host was restarted with a new token: the held one is dropped, and the owner pastes again.
	if err := m.SignIn(v.ID, strings.Replace(link, tok, "old-token", 1)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Connect(ctx, v.ID); protocol.CodeOf(err) != protocol.CodeUnauthorized {
		t.Fatalf("connect with a stale token: %v", err)
	}
	if got := m.Status(); got[1].SignedIn {
		t.Fatal("a refused token is still held")
	}
}

// A host without PenguPool is refused with how to set it up; nothing is copied there.
func TestConnectNeverInstalls(t *testing.T) {
	home := sshHostWith(t, false)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := testManager(t, ctx)
	v, err := m.Add(ctx, protocol.NodeAdd{Address: "testhost", Auth: "password", Password: testPassword, TrustHostKey: true})
	if err != nil || v.Status != "not_installed" {
		t.Fatalf("add without PenguPool: %+v %v", v, err)
	}
	if _, err := m.Connect(ctx, v.ID); protocol.CodeOf(err) != protocol.CodeUnavailable || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("connect: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".local", "bin", "pengupool-ai")); err == nil {
		t.Fatal("connect installed PenguPool")
	}
}

// An older app never downgrades a host that runs a newer release; it is told to update itself.
func TestOlderAppNeverDowngradesHost(t *testing.T) {
	for _, c := range []struct {
		host, app string
		outdated  bool
		status    string
	}{
		{"pengupool 0.3.0+5a6ed69 (protocol v1)", "pengupool 0.6.1+e623aa6 (protocol v1)", true, "up"},
		{"pengupool 0.6.1+e623aa6 (protocol v1)", "pengupool 0.3.0+5a6ed69 (protocol v1)", false, "newer"},
		{"pengupool 0.6.1+aaaaaaa (protocol v1)", "pengupool 0.6.1+bbbbbbb (protocol v1)", false, "up"},
		{"pengupool test (protocol v1)", "pengupool newer (protocol v1)", true, "up"},
	} {
		outdated, newer := versusApp(c.host, c.app)
		status := "up"
		if newer {
			status = "newer"
		}
		if outdated != c.outdated || status != c.status {
			t.Errorf("host %q, app %q: outdated %v status %s", c.host, c.app, outdated, status)
		}
	}
}

// The app's executable sits in a folder with a space; ssh joins its arguments into one remote
// command, so the path must reach the remote shell quoted.
func TestAppPathWithSpace(t *testing.T) {
	home := sshHostWith(t, false)
	app := filepath.Join(filepath.Dir(home), "Applications", "PenguPool AI.app", "Contents", "Resources", "bin")
	if err := os.MkdirAll(app, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, "pengupool"), []byte(fakePenguPool), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := testManager(t, ctx)
	v, err := m.Add(ctx, protocol.NodeAdd{Address: "testhost", Auth: "password", Password: testPassword, TrustHostKey: true})
	if err != nil || v.Status != "up" {
		t.Fatalf("app in a folder with a space: %+v %v", v, err)
	}
}

// ssh gets only what it needs of the host's environment: never a decision key held in a variable.
func TestSSHGetsOnlyWhatItNeeds(t *testing.T) {
	got := sshEnv([]string{"PATH=/usr/bin", "HOME=/h", "SSH_AUTH_SOCK=/s", "LC_ALL=C", "OPENAI_API_KEY=sk-canary", "PENGUPOOL_TOKEN=t"})
	if want := []string{"PATH=/usr/bin", "HOME=/h", "SSH_AUTH_SOCK=/s", "LC_ALL=C"}; !slices.Equal(got, want) {
		t.Fatalf("ssh env %q, want %q", got, want)
	}
}

// The forward's port is predictable: a port another process holds is never taken for this host's ssh
// connection, so the token is not sent there.
func TestListenerIsRefusesAnotherProcess(t *testing.T) {
	needLsof(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	ctx := context.Background()
	if err := listenerIs(ctx, port, fmt.Sprint(os.Getpid())); err != nil {
		t.Fatalf("our own listener: %v", err)
	}
	if err := listenerIs(ctx, port, fmt.Sprint(os.Getpid()+1)); err == nil || !strings.Contains(err.Error(), "held by another process") {
		t.Fatalf("another process's listener: %v", err)
	}
}

// The forward check runs before every health attempt: once it fails, nothing more is sent, even mid-retry.
func TestHealthyChecksTheForwardBeforeEachAttempt(t *testing.T) {
	var got int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got++
		http.Error(w, "starting", http.StatusServiceUnavailable) // not up yet: healthy retries
	}))
	defer srv.Close()
	checks := 0
	err := healthy(context.Background(), protocol.HostConnection{URL: srv.URL, Token: "t"}, func() error {
		checks++
		if checks == 3 {
			return errors.New("port held by another process")
		}
		return nil
	})
	if !errors.Is(err, errNotOurForward) || checks != 3 || got != 2 {
		t.Fatalf("err %v, checks %d, requests %d: want the third check to stop it after 2 requests", err, checks, got)
	}
}

// needLsof skips a test that checks the forward with lsof where none is installed (a bare container);
// macOS and the CI runners have it.
func needLsof(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("lsof"); err != nil {
		if _, err := os.Stat("/usr/sbin/lsof"); err != nil {
			t.Skip("no lsof here")
		}
	}
}
