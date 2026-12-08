package gateway

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

// The app and the owner's routes answer only on this machine; the network gets the health check,
// and the Muse app's old device API is gone.
func TestNetworkGetsHealthOnly(t *testing.T) {
	srv, _ := newTestServerOpts(t, Options{Sessions: &fakeSessions{},
		Static:     fstest.MapFS{"index.html": {Data: []byte("app")}},
		PhoneHosts: func() []string { return []string{"box.tail1.ts.net"} }})
	h := srv.handler()
	addr := srv.HTTPAddr()
	_, port, _ := net.SplitHostPort(addr)
	get := func(peer, host, path string) int {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.RemoteAddr, r.Host = peer, host
		if fwd, ok := strings.CutPrefix(r.RemoteAddr, "serve:"); ok { // through Tailscale Serve
			r.RemoteAddr = fwd
			r.Header.Set("X-Forwarded-For", "100.64.0.9")
		}
		if fwd, ok := strings.CutPrefix(r.RemoteAddr, "realip:"); ok { // a proxy that sets only X-Real-IP, even empty
			r.RemoteAddr = fwd
			r.Header["X-Real-Ip"] = []string{""}
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	for _, c := range []struct {
		name, peer, host, path string
		want                   int
	}{
		{"local app", "127.0.0.1:5000", addr, "/", 200},
		{"local ws without token", "127.0.0.1:5000", addr, "/ws", 401},
		{"ssh forward", "127.0.0.1:5000", "127.0.0.1:9999", "/", 200},
		{"local ipv6", "[::1]:5000", addr, "/", 200},
		{"mapped loopback", "[::ffff:127.0.0.1]:5000", addr, "/", 200},
		{"mapped remote peer", "[::ffff:192.168.1.20]:5000", addr, "/", 404},
		{"remote peer traversal", "192.168.1.20:5000", addr, "/api/muse/v1/../../ws", 404},
		{"remote peer app", "192.168.1.20:5000", addr, "/", 404},
		{"remote peer ws", "192.168.1.20:5000", addr, "/ws", 404},
		{"remote peer files", "192.168.1.20:5000", addr, "/api/files", 404},
		{"remote peer health", "192.168.1.20:5000", addr, "/api/healthz", 200},
		{"tailnet app", "100.64.0.9:5000", "box.tail1.ts.net", "/", 404},
		{"serve app", "127.0.0.1:5000", "box.tail1.ts.net", "/", 404},
		{"serve ws", "127.0.0.1:5000", "box.tail1.ts.net", "/ws", 404},
		{"serve with a loopback host", "serve:127.0.0.1:5000", "127.0.0.1:1", "/", 404},
		{"serve with localhost", "serve:127.0.0.1:5000", "localhost:" + port, "/ws", 404},
		{"real-ip proxy", "realip:127.0.0.1:5000", "127.0.0.1:1", "/", 404},
		{"serve health", "serve:127.0.0.1:5000", "box.tail1.ts.net", "/api/healthz", 200},
		{"serve to the old device API", "serve:127.0.0.1:5000", "box.tail1.ts.net", "/api/muse/v1/openapi.json", 404},
		{"tailnet old device API", "100.64.0.9:5000", "box.tail1.ts.net", "/api/muse/v1/sessions", 404},
	} {
		if got := get(c.peer, c.host, c.path); got != c.want {
			t.Errorf("%s: %s from %s = %d, want %d", c.name, c.path, c.peer, got, c.want)
		}
	}
}
