package pool

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nduwork/pengupool-ai/internal/harness"
	"github.com/nduwork/pengupool-ai/internal/protocol"
	"github.com/nduwork/pengupool-ai/internal/store"
)

// Helpers read their skills from one clone per repository, <store>/helper-repos/<owner>/<repo>, always on
// main and read-only; a helper's skill folder is a folder of it (agents/<group>/<name>), read by path.
// Every helper session runs in a folder of its own, <store>/tmp/<session>, which its agent may write
// (Claude Code keeps .claude/settings.local.json in its working directory); its scratch files go to the
// system temp folder (ensureTemp). Nothing a helper does writes into a clone.

// helperBranch is the only branch PenguPool installs helpers from (owner, 2026-12-03: "only use main branch").
const helperBranch = "main"

// helperTempKeep is how long a stopped helper session's folder, and a folder of files the migration
// moved out of an old clone, are kept (owner, 2026-12-03: 7 days). A running session's is never removed.
const helperTempKeep = 7 * 24 * time.Hour

// orphanTempKeep is how long a folder under <store>/tmp that no session names is kept: one being made
// for a session that is still starting is younger.
const orphanTempKeep = time.Hour

func (p *Pool) repoClonesDir() string { return filepath.Join(p.st.Dir(), "helper-repos") }

func (p *Pool) helperTempDir() string { return filepath.Join(p.st.Dir(), "tmp") }

// helperCwd is a helper session's working folder, <store>/tmp/<session>.
func (p *Pool) helperCwd(id string) string { return filepath.Join(p.helperTempDir(), id) }

// ensureHelperCwd makes a helper session's folder, private to the owner, and returns it.
func (p *Pool) ensureHelperCwd(id string) (string, error) {
	dir := p.helperCwd(id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

// repoCloneDir is where a repository's helper clone lives: helper-repos/<owner>/<repo>, from its origin.
func (p *Pool) repoCloneDir(url string) (string, error) {
	parts := strings.Split(normRemote(url), "/")
	if len(parts) < 2 {
		return "", invalid("%s is not a host/owner/repository Git URL", url)
	}
	owner, repo := slug(parts[len(parts)-2]), slug(parts[len(parts)-1])
	if owner == "" || repo == "" {
		return "", invalid("%s is not a host/owner/repository Git URL", url)
	}
	h := sha256.Sum256([]byte(normRemote(url))) // host, owner and repository exactly: slugs alone collide (my.repo, my-repo)
	return filepath.Join(p.repoClonesDir(), owner, repo+"-"+hex.EncodeToString(h[:4])), nil
}

// repoCloneRoot is the helper clone holding path, helper-repos/<owner>/<repo>, read from the path alone
// (the helper's folder may be gone after a pull), or "".
func (p *Pool) repoCloneRoot(path string) string {
	rel, err := filepath.Rel(p.repoClonesDir(), path)
	if err != nil || !filepath.IsLocal(rel) {
		return ""
	}
	parts := strings.SplitN(rel, string(filepath.Separator), 3)
	if len(parts) < 2 {
		return ""
	}
	return filepath.Join(p.repoClonesDir(), parts[0], parts[1])
}

// inRepoClones: path is in one of PenguPool's helper repository clones.
func (p *Pool) inRepoClones(path string) bool { return within(path, p.repoClonesDir()) }

// ensureRepoClone returns the repository's helper clone, cloning it on main when it is not there yet.
// A repository with no main branch is refused, and its clone removed.
func (p *Pool) ensureRepoClone(ctx context.Context, url string) (string, error) {
	dir, err := p.repoCloneDir(url)
	if err != nil {
		return "", err
	}
	p.repoMu.Lock()
	defer p.repoMu.Unlock()
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		if origin, _ := p.gitIn(ctx, dir, "remote", "get-url", "origin"); normRemote(origin) != normRemote(url) {
			return "", conflict("%s is a clone of %s, not %s", dir, origin, url)
		}
		return dir, nil
	}
	if _, err := p.clone(ctx, url, dir); err != nil {
		return "", err
	}
	if _, err := p.gitIn(ctx, dir, "-c", "advice.detachedHead=false", "checkout", "-q", "-B", helperBranch, "origin/"+helperBranch, "--"); err != nil {
		os.RemoveAll(dir)
		return "", invalid("%s has no %s branch; PenguPool installs helpers from %s only", url, helperBranch, helperBranch)
	}
	return dir, nil
}

// pullRepoClone brings a helper clone to the latest main: one fast-forward for every helper in it. A clone
// that cannot fast-forward (local commits, a replaced history) or has changes is left as it is, and why
// is returned. It reports whether HEAD moved.
func (p *Pool) pullRepoClone(ctx context.Context, dir string) (bool, error) {
	if ch, err := p.gitIn(ctx, dir, "status", "--porcelain", "--untracked-files=no"); err != nil {
		return false, err
	} else if strings.TrimSpace(ch) != "" {
		return false, errors.New("it has local changes")
	}
	was, _ := p.gitIn(ctx, dir, "rev-parse", "HEAD")
	if _, err := p.ghGit(ctx, dir, "fetch", "-q", "origin", helperBranch); err != nil {
		return false, err
	}
	if _, err := p.gitIn(ctx, dir, "checkout", "-q", helperBranch, "--"); err != nil {
		return false, err
	}
	if _, err := p.gitIn(ctx, dir, "merge", "-q", "--ff-only", "origin/"+helperBranch); err != nil {
		return false, fmt.Errorf("it cannot fast-forward to origin/%s", helperBranch)
	}
	now, _ := p.gitIn(ctx, dir, "rev-parse", "HEAD")
	return now != was, nil
}

// pullRepoClones fast-forwards every helper clone some helper uses, once each. Failures are returned by
// clone, for the Helper hub.
func (p *Pool) pullRepoClones(ctx context.Context) (moved []string, failed map[string]string) {
	failed = map[string]string{}
	seen := map[string]bool{}
	for _, sk := range p.st.State().Domain.Skills {
		if sk.Source != "git" || !p.inRepoClones(sk.Path) {
			continue
		}
		root := p.repoCloneRoot(sk.Path)
		if root == "" || seen[root] {
			continue
		}
		seen[root] = true
		ok, err := p.pullRepoClone(ctx, root)
		switch {
		case err != nil:
			failed[root] = err.Error()
			p.logf("pool: library sync: %s: %v", root, err)
		case ok:
			moved = append(moved, root)
			p.logf("pool: library sync: %s is at the latest %s", root, helperBranch)
		}
	}
	return moved, failed
}

// helperScratchKey is the system-temp folder a session's scratch files go in: its team's, or, for a
// helper started on its own, one of this store's (two stores never share it; see sweepScratch).
func (p *Pool) helperScratchKey(team, skill string) string {
	if team != "" || skill == "" {
		return team
	}
	h := sha256.Sum256([]byte(realPath(p.st.Dir())))
	return "helpers-" + hex.EncodeToString(h[:4])
}

// ---- migration -------------------------------------------------------------------------------------

// migrateHelperClones moves helpers off the per-helper clones earlier versions made under
// <store>/skills/<group>/<name>: each helper points at its folder in its repository's clone on main;
// files a helper wrote into its old clone move, never deleted, to the folder of the last session that
// worked there (or tmp/migrated-<helper>); that session works in its own folder from now on, with its
// Claude transcript copied so it resumes; and an old clone with nothing left in it is removed. A helper
// with a session running is left for the next start. Runs under syncMu with the clones writable.
func (p *Pool) migrateHelperClones(ctx context.Context) []string {
	var notes []string
	old := filepath.Join(p.st.Dir(), "skills")
	byRoot := map[string][]protocol.Skill{}
	for _, sk := range p.st.State().Domain.Skills {
		if sk.Source != "git" || !within(sk.Path, old) {
			continue
		}
		if root, own := p.ownClone(ctx, sk.Path); own {
			byRoot[root] = append(byRoot[root], sk)
		}
	}
	roots := make([]string, 0, len(byRoot))
	for r := range byRoot {
		roots = append(roots, r)
	}
	slices.Sort(roots)
	for _, root := range roots {
		if note := p.migrateClone(ctx, root, byRoot[root]); note != "" {
			notes = append(notes, note)
			p.logf("pool: helper migration: %s", note)
		}
	}
	// A session an earlier pass could not move (its conversation not copied) though its helper moved.
	// Running, it stays and says so; moved, the files it wrote in the old clone follow it.
	for _, s := range p.st.State().Sessions {
		if s.SkillID == "" || !within(s.Cwd, old) || slices.ContainsFunc(roots, func(r string) bool { return within(s.Cwd, r) }) {
			continue
		}
		if s.State == "running" {
			notes = append(notes, cwdNote(s, errors.New("it is still running")))
			continue
		}
		root, own := p.ownClone(ctx, s.Cwd)
		// The files go with the session migrateClone chose for them, with the folder it stripped then
		// (the helper's path may have moved since): another session moving first leaves them alone, and
		// their session stays with them while another session there still runs.
		owner, strip, busy := p.filesOwner(ctx, root, s)
		if own && within(root, old) && owner == s.ID && busy != "" {
			notes = append(notes, cwdNote(s, fmt.Errorf("its files wait for %s, still running there", busy)))
			continue
		}
		if err := p.moveSessionCwd(s); err != nil {
			notes = append(notes, cwdNote(s, err))
			continue
		}
		if own && within(root, old) && owner == s.ID {
			if left := p.moveHelperFiles(ctx, root, p.helperCwd(s.ID), strip); left != "" {
				notes = append(notes, left)
			} else {
				_ = os.Remove(filesOwnerPath(root))
				keepHelperTemp(p.helperCwd(s.ID))
			}
		}
	}
	return append(notes, p.retryFilesMoves(ctx, old, roots)...)
}

// retryFilesMoves moves the files of an old clone whose recorded owner has already left it (the move
// of its files failed after the session moved): the session no longer leads a pass there, the record does.
// The clones done this pass (done) wait for the next.
func (p *Pool) retryFilesMoves(ctx context.Context, old string, done []string) (notes []string) {
	recs, _ := filepath.Glob(filepath.Join(old, "*", ".git", "pengupool-files-owner"))
	deeper, _ := filepath.Glob(filepath.Join(old, "*", "*", ".git", "pengupool-files-owner"))
	for _, rec := range append(recs, deeper...) {
		root := filepath.Dir(filepath.Dir(rec))
		owner, strip, ok := readFilesOwner(root)
		if !ok || slices.Contains(done, root) {
			continue
		}
		s, found := p.session(owner)
		if !found || s.Cwd == "" || within(s.Cwd, root) || s.State == "running" || p.isStarting(s.ID) {
			continue // still there (the passes above), gone, or at work: a later Refresh
		}
		if _, _, busy := p.filesOwner(ctx, root, s); busy != "" {
			continue
		}
		if left := p.moveHelperFiles(ctx, root, p.helperCwd(s.ID), strip); left != "" {
			notes = append(notes, left)
		} else {
			_ = os.Remove(rec)
			keepHelperTemp(p.helperCwd(s.ID))
		}
	}
	return notes
}

func (p *Pool) migrateClone(ctx context.Context, root string, skills []protocol.Skill) string {
	st := p.st.State()
	for _, s := range st.Sessions {
		if s.State == "running" && within(s.Cwd, root) {
			return "" // the next start moves it
		}
	}
	origin, err := p.gitIn(ctx, root, "remote", "get-url", "origin")
	if err != nil {
		return fmt.Sprintf("left %s: it has no origin to clone again", root)
	}
	clone, err := p.ensureRepoClone(ctx, origin)
	if err != nil {
		return fmt.Sprintf("left %s: %v", root, err)
	}
	for _, sk := range skills {
		sub := strings.TrimPrefix(subdirKey(ctx, sk.Path), "/")
		to := filepath.Join(clone, filepath.FromSlash(sub))
		if fi, err := os.Stat(to); err != nil || !fi.IsDir() {
			return fmt.Sprintf("left %s: %s has no folder %s on %s", root, origin, sub, helperBranch)
		}
		var was, now string
		if err := p.update(func(st *store.State) error {
			s := findSkill(&st.Domain, sk.ID)
			if s == nil || s.Path != sk.Path {
				return conflict("%s changed during the migration", sk.Name)
			}
			was = agentOf(*s)
			s.Path, s.Key, s.Commit = to, agentKey(ctx, to), headCommit(clone)
			now = agentOf(*s)
			return nil
		}); err != nil {
			return fmt.Sprintf("left %s: %v", root, err)
		}
		if err := p.rekey(was, now); err != nil {
			p.logf("pool: helper migration: %s: %v", sk.Name, err)
		}
		if _, err := p.skillRescan(ctx, idIn{ID: sk.ID}); err != nil {
			p.logf("pool: helper migration: %s: rescan: %v", sk.Name, err)
		}
	}
	// The sessions that worked in the old clone, latest first: the files go to the latest one's folder.
	var moved []store.Session
	for _, s := range st.Sessions {
		if s.SkillID != "" && within(s.Cwd, root) {
			moved = append(moved, s)
		}
	}
	slices.SortFunc(moved, func(a, b store.Session) int { return b.StartedAt.Compare(a.StartedAt) })
	dest := filepath.Join(p.helperTempDir(), "migrated-"+slug(skills[0].Name))
	if len(moved) > 0 {
		dest = p.helperCwd(moved[0].ID)
	}
	strip := ""
	if len(skills) == 1 { // what a helper wrote from its folder lands at the same place in its own folder
		strip = strings.TrimPrefix(subdirKey(ctx, skills[0].Path), "/")
	}
	// The sessions move first: when the one the files go to can't, they stay with it in the old clone,
	// where a resume finds them, and follow it when a later pass moves it.
	var notes []string
	// A session starting there works with the files, as a running one would: they stay, and so does the
	// session they go to, or they would be left behind with no session to follow. Any session starting
	// there but the latest keeps the latest back; the latest's own start is moveSessionCwd's to judge, so
	// a start that fails meanwhile lets it move, and the files go with it.
	starting := ""
	if len(moved) > 0 {
		starting = p.startingOf(root, moved[0].ID)
	}
	stay := len(moved) == 0 && p.startingOf(root, "") != ""
	if p.testAfterStartingCheck != nil {
		p.testAfterStartingCheck()
	}
	for i, s := range moved {
		if i == 0 && starting != "" {
			name := starting
			if j := slices.IndexFunc(moved, func(o store.Session) bool { return o.ID == starting }); j >= 0 {
				name = moved[j].Name
			}
			notes = append(notes, cwdNote(s, fmt.Errorf("its files wait for %s, still running there", name)))
			stay = true
			continue
		}
		if err := p.moveSessionCwd(s); err != nil {
			notes = append(notes, cwdNote(s, err))
			stay = stay || i == 0
		}
	}
	left := ""
	if !stay {
		// Recorded first: if the move fails, the session has left the old clone and only the record
		// leads a later pass (retryFilesMoves) to the files.
		recorded := len(moved) > 0 && os.WriteFile(filesOwnerPath(root), []byte(moved[0].ID+"\n"+strip+"\n"), 0o600) == nil
		if left = p.moveHelperFiles(ctx, root, dest, strip); left == "" && recorded {
			_ = os.Remove(filesOwnerPath(root))
		}
	} else if len(moved) == 0 {
		// only a new session starting there: the files stay, and follow the latest session at a later pass
	} else if err := os.WriteFile(filesOwnerPath(root), []byte(moved[0].ID+"\n"+strip+"\n"), 0o600); err != nil {
		p.logf("pool: helper migration: %s: %v", root, err)
	}
	keepHelperTemp(dest)
	if len(notes) > 0 {
		left = strings.Join(append(notes, left), "\n")
		left = strings.TrimSuffix(left, "\n")
	}
	if left != "" {
		return left // kept, with any session that could not move: its cwd stays there until it does
	}
	if p.ownersWork(ctx, root) {
		return "" // kept: the clean-up names it on every scan (dropOrphans, keptNote)
	}
	for _, s := range p.st.State().Sessions { // now, not the snapshot above: one may have started since
		if within(s.Cwd, root) {
			return "" // kept: a session (a plain one, or one started meanwhile) still works there; dropOrphans keeps it too
		}
	}
	p.startMu.Lock()
	defer p.startMu.Unlock()
	if p.startingOf(root, "") != "" {
		return "" // kept: a session is starting there, not yet recorded running
	}
	if err := os.RemoveAll(root); err != nil {
		return fmt.Sprintf("left %s: %v", root, err)
	}
	removeIfEmpty(filepath.Dir(root))
	p.logf("pool: helper migration: removed %s; its helpers read %s", root, clone)
	return ""
}

// moveHelperFiles renames every untracked and ignored entry of an old clone (what a helper wrote there)
// into dest at the same relative path, less strip (the helper's folder in the clone, where it worked); a
// name already taken gets a -1, -2… suffix. Nothing is deleted. It returns why something was left, or "".
func (p *Pool) moveHelperFiles(ctx context.Context, root, dest, strip string) string {
	out, err := p.gitIn(ctx, root, "status", "--porcelain", "-z", "--ignored", "--untracked-files=normal")
	if err != nil {
		return fmt.Sprintf("left %s: git cannot read it: %v", root, err)
	}
	for _, e := range strings.Split(out, "\x00") {
		if len(e) < 4 || (e[:3] != "?? " && e[:3] != "!! ") {
			continue
		}
		rel := filepath.FromSlash(strings.TrimSuffix(e[3:], "/"))
		if !filepath.IsLocal(rel) {
			continue
		}
		at := rel
		if strip != "" {
			if r, ok := strings.CutPrefix(rel, filepath.FromSlash(strip)+string(filepath.Separator)); ok {
				at = r
			}
		}
		to := filepath.Join(dest, at)
		for i := 1; ; i++ {
			if _, err := os.Lstat(to); err != nil {
				break
			}
			to = fmt.Sprintf("%s-%d", filepath.Join(dest, at), i)
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			return fmt.Sprintf("left %s: %v", root, err)
		}
		if err := os.Rename(filepath.Join(root, rel), to); err != nil {
			return fmt.Sprintf("left %s: moving %s: %v", root, rel, err)
		}
		p.logf("pool: helper migration: moved %s to %s", filepath.Join(root, rel), to)
	}
	return ""
}

// filesOwnerPath records, in an old clone's .git (never a file of the clone), which session the helper's
// files wait for and the folder to strip from them, when migrateClone could not move that session.
func filesOwnerPath(root string) string { return filepath.Join(root, ".git", "pengupool-files-owner") }

// filesOwner is the session the files in an old clone wait for, and the folder to strip: the record
// migrateClone left, or, without one (it could not be written), the latest session still in the clone
// with its helper's current folder. busy names another session still running there: it works with the
// files, so they (and their owner) wait for it.
func (p *Pool) filesOwner(ctx context.Context, root string, s store.Session) (owner, strip, busy string) {
	var latest store.Session
	for _, o := range p.st.State().Sessions {
		if !within(o.Cwd, root) {
			continue
		}
		if o.ID != s.ID && (o.State == "running" || p.isStarting(o.ID)) {
			busy = o.Name // a plain session too: it works with the files there
		}
		if o.SkillID == "" {
			continue
		}
		if latest.ID == "" || o.StartedAt.After(latest.StartedAt) {
			latest = o
		}
	}
	if busy == "" {
		busy = p.startingOf(root, s.ID) // a new session no record names yet
	}
	if owner, strip, ok := readFilesOwner(root); ok {
		return owner, strip, busy
	}
	d := p.st.State().Domain
	if sk := findSkill(&d, latest.SkillID); sk != nil {
		strip = strings.TrimPrefix(subdirKey(ctx, sk.Path), "/")
	}
	return latest.ID, strip, busy
}

func readFilesOwner(root string) (owner, strip string, ok bool) {
	b, err := os.ReadFile(filesOwnerPath(root))
	if err != nil {
		return "", "", false
	}
	owner, strip, _ = strings.Cut(strings.TrimSuffix(string(b), "\n"), "\n")
	return owner, strip, owner != ""
}

// cwdNote is the Helper hub's line for a session moveSessionCwd could not move.
func cwdNote(s store.Session, err error) string {
	return fmt.Sprintf("PenguPool did not move %s to its own folder: %v. It tries again at the next Refresh.", s.Name, err)
}

// moveSessionCwd gives a helper session that worked in an old clone its own folder, and copies (never
// moves) its Claude transcript to that folder's project, so a resume still finds it.
func (p *Pool) moveSessionCwd(s store.Session) error {
	cwd, err := p.ensureHelperCwd(s.ID)
	if err != nil {
		p.logf("pool: helper migration: %s: %v", s.Name, err)
		return errors.New("it can't make its folder")
	}
	if s.Harness == harness.Claude && s.ConvID != "" && filepath.IsLocal(s.ConvID+".jsonl") {
		if home, err := os.UserHomeDir(); err == nil {
			name := s.ConvID + ".jsonl"
			if err := copyOver(filepath.Join(harness.ClaudeProjectDir(home, s.Cwd), name), filepath.Join(harness.ClaudeProjectDir(home, cwd), name)); err != nil {
				p.logf("pool: helper migration: %s: transcript: %v", s.Name, err)
				return errors.New("it can't copy its conversation file") // it stays where it is; the next pass tries again
			}
		}
	}
	return p.update(func(st *store.State) error {
		if i := sessionIndex(st, s.ID); i >= 0 && st.Sessions[i].Cwd == s.Cwd {
			// Now, not the caller's snapshot: a Restore or resume during the clone may have started it in
			// the old clone, and a running agent's folder never moves (nor does the clone go under it).
			if p.isStarting(s.ID) || st.Sessions[i].State == "running" {
				return errors.New("it is still running")
			}
			st.Sessions[i].Cwd, st.Sessions[i].Branch = cwd, ""
		}
		return nil
	})
}

// keepHelperTemp dates dest now, so the files just moved into it are kept helperTempKeep from the
// migration, however long ago its session ended.
func keepHelperTemp(dest string) {
	if _, err := os.Stat(dest); err == nil {
		_ = os.Chtimes(dest, time.Now(), time.Now())
	}
}

// startMark is one spawn's entry in Pool.starting: the session and the folder it starts in.
type startMark struct{ id, cwd, name string }

// startingOf names a session other than except starting (see Pool.starting) in root or below it, or "".
func (p *Pool) startingOf(root, except string) string {
	found := ""
	p.starting.Range(func(k, _ any) bool {
		if m := k.(*startMark); m.id != except && within(m.cwd, root) {
			found = m.id
		}
		return found == ""
	})
	return found
}

// isStarting reports whether a spawn of session id is under way.
func (p *Pool) isStarting(id string) bool {
	found := false
	p.starting.Range(func(k, _ any) bool {
		found = k.(*startMark).id == id
		return !found
	})
	return found
}

// copyOver copies src to dst, replacing whatever dst holds in one rename; a missing src is no error. The
// session still works from src: a copy an earlier, unfinished move left at dst (refused as the session
// was running, say) misses what it has written since, so every move copies afresh.
func copyOver(src, dst string) error {
	in, err := os.Open(src)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	out, err := os.CreateTemp(filepath.Dir(dst), filepath.Base(dst)+".tmp-*")
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(out.Name())
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(out.Name())
		return err
	}
	if err := os.Rename(out.Name(), dst); err != nil {
		os.Remove(out.Name())
		return err
	}
	return nil
}

// keptNote is the Helper hub's line for a clone the clean-up kept because it holds the owner's work
// (ownersWorkFound's findings, one a line).
func keptNote(dir, found string) string {
	var items []string
	for _, l := range strings.Split(found, "\n") {
		if f := strings.Fields(l); len(f) >= 2 && len(f[0]) <= 2 && strings.Trim(f[0], "MADRCU?!") == "" {
			l = strings.Join(f[1:], " ") // a git status code
		}
		items = append(items, l)
	}
	them := "them"
	if len(items) == 1 {
		them = "it"
	}
	return fmt.Sprintf("PenguPool kept %s: it can't move %s. Move or delete %s yourself, then Refresh.", dir, strings.Join(items, ", "), them)
}

// ---- cleanup ---------------------------------------------------------------------------------------

// cleanHelperTemp removes what helper sessions leave once nobody can need it: a session's
// <store>/tmp/<id> helperTempKeep after it stopped (never while it runs), a folder there no session
// names (after orphanTempKeep), a migrated-<helper> folder helperTempKeep after the migration, and the
// system-temp scratch folders of sessions this store no longer has.
func (p *Pool) cleanHelperTemp(now time.Time) {
	st := p.st.State()
	byID := map[string]store.Session{}
	for _, s := range st.Sessions {
		byID[s.ID] = s
	}
	ents, _ := os.ReadDir(p.helperTempDir())
	for _, e := range ents {
		dir := filepath.Join(p.helperTempDir(), e.Name())
		fi, err := os.Lstat(dir)
		if err != nil || !fi.IsDir() {
			continue
		}
		s, ok := byID[e.Name()]
		var due bool
		switch {
		case ok && s.State == "running":
			due = false
		case ok:
			end := s.EndedAt // or later: the folder's time, which a migration into it sets
			if fi.ModTime().After(end) {
				end = fi.ModTime()
			}
			due = now.Sub(end) >= helperTempKeep
		case strings.HasPrefix(e.Name(), "migrated-"):
			due = now.Sub(fi.ModTime()) >= helperTempKeep
		default:
			due = now.Sub(fi.ModTime()) >= orphanTempKeep
		}
		if due && os.RemoveAll(dir) == nil {
			p.logf("pool: cleanup: removed %s", dir)
		}
	}
	p.sweepScratch(st)
}

// sweepScratch removes the system-temp scratch folders (ensureTemp) of sessions this store no longer
// has: only in its teams' folders and its own helpers- folder, so another store's are never touched.
func (p *Pool) sweepScratch(st store.State) {
	has := map[string]bool{}
	for _, s := range st.Sessions {
		has[s.ID] = true
	}
	keys := []string{p.helperScratchKey("", "x")}
	for _, t := range st.Domain.Teams {
		keys = append(keys, t.ID)
	}
	for _, k := range keys {
		dir := filepath.Join(tempRoot, k)
		ents, _ := os.ReadDir(dir)
		for _, e := range ents {
			sub := filepath.Join(dir, e.Name())
			if fi, err := os.Lstat(sub); err != nil || !fi.IsDir() || has[e.Name()] {
				continue
			}
			if os.RemoveAll(sub) == nil {
				p.logf("pool: cleanup: removed %s", sub)
			}
		}
	}
}

// removeTeamScratch removes a deleted team's system-temp folder, keeping a session's folder this store
// still has (a lead outlives its team).
func (p *Pool) removeTeamScratch(team string) {
	if team == "" || !filepath.IsLocal(team) {
		return
	}
	has := map[string]bool{}
	for _, s := range p.st.State().Sessions {
		has[s.ID] = true
	}
	dir := filepath.Join(tempRoot, team)
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if !has[e.Name()] {
			os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}
	removeIfEmpty(dir)
}

// cleanupLoop runs cleanHelperTemp at start and once a day.
func (p *Pool) cleanupLoop(ctx context.Context) {
	p.cleanHelperTemp(time.Now())
	t := time.NewTicker(24 * time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			p.cleanHelperTemp(time.Now())
		}
	}
}
