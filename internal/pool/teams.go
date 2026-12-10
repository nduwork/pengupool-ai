package pool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nduwork/pengupool-ai/internal/decision"
	"github.com/nduwork/pengupool-ai/internal/gateway"
	"github.com/nduwork/pengupool-ai/internal/harness"
	"github.com/nduwork/pengupool-ai/internal/protocol"
	"github.com/nduwork/pengupool-ai/internal/store"
)

// Team lifecycle: a task against an ingested work repository gets a versioned proposal (the main
// worker plus only the optional helpers the task needs), one launch approval, then sessions. No
// session starts before approval. Every later change to who is on the team is a formation approval
// (formation.go). A team outlives its task: a new task for the same team starts its next cycle. Only
// the owner completes or cancels a task; nothing is merged automatically.

// proposedHelpers caps how many helpers the formation rules propose; a team itself has no size limit.
const proposedHelpers = 7
const maxCandidates = 20

type taskIn struct {
	Title        string   `json:"title"`
	Objective    string   `json:"objective"`
	RepoID       string   `json:"repo_id"`
	Harness      string   `json:"harness,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
}

func (p *Pool) taskCreate(ctx context.Context, in taskIn) (any, error) {
	in.Title, in.Objective = strings.TrimSpace(in.Title), strings.TrimSpace(in.Objective)
	if in.Title == "" || in.Objective == "" {
		return nil, invalid("a task needs a title and an objective")
	}
	if in.Harness == "" {
		in.Harness = harness.Claude
	}
	if !harness.IsAgent(in.Harness) {
		return nil, invalid("a team runs agents (%s), not %q", agentIDs(), in.Harness)
	}
	d := p.st.State().Domain
	if findRepo(&d, in.RepoID) == nil {
		return nil, notFound("ingest the work repository first")
	}
	t := protocol.Task{
		ID: protocol.NewID(), Title: in.Title, Objective: in.Objective, RepoID: in.RepoID, Harness: in.Harness,
		Capabilities: normTags(in.Capabilities), State: "proposed", CreatedAt: now(), UpdatedAt: now(),
	}
	if err := p.update(func(st *store.State) error {
		st.Domain.Tasks = append(st.Domain.Tasks, t)
		return nil
	}); err != nil {
		return nil, err
	}
	prop, err := p.propose(ctx, t, 1)
	if err != nil {
		return nil, err
	}
	return map[string]any{"task": t, "proposal": prop}, nil
}

func (p *Pool) taskRepropose(ctx context.Context, in idIn) (any, error) {
	d := p.st.State().Domain
	t := findTask(&d, in.ID)
	if t == nil {
		return nil, notFound("no task %s", in.ID)
	}
	if t.State != "proposed" {
		return nil, conflict("the task is %s", t.State)
	}
	return p.propose(ctx, *t, latestProposal(&d, t.ID).Version+1)
}

func latestProposal(d *protocol.Domain, taskID string) protocol.Proposal {
	var best protocol.Proposal
	for _, pr := range d.Proposals {
		if pr.TaskID == taskID && pr.Version > best.Version {
			best = pr
		}
	}
	return best
}

type candidate struct {
	skill   protocol.Skill
	covered []string
	score   float64
	harness string // the provider's agent pick for this task, if any
}

// helperAgent picks the agent a skill's helper runs on: the first of pick, the skill's preference,
// the team default and then its required agents that is installed and allowed by `requires`.
// ok is false when no installed agent satisfies `requires`; note says why a choice was passed over.
func helperAgent(sk protocol.Skill, pick, teamDefault string, installed map[string]string) (agent, note string, ok bool) {
	allowed := func(a string) bool {
		_, in := installed[a]
		return a != "" && in && (len(sk.Requires) == 0 || slices.Contains(sk.Requires, a))
	}
	want := firstNonEmpty(pick, sk.Harness)
	for _, a := range append([]string{pick, sk.Harness, teamDefault}, sk.Requires...) {
		if !allowed(a) {
			continue
		}
		if want != "" && a != want {
			note = fmt.Sprintf("%s runs on %s: %s is not installed or not allowed by its requires", sk.Name, a, want)
		}
		return a, note, true
	}
	return "", fmt.Sprintf("%s needs %s, and none is installed here", sk.Name, strings.Join(sk.Requires, " or ")), false
}

// agentOptions lists the agents installed here, as the choice options the provider picks from.
func (p *Pool) agentOptions() map[string]string {
	out := map[string]string{}
	for _, a := range harness.Agents {
		if _, err := harness.Lookup(a.ID, p.env); err != nil {
			continue
		}
		d := a.Label + ": " + a.Hint
		if a.Typed {
			d += "; receives team messages only by paste when idle, so it suits a focused helper more than a coordinator"
		}
		out[a.ID] = d
	}
	return out
}

// propose builds a proposal: deterministic capability checks and ranking first, then the provider
// (if any) answers finite questions about the top candidates. The main worker is always there and
// zero helpers is a valid team.
func (p *Pool) propose(ctx context.Context, t protocol.Task, version int) (protocol.Proposal, error) {
	st := p.st.State()
	d := st.Domain
	repo := findRepo(&d, t.RepoID)
	if repo == nil { // removed since the task was made: a proposal needs its work repository
		return protocol.Proposal{}, notFound("the task's work repository %s is gone; add it again or make a new task", t.RepoID)
	}
	text := t.Title + " " + t.Objective
	required := t.Capabilities
	if len(required) == 0 {
		required = inferCapabilities(&d, text)
	}
	cands := rankCandidates(&d, t, required)
	prop := protocol.Proposal{ID: protocol.NewID(), TaskID: t.ID, Version: version, Provider: "rules", CreatedAt: now(), Confidence: 1}
	mainName := slug(repo.Name) + "-main"
	members := []protocol.ProposedMember{{Name: mainName, Role: "main", Assignment: t.Objective, Coordinator: true}}

	var helpers []candidate
	prov := p.decider()
	if prov != nil && len(cands) > 0 {
		res, qs, err := p.askTeam(ctx, prov, t, cands)
		line := decision.Line("team.form", res, qs, err != nil, err)
		p.logf("pool: %s", line)
		prop.Decision = line
		switch {
		case err != nil:
			prop.Fallback = true
			prop.Warnings = append(prop.Warnings, "provider failed ("+err.Error()+"); main-only proposal")
		default:
			prop.Provider, prop.Model = res.Provider, res.Model
			size := 1
			if a, ok := res.Answers["team_size"]; ok {
				fmt.Sscanf(a.Choice, "%d", &size)
				prop.Confidence = a.Confidence
			}
			type hit struct {
				c   candidate
				yes float64
			}
			var hits []hit
			for i, c := range cands {
				if a := res.Answers[fmt.Sprintf("helps_%d", i)]; a.Yes >= 0.5 {
					// The provider may move a helper to another installed agent; an unsure or
					// uncalibrated answer keeps the skill's own preference.
					if ag, ok := res.Answers[fmt.Sprintf("agent_%d", i)]; ok && ag.Choice != "" && res.Calibrated && ag.Confidence >= decision.Thresholds["agent"] {
						c.harness = ag.Choice
					}
					hits = append(hits, hit{c, a.Yes})
				}
			}
			sort.SliceStable(hits, func(a, b int) bool { return hits[a].yes > hits[b].yes })
			for _, h := range hits {
				if len(helpers) < size-1 {
					helpers = append(helpers, h.c)
				}
			}
			if !res.Calibrated {
				prop.Confidence = 0
				prop.Warnings = append(prop.Warnings, "the provider has no calibrated confidence; review the members yourself")
			} else if prop.Confidence < decision.Thresholds["team"] {
				prop.Warnings = append(prop.Warnings, fmt.Sprintf("low confidence %.2f; review the members", prop.Confidence))
			}
		}
		raw, _ := json.Marshal(map[string]string{"provider": res.Provider, "model": res.Model})
		prop.Config = raw
	} else if len(cands) > 0 {
		prop.Warnings = append(prop.Warnings, "no triage model is set up (Settings → Decision model): main-only proposal")
	}
	covered := map[string]bool{}
	installed := p.agentOptions()
	for _, h := range helpers {
		ag, note, ok := helperAgent(h.skill, h.harness, t.Harness, installed)
		if note != "" {
			prop.Warnings = append(prop.Warnings, note)
		}
		if !ok {
			continue
		}
		members = append(members, protocol.ProposedMember{
			SkillID: h.skill.ID, Name: slug(h.skill.Name), Role: "helper", Harness: ag,
			Assignment: "Assist with " + strings.Join(h.covered, ", ") + " for: " + t.Title,
		})
		for _, c := range h.covered {
			covered[c] = true
		}
	}
	for _, r := range required {
		if !covered[r] {
			prop.Gaps = append(prop.Gaps, r)
		}
	}
	if len(prop.Gaps) > 0 {
		prop.Warnings = append(prop.Warnings, "optional helper coverage is incomplete; the main worker can still start")
	}
	if repo != nil && !repo.Git && len(members) > 1 {
		members = members[:1]
		prop.Warnings = append(prop.Warnings, "helpers need a Git repository for their worktrees; main-only")
	}
	prop.Members = members
	err := p.update(func(st *store.State) error {
		st.Domain.Proposals = append(st.Domain.Proposals, prop)
		// One open launch approval per task, for its latest proposal version.
		for i := range st.Domain.Approvals {
			a := &st.Domain.Approvals[i]
			if a.Kind == "launch" && a.TaskID == t.ID && a.State == "pending" {
				a.State = "expired"
			}
		}
		st.Domain.Approvals = append(st.Domain.Approvals, protocol.Approval{
			ID: protocol.NewID(), Kind: "launch", TaskID: t.ID, Version: version, State: "pending", CreatedAt: now(),
			Detail: fmt.Sprintf("%s: %d member(s)", t.Title, len(members)),
		})
		return nil
	})
	return prop, err
}

// inferCapabilities finds only known whole-word tags or skill names in the task text.
func inferCapabilities(d *protocol.Domain, text string) []string {
	ws := map[string]bool{}
	for _, w := range words(text) {
		ws[w] = true
	}
	var out []string
	seen := map[string]bool{}
	for _, sk := range d.Skills {
		for _, c := range sk.Capabilities {
			if ws[c] && !seen[c] {
				seen[c] = true
				out = append(out, c)
			}
		}
	}
	sort.Strings(out)
	return out
}

func rankCandidates(d *protocol.Domain, t protocol.Task, required []string) []candidate {
	var out []candidate
	for _, sk := range d.Skills {
		if _, err := os.Stat(sk.Path); err != nil {
			continue
		}
		c := candidate{skill: sk}
		for _, r := range required {
			for _, cap := range sk.Capabilities {
				if cap == r {
					c.covered = append(c.covered, r)
				}
			}
		}
		c.score = float64(len(c.covered))*10 + overlap(sk.Description+" "+sk.Method+" "+strings.Join(sk.Capabilities, " "), t.Title+" "+t.Objective)
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].score != out[j].score {
			return out[i].score > out[j].score
		}
		return out[i].skill.Name < out[j].skill.Name
	})
	if len(out) > maxCandidates {
		out = out[:maxCandidates]
	}
	return out
}

func (p *Pool) askTeam(ctx context.Context, prov decision.Provider, t protocol.Task, cands []candidate) (decision.Response, []decision.Question, error) {
	state := map[string]any{"task": map[string]string{"title": t.Title, "objective": t.Objective}}
	var cs []map[string]any
	qs := []decision.Question{{Name: "team_size", Type: decision.Choice,
		Instructions: "How many members does this task need in total, counting the main worker? Most tasks need only the main worker.",
		Options:      map[string]string{"1": "main worker only", "2": "one helper", "3": "two helpers", "4": "three helpers"}}}
	agents := p.agentOptions()
	for i, c := range cands {
		cs = append(cs, map[string]any{"name": c.skill.Name, "capabilities": c.skill.Capabilities, "description": c.skill.Description,
			"preferred_agent": firstNonEmpty(c.skill.Harness, "none")})
		qs = append(qs, decision.Question{Name: fmt.Sprintf("helps_%d", i), Type: decision.Predicate,
			Instructions: fmt.Sprintf("Would the skill agent `candidates[%d]` materially help the main worker complete `task`?", i)})
		opts := map[string]string{}
		for id, d := range agents {
			if len(c.skill.Requires) == 0 || slices.Contains(c.skill.Requires, id) {
				opts[id] = d
			}
		}
		if len(opts) > 1 {
			qs = append(qs, decision.Question{Name: fmt.Sprintf("agent_%d", i), Type: decision.Choice, Options: opts,
				Instructions: fmt.Sprintf("If `candidates[%d]` joins, which agent should run it for `task`? Keep `candidates[%d].preferred_agent` unless the task clearly suits another one better.", i, i)})
		}
	}
	state["candidates"] = cs
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := prov.Decide(ctx, decision.Request{State: state, Questions: qs})
	return res, qs, err
}

type proposalEditIn struct {
	TaskID  string                    `json:"task_id"`
	Version int                       `json:"version"`
	Members []protocol.ProposedMember `json:"members"`
}

// proposalEdit saves the owner's member edits as a new version; the base version must be current.
func (p *Pool) proposalEdit(_ context.Context, in proposalEditIn) (any, error) {
	var out protocol.Proposal
	err := p.update(func(st *store.State) error {
		t := findTask(&st.Domain, in.TaskID)
		if t == nil || t.State != "proposed" {
			return conflict("the task is not waiting for a launch")
		}
		cur := latestProposal(&st.Domain, in.TaskID)
		if cur.Version != in.Version {
			return conflict("the proposal changed (now version %d); review it again", cur.Version)
		}
		mains := 0
		for _, m := range in.Members {
			if m.Role == "main" {
				mains++
			} else if findSkill(&st.Domain, m.SkillID) == nil {
				return invalid("helper %s is not among the helpers", m.Name)
			}
			if m.Harness != "" && !harness.IsAgent(m.Harness) {
				return invalid("%s: %q is not an agent (%s)", m.Name, m.Harness, agentIDs())
			}
			if sk := findSkill(&st.Domain, m.SkillID); m.Role == "helper" && sk != nil && len(sk.Requires) > 0 && !slices.Contains(sk.Requires, firstNonEmpty(m.Harness, t.Harness)) {
				return invalid("%s can only run on %s", m.Name, strings.Join(sk.Requires, " or "))
			}
		}
		if mains != 1 {
			return invalid("a team has exactly one main worker")
		}
		out = cur
		out.ID, out.Version, out.Members, out.CreatedAt = protocol.NewID(), cur.Version+1, in.Members, now()
		out.Provider = "owner edit of v" + fmt.Sprint(cur.Version)
		st.Domain.Proposals = append(st.Domain.Proposals, out)
		for i := range st.Domain.Approvals {
			a := &st.Domain.Approvals[i]
			if a.Kind == "launch" && a.TaskID == in.TaskID && a.State == "pending" {
				a.Version = out.Version
				a.Detail = fmt.Sprintf("%s: %d member(s)", t.Title, len(out.Members))
			}
		}
		return nil
	})
	return out, err
}

type decideIn struct {
	ID       string `json:"id"`
	Decision string `json:"decision"` // approve | deny
	Version  int    `json:"version,omitempty"`
	// A member's add request: the agent and model the owner picked while approving it.
	Harness string `json:"harness,omitempty"`
	Model   string `json:"model,omitempty"`
	Via     string `json:"via,omitempty"` // "ollama": Claude Code on Ollama
	// A member's request for a builder: the folder the owner picked while approving it.
	Folder    string `json:"folder,omitempty"`
	Branch    string `json:"branch,omitempty"`
	NewBranch bool   `json:"new_branch,omitempty"`
	From      string `json:"from,omitempty"`
}

func (p *Pool) approvalDecide(ctx context.Context, c gateway.Caller, raw json.RawMessage) (any, error) {
	var in decideIn
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, invalid("params: %v", err)
	}
	d := p.st.State().Domain
	var a *protocol.Approval
	for i := range d.Approvals {
		if d.Approvals[i].ID == in.ID {
			a = &d.Approvals[i]
		}
	}
	if a == nil || a.State != "pending" {
		return nil, conflict("the approval is no longer pending")
	}
	switch a.Kind {
	case "permission":
		// Permission requests are answered in the terminal now; one a previous daemon left pending just ends.
		p.resolveApproval(a.ID, "expired")
		return nil, nil
	case "formation":
		if in.Decision == "deny" {
			p.resolveApproval(a.ID, "denied")
			p.approvalChose(*a, "deny")
			if a.Change != nil && a.Change.RequestedBy != "" {
				p.notice(a.TeamID, a.Change.RequestedBy, "The owner declined your request: "+a.Detail)
			}
			return nil, nil
		}
		ap := *a
		if ap.Change != nil && ap.Change.Op == "add" {
			ch := *ap.Change
			ch.Harness, ch.Model = firstNonEmpty(in.Harness, ch.Harness), firstNonEmpty(in.Model, ch.Model)
			ch.Via = in.Via // the launcher is only ever the owner's pick, as the folder is
			// The folder is only ever the owner's pick, made here: a requesting agent's own never counts.
			ch.Folder, ch.Branch, ch.NewBranch, ch.From = in.Folder, in.Branch, in.NewBranch, in.From
			ap.Change = &ch
		}
		res, err := p.applyFormation(ctx, ap)
		if err == nil {
			p.approvalChose(*a, "approve")
		}
		return res, err
	case "launch":
		if in.Decision == "deny" {
			p.resolveApproval(a.ID, "denied")
			p.approvalChose(*a, "deny")
			return nil, nil
		}
		if in.Version != a.Version {
			return nil, conflict("the proposal is now version %d; review it again", a.Version)
		}
		res, err := p.launchTeam(ctx, *a)
		if err == nil {
			p.approvalChose(*a, "approve")
		}
		return res, err
	}
	return nil, invalid("unknown approval kind")
}

// approvalChose: the owner's decision on a proposal is a choice between approving and denying it. A
// proposal PenguPool drops itself (a failed launch, a stale one) is not.
func (p *Pool) approvalChose(a protocol.Approval, chosen string) {
	p.ownerChose(a.TeamID, map[string]string{"approve": "approved", "deny": "denied"}[chosen]+": "+a.Detail, chosen, "approve", "deny")
}

// launchTeam starts the approved proposal: workspace lock, base commit, main session in the
// repository, helpers in disposable worktrees. A failed launch is rolled back completely.
func (p *Pool) launchTeam(ctx context.Context, a protocol.Approval) (any, error) {
	st := p.st.State()
	d := st.Domain
	t := findTask(&d, a.TaskID)
	if t == nil || t.State != "proposed" {
		return nil, conflict("the task is not waiting for a launch")
	}
	prop := latestProposal(&d, t.ID)
	if prop.Version != a.Version {
		return nil, conflict("stale approval")
	}
	repo := findRepo(&d, t.RepoID)
	if repo == nil {
		return nil, notFound("the work repository is gone")
	}
	for _, pm := range prop.Members {
		if pm.SkillID != "" && findSkill(&d, pm.SkillID) == nil {
			return nil, invalid("the helper %s was deleted; propose the team again", pm.Name)
		}
	}
	for _, other := range d.Teams {
		if other.State == "active" && other.RepoID == repo.ID {
			return nil, protocol.Errorf(protocol.CodeWorkspaceBusy, "team %s already works in %s; concurrent writers need distinct worktrees", other.Name, repo.Path)
		}
	}
	// Probe every agent on the roster before starting anyone: a team never launches half-built.
	for _, pm := range append([]protocol.ProposedMember{{}}, prop.Members...) {
		if _, err := harness.Lookup(firstNonEmpty(pm.Harness, t.Harness), p.env); err != nil {
			return nil, protocol.Errorf(protocol.CodeHarnessUnavailable, "%s: %v", firstNonEmpty(pm.Name, "team"), err)
		}
	}
	team := protocol.Team{
		ID: protocol.NewID(), Name: t.Title, TaskID: t.ID, RepoID: repo.ID, Harness: t.Harness, Goal: t.Objective,
		State: "active", CreatedAt: now(),
	}
	base := headCommit(repo.Path)
	var started []protocol.Member
	rollback := func(cause error) error {
		for _, m := range started {
			_ = p.hub.Kill(context.Background(), m.SessionID)
			if m.Worktree != "" {
				_ = removeWorktree(p.childEnv(), repo.Path, m.Worktree, m.Branch, true)
			}
		}
		p.resolveApproval(a.ID, "denied")
		_ = p.update(func(st *store.State) error {
			if tk := findTask(&st.Domain, t.ID); tk != nil {
				tk.State, tk.Failure, tk.UpdatedAt = "failed", "launch failed: "+cause.Error(), now()
			}
			return nil
		})
		return cause
	}
	for _, pm := range prop.Members {
		m, err := p.startMember(ctx, &team, *repo, *t, pm, base)
		if err != nil {
			return nil, rollback(fmt.Errorf("%s: %w", pm.Name, err))
		}
		started = append(started, m)
		team.Members = append(team.Members, m)
	}
	err := p.update(func(st *store.State) error {
		st.Domain.Teams = append(st.Domain.Teams, team)
		if tk := findTask(&st.Domain, t.ID); tk != nil {
			tk.State, tk.TeamID, tk.UpdatedAt = "active", team.ID, now()
		}
		for i := range st.Domain.Approvals {
			if st.Domain.Approvals[i].ID == a.ID {
				st.Domain.Approvals[i].State = "approved"
			}
		}
		return nil
	})
	if err != nil {
		return nil, rollback(err)
	}
	for _, m := range team.Members {
		p.logLine(m.SessionID, fmt.Sprintf("team: joined %s as %s (proposal v%d, base %s)", team.Name, m.Role, prop.Version, short(base)))
		if prop.Decision != "" {
			p.logLine(m.SessionID, prop.Decision)
		}
	}
	return team, nil
}

// clip is s cut to n bytes on a rune boundary, plus "…" when cut; "" for a width of 0 or less.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	if n <= 0 {
		return ""
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

func short(s string) string {
	if len(s) > 10 {
		return s[:10]
	}
	return s
}

// startMember launches one member: the main worker in the repository, a builder in a fresh worktree on
// its own branch, a helper in no worktree (it advises, it never edits).
func (p *Pool) startMember(ctx context.Context, team *protocol.Team, repo protocol.Repo, t protocol.Task, pm protocol.ProposedMember, base string) (protocol.Member, error) {
	id := protocol.NewID()
	m := protocol.Member{SessionID: id, Name: pm.Name, Role: pm.Role, SkillID: pm.SkillID, Assignment: pm.Assignment,
		Coordinator: pm.Coordinator, State: "active", BaseCommit: base, Copy: pm.Copy}
	cwd := repo.Path
	var readDirs []string
	if pm.Role != "main" { // builders work in their own worktree, helpers in none
		for _, x := range team.Members {
			if x.Role == "main" {
				m.Parent = x.SessionID
			}
		}
	}
	if pm.SkillID != "" {
		// A helper advises and never edits: no worktree, no branch. It runs in a folder of its own,
		// <store>/tmp/<session>, reads its skills by path and the team's repositories by path.
		d := p.st.State().Domain
		var err error
		if cwd, err = p.ensureHelperCwd(id); err != nil {
			return m, err
		}
		for _, r := range teamRepos(&d, team) {
			readDirs = append(readDirs, r.Path)
		}
	} else if pm.Role != "main" {
		// A builder works in the folder the owner picked for it (pickedWorktree checked it): PenguPool
		// makes no worktree for it, and it switches branches there as its work needs.
		if !repo.Git {
			return m, invalid("builders need a Git work repository")
		}
		if pm.Folder == "" {
			return m, invalid("choose the builder's folder: one of the repository's worktrees, or a new one")
		}
		m.RepoID, m.Worktree, m.OwnerFolder = repo.ID, pm.Folder, true
		m.Branch, m.BaseCommit = gitBranch(pm.Folder), headCommit(pm.Folder)
		cwd = m.Worktree
	}
	_, err := p.spawn(ctx, spawnReq{
		ID: id, Name: pm.Name, Harness: firstNonEmpty(pm.Harness, team.Harness), Model: pm.Model, Via: pm.Via, Cwd: cwd, SkillID: pm.SkillID, ReadDirs: readDirs, TeamID: team.ID,
		TrustFrom: map[bool]string{true: repo.Path}[m.Worktree != ""],
		Decorate: func(s *store.Session) {
			s.TeamID, s.Role, s.SkillID = team.ID, pm.Role, pm.SkillID
		},
	})
	if err != nil {
		if m.Worktree != "" && !m.OwnerFolder {
			_ = removeWorktree(p.childEnv(), repo.Path, m.Worktree, m.Branch, true)
		}
		return m, err
	}
	return m, nil
}

// pickedWorktree checks the folder the owner picked for a builder: a linked worktree of the repository
// (never its main checkout, which stays the owner's) where no other session that writes is running, so
// two writers never share a folder. A helper does not count: it advises and writes only in its temp
// folder. That is its role, as the host started it (a skill helper), never what an agent says; and it is
// held by the team context and a logged stray write (logStrayWrite), not by a hook that denies.
func (p *Pool) pickedWorktree(ctx context.Context, repoPath, folder string) error {
	ws, _ := p.repoWorktrees(ctx, pathIn{Path: repoPath})
	i := slices.IndexFunc(ws.([]Worktree), func(w Worktree) bool { return samePath(w.Path, folder) })
	switch {
	case i < 0:
		return invalid("%s is not a worktree of %s", folder, repoPath)
	case i == 0:
		return invalid("the main checkout stays yours: pick or make a linked worktree for the builder")
	}
	for _, s := range p.st.State().Sessions {
		if s.State == "running" && s.SkillID == "" && within(s.Cwd, folder) {
			return conflict("%s is working in %s, and two sessions that write must not share a folder: pick another worktree", s.Name, filepath.Base(folder))
		}
	}
	return nil
}

type placeIn struct {
	TeamID     string `json:"team_id"`
	SkillID    string `json:"skill_id"`
	Assignment string `json:"assignment,omitempty"`
	Harness    string `json:"harness,omitempty"`
	Model      string `json:"model,omitempty"`
	Via        string `json:"via,omitempty"`
	Parent     string `json:"parent,omitempty"` // the member it goes under (dropped on that card); empty: the main member
	by         string
}

// placeHelperRPC is the Agent pool drop: an owner formation change, approved in the same step.
func (p *Pool) placeHelperRPC(ctx context.Context, in placeIn) (any, error) {
	return p.teamFormation(ctx, formationIn{TeamID: in.TeamID, Change: protocol.FormationChange{Op: "add", SkillID: in.SkillID, Assignment: in.Assignment, Harness: in.Harness, Model: in.Model, Via: in.Via, Parent: in.Parent}})
}

// placeHelper starts a freelancer (a skill helper) in the team, once its formation change is approved.
func (p *Pool) placeHelper(ctx context.Context, in placeIn) (any, error) {
	d := p.st.State().Domain
	team := findTeam(&d, in.TeamID)
	if team == nil || team.State != "active" {
		return nil, conflict("the target team is not active")
	}
	sk := findSkill(&d, in.SkillID)
	if sk == nil {
		return nil, notFound("no active helper %s", in.SkillID)
	}
	hub := teamHubSkill(*sk)
	repo := findRepo(&d, team.RepoID) // nil for a manual group: the helper works in a scratch folder
	task := protocol.Task{Title: team.Name, Objective: team.Goal}
	if t := findTask(&d, team.TaskID); t != nil {
		task = *t
	}
	assignment := firstNonEmpty(in.Assignment, "Assist the team with "+firstNonEmpty(strings.Join(sk.Capabilities, ", "), sk.Name)+" for: "+firstNonEmpty(team.Goal, team.Name))
	ag, note, ok := helperAgent(*sk, in.Harness, team.Harness, p.agentOptions())
	if !ok {
		return nil, protocol.Errorf(protocol.CodeHarnessUnavailable, "%s needs %s, and none is installed here", sk.Name, strings.Join(sk.Requires, " or "))
	}
	if in.Harness != "" && ag != in.Harness { // the owner picked it: start it there or not at all
		return nil, invalid("%s", note)
	}
	// A skill may assist a team more than once, each copy in its own session: a second copy gets
	// its own name (pr-review-agent-2), and with it its own folder and worktree.
	copyN := p.nextCopy(team, *sk)
	pm := protocol.ProposedMember{SkillID: sk.ID, Name: teamMemberName(team, sk.Name, copyN), Role: "helper", Assignment: assignment, Harness: ag, Model: in.Model, Via: in.Via, Copy: copyN}
	var m protocol.Member
	var err error
	if hub || repo == nil {
		m, err = p.startHub(ctx, team, *sk, pm)
	} else {
		m, err = p.startMember(ctx, team, *repo, task, pm, headCommit(repo.Path))
	}
	if err != nil {
		return nil, err
	}
	if slices.ContainsFunc(team.Members, func(x protocol.Member) bool { return x.SessionID == in.Parent && x.State == "active" }) {
		m.Parent = in.Parent
	}
	if err := p.update(func(st *store.State) error {
		t := findTeam(&st.Domain, in.TeamID)
		if t == nil || t.State != "active" {
			return conflict("the team closed meanwhile")
		}
		t.Members = append(t.Members, m)
		return nil
	}); err != nil {
		_ = p.hub.Kill(context.Background(), m.SessionID)
		if m.Worktree != "" {
			_ = removeWorktree(p.childEnv(), repo.Path, m.Worktree, m.Branch, true)
		}
		return nil, err
	}
	p.logLine(m.SessionID, "team: placed as helper in "+team.Name)
	p.forEachMember(team.ID, func(s string) { p.logLine(s, "team: "+m.Name+" joined as helper") })
	return m, nil
}

// nextCopy is the copy number a new member of sk gets on the team: 0 for the first, else one past
// the highest so far (closed members count, so a number is never reused). A copy that left the
// team keeps running in its folder, so a running session of the skill in this team's work folder
// counts as a copy too, and a number whose folder already exists is skipped: a new copy never
// shares a folder of this team.
func (p *Pool) nextCopy(t *protocol.Team, sk protocol.Skill) int {
	n := 0
	for _, m := range t.Members {
		if m.SkillID == sk.ID {
			n = max(n, m.Copy, 1)
		}
	}
	work := p.workDir(t.ID)
	running := map[string]bool{}
	for _, s := range p.st.State().Sessions {
		// A copy that left this team runs on with no team (a helper works in its own folder, so its
		// folder no longer tells), or in this team's work folder (a hub agent).
		if s.State == "running" && s.SkillID == sk.ID && s.TeamID != t.ID && (s.TeamID == "" || s.Cwd != "" && within(s.Cwd, work)) {
			n = max(n, 1)
			running[s.Name] = true
		}
	}
	if n == 0 {
		return 0
	}
	n++
	for {
		if _, err := os.Stat(filepath.Join(work, slugCopy(sk.Name, n))); err != nil && !running[slugCopy(sk.Name, n)] {
			return n
		}
		n++
	}
}

// teamMemberName is copy n's name, slugCopy(skill, n), or the next free variant when a member of
// the team already has it (a renamed member may hold it; every member counts).
func teamMemberName(t *protocol.Team, skill string, n int) string {
	taken := map[string]bool{}
	for _, m := range t.Members {
		taken[m.Name] = true
	}
	for i := max(n, 1); ; i++ {
		if name := slugCopy(skill, i); !taken[name] {
			return name
		}
	}
}

// teamHubSkill: a skill agent that coordinates a team (the marketplace's team-lead-agent), known by its
// team-hub skill. It owns no repository and edits no code.
func teamHubSkill(sk protocol.Skill) bool { return slices.Contains(sk.Capabilities, "team-hub") }

// startHub starts a team-hub agent, or a helper joining a group with no work repository, with no
// worktree. It works in a scratch folder of its own, <store>/work/<team>/<member>, so nothing it or its
// agent drops in its working directory lands in its skill repository; its skills load from sk.Path
// (the context names it, Claude gets --plugin-dir).
func (p *Pool) startHub(ctx context.Context, team *protocol.Team, sk protocol.Skill, pm protocol.ProposedMember) (protocol.Member, error) {
	id := protocol.NewID()
	cwd := filepath.Join(p.workDir(team.ID), slug(pm.Name))
	if pm.Copy >= 2 { // by copy number, not by the name the owner may change
		cwd = filepath.Join(p.workDir(team.ID), slugCopy(sk.Name, pm.Copy))
	}
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		return protocol.Member{}, err
	}
	m := protocol.Member{SessionID: id, Name: pm.Name, Role: pm.Role, SkillID: pm.SkillID, Assignment: pm.Assignment, State: "active", Copy: pm.Copy}
	for _, x := range team.Members {
		if x.Role == "main" && x.State == "active" {
			m.Parent = x.SessionID
		}
	}
	_, err := p.spawn(ctx, spawnReq{
		ID: id, Name: pm.Name, Harness: firstNonEmpty(pm.Harness, team.Harness), Model: pm.Model, Via: pm.Via, Cwd: cwd, SkillID: pm.SkillID, TeamID: team.ID,
		Decorate: func(s *store.Session) {
			s.TeamID, s.Role, s.SkillID = team.ID, pm.Role, pm.SkillID
		},
	})
	return m, err
}

// teamRepos: the team's work repositories, the first one first.
func teamRepos(d *protocol.Domain, t *protocol.Team) []protocol.Repo {
	var out []protocol.Repo
	for _, id := range append([]string{t.RepoID}, t.Repos...) {
		if r := findRepo(d, id); r != nil {
			out = append(out, *r)
		}
	}
	return out
}

// logStrayWrite notes a helper's file edit inside a team repository. Log only: the context forbids it, no hook denies it.
func (p *Pool) logStrayWrite(s store.Session, pl map[string]any) {
	path := changedFile(pl)
	if path == "" || s.SkillID == "" || (!filepath.IsAbs(path) && s.Cwd == "") {
		return
	}
	d := p.st.State().Domain
	t := teamOf(&d, s.ID)
	if t == nil {
		return
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(s.Cwd, path)
	}
	path = filepath.Clean(path)
	for _, r := range teamRepos(&d, t) {
		if within(path, r.Path) {
			p.logLine(s.ID, "helper: wrote in a team repository: "+path)
			return
		}
	}
}

func (p *Pool) forEachMember(teamID string, fn func(sessionID string)) {
	d := p.st.State().Domain
	if t := findTeam(&d, teamID); t != nil {
		for _, m := range t.Members {
			if m.State == "active" {
				fn(m.SessionID)
			}
		}
	}
}

type closeIn struct {
	TeamID       string `json:"team_id"`
	SessionID    string `json:"session_id"`
	KeepWorktree bool   `json:"keep_worktree,omitempty"`
	Reason       string `json:"reason,omitempty"`
	reason, by   string
}

func (p *Pool) member(teamID, sessionID string) (protocol.Team, protocol.Member, protocol.Repo, error) {
	d := p.st.State().Domain
	t := findTeam(&d, teamID)
	if t == nil {
		return protocol.Team{}, protocol.Member{}, protocol.Repo{}, notFound("no team %s", teamID)
	}
	var repo protocol.Repo
	if r := findRepo(&d, t.RepoID); r != nil {
		repo = *r
	}
	found := -1
	for i, m := range t.Members {
		if m.SessionID == sessionID && (found < 0 || m.State == "active" && t.Members[found].State != "active") {
			found = i // a session may also have a closed record here: the active one wins
		}
	}
	if found >= 0 {
		m := t.Members[found]
		if r := findRepo(&d, m.RepoID); r != nil { // a builder works in its own repository
			repo = *r
		}
		return *t, m, repo, nil
	}
	return *t, protocol.Member{}, repo, notFound("not a member of %s", t.Name)
}

// worktreeState reports whether a helper worktree can be removed without losing work.
func worktreeState(repo, wt, branch, base string) (removable bool, reason string) {
	if wt == "" {
		return true, "no worktree (a grouped session)"
	}
	if _, err := os.Stat(wt); errors.Is(err, fs.ErrNotExist) {
		return true, "already gone"
	}
	work, _, err := worktreeChanges(wt)
	if err != nil {
		return false, "git status failed"
	}
	if len(work) > 0 {
		return false, "uncommitted or untracked changes"
	}
	head, _ := exec.Command("git", "-C", wt, "rev-parse", "HEAD").Output()
	h := strings.TrimSpace(string(head))
	if h == base {
		return true, "unchanged"
	}
	main, _ := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
	if exec.Command("git", "-C", repo, "merge-base", "--is-ancestor", h, strings.TrimSpace(string(main))).Run() == nil {
		return true, "integrated"
	}
	return false, "commits on " + branch + " are not integrated"
}

// worktreeChanges lists a worktree's changed and untracked paths (ignored files do not count), apart
// from hooks git-lfs generated into a hooks folder inside the worktree (core.hooksPath=.githooks):
// git-lfs writes any of its hooks the checked-out branch does not track while git checks the worktree
// out, so a worktree nobody touched would otherwise never be clean. Those come back as generated,
// absolute paths.
func worktreeChanges(wt string) (work, generated []string, err error) {
	return worktreeChangesEnv(nil, wt)
}

// worktreeChangesEnv is worktreeChanges with git run in env (nil: the host's).
func worktreeChangesEnv(env []string, wt string) (work, generated []string, err error) {
	st := exec.Command("git", "-C", wt, "status", "--porcelain", "-z", "--untracked-files=all")
	st.Env = env
	out, err := st.Output()
	if err != nil {
		return nil, nil, err
	}
	hk := exec.Command("git", "-C", wt, "rev-parse", "--path-format=absolute", "--git-path", "hooks")
	hk.Env = env
	hooks, _ := hk.Output()
	hookDir := realPath(strings.TrimSpace(string(hooks)))
	recs := strings.Split(string(out), "\x00")
	for i := 0; i < len(recs); i++ {
		r := recs[i]
		if len(r) < 4 {
			continue
		}
		xy, path := r[:2], r[3:]
		if xy[0] == 'R' || xy[0] == 'C' {
			i++ // the next record is the rename's or copy's source
		}
		if abs := filepath.Join(wt, path); xy == "??" && hookDir != "" && realPath(filepath.Dir(abs)) == hookDir && lfsHook(abs) {
			generated = append(generated, abs)
			continue
		}
		work = append(work, path)
	}
	return work, generated, nil
}

// worktreeIgnored lists what git ignores in a worktree (a .env, build output): not work git tracks,
// but removing the worktree deletes it with the folder all the same. An ignored folder is one entry
// ("node_modules/"), never its files.
func worktreeIgnored(wt string) ([]string, error) {
	out, err := exec.Command("git", "-C", wt, "status", "--porcelain", "-z", "--ignored=traditional", "--untracked-files=normal").Output()
	if err != nil {
		return nil, err
	}
	var ignored []string
	for _, r := range strings.Split(string(out), "\x00") {
		if strings.HasPrefix(r, "!! ") {
			ignored = append(ignored, r[3:])
		}
	}
	return ignored, nil
}

// lfsHook reports whether file is one of git-lfs's hooks exactly as git-lfs writes it: a standard LFS
// hook name, and three lines — the /bin/sh shebang, git-lfs's "not found on your path" guard, and
// `git lfs <name> "$@"`. A hook someone wrote or edited and has not committed is work, not this.
func lfsHook(file string) bool {
	name := filepath.Base(file)
	if !slices.Contains([]string{"pre-push", "post-checkout", "post-commit", "post-merge"}, name) {
		return false
	}
	if fi, err := os.Lstat(file); err != nil || !fi.Mode().IsRegular() || fi.Size() > 4096 {
		return false
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return false
	}
	var lines []string
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	return len(lines) == 3 && lines[0] == "#!/bin/sh" && lfsGuard.MatchString(lines[1]) &&
		lines[2] == `git lfs `+name+` "$@"`
}

// lfsGuard is git-lfs's "not found on your path" line, whole: printf (3.x) or echo (2.x) of one
// double-quoted message with nothing in it the shell would run or expand, then exactly "; exit 2; }".
// Anything added to the line makes the hook someone's work.
var lfsGuard = regexp.MustCompile(`^command -v git-lfs >/dev/null 2>&1 \|\| \{ (?:printf >&2 "\\n%s\\n\\n" |echo >&2 )"(?:[^"$` + "`" + `\\]|\\n)*"; exit 2; \}$`)

// removeWorktree removes a worktree without force, so git refuses one with work in it. When the only
// untracked files are hooks git-lfs generated, it forces: deleting them first would not do, as git's
// own status check in a worktree checked out within the last second runs the LFS filter, and git-lfs
// writes them again. rollback also drops the branch a failed launch just created (safe -d only: it
// refuses a branch with commits). Its git calls get env (the pool's childEnv): a branch delete runs the
// reference-transaction hook, which must never see a decision key.
func removeWorktree(env []string, repo, wt, branch string, rollback bool) error {
	args := []string{"-C", repo, "worktree", "remove", wt}
	if work, gen, err := worktreeChanges(wt); err == nil && len(work) == 0 && len(gen) > 0 {
		args = append(args, "--force")
	}
	git := func(args ...string) *exec.Cmd {
		cmd := exec.Command("git", args...)
		cmd.Env = env
		return cmd
	}
	if out, err := git(args...).CombinedOutput(); err != nil {
		if _, serr := os.Stat(wt); !errors.Is(serr, fs.ErrNotExist) {
			return fmt.Errorf("git worktree remove: %s", strings.TrimSpace(string(out)))
		}
		_ = git("-C", repo, "worktree", "prune").Run()
	}
	if rollback && branch != "" {
		_ = git("-C", repo, "branch", "-d", branch).Run()
	}
	return nil
}

// closePreview is the short close review: helper, team and worktree state.
func (p *Pool) closePreview(_ context.Context, in closeIn) (any, error) {
	t, m, repo, err := p.member(in.TeamID, in.SessionID)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"team": t.Name, "member": m, "worktree": m.Worktree}
	if m.Role != "main" {
		ok, why := worktreeState(repo.Path, m.Worktree, m.Branch, m.BaseCommit)
		out["worktree_removable"], out["worktree_state"] = ok, why
		if m.OwnerFolder { // the folder the owner picked: it stays, whatever is in it
			out["worktree_removable"], out["worktree_state"], out["worktree_kept"] = false, "the folder you picked for it", true
		}
	}
	d := p.st.State().Domain
	if sk := findSkill(&d, m.SkillID); sk != nil {
		out["skill"] = sk.Name
	}
	return out, nil
}

// closeHelperRPC is the owner closing a member from its close review: a formation change, approved
// in the same step.
func (p *Pool) closeHelperRPC(ctx context.Context, in closeIn) (any, error) {
	a, err := p.newFormation(in.TeamID, protocol.FormationChange{Op: "remove", SessionID: in.SessionID, Reason: in.Reason}, "pending")
	if err != nil {
		return nil, err
	}
	in.reason, in.by = in.Reason, "owner"
	res, err := p.closeHelper(ctx, in)
	if err != nil {
		p.resolveApproval(a.ID, "denied")
		return nil, err
	}
	p.resolveApproval(a.ID, "approved")
	return res, nil
}

// closeHelper stops the member (a helper or a builder) and removes its worktree when that loses
// nothing. The member's own experience stays under its key; the team's roster records that it left. The registered skill source, the main session and
// the work repository stay.
func (p *Pool) closeHelper(ctx context.Context, in closeIn) (any, error) {
	t, m, repo, err := p.member(in.TeamID, in.SessionID)
	if err != nil {
		return nil, err
	}
	if m.Role == "main" {
		return nil, invalid("the main worker closes with its team")
	}
	if m.State != "active" {
		return nil, conflict("already closed")
	}
	removable, why := worktreeState(repo.Path, m.Worktree, m.Branch, m.BaseCommit)
	if m.OwnerFolder { // the folder the owner picked stays: it is theirs to remove (New session › Existing worktree)
		removable, why, in.KeepWorktree = false, "the folder you picked for it", true
	}
	if !removable && !in.KeepWorktree {
		return nil, conflict("the worktree has %s: preserve or integrate that work, or choose to keep the worktree, then retry", why)
	}
	// Stopped first, and nothing else is torn down unless it stopped: a worker that could not be
	// stopped keeps its session record and worktree, so the close can be retried.
	if s, ok := p.session(m.SessionID); ok && s.State == "running" {
		// not_found: the hub has no worker for it, so nothing runs to stop.
		if err := p.killWorker(ctx, m.SessionID); err != nil && protocol.CodeOf(err) != protocol.CodeNotFound {
			return nil, fmt.Errorf("%s was not closed: its worker could not be stopped: %w", m.Name, err)
		}
	}
	result := map[string]any{}
	if removable && m.Worktree != "" {
		if err := removeWorktree(p.childEnv(), repo.Path, m.Worktree, "", false); err != nil {
			result["worktree"] = "kept: " + err.Error()
		} else {
			result["worktree"] = "removed (" + why + "); branch " + m.Branch + " kept"
		}
	} else if m.Worktree != "" {
		result["worktree"] = "kept at " + m.Worktree + " (" + why + ")"
	}
	err = p.update(func(st *store.State) error {
		tt := findTeam(&st.Domain, t.ID)
		for i := range tt.Members {
			if tt.Members[i].SessionID == m.SessionID {
				tt.Members[i].State = "closed"
			}
		}
		if i := sessionIndex(st, m.SessionID); i >= 0 {
			st.Sessions = append(st.Sessions[:i], st.Sessions[i+1:]...)
		}
		return nil
	})
	p.forEachMember(t.ID, func(s string) { p.logLine(s, "team: helper "+m.Name+" closed") })
	return result, err
}

type teamCloseIn struct {
	TeamID        string `json:"team_id"`
	KeepWorktrees bool   `json:"keep_worktrees,omitempty"`
}

// teamClose closes every helper and dissolves the team. The main session keeps running ungrouped;
// the task stays for the owner to complete.
func (p *Pool) teamClose(ctx context.Context, in teamCloseIn) (any, error) {
	d := p.st.State().Domain
	t := findTeam(&d, in.TeamID)
	if t == nil || t.State != "active" {
		return nil, conflict("the team is not active")
	}
	// Every helper's worktree is checked before any helper closes, so a close refused for one worktree
	// leaves the whole team as it was instead of half closed.
	if !in.KeepWorktrees {
		var held []string
		for _, m := range t.Members {
			if m.Role == "main" || m.State != "active" || m.OwnerFolder {
				continue // an owner-picked folder is kept, so it never holds the close up
			}
			_, _, repo, _ := p.member(t.ID, m.SessionID)
			if ok, why := worktreeState(repo.Path, m.Worktree, m.Branch, m.BaseCommit); !ok {
				held = append(held, m.Name+" ("+why+")")
			}
		}
		if len(held) > 0 {
			return nil, conflict("nothing was closed: the worktree of %s holds work; preserve or integrate it, or keep the worktrees, then retry", strings.Join(held, ", "))
		}
	}
	results := map[string]any{}
	for _, m := range t.Members {
		if m.Role != "main" && m.State == "active" {
			// KeepWorktree: every worktree passed the check above, so one a builder wrote to since then
			// is kept rather than refused, which would leave the team half closed.
			r, err := p.closeHelper(ctx, closeIn{TeamID: t.ID, SessionID: m.SessionID, KeepWorktree: true, reason: "team closed", by: "owner"})
			if err != nil {
				return results, fmt.Errorf("%s: %w", m.Name, err)
			}
			results[m.Name] = r
		}
	}
	err := p.update(func(st *store.State) error {
		tt := findTeam(&st.Domain, t.ID)
		tt.State = "closed"
		for i := range st.Domain.Approvals { // requests for a closed team have nothing left to change
			if a := &st.Domain.Approvals[i]; a.Kind == "formation" && a.TeamID == t.ID && a.State == "pending" {
				a.State = "denied"
			}
		}
		for i := range tt.Members {
			if tt.Members[i].Role == "main" {
				tt.Members[i].State = "closed"
				if j := sessionIndex(st, tt.Members[i].SessionID); j >= 0 {
					st.Sessions[j].TeamID, st.Sessions[j].Role = "", ""
				}
			}
		}
		return nil
	})
	if err == nil {
		p.recordFormation(t.ID, protocol.FormationChange{Op: "remove", Reason: "team closed"}, "close the team")
	}
	return results, err
}

type teamCreateIn struct {
	Name       string   `json:"name"`
	Goal       string   `json:"goal,omitempty"`
	SessionIDs []string `json:"session_ids"`
}

// teamCreate groups running sessions of one harness into a team; the first is the main worker.
func (p *Pool) teamCreate(_ context.Context, in teamCreateIn) (any, error) {
	if strings.TrimSpace(in.Name) == "" || len(in.SessionIDs) == 0 {
		return nil, invalid("a team needs a name and at least one session")
	}
	var team protocol.Team
	err := p.update(func(st *store.State) error {
		team = protocol.Team{ID: protocol.NewID(), Name: strings.TrimSpace(in.Name), Goal: in.Goal, State: "active",
			CreatedAt: now()}
		for k, id := range in.SessionIDs {
			i := sessionIndex(st, id)
			if i < 0 {
				return notFound("no session %s", id)
			}
			s := &st.Sessions[i]
			if !harness.IsAgent(s.Harness) {
				return invalid("%s is a plain terminal; only agent sessions join teams", s.Name)
			}
			// team.Harness is the default for helpers the team starts; members may run any agent.
			if team.Harness == "" {
				team.Harness = s.Harness
			}
			if teamOf(&st.Domain, id) != nil {
				return conflict("%s is already in a team", s.Name)
			}
			role := "helper"
			if k == 0 {
				role = "main"
				for _, r := range st.Domain.Repos {
					if r.Path == s.Cwd {
						team.RepoID = r.ID
					}
				}
			}
			s.TeamID, s.Role = team.ID, role
			parent := ""
			if k > 0 {
				parent = in.SessionIDs[0]
			}
			team.Members = append(team.Members, protocol.Member{SessionID: id, Name: s.Name, Role: role, State: "active", Coordinator: k == 0, Parent: parent})
		}
		st.Domain.Teams = append(st.Domain.Teams, team)
		return nil
	})
	if err == nil {
		p.recordFormation(team.ID, protocol.FormationChange{Op: "add", Reason: "assembled from running sessions"}, "assemble from "+fmt.Sprint(len(team.Members))+" sessions")
	}
	return team, err
}

type addSessionIn struct {
	TeamID    string `json:"team_id"`
	SessionID string `json:"session_id"`
}

func (p *Pool) teamAddSession(_ context.Context, in addSessionIn) (any, error) {
	err := p.update(func(st *store.State) error {
		t := findTeam(&st.Domain, in.TeamID)
		if t == nil || t.State != "active" {
			return conflict("the team is not active")
		}
		i := sessionIndex(st, in.SessionID)
		if i < 0 {
			return notFound("no session")
		}
		s := &st.Sessions[i]
		if !harness.IsAgent(s.Harness) {
			return invalid("only agent sessions join a team (%s)", firstNonEmpty(s.Harness, "shell"))
		}
		if teamOf(&st.Domain, s.ID) != nil {
			return conflict("already in a team")
		}
		s.TeamID, s.Role = t.ID, "helper"
		t.Members = append(t.Members, protocol.Member{SessionID: s.ID, Name: s.Name, Role: "helper", State: "active"})
		return nil
	})
	if err == nil {
		s, _ := p.session(in.SessionID)
		p.recordFormation(in.TeamID, protocol.FormationChange{Op: "add", SessionID: in.SessionID}, "add "+s.Name)
	}
	return nil, err
}

func (p *Pool) setTaskState(id, state, reason string) error {
	return p.update(func(st *store.State) error {
		t := findTask(&st.Domain, id)
		if t == nil {
			return notFound("no task %s", id)
		}
		if t.State == "completed" || t.State == "cancelled" {
			return conflict("the task is already %s", t.State)
		}
		t.State, t.Failure, t.UpdatedAt = state, reason, now()
		for i := range st.Domain.Approvals {
			a := &st.Domain.Approvals[i]
			if a.TaskID == id && a.State == "pending" {
				a.State = "expired"
			}
		}
		return nil
	})
}

type budgetIn struct {
	TeamID    string  `json:"team_id"`
	BudgetUSD float64 `json:"budget_usd"` // 0 clears it
}

// teamBudget sets the owner's budget for a team's job.
func (p *Pool) teamBudget(_ context.Context, in budgetIn) (any, error) {
	if in.BudgetUSD < 0 || in.BudgetUSD > 1e6 {
		return nil, invalid("a budget is between $0 and $1,000,000")
	}
	return nil, p.update(func(st *store.State) error {
		t := findTeam(&st.Domain, in.TeamID)
		if t == nil {
			return notFound("no team %s", in.TeamID)
		}
		t.BudgetUSD = in.BudgetUSD
		return nil
	})
}

type goalIn struct {
	TeamID string `json:"team_id"`
	Goal   string `json:"goal"`
}

// teamGoal changes what the team is working on. The team is the unit and its goal evolves: the
// edit is a direction change on the record (revision, record entry); the members see the new goal
// in their Current task section, with no notice.
func (p *Pool) teamGoal(_ context.Context, in goalIn) (any, error) {
	goal := strings.TrimSpace(in.Goal)
	if goal == "" {
		return nil, invalid("a team needs a goal")
	}
	if len(goal) > 4<<10 {
		return nil, invalid("a goal is limited to 4 KiB")
	}
	if err := p.update(func(st *store.State) error {
		t := findTeam(&st.Domain, in.TeamID)
		if t == nil || t.State != "active" {
			return conflict("the team is not active")
		}
		t.Goal = goal
		if task := findTask(&st.Domain, t.TaskID); task != nil { // a team launched from a task
			task.Objective, task.UpdatedAt = goal, now()
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return nil, nil
}

func (p *Pool) taskComplete(_ context.Context, in idIn) (any, error) {
	return nil, p.setTaskState(in.ID, "completed", "")
}

func (p *Pool) taskCancel(_ context.Context, in idIn) (any, error) {
	return nil, p.setTaskState(in.ID, "cancelled", "")
}

type failIn struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

func (p *Pool) taskFail(_ context.Context, in failIn) (any, error) {
	return nil, p.setTaskState(in.ID, "failed", firstNonEmpty(in.Reason, "marked failed by the owner"))
}

type teamIDIn struct {
	TeamID string `json:"team_id"`
}

// teamDelete removes a closed team and what is recorded for it: its helpers' notes and turns. Member sessions, skill scopes,
// repositories and branches stay.
func (p *Pool) teamDelete(_ context.Context, in teamIDIn) (any, error) {
	db, err := p.agentDB()
	if err != nil {
		return nil, err
	}
	d0 := p.st.State().Domain
	t := findTeam(&d0, in.TeamID)
	if t == nil {
		return nil, notFound("no such team")
	}
	if t.State == "active" {
		return nil, conflict("close the team first")
	}
	if err := db.DeleteTeamRecord(in.TeamID); err != nil {
		return nil, err
	}
	if err := p.update(func(st *store.State) error {
		d := &st.Domain
		d.Teams = slices.DeleteFunc(d.Teams, func(x protocol.Team) bool { return x.ID == in.TeamID })
		d.Messages = slices.DeleteFunc(d.Messages, func(x protocol.TeamMessage) bool { return x.TeamID == in.TeamID })
		d.Approvals = slices.DeleteFunc(d.Approvals, func(x protocol.Approval) bool { return x.TeamID == in.TeamID })
		return nil
	}); err != nil {
		return nil, err
	}
	p.removeTeamScratch(t.ID)
	// Its team-hub agents' scratch folders (t.ID is the id the store gave it, never a path), except one
	// a session still works in: the lead outlives its team's close and may be resumed there.
	return nil, p.removeWorkDir(t.ID)
}

// removeWorkDir deletes a team's scratch folders, keeping each member folder a remaining session's
// working directory is in (the folder or below it).
func (p *Pool) removeWorkDir(teamID string) error {
	dir := p.workDir(teamID)
	var live []string
	for _, s := range p.st.State().Sessions {
		if s.Cwd != "" && (samePath(s.Cwd, dir) || strings.HasPrefix(realPath(s.Cwd), realPath(dir)+"/")) {
			live = append(live, realPath(s.Cwd))
		}
	}
	if len(live) == 0 {
		return os.RemoveAll(dir)
	}
	if slices.Contains(live, realPath(dir)) { // a session works in the team folder itself: keep all of it
		p.logf("pool: team %s deleted; kept %s, a session still works there", teamID, dir)
		return nil
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range ents {
		sub := realPath(filepath.Join(dir, e.Name()))
		if slices.ContainsFunc(live, func(c string) bool { return c == sub || strings.HasPrefix(c, sub+"/") }) {
			p.logf("pool: team %s deleted; kept %s, a session still works there", teamID, sub)
			continue
		}
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// workDir is the scratch folder of a team's members that work outside any repository (team-hub agents):
// <store>/work/<team id>.
func (p *Pool) workDir(teamID string) string { return filepath.Join(p.st.Dir(), "work", teamID) }
