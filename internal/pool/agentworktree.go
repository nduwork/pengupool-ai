package pool

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nduwork/pengupool-ai/internal/protocol"
	"github.com/nduwork/pengupool-ai/internal/store"
)

// A card is pinned to its folder: a worktree an agent asks for becomes a new card in its team, which
// PenguPool makes, and the agent stays where it is. Claude's EnterWorktree and a shell's
// `git worktree add` are caught before they run (PreToolUse); a worktree that slips past (a command
// the match missed, another agent) is offered to the owner as a card at the turn's end. Claude's own
// subagent isolation worktrees (under .claude/worktrees) are left alone.
//
// Flood control: a card made this way makes no more (no chains); an agent has at most
// madeLivePerAgent of them running; a team gets at most madePerTeam in madeWindow; and the same
// request (the path it names, or EnterWorktree's name) returns the card it made before.
var (
	madeLivePerAgent = 3
	madePerTeam      = 5
	madeWindow       = 10 * time.Minute
)

// WorktreeDeadline bounds the answer to an agent's worktree request; the CLI waits a little longer for
// that PreToolUse (cmd/pengupool hookWait), and the harness 15 s.
const WorktreeDeadline = 10 * time.Second

// worktreeAsk is what an agent asked for: key names the request (see MadeKey), name the card,
// and the branch is made from from (the agent's own branch when empty) when newBranch.
type worktreeAsk struct {
	key, name, branch, from string
	dir                     string // the folder git runs in (`git -C <dir>`; else the agent's): its repository gets the worktree
	newBranch               bool
}

// gitWorktreeAdd finds `git … worktree add` in a shell command. ponytail: a pattern match, best
// effort; a command that builds it at run time gets past it, and the turn-end backstop offers that.
// shellCd finds a directory change in a shell command, before its `git worktree add`: PenguPool
// does not follow one, so such a request is refused with how to name the repository instead.
var shellCd = regexp.MustCompile(`(^|[\s;&|(])(cd|pushd)(\s|$)`)

var gitWorktreeAdd = regexp.MustCompile(`(^|[\s;&|(` + "`" + `])git(\s+(-C|-c)\s+\S+|\s+--\S+)*\s+worktree\s+add(\s|$)`)

// worktreeAskOf reads a tool call as a worktree request. ok is false when it is none.
func worktreeAskOf(tool string, input map[string]any, cwd string) (worktreeAsk, bool) {
	switch tool {
	case "EnterWorktree":
		name, _ := input["name"].(string)
		name = strings.TrimSpace(name)
		if name == "" {
			name = "worktree-" + idTail(protocol.NewID())
		}
		return worktreeAsk{key: "name:" + name, name: name, branch: "worktree-" + slug(name), newBranch: true, dir: cwd}, true
	case "Bash":
		cmd, _ := input["command"].(string)
		loc := gitWorktreeAdd.FindStringIndex(cmd)
		if loc == nil {
			return worktreeAsk{}, false
		}
		dir, named := cwd, false
		pre := strings.Fields(cmd[loc[0]:loc[1]])
		for i := 0; i+1 < len(pre); i++ {
			if pre[i] == "-C" {
				c := unquote(pre[i+1])
				named = named || filepath.IsAbs(c) || c == "~" || strings.HasPrefix(c, "~/")
				dir = absIn(dir, c)
			}
		}
		if !named && shellCd.MatchString(cmd[:loc[0]]) {
			return worktreeAsk{key: "cd:" + strings.TrimSpace(cmd), name: "worktree"}, true // which repository is not certain: refused
		}
		rest := cmd[loc[1]:]
		if i := strings.IndexAny(rest, ";&|\n)"); i >= 0 {
			rest = rest[:i]
		}
		var pos []string
		ask := worktreeAsk{dir: dir}
		args := strings.Fields(rest)
		for i := 0; i < len(args); i++ {
			a := unquote(args[i])
			switch {
			case a == "-b" || a == "-B" || a == "--orphan":
				if i+1 < len(args) {
					ask.branch, ask.newBranch = unquote(args[i+1]), true
					i++
				}
			case a == "--reason":
				i++
			case strings.HasPrefix(a, "-"):
			default:
				pos = append(pos, a)
			}
		}
		if len(pos) == 0 {
			return worktreeAsk{key: "cmd:" + strings.TrimSpace(cmd), name: "worktree"}, true // unreadable: refused with how to ask
		}
		path := absIn(dir, pos[0])
		ask.key, ask.name = "path:"+filepath.Clean(path), filepath.Base(path)
		switch {
		case ask.newBranch:
			if len(pos) > 1 {
				ask.from = pos[1]
			}
		case len(pos) > 1:
			ask.branch = pos[1] // an existing branch, checked out there
		default:
			ask.branch, ask.newBranch = filepath.Base(path), true // git's own default: a branch named after the folder
		}
		return ask, true
	}
	return worktreeAsk{}, false
}

func absIn(dir, p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(h, strings.TrimPrefix(p, "~"))
		}
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(dir, p)
	}
	return filepath.Clean(p)
}

// guardWorktree turns an agent's worktree request into a new card, and refuses the tool call with
// what happened, so the agent messages the card instead of moving.
func (p *Pool) guardWorktree(s store.Session, pl map[string]any) (HookOut, bool) {
	tool, _ := pl["tool_name"].(string)
	input, _ := pl["tool_input"].(map[string]any)
	// The request is about the folder the tool call runs in (the hook's cwd), not the card's: the card
	// stays where it is either way.
	cwd, _ := pl["cwd"].(string)
	if !filepath.IsAbs(cwd) {
		cwd = s.Cwd
	}
	ask, ok := worktreeAskOf(tool, input, cwd)
	if !ok {
		return HookOut{}, false
	}
	return hookJSON(map[string]any{"hookSpecificOutput": map[string]any{
		"hookEventName":            "PreToolUse",
		"permissionDecision":       "deny",
		"permissionDecisionReason": "PenguPool: " + p.agentWorktreeCard(s, ask),
	}}), true
}

// helperStays is the rule for a helper (a session the host started from the Skill library, s.SkillID): it
// works in the folder it started in, on that folder's branch, and never moves. Its launch picks only
// the agent; repo.checkout, a worktree request and an offered worktree refuse for it.
const helperStays = "a helper works in the folder it started in, on its main branch, and never switches branch or makes a worktree"

// agentWorktreeCard makes the card a worktree request asks for, within the flood limits, and says
// what happened in words for the agent.
func (p *Pool) agentWorktreeCard(s store.Session, ask worktreeAsk) string {
	const pinned = "a card is pinned to its folder, so a new worktree is a new card, which PenguPool makes; you stay in your own folder"
	if s.SkillID != "" {
		ask := "the owner"
		if d := p.st.State().Domain; teamOf(&d, s.ID) != nil && leadOf(teamOf(&d, s.ID)) != s.ID {
			ask = "your team's LEAD or the agent you assist"
		}
		return helperStays + ", so PenguPool makes no worktree for you. Work here, or ask " + ask + " to have it made."
	}
	if s.MadeBy != "" {
		return pinned + ". This card was itself made from a worktree request, and such a card makes no more. Work here, or ask the owner for another session."
	}
	if strings.HasPrefix(ask.key, "cd:") {
		return pinned + ". PenguPool does not follow a `cd` before `git worktree add`; ask again naming the repository, as `git -C <absolute repository path> worktree add <path> [-b <branch>]`."
	}
	if strings.HasPrefix(ask.key, "cmd:") {
		return pinned + ". PenguPool could not read that command; ask again as `git worktree add <path> [-b <branch>]`, or use EnterWorktree."
	}
	// The agent's tool call waits for this answer (the CLI waits WorktreeDeadline and a little more):
	// past it the harness would run the call unchecked, so everything here ends by then.
	ctx, cancel := context.WithTimeout(context.Background(), WorktreeDeadline)
	defer cancel()
	dir := firstNonEmpty(ask.dir, s.Cwd)
	r, _ := p.repoWorktrees(ctx, pathIn{Path: dir})
	wts, _ := r.([]Worktree)
	if len(wts) == 0 || !wts[0].Main {
		return pinned + ". " + dir + " is not in a Git repository, so there is no worktree to make."
	}
	main := wts[0].Path
	if !strings.HasPrefix(ask.key, "path:") {
		ask.key = "name:" + realPath(main) + "#" + strings.TrimPrefix(ask.key, "name:")
	}

	p.madeMu.Lock()
	defer p.madeMu.Unlock()
	if ctx.Err() != nil { // another request held the lock for the whole wait
		return pinned + ". PenguPool is busy making another card; ask again in a moment."
	}
	st := p.st.State()
	team := teamOf(&st.Domain, s.ID)
	makers := map[string]bool{s.ID: true}
	if team != nil {
		for _, m := range team.Members {
			makers[m.SessionID] = true
		}
	}
	live, recent := 0, 0
	for _, x := range st.Sessions {
		if x.MadeBy == "" {
			continue
		}
		if x.MadeKey == ask.key && x.State == "running" && x.MadeBy != s.ID {
			return fmt.Sprintf("%s. %s already works in %s, made for another agent's request; pick another folder or name, or ask the owner.", pinned, x.Name, x.Cwd)
		}
		if x.MadeKey == ask.key && x.State == "running" {
			return fmt.Sprintf("%s. %s already works in %s on branch %s, made for that same request: message it with SendMessage to %q.", pinned, x.Name, x.Cwd, firstNonEmpty(x.Branch, "(none)"), x.Name)
		}
		if x.MadeBy == s.ID && x.State == "running" {
			live++
		}
		if makers[x.MadeBy] && time.Since(madeAt(x)) < madeWindow {
			recent++
		}
	}
	switch {
	case live >= madeLivePerAgent:
		return fmt.Sprintf("%s. You already have %d such cards running, the most an agent may; give one of them this work, or ask the owner to close one.", pinned, live)
	case recent >= madePerTeam:
		return fmt.Sprintf("%s. Your team made %d such cards in the last %s, the most it may; give an existing card this work, or try again later.", pinned, recent, madeWindow)
	}

	local := func(b string) bool {
		return b != "" && !strings.HasPrefix(b, "-") && exec.CommandContext(ctx, "git", "-C", main, "show-ref", "--verify", "--quiet", "refs/heads/"+b).Run() == nil
	}
	if ask.newBranch && !local(ask.from) {
		ask.from = ""
		if b := gitBranch(dir); local(b) {
			ask.from = b // from where the agent is now, not the main checkout's HEAD
		}
	}
	repo := protocol.Repo{Path: main, Name: filepath.Base(main), Git: true}
	name := p.uniqueName(slug(ask.name))
	id := protocol.NewID()
	wt, err := p.addWorktree(ctx, repo, sourceIn{Kind: "worktree", Path: main, Branch: ask.branch, NewBranch: ask.newBranch, From: ask.from}, name, id)
	if err != nil {
		return fmt.Sprintf("%s. It could not make the worktree: %v.", pinned, err)
	}
	by, key := s.ID, ask.key
	x, err := p.spawn(ctx, spawnReq{
		ID: id, Name: name, Harness: s.Harness, Model: s.LaunchModel, Via: s.Via, Cwd: wt, TrustFrom: main,
		Decorate: func(n *store.Session) { n.MadeBy, n.MadeKey, n.MadeAt = by, key, time.Now().UTC() },
	})
	if err != nil {
		_ = removeWorktree(p.childEnv(), main, wt, map[bool]string{true: ask.branch}[ask.newBranch], true)
		return fmt.Sprintf("%s. It made no card: %v.", pinned, err)
	}
	if _, err := p.teamGroup(ctx, groupIn{SessionID: x.ID, ParentID: s.ID}); err != nil {
		p.logf("pool: agent-made card %s stays off %s's team: %v", name, s.Name, err)
	}
	p.logLine(s.ID, fmt.Sprintf("worktree request: made card %s in %s on %s", name, wt, ask.branch))
	return fmt.Sprintf("%s. It made the worktree %s on branch %s and started the card %q there, in your team; it starts with no task. Give it the work with SendMessage to %q, and keep working here.", pinned, wt, ask.branch, name, name)
}

// madeAt is when a card was made from a worktree request: MadeAt, or for a record from before it
// was kept, when it started.
func madeAt(x store.Session) time.Time {
	if !x.MadeAt.IsZero() {
		return x.MadeAt
	}
	return x.StartedAt
}

// strayWorktrees is the turn-end backstop: the repository's linked worktrees made since the turn
// began that no session works in, and that neither PenguPool nor Claude's subagent isolation
// made. They are offered to the owner on the agent's card (Session.Stray), never started by
// themselves: the agent may be working in one, and two writers never share a folder.
func (p *Pool) strayWorktrees(s store.Session, since time.Time) []string {
	if since.IsZero() || s.SkillID != "" { // a helper's worktree is never offered as a card: it makes none
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	r, _ := p.repoWorktrees(ctx, pathIn{Path: s.Cwd})
	wts, _ := r.([]Worktree)
	var out []string
	for i, w := range wts {
		if i == 0 || w.Ours || strings.Contains(filepath.ToSlash(w.Path), "/.claude/worktrees/") || slices.ContainsFunc(s.Stray, func(x string) bool { return samePath(x, w.Path) }) {
			continue
		}
		if slices.ContainsFunc(p.st.State().Sessions, func(x store.Session) bool { return x.State == "running" && within(x.Cwd, w.Path) }) {
			continue
		}
		if made, ok := worktreeMadeAt(w.Path); ok && !made.Before(since) {
			out = append(out, w.Path)
		}
	}
	return out
}

// worktreeMadeAt is when git recorded a linked worktree: its folder under the repository's
// .git/worktrees, which `git worktree add` creates.
func worktreeMadeAt(wt string) (time.Time, bool) {
	b, err := os.ReadFile(filepath.Join(wt, ".git"))
	if err != nil {
		return time.Time{}, false
	}
	admin := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(b)), "gitdir:"))
	if !filepath.IsAbs(admin) {
		admin = filepath.Join(wt, admin)
	}
	fi, err := os.Stat(filepath.Join(admin, "commondir"))
	if err != nil {
		return time.Time{}, false
	}
	return fi.ModTime(), true
}

type strayIn struct {
	SessionID string `json:"session_id"`
	Path      string `json:"path"`
	Dismiss   bool   `json:"dismiss,omitempty"`
}

// adoptWorktree is the owner's answer to a stray worktree on an agent's card: start a card there
// (within the same limits, and refused while any session works in it), or dismiss the offer.
func (p *Pool) adoptWorktree(ctx context.Context, in strayIn) (any, error) {
	s, ok := p.session(in.SessionID)
	if !ok {
		return nil, notFound("no session %s", in.SessionID)
	}
	if !slices.ContainsFunc(s.Stray, func(x string) bool { return samePath(x, in.Path) }) {
		return nil, notFound("%s offers no worktree %s", s.Name, in.Path)
	}
	drop := func() {
		p.setSession(s.ID, func(x *store.Session) {
			x.Stray = slices.DeleteFunc(x.Stray, func(y string) bool { return samePath(y, in.Path) })
		})
	}
	if in.Dismiss {
		drop()
		return nil, nil
	}
	if s.SkillID != "" {
		return nil, invalid("%s is a helper: %s, so its worktrees never become cards", s.Name, helperStays)
	}
	// Held from the checks to the card's start and the offer's end, so two answers never both start one.
	p.madeMu.Lock()
	defer p.madeMu.Unlock()
	st := p.st.State()
	if i := sessionIndex(&st, s.ID); i < 0 || !slices.ContainsFunc(st.Sessions[i].Stray, func(x string) bool { return samePath(x, in.Path) }) {
		return nil, notFound("%s no longer offers %s", s.Name, in.Path)
	}
	live := 0
	for _, x := range st.Sessions {
		// Where it started or, by its hooks, where it works now.
		if x.State == "running" && (within(x.Cwd, in.Path) || x.Outside != "" && within(x.Outside, in.Path)) {
			return nil, conflict("%s is working in %s: two sessions never share a folder", x.Name, filepath.Base(in.Path))
		}
		if x.MadeBy == s.ID && x.State == "running" {
			live++
		}
	}
	if live >= madeLivePerAgent {
		return nil, conflict("%s already has %d cards made from its worktrees running, the most an agent may; close one first", s.Name, live)
	}
	id := protocol.NewID()
	x, err := p.spawn(ctx, spawnReq{
		ID: id, Name: p.uniqueName(slug(filepath.Base(in.Path))), Harness: s.Harness, Model: s.LaunchModel, Via: s.Via, Cwd: in.Path,
		Decorate: func(n *store.Session) {
			n.MadeBy, n.MadeKey, n.MadeAt = s.ID, "path:"+filepath.Clean(in.Path), time.Now().UTC()
		},
	})
	if err != nil {
		return nil, err
	}
	if _, err := p.teamGroup(ctx, groupIn{SessionID: x.ID, ParentID: s.ID}); err != nil {
		p.logf("pool: adopted card %s stays off %s's team: %v", x.Name, s.Name, err)
	}
	drop()
	if t := teamOf(&st.Domain, s.ID); t != nil {
		p.notice(t.ID, s.ID, fmt.Sprintf("The owner started the card %q in the worktree %s you made; message it with SendMessage to %q.", x.Name, in.Path, x.Name))
	}
	return x.View(), nil
}

// noteOutside records where the agent's hooks say it works when that is not in its own folder, for
// the card's "outside: <folder>" mark; back in its folder, the mark goes. The card never moves.
func (p *Pool) noteOutside(s store.Session, cwd string) {
	if cwd == "" || s.Cwd == "" {
		return
	}
	out := ""
	if !within(cwd, s.Cwd) {
		out = cwd
	}
	if out != s.Outside {
		p.setSession(s.ID, func(x *store.Session) { x.Outside = out })
	}
}
