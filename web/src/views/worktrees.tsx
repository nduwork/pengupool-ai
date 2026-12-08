import { Check, Trash2 } from "lucide-react";
import { useEffect, useRef, useState, type ReactElement } from "react";
import { toast } from "sonner";

import { useApp } from "../app/ctx";
import { Button } from "../components/ui/button";
import { ConfirmButton } from "../components/ui/confirm";
import { Input } from "../components/ui/controls";
import { Sheet } from "../components/ui/dialog";
import { cn } from "../lib/utils";
import type { SessionView } from "../protocol/control";

// Worktrees, read with `git worktree list` (repo.worktrees), so worktrees made here, by an agent, in
// another tool or by hand all show up. A session's card is one folder; worktrees are added and the free
// ones removed in New session (Existing worktree), and a card switches its own folder's branch.

export type Worktree = { path: string; branch: string; main: boolean; ours?: boolean };

export const IN_ONE_WORKTREE = "A branch can be checked out in only one worktree: switch the other worktree off it first.";
/** New session's Existing branch hint: why a branch can't be picked, and how to start from a pull request's branch. */
export const BRANCH_IN_USE = `${IN_ONE_WORKTREE} To work on a pull request's branch, make a local branch of it (git fetch origin <branch>, then git branch <branch> origin/<branch>) and pick it under Existing branch.`;

/** Branch → who has it checked out: the session in that worktree, else the folder's name. */
export function branchesInUse(ws: Worktree[], sessions: { cwd: string; name: string }[]): Map<string, string> {
  return new Map(ws.filter((w) => w.branch !== "").map((w) => [w.branch, sessions.find((s) => s.cwd === w.path)?.name ?? (w.path.split("/").pop() ?? w.path)]));
}

/** The worktree a folder is in (the longest worktree path at or above it), or the folder itself. */
export function checkoutOf(path: string, ws: Worktree[]): string {
  const holds = ws.filter((w) => path === w.path || path.startsWith(w.path + "/"));
  return holds.sort((a, b) => b.path.length - a.path.length)[0]?.path ?? path;
}

/** In a checkout: at its root or below (a nested repository counts too; the warning errs on the safe side). */
export function inCheckout(root: string, dir: string): boolean {
  return dir === root || dir.startsWith(root + "/");
}

/** A session's branch as shown: git's "HEAD" for a detached checkout reads "detached", as on worktree rows. */
export function branchLabel(b: string | undefined): string {
  return b === undefined || b === "" ? "" : b === "HEAD" ? "detached" : b;
}

/** The branch a session shows anywhere (card, hover): none for a helper (a session started from the
 * Skill library, so keyed on its skill, not on any wording), which always reads its skills from main. */
export function cardBranch(s: { branch?: string; skill_id?: string }): string {
  return (s.skill_id ?? "") !== "" ? "" : branchLabel(s.branch);
}

/** What a map card shows where it has no branch: a helper's agent (its skill's name, keyed on its
 * skill), else the folder's name. A helper whose skill is gone shows HELPER_REMOVED (its folder is a session id). */
export const HELPER_REMOVED = "helper removed";

export function cardPlace(s: { cwd: string; skill_id?: string }, skillName: (id: string) => string): string {
  if ((s.skill_id ?? "") === "") return s.cwd.split("/").filter(Boolean).pop() ?? "";
  return skillName(s.skill_id ?? "") || HELPER_REMOVED;
}

/** Where MidTrunc splits a name: not at all when it is short (one span, so "main" never reads
 * "ma in"), else into a start that gives way and its last 10 characters. */
export function midSplit(text: string): [string, string] | null {
  return text.length <= 14 ? null : [text.slice(0, text.length - 10), text.slice(text.length - 10)];
}

/** A branch in a row that shrinks: the start gives way (ellipsis) while its last characters stay, at
 * any width. The full name is the title. */
export function MidTrunc({ text, className }: { text: string; className?: string }): ReactElement {
  const parts = midSplit(text);
  if (parts === null) {
    return (
      <span className={cn("min-w-0 truncate", className)} title={text}>
        {text}
      </span>
    );
  }
  return (
    // overflow-hidden: in a very narrow row the end is clipped rather than pushing the row wider.
    <span className={cn("inline-flex min-w-0 justify-end overflow-hidden", className)} title={text}>
      <span className="min-w-[2ch] truncate">{parts[0]}</span>
      <span className="shrink-0">{parts[1]}</span>
    </span>
  );
}

/** The worktrees no running session that writes is in (at its root or in a subfolder). A helper does
 *  not count: it writes only in its temp folder, so a builder or a session may share a folder with it. */
export function freeOf(ws: Worktree[], sessions: { cwd: string; state: string; skill_id?: string }[]): Worktree[] {
  return ws.filter((w) => !sessions.some((x) => x.state === "running" && (x.skill_id ?? "") === "" && inCheckout(w.path, x.cwd)));
}

/** A repository's linked worktrees no running session is in, from git (so ones made outside PenguPool
 *  Agent too), to pick one: New session's Existing worktree, and a builder's folder. Each row can be
 *  removed (two clicks; the Discard sheet when it holds changes, after which back reopens the caller).
 *  Which are free follows the sessions live, and a pick a session takes meanwhile is dropped. */
export function FreeWorktrees({ repo, picked, onPick, back, emptyHint }: { repo: string; picked: string; onPick: (path: string) => void; back: () => void; emptyHint: string }): ReactElement {
  const app = useApp();
  // As git lists them; "not-git": the folder is missing or no Git repository. null while loading.
  const [linked, setLinked] = useState<Worktree[] | "not-git" | null>(null);
  const [tick, setTick] = useState(0);
  useEffect(() => {
    setLinked(null);
    if (repo === "") return;
    let live = true;
    void app.conn.request<Worktree[]>("repo.worktrees", { path: repo }).then(
      (ws) => live && setLinked(ws?.[0]?.main === true ? ws.slice(1) : "not-git"),
      () => live && setLinked("not-git"),
    );
    return () => {
      live = false;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [repo, tick]);
  const free = Array.isArray(linked) ? freeOf(linked, app.sessions) : [];
  const gone = picked !== "" && linked !== null && !free.some((w) => w.path === picked);
  useEffect(() => {
    if (gone) onPick("");
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [gone]);
  return (
    <div className="grid grid-cols-1 gap-1">
      <p className="text-label font-medium">Worktree</p>
      {linked === null && repo !== "" ? <p className="text-label text-faint">Reading worktrees…</p> : null}
      {linked === "not-git" ? <p className="text-label text-muted-foreground">Not a Git repository, or the folder is missing. Choose a local Git repository.</p> : null}
      {Array.isArray(linked) && free.length === 0 ? <p className="text-label text-muted-foreground">No worktree of this repository is free: each has a session, or there are none. {emptyHint}</p> : null}
      <div role="radiogroup" aria-label="Worktrees with no session" className="grid grid-cols-1 gap-px">
        {free.map((w) => {
          const tail = w.path.split("/").filter(Boolean).pop() ?? w.path;
          const on = picked === w.path && !gone;
          return (
            <div key={w.path} className={cn("flex items-start gap-2 rounded-md px-2 py-1.5 text-label hover:bg-hover", on && "bg-selected")}>
              <button type="button" role="radio" aria-checked={on} onClick={() => onPick(w.path)} className="grid min-w-0 flex-1 grid-cols-1 text-left focus-visible:outline-2 focus-visible:outline-ring">
                <span className="flex items-baseline gap-2">
                  <span className="font-medium [overflow-wrap:anywhere]">{tail}</span>
                  <span className="font-mono text-caption text-muted-foreground [overflow-wrap:anywhere]">{w.branch !== "" ? w.branch : "detached"}</span>
                  <span className="ml-auto shrink-0 text-micro text-muted-foreground">{w.ours === true ? "made by PenguPool" : "made elsewhere"}</span>
                </span>
                <span className="font-mono text-micro text-muted-foreground [overflow-wrap:anywhere]">{w.path}</span>
              </button>
              <ConfirmButton
                idle={<Trash2 className="size-3.5" />}
                idleLabel={`Remove worktree ${tail}…`}
                armed="Remove"
                idleClassName="grid size-7 shrink-0 place-items-center rounded text-muted-foreground hover:text-danger"
                onConfirm={() => removeWorktree(app, repo, w, () => setTick((x) => x + 1), back)}
              />
            </div>
          );
        })}
      </div>
    </div>
  );
}

/** A git refusal, short: the transport's "conflict: " off, and the lines that say why (a rejected
 *  ref, the remote's own words, an error), at most three; git's "hint:" advice is left out. */
export function gitReason(e: unknown): string {
  const text = (e instanceof Error ? e.message : String(e)).replace(/^\w+: /, "");
  const lines = text
    .split("\n")
    .map((l) => l.trim())
    .filter((l) => l !== "" && !l.startsWith("hint:"));
  const why = lines.filter((l) => /^(remote:|!|error:|fatal:)/.test(l) || /rejected|denied|nothing was changed/.test(l));
  return (why.length > 0 ? why : lines).slice(0, 3).join(" ");
}

/** Remove a worktree no session is in: at once when nothing would be lost, else the Discard sheet,
 *  which lists what would be: changed and untracked files, and what git ignores there (a .env, build
 *  output), which git deletes with the folder without a word. back reopens the view the sheet replaced
 *  (Cancel, or after a remove). */
export function removeWorktree(app: ReturnType<typeof useApp>, repo: string, w: Worktree, onChange: () => void, back?: () => void): void {
  const tail = w.path.split("/").filter(Boolean).pop() ?? w.path;
  void app.call<Lost>("worktree.changes", { repo, path: w.path }).then((r) => {
    if (r === undefined) return;
    if (r.changes.length > 0 || (r.ignored ?? []).length > 0) {
      app.showDialog(<DiscardWorktreeSheet repo={repo} path={w.path} branch={w.branch} changes={r.changes} ignored={r.ignored ?? []} onDone={onChange} back={back} />);
      return;
    }
    void app.call("worktree.remove", { repo, path: w.path }).then((x) => {
      if (x !== undefined) toast.success(`Worktree ${tail} removed`); // a refusal is the host's error toast
      onChange();
    });
  });
}

/** What removing a worktree deletes for good: files changed or untracked, and what git ignores there
 *  (an ignored folder is one entry). */
type Lost = { changes: string[]; ignored?: string[] };

/** Removing a worktree with changed, untracked or ignored files: lists them, and Discard and remove
 *  deletes them with the folder. The branch and its commits stay. */
const SHOWN_MAX = 200;
export function DiscardWorktreeSheet({ repo, path, branch, changes: first, ignored: firstIgnored, onDone, back }: { repo: string; path: string; branch: string; changes: string[]; ignored: string[]; onDone: () => void; back?: () => void }): ReactElement {
  const app = useApp();
  const close = (): void => (back !== undefined ? back() : app.showDialog(null));
  const [busy, setBusy] = useState(false);
  const [changes, setChanges] = useState(first);
  const [ignored, setIgnored] = useState(firstIgnored);
  const tail = path.split("/").filter(Boolean).pop() ?? path;
  const n = changes.length;
  const more = n - Math.min(n, SHOWN_MAX);
  const discard = async (): Promise<void> => {
    setBusy(true);
    try {
      await app.conn.request("worktree.remove", { repo, path, force: true });
      toast.success(`Worktree ${tail} removed`);
      onDone();
      close();
    } catch (e) {
      // The host's words, without the transport's "conflict: " in front.
      const why = (e instanceof Error ? e.message : String(e)).replace(/^\w+: /, "");
      toast.error(`Couldn't remove ${tail}: ${why}`);
      onDone();
      // The folder may have changed meanwhile: show what a retry would discard.
      void app.call<Lost>("worktree.changes", { repo, path }).then((r) => {
        if (r === undefined) return;
        setChanges(r.changes);
        setIgnored(r.ignored ?? []);
      });
    } finally {
      setBusy(false);
    }
  };
  return (
    <Sheet
      title={`Discard changes in ${tail}?`}
      description={<span className="font-mono [overflow-wrap:anywhere]">{path}</span>}
      onClose={close}
      footer={
        <>
          <Button variant="ghost" onClick={close}>
            Cancel
          </Button>
          <Button variant="danger" disabled={busy} onClick={() => void discard()}>
            {busy ? "Removing…" : "Discard and remove"}
          </Button>
        </>
      }
    >
      <p className="mb-3 text-label text-muted-foreground">
        {n === 0
          ? ignored.length > 0 ? "No file is changed or untracked. " : "No changed or untracked files are left. "
          : `${n === 1 ? "This file is" : `These ${n.toLocaleString()} files are`} changed or untracked, in no commit: removing the worktree deletes ${n === 1 ? "it" : "them"} for good. `}
        {ignored.length === 0 ? "" : "What git ignores there (listed below) is deleted too. "}
        {branch !== "" ? (
          <>
            Branch <span className="font-mono">{branch}</span> and its commits are kept.
          </>
        ) : (
          "Its commits are kept."
        )}
      </p>
      {n > 0 ? (
        <ul className="grid max-h-60 grid-cols-1 gap-1 overflow-y-auto rounded-md border border-border p-2 font-mono text-caption [overflow-wrap:anywhere]" aria-label="Files that will be deleted">
          {changes.slice(0, SHOWN_MAX).map((f) => (
            <li key={f}>{f}</li>
          ))}
          {more > 0 ? <li className="font-sans text-muted-foreground">and {more.toLocaleString()} more</li> : null}
        </ul>
      ) : null}
      {ignored.length > 0 ? (
        <>
          <p className="mb-1 mt-3 text-label text-muted-foreground">Ignored by git, in no commit either, deleted with the folder (a folder stands for everything in it):</p>
          <ul className="grid max-h-40 grid-cols-1 gap-1 overflow-y-auto rounded-md border border-border p-2 font-mono text-caption [overflow-wrap:anywhere]" aria-label="Ignored files that will be deleted">
            {ignored.slice(0, SHOWN_MAX).map((f) => (
              <li key={f}>{f}</li>
            ))}
            {ignored.length > SHOWN_MAX ? <li className="font-sans text-muted-foreground">and {(ignored.length - SHOWN_MAX).toLocaleString()} more</li> : null}
          </ul>
        </>
      ) : null}
    </Sheet>
  );
}

/** Switch a folder (a session's, or a worktree's) to another local branch: a filterable list from
 * repo.branches, the current one ticked, one checked out in another worktree dimmed with who has it.
 * A session there mid-turn needs a second click. git's refusal comes back as an error toast. */
export function SwitchBranchSheet({ path, session, onDone }: { path: string; session?: SessionView; onDone?: () => void }): ReactElement {
  const app = useApp();
  const close = (): void => app.showDialog(null);
  const [branches, setBranches] = useState<string[] | null>(null);
  const [inUse, setInUse] = useState<Map<string, string>>(new Map());
  const [current, setCurrent] = useState("");
  const [root, setRoot] = useState(path); // the checkout git switches, which a subfolder stands for
  const [helperHere, setHelperHere] = useState<Set<string>>(new Set()); // helpers in this very checkout, not a nested one
  const [filter, setFilter] = useState("");
  const [pick, setPick] = useState("");
  const [sure, setSure] = useState(false);
  const [busy, setBusy] = useState(false);
  const filterRef = useRef<HTMLInputElement>(null);
  useEffect(() => {
    // After the menu that opened the sheet has handed focus back (autoFocus alone loses to it).
    const t = setTimeout(() => filterRef.current?.focus(), 0);
    void app.call<string[]>("repo.branches", { path }).then((bs) => setBranches(bs ?? []));
    void app.call<Worktree[]>("repo.worktrees", { path }).then((ws) => {
      const top = checkoutOf(path, ws ?? []);
      setRoot(top);
      setCurrent(ws?.find((w) => w.path === top)?.branch ?? session?.branch ?? "");
      setInUse(branchesInUse((ws ?? []).filter((w) => w.path !== top), app.sessions));
    });
    return () => clearTimeout(t);
  }, [path]);
  // A helper below the root may be in a nested repository or worktree, which keeps its own branch: ask
  // git which checkout each one is in, as the host does. Again whenever a helper there starts or stops.
  const near = app.sessions.filter((x) => x.state === "running" && (x.skill_id ?? "") !== "" && inCheckout(root, x.cwd));
  const nearKey = near.map((x) => x.id + "@" + x.cwd).join("|");
  useEffect(() => {
    let live = true;
    void Promise.all(
      near.map((x) => app.conn.request<Worktree[]>("repo.worktrees", { path: x.cwd }).then((hw) => (checkoutOf(x.cwd, hw ?? []) === root ? x.id : ""), () => "")),
    ).then((ids) => live && setHelperHere(new Set(ids.filter((id) => id !== ""))));
    return () => {
      live = false;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [root, nearKey]);
  // Live, not the snapshot the sheet opened with: a session may start a turn while the owner picks.
  // Any agent working anywhere in the checkout: git switches the files under all of them.
  // Waiting on a permission prompt counts: an approved command would then run against other files.
  const midTurn = app.sessions.filter((x) => x.state === "running" && (x.status === "working" || x.status === "approval") && (x.id === session?.id || inCheckout(root, x.cwd)));
  const working = midTurn.length > 0;
  // A helper never switches branch, and the host refuses a switch of a folder one runs in: say so first.
  const helpers = app.sessions.filter((x) => x.state === "running" && (x.skill_id ?? "") !== "" && (x.id === session?.id || helperHere.has(x.id)));
  const shown = (branches ?? []).filter((b) => filter === "" || b.toLowerCase().includes(filter.toLowerCase()));
  const open = shown.filter((b) => b !== current && !inUse.has(b));
  const name = session?.name ?? (path.split("/").filter(Boolean).pop() ?? path);
  const go = async (): Promise<void> => {
    if (working && !sure) {
      setSure(true);
      return;
    }
    setBusy(true);
    try {
      const r = await app.conn.request<{ branch: string; warning?: string }>("repo.checkout", { path, branch: pick });
      // git switched and a hook of the branch then failed: the switch stands, the hook's words are shown.
      if (r?.warning !== undefined && r.warning !== "") toast.warning(`Switched ${name} to ${pick}. A git hook then failed: ${r.warning}`);
      else toast.success(`Switched ${name} to ${pick}`);
      onDone?.();
      close();
    } catch (e) {
      // git's own words, without the transport's "conflict: git switch: error:" in front.
      const why = (e instanceof Error ? e.message : String(e)).replace(/^\w+: /, "").replace(/^git switch: /, "").replace(/^(error|fatal): /, "");
      toast.error(`Couldn't switch to ${pick}: ${why}`);
    } finally {
      setBusy(false);
    }
  };
  return (
    <Sheet
      title={`Switch branch of ${name}`}
      description={<span className="font-mono [overflow-wrap:anywhere]">{session?.cwd ?? path}</span>}
      onClose={close}
      footer={
        <>
          <Button variant="ghost" onClick={close}>
            Cancel
          </Button>
          <Button variant="default" disabled={busy || pick === "" || pick === current || helpers.length > 0} onClick={() => void go()}>
            {busy ? "Switching…" : working && sure ? `Switch to ${pick} while it works` : pick !== "" ? `Switch to ${pick}` : "Switch"}
          </Button>
        </>
      }
    >
      {helpers.length > 0 ? (
        <p role="alert" className="mb-3 rounded-md bg-muted p-2 text-label">
          {helpers.map((x) => x.name).join(", ")} {helpers.length === 1 ? "is a helper" : "are helpers"} running here, and a helper stays on its branch: stop {helpers.length === 1 ? "it" : "them"} to switch.
        </p>
      ) : working ? <p className="mb-3 rounded-md bg-muted p-2 text-label">{midTurn.map((x) => x.name).join(", ")} {midTurn.length === 1 ? "is" : "are"} mid-turn or waiting on a prompt: switching changes the files under {midTurn.length === 1 ? "it" : "them"}. Switch only if you mean to.</p> : null}
      <Input
        ref={filterRef}
        value={filter}
        onChange={(e) => setFilter(e.target.value)}
        onKeyDown={(e) => {
          // Enter picks the one branch the filter leaves that can be switched to.
          if (e.key === "Enter" && open.length === 1) {
            e.preventDefault();
            setPick(open[0]);
            setSure(false);
          }
        }}
        placeholder="Filter branches"
        className="mb-3"
        autoFocus
        aria-label="Filter branches"
      />
      {branches === null ? <p className="text-label text-faint">Reading branches…</p> : null}
      {branches !== null && branches.length === 0 ? <p className="text-label text-muted-foreground">This folder has no local branches to switch to (it is outside Git, or a new repository with no commit yet).</p> : null}
      {branches !== null && branches.length > 0 && shown.length === 0 ? <p className="text-label text-muted-foreground">No branches match.</p> : null}
      <div className="grid max-h-80 grid-cols-1 gap-px overflow-y-auto" aria-label="Branches">
        {shown.map((b) => {
          const by = inUse.get(b);
          const here = b === current;
          return (
            <button
              key={b}
              type="button"
              aria-pressed={pick === b}
              disabled={by !== undefined || here}
              onClick={() => {
                setPick(b);
                setSure(false);
              }}
              className={cn("flex h-7 items-center gap-2 rounded-md px-2 text-left text-label hover:bg-hover disabled:hover:bg-transparent", pick === b && "bg-selected")}
            >
              <span className="grid size-4 shrink-0 place-items-center">{here ? <Check className="size-3.5" aria-hidden /> : null}</span>
              <MidTrunc text={b} className={cn("flex-1 justify-start font-mono", by !== undefined && "opacity-50")} />
              {here ? <span className="shrink-0 text-micro text-muted-foreground">current</span> : null}
              {by !== undefined ? <span className="shrink-0 text-micro text-muted-foreground">in use by {by}</span> : null}
            </button>
          );
        })}
      </div>
      {(branches ?? []).some((b) => b !== current && inUse.has(b)) ? <p className="mt-2 text-label text-muted-foreground">Dimmed: checked out in another worktree. {IN_ONE_WORKTREE}</p> : null}
    </Sheet>
  );
}

/** The worktrees an agent made during a turn without PenguPool (past its catch), offered on its card:
 *  open one as a card in the agent's team, or dismiss the offer. Nothing starts there by itself, as the
 *  agent may be working in it, and two sessions never share a folder. */
export function StrayWorktreesSheet({ s }: { s: SessionView }): ReactElement {
  const app = useApp();
  const close = (): void => app.showDialog(null);
  const live = app.sessions.find((x) => x.id === s.id) ?? s;
  const stray = live.stray ?? [];
  const [busy, setBusy] = useState("");
  const answer = async (path: string, dismiss: boolean): Promise<void> => {
    setBusy(path);
    const folder = path.split("/").filter(Boolean).pop() ?? path;
    try {
      const r = await app.conn.request<SessionView | null>("worktree.adopt", { session_id: s.id, path, dismiss });
      if (!dismiss) toast.success(`Started ${r?.name ?? "a card"} in ${folder}`);
      if (stray.length <= 1) close();
    } catch (e) {
      toast.error(`Couldn't ${dismiss ? "dismiss" : `open ${folder} as a card`}: ${gitReason(e)}`); // the host's words, without the code in front
    } finally {
      setBusy("");
    }
  };
  return (
    <Sheet
      title={`Worktrees ${s.name} made outside PenguPool`}
      description="A card stays in its own folder, so a new worktree is a new card. Open one as a card in the agent's team, or dismiss it; the worktree itself stays either way."
      onClose={close}
      footer={
        <Button variant="ghost" onClick={close}>
          Close
        </Button>
      }
    >
      {stray.length === 0 ? <p className="text-label text-muted-foreground">Nothing is offered any more.</p> : null}
      <ul className="grid gap-2">
        {stray.map((path) => (
          <li key={path} className="flex flex-wrap items-center gap-2 rounded-md border border-border p-2">
            <span className="min-w-0 flex-1">
              <span className="block font-mono text-label">{path.split("/").filter(Boolean).pop() ?? path}</span>
              <span className="block font-mono text-caption text-muted-foreground [overflow-wrap:anywhere]">{path}</span>
            </span>
            <Button variant="ghost" size="sm" disabled={busy !== ""} onClick={() => void answer(path, true)}>
              Dismiss
            </Button>
            <Button size="sm" disabled={busy !== ""} onClick={() => void answer(path, false)}>
              {busy === path ? "Starting…" : "Open as card"}
            </Button>
          </li>
        ))}
      </ul>
    </Sheet>
  );
}
