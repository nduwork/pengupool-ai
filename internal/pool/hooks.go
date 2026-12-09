package pool

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/nduwork/pengupool-ai/internal/decision"
	"github.com/nduwork/pengupool-ai/internal/harness"
	"github.com/nduwork/pengupool-ai/internal/protocol"
	"github.com/nduwork/pengupool-ai/internal/store"
)

// Harness hooks call `pengupool hook <harness> <event>`, which forwards here. Status hooks never
// block agent work: the CLI gives up quickly and exits 0 when the daemon is not answering. Checked
// operations (a SendMessage to a peer) fail closed only on an explicit refusal.

type hookIn struct {
	SessionID string            `json:"session_id"`
	Harness   string            `json:"harness"`
	Event     string            `json:"event"`
	Payload   json.RawMessage   `json:"payload,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
}

// HookOut is what the CLI prints and how it exits.
type HookOut struct {
	Stdout string `json:"stdout,omitempty"`
	Stderr string `json:"stderr,omitempty"`
	Exit   int    `json:"exit"`
}

// hookEvent is hook.event.
func (p *Pool) hookEvent(ctx context.Context, in hookIn) (any, error) {
	entered := time.Now() // a Stop's whole answer is due by entered + StopDeadline
	p.mu.Lock()
	p.hookSeq++
	seq := p.hookSeq
	p.mu.Unlock()
	var pl map[string]any
	_ = json.Unmarshal(in.Payload, &pl)
	s, ok := p.session(in.SessionID)
	if !ok {
		return HookOut{}, nil // not a pool session: say nothing
	}
	if p.staleTurnHook(s.ID, in.Event, seq) {
		p.logLine(s.ID, "hook: stale "+in.Event+" ignored after turn end")
		return HookOut{}, nil
	}
	p.hookArrived(s, in.Event)
	if pl != nil {
		copilotTool(pl)
	}
	str := func(k string) string { v, _ := pl[k].(string); return v }
	p.noteOutside(s, str("cwd")) // the card stays in its folder; it only shows where the agent is
	// Activity time drives the map's Stale state; written at most every 30 s.
	if time.Since(s.ActiveAt) > 30*time.Second && in.Event != "Status" {
		p.setSession(s.ID, func(x *store.Session) { x.ActiveAt = time.Now().UTC() })
	}
	if pct, ok := pl["context_pct"].(float64); ok && int(pct+0.5) != s.ContextPct {
		p.setSession(s.ID, func(x *store.Session) { x.ContextPct = int(pct + 0.5) })
	}
	if cost, ok := pl["cost_usd"].(float64); ok {
		p.addCost(s, cost)
	}
	if m, ok := pl["model"].(string); ok && m != "" && m != s.Model {
		p.setSession(s.ID, func(x *store.Session) { x.Model = m })
	}
	switch in.Event {
	case "Stop", "SessionStart", "SessionEnd": // Interrupted clears them below, past its guard
		// A question or plan tool that was denied or interrupted never reports PostToolUse: its
		// flag must not outlive the turn or the session (ownerinput.go).
		p.mu.Lock()
		delete(p.askingOwner, s.ID)
		delete(p.handOff, s.ID)
		p.mu.Unlock()
	}
	// The pending question lasts until the agent got its answer: a hook for that same tool call, or
	// any hook when the question names no call. Another tool running alongside (parallel calls, a
	// subagent) leaves it; a turn's or session's end always clears it.
	switch in.Event {
	case "PermissionRequest", "Notification", "Status", "Delivered":
	case "PreToolUse", "PostToolUse":
		p.mu.Lock()
		use := p.questionUse[s.ID]
		p.mu.Unlock()
		if use == "" || use == str("tool_use_id") {
			p.setQuestion(s.ID, "", "")
		}
	default:
		p.setQuestion(s.ID, "", "")
	}
	switch in.Event {
	case "SessionStart":
		p.noteTurnEnd(s.ID, seq) // a fresh start supersedes hooks of whatever ran before it
		conv, transcript := firstNonEmpty(str("session_id"), str("sessionId")), firstNonEmpty(str("transcript_path"), str("transcriptPath"))
		a, _ := harness.Find(s.Harness)
		if sock := in.Env["CLAUDE_CODE_MESSAGING_SOCKET"]; sock != "" {
			p.setInbox(s.ID, claudeInbox{Socket: sock, Token: in.Env["CLAUDE_CODE_MESSAGING_TOKEN"]})
		}
		p.setSession(s.ID, func(x *store.Session) {
			if !a.EarlyStart || x.Status != "starting" {
				x.Status = "idle"
			}
			if conv != "" {
				x.ConvID = conv
			}
			if transcript != "" {
				x.Transcript = transcript
			}
		})
		p.logLine(s.ID, fmt.Sprintf("session: %s started (%s)", s.Harness, firstNonEmpty(str("source"), "startup")))
		p.mu.Lock()
		delete(p.injected, s.ID)
		p.mu.Unlock()
		if cur, _ := p.session(s.ID); cur.Status == "idle" && p.takeHeld(s.ID) { // messages held during Restart all
			p.flushQueue(s.ID)
		}
		return p.contextOut(s.ID, "SessionStart", p.journalAtStart(s)), nil
	case "UserPromptSubmit":
		if out, blocked := p.blockOutside(s, str("prompt")); blocked {
			return out, nil
		}
		t := turn{Prompt: str("prompt")}
		if from := p.outsideSender(t.Prompt); from != "" {
			p.nativeArrived(s.ID, from, entered)
		}
		if t.fromOwner() {
			if ok, delivered := p.ownerSentAs(s.ID, t.Prompt); !ok {
				t.Unverified = true // looks like the owner's, but the owner sent nothing: not the owner's
				p.logLine(s.ID, "prompt: a user turn the owner did not send; treated as a teammate's words ("+p.ownerInputSeen(s.ID)+")")
			} else {
				t.Delivered = delivered
			}
		}
		owner := t.fromOwner()
		wait := p.promptArrived(s, owner)
		if owner && t.Delivered == "" {
			p.ownerMentions(s, t.Prompt) // the owner's @mentions in words given elsewhere open nothing here
		}
		if owner && t.Delivered != "ask" { // an ask's answer, typed in, is no answer to the member's check-in
			go p.ownerReplied(s, t.Prompt, wait) // the owner may be answering a gate: off the hook, it becomes a signal
		}
		p.setStatus(s.ID, "working")
		if t.Prompt == "" { // an extension's status-only or prompt-less signal: a delivered message's turn keeps its prompt
			p.turnOpen(s.ID, "")
		} else {
			p.turnStartAs(s.ID, t.Prompt, t.Unverified, t.Delivered)
		}
		if s.JobStart.IsZero() { // the first prompt since its last log entry starts a job
			p.setSession(s.ID, func(x *store.Session) { x.JobStart = time.Now().UTC() })
		}
		if _, statusOnly := pl["status_only"]; statusOnly {
			return HookOut{}, nil
		}
		return p.contextOut(s.ID, "UserPromptSubmit", p.journalForPrompt(s, t.Prompt), p.handOffNote(s, t.Prompt), p.subagentPlan(s, t.Prompt), p.wordingNote(s.ID)), nil
	case "PreToolUse":
		// Another call's prompt still waiting keeps the session waiting (an unrelated parallel tool).
		if !p.waitingOn(s.ID, str("tool_use_id")) {
			p.setStatus(s.ID, "working")
		}
		p.turnOpen(s.ID, "")
		p.asking(s.ID, str("tool_name"), true)
		if t := str("tool_name"); t == "AskUserQuestion" || t == "ExitPlanMode" || t == "ask" && s.Harness == harness.OMP {
			p.setQuestion(s.ID, askedSummary(t, pl["tool_input"]), str("tool_use_id"))
			p.setStatus(s.ID, "approval") // it waits on the owner's answer from now
		}
		if out, done := p.toolGuards(s, in.Payload, pl); done {
			return out, nil
		}
		// No floor check here: PenguPool never adds a prompt to what the agent's own permissions allow.
		// The floor only limits what it answers for the owner (autoAnswer).
	case "PostToolUse":
		if !p.waitingOn(s.ID, str("tool_use_id")) {
			p.setStatus(s.ID, "working")
		}
		p.turnOpen(s.ID, "")
		p.asking(s.ID, str("tool_name"), false)
		p.turnTool(s.ID)
		p.nativeArrived(s.ID, "", entered)
		if str("tool_name") == "SendMessage" {
			p.sendMessageRan(s, pl)
		}
		p.permissionRan(s, str("tool_name"), pl["tool_input"], str("tool_use_id"))
		if str("tool_name") == "AskUserQuestion" && s.Harness == harness.Claude {
			p.askedPicks(s, pl)
		}
		// The owner's words may be waiting to be worded (an answer to a question or a check-in, asked
		// while the turn runs): offered at the next tool round, whichever turn that is.
		if s.Harness == harness.Claude {
			if note := p.wordingNow(s.ID, "at the next tool round"); note != "" {
				return hookJSON(map[string]any{"hookSpecificOutput": map[string]any{
					"hookEventName": "PostToolUse", "additionalContext": note}}), nil
			}
		}
	case "ToolFailed": // an OMP approval denied: the tool was denied; the turn goes on.
		// OMP names the denied call, whose prompt is settled as refused.
		p.permissionDenied(s, str("tool_use_id"))
		p.setStatus(s.ID, "working")
		p.asking(s.ID, str("tool_name"), false)
		p.turnTool(s.ID)
	case "Interrupted": // Codex: the turn ended in an interrupt, with no Stop. Its Interrupt runs before the abort.
		p.mu.Lock()
		delete(p.askingOwner, s.ID)
		delete(p.handOff, s.ID)
		p.mu.Unlock()
		p.noteTurnEnd(s.ID, seq)
		p.setStatus(s.ID, "idle")
		p.turnBroke(s)
	case "PermissionRequest":
		// A shell command the owner answered before is answered the same way for them on an autonomous
		// team (autoAnswer). Otherwise no decision: the harness shows its own dialog in the terminal;
		// the marker clears on the next hook. On an autonomous team the prompt is recorded as a gate.
		// (Its Notification twin is not: it names no tool.)
		if s.Harness == harness.Claude {
			switch decision, why := p.autoAnswer(s, str("tool_name"), pl["tool_input"]); decision {
			case "allow":
				p.logLine(s.ID, "permission: allowed for the owner, who allowed "+why+" before")
				return hookJSON(map[string]any{"hookSpecificOutput": map[string]any{
					"hookEventName": "PermissionRequest",
					"decision":      map[string]any{"behavior": "allow"},
				}}), nil
			case "deny":
				p.logLine(s.ID, "permission: declined for the owner, who declined "+why+" before")
				return hookJSON(map[string]any{"hookSpecificOutput": map[string]any{
					"hookEventName": "PermissionRequest",
					"decision":      map[string]any{"behavior": "deny", "message": "PenguPool: the owner declined " + why + " before. Ask them if it is needed now."},
				}}), nil
			}
		}
		p.setStatus(s.ID, "approval")
		p.setQuestion(s.ID, askedSummary(str("tool_name"), pl["tool_input"]), str("tool_use_id"))
		p.permissionAsked(s, str("tool_name"), pl["tool_input"], str("tool_use_id"))
		return HookOut{}, nil
	case "Notification":
		switch str("notification_type") {
		case "permission_prompt":
			p.setStatus(s.ID, "approval")
			// Its message only names the tool: the PermissionRequest before it says more.
			if cur, ok := p.session(s.ID); ok && cur.Question == "" {
				p.setQuestion(s.ID, clipRunes(redact(oneLine(str("message"))), 300), "")
			}
		case "idle_prompt":
			p.noteTurnEnd(s.ID, seq)
			p.setStatus(s.ID, "idle")
			p.setQuestion(s.ID, "", "") // idle: nothing it asked waits any more (a question escaped with Esc)
		}
	case "Stop":
		// The turn ends before the session goes idle: triage may continue it from here with the
		// owner's go-ahead (then it stays working, and its queue waits for the next Stop).
		// The agent may have switched branches during the turn: show the one it is on now. An empty
		// read (the folder gone, as after a switch to a branch without it) keeps the last one.
		if b := gitBranch(s.Cwd); b != "" && b != s.Branch {
			p.setSession(s.ID, func(x *store.Session) { x.Branch = b })
		}
		// A worktree made this turn past the PreToolUse catch is offered to the owner as a card.
		p.mu.Lock()
		var since time.Time
		if t := p.turns[s.ID]; t != nil {
			since = t.Start
		}
		p.mu.Unlock()
		if stray := p.strayWorktrees(s, since); len(stray) > 0 {
			p.setSession(s.ID, func(x *store.Session) { x.Stray = append(x.Stray, stray...) })
		}
		// Claude/Codex use snake_case; Grok's Terminal UI hooks send camelCase (lastAssistantMessage,
		// stopHookActive). Prefer the snake_case key when both are present.
		active, hasActive := pl["stop_hook_active"].(bool)
		if !hasActive {
			active, _ = pl["stopHookActive"].(bool)
		}
		p.nativeArrived(s.ID, "", entered) // a turn with no tool round: what it was sent is in it too
		out := p.turnEnd(s, firstNonEmpty(str("last_assistant_message"), str("lastAssistantMessage"), str("prompt_response")),
			firstNonEmpty(str("transcript_path"), str("transcriptPath")), active, entered.Add(StopDeadline))
		if out.Stdout != "" {
			return out, nil
		}
		// A wording asked during the turn and not yet offered goes on the turn once, before it ends: a
		// harness that can continue a turn words the owner's words while they are fresh. At most once
		// per wording (wordingNow), and never on a turn this hook already continued. One asked after the
		// Stop (a preference triage reads with the reply) comes as a notice instead (wordingAtIdle).
		if stopContinues(s.Harness) && !active {
			if note := strings.TrimSpace(p.wordingNow(s.ID, "at the turn's end (one continuation)")); note != "" {
				p.turnStart(s.ID, note)
				return continueTurn(s.Harness, note), nil
			}
		}
		p.noteTurnEnd(s.ID, seq)
		p.setStatus(s.ID, "idle")
		go p.leadCompaction(s.ID) // a HELPER LEAD's compaction since, as its team's project entry
		p.typeAnswersLater(s.ID)  // the owner's answers first, typed as the member's next prompt
		p.flushQueue(s.ID)        // after the turn's end: a message it delivers starts the next turn
		return out, nil
	case "Status":
	case "Delivered":
		var ids []string
		if raw, ok := pl["ids"].([]any); ok {
			for _, v := range raw {
				if id, ok := v.(string); ok {
					ids = append(ids, id)
				}
			}
		}
		p.markDelivered(ids)
	case "SessionEnd":
		p.wordingEnded(s.ID)
		p.dropAnswersLater(s.ID, "") // its answers stay on the asks' record; no later session gets them typed
		p.noteTurnEnd(s.ID, seq)
		p.setStatus(s.ID, "ended")
		p.logLine(s.ID, "session: harness session ended ("+firstNonEmpty(str("reason"), "exit")+")")
	}
	return HookOut{}, nil
}

// staleTurnHook reports whether the event arrived before the session's latest processed turn or
// session end: hook RPCs run concurrently, so a tool hook can be overtaken in processing by its
// turn's Stop. Such a hook must not reopen the turn or flip the session back to working: its turn
// is over, and no later Stop will end the phantom one. A hook is stale by arrival order only; a
// genuinely newer turn always arrives after the Stop and processes normally.
func (p *Pool) staleTurnHook(id, event string, seq uint64) bool {
	switch event {
	case "UserPromptSubmit", "PreToolUse", "PostToolUse", "ToolFailed", "PermissionRequest", "Notification", "SessionStart":
	default:
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return seq < p.lastEnd[id]
}

// noteTurnEnd records a processed turn or session end's arrival, so older hooks processed late are
// dropped instead of resurrecting its turn. Only the newest end counts: a late duplicate never
// moves the watermark back.
func (p *Pool) noteTurnEnd(id string, seq uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.lastEnd == nil {
		p.lastEnd = map[string]uint64{}
	}
	if seq > p.lastEnd[id] {
		p.lastEnd[id] = seq
	}
}

func (p *Pool) setSession(id string, fn func(*store.Session)) {
	_ = p.update(func(st *store.State) error {
		if i := sessionIndex(st, id); i >= 0 {
			fn(&st.Sessions[i])
		}
		return nil
	})
}

// setQuestion records what the session asks the owner now, and the tool call it is about ("" when
// unknown: then any tool hook ends it).
// waitingOn says whether the session's open question belongs to another tool call than use: that
// prompt still waits on the owner, whatever this call does.
func (p *Pool) waitingOn(id, use string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	q := p.questionUse[id]
	return q != "" && q != use
}

func (p *Pool) setQuestion(id, q, use string) {
	p.mu.Lock()
	if p.questionUse == nil {
		p.questionUse = map[string]string{}
	}
	if q == "" {
		delete(p.questionUse, id)
	} else if use != "" || p.questionUse[id] == "" {
		p.questionUse[id] = use // a Notification (no id) never loses the id its PermissionRequest gave
	}
	p.mu.Unlock()
	if s, ok := p.session(id); !ok || s.Question == q {
		return
	}
	p.setSession(id, func(x *store.Session) { x.Question = q })
}

// askedSummary is what a tool call asks the owner, in one line: the questions and their choices, the
// plan's first line, or the tool and what it acts on.
func askedSummary(tool string, input any) string {
	in, _ := input.(map[string]any)
	switch tool {
	case "AskUserQuestion", "ask": // OMP's ask takes the same questions and options
		var parts []string
		qs, _ := in["questions"].([]any)
		for _, q := range qs {
			m, _ := q.(map[string]any)
			text, _ := m["question"].(string)
			var labels []string
			opts, _ := m["options"].([]any)
			for _, o := range opts {
				if om, _ := o.(map[string]any); om != nil {
					if l, _ := om["label"].(string); l != "" {
						labels = append(labels, l)
					}
				}
			}
			if len(labels) > 0 {
				text += " (" + strings.Join(labels, " / ") + ")"
			}
			if strings.TrimSpace(text) != "" {
				parts = append(parts, text)
			}
		}
		if len(parts) > 0 {
			return clipRunes(redact(oneLine(strings.Join(parts, "; "))), 300)
		}
	case "ExitPlanMode":
		plan, _ := in["plan"].(string)
		for _, line := range strings.Split(plan, "\n") {
			if line = strings.TrimSpace(strings.TrimLeft(line, "# ")); line != "" {
				return clipRunes(redact(oneLine("Approve the plan: "+line)), 300)
			}
		}
		return "Approve the plan"
	}
	return toolSummary(tool, input)
}

func (p *Pool) setStatus(id, status string) {
	s, ok := p.session(id)
	if !ok || s.Status == status {
		return
	}
	p.setSession(id, func(x *store.Session) { x.Status = status })
	if status == "idle" || status == "approval" || status == "working" {
		p.logLine(id, "status: "+status)
	}
	if status == "idle" {
		p.pendingRename(id)
	}
}

// resolveApproval sets a pending approval's state and prunes old resolved permission approvals.
func (p *Pool) resolveApproval(id, state string) {
	_ = p.update(func(st *store.State) error {
		for i := range st.Domain.Approvals {
			if st.Domain.Approvals[i].ID == id && st.Domain.Approvals[i].State == "pending" {
				st.Domain.Approvals[i].State = state
			}
		}
		// Keep the list short: resolved permission approvals older than a day are dropped.
		cut := time.Now().Add(-24 * time.Hour)
		out := st.Domain.Approvals[:0]
		for _, a := range st.Domain.Approvals {
			t, _ := time.Parse(time.RFC3339, a.CreatedAt)
			if a.State == "pending" || a.Kind != "permission" || t.After(cut) {
				out = append(out, a)
			}
		}
		st.Domain.Approvals = out
		return nil
	})
}

// expireStaleApprovals ends permission approvals a previous daemon left pending: their hooks are
// gone, so nobody waits for them.
func (p *Pool) expireStaleApprovals() {
	_ = p.update(func(st *store.State) error {
		for i := range st.Domain.Approvals {
			a := &st.Domain.Approvals[i]
			if a.Kind == "permission" && a.State == "pending" {
				a.State = "expired"
			}
		}
		return nil
	})
}

// copilotTool gives a Copilot tool hook's camelCase payload (toolName, toolArgs as a JSON string)
// the names the other harnesses use (tool_name, tool_input).
func copilotTool(pl map[string]any) {
	if n, _ := pl["toolName"].(string); n != "" && pl["tool_name"] == nil {
		pl["tool_name"] = n
	}
	if pl["tool_input"] != nil {
		return
	}
	switch a := pl["toolArgs"].(type) {
	case string:
		var m map[string]any
		if json.Unmarshal([]byte(a), &m) == nil {
			pl["tool_input"] = m
		}
	case map[string]any:
		pl["tool_input"] = a
	}
}

// guardSendMessage checks a Claude SendMessage to another session: only its parent or a child on
// the team's tree, or a session the owner opened a channel to with @. An address (a socket, a
// bridge or cloud session) that is not such a session is refused; a plain name that is no
// PenguPool session is an in-process teammate.
func (p *Pool) guardSendMessage(s store.Session, pl map[string]any) HookOut {
	target, ok := p.sendTarget(pl)
	if ok && target != "" && p.isChild(s.ID, target) && p.decider() != nil {
		// Triage checks each task a parent hands a child; a native send would pass it by.
		return hookJSON(map[string]any{"hookSpecificOutput": map[string]any{
			"hookEventName":            "PreToolUse",
			"permissionDecision":       "deny",
			"permissionDecisionReason": "PenguPool: message your children with `" + p.cli() + " send --to <member> \"...\"`, and hand one work with `--type task` (or a first line starting Task:), so triage can check who should do it and record it.",
		}})
	}
	if ok && p.mayTalk(s.ID, target) {
		p.mu.Lock()
		if p.nativeTo == nil {
			p.nativeTo = map[string]time.Time{}
		}
		p.nativeTo[target] = time.Now() // it may be in target's inbox before its record exists (askAnswerFor)
		p.mu.Unlock()
	}
	if !ok || p.mayTalk(s.ID, target) {
		return HookOut{}
	}
	return hookJSON(map[string]any{"hookSpecificOutput": map[string]any{
		"hookEventName":            "PreToolUse",
		"permissionDecision":       "deny",
		"permissionDecisionReason": "PenguPool: agents talk only to their parent and children on their team, and that session is neither, or the name is shared by more than one session. Message your parent; it passes on what others need. To reach a teammate whatever its name, run `" + p.cli() + " send --to <session id>` with the id from your Team members list. Only the owner can open a channel to another session, by typing @<session> in your prompt.",
	}})
}

// isChild: child is an active member whose parent on the team's tree is parent.
func (p *Pool) isChild(parent, child string) bool {
	d := p.st.State().Domain
	t := teamOf(&d, parent)
	return t != nil && child != parent && treeParent(t, child) == parent
}

// sendTarget is the PenguPool session a SendMessage names, if it names one. Claude delivers a
// SendMessage by name to the Claude session of that name, so that session is the target, whatever
// team holds a session of the same name; a name two Claude sessions share is ("", true), which no
// one may send to (the guard says to use the session id).
func (p *Pool) sendTarget(pl map[string]any) (string, bool) {
	in, _ := pl["tool_input"].(map[string]any)
	to, _ := in["to"].(string)
	to, _, _ = strings.Cut(to, " [") // a ListAgents row's name may carry its [ref]
	if strings.Contains(to, "/") || strings.Contains(to, ":") {
		return p.sessionBySocket(strings.TrimPrefix(to, "uds:")), true
	}
	st := p.st.State()
	var claude []string
	for _, s := range st.Sessions {
		if s.State == "running" && s.Harness == harness.Claude && strings.EqualFold(s.Name, to) {
			claude = append(claude, s.ID)
		}
	}
	switch {
	case len(claude) == 1:
		return claude[0], true
	case len(claude) > 1:
		return "", true
	}
	if x, ok := sessionNamed(st, to); ok {
		return x.ID, true
	}
	return "", false
}

// sendMessageRan puts a SendMessage that went through (PostToolUse: no hook or prompt refused it)
// on the team's record, so the map and the message log show it, and keeps it when it is a done report.
// It is queued until it is in the recipient's turn (nativeArrived); its type is its first line's.
func (p *Pool) sendMessageRan(s store.Session, pl map[string]any) {
	target, ok := p.sendTarget(pl)
	if !ok || target == "" || !p.mayTalk(s.ID, target) {
		return
	}
	d := p.st.State().Domain
	t := teamOf(&d, s.ID)
	if t == nil {
		return
	}
	in, _ := pl["tool_input"].(map[string]any)
	text, _ := in["message"].(string)
	text = cleanText(text)
	if detectSecret(text) { // checked whole, so a token cut by the clip cannot leave a fragment
		text = leftOut
	}
	text = clip(text, maxMessage-len("…")) // with its "…", within maxMessage
	typ, _ := msgType("", text)
	m := protocol.TeamMessage{ID: protocol.NewID(), TeamID: t.ID, From: s.ID, To: target, Text: text, State: "queued", At: now(), Via: viaNative, Type: typ}
	if err := p.update(func(st *store.State) error { addMessage(st, m); return nil }); err != nil {
		p.logf("pool: message record for %s: %v", s.ID, err)
	}
	p.doneReport(m)
}

// addCost takes a harness's reported spend for its conversation and adds what is new to the
// session's team. A drop means a new conversation, which starts from zero.
func (p *Pool) addCost(s store.Session, cost float64) {
	delta := cost - s.CostUSD
	if cost < s.CostUSD {
		delta = cost
	}
	if delta < 0.005 && cost >= s.CostUSD { // ponytail: cent-ish granularity keeps state.json writes rare
		return
	}
	_ = p.update(func(st *store.State) error {
		if i := sessionIndex(st, s.ID); i >= 0 {
			st.Sessions[i].CostUSD = cost
		}
		if t := teamOf(&st.Domain, s.ID); t != nil {
			if t.CostBy == nil {
				t.CostBy = map[string]float64{}
			}
			t.CostBy[s.ID] += delta
		}
		return nil
	})
}

// toolGuards are the checks on a tool call before it runs: done with the answer to give, or false to let
// it run as the agent's own permissions say.
func (p *Pool) toolGuards(s store.Session, payload []byte, pl map[string]any) (HookOut, bool) {
	if name, _ := pl["tool_name"].(string); name == "SendMessage" {
		return p.guardSendMessage(s, pl), true
	}
	if out, deny := p.guardStoreInTime(s, pl); deny {
		return out, true
	}
	if out, deny := p.guardSkill(s, pl); deny {
		return out, true
	}
	if out, deny := p.guardHandOff(s, pl); deny {
		return out, true
	}
	if out, deny := p.guardWorktree(s, pl); deny {
		return out, true
	}
	p.logStrayWrite(s, pl)
	return HookOut{}, false
}

// guardStore refuses an agent's tool call that acts on a PenguPool store's own files: agents.db (the
// Compass and logs, with its -wal and -shm), the run logs, state.json (teams and approvals) and
// config.json (the owner's settings), and run/ (the hosts' registry and sockets). Those change only through the host, which checks the owner's
// switches. Every store is guarded: this host's, the default one, and those of the other hosts running
// (run/servers). A tool is judged by the paths it acts on, never by text that merely mentions a name:
// an edit elsewhere that mentions agents.db (another project's ribo-agents.db, say), or `kubectl logs` in a
// worktree that happens to sit inside a store, is none of this guard's business.
//   - A file tool's path is resolved against the folder the call runs in (the hook's cwd) and through
//     symlinks; a file-writing tool is judged by that path alone, its content being text.
//   - Any other tool (a shell command; a patch tool's patch, by its header paths) is split into words, quotes
//     and backslashes dropped and a leading ~, $HOME, ${HOME} or $PENGUPOOL_HOME expanded; a shell
//     call's description is prose and skipped. Each word naming a protected file is resolved the same
//     way, against the call's folder and any store folder the command changes into (cd, pushd, -C), and
//     is refused if it lands on one. A word that spells a store folder followed by a protected name
//     (`~/.pengupool-*/logs/x`, `../.pengupool-ai/state.json`) is refused even when it doesn't resolve.
//     When the command names a store or runs in one, a word the shell still expands ($D/x, a glob,
//     braces) that carries a protected name is refused too.
//   - rm, rmdir, unlink, mv (its sources) and find -delete are refused when what they act on is a store
//     folder or a folder holding one (~/.pengupool-ai, <store>/v2, a glob listing a store's contents):
//     that takes every protected file with it. A helper's own worktree or temp folder inside a store is
//     not one.
//
// On macOS, whose disks ignore case, names and paths are compared case-folded.
// The disk work runs under storeGuardWait (guardStoreInTime): a call it can't finish in time is refused.
// ponytail: words only; what the shell builds gets past it: a folder hidden by a glob (`~/.p*`, `~/.*`)
// or a variable set elsewhere, a glob for the file name (`<store>/*.json` from outside it), `$(...)`, a cd carried
// into logs/ or chained relative cds, a remover the command doesn't start with (xargs rm). Running agents as another OS user is the hard boundary.
func (p *Pool) guardStore(s store.Session, pl map[string]any) (HookOut, bool) {
	return p.guardStoreWith(s, pl, guardLookup)
}

// guardStoreWith is guardStore, looking paths up with lookup.
func (p *Pool) guardStoreWith(s store.Session, pl map[string]any, lookup func(string) string) (HookOut, bool) {
	fold := func(x string) string {
		if runtime.GOOS == "darwin" {
			return strings.ToLower(x)
		}
		return x
	}
	sep := string(filepath.Separator)
	names := []string{"agents.db", store.StateFile, store.ConfigFile, store.LogsDir + sep, store.RunDir + sep}
	dirs := storeDirs(p.st.Dir())
	refuse := func(why string) (HookOut, bool) { return p.storeRefusal(why), true }
	deny := func(n string) (HookOut, bool) {
		return refuse("the host's own files (" + filepath.Join(p.st.Dir(), n) + ") change only through PenguPool.")
	}
	// A store folder, or a folder holding one: deleting or moving it takes PenguPool's data with it.
	holdsStore := func(path string) bool {
		for _, d := range dirs {
			if rel, err := filepath.Rel(fold(path), fold(d)); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+sep) {
				return true
			}
		}
		return false
	}
	isStore := func(path string) bool {
		for _, d := range dirs {
			if fold(d) == fold(path) {
				return true
			}
		}
		return false
	}
	// Each path is resolved once per call, and at most resolveBudget of them: the CLI waits a few
	// seconds for this hook and then lets the call run unchecked, so a command with more paths to look
	// up than that is refused rather than left to time out.
	resolved := map[string]string{}
	overBudget := false
	resolve := func(path string) string {
		r, ok := resolved[path]
		if !ok {
			if len(resolved) >= resolveBudget {
				overBudget = true
				return path
			}
			r = lookup(path)
			resolved[path] = r
		}
		return r
	}
	// The protected file a path names, if any: by the path as given and with its symlinks resolved.
	own := func(path string) string {
		for _, ap := range []string{path, resolve(path)} {
			for _, d := range dirs {
				rel, err := filepath.Rel(fold(d), fold(ap))
				if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+sep) {
					continue
				}
				for _, n := range names {
					if strings.HasPrefix(rel, fold(n)) || rel+sep == fold(n) {
						return n
					}
				}
			}
		}
		return ""
	}
	cwd, _ := pl["cwd"].(string) // where the call runs: a shell's cd outlasts the call
	if !filepath.IsAbs(cwd) {
		cwd = s.Cwd
	}
	if cwd != "" {
		cwd = resolvePath(filepath.Clean(cwd))
	}
	in, _ := pl["tool_input"].(map[string]any)
	named := false
	for _, k := range []string{"file_path", "filePath", "notebook_path", "path", "file"} {
		v, _ := in[k].(string)
		if v == "" {
			continue
		}
		if !filepath.IsAbs(v) {
			if cwd == "" {
				continue
			}
			v = filepath.Join(cwd, v)
		}
		named = true
		if n := own(filepath.Clean(v)); n != "" {
			return deny(n)
		}
	}
	if name, _ := pl["tool_name"].(string); named && writesFiles(name) {
		return HookOut{}, false // its content is text being written, not an action on the store
	}
	// The words of the input; dir marks one a shell changes into (after cd, pushd or -C).
	type word struct {
		w   string
		dir bool
	}
	var words []word
	expand := map[string]string{}
	if home, _ := os.UserHomeDir(); home != "" {
		expand["~"], expand["$HOME"], expand["${HOME}"] = home, home, home
	}
	if ph := os.Getenv("PENGUPOOL_HOME"); ph != "" {
		expand["$PENGUPOOL_HOME"], expand["${PENGUPOOL_HOME}"] = ph, ph
	}
	var removed []string // what rm, rmdir, unlink, mv (its sources) or find -delete act on
	split := func(x string) {
		x = strings.NewReplacer(`'`, "", `"`, "", "`", "", `\`, "").Replace(x)
		for _, seg := range strings.FieldsFunc(x, func(r rune) bool { return r == '\n' || strings.ContainsRune(";|&()", r) }) {
			var ws []string
			prev := ""
			for _, w := range strings.FieldsFunc(seg, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune("<>=", r) }) {
				head, rest, _ := strings.Cut(w, "/")
				if v, ok := expand[head]; ok {
					w = v
					if rest != "" {
						w += "/" + rest
					}
				}
				words = append(words, word{w, prev == "cd" || prev == "pushd" || prev == "-C"})
				ws = append(ws, w)
				prev = w
			}
			removed = append(removed, removalTargets(ws)...)
		}
	}
	tool, _ := pl["tool_name"].(string)
	patchTool := strings.Contains(strings.ToLower(tool), "patch")
	// A patch is read by its headers only in a patch tool's input, or as the argument right after
	// apply_patch in an argv (Codex's shell form). Shell text is always a command, marker or not.
	var leaves func(v any, patch bool)
	leaves = func(v any, patch bool) {
		switch x := v.(type) {
		case string:
			if !patch || !strings.Contains(x, "*** Begin Patch") {
				split(x)
				break
			}
			for _, m := range patchFileRe.FindAllStringSubmatch(x, -1) { // a patch acts on its header paths
				split(m[2])
			}
			for _, m := range patchMoveRe.FindAllStringSubmatch(x, -1) {
				split(m[1])
			}
		case []any:
			for i, e := range x {
				prev := ""
				if i > 0 {
					prev, _ = x[i-1].(string)
				}
				leaves(e, patch || filepath.Base(prev) == "apply_patch")
			}
		case map[string]any:
			for _, e := range x {
				leaves(e, patch)
			}
		}
	}
	for k, v := range in {
		if k != "description" { // a shell call's description is prose, not a command
			leaves(v, patchTool)
		}
	}
	// Folders a relative word may be relative to: the call's, and a store the command changes into (cd,
	// pushd, -C). A word with a store folder's name marks the command as naming a store. Only these words
	// are resolved on disk.
	storeNames := map[string]bool{"v2": true}
	for _, d := range dirs {
		storeNames[fold(filepath.Base(d))] = true
	}
	bases := []string{cwd}
	storeNamed := cwd != "" && isStore(cwd)
	for _, x := range words {
		w := x.w
		if !x.dir && !storeNames[fold(filepath.Base(w))] {
			continue
		}
		if !filepath.IsAbs(w) {
			if cwd == "" {
				continue
			}
			w = filepath.Join(cwd, w)
		}
		if r := resolve(filepath.Clean(w)); isStore(w) || isStore(r) {
			storeNamed = true
			if x.dir {
				bases = append(bases, r)
			}
		}
	}
	var spelled strings.Builder // a store folder followed by a protected name, resolvable or not
	for i, n := range names {
		if i > 0 {
			spelled.WriteByte('|')
		}
		spelled.WriteString(regexp.QuoteMeta(fold(strings.TrimSuffix(n, sep))))
	}
	storeThenName := regexp.MustCompile(`(^|/)\.pengupool[^/]*/(v2/)?(` + spelled.String() + `)([-./]|$)`)
	// A store the command names or runs in: then a word the shell still expands ($D/x, *, braces) that
	// carries a protected name is refused, since where it lands can't be known here.
	storeFolder := regexp.MustCompile(`(^|/)\.pengupool[^/]*(/v2)?/?$`)
	for _, x := range words {
		storeNamed = storeNamed || storeFolder.MatchString(fold(x.w))
	}
	for _, t := range removed {
		if strings.ContainsAny(t, "*?[{") { // a glob: refused when it spells a store or lists one's contents
			dir := filepath.Dir(t)
			if !filepath.IsAbs(dir) && cwd != "" {
				dir = filepath.Join(cwd, dir)
			}
			if storeFolder.MatchString(fold(t)) || (filepath.IsAbs(dir) && isStore(resolve(filepath.Clean(dir)))) {
				return refuse("deleting or moving " + t + " would take PenguPool's data with it; its files change only through PenguPool.")
			}
			continue
		}
		for _, b := range bases {
			path := t
			if !filepath.IsAbs(t) {
				if b == "" {
					continue
				}
				path = filepath.Join(b, t)
			}
			real := resolve(filepath.Clean(path)) // a trailing / follows a symlink; without one, rm and mv act on the link
			if !strings.HasSuffix(t, "/") {
				real = filepath.Join(resolve(filepath.Dir(filepath.Clean(path))), filepath.Base(path))
			}
			if path = filepath.Clean(path); holdsStore(path) || holdsStore(real) {
				return refuse("deleting or moving " + path + " would take PenguPool's data with it; its files change only through PenguPool.")
			}
		}
	}
	for _, x := range words {
		w, fw := x.w, fold(x.w)
		hit := ""
		for _, n := range names {
			if namesFile(fw, fold(n)) {
				hit = n
				break
			}
		}
		if hit == "" {
			continue
		}
		if storeThenName.MatchString(fw) || (storeNamed && strings.ContainsAny(w, "$*?[{")) {
			return deny(hit)
		}
		if filepath.IsAbs(w) {
			if n := own(filepath.Clean(w)); n != "" {
				return deny(n)
			}
			continue
		}
		for _, b := range bases {
			if b == "" {
				continue
			}
			if n := own(filepath.Join(b, w)); n != "" {
				return deny(n)
			}
		}
	}
	if overBudget {
		return refuse("this call names more paths than the guard on PenguPool's own files can check in time; split it into smaller commands.")
	}
	return HookOut{}, false
}

// namesFile reports whether word w names protected name n: a file name anywhere in it (state.json.bak,
// or another project's same-suffix database: where it lands decides), a folder name (one ending in /)
// only as a whole path segment, so "running" or "changelogs" isn't "run/" or "logs/".
func namesFile(w, n string) bool {
	d, isDir := strings.CutSuffix(n, "/")
	if !isDir {
		return strings.Contains(w, n)
	}
	return w == d || strings.HasPrefix(w, n) || strings.Contains(w, "/"+n) || strings.HasSuffix(w, "/"+d)
}

func (p *Pool) storeRefusal(why string) HookOut {
	return hookJSON(map[string]any{"hookSpecificOutput": map[string]any{
		"hookEventName":            "PreToolUse",
		"permissionDecision":       "deny",
		"permissionDecisionReason": "PenguPool: " + why + " The record is PenguPool's: search it with `" + p.cli() + " search`.",
	}})
}

// storeGuardWait bounds guardStore's disk work (lookups, the run/servers registry): the CLI waits a
// few seconds for PreToolUse and then lets the call run with no guard at all, so a slow disk or a hung
// network path is refused here rather than left to time out.
var storeGuardWait = 1500 * time.Millisecond

// guardLookup resolves a path for guardStore; a test swaps in a slow one.
var guardLookup = resolvePath

// guardStoreInTime is guardStore under storeGuardWait.
// ponytail: a lookup still hung at the deadline leaves its goroutine behind until the disk answers.
func (p *Pool) guardStoreInTime(s store.Session, pl map[string]any) (HookOut, bool) {
	type answer struct {
		out  HookOut
		deny bool
	}
	ch := make(chan answer, 1)
	lookup := guardLookup // read here: the goroutine may outlive this call
	go func() {
		out, deny := p.guardStoreWith(s, pl, lookup)
		ch <- answer{out, deny}
	}()
	select {
	case a := <-ch:
		return a.out, a.deny
	case <-time.After(storeGuardWait):
		return p.storeRefusal("the guard on PenguPool's own files couldn't check this call in time (a slow disk, or too many paths); split it into smaller commands."), true
	}
}

// resolveBudget caps the paths guardStore looks up on disk for one call (about 25 µs each).
const resolveBudget = 2000

// resolvePath is path with its symlinks resolved, as far as it exists: a file not made yet in a
// symlinked folder resolves through the folder.
func resolvePath(path string) string {
	if r, err := filepath.EvalSymlinks(path); err == nil {
		return r
	}
	parent := filepath.Dir(path)
	if parent == path {
		return path
	}
	return filepath.Join(resolvePath(parent), filepath.Base(path))
}

// storeDirs are the stores an agent must not write into: this host's, the default one (and the
// ~/.pengupool-ai/v2 an older install keeps), and those the other running hosts record in run/servers.
// Each also by its real path.
const maxRegistry = 64

func storeDirs(own string) []string {
	ds := []string{own, store.DefaultDir()}
	reg := filepath.Join(os.Getenv("PENGUPOOL_HOME"), "run", "servers")
	if os.Getenv("PENGUPOOL_HOME") == "" {
		if home, err := os.UserHomeDir(); err == nil {
			base := filepath.Join(home, ".pengupool-ai")
			ds = append(ds, base, filepath.Join(base, "v2"))
			reg = filepath.Join(base, "run", "servers")
		}
	}
	files, _ := filepath.Glob(filepath.Join(reg, "*.json"))
	if len(files) > maxRegistry { // hosts write a handful; thousands would only slow every hook down
		files = files[:maxRegistry]
	}
	for _, f := range files {
		var r struct {
			Store string `json:"store"`
		}
		if fi, err := os.Stat(f); err != nil || fi.Size() > 4096 {
			continue
		}
		if b, err := os.ReadFile(f); err == nil && json.Unmarshal(b, &r) == nil && filepath.IsAbs(r.Store) {
			ds = append(ds, r.Store)
		}
	}
	seen := map[string]bool{}
	var out []string
	for _, d := range ds {
		for _, x := range []string{filepath.Clean(d), realPath(filepath.Clean(d))} {
			if !seen[x] {
				seen[x] = true
				out = append(out, x)
			}
		}
	}
	return out
}

// guardSkill refuses a file edit (Write, Edit, MultiEdit, NotebookEdit and the other agents' write
// tools) anywhere in PenguPool's helper clones (<store>/helper-repos): no one writes there, a helper least
// of all; it works in its own folder. In an earlier version's per-helper clone under <store>/skills, a
// helper's edit of a file Git tracks is refused (Git decides, not the file's mode). A checkout the owner
// works in is never guarded. A shell command is left to the read-only files and the context: matching
// commands would be guesswork.
func (p *Pool) guardSkill(s store.Session, pl map[string]any) (HookOut, bool) {
	path := changedFile(pl)
	if path == "" || (!filepath.IsAbs(path) && s.Cwd == "") {
		return HookOut{}, false
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(s.Cwd, path)
	}
	path = filepath.Clean(path)
	d := p.st.State().Domain
	sk := findSkill(&d, s.SkillID)
	name := "helper clones are"
	if sk != nil && sk.Path != "" && within(path, sk.Path) { // another helper's folder, or the clone's top: no one's in particular
		name = sk.Name + "'s installed skill files are"
	}
	if !p.inRepoClones(path) {
		if sk == nil || sk.Path == "" || sk.Source != "git" || !within(sk.Path, filepath.Join(p.st.Dir(), "skills")) || !within(path, sk.Path) {
			return HookOut{}, false
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := p.gitIn(ctx, sk.Path, "ls-files", "--error-unmatch", "--", path); err != nil {
			return HookOut{}, false // untracked: the helper's own
		}
	}
	tmp := ""
	team := ""
	if t := teamOf(&d, s.ID); t != nil {
		team = t.ID
	}
	if key := p.helperScratchKey(team, s.SkillID); key != "" {
		if dir, _ := ensureTemp(key, s.ID); dir != "" {
			tmp = "; put temporary files in " + dir
		}
	}
	return hookJSON(map[string]any{"hookSpecificOutput": map[string]any{
		"hookEventName":      "PreToolUse",
		"permissionDecision": "deny",
		"permissionDecisionReason": fmt.Sprintf("PenguPool: %s read-only%s. The record is PenguPool's: search it with `%s search`.",
			name, tmp, p.cli()),
	}}), true
}

// contextOut returns the context sections that changed since the last injection into this session
// (all of them the first time, and after SessionStart, which a /compact or /clear fires), and the
// notices queued for it. Triage and teammates change the task on most turns;
// re-sending only what changed keeps that from costing the agent the whole context each time.
func (p *Pool) contextOut(id, event string, extra ...string) HookOut {
	now := map[string]string{}
	var changed []string
	p.mu.Lock()
	seen := p.injected[id]
	for _, sec := range contextSections(p.renderContext(id)) {
		sum := sha256.Sum256([]byte(sec))
		k := hex.EncodeToString(sum[:])
		now[k] = sectionHeading(sec)
		if _, ok := seen[k]; !ok {
			changed = append(changed, sec)
		}
	}
	p.injected[id] = now
	p.mu.Unlock()
	text := strings.Join(changed, "")
	if seen == nil && event != "SessionStart" && text != "" {
		// a session that ran across an upgrade: its earlier context may tell it to log, plan or restate
		text = "# PenguPool context (replaces all earlier PenguPool context; earlier instructions to log, plan or restate no longer apply)\n" + text
	}
	if seen != nil {
		gone := map[string]bool{}
		for _, h := range seen {
			gone[h] = true
		}
		for _, h := range now {
			delete(gone, h)
		}
		for h := range gone {
			text += "\n" + h + ": no longer applies\n"
		}
		if text != "" {
			text = "# PenguPool context update: only these sections changed; the rest stands as given before\n" + text
		}
	}
	text += decision.SecretRe.ReplaceAllString(p.takeNotices(id), "[left out: looked like a secret]")
	text += strings.Join(extra, "") // what this task adds: the journal entries that fit it
	if text == "" {
		return HookOut{}
	}
	if s, _ := p.session(id); s.Harness == harness.Copilot {
		return hookJSON(map[string]any{"additionalContext": text})
	}
	return hookJSON(map[string]any{"hookSpecificOutput": map[string]any{
		"hookEventName": event, "additionalContext": text}})
}

// contextSections splits rendered context at its "## " headings; the text before the first one is
// a section of its own.
func contextSections(text string) []string {
	var out []string
	for {
		i := strings.Index(text[min(1, len(text)):], "\n## ")
		if i < 0 {
			break
		}
		out = append(out, text[:i+1])
		text = text[i+1:]
	}
	if strings.TrimSpace(text) != "" {
		out = append(out, text)
	}
	return out
}

// sectionHeading is a section's first non-empty line.
func sectionHeading(sec string) string {
	for _, l := range strings.Split(sec, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return ""
}

func hookJSON(v any) HookOut {
	b, _ := json.Marshal(v)
	return HookOut{Stdout: string(b)}
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

// Claude inbox sockets are kept in run/inbox/<session>.claude (0600) so a restarted daemon can
// still deliver.
func (p *Pool) setInbox(id string, ib claudeInbox) {
	p.mu.Lock()
	p.msgSock[id] = ib
	p.mu.Unlock()
	dir := filepath.Join(p.st.Dir(), store.RunDir, "inbox")
	_ = os.MkdirAll(dir, 0o700)
	b, _ := json.Marshal(ib)
	_ = os.WriteFile(filepath.Join(dir, id+".claude"), b, 0o600)
}

func (p *Pool) loadInboxes() {
	dir := filepath.Join(p.st.Dir(), store.RunDir, "inbox")
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		id, ok := strings.CutSuffix(e.Name(), ".claude")
		if !ok {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		var ib claudeInbox
		if err == nil && json.Unmarshal(b, &ib) == nil {
			p.msgSock[id] = ib
		}
	}
}

// removalTargets are the paths one shell command deletes or moves away: the operands of rm, rmdir,
// unlink and srm, all but the last of mv, and the start folders of a find that deletes (-delete or an
// rm it runs). Flags are skipped. The command is the first word naming one of those.
func removalTargets(ws []string) []string {
	i := slices.IndexFunc(ws, func(w string) bool {
		switch filepath.Base(w) {
		case "rm", "rmdir", "unlink", "srm", "mv", "find":
			return true
		}
		return false
	})
	if i < 0 {
		return nil
	}
	var ops []string
	mv := filepath.Base(ws[i]) == "mv"
	target := false // mv -t DEST, -tDEST, -ft DEST, --target-directory DEST: every other operand is a source
	for j := i + 1; j < len(ws); j++ {
		o := ws[j]
		if mv && (o == "--target-directory" || (len(o) > 1 && o[0] == '-' && o[1] != '-' && strings.Contains(o, "t"))) {
			target = true
			if o == "--target-directory" || strings.IndexByte(o, 't') == len(o)-1 {
				j++ // DEST is the next word; otherwise it is attached (-tDEST, even one ending in t)
			}
			continue
		}
		if !strings.HasPrefix(o, "-") {
			ops = append(ops, o)
		}
	}
	switch filepath.Base(ws[i]) {
	case "mv":
		if !target && len(ops) > 0 {
			ops = ops[:len(ops)-1]
		}
	case "find":
		args := ws[i+1:]
		for len(args) > 0 { // find's own leading options: -H -L -P, -O<n>, -D <debug>
			if a := args[0]; a == "-H" || a == "-L" || a == "-P" || strings.HasPrefix(a, "-O") {
				args = args[1:]
			} else if a == "-D" && len(args) > 1 {
				args = args[2:]
			} else {
				break
			}
		}
		deletes := false
		var starts []string
		for j, o := range args {
			runs := o == "-exec" || o == "-execdir" || o == "-ok" || o == "-okdir"
			deletes = deletes || o == "-delete" || (runs && j+1 < len(args) && filepath.Base(args[j+1]) == "rm")
			if !deletes && len(starts) == j && !strings.HasPrefix(o, "-") && o != "!" {
				starts = append(starts, o)
			}
		}
		if !deletes {
			return nil
		}
		return starts
	}
	return ops
}
