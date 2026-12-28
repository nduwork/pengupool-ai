package pool

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nduwork/pengupool-ai/internal/client"
	"github.com/nduwork/pengupool-ai/internal/harness"
	"github.com/nduwork/pengupool-ai/internal/protocol"
	"github.com/nduwork/pengupool-ai/internal/store"
)

// Session actions the map and the session list offer: rename, describe role, compact, fresh
// context, restart and resume, close, resume a previous conversation, and grouping by drag.

type renameIn struct {
	SessionID string `json:"session_id"`
	Name      string `json:"name"`
}

func (p *Pool) sessionRename(_ context.Context, in renameIn) (any, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, invalid("a name cannot be empty")
	}
	s, ok := p.session(in.SessionID)
	if !ok {
		return nil, notFound("no session %s", in.SessionID)
	}
	err := p.update(func(st *store.State) error {
		if i := sessionIndex(st, in.SessionID); i >= 0 {
			st.Sessions[i].Name = name
		}
		if t := teamOf(&st.Domain, in.SessionID); t != nil {
			for i := range t.Members {
				if t.Members[i].SessionID == in.SessionID {
					t.Members[i].Name = name
				}
			}
		}
		return nil
	})
	if err == nil && s.State == "running" && s.Harness == harness.Claude {
		// Claude keeps its own display name too; it is typed only while the agent is idle, so a
		// rename during a turn waits for the turn's end.
		if s.Status == "idle" {
			_ = p.typeInto(in.SessionID, "/rename "+name+"\r")
		} else {
			p.mu.Lock()
			if p.renames == nil {
				p.renames = map[string]string{}
			}
			p.renames[in.SessionID] = name
			p.mu.Unlock()
		}
	}
	return nil, err
}

// pendingRename types a rename that arrived during a turn, now that the session is idle.
func (p *Pool) pendingRename(id string) {
	p.mu.Lock()
	name, ok := p.renames[id]
	delete(p.renames, id)
	p.mu.Unlock()
	if ok {
		go func() { _ = p.typeInto(id, "/rename "+name+"\r") }() // the Stop hook returns first
	}
}

type teamRenameIn struct {
	TeamID string `json:"team_id"`
	Name   string `json:"name"`
}

// teamRename renames a group; members see the new name in their next team context.
func (p *Pool) teamRename(_ context.Context, in teamRenameIn) (any, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, invalid("a name cannot be empty")
	}
	return nil, p.update(func(st *store.State) error {
		t := findTeam(&st.Domain, in.TeamID)
		if t == nil {
			return notFound("no team %s", in.TeamID)
		}
		t.Name = name
		return nil
	})
}

type describeIn struct {
	SessionID string `json:"session_id"`
	Summary   string `json:"summary"`
}

// sessionDescribe records the session's role; it is shown on the map and injected into team context.
func (p *Pool) sessionDescribe(_ context.Context, in describeIn) (any, error) {
	return nil, p.update(func(st *store.State) error {
		i := sessionIndex(st, in.SessionID)
		if i < 0 {
			return notFound("no session %s", in.SessionID)
		}
		st.Sessions[i].Summary = strings.TrimSpace(in.Summary)
		if t := teamOf(&st.Domain, in.SessionID); t != nil {
			for k := range t.Members {
				if t.Members[k].SessionID == in.SessionID && in.Summary != "" {
					t.Members[k].Assignment = strings.TrimSpace(in.Summary)
				}
			}
		}
		return nil
	})
}

type slashIn struct {
	SessionID string `json:"session_id"`
	Command   string `json:"command"` // compact | clear
}

// sessionSlash runs a harness slash command the owner asked for (never a team message): the
// agent's own compact and fresh-context commands.
func (p *Pool) sessionSlash(_ context.Context, in slashIn) (any, error) {
	s, ok := p.session(in.SessionID)
	if !ok || s.State != "running" {
		return nil, conflict("the session is not running")
	}
	a, _ := harness.Find(s.Harness)
	c := map[string]string{"compact": a.Compact, "clear": a.Clear}[in.Command]
	if c == "" {
		return nil, invalid("%s has no %s command", firstNonEmpty(s.Harness, "this session"), in.Command)
	}
	if s.Status == "working" {
		return nil, conflict("%s is working; wait until it is idle", s.Name)
	}
	if err := p.typeInto(in.SessionID, c+"\r"); err != nil {
		return nil, protocol.Errorf(protocol.CodeUnavailable, "%v", err)
	}
	p.logLine(in.SessionID, "owner: "+c)
	return nil, nil
}

// typeInto writes owner-initiated bytes to a session's PTY through the host, without the lease.
func (p *Pool) typeInto(id, text string) error {
	if p.testKeys != nil {
		return p.testKeys(id, text)
	}
	// Claude's TUI takes a pasted command and its Enter as one paste; send Enter separately.
	return p.input(id, strings.TrimSuffix(text, "\r"), "\r")
}

// pressKey sends one key, such as Esc, with no Enter after it.
func (p *Pool) pressKey(id, key string) error {
	if p.testKeys != nil {
		return p.testKeys(id, key)
	}
	return p.input(id, key)
}

// input attaches to the session and writes each chunk as its own input frame.
func (p *Pool) input(id string, chunks ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := client.Dial(ctx, filepath.Join(p.st.Dir(), store.RunDir, "hub.sock"), protocol.KindCLI, "pengupool action")
	if err != nil {
		return err
	}
	defer c.Close()
	if _, err := c.Call(ctx, c.HelloMessage()); err != nil {
		return err
	}
	att := &protocol.Message{ID: protocol.NewID(), Type: protocol.TypeSessionAttach, SessionID: id, Channel: 7, Kind: string(protocol.KindCLI)}
	if err := c.Send(att); err != nil {
		return err
	}
	for {
		f, err := c.Next(ctx)
		if err != nil {
			return err
		}
		if f.Header.Type != protocol.FrameControl {
			continue
		}
		m, err := protocol.DecodeControl(f)
		if err != nil {
			return err
		}
		if m.Type == protocol.TypeError {
			return errors.New(m.Message)
		}
		if m.ID == att.ID && m.Type == protocol.TypeSessionAttached {
			break
		}
	}
	for _, chunk := range chunks {
		if chunk == "" {
			continue
		}
		if err := c.WriteFrame(protocol.Frame{Header: protocol.Header{Type: protocol.FrameInput, Channel: 7, Length: uint32(len(chunk))}, Payload: []byte(chunk)}); err != nil {
			return err
		}
		time.Sleep(150 * time.Millisecond)
	}
	_ = c.Send(&protocol.Message{ID: protocol.NewID(), Type: protocol.TypeSessionDetach, SessionID: id, Channel: 7})
	return nil
}

// sessionRestart stops the agent and starts it again under the same session id: resumed from its
// conversation, or fresh when it saved none. A removed agent or a deleted helper is refused before it
// is stopped, and an agent that exits right after restarting fails the request.
func (p *Pool) sessionRestart(ctx context.Context, in sessionIn) (any, error) {
	s, ok := p.session(in.SessionID)
	if !ok {
		return nil, notFound("no session %s", in.SessionID)
	}
	if err := p.canRelaunch(s); err != nil {
		return nil, err
	}
	if err := p.restartByHand(s); err != nil {
		return nil, err
	}
	resumeID := resumeIDOf(s)
	if err := p.stopWorker(ctx, s); err != nil {
		return nil, ownerReads(s.Name, err)
	}
	if s, _ = p.session(s.ID); s.State == "running" {
		return nil, conflict("%s was still running 5 s after it was told to stop", s.Name)
	}
	res, err := p.relaunch(ctx, s, resumeID)
	if err != nil {
		return nil, err
	}
	if why := p.watchRelaunch(s.ID); why != "" {
		p.logLine(s.ID, "session: "+why)
		return nil, conflict("%s: %s", s.Name, why)
	}
	return res, nil
}

// ownerReads turns an unavailable error into a conflict naming the session: the app shows no toast for
// unavailable, and these are failures the owner asked about and must read.
func ownerReads(name string, err error) error {
	if pe := (*protocol.Error)(nil); errors.As(err, &pe) && pe.Code == protocol.CodeUnavailable {
		return conflict("%s: %s", name, pe.Message)
	}
	return err
}

// stopWorker stops a running session's worker and waits up to 5 s for it to read as stopped.
func (p *Pool) stopWorker(ctx context.Context, s store.Session) error {
	if s.State != "running" {
		return nil
	}
	if err := p.killWorker(ctx, s.ID); err != nil {
		return err
	}
	for i := 0; i < 50; i++ {
		if cur, _ := p.session(s.ID); cur.State != "running" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil
}

// killWorker stops a session's worker: through the hub, or testKill in tests.
func (p *Pool) killWorker(ctx context.Context, id string) error {
	if p.testKill != nil {
		return p.testKill(id)
	}
	return p.hub.Kill(ctx, id)
}

// sessionClose stops a session and takes it off the map. A team helper in its own worktree simply
// closes: it leaves the team, and its worktree goes when that loses nothing, else stays on disk. A
// team's main worker leaves the team first.
func (p *Pool) sessionClose(ctx context.Context, in sessionIn) (any, error) {
	d := p.st.State().Domain
	if t := teamOf(&d, in.SessionID); t != nil {
		for _, m := range t.Members {
			if m.SessionID == in.SessionID && m.State == "active" && (m.Worktree != "" || m.SkillID != "") && m.Role != "main" {
				return p.closeHelperRPC(ctx, closeIn{TeamID: t.ID, SessionID: m.SessionID, KeepWorktree: true, Reason: "closed on the map"})
			}
		}
		if _, err := p.teamGroup(ctx, groupIn{SessionID: in.SessionID, alone: true}); err != nil {
			return nil, err
		}
	}
	if s, ok := p.session(in.SessionID); ok && s.State == "running" {
		if err := p.hub.Kill(ctx, in.SessionID); err != nil {
			return nil, err
		}
	}
	return p.forget(ctx, in)
}

type groupIn struct {
	SessionID string `json:"session_id"`
	ParentID  string `json:"parent_id,omitempty"` // empty: the top level
	// alone takes only this session off its team (a close): its children move up to its parent, and
	// a main worker's team ends.
	alone bool
	// Ungroup takes the session off its team, which goes on without it: the session stays running,
	// ungrouped, and its children move up to its parent.
	Ungroup bool `json:"ungroup,omitempty"`
}

// teamGroup is the map's drag: put a session under another, or on the empty canvas. The session
// moves with everything under it, in the same shape: under a session of another team (or of none,
// which forms one) the subtree joins there, a main worker bringing its whole team; on the canvas a
// subtree becomes a team of its own, rooted at the moved session. One harness per team is not
// required; no loops. The owner's drag is the approval of the formation change; it is recorded, and
// the roster updated, like any other.
//
// The rules left are the ones that keep the roster whole: a session cannot join itself or its own
// descendant (no cycles), only agent sessions group (a plain terminal cannot receive team messages),
// and the main worker is the team's one root (move its team onto another session instead). A refused
// move says why, to the owner and in the daemon's log.
func (p *Pool) teamGroup(ctx context.Context, in groupIn) (any, error) {
	moved, from, to, err := p.regroup(ctx, in)
	if err != nil {
		p.logf("pool: move %s refused: %v", in.SessionID, err)
		return nil, err
	}
	if from == to {
		return nil, nil
	}
	for _, id := range moved {
		s, _ := p.session(id)
		if from != "" {
			p.recordFormation(from, protocol.FormationChange{Op: "remove", SessionID: id, Reason: "regrouped on the map"}, "remove "+s.Name)
		}
		if to != "" {
			p.recordFormation(to, protocol.FormationChange{Op: "add", SessionID: id}, "add "+s.Name)
		}
	}
	return nil, nil
}

// regroup changes the state for teamGroup: the sessions that changed team, from which team to which.
func (p *Pool) regroup(_ context.Context, in groupIn) (moved []string, from, to string, err error) {
	err = p.update(func(st *store.State) error {
		si := sessionIndex(st, in.SessionID)
		if si < 0 {
			return notFound("no session %s", in.SessionID)
		}
		src := &st.Sessions[si]
		if in.ParentID == in.SessionID {
			return invalid("a session cannot be grouped under itself")
		}
		cur := teamOf(&st.Domain, in.SessionID)
		if cur != nil {
			from = cur.ID
		}
		if in.alone {
			if cur != nil {
				leaveAlone(st, cur, in.SessionID)
			}
			return nil
		}
		if in.Ungroup {
			switch {
			case cur == nil:
				to = from
			case teamRole(cur, in.SessionID) == "main":
				return invalid("%s is the main worker of %s, the team's root: move the team onto another session, or close it", src.Name, cur.Name)
			default:
				to = ""
				leaveKeeping(st, cur, in.SessionID)
				moved = []string{in.SessionID}
			}
			return nil
		}
		var target *protocol.Team
		if in.ParentID != "" {
			pi := sessionIndex(st, in.ParentID)
			if pi < 0 {
				return notFound("no session %s", in.ParentID)
			}
			parent := &st.Sessions[pi]
			// Any two agents may share a team: messages go through PenguPool, which delivers each in
			// the recipient's own way. A plain terminal cannot take part.
			if !harness.IsAgent(src.Harness) || !harness.IsAgent(parent.Harness) {
				return invalid("only agent sessions group (%s, %s)", firstNonEmpty(src.Harness, "shell"), firstNonEmpty(parent.Harness, "shell"))
			}
			target = teamOf(&st.Domain, in.ParentID)
			if cur != nil && target != nil && cur.ID == target.ID {
				// A move inside the team: its subtree comes along by its parent links; refuse a loop.
				to = cur.ID
				for p, n := in.ParentID, 0; p != "" && n <= len(cur.Members); p, n = effectiveParent(cur, p), n+1 {
					if p == in.SessionID {
						return invalid("that would put %s under its own descendant", src.Name)
					}
				}
				for i := range cur.Members {
					if cur.Members[i].SessionID == in.SessionID && cur.Members[i].State == "active" {
						if cur.Members[i].Role == "main" {
							return invalid("the main worker is the team's root; move the team onto a session of another team instead")
						}
						cur.Members[i].Parent = in.ParentID
					}
				}
				return nil
			}
		}
		// The subtree that moves, parents first; a session on no team moves alone. A helper started on
		// its own carries its skill on the session, so it joins as a helper.
		sub := []protocol.Member{{SessionID: src.ID, Name: src.Name, State: "active", Assignment: src.Summary, SkillID: src.SkillID}}
		// A session that left a team (or whose team ended) still works in its worktree: it brings the
		// worktree back from the closed record that kept it.
		old, hadWorktree := closedWorktree(st, src.ID)
		if cur == nil && hadWorktree {
			sub[0].SkillID, sub[0].RepoID, sub[0].Worktree, sub[0].Branch, sub[0].BaseCommit = firstNonEmpty(old.SkillID, src.SkillID), old.RepoID, old.Worktree, old.Branch, old.BaseCommit
		}
		if cur != nil {
			sub = subtree(cur, in.SessionID)
			if len(sub) == 0 {
				return notFound("%s is not active on its team", src.Name)
			}
		}
		if in.ParentID == "" {
			switch {
			case cur == nil, sub[0].Role == "main":
				to = from
				return nil // already a root
			}
		}
		// Take the subtree off its team; what is left ends when it is one member or none.
		if cur != nil {
			in := map[string]bool{}
			for _, m := range sub {
				in[m.SessionID] = true
			}
			out := cur.Members[:0]
			for _, m := range cur.Members {
				if !in[m.SessionID] || m.State != "active" {
					out = append(out, m)
				}
			}
			cur.Members = out
			if activeMembers(cur) <= 1 {
				dissolve(st, cur)
			}
		}
		// A new team only now: appending to the teams may move them, and cur with them.
		if in.ParentID == "" {
			target = newTeam(st, &st.Sessions[si])
			// The new team's root keeps its worktree, branch and repository: it stays a worktree session.
			r := &target.Members[0]
			r.SkillID, r.RepoID, r.Worktree, r.Branch, r.BaseCommit = sub[0].SkillID, sub[0].RepoID, sub[0].Worktree, sub[0].Branch, sub[0].BaseCommit
			if r.Worktree != "" && r.RepoID == "" && cur != nil {
				r.RepoID = cur.RepoID
			}
			// The team works in the repository its root's worktree is in (placeHelper and the one-team-
			// per-repository check read the team's).
			if target.RepoID == "" {
				target.RepoID = r.RepoID
			}
			sub = sub[1:]
		} else {
			if target = teamOf(&st.Domain, in.ParentID); target == nil {
				target = newTeam(st, &st.Sessions[sessionIndex(st, in.ParentID)])
			}
			sub[0].Parent = in.ParentID
		}
		to = target.ID
		if cur == nil && hadWorktree {
			dropClosed(st, src.ID) // the live record carries the worktree now
		}
		for _, m := range sub {
			if m.Worktree != "" && m.RepoID == "" && cur != nil {
				m.RepoID = cur.RepoID // the worktree stays in the repository it was made in
			}
			m.Role, m.Coordinator, m.State = "helper", false, "active"
			if m.RepoID != "" && m.RepoID != target.RepoID && !slices.Contains(target.Repos, m.RepoID) {
				target.Repos = append(target.Repos, m.RepoID) // the team's context names every repository it works in
			}
			target.Members = append(target.Members, m)
			if j := sessionIndex(st, m.SessionID); j >= 0 {
				st.Sessions[j].TeamID, st.Sessions[j].Role = target.ID, "helper"
			}
		}
		moved = append(moved, src.ID)
		for _, m := range sub {
			if m.SessionID != src.ID {
				moved = append(moved, m.SessionID)
			}
		}
		return nil
	})
	return moved, from, to, err
}

// newTeam forms a team rooted at a session, which becomes its main worker.
func newTeam(st *store.State, root *store.Session) *protocol.Team {
	st.Domain.Teams = append(st.Domain.Teams, protocol.Team{
		ID: protocol.NewID(), Name: root.Name, Harness: root.Harness, State: "active", CreatedAt: now(),
		Members: []protocol.Member{{SessionID: root.ID, Name: root.Name, Role: "main", Coordinator: true, State: "active", Assignment: root.Summary}},
	})
	t := &st.Domain.Teams[len(st.Domain.Teams)-1]
	for _, r := range st.Domain.Repos {
		if r.Path == root.Cwd {
			t.RepoID = r.ID
		}
	}
	root.TeamID, root.Role = t.ID, "main"
	return t
}

// subtree is a member and every active member under it, parents first, each with its parent named
// (a helper with no parent hangs under the main worker).
func subtree(t *protocol.Team, id string) []protocol.Member {
	var out []protocol.Member
	for _, m := range t.Members {
		if m.SessionID == id && m.State == "active" {
			out = append(out, m)
		}
	}
	seen := map[string]bool{id: true}
	for i := 0; i < len(out); i++ {
		for _, m := range t.Members {
			if m.State == "active" && !seen[m.SessionID] && effectiveParent(t, m.SessionID) == out[i].SessionID {
				seen[m.SessionID] = true
				m.Parent = out[i].SessionID
				out = append(out, m)
			}
		}
	}
	return out
}

// effectiveParent is a member's parent on the tree: its own while that is an active member, else the
// main worker's (a helper with none, or whose parent was closed, hangs there on the map).
func effectiveParent(t *protocol.Team, id string) string {
	active := func(id string) bool {
		return slices.ContainsFunc(t.Members, func(m protocol.Member) bool { return m.SessionID == id && m.State == "active" })
	}
	for _, m := range t.Members {
		if m.SessionID == id && m.State == "active" {
			if m.Role == "main" {
				return ""
			}
			if m.Parent != "" && active(m.Parent) {
				return m.Parent
			}
		}
	}
	for _, m := range t.Members {
		if m.Role == "main" && m.State == "active" && m.SessionID != id {
			return m.SessionID
		}
	}
	return ""
}

// leaveAlone takes one session off its team: its children move up to its parent, and a main worker's
// team ends.
func leaveAlone(st *store.State, t *protocol.Team, id string) {
	var me protocol.Member
	for _, m := range t.Members {
		if m.SessionID == id && m.State == "active" {
			me = m
		}
	}
	if me.Role == "main" {
		dissolve(st, t)
		return
	}
	out := t.Members[:0]
	for _, m := range t.Members {
		if m.SessionID == id {
			continue
		}
		if m.Parent == id {
			m.Parent = me.Parent
		}
		out = append(out, m)
	}
	t.Members = out
	if j := sessionIndex(st, id); j >= 0 {
		st.Sessions[j].TeamID, st.Sessions[j].Role = "", ""
	}
	if activeMembers(t) <= 1 {
		dissolve(st, t)
	}
}

// closedWorktree is the worktree record kept for a session that is on no team: its latest closed
// member record that has one (left through leaveKeeping, or closed when its team ended).
func closedWorktree(st *store.State, id string) (protocol.Member, bool) {
	for i := len(st.Domain.Teams) - 1; i >= 0; i-- {
		ms := st.Domain.Teams[i].Members
		for j := len(ms) - 1; j >= 0; j-- {
			if ms[j].SessionID == id && ms[j].State != "active" && ms[j].Worktree != "" {
				return ms[j], true
			}
		}
	}
	return protocol.Member{}, false
}

// dropClosed removes the closed worktree records of a session that has joined a team again, so a
// team never holds two records of one session.
func dropClosed(st *store.State, id string) {
	for i := range st.Domain.Teams {
		out := st.Domain.Teams[i].Members[:0]
		for _, m := range st.Domain.Teams[i].Members {
			if !(m.SessionID == id && m.State != "active" && m.Worktree != "") {
				out = append(out, m)
			}
		}
		st.Domain.Teams[i].Members = out
	}
}

// teamRole is a member's role on the team, "" when it is not an active member.
func teamRole(t *protocol.Team, id string) string {
	for _, m := range t.Members {
		if m.SessionID == id && m.State == "active" {
			return m.Role
		}
	}
	return ""
}

// leaveKeeping takes a non-main member off its team like leaveAlone, but a worktree session stays
// on the roster as closed, so the worktree and branch it was working in are still on the record.
func leaveKeeping(st *store.State, t *protocol.Team, id string) {
	var keep protocol.Member
	for _, m := range t.Members {
		if m.SessionID == id && m.State == "active" && m.Worktree != "" {
			keep = m
		}
	}
	leaveAlone(st, t, id)
	if keep.SessionID != "" {
		keep.State, keep.Parent = "closed", ""
		t.Members = append(t.Members, keep)
	}
}

func activeMembers(t *protocol.Team) int {
	n := 0
	for _, m := range t.Members {
		if m.State == "active" {
			n++
		}
	}
	return n
}

func parentOf(t *protocol.Team, id string) string {
	for _, m := range t.Members {
		if m.SessionID == id {
			return m.Parent
		}
	}
	return ""
}

// dissolve ends a team: every member is closed and off the team. A worktree member's closed record
// keeps its worktree, branch and repository, so the session brings them along when it joins a team again.
func dissolve(st *store.State, t *protocol.Team) {
	t.State = "closed"
	for i := range t.Members {
		t.Members[i].State = "closed"
		if j := sessionIndex(st, t.Members[i].SessionID); j >= 0 {
			st.Sessions[j].TeamID, st.Sessions[j].Role = "", ""
		}
	}
}

// PreviousSession is a past harness conversation that can be resumed as a session.
type PreviousSession struct {
	Harness    string `json:"harness"`
	ID         string `json:"id"`         // conversation id
	Transcript string `json:"transcript"` // file
	Cwd        string `json:"cwd"`
	Title      string `json:"title"`
	Modified   string `json:"modified"`
	Live       bool   `json:"live"` // already a running session here
}

type previousIn struct {
	Cwd   string `json:"cwd,omitempty"`
	Limit int    `json:"limit,omitempty"`
}

// sessionPrevious lists resumable Claude and OMP conversations, newest first.
func (p *Pool) sessionPrevious(_ context.Context, in previousIn) (any, error) {
	home, _ := os.UserHomeDir()
	live := map[string]bool{}
	for _, s := range p.st.State().Sessions {
		if s.State == "running" && s.ConvID != "" {
			live[s.ConvID] = true
		}
	}
	type file struct {
		harness, path string
		mod           time.Time
	}
	var files []file
	collect := func(h, root string) {
		_ = filepath.WalkDir(root, func(path string, e os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if e.IsDir() {
				if strings.Count(strings.TrimPrefix(path, root), string(os.PathSeparator)) > 1 {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(path, ".jsonl") {
				if info, err := e.Info(); err == nil && info.Size() > 0 {
					files = append(files, file{h, path, info.ModTime()})
				}
			}
			return nil
		})
	}
	collect(harness.Claude, filepath.Join(home, ".claude", "projects"))
	collect(harness.OMP, filepath.Join(home, ".omp", "agent", "sessions"))
	sort.Slice(files, func(i, j int) bool { return files[i].mod.After(files[j].mod) })
	limit := in.Limit
	if limit <= 0 || limit > 200 {
		limit = 60
	}
	var out []PreviousSession
	for _, f := range files {
		if len(out) >= limit {
			break
		}
		ps := readTranscriptHead(f.harness, f.path)
		if ps.ID == "" || (in.Cwd != "" && ps.Cwd != in.Cwd) {
			continue
		}
		ps.Modified = store.RFC3339(f.mod)
		ps.Live = live[ps.ID]
		out = append(out, ps)
	}
	return out, nil
}

// readTranscriptHead takes the conversation id, cwd and first user prompt from a transcript.
func readTranscriptHead(h, path string) PreviousSession {
	ps := PreviousSession{Harness: h, Transcript: path}
	f, err := os.Open(path)
	if err != nil {
		return ps
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 8<<20)
	for n := 0; sc.Scan() && n < 200; n++ {
		var rec struct {
			Type      string `json:"type"`
			SessionID string `json:"sessionId"`
			ID        string `json:"id"`
			Cwd       string `json:"cwd"`
			IsMeta    bool   `json:"isMeta"`
			Message   struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &rec) != nil {
			continue
		}
		if ps.ID == "" {
			if h == harness.Claude && rec.SessionID != "" {
				ps.ID = rec.SessionID
			}
			if h == harness.OMP && rec.Type == "session" && rec.ID != "" {
				ps.ID = rec.ID
			}
		}
		if ps.Cwd == "" && rec.Cwd != "" {
			ps.Cwd = rec.Cwd
		}
		if ps.Title == "" && rec.Message.Role == "user" && !rec.IsMeta {
			t := strings.TrimSpace(contentText(rec.Message.Content))
			if t != "" && !strings.HasPrefix(t, "<") {
				t = redact(t) // the resume list shows it
				if c := clipRunes(t, 120); c != t {
					t = c + "…"
				}
				ps.Title = t
			}
		}
		if ps.ID != "" && ps.Cwd != "" && ps.Title != "" {
			break
		}
	}
	if h == harness.OMP && ps.ID == "" {
		ps.ID = strings.TrimSuffix(filepath.Base(path), ".jsonl")
	}
	return ps
}

type adoptIn struct {
	Harness    string `json:"harness"`
	ID         string `json:"id"`
	Transcript string `json:"transcript,omitempty"`
	Cwd        string `json:"cwd"`
	Name       string `json:"name,omitempty"`
	ParentID   string `json:"parent_id,omitempty"`
}

// sessionAdopt resumes a previous conversation as a new session (optionally under a parent).
func (p *Pool) sessionAdopt(ctx context.Context, in adoptIn) (any, error) {
	if in.Harness != harness.Claude && in.Harness != harness.OMP {
		return nil, invalid("resume a Claude or OMP conversation")
	}
	for _, s := range p.st.State().Sessions {
		if s.State == "running" && s.ConvID == in.ID {
			return nil, conflict("%s is already running as %s", in.ID, s.Name)
		}
	}
	repo, err := p.resolveSource(ctx, sourceIn{Kind: "local", Path: in.Cwd})
	if err != nil {
		return nil, err
	}
	resume := in.ID
	if in.Harness == harness.OMP && in.Transcript != "" {
		resume = in.Transcript
	}
	name := firstNonEmpty(strings.TrimSpace(in.Name), p.uniqueName(repo.Name+"-"+in.Harness))
	s, err := p.spawn(ctx, spawnReq{Name: name, Harness: in.Harness, Cwd: repo.Path, Resume: resume,
		Decorate: func(x *store.Session) { x.ConvID, x.Transcript = in.ID, in.Transcript }})
	if err != nil {
		return nil, err
	}
	if in.ParentID != "" {
		if _, err := p.teamGroup(ctx, groupIn{SessionID: s.ID, ParentID: in.ParentID}); err != nil {
			p.logf("pool: adopt %s under %s: %v", s.ID, in.ParentID, err)
		}
	}
	return s.View(), nil
}

// uniqueName returns base, or base-2, base-3… when another session already has it.
func (p *Pool) uniqueName(base string) string {
	taken := map[string]bool{}
	for _, s := range p.st.State().Sessions {
		taken[s.Name] = true
	}
	if !taken[base] {
		return base
	}
	for i := 2; ; i++ {
		n := base + "-" + itoa(i)
		if !taken[n] {
			return n
		}
	}
}

func itoa(i int) string {
	b := []byte{}
	for i > 0 {
		b = append([]byte{byte('0' + i%10)}, b...)
		i /= 10
	}
	return string(b)
}

// Worktree is one `git worktree` of a repository.
type Worktree struct {
	Path   string `json:"path"`
	Branch string `json:"branch"`
	Main   bool   `json:"main"`
	Ours   bool   `json:"ours,omitempty"` // made in PenguPool's own worktrees folder, not elsewhere
}

type pathIn struct {
	Path string `json:"path"`
}

// repoWorktrees lists a repository's worktrees for the Agent pool drawer.
func (p *Pool) repoWorktrees(ctx context.Context, in pathIn) (any, error) {
	in.Path = expandPath(in.Path)
	out, err := exec.CommandContext(ctx, "git", "-C", in.Path, "worktree", "list", "--porcelain").Output()
	if err != nil {
		return []Worktree{}, nil
	}
	var wts []Worktree
	var cur Worktree
	for _, line := range strings.Split(string(out)+"\n", "\n") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			cur = Worktree{Path: strings.TrimPrefix(line, "worktree ")}
		case strings.HasPrefix(line, "branch "):
			cur.Branch = strings.TrimPrefix(strings.TrimPrefix(line, "branch "), "refs/heads/")
		case line == "":
			if cur.Path != "" {
				cur.Main = len(wts) == 0
				cur.Ours = within(cur.Path, filepath.Join(p.st.Dir(), "worktrees"))
				wts = append(wts, cur)
				cur = Worktree{}
			}
		}
	}
	p.nameWorktrees(wts, in.Path)
	return wts, nil
}

// nameWorktrees gives each worktree the spelling a running session or the caller uses for it: git
// reports real paths (/private/var), while a session keeps the path it was started with (/var). The
// order of known is fixed, so every caller gets the same answer.
func (p *Pool) nameWorktrees(wts []Worktree, caller string) {
	var known []string
	for _, s := range p.st.State().Sessions {
		if s.State == "running" && s.Cwd != "" {
			known = append(known, s.Cwd)
		}
	}
	slices.Sort(known)
	known = append(known, caller)
	named := make([]bool, len(wts))
	for i := range wts {
		if slices.Contains(known, wts[i].Path) {
			named[i] = true
			continue
		}
		for _, k := range known {
			if samePath(k, wts[i].Path) {
				wts[i].Path, named[i] = k, true
				break
			}
		}
	}
	// A session in a worktree's subfolder: name the worktree by the session's spelling of its root.
	for _, k := range known {
		rk, best := realPath(k), -1
		for i := range wts {
			if rw := realPath(wts[i].Path); strings.HasPrefix(rk, rw+"/") && (best < 0 || len(rw) > len(realPath(wts[best].Path))) {
				best = i
			}
		}
		if best < 0 || named[best] {
			continue
		}
		if sub := strings.TrimPrefix(rk, realPath(wts[best].Path)); strings.HasSuffix(k, sub) {
			wts[best].Path, named[best] = strings.TrimSuffix(k, sub), true
		}
	}
}

// repoBranches lists a repository's local branches for New session's New worktree, its default branch
// first (origin's HEAD when that branch is here, else main or master, else the checked-out one), so
// From starts there; none for a folder that is not a Git repository.
func (p *Pool) repoBranches(ctx context.Context, in pathIn) (any, error) {
	in.Path = expandPath(in.Path)
	out, err := exec.CommandContext(ctx, "git", "-C", in.Path, "for-each-ref", "--format=%(HEAD)%(refname:short)", "--sort=-committerdate", "refs/heads").Output()
	branches, head := []string{}, ""
	if err != nil {
		return branches, nil
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		b, cur := strings.CutPrefix(line, "*")
		if b = strings.TrimSpace(b); b == "" {
			continue
		}
		if cur {
			head = b
		}
		branches = append(branches, b)
	}
	origin, _ := exec.CommandContext(ctx, "git", "-C", in.Path, "symbolic-ref", "--short", "refs/remotes/origin/HEAD").Output()
	for _, d := range []string{strings.TrimPrefix(strings.TrimSpace(string(origin)), "origin/"), "main", "master", head} {
		if i := slices.Index(branches, d); d != "" && i >= 0 {
			return append(append([]string{d}, branches[:i]...), branches[i+1:]...), nil
		}
	}
	return branches, nil
}

type checkoutIn struct {
	Path   string `json:"path"`
	Branch string `json:"branch"`
}

// repoCheckout switches a folder (a repository's checkout or one of its worktrees) to another of its
// local branches, for the owner only. A team builder's folder switches too (a builder stays in its folder
// and changes branch as its work needs); the team's record follows. git's own refusal (work that would
// be lost, a branch checked out in another worktree) is the error, and nothing changes. A subfolder
// stands for its checkout. The sessions anywhere in that checkout show the new branch at once.
func (p *Pool) repoCheckout(ctx context.Context, in checkoutIn) (any, error) {
	bs, _ := p.repoBranches(ctx, pathIn{Path: in.Path})
	if in.Branch == "" || strings.HasPrefix(in.Branch, "-") || !slices.Contains(bs.([]string), in.Branch) {
		return nil, invalid("choose one of the repository's branches")
	}
	// git switches the whole checkout a subfolder is in: work on its root.
	top, err := exec.CommandContext(ctx, "git", "-C", in.Path, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return nil, invalid("%s is not in a Git checkout", in.Path)
	}
	root := realPath(strings.TrimSpace(string(top)))
	// A session in this checkout: under its root and not in a repository nested there (a submodule, a
	// nested clone or worktree), which keeps its own branch.
	inRoot := func(dir string) bool {
		r := realPath(dir)
		if r != root && !strings.HasPrefix(r, root+string(filepath.Separator)) {
			return false
		}
		t, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--show-toplevel").Output()
		return err == nil && realPath(strings.TrimSpace(string(t))) == root
	}
	st := p.st.State()
	// Before the switch, while every session's folder still exists (the new branch may not have it).
	// git runs outside the state lock.
	here := map[string]bool{}
	for _, s := range st.Sessions {
		if inRoot(s.Cwd) {
			here[s.ID] = true
			if s.SkillID != "" && s.State == "running" {
				return nil, conflict("%s is a helper: %s", s.Name, helperStays)
			}
		}
	}
	for _, sk := range st.Domain.Skills { // a helper's clone stays on main, whether a session of it runs or not
		if _, own := p.ownClone(ctx, sk.Path); sk.Source == "git" && own && inRoot(sk.Path) {
			return nil, conflict("%s is a helper: %s", sk.Name, helperStays)
		}
	}
	// A hook git-lfs generated into a hooks folder in the checkout is untracked, and git will not switch
	// to a branch that tracks that file ("would be overwritten"): set it aside, the branch's own copy
	// replaces it, and put it back if git refuses.
	aside := map[string][]byte{}
	if _, gen, err := worktreeChanges(root); err == nil {
		for _, f := range gen {
			rel, _ := filepath.Rel(root, f)
			if exec.CommandContext(ctx, "git", "-C", root, "cat-file", "-e", in.Branch+":"+filepath.ToSlash(rel)).Run() != nil {
				continue
			}
			if b, err := os.ReadFile(f); err == nil && os.Remove(f) == nil {
				aside[f] = b
			}
		}
	}
	// git switch also exits non-zero when it switched and the branch's post-checkout hook then failed
	// (git-lfs's, with git-lfs not on the host's PATH). Whether the checkout is on the branch now
	// decides it, not the exit code: a switch that happened is reported as one, with the hook's words.
	warning := ""
	sw := exec.CommandContext(ctx, "git", "-C", root, "switch", in.Branch)
	sw.Env = p.childEnv() // a post-checkout hook runs: never with a decision key
	if out, err := sw.CombinedOutput(); err != nil {
		if gitBranch(root) != in.Branch {
			for f, b := range aside {
				_ = os.WriteFile(f, b, 0o755)
			}
			return nil, conflict("git switch: %s", strings.TrimSpace(string(out)))
		}
		warning = strings.TrimSpace(string(out))
	}
	branch := gitBranch(root)
	_ = p.update(func(st *store.State) error {
		for i := range st.Sessions {
			if here[st.Sessions[i].ID] {
				st.Sessions[i].Branch = branch
			}
		}
		// A builder switches branches in its own folder as its work needs: the team's record follows.
		for ti := range st.Domain.Teams {
			for mi := range st.Domain.Teams[ti].Members {
				if m := &st.Domain.Teams[ti].Members[mi]; m.Worktree != "" && samePath(m.Worktree, root) {
					m.Branch = branch
				}
			}
		}
		return nil
	})
	res := map[string]string{"branch": branch}
	if warning != "" {
		res["warning"] = warning
	}
	return res, nil
}

// repoPull fast-forwards a repository; it never merges or rewrites.
func (p *Pool) repoPull(ctx context.Context, in pathIn) (any, error) {
	cmd := exec.CommandContext(ctx, "git", append(append([]string{"-C", in.Path}, p.ownerCred(ctx)...), "pull", "--ff-only")...)
	cmd.Env = append(p.hostEnv(), "GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=ssh -oBatchMode=yes")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, protocol.Errorf(protocol.CodeUnavailable, "git pull --ff-only: %s", strings.TrimSpace(string(out)))
	}
	return map[string]string{"output": strings.TrimSpace(string(out))}, nil
}

type worktreeRmIn struct {
	Repo  string `json:"repo"`
	Path  string `json:"path"`
	Force bool   `json:"force,omitempty"` // the owner saw worktree.changes and chose to discard them
	// Ignored: the owner was told that what git ignores there goes with the folder (the Close sheet says
	// so); changed or untracked files still refuse the remove.
	Ignored bool `json:"ignored,omitempty"`
}

// worktreeChangesRPC lists what removing a worktree would discard, for the owner to look at before
// Discard and remove: its changed and untracked files (not hooks git-lfs generated, see
// worktreeChanges), and separately what git ignores there, which goes with the folder too.
func (p *Pool) worktreeChangesRPC(_ context.Context, in worktreeRmIn) (any, error) {
	if _, err := os.Stat(in.Path); errors.Is(err, os.ErrNotExist) {
		return map[string]any{"changes": []string{}, "ignored": []string{}}, nil
	}
	work, _, err := worktreeChanges(in.Path)
	if err != nil {
		return nil, conflict("git status failed in %s", in.Path)
	}
	ignored, err := worktreeIgnored(in.Path)
	if err != nil {
		return nil, conflict("git status failed in %s", in.Path)
	}
	return map[string]any{"changes": append([]string{}, work...), "ignored": append([]string{}, ignored...)}, nil
}

type saveIn struct {
	Repo    string `json:"repo"`
	Path    string `json:"path"`
	Message string `json:"message,omitempty"`
}

// saveView is what Commit, push and remove would do, shown before the owner confirms.
type saveView struct {
	Changes  []string `json:"changes"`            // committed: changed and untracked files, never ignored ones
	Branch   string   `json:"branch"`             // "" when HEAD is detached
	Remote   string   `json:"remote,omitempty"`   // where it pushes
	Target   string   `json:"target,omitempty"`   // remote/branch it pushes to: always the local branch's own name
	Upstream bool     `json:"upstream,omitempty"` // the branch already tracks Target; false: the push sets it
	Exists   bool     `json:"exists,omitempty"`   // Target is already on the remote (as the remote answered)
	PushURL  string   `json:"push_url,omitempty"` // where the push really goes, when it is not the remote's fetch URL
	Ahead    int      `json:"ahead"`              // commits Target lacks (-1: not on the remote yet, or unknown)
	Refused  string   `json:"refused,omitempty"`  // why it cannot push at all (nothing is pushed or changed)
	dest     string   // the one URL the push goes to
}

// worktreeSaveView reads a worktree for Commit, push and remove: its changes, and the one place it would
// push to, which this alone decides. It pushes only to a branch of the local branch's own name on the
// remote (the upstream's remote, else origin), never to an upstream of another name (a branch made from
// origin/main tracks main), and never to the remote's default branch; a detached HEAD has nothing to push.
// local is the environment of its local git (status, config, remote get-url): the sessions'; remote and
// cred go to the ls-remote that asks the destination.
func worktreeSaveView(local, remote, cred []string, wt string) (saveView, error) {
	work, _, err := worktreeChangesEnv(local, wt)
	if err != nil {
		return saveView{}, err
	}
	v := saveView{Changes: append([]string{}, work...), Branch: gitBranchEnv(local, wt), Ahead: -1}
	if v.Branch == "" || v.Branch == "HEAD" {
		v.Branch, v.Refused = "", "its HEAD is detached: there is no branch to push"
		return v, nil
	}
	git := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", wt}, args...)...)
		cmd.Env = local
		out, err := cmd.Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	}
	up := git("rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}") // remote/branch, or ""
	v.Remote = git("config", "branch."+v.Branch+".remote")
	if v.Remote == "" || v.Remote == "." { // no upstream, or a local one: origin
		v.Remote = ""
		if git("remote", "get-url", "origin") != "" {
			v.Remote = "origin"
		}
	}
	if v.Remote == "" {
		v.Refused = "the repository has no remote to push " + v.Branch + " to"
		return v, nil
	}
	v.Target = v.Remote + "/" + v.Branch
	// Where the commit will really go, resolved as git push will (pushurl, pushInsteadOf): that is the
	// repository asked about its default branch, never the fetch URL when the two differ.
	var dests []string // one per line: a local path may hold spaces
	for _, l := range strings.Split(git("remote", "get-url", "--push", "--all", v.Remote), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			dests = append(dests, l)
		}
	}
	switch {
	case len(dests) == 0:
		v.Refused = "could not tell where a push to " + v.Remote + " goes"
		return v, nil
	case len(dests) > 1:
		v.Refused = v.Remote + " pushes to " + strconv.Itoa(len(dests)) + " places (" + strings.Join(dests, ", ") + "): PenguPool pushes to one repository it has checked, so push this yourself"
		return v, nil
	}
	dest := dests[0]
	v.dest = dest
	elsewhere := dest != git("remote", "get-url", v.Remote)
	if elsewhere {
		v.PushURL = dest
	}
	// The destination's default branch, asked of the destination itself (and whether the branch is there
	// already); for the fetch URL only, then its fetched HEAD, then main or master, which describe that
	// repository and not another. When none of these can tell it, nothing is pushed.
	out, err := remoteGit(remote, wt, remoteAskLimit, append(cred, "ls-remote", "--symref", dest, "HEAD", "refs/heads/"+v.Branch)...)
	if err != nil {
		why := ""
		for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			l = strings.TrimSpace(l)
			if why == "" && (strings.HasPrefix(l, "fatal:") || strings.HasPrefix(l, "ERROR") || strings.Contains(l, "denied") || strings.Contains(l, "Could not")) {
				why = l // git's own reason, not its closing advice ("…and the repository exists.")
			}
		}
		if lines := strings.Split(strings.TrimSpace(string(out)), "\n"); why == "" && len(lines) > 0 {
			why = strings.TrimSpace(lines[len(lines)-1])
		}
		v.Refused = "could not reach " + firstNonEmpty(v.PushURL, v.Remote) + " to check its default branch (" + firstNonEmpty(why, err.Error()) + ")"
		return v, nil
	}
	def, there := "", ""
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		switch {
		case len(f) == 3 && f[0] == "ref:" && f[2] == "HEAD":
			def = strings.TrimPrefix(f[1], "refs/heads/")
		case len(f) == 2 && f[1] == "refs/heads/"+v.Branch:
			v.Exists, there = true, f[0]
		}
	}
	if def == "" && !elsewhere {
		def = strings.TrimPrefix(git("symbolic-ref", "--short", "refs/remotes/"+v.Remote+"/HEAD"), v.Remote+"/")
	}
	if def == "" && !elsewhere && (v.Branch == "main" || v.Branch == "master") {
		def = v.Branch
	}
	switch {
	case def == "":
		v.Refused = "could not tell the default branch of " + firstNonEmpty(v.PushURL, v.Remote) + ", so nothing is pushed in case it is " + v.Branch
		return v, nil
	case v.Branch == def:
		v.Refused = v.Branch + " is the default branch of " + firstNonEmpty(v.PushURL, v.Remote) + ": PenguPool never pushes there. Switch to a branch of its own first"
		return v, nil
	}
	v.Upstream = up == v.Target
	// How far ahead of what the destination holds now, not of the cached @{u}: a branch deleted there,
	// or a pushurl repository without it, still needs the push. Unknown (-1) pushes.
	if there != "" {
		if n := git("rev-list", "--count", there+"..HEAD"); n != "" {
			fmt.Sscanf(n, "%d", &v.Ahead)
		}
	}
	return v, nil
}

var errNoAnswer = errors.New("no answer within")

// remoteAskLimit bounds asking a remote about its branches, and pushLimit a push. A save asks, pushes,
// then may ask again whether the push landed: 15+75+15 = 105s, under the client's two-minute request
// limit with room for the commit, so the sheet shows the host's answer, not a client timeout.
// Variables for tests.
var (
	remoteAskLimit = 15 * time.Second
	pushLimit      = 75 * time.Second
)

// remoteGit runs a git command that talks to a remote, bounded: no prompt ever waits for an answer,
// the transports give up on a stalled connection, and when the time is up git is killed and the wait
// ends even if a helper it started (git-remote-http, ssh) still holds the output open.
func remoteGit(env []string, dir string, limit time.Duration, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	// A copy: env is the host's own slice, shared by every call, and append would write into its spare room.
	cmd.Env = append(slices.Clone(env), "GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=ssh -oBatchMode=yes -oConnectTimeout=15",
		"GIT_HTTP_LOW_SPEED_LIMIT=1000", "GIT_HTTP_LOW_SPEED_TIME=15")
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return out, fmt.Errorf("%w %s", errNoAnswer, limit)
	}
	return out, err
}

func (p *Pool) worktreeSavePreview(ctx context.Context, in saveIn) (any, error) {
	v, err := worktreeSaveView(p.childEnv(), p.hostEnv(), p.ownerCred(ctx), in.Path)
	if err != nil {
		return nil, conflict("git status failed in %s", in.Path)
	}
	return v, nil
}

// worktreeSave is Commit, push and remove: it commits the worktree's changed and untracked files
// (git add -A never adds ignored ones) with the owner's message, pushes its branch, then removes the
// worktree; the branch stays, locally and on the remote. Any failure before the remove puts the
// worktree back exactly as it was (its HEAD and index; the files themselves are never touched) and
// says why; a remove that fails after a good push keeps the worktree and says so.
func (p *Pool) worktreeSave(ctx context.Context, in saveIn) (any, error) {
	// One save at a time per worktree, held here whatever any client's request limit is: a second save,
	// or a remove, while one runs would race its commit, push and undo.
	key := realPath(in.Path)
	if _, busy := p.saving.LoadOrStore(key, true); busy {
		return nil, conflict("a save is still running in that worktree; wait for it to finish")
	}
	defer p.saving.Delete(key)
	for _, s := range p.st.State().Sessions {
		if s.State == "running" && within(s.Cwd, in.Path) {
			return nil, conflict("%s is running in that worktree; close it first", s.Name)
		}
	}
	// gh's sign-in is decided once for this save (the view's ls-remote, the push and its check). The view
	// is asked again now: the preview may be stale.
	cred := p.ownerCred(ctx)
	v, err := worktreeSaveView(p.childEnv(), p.hostEnv(), cred, in.Path)
	switch {
	case err != nil:
		return nil, conflict("git status failed in %s", in.Path)
	case v.Refused != "":
		return nil, conflict("%s; nothing was changed", v.Refused)
	case len(v.Changes) > 0 && strings.TrimSpace(in.Message) == "":
		return nil, invalid("write a commit message")
	}
	git := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", in.Path}, args...)...)
		cmd.Env = append(p.childEnv(), "GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=ssh -oBatchMode=yes") // local only: add, commit, reset
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	head, _ := git("rev-parse", "HEAD")
	index, err := git("write-tree") // the index as it is, to put back; refuses unmerged paths
	if err != nil {
		return nil, conflict("the worktree has unresolved merge conflicts: resolve them first")
	}
	restore := func() {
		_, _ = git("reset", "-q", "--soft", head)
		_, _ = git("read-tree", index)
	}
	if len(v.Changes) > 0 {
		// Only the files the owner saw: git-lfs's generated hooks are left out of the list, so out of the
		// commit. Found before git add, after which they no longer read as untracked.
		_, generated, _ := worktreeChanges(in.Path)
		if out, err := git("add", "-A"); err != nil {
			restore()
			return nil, conflict("git add: %s; nothing was changed", out)
		}
		if len(generated) > 0 {
			if out, err := git(append([]string{"rm", "-q", "--cached", "--ignore-unmatch", "--"}, generated...)...); err != nil {
				restore()
				return nil, conflict("git rm --cached: %s; nothing was changed", out)
			}
		}
		if out, err := git("commit", "-q", "-m", strings.TrimSpace(in.Message)); err != nil {
			restore()
			return nil, conflict("git commit: %s; nothing was changed", out)
		}
	}
	if v.Ahead != 0 || len(v.Changes) > 0 {
		// Only ever to the branch of its own name (Target); -u also points an upstream of another name there.
		args := []string{"push", "--porcelain", v.Remote, "refs/heads/" + v.Branch + ":refs/heads/" + v.Branch}
		if !v.Upstream {
			args = []string{"push", "--porcelain", "-u", v.Remote, "refs/heads/" + v.Branch + ":refs/heads/" + v.Branch}
		}
		if out, err := remoteGit(p.hostEnv(), in.Path, pushLimit, append(slices.Clone(cred), args...)...); err != nil {
			// Once a push has started its commit is never undone unless the push certainly did not
			// happen: the remote is asked what its branch holds now. There: it was pushed. Not there
			// after git gave up waiting: it may still arrive (a hook holding it), so the commit and the
			// worktree are kept. Not there after git finished: the remote refused it, so it is undone.
			sha, _ := git("rev-parse", "HEAD")
			there, aerr := remoteGit(p.hostEnv(), in.Path, remoteAskLimit, append(slices.Clone(cred), "ls-remote", v.dest, "refs/heads/"+v.Branch)...)
			landed := aerr == nil && strings.HasPrefix(strings.TrimSpace(string(there)), sha)
			switch {
			case landed:
			case errors.Is(err, errNoAnswer) || aerr != nil:
				return nil, conflict("committed as %s, but the push to %s gave no answer in time and may still arrive, so the commit and the worktree are kept; the worktree stays under New session › Existing worktree, and saving it again pushes or finds the commit there", short(sha), v.Target)
			default:
				restore()
				return nil, conflict("git push to %s: %s; nothing was changed", v.Target, firstNonEmpty(strings.TrimSpace(string(out)), err.Error()))
			}
		}
	}
	for _, s := range p.st.State().Sessions { // one that started before the save was marked
		if s.State == "running" && within(s.Cwd, in.Path) {
			return nil, conflict("pushed %s to %s, but the worktree stays: %s is running in it", v.Branch, v.Target, s.Name)
		}
	}
	if err := removeWorktree(p.childEnv(), in.Repo, in.Path, "", false); err != nil {
		return nil, conflict("pushed %s to %s, but the worktree stays: %v", v.Branch, v.Target, err)
	}
	return map[string]string{"removed": in.Path, "pushed_to": v.Target}, nil
}

// worktreeRemove removes a worktree no session runs in. Its branch stays, so its commits are never
// lost by this; only a detached HEAD whose commits no branch or tag holds is refused. Changed,
// untracked or ignored files refuse it unless force, which the owner sets after seeing them
// (worktree.changes): git removes a worktree holding only ignored files without a word, .env and all.
func (p *Pool) worktreeRemove(_ context.Context, in worktreeRmIn) (any, error) {
	for _, s := range p.st.State().Sessions {
		if s.State == "running" && (samePath(s.Cwd, in.Path) || strings.HasPrefix(realPath(s.Cwd), realPath(in.Path)+"/")) {
			return nil, conflict("%s is running in that worktree", s.Name)
		}
	}
	// The same marker a save takes, taken here too: whichever of a save and a remove comes first holds
	// the worktree, so neither starts under the other.
	key := realPath(in.Path)
	if _, busy := p.saving.LoadOrStore(key, true); busy {
		return nil, conflict("a save is still running in that worktree; wait for it to finish")
	}
	defer p.saving.Delete(key)
	removed := map[string]string{"removed": in.Path}
	if _, err := os.Stat(in.Path); errors.Is(err, os.ErrNotExist) {
		return removed, removeWorktree(p.childEnv(), in.Repo, in.Path, "", false) // prunes git's record of it
	}
	if exec.Command("git", "-C", in.Path, "symbolic-ref", "-q", "HEAD").Run() != nil {
		head, _ := exec.Command("git", "-C", in.Path, "rev-parse", "HEAD").Output()
		if h := strings.TrimSpace(string(head)); h != "" {
			held, _ := exec.Command("git", "-C", in.Repo, "for-each-ref", "--count=1", "--contains", h, "refs/heads", "refs/tags").Output()
			if strings.TrimSpace(string(held)) == "" {
				return nil, conflict("the worktree's detached HEAD has commits no branch or tag holds; make a branch there first")
			}
		}
	}
	work, _, err := worktreeChanges(in.Path)
	if err != nil {
		return nil, conflict("git status failed in %s", in.Path)
	}
	if len(work) > 0 && !in.Force {
		shown := work[:min(len(work), 5)]
		more := ""
		if len(work) > len(shown) {
			more = fmt.Sprintf(" and %d more", len(work)-len(shown))
		}
		return nil, conflict("the worktree has uncommitted or untracked changes (%s%s); commit them, or discard them and remove", strings.Join(shown, ", "), more)
	}
	if !in.Force && !in.Ignored {
		ignored, err := worktreeIgnored(in.Path)
		if err != nil {
			return nil, conflict("git status failed in %s", in.Path)
		}
		if len(ignored) > 0 {
			shown := ignored[:min(len(ignored), 5)]
			more := ""
			if len(ignored) > len(shown) {
				more = fmt.Sprintf(" and %d more", len(ignored)-len(shown))
			}
			return nil, conflict("the worktree has files git ignores (%s%s), which removing it deletes too; discard them and remove", strings.Join(shown, ", "), more)
		}
	}
	if len(work) > 0 {
		if out, err := exec.Command("git", "-C", in.Repo, "worktree", "remove", "--force", in.Path).CombinedOutput(); err != nil {
			return nil, conflict("git worktree remove: %s", strings.TrimSpace(string(out)))
		}
		return removed, nil
	}
	return removed, removeWorktree(p.childEnv(), in.Repo, in.Path, "", false)
}
