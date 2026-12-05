import { ArrowUpToLine, ChevronDown, ChevronRight, Copy, Eraser, ExternalLink, FolderOpen, FoldVertical, GitBranch, History, IdCard, Pencil, Plus, RotateCcw, SquareTerminal, Users, X } from "lucide-react";
import { ContextMenu } from "radix-ui";
import { useEffect, useRef, useState, type ReactElement, type ReactNode } from "react";
import { toast } from "sonner";

import { AGENTS, ago, harnessLabel, isAgent, teamOf, useApp } from "../../app/ctx";
import { localDesktop, onSSHHost } from "../../app/desktop";
import { macActions, useHostOS } from "../../app/hostOS";
import { Button } from "../../components/ui/button";
import { ConfirmButton } from "../../components/ui/confirm";
import { Badge, Input, Label, Textarea } from "../../components/ui/controls";
import { Sheet } from "../../components/ui/dialog";
import type { SessionView } from "../../protocol/control";
import type { Team } from "../../protocol/domain";
import { cn } from "../../lib/utils";
import { NewSessionDialog } from "../NewSession";
import { checkoutOf, gitReason, inCheckout, SwitchBranchSheet, type Worktree } from "../worktrees";
import { busyNow, followInSettings } from "../restartAll";

// The session actions v1 offered on a card's right-click menu, and the background menu.

const itemCls = "flex h-7 cursor-default select-none items-center gap-2 rounded-md px-2 text-label outline-none data-[disabled]:opacity-40 data-[highlighted]:bg-hover";
const sepCls = "my-1 h-px bg-border";

export function MenuContent({ children }: { children: ReactNode }): ReactElement {
  return (
    <ContextMenu.Portal>
      <ContextMenu.Content className="z-50 min-w-56 rounded-lg border border-border bg-raised p-1 shadow-2xl">{children}</ContextMenu.Content>
    </ContextMenu.Portal>
  );
}

/** A menu row: an icon column (as v1's VS Code menus, kept even when empty so labels line up), then the label. */
export function Item({ onSelect, children, disabled, danger, icon }: { onSelect: () => void; children: ReactNode; disabled?: boolean; danger?: boolean; icon?: ReactElement }): ReactElement {
  return (
    <ContextMenu.Item className={itemCls + (danger === true ? " text-danger" : "")} onSelect={onSelect} disabled={disabled}>
      <span className={cn("grid size-4 shrink-0 place-items-center [&_svg]:size-3.5", danger === true ? "text-danger" : "text-muted-foreground")}>{icon}</span>
      {children}
    </ContextMenu.Item>
  );
}

export function Sep(): ReactElement {
  return <ContextMenu.Separator className={sepCls} />;
}

/** The card menu: v1's session commands, mapped onto the host's actions. */
function restartNow(app: ReturnType<typeof useApp>, s: SessionView): void {
  void app.call<{ fresh?: boolean }>("session.restart", { session_id: s.id }).then((r) => {
    if (r?.fresh === true) toast(`${s.name} had no saved conversation, so it started fresh in the same place.`);
  });
}

/** Restart & resume on a busy session: cut its turn off now, or restart it once the turn ends. */
function RestartSessionSheet({ s }: { s: SessionView }): ReactElement {
  const app = useApp();
  const close = (): void => app.showDialog(null);
  const wait = async (): Promise<void> => {
    close();
    if ((await app.call("run.restartAll", { session_id: s.id })) === undefined) return;
    toast(`${s.name} restarts once its turn ends`, { action: { label: "Follow in Settings", onClick: () => followInSettings(app.setNav) } });
  };
  return (
    <Sheet
      title={`Restart ${s.name}?`}
      description={`${s.name} is mid-turn or waiting on you. Restarting now cuts that turn off.`}
      onClose={close}
      footer={
        <>
          <Button variant="ghost" onClick={close}>
            Not now
          </Button>
          <Button
            onClick={() => {
              close();
              restartNow(app, s);
            }}
          >
            Restart now
          </Button>
          <Button variant="default" onClick={() => void wait()}>
            Wait for its turn to end
          </Button>
        </>
      }
    >
      {null}
    </Sheet>
  );
}

export function SessionMenu({ s, folded, canFold, onFold }: { s: SessionView; folded: boolean; canFold: boolean; onFold: (v: boolean) => void }): ReactElement {
  const app = useApp();
  const hostOS = useHostOS();
  const agent = isAgent(s);
  const running = s.state === "running";
  const team = teamOf(app.domain, s.id);
  const main = team?.members.find((m) => m.session_id === s.id && m.state === "active")?.role === "main";
  const show = (d: ReactElement): void => app.showDialog(d);
  const close = (): void => app.showDialog(null);
  return (
    <MenuContent>
      <Item icon={<SquareTerminal />} onSelect={() => app.select(s.id)}>
        Open / focus session
      </Item>
      <Sep />
      <Item icon={<Plus />} disabled={!agent} onSelect={() => show(<NewSessionDialog parentId={s.id} onClose={close} />)}>
        New child session…
      </Item>
      <Item icon={<History />} disabled={!agent} onSelect={() => show(<PreviousSheet parentId={s.id} />)}>
        Add previous session as child…
      </Item>
      <Sep />
      {(s.skill_id ?? "") === "" ? ( // a helper never switches branch
        <Item icon={<GitBranch />} disabled={s.branch === undefined || s.branch === ""} onSelect={() => show(<SwitchBranchSheet path={s.cwd} session={s} />)}>
          Switch branch…
        </Item>
      ) : null}
      {macActions(hostOS) ? (
        <Item icon={<FolderOpen />} onSelect={() => localDesktop?.revealPath(s.cwd)} disabled={localDesktop === undefined}>
          Reveal session folder
        </Item>
      ) : null}
      <Item
        icon={<Copy />}
        onSelect={() => {
          void navigator.clipboard.writeText(s.cwd);
          toast.success("Path copied");
        }}
      >
        Copy path
      </Item>
      <Item
        icon={<SquareTerminal />}
        onSelect={() =>
          void app.call<SessionView>("shell.open", { cwd: s.cwd }).then((t) => {
            if (t !== undefined) app.select(t.id);
          })
        }
      >
        New terminal in this folder
      </Item>
      {macActions(hostOS) ? (
        <Item icon={<ExternalLink />} onSelect={() => void app.call("session.open_terminal", { session_id: s.id })} disabled={!running || onSSHHost}>
        Open in Terminal app
      </Item>
      ) : null}
      <Sep />
      <Item disabled={!agent || !running} onSelect={() => void app.call("session.slash", { session_id: s.id, command: "compact" })} icon={<FoldVertical />}>
        Compact context (/compact)
      </Item>
      <Item disabled={!agent || !running} onSelect={() => void app.call("session.slash", { session_id: s.id, command: "clear" })} icon={<Eraser />}>
        Fresh context ({AGENTS.find((a) => a.id === s.harness)?.clear ?? "/clear"})
      </Item>
      <Item icon={<RotateCcw />} disabled={!agent} onSelect={() => (running && busyNow(s) ? show(<RestartSessionSheet s={s} />) : restartNow(app, s))}>
        Restart & resume
      </Item>
      <Sep />
      <Item icon={<Pencil />} onSelect={() => show(<RenameSheet s={s} />)}>
        Rename…
      </Item>
      <Item icon={<IdCard />} onSelect={() => show(<DescribeSheet s={s} />)}>
        Describe role…
      </Item>
      {team !== undefined ? (
        <Item icon={<Users />} onSelect={() => show(<RenameSheet team={team} />)}>
          Rename group {team.name}…
        </Item>
      ) : null}
      {team !== undefined && !main ? (
        <Item icon={<ArrowUpToLine />} onSelect={() => void app.call("team.group", { session_id: s.id })}>
          Split off as its own group, with its members (leave {team.name})
        </Item>
      ) : null}
      {team !== undefined && !main ? (
        <Item icon={<ArrowUpToLine />} onSelect={() => void app.call("team.group", { session_id: s.id, ungroup: true })}>
          Remove from {team.name} (keeps running, ungrouped)
        </Item>
      ) : null}
      {canFold ? (
        <Item icon={folded ? <ChevronRight /> : <ChevronDown />} onSelect={() => onFold(!folded)}>
          {folded ? "Unfold group" : "Fold group"}
        </Item>
      ) : null}
      <Sep />
      <Item icon={<Eraser />} onSelect={() => show(<DeleteRunLogSheet s={s} />)}>
        Delete run log…
      </Item>
      <Item danger icon={<X />} onSelect={() => show(<CloseSheet s={s} />)}>
        Close…
      </Item>
    </MenuContent>
  );
}

/** Renames a session, or a group when `team` is given. */
export function RenameSheet({ s, team }: { s?: SessionView; team?: Team }): ReactElement {
  const app = useApp();
  const current = team?.name ?? s?.name ?? "";
  const [name, setName] = useState(current);
  const close = (): void => app.showDialog(null);
  const save = async (): Promise<void> => {
    const r = team !== undefined ? await app.call("team.rename", { team_id: team.id, name }) : await app.call("session.rename", { session_id: s?.id, name });
    if (r !== undefined) close();
  };
  return (
    <Sheet
      title={`Rename ${team !== undefined ? "group " : ""}${current}`}
      description={team !== undefined ? "The name shown in the sidebar and the map." : "Teammates address members by name."}
      onClose={close}
      footer={
        <>
          <Button variant="ghost" onClick={close}>
            Cancel
          </Button>
          <Button variant="default" disabled={name.trim() === ""} onClick={() => void save()}>
            Rename
          </Button>
        </>
      }
    >
      <form
        onSubmit={(e) => {
          e.preventDefault();
          void save();
        }}
      >
        <Input value={name} onChange={(e) => setName(e.target.value)} autoFocus />
      </form>
    </Sheet>
  );
}

export function DescribeSheet({ s }: { s: SessionView }): ReactElement {
  const app = useApp();
  const [text, setText] = useState(s.summary ?? "");
  const close = (): void => app.showDialog(null);
  return (
    <Sheet
      title={`Describe ${s.name}'s role`}
      description="Shown on the map and given to the agent with its team context."
      onClose={close}
      footer={
        <>
          <Button variant="ghost" onClick={close}>
            Cancel
          </Button>
          <Button
            variant="default"
            onClick={async () => {
              if ((await app.call("session.describe", { session_id: s.id, summary: text })) !== undefined) close();
            }}
          >
            Save
          </Button>
        </>
      }
    >
      <Label hint="One or two lines: what this session owns.">
        Role
        <Textarea value={text} onChange={(e) => setText(e.target.value)} autoFocus placeholder="Owns the release pipeline and its checks" />
      </Label>
    </Sheet>
  );
}

/** The run log is the host's disposable record of what the agent did; the owner may purge it. */
export function DeleteRunLogSheet({ s }: { s: SessionView }): ReactElement {
  const app = useApp();
  const close = (): void => app.showDialog(null);
  return (
    <Sheet
      title={`Delete the run log of ${s.name}?`}
      description="Removes the file the host keeps of this session's activity. The session, its transcript and the team's record are not touched."
      onClose={close}
      footer={
        <>
          <Button variant="ghost" onClick={close}>
            Cancel
          </Button>
          <Button
            variant="danger"
            onClick={async () => {
              if ((await app.call("runlog.delete", { session_id: s.id })) !== undefined) {
                toast.success("Run log deleted");
                close();
              }
            }}
          >
            Delete run log
          </Button>
        </>
      }
    >
      <span />
    </Sheet>
  );
}

/** What Commit, push and remove would do (worktree.save_preview). */
interface SaveView {
  changes: string[];
  branch: string;
  remote?: string;
  target?: string;
  upstream?: boolean;
  /** The branch is already on the remote, as the remote answered. */
  exists?: boolean;
  /** Where the push really goes, when it is not the remote's own URL (remote.<name>.pushurl). */
  push_url?: string;
  ahead: number;
  /** Why it cannot push at all: a detached HEAD, no remote, the remote's default branch. */
  refused?: string;
}


const LISTED_MAX = 200;

export function CloseSheet({ s }: { s: SessionView }): ReactElement {
  const app = useApp();
  const close = (): void => app.showDialog(null);
  const team = teamOf(app.domain, s.id);
  const helper = team?.members.find((m) => m.session_id === s.id && m.worktree !== undefined && m.role !== "main");
  // A session of its own in a linked worktree: closing it asks what becomes of the worktree. Keep it
  // (the default), commit and push its work then remove it, or remove it without saving.
  const [wt, setWt] = useState<{ repo: string; root: string } | null>(null);
  const [view, setView] = useState<SaveView | null>(null);
  const [message, setMessage] = useState(`${s.name}: work in progress`);
  const [stopped, setStopped] = useState(false); // closed already, by an earlier try in this sheet (an ended card is still closed: that forgets it)
  const [busy, setBusy] = useState("");
  const [failed, setFailed] = useState(""); // the last refusal, said in the sheet
  // Closed mid-save, the sheet is gone but the save goes on: its outcome then comes as a toast.
  const open = useRef(true);
  useEffect(
    () => () => {
      open.current = false;
    },
    [],
  );
  useEffect(() => {
    if (helper !== undefined) return;
    void app.conn.request<Worktree[]>("repo.worktrees", { path: s.cwd }).then((ws) => {
      if (ws?.[0]?.main !== true) return;
      const root = checkoutOf(s.cwd, ws);
      if (root === ws[0].path || !ws.some((w) => w.path === root)) return;
      setWt({ repo: ws[0].path, root });
      void app.conn.request<SaveView>("worktree.save_preview", { repo: ws[0].path, path: root }).then(setView, () => setView(null));
    }, () => undefined);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [s.cwd]);
  const tail = wt?.root.split("/").filter(Boolean).pop() ?? "";
  const n = view?.changes.length ?? 0;
  const toPush = view !== null && (n > 0 || view.ahead !== 0);
  const pushable = view !== null && (view.refused ?? "") === "";
  const noMessage = n > 0 && message.trim() === "";
  // Another session that writes works there too: nothing is removed, and this one is not even stopped.
  const sharing = wt === null ? [] : app.sessions.filter((x) => x.id !== s.id && x.state === "running" && (x.skill_id ?? "") === "" && inCheckout(wt.root, x.cwd));
  const canSave = pushable && !noMessage && sharing.length === 0;
  // The session stops first, so nothing writes to the worktree while it is saved or removed; a
  // failure after that leaves the worktree as it was, and the sheet open to try again or keep it.
  const stop = async (): Promise<boolean> => {
    if (stopped) return true;
    const ok = (await app.call("session.close", { session_id: s.id })) !== undefined;
    setStopped(ok);
    return ok;
  };
  const act = async (label: string, run: () => Promise<unknown>, done: string): Promise<void> => {
    setBusy(label);
    setFailed("");
    try {
      if (!(await stop())) return;
      await run();
      toast.success(done);
      if (open.current) close();
    } catch (e) {
      // Said in the sheet, short, with git's reason; the worktree is as it was, so the owner can retry or keep
      // it. But a request that timed out here says nothing about the host, where the save may still run.
      const why = gitReason(e);
      setFailed(/timed out/i.test(why) ? "pending" : why);
      if (!open.current) toast.error(/timed out/i.test(why) ? `${tail}: no answer yet; the save may still be running` : `${tail}: ${why}`);
      void app.conn.request<SaveView>("worktree.save_preview", { repo: wt?.repo, path: wt?.root }).then(setView, () => undefined);
    } finally {
      setBusy("");
    }
  };
  if (wt === null) {
    return (
      <Sheet
        title={`Close ${s.name}?`}
        description={
          helper !== undefined
            ? helper.owner_folder === true
              ? "Stops the member and takes it off its team. Its folder, which you picked for it, stays on disk; remove it in New session › Existing worktree."
              : "Stops the member and takes it off its team. Its worktree is removed when nothing would be lost, otherwise it stays on disk."
            : "Stops the agent and removes the session from the map. Its transcript stays, so you can add it back later."
        }
        onClose={close}
        footer={
          <>
            <Button variant="ghost" onClick={close}>
              Cancel
            </Button>
            <Button
              variant="danger"
              onClick={async () => {
                if ((await app.call("session.close", { session_id: s.id })) !== undefined) close();
              }}
            >
              Close session
            </Button>
          </>
        }
      >
        <p className="text-label text-muted-foreground">
          {harnessLabel(s.harness)} · {s.cwd}
        </p>
      </Sheet>
    );
  }
  return (
    <Sheet
      title={`Close ${s.name}?`}
      description={<span className="font-mono [overflow-wrap:anywhere]">{wt.root}</span>}
      onClose={close}
      wide
      footer={
        <>
          <Button variant="ghost" onClick={close}>
            Cancel
          </Button>
          {/* Its own key: the plain form shown while repo.worktrees loads has a Button in this place, and a
              reused one never takes autoFocus. A key on the Sheet would rebuild the whole dialog instead,
              which a screen reader announces twice. */}
          <Button key="keep" variant="default" autoFocus disabled={busy !== ""} onClick={() => void act("keep", async () => undefined, `${s.name} closed; worktree ${tail} kept`)}>
            {stopped ? "Keep worktree" : "Close, keep worktree"}
          </Button>
          <ConfirmButton
            idle="Remove without saving"
            idleLabel={`Close ${s.name} and remove worktree ${tail} without saving…`}
            armed="Discard and remove"
            disabled={busy !== "" || view === null || sharing.length > 0}
            idleClassName="inline-flex h-8 items-center rounded-md border border-danger/30 px-3 font-medium text-danger hover:bg-danger/10 disabled:opacity-50"
            onConfirm={() => act("discard", () => app.conn.request("worktree.remove", { repo: wt.repo, path: wt.root, force: true }), `${s.name} closed; worktree ${tail} removed`)}
          />
          {pushable ? (
          <Button
            disabled={busy !== "" || !canSave}
            onClick={() =>
              void act(
                "save",
                () => (toPush ? app.conn.request("worktree.save", { repo: wt.repo, path: wt.root, message: message.trim() }) : app.conn.request("worktree.remove", { repo: wt.repo, path: wt.root, ignored: true })), // the sheet says ignored files go with the folder
                toPush ? `Pushed ${view?.branch} to ${view?.target}; worktree ${tail} removed` : `${s.name} closed; worktree ${tail} removed`,
              )
            }
          >
            {busy === "save" ? "Saving…" : !toPush ? "Remove worktree" : n > 0 ? "Commit, push and remove" : "Push and remove"}
          </Button>
          ) : null}
        </>
      }
    >
      <div className="grid grid-cols-1 gap-3 text-label">
        <p className="text-muted-foreground">
          {stopped ? "The session is closed. " : "Stops the agent and removes the session from the map; its transcript stays. "}
          Its worktree <span className="font-medium text-foreground">{tail}</span>
          {view !== null && view.branch !== "" ? (
            <>
              {" "}
              on <span className="font-mono">{view.branch}</span>
            </>
          ) : null}
          : keep it, save its work to the branch's remote and remove it, or remove it without saving. The branch stays either way.
        </p>
        {view === null ? <p className="text-faint">Reading the worktree…</p> : null}
        {sharing.length > 0 ? (
          <p className="rounded-md bg-muted p-2 text-foreground">
            {sharing.map((x) => x.name).join(", ")} {sharing.length === 1 ? "works" : "work"} in this worktree too, so it can only be kept. Close {sharing.length === 1 ? "that session" : "those sessions"} first to save or remove it.
          </p>
        ) : null}
        {view !== null ? (
          // Where it would push, before the file list, so the owner reads it before anything else.
          <p className="text-muted-foreground">
            {!pushable
              ? `It cannot be pushed: ${view.refused}. Keep it, or remove it without saving.`
              : toPush
                ? <>Pushes <span className="font-mono text-foreground">{view.branch}</span> to <span className="font-mono text-foreground">{view.target}</span>{view.exists === true ? "" : " (a new branch there)"}
                    {(view.push_url ?? "") !== "" ? <>, at <span className="font-mono text-foreground [overflow-wrap:anywhere]">{view.push_url}</span></> : null}. If the remote refuses the push, nothing changes; if it gives no answer in time, the commit and the worktree are kept.</>
                : <><span className="font-mono">{view.branch}</span> is already on <span className="font-mono">{view.target}</span>.</>}{" "}
            Ignored files (such as .env or build output) are never committed, and go with the folder when it is removed.
          </p>
        ) : null}
        {failed === "pending" ? (
          <p role="alert" className="rounded-md bg-muted p-2 text-foreground">
            No answer yet: the save may still be running, and only one runs at a time. Once its push has started, its commit is kept whatever happens; check the worktree again in a minute.
          </p>
        ) : failed !== "" ? (
          <p role="alert" className="rounded-md border border-danger/30 bg-danger/10 p-2 text-foreground [overflow-wrap:anywhere]">
            {/* The host's own words: it says whether anything changed. */}
            {failed}
          </p>
        ) : null}
        {view !== null && n === 0 ? <p className="text-muted-foreground">No uncommitted changes.</p> : null}
        {view !== null && n > 0 ? (
          <>
            <p className="text-muted-foreground">
              {n === 1 ? "This file is" : `These ${n.toLocaleString()} files are`} changed or untracked: {pushable ? `Commit, push and remove commits ${n === 1 ? "it" : "them"}; ` : ""}Remove without saving deletes {n === 1 ? "it" : "them"} for good.
            </p>
            <ul className="grid max-h-48 grid-cols-1 gap-1 overflow-y-auto rounded-md border border-border p-2 font-mono text-caption [overflow-wrap:anywhere]" aria-label="Changed and untracked files">
              {view.changes.slice(0, LISTED_MAX).map((f) => (
                <li key={f}>{f}</li>
              ))}
              {n > LISTED_MAX ? <li className="font-sans text-muted-foreground">and {(n - LISTED_MAX).toLocaleString()} more</li> : null}
            </ul>
            {pushable ? (
              <Label hint={noMessage ? "Write a commit message to commit and push." : undefined}>
                Commit message
                <Textarea value={message} onChange={(e) => setMessage(e.target.value)} aria-invalid={noMessage} rows={3} />
              </Label>
            ) : null}
          </>
        ) : null}
      </div>
    </Sheet>
  );
}

interface Previous {
  harness: string;
  id: string;
  transcript: string;
  cwd: string;
  title: string;
  modified: string;
  live: boolean;
}

/** Resume past Claude / OMP conversations as sessions (v1's Add Previous and Resume Previous). */
export function PreviousSheet({ parentId }: { parentId?: string }): ReactElement {
  const app = useApp();
  const close = (): void => app.showDialog(null);
  const parent = app.sessions.find((s) => s.id === parentId);
  const [list, setList] = useState<Previous[] | null>(null);
  const [picked, setPicked] = useState<Set<string>>(new Set());
  const [filter, setFilter] = useState("");
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    void app.call<Previous[] | null>("session.previous", { limit: 120 }).then((r) => setList(r ?? []));
  }, []);
  const shown = (list ?? []).filter((p) => filter === "" || `${p.title} ${p.cwd}`.toLowerCase().includes(filter.toLowerCase()));
  const resume = async (): Promise<void> => {
    setBusy(true);
    for (const p of shown.filter((x) => picked.has(x.id))) {
      await app.call("session.adopt", { harness: p.harness, id: p.id, transcript: p.transcript, cwd: p.cwd, parent_id: parentId });
    }
    setBusy(false);
    close();
  };
  return (
    <Sheet
      title={parent !== undefined ? `Add a previous session under ${parent.name}` : "Resume previous sessions"}
      description="Past Claude Code and OMP conversations, newest first. Each comes back as a session with its history."
      onClose={close}
      wide
      footer={
        <>
          <Button variant="ghost" onClick={close}>
            Cancel
          </Button>
          <Button variant="default" disabled={busy || picked.size === 0} onClick={() => void resume()}>
            {busy ? "Resuming…" : `Resume ${picked.size || ""}`}
          </Button>
        </>
      }
    >
      <Input value={filter} onChange={(e) => setFilter(e.target.value)} placeholder="Filter by prompt or folder" className="mb-3" autoFocus />
      {list === null ? <p className="text-label text-faint">Looking for transcripts…</p> : null}
      {list !== null && shown.length === 0 ? <p className="text-label text-muted-foreground">No resumable conversations found.</p> : null}
      <div className="grid grid-cols-1 gap-1">
        {shown.map((p) => (
          <label key={p.id} className="flex items-start gap-3 rounded-md p-2 hover:bg-hover">
            <input
              type="checkbox"
              className="mt-1"
              disabled={p.live}
              checked={picked.has(p.id)}
              onChange={(e) => {
                const n = new Set(picked);
                if (e.target.checked) n.add(p.id);
                else n.delete(p.id);
                setPicked(n);
              }}
            />
            <span className="min-w-0 flex-1">
              <span className="block truncate text-label">{p.title || "(no prompt yet)"}</span>
              <span className="block truncate font-mono text-micro text-faint">
                {p.cwd} · {ago(p.modified)}
              </span>
            </span>
            <Badge tone={p.harness === "claude" ? "primary" : "info"}>{harnessLabel(p.harness)}</Badge>
            {p.live ? <Badge tone="success">running</Badge> : null}
          </label>
        ))}
      </div>
    </Sheet>
  );
}
