package decision

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/nduwork/pengupool-ai/internal/store"
)

func TestValidAnswers(t *testing.T) {
	qs := []Question{{Name: "pick", Type: Choice, Options: map[string]string{"a": "", "b": ""}}}
	if validAnswers(qs, map[string]Answer{"pick": {Type: Choice, Choice: "c"}}) == nil {
		t.Fatal("a choice outside the options was accepted")
	}
	if validAnswers(qs, map[string]Answer{"pick": {Type: Choice, Choice: "a", Confidence: 0.9}}) != nil {
		t.Fatal("a valid choice was refused")
	}
	if got := Redact(map[string]any{"x": "token=abcdefghijklmnopqrstu"}).(map[string]any)["x"]; got != "[redacted]" {
		t.Fatalf("secret not redacted: %v", got)
	}
}

// TestOllamaSystemOne runs against a local Ollama when PENGUPOOL_TEST_OLLAMA is set.
func TestOllamaSystemOne(t *testing.T) {
	if os.Getenv("PENGUPOOL_TEST_OLLAMA") == "" {
		t.Skip("set PENGUPOOL_TEST_OLLAMA=1 to call a local Ollama")
	}
	res, items, err := Check(context.Background(), store.ProviderConfig{Type: "ollama", Format: "ollama-systemone",
		Address: "http://127.0.0.1:11434", Model: cmp.Or(os.Getenv("PENGUPOOL_TEST_OLLAMA_MODEL"), "tev1:4b")}, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%+v %+v", res, items)
	for _, c := range items {
		if !c.OK {
			t.Errorf("%s: want %s, got %s", c.Name, c.Want, c.Got)
		}
	}
}

func TestSecretShapes(t *testing.T) {
	for _, s := range []string{
		"AWS_SECRET_ACCESS_KEY=zzFAKEsecretKEY0123456789abcdef",
		"sk_live_zzFAKE0123456789abcdefgh", "rk_test_zzFAKE0123456789abcdefgh",
		"github_pat_11ZZFAKE0123456789_abcdefghijklmnop", "ghp_zzFAKE0123456789abcdefghijklmnopqr",
		"AIzaSyZZFAKE0123456789abcdefghijklmnopq",
		"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ6emZha2UifQ.zzFAKEsig0123456789",
		"xoxs-0123456789-zzfake", `{"password": "zzFakePassw0rdValue"}`, "DB_TOKEN: zzfake12345678",
		"-----BEGIN PRIVATE KEY-----\nzzfake\n-----END PRIVATE KEY-----",
	} {
		if !SecretRe.MatchString(s) {
			t.Errorf("not recognised: %q", s)
		}
	}
	for _, s := range []string{"the token count is high", "fix the password field", "token: short", "secret santa: everyone",
		"max_tokens=2048", "sk_live is a prefix", "password = os.Getenv(\"X\")"} {
		if SecretRe.MatchString(s) {
			t.Errorf("prose redacted: %q", s)
		}
	}
}

// TestDecideRedactsEverythingSent: the questions leave the host redacted too.
func TestDecideRedactsEverythingSent(t *testing.T) {
	const sec = "sk_live_zzFAKE0123456789abcdefgh"
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		io.WriteString(w, `{"answers":{"q":{"choice":"a"}}}`)
	}))
	defer srv.Close()
	pc := store.ProviderConfig{Type: "ollama", Format: "ollama-systemone", Address: srv.URL, Model: "m"}
	p := &httpProvider{cfg: pc, client: srv.Client()}
	_, _ = p.Decide(context.Background(), Request{State: map[string]any{}, Questions: []Question{
		{Name: "q", Type: Choice, Instructions: "line " + sec, Options: map[string]string{"a": "opt " + sec, "b": ""}}}})
	if len(bodies) != 1 {
		t.Fatalf("%d requests", len(bodies))
	}
	for _, b := range bodies {
		if strings.Contains(b, "zzFAKE") {
			t.Errorf("secret sent: %s", b)
		}
	}
}

// Structured instructions (a helper's `decide` may send any JSON) keep their shape, redacted.
func TestRedactQuestionsKeepsStructuredInstructions(t *testing.T) {
	qs := redactQuestions([]Question{{Name: "q", Type: Predicate, Instructions: map[string]any{"ask": "is it ok?", "key": "sk_live_zzFAKE0123456789abcdefgh"}}})
	m, ok := qs[0].Instructions.(map[string]any)
	if !ok || m["ask"] != "is it ok?" || strings.Contains(fmt.Sprint(m), "zzFAKE") {
		t.Fatalf("%#v", qs[0].Instructions)
	}
}

// A provider that echoes the key it was sent never puts it in an error: a 401/403 is ErrKeyRejected
// with none of the body, and any other failure has the key and its printed prefix as [key].
func TestAnEchoedKeyStaysOutOfErrors(t *testing.T) {
	const key = "sk-proj-zzFAKE0123456789abcdefgh"
	for _, tc := range []struct {
		code     int
		rejected bool
	}{{401, true}, {403, true}, {500, false}, {429, false}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.code)
			io.WriteString(w, `{"error":"Incorrect API key provided: `+key+` (`+key[:12]+`…), sent as `+r.Header.Get("Authorization")+`"}`)
		}))
		t.Setenv("PGP_TEST_KEY", key)
		p := &httpProvider{cfg: store.ProviderConfig{Type: "jev", Format: "systemone", Address: srv.URL, Model: "m", KeyRef: "env:PGP_TEST_KEY"}, client: srv.Client()}
		_, err := p.Decide(context.Background(), Request{State: "s", Questions: []Question{{Name: "q", Type: Predicate, Instructions: "ok?"}}})
		srv.Close()
		if err == nil || strings.Contains(err.Error(), "zzFAKE") || strings.Contains(err.Error(), key[:12]) {
			t.Fatalf("HTTP %d: %v", tc.code, err)
		}
		if errors.Is(err, ErrKeyRejected) != tc.rejected || !errors.Is(err, ErrRefused) {
			t.Errorf("HTTP %d: %v", tc.code, err)
		}
		if AnsweredOffFormat(err) {
			t.Errorf("HTTP %d read as an off-format answer: %v", tc.code, err)
		}
		if !tc.rejected && !strings.Contains(err.Error(), "[key]") {
			t.Errorf("HTTP %d: the body was dropped, not scrubbed: %v", tc.code, err)
		}
	}
}

// A 200 that is not in the decision format is the one ErrRefused read as an off-format answer.
func TestAnOffFormatReplyIsTheOnlyOffFormatAnswer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `Sure! Here is my answer: yes.`)
	}))
	defer srv.Close()
	p := &httpProvider{cfg: store.ProviderConfig{Type: "ollama", Format: "ollama-systemone", Address: srv.URL, Model: "m"}, client: srv.Client()}
	_, err := p.Decide(context.Background(), Request{State: "s", Questions: []Question{{Name: "q", Type: Predicate, Instructions: "ok?"}}})
	if !AnsweredOffFormat(err) {
		t.Fatalf("an off-format 200 not read as one: %v", err)
	}
}

// An env: key can't name a variable sessions need: childEnv would strip it from every session and
// its value would go out as a bearer key.
func TestAnEnvKeyCantNameASessionVariable(t *testing.T) {
	for _, v := range []string{"PATH", "HOME", "USER", "LOGNAME", "SHELL", "TMPDIR", "TMP", "TEMP", "LANG", "LANGUAGE", "LC_ALL", "TERM", "SSH_AUTH_SOCK",
		"PWD", "DISPLAY", "WAYLAND_DISPLAY", "XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS", "TZ", "PENGUPOOL_HOME", "PENGUPOOL_TOKEN"} {
		pc := store.ProviderConfig{Type: "jev", Format: "systemone", Address: "https://jev.example/v1", Model: "m", KeyRef: "env:" + v}
		if err := Validate(pc); err == nil || !strings.Contains(err.Error(), "sessions need it") {
			t.Errorf("env:%s: %v", v, err)
		}
	}
	pc := store.ProviderConfig{Type: "jev", Format: "systemone", Address: "https://jev.example/v1", Model: "m", KeyRef: "env:OPENAI_API_KEY"}
	if err := Validate(pc); err != nil {
		t.Fatalf("env:OPENAI_API_KEY: %v", err)
	}
}

// HoldEnv takes an env: key variable out of the host's environment and keeps it for the key.
func TestHoldEnvTakesTheKeyOutOfTheHostEnvironment(t *testing.T) {
	t.Setenv("PGP_TEST_HELD_KEY", "sk-held-canary")
	HoldEnv("PGP_TEST_HELD_KEY", "PGP_TEST_NOT_SET")
	if _, ok := os.LookupEnv("PGP_TEST_HELD_KEY"); ok {
		t.Fatal("the variable is still in the host's environment")
	}
	if v, err := ResolveKey(t.TempDir(), "env:PGP_TEST_HELD_KEY"); err != nil || v != "sk-held-canary" {
		t.Fatalf("the held key: %q %v", v, err)
	}
	if EnvValue("PGP_TEST_NOT_SET") != "" {
		t.Fatal("an unset variable got a value")
	}
}

// A systemone address is the full endpoint, posted to as is, and the model id goes into the body
// untouched: "~typesafe/jev-latest" (the jev default on OpenRouter) keeps its ~ and /.
func TestSystemOneModelIDAndPathAreSentAsIs(t *testing.T) {
	var path, model string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		model = body.Model
		w.WriteHeader(500)
	}))
	defer srv.Close()
	t.Setenv("PGP_TEST_KEY", "sk-test")
	pc := store.ProviderConfig{Type: "jev", Format: "systemone", Address: srv.URL + "/api/alpha/decisions", Model: "~typesafe/jev-latest", KeyRef: "env:PGP_TEST_KEY"}
	if err := ValidateSaved(pc); err != nil {
		t.Fatal(err)
	}
	p := &httpProvider{cfg: pc, client: srv.Client()}
	_, _ = p.Decide(context.Background(), Request{State: "s", Questions: []Question{{Name: "q", Type: Predicate, Instructions: "ok?"}}})
	if path != "/api/alpha/decisions" || model != "~typesafe/jev-latest" {
		t.Fatalf("posted to %q with model %q", path, model)
	}
}
