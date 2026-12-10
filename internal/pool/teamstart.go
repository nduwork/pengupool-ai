package pool

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/nduwork/pengupool-ai/internal/harness"
	"github.com/nduwork/pengupool-ai/internal/protocol"
	"github.com/nduwork/pengupool-ai/internal/store"
)

// teamStartLead is the helper that leads a team started from Welcome: the team-hub agent of the
// Helper hub, which owns no repository.
const teamStartLead = "team-lead-agent"

type teamStartIn struct {
	SkillIDs []string `json:"skill_ids"`
	Folder   string   `json:"folder,omitempty"`  // the work repository; needed when a picked helper works in one
	Harness  string   `json:"harness,omitempty"` // "" the lead's own choice; the whole team runs on it
	Via      string   `json:"via,omitempty"`     // "ollama": the lead and the helpers start as Claude Code on Ollama
}

type teamStartMember struct {
	SkillID   string `json:"skill_id"`
	Name      string `json:"name"`
	OK        bool   `json:"ok"`
	SessionID string `json:"session_id,omitempty"`
	Error     string `json:"error,omitempty"`
}

// teamStart is Welcome's "Start with a helper": a new team led by team-lead-agent, with the
// picked helpers as members. Everything is checked before anything starts. If the lead does not
// start, the team goes again and nothing is left behind; a helper that does not start is reported
// and the team keeps its lead. Helpers join through team.formation, under the same rules as on the map.
func (p *Pool) teamStart(ctx context.Context, in teamStartIn) (any, error) {
	findLead := func(d *protocol.Domain) *protocol.Skill {
		for i := range d.Skills {
			if d.Skills[i].Name == teamStartLead && teamHubSkill(d.Skills[i]) {
				return &d.Skills[i]
			}
		}
		return nil
	}
	d := p.st.State().Domain
	lead := findLead(&d)
	if lead == nil {
		// A fresh install has no helpers yet: the lead comes from the Helper hub, as Helpers' Install
		// would. Every other refusal comes first, so a request that would be refused installs nothing:
		// the local checks against a stand-in lead before the hub is read, then against the hub's entry
		// for it (its capabilities, agent and requires).
		bare := protocol.Skill{Name: teamStartLead, Capabilities: []string{"team-hub"}}
		if _, _, _, err := p.teamStartPlan(ctx, &d, &bare, in); err != nil {
			return nil, err
		}
		stand, err := p.hubLead(ctx)
		if err != nil {
			return nil, fmt.Errorf("%s isn't installed and could not be installed from the Helper hub: %w", teamStartLead, err)
		}
		if _, _, _, err := p.teamStartPlan(ctx, &d, &stand, in); err != nil {
			return nil, err
		}
		if !teamHubSkill(stand) {
			return nil, notFound("%s from the Helper hub can't lead a team: it has no team-hub skill", teamStartLead)
		}
		_, err = p.marketplaceInstall(ctx, marketIn{Name: teamStartLead})
		d = p.st.State().Domain
		if lead = findLead(&d); lead == nil { // another start may have installed it meanwhile
			if err != nil {
				return nil, fmt.Errorf("%s isn't installed and could not be installed from the Helper hub: %w", teamStartLead, err)
			}
			return nil, notFound("%s from the Helper hub can't lead a team: it has no team-hub skill", teamStartLead)
		}
	}
	agent, picks, repo, err := p.teamStartPlan(ctx, &d, lead, in)
	if err != nil {
		return nil, err
	}

	names := []string{teamStartLead}
	for _, sk := range picks {
		names = append(names, sk.Name)
	}
	team := protocol.Team{ID: protocol.NewID(), Name: firstNonEmpty(repo.Name, "team") + ": " + strings.Join(names, ", "), State: "active",
		Harness: agent, RepoID: repo.ID, CreatedAt: now()}
	if err := p.update(func(st *store.State) error { st.Domain.Teams = append(st.Domain.Teams, team); return nil }); err != nil {
		return nil, err
	}
	drop := func() { // the lead did not start: no team stays behind
		_ = p.update(func(st *store.State) error {
			st.Domain.Teams = slices.DeleteFunc(st.Domain.Teams, func(t protocol.Team) bool { return t.ID == team.ID })
			return nil
		})
		_ = os.RemoveAll(p.workDir(team.ID))
	}
	m, err := p.startHub(ctx, &team, *lead, protocol.ProposedMember{SkillID: lead.ID, Name: slug(lead.Name), Role: "main",
		Assignment: "Lead the team: " + strings.Join(names[1:], ", "), Harness: agent, Via: in.Via})
	if err != nil {
		drop()
		return nil, fmt.Errorf("%s did not start: %v; no team was created", teamStartLead, err)
	}
	m.Coordinator = true
	if err := p.update(func(st *store.State) error {
		t := findTeam(&st.Domain, team.ID)
		if t == nil {
			return conflict("the team closed meanwhile")
		}
		t.Members = append(t.Members, m)
		return nil
	}); err != nil {
		if p.hub != nil {
			_ = p.hub.Kill(context.Background(), m.SessionID)
		}
		drop()
		return nil, err
	}
	p.recordFormation(team.ID, protocol.FormationChange{Op: "add", SessionID: m.SessionID, Reason: "started with " + teamStartLead}, "start with "+strings.Join(names, ", "))

	members := []teamStartMember{}
	for _, sk := range picks {
		r := teamStartMember{SkillID: sk.ID, Name: sk.Name}
		res, err := p.teamFormation(ctx, formationIn{TeamID: team.ID, Change: protocol.FormationChange{Op: "add", SkillID: sk.ID, Harness: agent, Via: in.Via}})
		if err != nil {
			r.Error = err.Error()
		} else {
			r.OK = true
			if mm, ok := res.(protocol.Member); ok {
				r.SessionID = mm.SessionID
			}
		}
		members = append(members, r)
	}
	return map[string]any{"team_id": team.ID, "name": team.Name, "lead": m.SessionID, "members": members}, nil
}

// hubLead is team-lead-agent as the Helper hub's catalog lists it, to check a start against before
// installing it.
func (p *Pool) hubLead(ctx context.Context) (protocol.Skill, error) {
	dir, err := p.ensureMarket(ctx)
	if err != nil {
		return protocol.Skill{}, err
	}
	m, err := p.readCatalog(dir)
	if err != nil {
		return protocol.Skill{}, err
	}
	i := slices.IndexFunc(m.Skills, func(e MarketEntry) bool { return e.Name == teamStartLead })
	if i < 0 {
		return protocol.Skill{}, notFound("no entry %s in %s", teamStartLead, m.Name)
	}
	e := m.Skills[i]
	// Tags as an install keeps them (normTags, as skillAdd does): an entry tagged "Team-Hub" leads once installed.
	return protocol.Skill{Name: e.Name, Capabilities: normTags(e.Capabilities), Harness: e.Harness, Requires: normTags(e.Requires)}, nil
}

// teamStartPlan checks a start against the lead: the agent the team runs on, the picked helpers and
// the work repository, or why it can't start. It starts nothing.
func (p *Pool) teamStartPlan(ctx context.Context, d *protocol.Domain, lead *protocol.Skill, in teamStartIn) (string, []protocol.Skill, protocol.Repo, error) {
	var repo protocol.Repo
	opts := p.agentOptions()
	def := "" // with no agent picked, the first installed one in the app's order (Claude Code first)
	for _, a := range harness.Agents {
		if _, ok := opts[a.ID]; ok && def == "" {
			def = a.ID
		}
	}
	if def == "" {
		return "", nil, repo, protocol.Errorf(protocol.CodeHarnessUnavailable, "none of the agents is installed here")
	}
	agent, note, ok := helperAgent(*lead, in.Harness, def, opts)
	if !ok {
		return "", nil, repo, protocol.Errorf(protocol.CodeHarnessUnavailable, "%s", note)
	}
	if in.Harness != "" && agent != in.Harness {
		return "", nil, repo, invalid("%s", note)
	}
	var picks []protocol.Skill
	needRepo := false
	for _, id := range in.SkillIDs {
		sk := findSkill(d, id)
		switch {
		case sk == nil:
			return "", nil, repo, notFound("no helper %s", id)
		case sk.ID == lead.ID || sk.Name == teamStartLead:
			return "", nil, repo, invalid("%s leads the team; pick other helpers", teamStartLead)
		case slices.ContainsFunc(picks, func(x protocol.Skill) bool { return x.ID == sk.ID }):
			continue
		}
		if a, n, ok := helperAgent(*sk, agent, agent, opts); !ok || a != agent {
			return "", nil, repo, invalid("%s", firstNonEmpty(n, sk.Name+" can't run on "+agent))
		}
		needRepo = needRepo || !teamHubSkill(*sk)
		picks = append(picks, *sk)
	}
	if strings.TrimSpace(in.Folder) != "" {
		r, err := p.resolveSource(ctx, sourceIn{Kind: "local", Path: in.Folder})
		if err != nil {
			return "", nil, repo, err
		}
		repo = r
	} else if needRepo {
		return "", nil, repo, invalid("choose a folder: the helpers you picked work in a repository")
	}
	return agent, picks, repo, nil
}
