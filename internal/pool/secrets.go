package pool

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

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
	if err := secrets.Write(p.keyDir(), in.Kind, in.Name, in.Value); err != nil {
		return nil, protocol.Errorf(protocol.CodeUnavailable, "%v", err)
	}
	p.logf("secrets: saved %s/%s", in.Kind, in.Name)
	active := p.st.Config().Decision.Active
	for _, t := range p.usedBy(in.Name) {
		p.providerChanged(ctx, t, t == active)
	}
	return map[string]string{"name": in.Name}, nil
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
// minus each variable a decision model's env: key names, so a session never inherits a decision key.
// (The session markers, Claude's messaging socket and token among them, are already out of p.env.)
func (p *Pool) childEnv() []string {
	drop := map[string]bool{}
	for _, pc := range p.st.Config().Decision.Providers {
		if r, err := secrets.ParseRef(pc.KeyRef); err == nil && r.Env != "" {
			drop[r.Env] = true
		}
	}
	out := make([]string, 0, len(p.env))
	for _, e := range p.env {
		if k, _, _ := strings.Cut(e, "="); !drop[k] {
			out = append(out, e)
		}
	}
	return out
}

// The Keychain items earlier versions kept: decision keys under keychainService, account
// provider-<type>, for every provider type there ever was; saved SSH passwords under sshKeychainService,
// account the node's id.
const (
	keychainService    = "PenguPool"
	sshKeychainService = "PenguPool SSH"
)

var keychainProviderTypes = []string{"ollama", "jev", "meta"}

// keychainOS is the OS whose Keychain the clean setup clears: macOS only. Tests set it.
var keychainOS = runtime.GOOS

// secretsSetup is secrets v1's clean setup, once per store (config's secrets_setup marks it done).
// Nothing is copied: the owner enters each secret again. Every provider and SSH host is kept; only
// its secret is cleared, and each cleared one is logged and named in Settings' one-time notice.
//
//  1. (dropRetiredProviders, before this, retires a model only by its kind or format.)
//  2. keychain: and keyfile: provider keys are cleared, in one config write that also records what was
//     cleared and, on macOS, the Keychain items to delete; a working env: key stays. Each SSH host's
//     saved password is cleared (saved_password false), in one state write.
//  3. <store>/keys (the earlier anonymous key files) is removed; nothing else in the store is touched.
//  4. On macOS, for a store an earlier version used (a key file, a keychain: or keyfile: key, or a saved
//     password), its Keychain items are deleted by exact (service, account) pairs: never by search,
//     never by service alone, never another service. One that fails stays in keychain_pending, is
//     logged, and is tried again at the next start (only the deletion: config is already clean); it
//     never stops the host.
//  5. The marker is written last, once nothing is pending. A crash before it runs 2-4 again, which
//     then change nothing.
func (p *Pool) secretsSetup() {
	if p.keysDir != "" { // an evaluation's throwaway store: the owner's store is not its to change
		return
	}
	defer secrets.Sweep(p.keyDir())
	if p.st.Config().SecretsSetup >= 1 {
		return
	}
	keysDir := filepath.Join(p.st.Dir(), "keys")
	_, statErr := os.Stat(keysDir)
	var accounts, nodes []string
	saved := false
	for _, pc := range p.st.Config().Decision.Providers {
		if acct, ok := strings.CutPrefix(pc.KeyRef, "keychain:"); ok && acct != "" {
			accounts = append(accounts, acct)
		}
	}
	for _, n := range p.st.State().Nodes {
		if n.Kind == "ssh" {
			nodes = append(nodes, n.ID)
		}
		saved = saved || n.SavedPassword
	}
	var cleared []string
	err := p.st.UpdateConfig(func(c *store.Config) error {
		cleared = nil
		legacyRef := false
		for t, pc := range c.Decision.Providers {
			if strings.HasPrefix(pc.KeyRef, "keychain:") || strings.HasPrefix(pc.KeyRef, "keyfile:") {
				legacyRef = true
				pc.KeyRef = ""
				c.Decision.Providers[t] = pc
				cleared = append(cleared, "the "+t+" decision model's API key")
			}
		}
		slices.Sort(cleared)
		c.SecretsCleared = append(c.SecretsCleared, cleared...)
		if keychainOS == "darwin" && (statErr == nil || legacyRef || saved) {
			for _, pair := range keychainPairs(*c, accounts, nodes) {
				if !slices.Contains(c.KeychainPending, pair) {
					c.KeychainPending = append(c.KeychainPending, pair)
				}
			}
		}
		return nil
	})
	if err != nil {
		p.logf("secrets: the clean setup could not clear the earlier keys (tried again at the next start): %v", err)
		return
	}
	var sshCleared []string
	err = p.st.Update(func(st *store.State) error {
		sshCleared = nil
		for i, n := range st.Nodes {
			if n.SavedPassword {
				st.Nodes[i].SavedPassword = false
				sshCleared = append(sshCleared, "the password of SSH host "+firstNonEmpty(n.Name, n.Address))
			}
		}
		return nil
	})
	if err != nil {
		p.logf("secrets: the clean setup could not clear the saved SSH passwords (tried again at the next start): %v", err)
		return
	}
	if len(sshCleared) > 0 {
		if err := p.st.UpdateConfig(func(c *store.Config) error { c.SecretsCleared = append(c.SecretsCleared, sshCleared...); return nil }); err != nil {
			p.logf("secrets: the notice of what to re-enter was not saved: %v", err)
		}
	}
	for _, c := range append(cleared, sshCleared...) {
		p.logf("secrets: cleared %s: re-enter it under Settings › Environment (an SSH password at the host's next connect)", c)
	}
	if err := os.RemoveAll(keysDir); err != nil {
		p.logf("secrets: the earlier key files in %s were not removed: %v", keysDir, err)
	}
	var left []store.KeychainItem
	for _, it := range p.st.Config().KeychainPending {
		if err := secrets.DeleteKeychainItem(it.Service, it.Account); err != nil {
			p.logf("secrets: the Keychain item %s / %s was not deleted (tried again at the next start): %v", it.Service, it.Account, err)
			left = append(left, it)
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

// keychainPairs is every (service, account) the clean setup deletes: provider-<type> for every
// provider type there ever was and every type in config, any account a keychain: key named, and each
// SSH host's id. Fixed names and this store's config only: nothing is found by searching the Keychain.
func keychainPairs(c store.Config, accounts, nodes []string) []store.KeychainItem {
	var out []store.KeychainItem
	seen := map[store.KeychainItem]bool{}
	add := func(service, account string) {
		k := store.KeychainItem{Service: service, Account: account}
		if account != "" && !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	types := slices.Clone(keychainProviderTypes)
	for t := range c.Decision.Providers {
		types = append(types, t)
	}
	slices.Sort(types)
	for _, t := range types {
		add(keychainService, "provider-"+t)
	}
	for _, a := range accounts {
		add(keychainService, a)
	}
	for _, id := range nodes {
		add(sshKeychainService, id)
	}
	return out
}
