package pool

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/nduwork/pengupool-ai/internal/decision"
	"github.com/nduwork/pengupool-ai/internal/protocol"
	"github.com/nduwork/pengupool-ai/internal/secrets"
	"github.com/nduwork/pengupool-ai/internal/store"
)

// Secrets (secrets v1): every secret PenguPool keeps is a file in the secrets store (internal/secrets),
// referenced from config. The owner manages the API keys (kind model) under Settings › Environment;
// saved SSH passwords (kind ssh) are written by the host when the owner unlocks a host with Save on.
// No reply carries a value: values only come in, in owner-only requests. All secrets.* calls are the
// owner's: an agent's call is refused by RPC's default deny.

type secretsKindIn struct {
	Kind string `json:"kind"`
}

type secretsNameIn struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

type secretsSetIn struct {
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	Value string `json:"value"`
	// New is Add key's: a name already saved is refused, so only Replace changes a key's value.
	New bool `json:"new,omitempty"`
}

// secretView is one secret as secrets.list shows it: its name, who uses it and when it was last
// written. Never its value.
type secretView struct {
	Name    string   `json:"name"`
	UsedBy  []string `json:"used_by"`
	Updated string   `json:"updated"`
}

// ownerKind is the kind the owner manages here: API keys. An SSH password is saved from its host's
// Unlock; PenguPool has no session variables.
func ownerKind(kind string) error {
	if kind != secrets.KindModel {
		return invalid("Settings › Environment keeps API keys (kind model); an SSH password is saved when you unlock its host")
	}
	return nil
}

// usedBy is the provider types whose key is the API key name, sorted.
func (p *Pool) usedBy(name string) []string {
	ref := "secret:" + secrets.KindModel + "/" + name
	out := []string{}
	for t, pc := range p.st.Config().Decision.Providers {
		if pc.KeyRef == ref {
			out = append(out, t)
		}
	}
	slices.Sort(out)
	return out
}

func (p *Pool) secretsList(_ context.Context, in secretsKindIn) (any, error) {
	if err := ownerKind(in.Kind); err != nil {
		return nil, err
	}
	out := []secretView{}
	for _, e := range secrets.List(p.keyDir(), in.Kind) {
		out = append(out, secretView{Name: e.Name, UsedBy: p.usedBy(e.Name), Updated: store.RFC3339(e.Updated)})
	}
	return out, nil
}

// secretsSet creates or replaces an API key. Replace keeps the name, so every model using it reads
// the new value on its next call; each of them is checked again before it is trusted.
func (p *Pool) secretsSet(ctx context.Context, in secretsSetIn) (any, error) {
	if err := ownerKind(in.Kind); err != nil {
		return nil, err
	}
	if !secrets.ValidName(in.Name) {
		return nil, invalid("%s", secrets.NameRule)
	}
	if _, err := secrets.CheckValue(in.Value); err != nil {
		return nil, invalid("%v", err)
	}
	p.keySaveMu.Lock()
	defer p.keySaveMu.Unlock()
	if in.New && secrets.Exists(p.keyDir(), in.Kind, in.Name) {
		return nil, invalid("a key named %s is saved already: use Replace under Settings › Environment, or pick another name", in.Name)
	}
	if err := secrets.Write(p.keyDir(), in.Kind, in.Name, in.Value); err != nil {
		return nil, protocol.Errorf(protocol.CodeUnavailable, "%s", secrets.Scrub(err.Error(), in.Value))
	}
	p.logf("secrets: saved %s/%s", in.Kind, in.Name)
	active := p.st.Config().Decision.Active
	for _, t := range p.usedBy(in.Name) {
		p.providerChanged(ctx, t, t == active)
	}
	return map[string]string{"kind": in.Kind, "name": in.Name}, nil
}

// secretsDelete deletes an API key, refused while a model uses it.
func (p *Pool) secretsDelete(_ context.Context, in secretsNameIn) (any, error) {
	if err := ownerKind(in.Kind); err != nil {
		return nil, err
	}
	if !secrets.ValidName(in.Name) {
		return nil, invalid("%s", secrets.NameRule)
	}
	p.keySaveMu.Lock()
	defer p.keySaveMu.Unlock()
	if users := p.usedBy(in.Name); len(users) > 0 {
		return nil, conflict("%s uses %s: pick another key there first", strings.Join(users, " and "), in.Name)
	}
	err := secrets.Delete(p.keyDir(), in.Kind, in.Name)
	if errors.Is(err, secrets.ErrNotSet) {
		return nil, notFound("there is no API key named %s", in.Name)
	}
	if err != nil {
		return nil, protocol.Errorf(protocol.CodeUnavailable, "%v", err)
	}
	p.logf("secrets: deleted %s/%s", in.Kind, in.Name)
	return struct{}{}, nil
}

// childEnv is the environment of sessions and of the tools the host runs for them: the host's own,
// minus each variable a decision model's env: key names (so a session never inherits a decision key)
// and the host's GitHub token.
// (The session markers, Claude's messaging socket and token among them, are already out of p.env.)
// ChildEnv is childEnv, for the hub's session workers and the gateway's git.
func (p *Pool) ChildEnv() []string { return p.childEnv() }

func (p *Pool) childEnv() []string { return p.envWithout(true) }

// hostEnv is the environment of the host's own gh and remote git calls (sign-in, pull, push, the
// marketplace): childEnv with the host's GitHub token kept, so they still authenticate with it.
func (p *Pool) hostEnv() []string { return p.envWithout(false) }

func (p *Pool) envWithout(ghToken bool) []string {
	// GH_TOKEN and GITHUB_TOKEN are the host's own GitHub sign-in (an installer's, say): the host's gh
	// calls use them, sessions don't inherit them.
	drop := map[string]bool{"GH_TOKEN": ghToken, "GITHUB_TOKEN": ghToken}
	for _, n := range decision.EnvKeyNames(p.st.Config().Decision.Providers) {
		drop[n] = true
	}
	out := make([]string, 0, len(p.env))
	for _, e := range p.env {
		if k, _, _ := strings.Cut(e, "="); !drop[k] {
			out = append(out, e)
		}
	}
	return out
}

// The Keychain services earlier versions used: decision keys under keychainService (account: what the
// provider's keychain: key named); saved SSH passwords under sshKeychainService (account: the node's id).
const (
	keychainService    = "PenguPool"
	sshKeychainService = "PenguPool SSH"
)

// hostOS is the host's OS (runtime.GOOS): Open in Terminal, Move to Trash and opening the GitHub
// sign-in page are macOS-only. Tests set it.
var hostOS = runtime.GOOS

// keychainOS is the OS whose Keychain the clean setup clears: macOS only. In a test binary it starts as
// "test", so no test collects Keychain pairs unless it sets darwin itself (with a fake security).
var keychainOS = runtime.GOOS

func init() {
	if testing.Testing() {
		keychainOS = "test"
		hostOS = "darwin" // the same behaviour on every test runner; a Linux test sets "linux" itself
	}
}

// secretsSetup is secrets v1's clean setup, once per store (config's secrets_setup marks it done).
// Nothing is copied: the owner enters each secret again. Every provider and SSH host is kept; only
// its secret is cleared, and each cleared one is logged and named in Settings' one-time notice.
//
//  1. (dropRetiredProviders, before this, retires a model only by its kind or format.)
//  2. One config write clears keychain: and keyfile: provider keys (a working env: key stays) and
//     records the whole notice, SSH hosts included, and on macOS the Keychain items to delete. Then one
//     state write clears each SSH host's saved password (saved_password false).
//  3. <store>/keys (the earlier anonymous key files) is removed; nothing else in the store is touched.
//     If it can't be, the setup stops here and runs again at the next start: the marker is never
//     written over plaintext key files left behind.
//  4. On macOS, the Keychain items this store's own records name are deleted, by exact (service,
//     account) pairs: the account of each provider's keychain: key, and the id of each SSH host with a
//     saved password. No guessed names (other stores share these services), never a search, never a
//     service alone, never another service; an item no record names stays in the Keychain. One that fails stays in keychain_pending, is
//     logged, and is tried again at the next start (only the deletion: config is already clean); it
//     never stops the host. The first timeout (a locked keychain waiting on a prompt) ends this start's
//     deletes, so a start waits at most one SecurityTimeout.
//  5. The marker is written last, once nothing is pending. A crash before it runs 2-4 again, which
//     then change nothing.
//
// Steps 2-3 run in New; step 4's deletes run in the background, so no start waits on the Keychain.
// p.setupDone is closed once the setup is over (tests wait on it).
func (p *Pool) secretsSetup() {
	p.setupDone = make(chan struct{})
	if p.keysDir != "" || !p.secretsClear() { // keysDir: an evaluation's throwaway store, not its to change
		close(p.setupDone)
		return
	}
	go func() {
		defer close(p.setupDone)
		p.keychainCleanup(p.st.Config().KeychainPending)
	}()
}

// secretsClear is the setup's steps 2-3. It says whether the Keychain step and the marker come next.
func (p *Pool) secretsClear() bool {
	defer secrets.Sweep(p.keyDir())
	if p.st.Config().SecretsSetup >= 1 {
		return false
	}
	keysDir := filepath.Join(p.st.Dir(), "keys")
	// The SSH hosts whose password an earlier version saved, read before it is cleared. A password
	// saved since (a secrets/ssh file) is this version's: a run again (a delete left pending) keeps it.
	var nodes, sshCleared []string
	for _, n := range p.st.State().Nodes {
		if n.SavedPassword && !secrets.Exists(p.keyDir(), secrets.KindSSH, n.ID) {
			nodes = append(nodes, n.ID)
			sshCleared = append(sshCleared, "the SSH password for "+firstNonEmpty(n.Name, n.Address))
		}
	}
	var cleared []string
	err := p.st.UpdateConfig(func(c *store.Config) error {
		cleared = nil
		var accounts []string
		for t, pc := range c.Decision.Providers {
			if strings.HasPrefix(pc.KeyRef, "keychain:") || strings.HasPrefix(pc.KeyRef, "keyfile:") {
				if acct, ok := strings.CutPrefix(pc.KeyRef, "keychain:"); ok && acct != "" {
					accounts = append(accounts, acct)
				}
				pc.KeyRef = ""
				c.Decision.Providers[t] = pc
				cleared = append(cleared, "the "+modelLabel(t)+" decision model's API key")
			}
		}
		slices.Sort(cleared)
		for _, n := range append(slices.Clone(cleared), sshCleared...) {
			if !slices.Contains(c.SecretsCleared, n) { // a run again after a crash adds nothing twice
				c.SecretsCleared = append(c.SecretsCleared, n)
			}
		}
		if keychainOS == "darwin" {
			for _, pair := range keychainPairs(accounts, nodes) {
				if !slices.Contains(c.KeychainPending, pair) {
					c.KeychainPending = append(c.KeychainPending, pair)
				}
			}
		}
		return nil
	})
	if err != nil {
		p.logf("secrets: the clean setup could not clear the earlier keys (tried again at the next start): %v", err)
		return false
	}
	err = p.st.Update(func(st *store.State) error {
		for i, n := range st.Nodes {
			if slices.Contains(nodes, n.ID) {
				st.Nodes[i].SavedPassword = false
			}
		}
		return nil
	})
	if err != nil {
		p.logf("secrets: the clean setup could not clear the saved SSH passwords (tried again at the next start): %v", err)
		return false
	}
	for _, c := range cleared {
		p.logf("secrets: cleared %s: re-enter it under Settings › Environment", c)
	}
	for _, c := range sshCleared {
		p.logf("secrets: cleared %s: save it again when you next unlock the host", c)
	}
	if err := os.RemoveAll(keysDir); err != nil {
		p.logf("secrets: the earlier key files in %s were not removed (the clean setup runs again at the next start): %v", keysDir, err)
		return false
	}
	return true
}

// keychainCleanup is the setup's step 4 and 5: it deletes the pending Keychain items, stopping at the
// first timeout, keeps what is left for the next start, and writes the marker once nothing is.
func (p *Pool) keychainCleanup(pending []store.KeychainItem) {
	var left []store.KeychainItem
	for i, it := range pending {
		err := secrets.DeleteKeychainItem(it.Service, it.Account)
		if err == nil {
			continue
		}
		p.logf("secrets: the Keychain item %s / %s was not deleted (tried again at the next start): %v", it.Service, it.Account, err)
		left = append(left, it)
		if errors.Is(err, secrets.ErrTimeout) {
			left = append(left, pending[i+1:]...)
			break
		}
	}
	if err := p.st.UpdateConfig(func(c *store.Config) error {
		c.KeychainPending = left
		if len(left) == 0 {
			c.SecretsSetup = 1
		}
		return nil
	}); err != nil {
		p.logf("secrets: the clean setup's marker was not saved (it runs again at the next start): %v", err)
	}
}

// modelLabel is a decision model kind as Settings names it.
func modelLabel(t string) string {
	switch t {
	case "ollama":
		return "Local hosted"
	case "jev":
		return "Online / cloud"
	}
	return t
}

// keychainPairs is the (service, account) pairs this store's records name: each keychain: key's account
// and each SSH host's id that had a saved password, sorted, each once. Nothing is guessed or searched.
func keychainPairs(accounts, nodes []string) []store.KeychainItem {
	var out []store.KeychainItem
	for _, a := range accounts {
		out = append(out, store.KeychainItem{Service: keychainService, Account: a})
	}
	for _, id := range nodes {
		out = append(out, store.KeychainItem{Service: sshKeychainService, Account: id})
	}
	slices.SortFunc(out, func(x, y store.KeychainItem) int {
		return strings.Compare(x.Service+"\x00"+x.Account, y.Service+"\x00"+y.Account)
	})
	return slices.Compact(out)
}
