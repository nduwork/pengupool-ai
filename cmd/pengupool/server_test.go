package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nduwork/pengupool-ai/internal/term"
)

// The banner gives the signed-in link, says the token changes each time, and never asks to paste a
// bare token where there is no field for one.
func TestBannerGivesTheLinkTheAddressAndTheToken(t *testing.T) {
	b := bannerText("PenguPool is running", "127.0.0.1:7787", "tok123", false, "me", "box")
	for _, want := range []string{
		"http://127.0.0.1:7787/#token=tok123",
		"Settings → SSH hosts",
		"changes each time this host starts",
		"pengupool server stop 7787",
	} {
		if !strings.Contains(b, want) {
			t.Errorf("banner lacks %q:\n%s", want, b)
		}
	}
	if strings.Contains(b, "paste this token") || strings.Count(b, "tok123") != 1 {
		t.Errorf("the banner shows the bare token or asks to paste it:\n%s", b)
	}
	if strings.Contains(b, "ssh -N -L") {
		t.Errorf("a local banner shows a port forward:\n%s", b)
	}
}

func TestBannerInsideSSHShowsTheForward(t *testing.T) {
	b := bannerText("PenguPool is running", "127.0.0.1:7790", "tok", true, "dev", "lab-1")
	if !strings.Contains(b, "ssh -N -L 7790:127.0.0.1:7790 dev@lab-1") {
		t.Errorf("no forward line:\n%s", b)
	}
}

func TestBannerWithoutATokenShowsNoSignInLink(t *testing.T) {
	// No token to read (the store's host hasn't written it): the address only.
	b := bannerText("PenguPool is running", "127.0.0.1:7787", "", true, "dev", "lab-1")
	if strings.Contains(b, "#token=") || strings.Contains(b, "paste this token") || strings.Contains(b, "ssh -N") {
		t.Errorf("banner without a token offers sign-in:\n%s", b)
	}
	if !strings.Contains(b, "http://127.0.0.1:7787/") {
		t.Errorf("no address:\n%s", b)
	}
}

func TestServerEntryHoldsNoTokenAndIsPrivate(t *testing.T) {
	t.Setenv("PENGUPOOL_HOME", t.TempDir())
	info := serverInfo{PID: os.Getpid(), Addr: "127.0.0.1:7787", Store: "/s", NodeID: "n1", Version: "pengupool 0.13.0", StartedAt: time.Now()}
	done, err := recordServer(info)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(serversDir(), strconv.Itoa(os.Getpid())+".json")
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("entry mode %v, want 0600", fi.Mode().Perm())
	}
	b, _ := os.ReadFile(path)
	if bytes.Contains(bytes.ToLower(b), []byte("token")) {
		t.Errorf("entry mentions a token: %s", b)
	}
	done()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("entry left after a clean stop: %v", err)
	}
}

func TestListPrunesGoneHostsAndKeepsOnesNotAnswering(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, s serverInfo) {
		b, _ := json.Marshal(s)
		os.WriteFile(filepath.Join(dir, name), b, 0o600)
	}
	write("1.json", serverInfo{PID: 1, NodeID: "running", StartedAt: time.Unix(20, 0)})
	write("2.json", serverInfo{PID: 2, NodeID: "gone"})
	write("3.json", serverInfo{PID: 3, NodeID: "running", StartedAt: time.Unix(10, 0)})
	write("5.json", serverInfo{PID: 5, NodeID: "busy", StartedAt: time.Unix(30, 0)})
	os.WriteFile(filepath.Join(dir, "4.json"), []byte("{not json"), 0o600)
	os.WriteFile(filepath.Join(dir, "6.json.tmp"), []byte("{"), 0o600) // a record still being written
	got := liveServers(dir, func(s serverInfo) hostState {
		return map[string]hostState{"running": hostRunning, "gone": hostGone, "busy": hostNotAnswering}[s.NodeID]
	})
	if len(got) != 3 || got[0].PID != 3 || got[1].PID != 1 || got[2].PID != 5 || !got[0].Answering || got[2].Answering {
		t.Fatalf("listed = %+v, want pids 3, 1 running then 5 not answering", got)
	}
	for _, gone := range []string{"2.json", "4.json"} {
		if _, err := os.Stat(filepath.Join(dir, gone)); !os.IsNotExist(err) {
			t.Errorf("%s was not pruned", gone)
		}
	}
	for _, kept := range []string{"5.json", "6.json.tmp"} {
		if _, err := os.Stat(filepath.Join(dir, kept)); err != nil {
			t.Errorf("%s was removed: %v", kept, err)
		}
	}
}

// A crash left a record; the same store restarted on the same address, so the node id matches, and
// the old pid now belongs to something else. The epoch tells the two starts apart.
func TestARecordFromAnEarlierStartIsGone(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"node_id":"n1","epoch":"now"}`))
	}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	alive := os.Getpid() // a live pid, standing in for the reused one
	if got := checkHost(serverInfo{PID: alive, Addr: addr, NodeID: "n1", Epoch: "before"}); got != hostGone {
		t.Errorf("earlier start: %v, want gone", got)
	}
	if got := checkHost(serverInfo{PID: alive, Addr: addr, NodeID: "n1", Epoch: "now"}); got != hostRunning {
		t.Errorf("this start: %v, want running", got)
	}
	if got := checkHost(serverInfo{PID: alive, Addr: "127.0.0.1:1", NodeID: "n1", Epoch: "now"}); got != hostNotAnswering {
		t.Errorf("no answer: %v, want not answering", got)
	}
}

func TestStopPicksOnlyTheMatchingHost(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	run := func(s serverInfo) listed { return listed{s, true} }
	servers := []listed{run(serverInfo{PID: 10, Addr: "127.0.0.1:7787", Store: a}), run(serverInfo{PID: 11, Addr: "127.0.0.1:7790", Store: b})}
	if s, err := pickServer(servers, "7790", ""); err != nil || s.PID != 11 {
		t.Errorf("by port: %+v %v", s, err)
	}
	if s, err := pickServer(servers, "", a); err != nil || s.PID != 10 {
		t.Errorf("by store: %+v %v", s, err)
	}
	if _, err := pickServer(servers, "9999", ""); err == nil {
		t.Error("an unknown port picked a host")
	}
	if _, err := pickServer(servers, "", t.TempDir()); err == nil {
		t.Error("an unknown store picked a host")
	}
}

func TestStopFindsARelativeStore(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	os.Mkdir("data", 0o700)
	abs, _ := filepath.Abs("data")
	servers := []listed{{serverInfo{PID: 10, Addr: "127.0.0.1:7787", Store: abs}, true}}
	if s, err := pickServer(servers, "", "./data"); err != nil || s.PID != 10 {
		t.Fatalf("relative store: %+v %v", s, err)
	}
}

func TestStopRefusesAPortTwoHostsShare(t *testing.T) {
	servers := []listed{{serverInfo{PID: 10, Addr: "127.0.0.1:7787"}, true}, {serverInfo{PID: 11, Addr: "[::1]:7787"}, true}}
	if _, err := pickServer(servers, "7787", ""); err == nil || !strings.Contains(err.Error(), "full address") {
		t.Fatalf("shared port: %v", err)
	}
	if s, err := pickServer(servers, "[::1]:7787", ""); err != nil || s.PID != 11 {
		t.Fatalf("by address: %+v %v", s, err)
	}
	if got := bannerText("PenguPool is running", "[::1]:7787", "t", false, "", ""); !strings.Contains(got, "pengupool server stop [::1]:7787") {
		t.Errorf("banner on ::1 offers a bare port:\n%s", got)
	}
}

func TestStopNeverPicksAHostThatIsNotAnswering(t *testing.T) {
	servers := []listed{{serverInfo{PID: 10, Addr: "127.0.0.1:7787"}, false}}
	if _, err := pickServer(servers, "7787", ""); err == nil || !strings.Contains(err.Error(), "isn't answering") {
		t.Fatalf("got %v", err)
	}
}

func TestServerListWithNoneSaysHowToStart(t *testing.T) {
	t.Setenv("PENGUPOOL_HOME", t.TempDir())
	var out bytes.Buffer
	if err := serverList(nil, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "pengupool serve") {
		t.Errorf("got %q", out.String())
	}
	out.Reset()
	if err := serverList([]string{"--json"}, &out); err != nil || strings.TrimSpace(out.String()) != "[]" {
		t.Errorf("json: %q %v", out.String(), err)
	}
}

func TestAnAgentSessionCannotStopTheHost(t *testing.T) {
	t.Setenv("PENGUPOOL_HOME", t.TempDir())
	t.Setenv("PENGUPOOL_SESSION_ID", "s1")
	err := serverStop([]string{"7787"}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "not an agent session") {
		t.Fatalf("got %v", err)
	}
}

// serve's banner carries the token only to a terminal: written to a file (a log, a journal) it's the
// address and how to get a token.
func TestServeBannerToAFileHoldsNoToken(t *testing.T) {
	const canary = "canary-token-0123456789"
	f, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if term.IsTerminal(f) {
		t.Fatal("a file reads as a terminal")
	}
	if null, err := os.Open(os.DevNull); err == nil {
		if term.IsTerminal(null) {
			t.Fatal("/dev/null reads as a terminal")
		}
		null.Close()
	}
	old := os.Stdout
	os.Stdout = f
	b := serveBanner("PenguPool is running", "127.0.0.1:7787", canary)
	os.Stdout = old
	if strings.Contains(b, canary) || strings.Contains(b, "#token=") {
		t.Fatalf("banner to a file holds the token:\n%s", b)
	}
	if !strings.Contains(b, "http://127.0.0.1:7787/") || !strings.Contains(b, "only in the terminal that started this host") {
		t.Fatalf("banner lacks the address or how to get a token:\n%s", b)
	}
}
