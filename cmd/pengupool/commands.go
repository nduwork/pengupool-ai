package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/nduwork/pengupool-ai/internal/decision"
	"github.com/nduwork/pengupool-ai/internal/gateway"
	"github.com/nduwork/pengupool-ai/internal/harness"
	"github.com/nduwork/pengupool-ai/internal/hub"
	"github.com/nduwork/pengupool-ai/internal/node"
	"github.com/nduwork/pengupool-ai/internal/pool"
	"github.com/nduwork/pengupool-ai/internal/protocol"
	"github.com/nduwork/pengupool-ai/internal/session"
	"github.com/nduwork/pengupool-ai/internal/store"
	"github.com/nduwork/pengupool-ai/internal/term"
	"github.com/nduwork/pengupool-ai/internal/webapp"
)

func logf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "pengupool: "+format+"\n", args...)
}

// hostVersionFile, under the store directory, is the version line the running daemon wrote at
// startup. The desktop app compares it with its bundled host and restarts one that is not its
// own build.
const hostVersionFile = "run/host.version"

// writeHostVersion records the running host's build for the desktop app. It writes a temp file and
// renames it into place, so a reader sees the old line or the new one, never an empty file: the app
// would take an empty one for another build and restart a current host.
func writeHostVersion(dir, line string) error {
	run := filepath.Join(dir, "run")
	if err := os.MkdirAll(run, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(run, ".host.version-*") // mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // after the rename, nothing is left to remove
	_, err = f.WriteString(line + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, hostVersionFile))
}

// runningIDs are the sessions the record says are running.
func runningIDs(st *store.Store) []string {
	var ids []string
	for _, s := range st.State().Sessions {
		if s.State == "running" {
			ids = append(ids, s.ID)
		}
	}
	return ids
}

// hubSessions adapts *hub.Hub to the gateway's session interface. The adapter lives here, in the
// one package that is allowed to know about both, which keeps the two packages independent.
type hubSessions struct {
	h *hub.Hub
}

func (a hubSessions) Dial(ctx context.Context, id string) (net.Conn, error) {
	return a.h.Dial(ctx, id)
}

func (a hubSessions) Create(ctx context.Context, req gateway.CreateRequest) (protocol.SessionView, error) {
	s, err := a.h.Spawn(ctx, hub.SpawnSpec{
		Name:    req.Name,
		Cwd:     req.Cwd,
		Harness: req.Harness,
		Command: req.Command,
		Cols:    req.Cols,
		Rows:    req.Rows,
	})
	if err != nil {
		return protocol.SessionView{}, err
	}
	return s.View(), nil
}

func (a hubSessions) Kill(ctx context.Context, id string) error {
	return a.h.Kill(ctx, id)
}

func readConfig(dir string) (store.Config, error) {
	var c store.Config
	b, err := os.ReadFile(filepath.Join(dir, store.ConfigFile))
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal(b, &c)
}

// cmdDaemon runs the host: state ownership, worker supervision and the browser app.
var loginShellTimeout = 20 * time.Second // a test shortens it

// loginShellPath is the PATH the owner's login shell sets up (-l -i, as the app reads it), or "" when
// the shell can't say within loginShellTimeout.
func loginShellPath(shell string) string {
	shell = harness.LoginShell(shell)
	ctx, cancel := context.WithTimeout(context.Background(), loginShellTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, shell, "-l", "-i", "-c", `printf "__PATH__%s__END__" "$PATH"`)
	cmd.Stdin = nil // no terminal: an interactive shell's startup files must not wait on input
	// A startup file's child that keeps the output pipe open must not hold the host past the timeout.
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.Output()
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) { // a left-over child kept the pipe: what came is used
		return ""
	}
	// Both ends marked: a startup file may print before it, and a logout file (.zlogout) after it. The
	// last start marker, as the app and build-app.sh take it.
	i := strings.LastIndex(string(out), "__PATH__")
	if i < 0 {
		return ""
	}
	if path, _, found := strings.Cut(string(out)[i+len("__PATH__"):], "__END__"); found {
		return path
	}
	return ""
}

func cmdDaemon(args []string) error { return runHost("daemon", args, false) }

// cmdServe is the daemon for a browser with no desktop app (a Linux server): once it listens it
// prints the signed-in link to stdout, the owner's terminal, never to the log. The token is in this
// process's memory only; nothing else can print it later.
func cmdServe(args []string) error { return runHost("serve", args, true) }

func runHost(name string, args []string, printLink bool) error {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	storeFlag := fs.String("store", "", "store directory")
	httpAddr := fs.String("http", "127.0.0.1:7787", "loopback HTTP address for the browser app (\":PORT\" means 127.0.0.1:PORT)")
	tokenFD := 0
	if !printLink {
		fs.IntVar(&tokenFD, "token-fd", 0, "write the owner token once to this inherited file descriptor (the desktop app's pipe)")
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	// The app's pipe must not leak into anything this host starts: close-on-exec at once, before a
	// worker or agent can be spawned, and closed for good once the token is written.
	if tokenFD > 2 {
		// Only the app's pipe or socket: an fd that isn't open may already be the runtime's poller, and a
		// regular file would put the token on disk.
		var st syscall.Stat_t
		if err := syscall.Fstat(tokenFD, &st); err != nil {
			return fmt.Errorf("--token-fd: %d is not open", tokenFD)
		}
		if m := st.Mode & syscall.S_IFMT; m != syscall.S_IFSOCK && m != syscall.S_IFIFO {
			return fmt.Errorf("--token-fd: %d is not a pipe or socket", tokenFD)
		}
		syscall.CloseOnExec(tokenFD)
	} else if tokenFD != 0 {
		return fmt.Errorf("--token-fd: %d is a standard stream", tokenFD)
	}
	addr, err := gateway.LoopbackAddr(*httpAddr) // ":PORT" means 127.0.0.1:PORT
	if err != nil {
		return fmt.Errorf("--http: %w", err)
	}
	dir := storeDir(*storeFlag)
	if lanInConfig(dir) {
		logf("Local network was removed; ignoring network.lan in config.json; use Tailscale Serve")
	}

	// The default port may belong to another store's host (or anything else): fall back to a free
	// loopback port. The bound address is published in run/hub.addr, so clients still find it.
	if !explicitHTTP(fs) {
		if l, err := net.Listen("tcp", addr); err != nil {
			logf("%s is in use; using a free port", addr)
			addr = "127.0.0.1:0"
		} else {
			l.Close()
		}
	}

	st, err := store.Open(dir)
	if err != nil {
		return err
	}
	// One daemon per store: a second one would fight for state.json, the socket and the token.
	lock, err := store.Acquire(dir)
	if err != nil {
		// One host per store: pengupool serve hands out the running one's link instead of a second
		// host. pengupool daemon never prints a link.
		if printLink {
			if running, ok := runningHostAddr(dir, 15*time.Second); ok {
				fmt.Print(serveBanner("PenguPool is already running", running, ""))
				return nil
			}
		}
		return err
	}
	defer lock.Release()
	// A host started from a terminal (not by the app, which passes its login-shell environment and
	// PENGUPOOL_APP) takes the PATH the owner's login shell sets up, so agents resolve as in the app.
	// The env: key variables leave the host's environment first: the login shell (and anything else
	// started without an explicit environment) never inherits a decision key.
	decision.HoldEnv(decision.EnvKeyNames(st.Config().Decision.Providers)...)
	if os.Getenv("PENGUPOOL_APP") == "" {
		if path := loginShellPath(os.Getenv("SHELL")); path != "" {
			os.Setenv("PATH", path)
		}
	}
	// The desktop app restarts a host that is not its own build: after an update installed by
	// hand the old daemon still runs, and the new renderer asks it for requests it does not
	// know. The version line the app compares against lives here, next to the address and the
	// token; a daemon that predates this file reads as another build.
	if err := writeHostVersion(dir, versionLine()); err != nil {
		logf("host version: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var shutDown atomic.Bool // set by the owner's Shut down, which has already stopped every session

	// The sessions running when the host last stopped: any whose worker is gone now (a reboot, a
	// crash) are offered to the owner to restore once the host is up.
	wasRunning := runningIDs(st)

	h, err := hub.New(hub.Options{Store: st, Executable: selfPath(), Logf: logf})
	if err != nil {
		return err
	}
	if err := h.Start(ctx); err != nil {
		return err
	}
	defer h.Close()

	nodes := node.New(st, selfPath(), logf)
	nodes.Version = versionLine()
	pl := pool.New(pool.Options{Store: st, Hub: h, Exe: selfPath(), Logf: logf, Nodes: nodes, Version: Version, RequireOwnerInput: true, Shutdown: func() { shutDown.Store(true); stop() }})
	h.SetWorkerEnv(pl.ChildEnv)
	pl.MigrateAgentModels()
	pl.MarkLost(wasRunning)
	go pl.Run(ctx)
	srv, err := gateway.New(gateway.Options{
		SocketPath:  hubSocket(dir),
		HTTPAddr:    addr,
		Store:       st,
		Sessions:    hubSessions{h: h},
		Static:      staticFS(),
		Logf:        logf,
		RPC:         pl.RPC,
		MuseWait:    pl.MuseWait,
		MuseRefused: pl.NoteMuseRefused,
		OwnerInput:  pl.OwnerInput,
		InSession:   pl.InAgentSession,
		PhoneHosts:  func() []string { return phoneHosts(st.Config().Network.Tailscale) },
		ChildEnv:    pl.ChildEnv,
	})
	if err != nil {
		return err
	}
	pool.HTTPAddr = srv.HTTPAddr
	go pl.HealTailscaleServe(ctx)  // re-serve after a port change; owner's home only
	go pl.WatchTailscaleServe(ctx) // then keep Serve and its name current, every minute

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ctx) }()
	unrecord := make(chan func(), 1) // removes this host's `pengupool server list` entry on the way out
	defer func() {
		select {
		case done := <-unrecord:
			done()
		default:
		}
	}()

	go func() {
		for range 200 {
			if bound := srv.HTTPAddr(); bound != "" {
				if tokenFD > 0 {
					// The token and the address the host bound: the app trusts that address only, never
					// the run directory's address file, which any process of this user can rewrite.
					if err := handOverToken(tokenFD, srv.Token()+" "+bound); err != nil {
						logf("%v", err)
					}
				}
				os.WriteFile(filepath.Join(dir, "run", "hub.addr"), []byte(bound+"\n"), 0o600)
				logf("host listening on %s", bound)
				logf("unix socket %s", srv.SocketPath())
				logf("%s", browserAppLine(bound))
				abs, _ := filepath.Abs(dir)
				if done, err := recordServer(serverInfo{PID: os.Getpid(), Addr: bound, Store: abs, NodeID: st.NodeID(), Epoch: srv.Epoch(), Version: versionLine(), StartedAt: time.Now().UTC()}); err != nil {
					logf("pengupool server list will not show this host: %v", err)
				} else {
					unrecord <- done
				}
				if printLink {
					fmt.Print(serveBanner("PenguPool is running", bound, srv.Token()))
				}
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		logf("warning: HTTP listener did not report a bound address")
		if tokenFD > 0 {
			os.NewFile(uintptr(tokenFD), "token-fd").Close() // the app sees the end: no host to sign in to
		}
	}()

	select {
	case <-ctx.Done():
		if shutDown.Load() {
			logf("shut down by the owner; this host's sessions are stopped")
		} else {
			logf("shutting down; sessions keep running")
		}
		return nil
	case err := <-serveErr:
		return err
	}
}

// phoneHosts are the Host names a phone or remote device may use: the Tailscale Serve name set up
// in Settings.
func phoneHosts(serve string) []string {
	serve = strings.TrimPrefix(strings.TrimPrefix(serve, "https://"), "http://")
	return []string{strings.TrimSuffix(serve, "/")}
}

// lanInConfig reports a config.json that still turns on Local network, a setting since removed.
func lanInConfig(dir string) bool {
	var c struct {
		Network struct {
			LAN bool `json:"lan"`
		} `json:"network"`
	}
	b, err := os.ReadFile(filepath.Join(dir, store.ConfigFile))
	return err == nil && json.Unmarshal(b, &c) == nil && c.Network.LAN
}

// handOverToken writes the owner token (and the bound address) once to the app's inherited socket
// and closes it: the app that started this host is the only one that ever gets it from the daemon.
func handOverToken(fd int, token string) error {
	f := os.NewFile(uintptr(fd), "token-fd")
	_, err := f.WriteString(token + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("--token-fd: %w", err)
	}
	return nil
}

// runningHostAddr waits for the address the store's running host published after it took the lock,
// and answers there.
func runningHostAddr(dir string, wait time.Duration) (string, bool) {
	path := filepath.Join(dir, "run", "hub.addr")
	for deadline := time.Now().Add(wait); ; time.Sleep(100 * time.Millisecond) {
		lock, lerr := os.Stat(filepath.Join(dir, store.LockFile))
		if fi, err := os.Stat(path); lerr == nil && err == nil && !fi.ModTime().Before(lock.ModTime()) {
			if b, err := os.ReadFile(path); err == nil {
				addr := string(trimSpace(b))
				if c, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
					c.Close()
					return addr, true
				}
			}
		}
		if time.Now().After(deadline) {
			return "", false
		}
	}
}

// serveBanner is what pengupool serve prints once it listens: to stdout, never the log. The token
// comes from this process's memory and only goes to a terminal: serve's stdout in a file, a pipe or a
// journal gets the address alone. A serve that finds a host already running has no token to give.
func serveBanner(headline, addr, token string) string {
	tok := ""
	if term.IsTerminal(os.Stdout) { // a tty, not /dev/null or another character device
		tok = token
	}
	host, _ := os.Hostname()
	return bannerText(headline, addr, tok, os.Getenv("SSH_CONNECTION") != "", os.Getenv("USER"), host)
}

// bannerText is the banner itself: the signed-in link, the bare address and the token for the
// sign-in page, and inside an SSH login the port forward that reaches this loopback address from the
// machine the owner sits at.
func bannerText(headline, addr, token string, overSSH bool, user, host string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\n%s.\n\n", headline)
	if token == "" {
		fmt.Fprintf(&b, "    http://%s/\n\nThe sign-in token is shown only in the terminal that started this host. For a new one, stop it (%s server stop %s) and run %s serve in a terminal; tmux keeps it running.\n\n", addr, cli, stopTarget(addr), cli)
		// Nothing more: without a terminal this text may be a log, and the forward line is no use there.
		return b.String()
	}
	fmt.Fprintf(&b, "Open this link in a browser, or paste it in the PenguPool app (Settings → SSH hosts) to open this host from your Mac:\n\n    http://%s/#token=%s\n\n", addr, token)
	b.WriteString("The token in it changes each time this host starts, and is shown only here.\n\n")
	if overSSH {
		_, port, _ := net.SplitHostPort(addr)
		if user == "" {
			user = "you"
		}
		if host == "" {
			host = "this-host"
		}
		fmt.Fprintf(&b, "From your own machine, forward the port first, then open the link there:\n\n    ssh -N -L %s:%s %s@%s\n\n", port, addr, user, host)
	}
	b.WriteString("List running hosts: " + cli + " server list. Stop this one: Ctrl-C, or " + cli + " server stop " + stopTarget(addr) + "\n\n")
	return b.String()
}

// stopTarget is what pengupool server stop takes for this address: the port on the usual
// 127.0.0.1, the full address on another loopback address, which may share the port.
func stopTarget(addr string) string {
	h, p, err := net.SplitHostPort(addr)
	if err != nil || h != "127.0.0.1" {
		return addr
	}
	return p
}

// browserAppLine is the daemon log's line for the browser app: the address only. The owner token
// never goes into a log.
func browserAppLine(addr string) string {
	return "browser app: http://" + addr + "/"
}

// startCommand is the command that starts a host by hand: serve on a server (Linux), daemon on a Mac,
// where the app normally starts it.
func startCommand() string {
	if runtime.GOOS == "darwin" {
		return cli + " daemon"
	}
	return cli + " serve"
}

func trimSpace(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r' || b[len(b)-1] == ' ') {
		b = b[:len(b)-1]
	}
	return b
}

// staticFS is the built browser app rooted at its bundle directory, so the gateway can serve it at
// "/" instead of exposing the embed's dist/ prefix.
func staticFS() fs.FS {
	dist, err := webapp.Dist()
	if err != nil {
		logf("warning: the embedded browser app is missing: %v", err)
		return nil
	}
	return dist
}

// cmdWorker runs one PTY worker. It is started by the hub with the launch spec on fd 3.
func cmdWorker(args []string) error {
	fs := flag.NewFlagSet("worker", flag.ContinueOnError)
	sessionID := fs.String("session-id", "", "session id (the spec on fd 3 wins)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg := session.WorkerConfig{SpecFD: 3, Logf: logf}
	cfg.Spec.SessionID = *sessionID
	return session.RunWorker(ctx, cfg)
}

// cmdNew starts a session and prints its id.
func cmdNew(args []string) error {
	fs := flag.NewFlagSet("new", flag.ContinueOnError)
	storeFlag := fs.String("store", "", "store directory")
	name := fs.String("name", "", "session name (default: <folder>-<harness>)")
	cwd := fs.String("cwd", "", "working directory (default: the current directory)")
	harnessFlag := fs.String("harness", "claude", "agent runtime: claude, grok, omp, pi, codex or copilot")
	sameFolder := fs.Bool("same-folder", false, "start even when another session is working in the folder")
	model := fs.String("model", "", "model (default: the harness default)")
	raw := fs.Bool("raw", false, "tests only: run the command after -- as a plain, non-agent session")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *raw {
		return rawNew(*storeFlag, *name, *cwd, fs.Args())
	}
	// One folder argument is the working directory; anything else is a command, which v2 refuses.
	rest := fs.Args()
	if len(rest) == 1 && *cwd == "" {
		if fi, err := os.Stat(rest[0]); err == nil && fi.IsDir() {
			*cwd, _ = filepath.Abs(rest[0])
			rest = nil
		}
	}
	if len(rest) > 0 {
		return fmt.Errorf("a PenguPool session runs an agent (--harness claude|grok|omp|pi|codex|copilot), not a command")
	}
	if *cwd == "" {
		wd, err := os.Getwd()
		if err != nil {
			return err
		}
		*cwd = wd
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	res, err := rpc(ctx, storeDir(*storeFlag), "session.launch", map[string]any{
		"name": *name, "harness": *harnessFlag, "model": *model,
		"source": map[string]string{"kind": "local", "path": *cwd}, "same_folder": *sameFolder,
	})
	var busy *rpcError
	if errors.As(err, &busy) && busy.code == protocol.CodeWorkspaceBusy {
		return fmt.Errorf("%w; --same-folder starts it anyway", err)
	}
	if err != nil {
		return err
	}
	var s protocol.SessionView
	if err := json.Unmarshal(res, &s); err != nil {
		return err
	}
	fmt.Printf("%s\t%s\t%s\n", s.ID, s.Name, s.Cwd)
	return nil
}

// rawNew starts a plain command through session.create; the smoke test needs a deterministic
// process. The app never offers it: PenguPool sessions are agents.
func rawNew(store, name, cwd string, command []string) error {
	if len(command) == 0 {
		return fmt.Errorf("--raw needs a command after --")
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := dialDaemon(ctx, storeDir(store), protocol.KindCLI, "pengupool new")
	if err != nil {
		return err
	}
	defer conn.Close()
	reply, err := replied(conn.Call(ctx, &protocol.Message{Type: protocol.TypeSessionCreate, Name: name, Cwd: cwd, Command: command, Cols: 80, Rows: 24}))
	if err != nil {
		return err
	}
	if len(reply.Sessions) != 1 {
		return errors.New("the host started no session")
	}
	s := reply.Sessions[0]
	fmt.Printf("%s\t%s\t%s\n", s.ID, s.Name, s.Cwd)
	return nil
}

// cmdList prints the sessions the host knows, newest last.
func cmdList(args []string) error {
	fs := flag.NewFlagSet("ls", flag.ContinueOnError)
	storeFlag := fs.String("store", "", "store directory")
	asJSON := fs.Bool("json", false, "print the protocol session records")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := dialDaemon(ctx, storeDir(*storeFlag), protocol.KindCLI, "pengupool ls")
	if err != nil {
		return err
	}
	defer c.Close()
	all, err := listSessions(ctx, c)
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(all)
	}
	if len(all) == 0 {
		fmt.Println("no sessions")
		return nil
	}
	fmt.Printf("%-8s %-12s %-10s %-9s %5s %7s  %s\n", "ID", "NAME", "STATE", "ACTIVITY", "PID", "SIZE", "CWD")
	for _, s := range all {
		fmt.Println(describe(s))
	}
	return nil
}

// cmdKill stops a session and its worker.
func cmdKill(args []string) error {
	fs := flag.NewFlagSet("kill", flag.ContinueOnError)
	storeFlag := fs.String("store", "", "store directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	target := fs.Arg(0)
	if target == "" {
		return errors.New("usage: pengupool kill <session>")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	c, err := dialDaemon(ctx, storeDir(*storeFlag), protocol.KindCLI, "pengupool kill")
	if err != nil {
		return err
	}
	defer c.Close()
	s, err := resolveSession(ctx, c, target)
	if err != nil {
		return err
	}
	if _, err := replied(c.Call(ctx, &protocol.Message{Type: protocol.TypeSessionKill, SessionID: s.ID})); err != nil {
		return err
	}
	fmt.Printf("stopped %s (%s)\n", shortID(s.ID), s.Name)
	return nil
}

// cmdWeb prints the browser app's address of the running host. Never the token: only the app or
// terminal that started the host has it.
func cmdWeb(args []string) error {
	fs := flag.NewFlagSet("web", flag.ContinueOnError)
	storeFlag := fs.String("store", "", "store directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	dir := storeDir(*storeFlag)
	addr, err := os.ReadFile(filepath.Join(dir, "run", "hub.addr"))
	if err != nil {
		return fmt.Errorf("the host has not published an address (%v); start it with: %s", err, startCommand())
	}
	fmt.Println("http://" + string(trimSpace(addr)) + "/")
	return nil
}

// explicitHTTP reports whether --http was given on the command line.
func explicitHTTP(fs *flag.FlagSet) bool {
	set := false
	fs.Visit(func(f *flag.Flag) { set = set || f.Name == "http" })
	return set
}
