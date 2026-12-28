import { useEffect, useId, useState, type ReactElement } from "react";

import { AGENTS, agentOptions, checkFailed, choosePick, launchAgent, memberPick, pickHint, pickReady, pickable, skillName, useApp, useOllamaDefault, type Found } from "../app/ctx";
import { FolderPlus } from "lucide-react";
import { Button } from "../components/ui/button";
import { FolderField, usePathCheck } from "../components/FolderField";
import { rememberPath } from "../components/FolderBrowser";
import { cn } from "../lib/utils";
import { Input, Label, Select, Textarea, type Role } from "../components/ui/controls";
import { Sheet } from "../components/ui/dialog";
import { FreeWorktrees, gitReason } from "./worktrees";
import type { Domain, FormationChange, Member, Team } from "../protocol/domain";

// Formation: every change to who is on a team is approved by the owner, but one: a card made from a
// worktree an agent asked for joins under that agent without approval, within the caps (see
// pool/agentworktree.go). A change made here is approved in the same step (team.formation); a member's
// request waits in Approvals. Who leads is not a change: the LEAD is the root of the team's tree.

/** The session id of the team's LEAD: the root of its tree, the main worker, else the first active
 * member with no active parent (mirrors the host's leadOf). */
export function leadOf(t: Team): string {
  const active = t.members.filter((m) => m.state === "active");
  return (active.find((m) => m.role === "main") ?? active.find((m) => treeParent(t, m.session_id) === ""))?.session_id ?? "";
}

/** A member's nearest active ancestor, past members that left; "" at the top (mirrors the host's treeParent). */
function treeParent(t: Team, id: string): string {
  const parent = (x: string): string => t.members.find((m) => m.session_id === x)?.parent ?? "";
  const seen = new Set([id]);
  for (let up = parent(id); up !== "" && !seen.has(up); up = parent(up)) {
    seen.add(up);
    if (t.members.some((m) => m.session_id === up && m.state === "active")) return up;
  }
  return "";
}

/** A member's label, derived, never stored (mirrors the host's teamLabel): LEAD for the root of the
 * tree, HELPER for an agent from the helper pool, BUILDER for a member the owner added with a repository
 * behind it (its worktree, or a session working in a known repository); undefined for any other member. */
export function teamLabel(t: Team, m: Member, cwd?: string, repos: { path: string }[] = []): Role | undefined {
  if (m.session_id === leadOf(t)) return "lead";
  if (m.skill_id !== undefined && m.skill_id !== "") return "helper";
  if ((m.repo_id ?? "") !== "" || (m.worktree ?? "") !== "") return "sme";
  if (cwd !== undefined && cwd !== "" && repos.some((r) => r.path !== "" && (cwd === r.path || cwd.startsWith(r.path + "/")))) return "sme";
  return undefined;
}

/** The role of a session on its active team; undefined for a session on no team. */
export function roleOf(domain: Domain, sessions: readonly { id: string; cwd?: string }[], sessionId: string): Role | undefined {
  const cwd = sessions.find((x) => x.id === sessionId)?.cwd;
  for (const t of domain.teams) {
    if (t.state !== "active") continue;
    const m = t.members.find((x) => x.session_id === sessionId && x.state === "active");
    if (m !== undefined) return teamLabel(t, m, cwd, domain.repos);
  }
  return undefined;
}

export function describeChange(domain: Domain, t: Team | undefined, c: FormationChange): string {
  const member = t?.members.find((m) => m.session_id === c.session_id)?.name ?? c.session_id ?? "";
  switch (c.op) {
    case "add":
      return c.skill_id !== undefined && c.skill_id !== ""
        ? `Add ${skillName(domain, c.skill_id)} as a helper`
        : `Add a builder for ${domain.repos.find((r) => r.id === c.repo_id)?.name ?? "a repository"}`;
    case "remove":
      return `Remove ${member}`;
    default: // a request from an older record to choose who leads; it changes nothing
      return `${String(c.op)} ${member}`;
  }
}

/** The inline approval of one formation change: the owner's own, or a member's request (approvalId). */
export function FormationSheet({ team, change, onDone, approvalId }: { team: Team; change: FormationChange; onDone?: () => void; approvalId?: string }): ReactElement {
  const app = useApp();
  const close = (): void => app.showDialog(null);
  const [reason, setReason] = useState(change.reason ?? "");
  const [busy, setBusy] = useState(false);
  // Adding a member starts an agent: the owner picks which one, as in New session; it starts on its own default model.
  const adding = change.op === "add";
  const skill = app.domain.skills.find((s) => s.id === change.skill_id);
  const allowed = AGENTS.filter((a) => (skill?.requires ?? []).length === 0 || (skill?.requires ?? []).includes(a.id));
  const [found, setFound] = useState<Found | null>(null);
  const [probeFailed, setProbeFailed] = useState(false);
  useEffect(() => {
    if (adding)
      void app.conn.request<Found>("harness.probe").then(setFound, () => {
        setProbeFailed(true);
        setFound(checkFailed());
      });
  }, [adding]);
  const hintId = useId();
  // Claude Code starts through Ollama when the member it joins runs there (its parent, the asker, else
  // the main member), or when that is the default; the owner's own pick wins.
  const ollamaDefault = useOllamaDefault();
  const joins = change.parent ?? change.requested_by ?? team.members.find((m) => m.role === "main")?.session_id;
  const joinsOllama = app.sessions.find((s) => s.id === joins)?.via === "ollama";
  const [chosen, setHarness] = useState<string | null>(null);
  const want = chosen ?? memberPick(change.harness ?? skill?.harness ?? (team.harness || "claude"), joinsOllama || ollamaDefault === true);
  // What is shown is what is sent: a wanted agent the helper may not run on, that is not installed,
  // or that can't start (Claude Code (Ollama) with no model), gives way to the first one that can.
  const usable = pickable(found, allowed);
  const harness = choosePick(usable, want, false) || want;
  const picked = adding ? launchAgent(harness) : {};
  // A builder's folder, which the owner picks here: one of the repository's free worktrees, or a new
  // worktree made now. Never the main checkout, and never one PenguPool picks.
  const builderRepo = adding && (change.skill_id ?? "") === "" ? app.domain.repos.find((r) => r.id === change.repo_id) : undefined;
  const [where, setWhere] = useState<"existing" | "new">("existing");
  const [folder, setFolder] = useState("");
  const [branch, setBranch] = useState(`pengupool/${team.name.toLowerCase().replace(/[^a-z0-9._-]+/g, "-")}/${builderRepo?.name ?? "builder"}`);
  const [from, setFrom] = useState("");
  const [branches, setBranches] = useState<string[]>([]);
  useEffect(() => {
    if (builderRepo === undefined) return;
    void app.conn.request<string[]>("repo.branches", { path: builderRepo.path }).then((bs) => setBranches(bs ?? []), () => setBranches([]));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [builderRepo?.path]);
  const place = builderRepo === undefined ? {} : where === "existing" ? { folder } : { branch: branch.trim(), new_branch: true, from: from !== "" ? from : branches[0] };
  const placed = builderRepo === undefined || (where === "existing" ? folder !== "" : branch.trim() !== "" && !branches.includes(branch.trim()) && branches.length > 0);
  const [failed, setFailed] = useState(""); // a refusal, said in the sheet
  const [reread, setReread] = useState(0); // after a refusal the list is read again
  const submit = async (): Promise<void> => {
    if (busy || (adding && usable.length === 0) || !placed) return;
    setBusy(true);
    setFailed("");
    try {
      if (approvalId !== undefined) await app.conn.request("approval.decide", { id: approvalId, decision: "approve", ...picked, ...place });
      else await app.conn.request("team.formation", { team_id: team.id, change: { ...change, ...picked, ...place, reason } });
      close();
      onDone?.();
    } catch (e) {
      // The host's or git's words, short; a folder it refused (another writer took it) is no longer picked.
      setFailed(gitReason(e));
      if (builderRepo !== undefined) {
        setFolder("");
        setReread((x) => x + 1);
      }
    } finally {
      setBusy(false);
    }
  };
  return (
    <Sheet
      title={adding ? (approvalId !== undefined ? "Approve adding a member" : "Add member") : "Approve a formation change"}
      description={`Team ${team.name}: ${describeChange(app.domain, team, change)}`}
      onClose={close}
      footer={
        <>
          <Button variant="ghost" onClick={close}>
            Cancel
          </Button>
          <Button variant="default" disabled={busy || (adding && (usable.length === 0 || !pickReady(found, ollamaDefault !== null))) || !placed} onClick={() => void submit()}>
            {adding ? (busy ? "Adding…" : approvalId !== undefined ? "Approve and add" : "Add member") : busy ? "Applying…" : "Approve change"}
          </Button>
        </>
      }
    >
      <form
        className="grid grid-cols-1 gap-4 text-label"
        onSubmit={(e) => {
          e.preventDefault();
          void submit();
        }}
      >
        {adding ? null : (
          <p className="text-muted-foreground">
            A member that leaves keeps its own experience.
          </p>
        )}
        {adding ? (
          <Label
            hintId={hintId}
            hint={
              found === null
                ? "Checking which agents are installed…"
                : usable.length === 0
                  ? `None of the agents ${skill?.name ?? "it"} runs on is installed here.`
                  : [allowed.length === 1 ? `Only ${allowed[0].label} can run ${skill?.name ?? "this helper"}` : undefined, pickHint(usable, found, harness, probeFailed)]
                      .filter((x) => x !== undefined && x !== "")
                      .join(" · ")
            }
          >
            Agent
            <Select value={harness} onChange={(e) => setHarness(e.target.value)} aria-label="Agent runtime" aria-describedby={hintId} autoFocus>
              {agentOptions(usable, (id) => (skill?.harness === id ? " (helper's default)" : ""))}
            </Select>
          </Label>
        ) : null}
        {builderRepo !== undefined ? (
          <div className="grid grid-cols-1 gap-3">
            <div className="flex gap-1 rounded-lg bg-muted p-1 text-label" role="group" aria-label="The builder's folder">
              {(
                [
                  ["existing", "Existing worktree"],
                  ["new", "New worktree"],
                ] as const
              ).map(([k, label]) => (
                <button key={k} type="button" onClick={() => setWhere(k)} aria-pressed={where === k} className={cn("flex h-7 flex-1 items-center justify-center rounded-md focus-visible:outline-2 focus-visible:outline-foreground dark:focus-visible:outline-ring", where === k ? "bg-panel font-medium shadow-sm dark:ring-1 dark:ring-faint" : "text-muted-foreground")}>
                  {label}
                </button>
              ))}
            </div>
            <p className="text-caption text-muted-foreground">The builder works in this folder only and switches branches there. Never the main checkout, which stays yours; closing the builder keeps the folder.</p>
            {where === "existing" ? (
              <FreeWorktrees
                key={reread}
                repo={builderRepo.path}
                picked={folder}
                onPick={setFolder}
                back={() => app.showDialog(<FormationSheet team={team} change={change} onDone={onDone} approvalId={approvalId} />)}
                emptyHint="Choose New worktree to make one."
              />
            ) : (
              <div className="grid grid-cols-2 items-start gap-3">
                <Label hint={branches.includes(branch.trim()) ? `${branch.trim()} already exists; pick another name.` : undefined}>
                  Branch
                  <Input value={branch} onChange={(e) => setBranch(e.target.value)} aria-invalid={branches.includes(branch.trim())} className="font-mono" />
                </Label>
                <Label hint={branches.length === 0 ? "No branches here: the repository needs at least one commit." : undefined}>
                  From
                  <Select value={from !== "" ? from : (branches[0] ?? "")} onChange={(e) => setFrom(e.target.value)} disabled={branches.length === 0}>
                    {branches.map((b) => (
                      <option key={b} value={b}>
                        {b}
                      </option>
                    ))}
                  </Select>
                </Label>
              </div>
            )}
          </div>
        ) : null}
        {failed !== "" ? (
          <p role="alert" className="rounded-md border border-danger/30 bg-danger/10 p-2 text-foreground [overflow-wrap:anywhere]">
            Not added: {failed}
          </p>
        ) : null}
        {approvalId !== undefined ? (
          change.assignment || change.reason ? (
            <p className="text-muted-foreground">Asked for: {change.assignment || change.reason}</p>
          ) : null
        ) : (
          <Label hint={adding ? "Kept with the change, in the team's record." : "Optional; kept with the change."}>
            Reason
            {adding ? <span className="font-normal text-faint"> optional</span> : null}
            <Input value={reason} onChange={(e) => setReason(e.target.value)} />
          </Label>
        )}
        <button type="submit" className="hidden" />
      </form>
    </Sheet>
  );
}

export function AddMemberSheet({ team }: { team: Team }): ReactElement {
  const app = useApp();
  const close = (): void => app.showDialog(null);
  // A helper may join twice (each copy is its own session, named pr-review-agent-2 and so on).
  const skills = app.domain.skills;
  const [kind, setKind] = useState<"freelancer" | "sme">(skills.length > 0 ? "freelancer" : "sme");
  const [skill, setSkill] = useState(skills[0]?.id ?? "");
  const [repo, setRepo] = useState(app.domain.repos[0]?.id ?? "");
  const [assignment, setAssignment] = useState("");
  const [addingRepo, setAddingRepo] = useState(app.domain.repos.length === 0);
  const [newRepo, setNewRepo] = useState("");
  const [savingRepo, setSavingRepo] = useState(false);
  const newRepoCheck = usePathCheck(addingRepo ? newRepo : "", "worktree");
  const change: FormationChange = kind === "freelancer" ? { op: "add", skill_id: skill, assignment } : { op: "add", repo_id: repo, assignment };
  return (
    <Sheet
      title={`Add a member to ${team.name}`}
      description="A helper comes from Helpers and edits nothing. A builder is an agent for one more repository; next you pick the worktree it works in."
      onClose={close}
      footer={
        <>
          <Button variant="ghost" onClick={close}>
            Cancel
          </Button>
          <Button
            variant="default"
            disabled={savingRepo || (kind === "freelancer" ? skill === "" : addingRepo ? newRepo.trim() === "" || newRepoCheck.invalid || newRepoCheck.pending : repo === "")}
            onClick={async () => {
              if (kind === "sme" && addingRepo) {
                setSavingRepo(true);
                const r = await app.call<{ id: string; path: string }>("repo.add", { path: newRepo.trim() });
                setSavingRepo(false);
                if (r !== undefined) {
                  rememberPath(r.path);
                  setRepo(r.id);
                  setAddingRepo(false);
                }
                return;
              }
              app.showDialog(<FormationSheet team={team} change={change} />);
            }}
          >
            {kind === "sme" && addingRepo ? "Add project" : "Continue"}
          </Button>
        </>
      }
    >
      <div className="grid grid-cols-1 gap-4">
        <div className="flex gap-1 rounded-lg bg-muted p-1 text-label">
          {(["freelancer", "sme"] as const).map((k) => (
            <button
              key={k}
              type="button"
              onClick={() => setKind(k)}
              aria-pressed={kind === k}
              className={cn("flex h-7 flex-1 items-center justify-center rounded-md", kind === k ? "bg-panel font-medium shadow-sm" : "text-muted-foreground")}
            >
              {k === "freelancer" ? "Helper" : "Repository builder"}
            </button>
          ))}
        </div>
        {kind === "freelancer" ? (
          <Label>
            Helper
            <Select value={skill} onChange={(e) => setSkill(e.target.value)}>
              {skills.map((s) => (
                <option key={s.id} value={s.id}>
                  {s.name}
                </option>
              ))}
            </Select>
          </Label>
        ) : addingRepo ? (
          <div className="grid gap-2">
            <FolderField label="Repository" mode="worktree" value={newRepo} onChange={setNewRepo} />
            {app.domain.repos.length > 0 ? (
              <Button size="sm" variant="ghost" className="justify-self-start" onClick={() => setAddingRepo(false)}>
                Choose a saved project
              </Button>
            ) : null}
          </div>
        ) : (
          <div className="grid gap-2">
            <Label>
              Repository
              <Select value={repo} onChange={(e) => setRepo(e.target.value)}>
                {app.domain.repos.map((r) => (
                  <option key={r.id} value={r.id}>
                    {r.name}
                  </option>
                ))}
              </Select>
            </Label>
            <Button size="sm" variant="ghost" className="justify-self-start" onClick={() => setAddingRepo(true)}>
              <FolderPlus /> Add another project
            </Button>
          </div>
        )}
        <Label hint="Optional; a default is written from the team's task.">
          Assignment
          <Textarea value={assignment} onChange={(e) => setAssignment(e.target.value)} />
        </Label>
      </div>
    </Sheet>
  );
}

export function memberBadge(domain: Domain, m: Member): string {
  if (m.role === "main") return "Main";
  if (m.role === "sme") return `Builder · ${domain.repos.find((r) => r.id === m.repo_id)?.name ?? "repository"}`;
  return skillName(domain, m.skill_id) || "Helper";
}

/** Starting a helper on its own (a skill dropped on the map): the agent is the only choice. A helper
 * works in its skill's folder on its main branch and never switches, so there is no folder, branch or
 * worktree to pick; the host refuses one (launchHelper). */
export function StartHelperSheet({ skillId }: { skillId: string }): ReactElement {
  const app = useApp();
  const close = (): void => app.showDialog(null);
  const skill = app.domain.skills.find((s) => s.id === skillId);
  const allowed = AGENTS.filter((a) => (skill?.requires ?? []).length === 0 || (skill?.requires ?? []).includes(a.id));
  const [found, setFound] = useState<Found | null>(null);
  useEffect(() => {
    void app.conn.request<Found>("harness.probe").then(setFound, () => setFound(checkFailed()));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
  const usable = pickable(found, allowed);
  const ollamaDefault = useOllamaDefault();
  const [chosen, setHarness] = useState<string | null>(null);
  const want = chosen ?? memberPick(skill?.harness ?? "claude", ollamaDefault === true);
  const harness = choosePick(usable, want, false) || want;
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState("");
  const hintId = useId();
  const submit = async (): Promise<void> => {
    if (busy || usable.length === 0) return;
    setBusy(true);
    setFailed("");
    try {
      await app.conn.request("session.launch", { skill_id: skillId, ...launchAgent(harness) });
      close();
    } catch (e) {
      setFailed(gitReason(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Sheet
      title={`Start ${skill?.name ?? "helper"}`}
      description="A helper works in its own folder on its main branch, and never switches branch or makes a worktree."
      onClose={close}
      footer={
        <>
          <Button variant="ghost" onClick={close}>
            Cancel
          </Button>
          <Button variant="default" disabled={busy || usable.length === 0 || !pickReady(found, ollamaDefault !== null)} onClick={() => void submit()}>
            {busy ? "Starting…" : "Start helper"}
          </Button>
        </>
      }
    >
      <form
        className="grid grid-cols-1 gap-4 text-label"
        onSubmit={(e) => {
          e.preventDefault();
          void submit();
        }}
      >
        <Label hintId={hintId} hint={found === null ? "Checking which agents are installed…" : usable.length === 0 ? `None of the agents ${skill?.name ?? "it"} runs on is installed here.` : pickHint(usable, found, harness)}>
          Agent
          <Select value={harness} onChange={(e) => setHarness(e.target.value)} aria-label="Agent runtime" aria-describedby={hintId} autoFocus>
            {agentOptions(usable, (id) => (skill?.harness === id ? " (helper's default)" : ""))}
          </Select>
        </Label>
        {failed !== "" ? (
          <p role="alert" className="rounded-md border border-danger/30 bg-danger/10 p-2 text-foreground [overflow-wrap:anywhere]">
            Not started: {failed}
          </p>
        ) : null}
        <button type="submit" className="hidden" />
      </form>
    </Sheet>
  );
}
