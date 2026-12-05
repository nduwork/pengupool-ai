// Package secrets is the one store for every secret PenguPool keeps: <store>/secrets/<kind>/<name>,
// the folders 0700 and each file 0600, on every OS. Config holds references (secret:<kind>/<name>
// or env:<VAR>), never values. A value is read at the moment of use, never cached, never put in a
// process environment, an RPC reply or a log.
//
// Kinds: model (decision-model API keys), ssh (saved SSH host passwords, named by node id) and
// session (reserved for session variables; PenguPool has none yet). The kind is the folder, so a
// decision model's key can never be offered as a session variable: each slot names only its kind.
package secrets

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"
)

const (
	KindModel   = "model"
	KindSession = "session"
	KindSSH     = "ssh"
)

var kinds = map[string]bool{KindModel: true, KindSession: true, KindSSH: true}

// MaxValue is the longest value kept: 8 KiB.
const MaxValue = 8 << 10

var (
	nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	envRe  = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)
)

// NameRule says what a secret's name may be. Lowercase only: a Mac's file names ignore case and
// Linux's don't, so Foo and foo would be one secret on one and two on the other.
const NameRule = "a secret's name is lowercase letters, digits, '.', '_' and '-', starting with a letter or digit, at most 64 characters"

// EnvRule says what an env: reference may name.
const EnvRule = "env: names a variable: capital letters, digits and '_', not starting with a digit"

// LegacyRef is why a keyfile: or keychain: reference is refused: those stores are gone.
const LegacyRef = "keyfile: and keychain: references are no longer supported: enter the secret under Settings › Environment"

// ErrNotSet: no value is saved under that name.
var ErrNotSet = errors.New("secret not set")

// Dir is a store's secrets folder.
func Dir(storeDir string) string { return filepath.Join(storeDir, "secrets") }

// ValidName reports whether name can name a secret.
func ValidName(name string) bool { return nameRe.MatchString(name) }

// ValidKind reports whether kind is one of the store's kinds.
func ValidKind(kind string) bool { return kinds[kind] }

// Ref is a parsed reference: a stored secret (Kind and Name) or a variable of the host's own
// environment (Env).
type Ref struct {
	Kind, Name string
	Env        string
}

func (r Ref) String() string {
	if r.Env != "" {
		return "env:" + r.Env
	}
	return "secret:" + r.Kind + "/" + r.Name
}

// ParseRef parses secret:<kind>/<name> or env:<VAR>. A keyfile: or keychain: reference is refused
// with LegacyRef.
func ParseRef(s string) (Ref, error) {
	switch {
	case strings.HasPrefix(s, "secret:"):
		kind, name, ok := strings.Cut(strings.TrimPrefix(s, "secret:"), "/")
		if !ok || !kinds[kind] {
			return Ref{}, fmt.Errorf("a secret reference is secret:<kind>/<name>, the kind one of model, session or ssh")
		}
		if !nameRe.MatchString(name) {
			return Ref{}, errors.New(NameRule)
		}
		return Ref{Kind: kind, Name: name}, nil
	case strings.HasPrefix(s, "env:"):
		v := strings.TrimPrefix(s, "env:")
		if !envRe.MatchString(v) {
			return Ref{}, errors.New(EnvRule)
		}
		return Ref{Env: v}, nil
	case strings.HasPrefix(s, "keyfile:"), strings.HasPrefix(s, "keychain:"):
		return Ref{}, errors.New(LegacyRef)
	}
	return Ref{}, errors.New("a reference is secret:<kind>/<name> or env:<VAR>")
}

// CheckValue checks a value to save: one line of UTF-8, no NUL, at most MaxValue bytes. One trailing
// newline (a pasted line's) is dropped; the returned value is what is saved.
func CheckValue(v string) (string, error) {
	v = strings.TrimSuffix(strings.TrimSuffix(v, "\n"), "\r")
	switch {
	case v == "":
		return "", errors.New("the value is empty")
	case strings.ContainsAny(v, "\r\n"):
		return "", errors.New("the value must be one line")
	case strings.ContainsRune(v, 0):
		return "", errors.New("the value must not contain a NUL byte")
	case !utf8.ValidString(v):
		return "", errors.New("the value must be UTF-8 text")
	case len(v) > MaxValue:
		return "", fmt.Errorf("the value is longer than %d bytes", MaxValue)
	}
	return v, nil
}

func path(root, kind, name string) (string, error) {
	if !kinds[kind] {
		return "", fmt.Errorf("unknown secret kind %q", kind)
	}
	if !nameRe.MatchString(name) {
		return "", errors.New(NameRule)
	}
	return filepath.Join(root, kind, name), nil
}

// privateDir makes dir (and root above it) 0700, whatever existed or the umask says.
func privateDir(dirs ...string) error {
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
		if err := os.Chmod(d, 0o700); err != nil {
			return err
		}
	}
	return nil
}

// Write saves value as <root>/<kind>/<name>: a temporary file in the same folder, created with
// O_EXCL at 0600, written, synced and renamed over the name, so a reader sees the old value or the
// new one, never half of one. The temporary file's name starts with a dot and ends in .tmp, which no
// secret's name can.
func Write(root, kind, name, value string) error {
	p, err := path(root, kind, name)
	if err != nil {
		return err
	}
	if value, err = CheckValue(value); err != nil {
		return err
	}
	if err := privateDir(root, filepath.Dir(p)); err != nil {
		return fmt.Errorf("cannot make the secrets folder private: %w", err)
	}
	var r [8]byte
	_, _ = rand.Read(r[:])
	tmp := filepath.Join(filepath.Dir(p), "."+name+"."+hex.EncodeToString(r[:])+".tmp")
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return fmt.Errorf("cannot write the secret %s/%s: %w", kind, name, err)
	}
	_, werr := f.WriteString(value)
	if werr == nil {
		werr = f.Chmod(0o600)
	}
	if werr == nil {
		werr = f.Sync()
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp, p)
	}
	if werr != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("cannot write the secret %s/%s: %w", kind, name, werr)
	}
	return nil
}

// Read reads <root>/<kind>/<name> now: no cache. A symbolic link or anything but a regular file is
// refused. One trailing newline is dropped. A missing or empty file is ErrNotSet.
func Read(root, kind, name string) (string, error) {
	p, err := path(root, kind, name)
	if err != nil {
		return "", err
	}
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return "", ErrNotSet
	}
	if err != nil {
		return "", fmt.Errorf("the secret %s/%s is not a plain file that can be read", kind, name)
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return "", fmt.Errorf("the secret %s/%s is not a plain file", kind, name)
	}
	b, err := io.ReadAll(io.LimitReader(f, MaxValue+3))
	if err != nil {
		return "", fmt.Errorf("the secret %s/%s cannot be read", kind, name)
	}
	v := strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r")
	if len(v) > MaxValue {
		return "", fmt.Errorf("the secret %s/%s is longer than %d bytes", kind, name, MaxValue)
	}
	if v == "" {
		return "", ErrNotSet
	}
	return v, nil
}

// Exists reports whether a value is saved under the name (a regular file), without reading it.
func Exists(root, kind, name string) bool {
	p, err := path(root, kind, name)
	if err != nil {
		return false
	}
	fi, err := os.Lstat(p)
	return err == nil && fi.Mode().IsRegular() && fi.Size() > 0
}

// Delete removes a saved value. A name with nothing saved is ErrNotSet.
func Delete(root, kind, name string) error {
	p, err := path(root, kind, name)
	if err != nil {
		return err
	}
	if err := os.Remove(p); errors.Is(err, fs.ErrNotExist) {
		return ErrNotSet
	} else if err != nil {
		return fmt.Errorf("cannot delete the secret %s/%s: %w", kind, name, err)
	}
	return nil
}

// Entry is one saved secret as a list shows it: never its value.
type Entry struct {
	Name    string
	Updated time.Time
}

// List is a kind's saved names, sorted, with when each was last written.
func List(root, kind string) []Entry {
	if !kinds[kind] {
		return nil
	}
	es, _ := os.ReadDir(filepath.Join(root, kind))
	out := []Entry{}
	for _, e := range es {
		if !e.Type().IsRegular() || !nameRe.MatchString(e.Name()) {
			continue
		}
		if fi, err := e.Info(); err == nil {
			out = append(out, Entry{Name: e.Name(), Updated: fi.ModTime()})
		}
	}
	return out
}

// Sweep removes the temporary files a write left when it stopped half-way. Saved secrets stay
// until the owner deletes them.
func Sweep(root string) {
	for k := range kinds {
		dir := filepath.Join(root, k)
		es, _ := os.ReadDir(dir)
		for _, e := range es {
			if n := e.Name(); e.Type().IsRegular() && strings.HasPrefix(n, ".") && strings.HasSuffix(n, ".tmp") {
				_ = os.Remove(filepath.Join(dir, n))
			}
		}
	}
}

// SecurityPath is the security(1) the Keychain delete runs: always by absolute path, never looked up on
// PATH, so a planted security can't stand in for it. Tests point it at a fake in their temp folder.
var SecurityPath = "/usr/bin/security"

// SecurityTimeout bounds every security(1) call, so a hang fails the delete instead of the start.
var SecurityTimeout = 10 * time.Second

// ErrTimeout is a security(1) call that ran past SecurityTimeout (a locked keychain waiting on a prompt).
var ErrTimeout = errors.New("security timed out")

// In a test binary security(1) starts as a file that doesn't exist: a test reaches the delete only by
// pointing SecurityPath at a fake in its temp folder (and testGuard refuses anything else).
func init() {
	if testing.Testing() {
		SecurityPath = "/nonexistent/pengupool-no-security-in-tests"
	}
}

// DeleteKeychainItem deletes one item an earlier version kept in the macOS Keychain, named by exact
// service and account: one `security delete-generic-password -s <service> -a <account>`, never a
// search and never a delete by service alone. Exit 44 (no such item) counts as gone. It is the only
// Keychain call left (the clean setup's) and the only place security(1) runs; it goes in a later release.
func DeleteKeychainItem(service, account string) error {
	if service == "" || account == "" {
		return errors.New("a Keychain delete needs both a service and an account")
	}
	if err := testGuard(SecurityPath); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), SecurityTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, SecurityPath, "delete-generic-password", "-s", service, "-a", account)
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	if ctx.Err() != nil {
		return fmt.Errorf("%w after %s", ErrTimeout, SecurityTimeout)
	}
	var ee *exec.ExitError
	if err == nil || errors.As(err, &ee) && ee.ExitCode() == 44 {
		return nil
	}
	return err
}

// testGuard keeps every test away from the real Keychain: under go test, security(1) runs only when
// path, with every symbolic link resolved, is inside the temp folder (where t.TempDir puts a fake) and
// is not the real security(1). /usr/bin/security, or a link anywhere pointing at it (even with TMPDIR
// set to /usr), is refused before anything runs.
func testGuard(path string) error {
	if !testing.Testing() {
		return nil
	}
	refuse := fmt.Errorf("refused under go test: %s is not a fake security in the test's temp folder", path)
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return refuse
	}
	if sys, err := filepath.EvalSymlinks("/usr/bin/security"); err == nil && sys == real {
		return refuse
	}
	tmp, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		return refuse
	}
	if rel, err := filepath.Rel(tmp, real); err != nil || rel == "." || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return refuse
	}
	return nil
}

// Scrub replaces a secret, and any printed prefix of it of 8 or more characters, with [secret]: an
// error from a provider or ssh may echo what it was sent. A value under 8 characters is left alone: it
// can't be told from ordinary words, and replacing it everywhere would garble the message.
func Scrub(msg, value string) string {
	if len(value) < 8 {
		return msg
	}
	for n := len(value); n >= 8; n-- {
		msg = strings.ReplaceAll(msg, value[:n], "[secret]")
	}
	return msg
}
