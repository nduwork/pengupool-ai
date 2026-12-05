package secrets

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestParseRef(t *testing.T) {
	for _, c := range []struct {
		in   string
		want string // the parsed ref's String(); "" means refused
	}{
		{"secret:model/openai-work", "secret:model/openai-work"},
		{"secret:ssh/0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b", "secret:ssh/0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"},
		{"secret:session/proxy.url_2", "secret:session/proxy.url_2"},
		{"env:OPENAI_API_KEY", "env:OPENAI_API_KEY"},
		{"env:_X1", "env:_X1"},
		{"secret:model/OpenAI", ""},                     // upper case
		{"secret:model/..", ""},                         // a path
		{"secret:model/../config", ""},                  // a path
		{"secret:model/a/b", ""},                        // '/' in a name
		{"secret:model/.hidden", ""},                    // a dot file (a write's temporary file)
		{"secret:model/a\x00b", ""},                     // NUL
		{"secret:model/" + strings.Repeat("a", 65), ""}, // too long
		{"secret:model/" + strings.Repeat("a", 64), "secret:model/" + strings.Repeat("a", 64)},
		{"secret:keys/x", ""},    // no such kind
		{"secret:model", ""},     // no name
		{"env:lower", ""},        // a variable name is upper case
		{"env:1X", ""},           // not starting with a digit
		{"env:", ""},             // empty
		{"keyfile:jev-0123", ""}, // legacy
		{"keychain:provider-jev", ""},
		{"sk-plain-value", ""},
	} {
		r, err := ParseRef(c.in)
		got := ""
		if err == nil {
			got = r.String()
		}
		if got != c.want {
			t.Errorf("ParseRef(%q) = %q (%v), want %q", c.in, got, err, c.want)
		}
	}
	if _, err := ParseRef("keychain:provider-jev"); err == nil || err.Error() != LegacyRef {
		t.Errorf("legacy ref: %v", err)
	}
}

func TestCheckValue(t *testing.T) {
	if v, err := CheckValue("sk-abc\n"); err != nil || v != "sk-abc" {
		t.Fatalf("one trailing newline: %q %v", v, err)
	}
	for _, bad := range []string{"", "\n", "a\nb", "a\x00b", "\xff\xfe", strings.Repeat("k", MaxValue+1)} {
		if _, err := CheckValue(bad); err == nil {
			t.Errorf("CheckValue(%q) accepted", bad)
		}
	}
	if _, err := CheckValue(strings.Repeat("k", MaxValue)); err != nil {
		t.Errorf("8 KiB refused: %v", err)
	}
}

// Folders 0700 and files 0600 even under umask 000; a value reads back as written.
func TestTheStoreIsPrivate(t *testing.T) {
	old := syscall.Umask(0)
	defer syscall.Umask(old)
	root := filepath.Join(t.TempDir(), "secrets")
	if err := Write(root, KindModel, "work", "sk-private"); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]fs.FileMode{root: 0o700, filepath.Join(root, KindModel): 0o700, filepath.Join(root, KindModel, "work"): 0o600} {
		if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != want {
			t.Fatalf("%s: %v %v, want %v", path, fi.Mode().Perm(), err, want)
		}
	}
	if v, err := Read(root, KindModel, "work"); err != nil || v != "sk-private" {
		t.Fatalf("read %q %v", v, err)
	}
	if _, err := Read(root, KindModel, "none"); err != ErrNotSet {
		t.Fatalf("missing: %v", err)
	}
}

// A write that stopped before its rename leaves the old value whole; the sweep removes its
// temporary file and never a saved secret.
func TestACrashBeforeTheRenameKeepsTheOldValue(t *testing.T) {
	root := t.TempDir()
	if err := Write(root, KindModel, "work", "sk-old"); err != nil {
		t.Fatal(err)
	}
	if err := Write(root, KindModel, "unused", "sk-unused"); err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(root, KindModel, ".work.0123456789abcdef.tmp")
	if err := os.WriteFile(tmp, []byte("sk-ha"), 0o600); err != nil {
		t.Fatal(err)
	}
	if v, err := Read(root, KindModel, "work"); err != nil || v != "sk-old" {
		t.Fatalf("read %q %v", v, err)
	}
	if got := List(root, KindModel); len(got) != 2 || got[0].Name != "unused" || got[1].Name != "work" {
		t.Fatalf("list = %+v", got)
	}
	Sweep(root)
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Fatal("the temporary file was kept")
	}
	if !Exists(root, KindModel, "unused") || !Exists(root, KindModel, "work") {
		t.Fatal("the sweep removed a saved secret")
	}
}

// A symbolic link in place of a secret is never followed, for reading or writing.
func TestASymlinkIsRefused(t *testing.T) {
	root := t.TempDir()
	if err := Write(root, KindModel, "work", "sk-x"); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("not a secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, KindModel, "linked")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if v, err := Read(root, KindModel, "linked"); err == nil {
		t.Fatalf("read through a link: %q", v)
	}
	if Exists(root, KindModel, "linked") {
		t.Fatal("a link counts as a saved secret")
	}
	if err := Write(root, KindModel, "linked", "sk-new"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(outside); string(b) != "not a secret" {
		t.Fatal("a write went through the link")
	}
}

// Two writers on one name: every read sees one whole value one of them wrote.
func TestTwoWritersOnOneName(t *testing.T) {
	root := t.TempDir()
	a, b := strings.Repeat("a", 4000), strings.Repeat("b", 4000)
	if err := Write(root, KindModel, "k", a); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	stop := make(chan struct{})
	for _, v := range []string{a, b} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				if err := Write(root, KindModel, "k", v); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	go func() { wg.Wait(); close(stop) }()
	for {
		select {
		case <-stop:
			return
		default:
		}
		if v, err := Read(root, KindModel, "k"); err != nil || (v != a && v != b) {
			t.Fatalf("read %d bytes, %v", len(v), err)
		}
	}
}

// fakeSecurity points SecurityPath at a security(1) stand-in in the test's temp folder that records its arguments and exits with
// code; the real one is never run.
func fakeSecurity(t *testing.T, code string) (log string) {
	t.Helper()
	dir := t.TempDir()
	log = filepath.Join(dir, "argv")
	script := "#!/bin/sh\necho \"$*\" >> " + log + "\nexit " + code + "\n"
	if err := os.WriteFile(filepath.Join(dir, "security"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	useSecurity(t, filepath.Join(dir, "security"))
	return log
}

func TestDeleteKeychainItemByExactPair(t *testing.T) {
	for _, c := range []struct {
		code string
		ok   bool
	}{{"0", true}, {"44", true}, {"51", false}} {
		log := fakeSecurity(t, c.code)
		err := DeleteKeychainItem("PenguPool SSH", "n1")
		if (err == nil) != c.ok {
			t.Fatalf("exit %s: %v", c.code, err)
		}
		if b, _ := os.ReadFile(log); string(b) != "delete-generic-password -s PenguPool SSH -a n1\n" {
			t.Fatalf("argv %q", b)
		}
	}
	log := fakeSecurity(t, "0")
	if DeleteKeychainItem("PenguPool", "") == nil || DeleteKeychainItem("", "provider-jev") == nil {
		t.Fatal("a delete without both a service and an account")
	}
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Fatal("security ran for a half-named item")
	}
}

// No code in the tree reads or writes the Keychain any more: only the exact-pair delete is left.
func TestNoKeychainReadsOrWritesInTheTree(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	repo := filepath.Join(filepath.Dir(file), "..", "..")
	banned := []string{"find-generic-" + "password", "add-generic-" + "password", "dump-" + "keychain"}
	skip := map[string]bool{".git": true, "node_modules": true, "dist": true, "out": true, "build": true}
	_ = filepath.WalkDir(repo, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if skip[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		ext := filepath.Ext(path)
		if ext != ".go" && ext != ".ts" && ext != ".tsx" && ext != ".sh" && ext != ".mjs" && ext != ".js" {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		for _, w := range banned {
			if strings.Contains(string(b), w) {
				t.Errorf("%s still names %s", path, w)
			}
		}
		return nil
	})
}

// useSecurity points SecurityPath at path for the test.
func useSecurity(t *testing.T, path string) {
	old := SecurityPath
	SecurityPath = path
	t.Cleanup(func() { SecurityPath = old })
}

// The package's init points SecurityPath at a missing file outside the temp folder in every test binary.
func TestATestStartsWithoutSecurity(t *testing.T) {
	if SecurityPath != "/nonexistent/pengupool-no-security-in-tests" || testGuard(SecurityPath) == nil {
		t.Fatalf("SecurityPath %q in a test", SecurityPath)
	}
}

// The hard guard: under go test, the real /usr/bin/security never runs, nor a link to it in the temp
// folder; the refusal comes before anything is executed.
func TestTheRealSecurityIsRefusedInTests(t *testing.T) {
	log := fakeSecurity(t, "0") // a fake exists, so an empty log means nothing ran
	useSecurity(t, "/usr/bin/security")
	if err := DeleteKeychainItem("PenguPool", "provider-jev"); err == nil || !strings.Contains(err.Error(), "refused under go test") {
		t.Fatalf("the real security: %v", err)
	}
	link := filepath.Join(t.TempDir(), "security")
	if err := os.Symlink("/usr/bin/security", link); err != nil {
		t.Fatal(err)
	}
	useSecurity(t, link)
	if err := DeleteKeychainItem("PenguPool", "provider-jev"); err == nil || !strings.Contains(err.Error(), "refused under go test") {
		t.Fatalf("a link to the real security: %v", err)
	}
	if testGuard(filepath.Join(filepath.Dir(log), "security")) != nil {
		t.Fatal("the fake in the temp folder is refused")
	}
	t.Setenv("TMPDIR", "/usr/bin") // the temp folder can't make the real one a fake
	useSecurity(t, "/usr/bin/security")
	if err := DeleteKeychainItem("PenguPool", "provider-jev"); err == nil || !strings.Contains(err.Error(), "refused under go test") {
		t.Fatalf("the real security with TMPDIR=/usr/bin: %v", err)
	}
	if b, _ := os.ReadFile(log); len(b) != 0 {
		t.Fatalf("security ran: %q", b)
	}
}

// A security that hangs fails the delete after SecurityTimeout instead of blocking.
func TestASecurityThatHangsTimesOut(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "security"), []byte("#!/bin/sh\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	useSecurity(t, filepath.Join(dir, "security"))
	old := SecurityTimeout
	SecurityTimeout = 200 * time.Millisecond
	t.Cleanup(func() { SecurityTimeout = old })
	start := time.Now()
	err := DeleteKeychainItem("PenguPool", "provider-jev")
	if !errors.Is(err, ErrTimeout) || time.Since(start) > 5*time.Second {
		t.Fatalf("a hung security: %v after %s", err, time.Since(start))
	}
}

// A secret file over MaxValue is an error, never a truncated key.
func TestAnOversizedSecretIsAnError(t *testing.T) {
	root := t.TempDir()
	if err := Write(root, KindModel, "big", "x"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, KindModel, "big"), []byte(strings.Repeat("x", MaxValue+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if v, err := Read(root, KindModel, "big"); err == nil || v != "" {
		t.Fatalf("an oversized secret read as %d bytes, %v", len(v), err)
	}
}

func TestScrub(t *testing.T) {
	if got := Scrub("denied: sk-proj-abcdef123 and sk-proj-ab…", "sk-proj-abcdef123"); got != "denied: [secret] and [secret]…" {
		t.Fatalf("scrub %q", got)
	}
	if got := Scrub("an error at line 7", "e"); got != "an error at line 7" {
		t.Fatalf("a short value garbled the message: %q", got)
	}
}
