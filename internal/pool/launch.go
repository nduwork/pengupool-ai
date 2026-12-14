package pool

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/nduwork/pengupool-ai/internal/harness"
	"github.com/nduwork/pengupool-ai/internal/hub"
	"github.com/nduwork/pengupool-ai/internal/protocol"
	"github.com/nduwork/pengupool-ai/internal/store"
)

type sourceIn struct {
	Kind   string `json:"kind"` // local | clone | repo | worktree (a new worktree of the repository at Path)
	Path   string `json:"path,omitempty"`
	URL    string `json:"url,omitempty"`
	Dest   string `json:"dest,omitempty"`
	RepoID string `json:"repo_id,omitempty"`

	// worktree: Branch is made from From (empty: the repository's HEAD) when NewBranch, else checked out.
	Branch    string `json:"branch,omitempty"`
	NewBranch bool   `json:"new_branch,omitempty"`
	From      string `json:"from,omitempty"`
}

type launchIn struct {
	Name    string   `json:"name"`
	Harness string   `json:"harness"`
	Command []string `json:"command,omitempty"`
	Model   string   `json:"model,omitempty"`
	Via     string   `json:"via,omitempty"` // "ollama": Claude Code through `ollama launch claude`
	Source  sourceIn `json:"source"`
	SkillID string   `json:"skill_id,omitempty"` // a helper from the Skill library: it takes no source (launchHelper)
	Cols    int      `json:"cols,omitempty"`
	Rows    int      `json:"rows,omitempty"`
	// SameFolder: the owner saw that another live session works in this folder and starts anyway
	// (a second session that only reads, say). Without it such a launch answers workspace_busy.
	SameFolder bool `json:"same_folder,omitempty"`
}

// launch starts a main session from a local directory, a clone, or a registered repository.
// The session is not part of a team; a team is formed from a task or by adding sessions.
func (p *Pool) launch(ctx context.Context, in launchIn) (any, error) {
	// A PenguPool session is always an agent runtime; plain terminals belong in the user's terminal app.
	if in.Harness == "" {
		in.Harness = harness.Claude
	}
	if err := harness.Dropped(in.Harness); err != nil {
		return nil, invalid("%v", err)
	}
	if !harness.IsAgent(in.Harness) {
		return nil, invalid("a PenguPool session runs an agent (%s), not %q", agentIDs(), in.Harness)
	}
	if in.SkillID != "" {
		return p.launchHelper(ctx, in)
	}
	repo, err := p.resolveSource(ctx, in.Source)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = p.uniqueName(repo.Name + "-" + in.Harness)
	}
	id, cwd, trust := protocol.NewID(), repo.Path, ""
	if in.Source.Kind != "worktree" && !in.SameFolder {
		if other := p.busyFolder(cwd); other != "" {
			return nil, protocol.Errorf(protocol.CodeWorkspaceBusy, "%s is already working in this folder; two agents editing one folder can overwrite each other's changes", other)
		}
	}
	if in.Source.Kind == "worktree" {
		if cwd, err = p.addWorktree(ctx, repo, in.Source, name, id); err != nil {
			return nil, err
		}
		trust = repo.Path
	}
	s, err := p.spawn(ctx, spawnReq{
		ID: id, Name: name, Harness: in.Harness, Command: in.Command, Model: in.Model, Via: in.Via,
		Cwd: cwd, TrustFrom: trust, Cols: in.Cols, Rows: in.Rows,
	})
	if err != nil {
		// The worktree this launch just made goes with it, and so does its new branch while that has
		// nothing of its own (safe -d: a branch from a From that HEAD does not contain stays). Any
		// pretrust entry for the folder stays in the agent's list: harmless, as the folder is gone.
		if trust != "" {
			_ = removeWorktree(p.childEnv(), repo.Path, cwd, map[bool]string{true: in.Source.Branch}[in.Source.NewBranch], true)
		}
		return nil, err
	}
	return s.View(), nil
}

// busyFolder names a session running in exactly this folder, or one starting there (its spawn is under
// way: a session counts as running only after its worker's handshake), or "".
// ponytail: two launches within the same few milliseconds both pass; a lock per folder if that matters.
func (p *Pool) busyFolder(cwd string) string {
	for _, s := range p.st.State().Sessions {
		if s.State == "running" && samePath(s.Cwd, cwd) {
			return s.Name
		}
	}
	found := ""
	p.starting.Range(func(k, _ any) bool {
		if m := k.(*startMark); samePath(m.cwd, cwd) {
			found = cmp.Or(m.name, m.id)
		}
		return found == ""
	})
	return found
}

// addWorktree makes a new session's worktree in PenguPool's own folder, so the repository's folder
// gets no siblings: on a new branch from src.From (the repository's HEAD when empty), or on an
// existing branch no other worktree has checked out. git's own refusal is the error. Both start from
// one of the repository's own local branches: the folder is pretrusted when the repository is, so it
// must not start from a fork's or a remote's commits (and their agent settings) the owner never saw.
func (p *Pool) addWorktree(ctx context.Context, repo protocol.Repo, src sourceIn, name, id string) (string, error) {
	if !repo.Git {
		return "", invalid("%s is not a Git repository", repo.Path)
	}
	local := func(b string) bool {
		return b != "" && !strings.HasPrefix(b, "-") && exec.CommandContext(ctx, "git", "-C", repo.Path, "show-ref", "--verify", "--quiet", "refs/heads/"+b).Run() == nil
	}
	if src.NewBranch && (src.Branch == "" || strings.HasPrefix(src.Branch, "-") || src.From != "" && !local(src.From)) || !src.NewBranch && !local(src.Branch) {
		return "", invalid("choose one of the repository's branches")
	}
	wt := filepath.Join(p.st.Dir(), "worktrees", "sessions", slug(name)+"-"+idTail(id))
	if err := os.MkdirAll(filepath.Dir(wt), 0o755); err != nil {
		return "", err
	}
	args := []string{"-C", repo.Path, "worktree", "add", wt, src.Branch}
	if src.NewBranch {
		args = []string{"-C", repo.Path, "worktree", "add", "-b", src.Branch, wt}
		if src.From != "" {
			args = append(args, src.From)
		}
	}
	add := exec.CommandContext(ctx, "git", args...)
	add.Env = p.childEnv() // a post-checkout hook runs: never with a decision key
	if out, err := add.CombinedOutput(); err != nil {
		return "", invalid("git worktree add: %s", strings.TrimSpace(string(out)))
	}
	return wt, nil
}

type spawnReq struct {
	ID, Name, Harness, Model, Cwd, Resume string
	Effort                                string
	Via                                   string // the launcher it runs through (see ollama.go)
	SkillID                               string // a helper's Skill library entry, loaded for this session only
	TrustFrom                             string // the repository a worktree Cwd was made from (see pretrustFolder)
	Command                               []string
	ReadDirs                              []string // a helper may read these outside its Cwd (see harness.Params)
	TeamID                                string   // a team member's team: it gets a temp folder (ensureTemp)
	Cols, Rows                            int
	Decorate                              func(*store.Session)
}

// spawn builds the harness command and starts a worker.
func (p *Pool) spawn(ctx context.Context, r spawnReq) (store.Session, error) {
	if r.Harness == "" {
		r.Harness = harness.Claude
	}
	if r.ID == "" {
		r.ID = protocol.NewID()
	}
	if r.Cols <= 0 || r.Rows <= 0 {
		r.Cols, r.Rows = 120, 32
	}
	// The hub records a session running only once its worker checks in: until then the helper migration
	// sees it as starting, and moves neither its folder nor the old clone it starts in (moveSessionCwd).
	// Under startMu, so a removal either sees the mark or has finished, and the folder check fails cleanly.
	mark := &startMark{id: r.ID, cwd: r.Cwd, name: r.Name} // one per spawn: two resumes of one session at once each keep their own
	p.starting.Store(mark, true)
	defer p.starting.Delete(mark)
	if err := func() error {
		p.startMu.Lock()
		defer p.startMu.Unlock()
		if r.Cwd == p.helperCwd(r.ID) { // a helper's own folder: made again for a resume after the cleanup removed it
			if _, err := p.ensureHelperCwd(r.ID); err != nil {
				return err
			}
		}
		if st, err := os.Stat(r.Cwd); err != nil || !st.IsDir() {
			return invalid("workspace %s is not a directory", r.Cwd)
		}
		return nil
	}(); err != nil {
		return store.Session{}, err
	}
	saving := ""
	p.saving.Range(func(k, _ any) bool { // a save removes its worktree when it ends: nothing starts there
		if within(r.Cwd, k.(string)) {
			saving = k.(string)
		}
		return saving == ""
	})
	if saving != "" {
		return store.Session{}, conflict("%s is being committed, pushed and removed; wait for that to finish", filepath.Base(saving))
	}
	dec, model, dirs := r.Decorate, r.Model, slices.Clone(r.ReadDirs)
	r.Decorate = func(s *store.Session) { // kept for a restart or a restore
		s.LaunchModel, s.LaunchReadDirs, s.Launched = model, dirs, true
		if dec != nil {
			dec(s)
		}
	}
	tmp := ""
	if r.Harness != harness.Shell {
		var err error
		if tmp, err = ensureTemp(p.helperScratchKey(r.TeamID, r.SkillID), r.ID); err != nil {
			p.logf("pool: no temp folder for %s: %v", r.Name, err)
		}
	}
	if repo := p.skillRepo(r.SkillID); r.Harness == harness.Codex && repo != "" {
		p.linkCodexSkills(r.Cwd, repo)
	}
	if p.testSpawn != nil {
		return p.testSpawn(r)
	}
	if (r.SkillID != "" || r.TrustFrom != "") && r.Resume == "" { // a helper or a worktree starts in a folder PenguPool made: trust it, so no dialog waits for the owner
		if err := pretrustFolder(r.Harness, r.Cwd, r.TrustFrom); err != nil {
			p.logf("pool: trust %s for %s: %v", r.Cwd, r.Harness, err)
		}
	}
	plain := r.Harness == harness.Shell
	wrap := ""
	switch r.Via {
	case "":
	case ViaOllama:
		if r.Harness != harness.Claude {
			return store.Session{}, invalid("only Claude Code runs on Ollama, not %s", r.Harness)
		}
		var err error
		if wrap, err = p.ollamaWrap(ctx); err != nil {
			return store.Session{}, err
		}
		r.Model = "" // Ollama's model, named in the wrap
	default:
		return store.Session{}, invalid("unknown launcher %q", r.Via)
	}
	cmd, env, err := harness.Spec(r.Harness, harness.Params{
		SessionID: r.ID, Name: r.Name, Cwd: r.Cwd, Exe: p.exe, StoreDir: p.st.Dir(), Wrap: wrap,
		Model: r.Model, Effort: r.Effort, Resume: r.Resume, Command: r.Command, Env: p.childEnv(),
		SkillRepo: p.skillRepo(r.SkillID), ReadDirs: appendNonEmpty(slices.Clone(r.ReadDirs), tmp), // the temp folder needs no prompt to write
	})
	if plain {
		env = p.childEnv() // a plain shell is no session: none of the session markers
	}
	if err != nil {
		if strings.HasPrefix(err.Error(), "harness_unavailable") {
			return store.Session{}, protocol.Errorf(protocol.CodeHarnessUnavailable, "%v", err)
		}
		return store.Session{}, invalid("%v", err)
	}
	runlog := p.runLogPath(r.ID, r.Name)
	s, err := p.hub.Spawn(ctx, hub.SpawnSpec{
		ID: r.ID, Name: r.Name, Cwd: r.Cwd, Harness: r.Harness, Command: cmd, Env: env,
		Cols: r.Cols, Rows: r.Rows,
		Decorate: func(s *store.Session) {
			s.RunLog, s.Via = runlog, r.Via
			// Starting until the agent's SessionStart hook says it is up: a first-run dialog (folder
			// trust, login) must never receive a typed team message.
			// A shell in a Git folder shows its branch like an agent there.
			if r.SkillID == "" { // a helper is on no branch: it reads its skills from main
				s.Branch = gitBranch(r.Cwd)
			}
			if !plain {
				s.Status = "starting"
			}
			if r.Decorate != nil {
				r.Decorate(s)
			}
		},
	})
	if err != nil {
		return s, err
	}
	p.logLine(s.ID, fmt.Sprintf("session: started %s in %s", r.Harness, r.Cwd))
	return s, nil
}

// resolveSource registers (or finds) the work repository a launch names.
func (p *Pool) resolveSource(ctx context.Context, src sourceIn) (protocol.Repo, error) {
	switch src.Kind {
	case "repo":
		d := p.st.State().Domain
		if r := findRepo(&d, src.RepoID); r != nil {
			return *r, nil
		}
		return protocol.Repo{}, notFound("no repository %s", src.RepoID)
	case "clone":
		dest, err := p.clone(ctx, src.URL, src.Dest)
		if err != nil {
			return protocol.Repo{}, err
		}
		return p.registerRepo(dest, "clone", src.URL)
	case "local", "", "worktree":
		path, err := absDir(src.Path)
		if err != nil {
			return protocol.Repo{}, err
		}
		return p.registerRepo(path, "local", "")
	}
	return protocol.Repo{}, invalid("unknown source kind %q", src.Kind)
}

func absDir(p string) (string, error) {
	p = strings.TrimSpace(p)
	if strings.HasPrefix(p, "~/") || p == "~" {
		home, _ := os.UserHomeDir()
		p = filepath.Join(home, strings.TrimPrefix(p, "~"))
	}
	if p == "" || !filepath.IsAbs(p) {
		return "", invalid("choose an absolute workspace path")
	}
	p = filepath.Clean(p)
	st, err := os.Stat(p)
	if err != nil {
		return "", protocol.Errorf(protocol.CodeNotFound, "workspace %s: %v", p, err)
	}
	if !st.IsDir() {
		return "", invalid("%s is not a directory", p)
	}
	return p, nil
}

var scpLike = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9.-]+:[^-].*$`)

// clone runs git clone with structured arguments and no prompts into a destination that must not
// exist yet.
func (p *Pool) clone(ctx context.Context, raw, dest string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, "-") {
		return "", invalid("a clone needs a Git URL that does not start with '-'")
	}
	if !scpLike.MatchString(raw) {
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "https" && u.Scheme != "ssh" && u.Scheme != "git") || u.Host == "" {
			return "", invalid("only https, ssh and git URLs can be cloned")
		}
	}
	dest = strings.TrimSpace(dest)
	if strings.HasPrefix(dest, "~/") {
		home, _ := os.UserHomeDir()
		dest = filepath.Join(home, dest[2:])
	}
	if dest == "" || !filepath.IsAbs(dest) {
		return "", invalid("a clone needs an absolute destination path")
	}
	if _, err := os.Lstat(dest); err == nil {
		return "", conflict("destination %s already exists; PenguPool never overwrites it", dest)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	args := []string{"clone", "--", raw, dest}
	if _, isGH := githubSlug(raw); isGH {
		// Private GitHub repositories clone with the signed-in account, for this command only.
		args = append(p.ghCred(), args...)
	}
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = append(p.hostEnv(), // the host's own clone: its GitHub token, never a decision key
		"GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never", "GIT_ASKPASS=", "SSH_ASKPASS=",
		"GIT_SSH_COMMAND=ssh -oBatchMode=yes")
	if out, err := cmd.CombinedOutput(); err != nil {
		os.RemoveAll(dest) // only what this clone created: dest did not exist before
		return "", protocol.Errorf(protocol.CodeUnavailable, "git clone failed: %s", strings.TrimSpace(string(out)))
	}
	if _, isGH := githubSlug(raw); isGH {
		p.useGHCredentials(ctx, dest)
	}
	return dest, nil
}

func (p *Pool) registerRepo(path, kind, u string) (protocol.Repo, error) {
	var out protocol.Repo
	err := p.update(func(st *store.State) error {
		for _, r := range st.Domain.Repos {
			if r.Path == path {
				out = r
				return nil
			}
		}
		out = protocol.Repo{
			ID: protocol.NewID(), Name: filepath.Base(path), Path: path, Kind: kind, URL: u,
			Git: isGit(path), NodeID: st.NodeID, CreatedAt: now(),
		}
		st.Domain.Repos = append(st.Domain.Repos, out)
		return nil
	})
	return out, err
}

type repoAddIn struct {
	Path string `json:"path"`
	URL  string `json:"url,omitempty"`
	Dest string `json:"dest,omitempty"`
}

func (p *Pool) repoAdd(ctx context.Context, in repoAddIn) (any, error) {
	if in.URL != "" {
		return p.resolveSource(ctx, sourceIn{Kind: "clone", URL: in.URL, Dest: in.Dest})
	}
	return p.resolveSource(ctx, sourceIn{Kind: "local", Path: in.Path})
}

type idIn struct {
	ID string `json:"id"`
}

func (p *Pool) repoRemove(_ context.Context, in idIn) (any, error) {
	return nil, p.update(func(st *store.State) error {
		for _, t := range st.Domain.Teams {
			if t.RepoID == in.ID && t.State == "active" {
				return conflict("team %s still works in this repository", t.Name)
			}
		}
		out := st.Domain.Repos[:0]
		for _, r := range st.Domain.Repos {
			if r.ID != in.ID {
				out = append(out, r)
			}
		}
		st.Domain.Repos = out
		return nil // the directory itself is never touched
	})
}

type sessionIn struct {
	SessionID string `json:"session_id"`
}

// resume starts an ended agent session again under the same domain id: from its saved conversation, or
// fresh in the same place when it has none.
func (p *Pool) resume(ctx context.Context, in sessionIn) (any, error) {
	s, ok := p.session(in.SessionID)
	if !ok {
		return nil, notFound("no session %s", in.SessionID)
	}
	if s.State == "running" {
		return nil, conflict("session %s is still running", s.Name)
	}
	if err := p.canRelaunch(s); err != nil {
		return nil, err
	}
	return p.relaunch(ctx, s, resumeIDOf(s))
}

// resumeIDOf is what the agent resumes s from: its conversation id, or OMP's and pi's session file.
// "" when there is nothing to resume: no id was recorded, or the recorded transcript is not on disk
// (an agent reports its id at start but saves the conversation only after its first prompt).
func resumeIDOf(s store.Session) string {
	if s.Transcript != "" {
		if _, err := os.Stat(s.Transcript); errors.Is(err, fs.ErrNotExist) {
			return ""
		}
	}
	if (s.Harness == harness.OMP || s.Harness == harness.Pi) && s.Transcript != "" {
		return s.Transcript
	}
	return s.ConvID
}

// canRelaunch is every reason a session cannot be started again, checked before anything is stopped.
func (p *Pool) canRelaunch(s store.Session) error {
	if err := harness.Dropped(s.Harness); err != nil {
		return invalid("%v", err)
	}
	if !harness.IsAgent(s.Harness) {
		return invalid("only agent sessions can be resumed")
	}
	if d := p.st.State().Domain; s.SkillID != "" && findSkill(&d, s.SkillID) == nil {
		return invalid("%s's helper was deleted; start a new session instead", s.Name)
	}
	return nil
}

// relaunched is a session started again; Fresh: it had no saved conversation, so it began a new one.
type relaunched struct {
	protocol.SessionView
	Fresh bool `json:"fresh,omitempty"`
}

// relaunch starts a stopped agent session again under its own id, name, folder, team place, model and
// read access: resumed from resumeID, or fresh when resumeID is "".
func (p *Pool) relaunch(ctx context.Context, s store.Session, resumeID string) (any, error) {
	keep := s
	p.expireAsks(s.ID) // what it asked before it stopped has no one waiting: it asks again if it still needs to
	ns, err := p.spawn(ctx, spawnReq{
		ID: s.ID, Name: s.Name, Harness: s.Harness, Cwd: s.Cwd, Resume: resumeID, Cols: s.Cols, Rows: s.Rows, SkillID: keep.SkillID, Via: s.Via,
		Model: keep.LaunchModel, ReadDirs: p.resumeReadDirs(keep), TeamID: keep.TeamID,
		Decorate: func(n *store.Session) {
			n.TeamID, n.Role, n.SkillID = keep.TeamID, keep.Role, keep.SkillID
			// A card made from a worktree request stays one (no chains, the caps, the same request's card),
			// and the owner's open offers stay on the card.
			n.MadeBy, n.MadeKey, n.Stray = keep.MadeBy, keep.MadeKey, slices.Clone(keep.Stray)
			if keep.MadeBy != "" {
				n.MadeAt = madeAt(keep) // a record from before MadeAt: when it first started, not now
			}
			if resumeID != "" { // a fresh start names no conversation until its SessionStart reports one
				n.ConvID, n.Transcript = keep.ConvID, keep.Transcript
			}
			if keep.RunLog != "" {
				n.RunLog = keep.RunLog
			}
		},
	})
	if pe := (*protocol.Error)(nil); errors.As(err, &pe) && pe.Code == protocol.CodeUnavailable {
		p.logLine(s.ID, "session: "+pe.Message) // an agent that exits before its worker's handshake
	}
	if err != nil {
		return nil, ownerReads(s.Name, err)
	}
	if resumeID == "" {
		p.logLine(ns.ID, "session: restarted fresh")
	} else {
		p.logLine(ns.ID, "session: resumed from "+resumeID)
	}
	return relaunched{ns.View(), resumeID == ""}, nil
}

// launchHelper starts a helper outside any team. The owner picks only its agent: a helper has no
// source, branch or worktree to choose (helperStays). Its folder follows startMember's rule: the
// skill clone PenguPool installed (kept on its main branch), else a scratch folder of its own, never
// a local skill's folder, which may be on any branch or be a checkout the owner or a builder uses.
func (p *Pool) launchHelper(ctx context.Context, in launchIn) (any, error) {
	if in.Source != (sourceIn{}) {
		return nil, invalid("%s: a helper is started by its agent alone, with no folder or branch to pick", helperStays)
	}
	d := p.st.State().Domain
	sk := findSkill(&d, in.SkillID)
	if sk == nil {
		return nil, notFound("no helper %s", in.SkillID)
	}
	ag, note, ok := helperAgent(*sk, in.Harness, "", p.agentOptions())
	if !ok || ag != in.Harness {
		return nil, invalid("%s", note)
	}
	id, name := protocol.NewID(), firstNonEmpty(strings.TrimSpace(in.Name), p.uniqueName(slug(sk.Name)))
	cwd, err := p.ensureHelperCwd(id) // its own folder, never its skill folder: it reads its skills by path
	if err != nil {
		return nil, err
	}
	s, err := p.spawn(ctx, spawnReq{
		ID: id, Name: name, Harness: ag, Model: in.Model, Via: in.Via, Cwd: cwd, SkillID: sk.ID, Cols: in.Cols, Rows: in.Rows,
		Decorate: func(s *store.Session) { s.SkillID = sk.ID },
	})
	if err != nil {
		return nil, err
	}
	return s.View(), nil
}

// installedSkill: a skill whose folder is a clone PenguPool installed under <store>/skills.
func installedSkill(p *Pool, sk protocol.Skill) bool {
	return sk.Path != "" && sk.Source == "git" && within(sk.Path, filepath.Join(p.st.Dir(), "skills"))
}

// samePath compares two folders after symlinks (git reports /private/var where a caller said /var).
func samePath(a, b string) bool {
	return a != "" && b != "" && (a == b || realPath(a) == realPath(b))
}

// resumeReadDirs is what s was started reading; a session from before that was recorded gets
// startMember's rule.
func (p *Pool) resumeReadDirs(s store.Session) []string {
	if s.Launched {
		return s.LaunchReadDirs
	}
	return p.helperReadDirs(s)
}

// helperReadDirs is what a team helper (any skill member) reads besides its own
// folder: the team's repositories, as startMember gives it at the start.
func (p *Pool) helperReadDirs(s store.Session) []string {
	if s.TeamID == "" || s.SkillID == "" {
		return nil
	}
	d := p.st.State().Domain
	t, sk := findTeam(&d, s.TeamID), findSkill(&d, s.SkillID)
	if t == nil || sk == nil { // as startMember: any skill member, a team-hub one included
		return nil
	}
	var dirs []string
	for _, r := range teamRepos(&d, t) {
		dirs = append(dirs, r.Path)
	}
	return dirs
}

// forget drops an ended session's record. A running session must be stopped first.
func (p *Pool) forget(_ context.Context, in sessionIn) (any, error) {
	return nil, p.update(func(st *store.State) error {
		i := sessionIndex(st, in.SessionID)
		if i < 0 {
			return notFound("no session %s", in.SessionID)
		}
		if st.Sessions[i].State == "running" {
			return conflict("stop the session before removing it")
		}
		if t := teamOf(&st.Domain, in.SessionID); t != nil {
			return conflict("the session is a member of team %s; close it there", t.Name)
		}
		st.Sessions = append(st.Sessions[:i], st.Sessions[i+1:]...)
		return nil
	})
}

// openTerminal opens the user's classic terminal app attached to the session.
func (p *Pool) openTerminal(_ context.Context, in sessionIn) (any, error) {
	s, ok := p.session(in.SessionID)
	if !ok {
		return nil, notFound("no session %s", in.SessionID)
	}
	if hostOS != "darwin" { // no Terminal app to open on a Linux server
		return nil, invalid("Open in Terminal is macOS-only: run `pengupool-ai attach %s` in a terminal", s.ID)
	}
	script := filepath.Join(p.st.Dir(), "run", "open-"+idTail(s.ID)+".command")
	body := fmt.Sprintf("#!/bin/sh\nexec %s attach --store %s %s\n", shq(p.exe), shq(p.st.Dir()), s.ID)
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		return nil, err
	}
	if out, err := exec.Command("open", script).CombinedOutput(); err != nil {
		return nil, protocol.Errorf(protocol.CodeUnavailable, "open terminal: %s", strings.TrimSpace(string(out)))
	}
	return map[string]string{"command": strings.TrimSpace(body[strings.Index(body, "exec ")+5:])}, nil
}

// cli is this executable as agents are told to run it: shell-quoted, the same spelling the
// per-launch permission rules match (harness.ClaudeSettings).
func (p *Pool) cli() string {
	if p.exe == "" {
		return "pengupool"
	}
	return shq(p.exe)
}

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func isGit(dir string) bool {
	return exec.Command("git", "-C", dir, "rev-parse", "--git-dir").Run() == nil
}

func gitBranch(dir string) string { return gitBranchEnv(nil, dir) }

// gitBranchEnv is gitBranch with git run in env (nil: the host's).
func gitBranchEnv(env []string, dir string) string {
	cmd := exec.Command("git", "-C", dir, "rev-parse", "--abbrev-ref", "HEAD")
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func (p *Pool) harnessProbe(ctx context.Context, _ struct{}) (any, error) {
	out := map[string]map[string]string{}
	for _, a := range harness.Agents {
		if a.Hidden {
			continue
		}
		k := a.ID
		v, err := harness.Probe(k, p.env)
		r := map[string]string{"version": v}
		if err != nil {
			r["error"] = probeNote(err)
		}
		out[k] = r
	}
	// Claude Code (Ollama): the ollama CLI, and the model it would start.
	bin, err := harness.LookupOllama(p.env)
	r := map[string]string{"version": bin} // installed: the CLI's path (an error alongside: no model to start)
	if err != nil {
		r["error"] = probeNote(err)
	} else if m, err := p.ollamaModel(ctx); err != nil {
		r["error"] = probeNote(err)
	} else {
		r["model"] = m
	}
	out["ollama"] = r
	// Git, which repositories, worktrees and clones need: not an agent, so no picker offers it.
	g := map[string]string{}
	if v, err := gitProbe(p.env); err != nil {
		g["version"], g["error"] = "", err.Error()
	} else {
		g["version"] = v
	}
	out["git"] = g
	return out, nil
}

// xcodeSelect is macOS's xcode-select (tests point it at a fake).
var xcodeSelect = "/usr/bin/xcode-select"

// gitProbe says where git is, without ever running a git that isn't installed: on a Mac /usr/bin/git
// is a stub that pops up Apple's Command Line Tools dialog, so the tools are asked for with
// xcode-select -p instead, and a git elsewhere on PATH (Homebrew's) counts on its own.
func gitProbe(env []string) (string, error) {
	path := harness.EnvValue(env, "PATH")
	if path == "" {
		path = os.Getenv("PATH")
	}
	for _, d := range filepath.SplitList(path) {
		g := filepath.Join(d, "git")
		if hostOS == "darwin" && g == "/usr/bin/git" {
			continue
		}
		if st, err := os.Stat(g); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return g, nil
		}
	}
	if hostOS == "darwin" {
		if out, err := exec.Command(xcodeSelect, "-p").Output(); err == nil && strings.TrimSpace(string(out)) != "" {
			return "/usr/bin/git", nil
		}
		return "", errors.New("Git comes with Apple's Command Line Tools, which are not installed yet")
	}
	return "", errors.New("git is not on PATH")
}

// probeNote is an install check's error as the owner reads it: the message, without its code.
func probeNote(err error) string {
	var pe *protocol.Error
	if errors.As(err, &pe) {
		return pe.Message
	}
	return strings.TrimPrefix(err.Error(), "harness_unavailable: ")
}

// agentIDs lists the supported agent runtimes for error messages.
func agentIDs() string {
	ids := make([]string, len(harness.Agents))
	for i, a := range harness.Agents {
		ids[i] = a.ID
	}
	return strings.Join(ids, ", ")
}

// linkCodexSkills loads a Codex helper's skills from its first turn: Codex reads <cwd>/.agents/skills and
// has no flag for another folder, so a helper working in a folder of the store gets that path as a link
// to its skill folder's skills/. Never inside the skill's clone (it stays clean for updates). A link to
// where the skill used to be (a library sync moved it) is replaced; a real file or folder there is left.
func (p *Pool) linkCodexSkills(cwd, repo string) {
	if !within(cwd, p.st.Dir()) || within(cwd, repo) {
		return
	}
	if root := p.repoCloneRoot(repo); root != "" && within(cwd, root) {
		return
	}
	link, want := filepath.Join(cwd, ".agents", "skills"), filepath.Join(repo, "skills")
	if got, err := os.Readlink(link); err == nil {
		if got == want {
			return
		}
		if err := os.Remove(link); err != nil {
			p.logf("pool: codex skills for %s: %v", cwd, err)
			return
		}
	} else if _, err := os.Lstat(link); err == nil {
		return // a real file or folder: the agent's own
	}
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		p.logf("pool: codex skills for %s: %v", cwd, err)
		return
	}
	if err := os.Symlink(want, link); err != nil {
		p.logf("pool: codex skills for %s: %v", cwd, err)
	}
}

// skillRepo is the checkout of a Skill library entry, or "" when there is none on disk.
func (p *Pool) skillRepo(id string) string {
	if id == "" {
		return ""
	}
	d := p.st.State().Domain
	if sk := findSkill(&d, id); sk != nil {
		if _, err := os.Stat(filepath.Join(sk.Path, "skills")); err == nil {
			return sk.Path
		}
	}
	return ""
}

// readyLoop readies Codex sessions. Codex runs its SessionStart hook only with the first
// prompt, so a session left at "starting" would never receive a team message. It is ready once its
// screen shows the agent's prompt (promptMarkers): a folder-trust dialog, a sign-in or an update
// screen does not show it, and a typed message would answer them.
func (p *Pool) readyLoop(ctx context.Context) {
	t := time.NewTicker(3 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			p.readyByPrompt()
			p.watchStartup()
			p.watchHooks(time.Now())
		}
	}
}

// promptMarkers is what each agent shows only at its prompt: Codex's footer (0.164). ponytail: tied
// to its wording; a later version that changes it leaves its sessions "starting" until their first
// prompt, as before.
var promptMarkers = map[string]string{
	harness.Codex: "? for shortcuts",
}

func (p *Pool) readyByPrompt() {
	screen := p.hub.ScreenText
	if p.testScreen != nil {
		screen = p.testScreen
	}
	for _, s := range p.st.State().Sessions {
		marker, ok := promptMarkers[s.Harness]
		if !ok || s.State != "running" || s.Status != "starting" {
			continue
		}
		text, ok := screen(s.ID)
		if !ok || !strings.Contains(text, marker) {
			continue
		}
		changed := false
		p.setSession(s.ID, func(x *store.Session) {
			if x.Status == "starting" {
				x.Status, changed = "idle", true
			}
		})
		if !changed { // its SessionStart hook got there first, and flushed
			continue
		}
		p.logLine(s.ID, "session: "+s.Harness+" ready (its prompt is on screen)")
		p.flushQueue(s.ID)
	}
}

// tempRoot holds the team sessions' temp folders: under /tmp, which macOS clears at restart, so
// nothing an agent leaves there persists (the per-user $TMPDIR survives restarts). PenguPool removes
// only the folders of sessions and teams this store no longer has (sweepScratch, removeTeamScratch). Tests move it.
var tempRoot = defaultTempRoot()

// defaultTempRoot names /tmp by its real path (/private/tmp on macOS), so the folder an agent is
// given (--add-dir) is the path it sees when it resolves symlinks.
func defaultTempRoot() string {
	tmp, err := filepath.EvalSymlinks("/tmp")
	if err != nil {
		tmp = "/tmp"
	}
	return filepath.Join(tmp, "pengupool")
}

// sessionTemp is a team session's folder for temporary files (reports, notes, scratch work), outside
// every working directory and repository: one folder per team, so teams never share one.
func sessionTemp(team, id string) string { return filepath.Join(tempRoot, team, id) }

// ensureTemp makes a team session's temp folder, 0700 at each level, and returns it, or "" and why
// when it cannot be used: /tmp is shared, so tempRoot, the team's folder and the session's must each
// be a real folder (no symlink) of this user that no one else can write.
func ensureTemp(team, id string) (string, error) {
	if team == "" || id == "" {
		return "", nil
	}
	dir := sessionTemp(team, id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	for _, d := range []string{tempRoot, filepath.Dir(dir), dir} {
		fi, err := os.Lstat(d)
		if err != nil {
			return "", err
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !fi.IsDir() || fi.Mode().Perm()&0o022 != 0 || !ok || int(st.Uid) != os.Getuid() {
			return "", fmt.Errorf("%s is not a folder only this user can write (a symlink, another user's, or open to others)", d)
		}
	}
	return dir, nil
}

func appendNonEmpty(xs []string, x string) []string {
	if x == "" {
		return xs
	}
	return append(xs, x)
}
