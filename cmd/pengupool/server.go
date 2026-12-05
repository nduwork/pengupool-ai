package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"
)

// serverInfo is what a running host records about itself so `pengupool server list` and `stop` find it,
// whichever store it runs on. It never holds a token: `pengupool web` reads that from the store.
type serverInfo struct {
	PID       int       `json:"pid"`
	Addr      string    `json:"addr"`
	Store     string    `json:"store"`
	NodeID    string    `json:"node_id"`
	Epoch     string    `json:"epoch"` // new on each host start: a record from an earlier start never matches
	Version   string    `json:"version"`
	StartedAt time.Time `json:"started_at"`
}

// cli is the name the owner ran this command by, for the commands a message suggests: pengupool-ai
// through the installed link (Linux, ~/.local/bin), else pengupool.
var cli = func() string {
	if filepath.Base(os.Args[0]) == "pengupool-ai" {
		return "pengupool-ai"
	}
	return "pengupool"
}()

// serversDir holds one <pid>.json per running host, in the owner's own ~/.pengupool-ai (or
// $PENGUPOOL_HOME) whatever store the
// host runs on, so one list covers every store.
func serversDir() string {
	if h := os.Getenv("PENGUPOOL_HOME"); h != "" {
		return filepath.Join(h, "run", "servers")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(os.TempDir(), "pengupool-servers")
	}
	return filepath.Join(home, ".pengupool-ai", "run", "servers")
}

// recordServer writes this host's entry and returns the function that removes it on a clean stop.
func recordServer(info serverInfo) (func(), error) {
	dir := serversDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return func() {}, err
	}
	b, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return func() {}, err
	}
	// Written beside and renamed into place, so a list never reads a half-written record.
	path := filepath.Join(dir, strconv.Itoa(info.PID)+".json")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return func() {}, err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return func() {}, err
	}
	return func() { os.Remove(path) }, nil
}

// hostState is what a record's host is now.
type hostState int

const (
	hostGone         hostState = iota // its pid is dead, or its address answers as another host or another start
	hostRunning                       // its address answers with the record's node id and epoch
	hostNotAnswering                  // its pid is alive but its address didn't answer (busy, paused): kept, not stopped
)

// listed is a record with what its host is now.
type listed struct {
	serverInfo
	Answering bool `json:"answering"`
}

// liveServers reads the records and removes those whose host is gone: its pid is dead, or its address
// answers as another host or another start of it (a crash left the record, the pid was reused). A
// host that is alive but didn't answer this time is kept, marked not answering.
func liveServers(dir string, check func(serverInfo) hostState) []listed {
	entries, _ := os.ReadDir(dir)
	var out []listed
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		var s serverInfo
		b, err := os.ReadFile(path)
		if err != nil || json.Unmarshal(b, &s) != nil {
			os.Remove(path) // records are renamed into place whole: this one is broken
			continue
		}
		switch check(s) {
		case hostGone:
			os.Remove(path)
		case hostRunning:
			out = append(out, listed{s, true})
		case hostNotAnswering:
			out = append(out, listed{s, false})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.Before(out[j].StartedAt) })
	return out
}

// checkHost asks the record's address for its health: the same node id and epoch is this host.
func checkHost(s serverInfo) hostState {
	if syscall.Kill(s.PID, 0) != nil {
		return hostGone
	}
	c := http.Client{Timeout: 2 * time.Second}
	res, err := c.Get("http://" + s.Addr + "/api/healthz")
	if err != nil {
		return hostNotAnswering
	}
	defer res.Body.Close()
	var h struct {
		NodeID string `json:"node_id"`
		Epoch  string `json:"epoch"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 1<<16)).Decode(&h) != nil {
		return hostNotAnswering
	}
	if h.NodeID != s.NodeID || h.Epoch != s.Epoch {
		return hostGone
	}
	return hostRunning
}

func cmdServer(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: pengupool server list [--json] | pengupool server stop PORT|ADDRESS|--store DIR")
	}
	switch args[0] {
	case "list", "ls":
		return serverList(args[1:], os.Stdout)
	case "stop":
		return serverStop(args[1:], os.Stdout)
	}
	return fmt.Errorf("pengupool server: unknown command %q (list, stop)", args[0])
}

func serverList(args []string, w io.Writer) error {
	fs := flag.NewFlagSet("server list", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	servers := liveServers(serversDir(), checkHost)
	if *asJSON {
		if servers == nil {
			servers = []listed{}
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(servers)
	}
	if len(servers) == 0 {
		fmt.Fprintln(w, "No PenguPool host is running. Start one with: "+cli+" serve")
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ADDRESS\tPID\tSTORE\tVERSION\tUP\tSTATE")
	for _, s := range servers {
		state := "running"
		if !s.Answering {
			state = "not answering"
		}
		fmt.Fprintf(tw, "http://%s/\t%d\t%s\t%s\t%s\t%s\n", s.Addr, s.PID, s.Store, strings.TrimPrefix(s.Version, "pengupool "), time.Since(s.StartedAt).Round(time.Second), state)
	}
	tw.Flush()
	fmt.Fprintln(w, "\nA signed-in link: "+cli+" web [--store DIR]")
	return nil
}

func serverStop(args []string, w io.Writer) error {
	fs := flag.NewFlagSet("server stop", flag.ContinueOnError)
	storeFlag := fs.String("store", "", "the store whose host to stop")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if os.Getenv("PENGUPOOL_SESSION_ID") != "" {
		return errors.New("pengupool server stop stops the owner's host: the owner runs it, not an agent session")
	}
	target := fs.Arg(0)
	if (target == "") == (*storeFlag == "") {
		return errors.New("usage: pengupool server stop PORT|ADDRESS, or pengupool server stop --store DIR")
	}
	s, err := pickServer(liveServers(serversDir(), checkHost), target, *storeFlag)
	if err != nil {
		return err
	}
	if err := syscall.Kill(s.PID, syscall.SIGTERM); err != nil {
		return fmt.Errorf("stop the host (pid %d): %w", s.PID, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for syscall.Kill(s.PID, 0) == nil {
		select {
		case <-ctx.Done():
			return fmt.Errorf("the host (pid %d) did not stop within 10 s", s.PID)
		case <-time.After(100 * time.Millisecond):
		}
	}
	fmt.Fprintf(w, "Stopped the host on http://%s/ (store %s); its sessions keep running.\n", s.Addr, s.Store)
	return nil
}

// pickServer finds the one running host on a port (or a full address, when two loopback addresses
// share the port), or on a store (paths made absolute and links resolved). A host that isn't
// answering is never picked: its record can't prove the pid is still that host.
func pickServer(servers []listed, target, store string) (serverInfo, error) {
	same := func(a, b string) bool {
		resolve := func(p string) string {
			if abs, err := filepath.Abs(p); err == nil {
				p = abs
			}
			if r, err := filepath.EvalSymlinks(p); err == nil {
				return r
			}
			return filepath.Clean(p)
		}
		return resolve(a) == resolve(b)
	}
	var found []listed
	for _, s := range servers {
		match := false
		switch {
		case store != "":
			match = same(s.Store, store)
		case strings.Contains(target, ":"):
			match = s.Addr == target
		default:
			_, p, err := net.SplitHostPort(s.Addr)
			match = err == nil && p == target
		}
		if match {
			found = append(found, s)
		}
	}
	what := "on port " + target
	if store != "" {
		what = "on " + store
	} else if strings.Contains(target, ":") {
		what = "at " + target
	}
	switch {
	case len(found) == 0:
		return serverInfo{}, fmt.Errorf("no PenguPool host is running %s (%s server list shows the ones that are)", what, cli)
	case len(found) > 1:
		addrs := make([]string, len(found))
		for i, s := range found {
			addrs[i] = s.Addr
		}
		return serverInfo{}, fmt.Errorf("more than one host is running %s (%s): give the full address", what, strings.Join(addrs, ", "))
	case !found[0].Answering:
		return serverInfo{}, fmt.Errorf("the host %s (pid %d) isn't answering, so it can't be confirmed as that host; try again, or stop pid %d yourself", what, found[0].PID, found[0].PID)
	}
	return found[0].serverInfo, nil
}
