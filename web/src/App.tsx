import { Compass, ExternalLink, MessagesSquare, Moon, PanelBottom, PanelLeft, Square, Sun, Unplug } from "lucide-react";
import { Tooltip } from "radix-ui";
import { Group, Panel, useDefaultLayout, usePanelRef } from "react-resizable-panels";
import { useCallback, useEffect, useMemo, useRef, useState, type ReactElement, type ReactNode } from "react";
import { Toaster, toast } from "sonner";

import { Ctx, harnessLabel, HOOKS_LONG, hooksAction, isAgent, useApp, usePersisted, type AppCtx, type EditorTab, type Nav, type SpotCheck } from "./app/ctx";
import { desktop, onSSHHost } from "./app/desktop";
import { useHostIsMac } from "./app/hostOS";
import { selectionWait } from "./app/selection";
import { AttachSession, type AttachState } from "./client/attach";
import { Connection, type ConnectionInfo } from "./client/connection";
import { TerminalPane, pruneTerminals } from "./components/TerminalPane";
import { instanceOf } from "./components/termCache";
import { Button } from "./components/ui/button";
import { RoleTag, Tip } from "./components/ui/controls";
import { roleOf } from "./views/Formation";
import { cn } from "./lib/utils";
import { T } from "./protocol/control";
import { EMPTY_DOMAIN } from "./protocol/domain";
import { SessionsStore, type SessionsView } from "./state/sessions";
import { ApprovalsBell } from "./views/Approvals";
import { type TriageStatus, triagePrompt, watchTriage } from "./views/triage";
import { Welcome } from "./views/GettingStarted";
import { NewSessionDialog } from "./views/NewSession";
import { UpdatePill } from "./views/Update";
import { Settings } from "./views/Settings";
import { Sidebar } from "./views/Sidebar";
import { SkillLibrary } from "./views/SkillLibrary";
import { isUnread, markViewed, type Viewed } from "./views/lanes";
import { type OpenGate, waitingOnOwner } from "./views/inbox";
import { Handle } from "./views/Page";
import { Workbench, usePanelRefs } from "./views/Workspace";
import { Login } from "./views/Login";
import { readToken, saveToken } from "./client/token";


// Channels are per session and per connection; the worker echoes the one we pick.
const channelBySession = new Map<string, number>();
let nextChannel = 1;
function channelFor(sessionId: string): number {
  const existing = channelBySession.get(sessionId);
  if (existing !== undefined) return existing;
  const channel = nextChannel++;
  channelBySession.set(sessionId, channel);
  return channel;
}

const NAV_TITLE: Record<Nav, string> = { workspace: "Workspace", skills: "Helpers", settings: "Settings" };

export function App(): ReactElement {
  // In the desktop app the page is loaded from the app bundle, so the host's address and token
  // come from the main process; in a browser the host served the page and printed the token.
  const [connection] = useState(() => new Connection({ token: desktop === undefined ? readToken() : "", baseURL: desktop === undefined ? "" : "http://127.0.0.1:1" }));
  const storeRef = useRef(new SessionsStore());
  const attachRef = useRef<AttachSession | null>(null);

  const [info, setInfo] = useState<ConnectionInfo>(() => connection.status);
  // Each refusal the host gives the browser's sign-in, so the page says a try failed (and says it again).
  const [refusals, setRefusals] = useState(0);
  useEffect(() => {
    if (info.status === "unauthorized") setRefusals((n) => n + 1);
    // A pasted token is kept for this tab only once the host took it.
    if (info.status === "connected" && desktop === undefined) saveToken(connection.token);
  }, [info, connection]);
  const [view, setView] = useState<SessionsView>(() => ({ rev: 0, epoch: "", sessions: [], domain: EMPTY_DOMAIN }));
  const [selected, setSelected] = useState<string | null>(null);
  const [, setAttachState] = useState<AttachState | null>(null);
  const [nav, setNav] = useState<Nav>("workspace");
  const [dialog, setDialogState] = useState<ReactNode>(null);
  // A closed sheet hands keyboard focus back to what opened it; a sheet opened from a menu item goes back
  // to what had focus before the menu (the item is gone once the menu closes).
  const opener = useRef<HTMLElement | null>(null);
  const restoring = useRef<HTMLElement | null>(null); // focus going back on the next frame
  const beforeMenu = useRef<HTMLElement | null>(null);
  useEffect(() => {
    const on = (e: FocusEvent): void => {
      if (e.target instanceof HTMLElement && e.target.closest('[role="menu"]') === null) beforeMenu.current = e.target;
    };
    document.addEventListener("focusin", on);
    return () => document.removeEventListener("focusin", on);
  }, []);
  const setDialog = useCallback((d: ReactNode): void => {
    if (d !== null) {
      if (opener.current === null && restoring.current !== null) {
        // A sheet that replaces one closed in the same tick keeps its opener, not a control inside it.
        opener.current = restoring.current;
        restoring.current = null;
      }
      const a = document.activeElement;
      const from = a instanceof HTMLElement && a.closest('[role="menu"]') !== null ? beforeMenu.current : a;
      if (opener.current === null && from instanceof HTMLElement && from !== document.body) opener.current = from;
    } else {
      const el = opener.current;
      opener.current = null;
      restoring.current = el;
      if (el !== null)
        requestAnimationFrame(() => {
          if (restoring.current !== el) return; // a new sheet took it over
          restoring.current = null;
          if (el.isConnected) el.focus();
        });
    }
    setDialogState(d);
  }, []);
  const [tabs, setTabs] = useState<EditorTab[]>([]);
  const [activeTab, setActiveTab] = useState("map");
  const [theme, setTheme] = usePersisted<"dark" | "light">("theme", window.matchMedia?.("(prefers-color-scheme: light)").matches === true ? "light" : "dark");
  const sidebarRef = usePanelRef();
  const shell = useDefaultLayout({ id: "pengupool.layout.shell", storage: localStorage });
  const panels = usePanelRefs();
  const [compassOpen, setCompassOpen] = usePersisted("compass.open", false);
  const [messagesOpen, setMessagesOpen] = usePersisted("messages.open", true);
  const [welcomeShow, setWelcomeShow] = usePersisted("welcome.show", false);
  const [welcomeOpen, setWelcomeOpen] = useState(false); // opened explicitly, over the Workspace; not kept
  const sessionCount = useRef(0);
  const [, setSettingsSection] = usePersisted("settings.section", "general");

  useEffect(() => {
    document.documentElement.classList.toggle("dark", theme === "dark");
  }, [theme]);

  // Connect: ask the desktop main process for the host (it starts one when needed).
  useEffect(() => {
    let alive = true;
    if (desktop === undefined) {
      void connection.start();
      return;
    }
    // Each reconnect asks the main process again (an SSH host's forward is checked anew), never
    // retrying the old address blindly.
    connection.refresh = () => desktop!.connection();
    void desktop.connection().then((c) => {
      if (!alive) return;
      if (c !== null) connection.retarget(c.url, c.token);
      else void connection.start(); // not reachable now: the reconnect loop asks again (refresh)
    });
    return () => {
      alive = false;
    };
  }, [connection]);

  // A restarted host mints a new token: fetch it and reconnect.
  useEffect(() => {
    if (info.status !== "unauthorized" || desktop === undefined) return;
    void desktop.connection().then((c) => c !== null && connection.retarget(c.url, c.token));
  }, [info.status, connection]);

  useEffect(() => {
    const store = storeRef.current;
    const offStatus = connection.onStatus(setInfo);
    const offControl = connection.onControl((m) => {
      if (m.type === T.StateSnapshot || m.type === T.StateDelta) store.apply(m);
    });
    const offSessions = store.subscribe(setView);
    const offEpoch = store.onEpochChange(() => attachRef.current?.epochChanged());
    return () => {
      offStatus();
      offControl();
      offSessions();
      offEpoch();
    };
  }, [connection]);

  useEffect(() => {
    if (info.status !== "connected") return;
    const store = storeRef.current;
    connection.send({
      type: T.StateSubscribe,
      since_rev: store.currentRev === 0 ? undefined : store.currentRev,
      epoch: store.currentEpoch === "" ? undefined : store.currentEpoch,
    });
  }, [connection, info.status, info.connectionID]);

  // A closed or removed session's kept terminal goes with it.
  useEffect(() => {
    pruneTerminals(new Set(view.sessions.map((s) => s.id)));
  }, [view.sessions]);

  // A session just selected may not be in the list yet (its state delta can come after the launch
  // answer): wait up to SELECT_WAIT_MS for it before falling back.
  const justSelected = useRef<{ id: string; at: number } | null>(null);
  const [waitOver, setWaitOver] = useState(0); // re-runs the fallback when the wait runs out
  useEffect(() => {
    if (selected !== null && view.sessions.some((s) => s.id === selected)) {
      if (justSelected.current?.id === selected) justSelected.current = null; // seen: no more waiting for it
      return;
    }
    const wait = selectionWait(justSelected.current, selected, Date.now());
    if (wait > 0) {
      const t = window.setTimeout(() => setWaitOver((n) => n + 1), wait);
      return () => window.clearTimeout(t);
    }
    const first = view.sessions.find((s) => s.state === "running") ?? view.sessions[0];
    setSelected(first?.id ?? null);
  }, [view, selected, waitOver]);

  useEffect(() => {
    const timer = window.setInterval(() => attachRef.current?.flushAck(), 200);
    return () => window.clearInterval(timer);
  }, []);

  // The gates waiting on the owner, read again on any change that can settle one (a session's status or
  // question, an approval, a message) and after every action the owner takes here (gatesTick).
  const [gates, setGates] = useState<OpenGate[]>([]);
  const [gatesTick, setGatesTick] = useState(0);
  const settleKey = [
    view.sessions.map((s) => s.id + s.status + (s.question ?? "") + (s.waiting ?? "")).join(),
    view.domain.approvals.map((a) => a.id + a.state).join(),
    view.domain.messages.length,
  ].join("|");
  useEffect(() => {
    if (info.status === "connected") void connection.request<OpenGate[]>("gates.open", {}).then((r) => setGates(r ?? []), () => setGates([]));
  }, [connection, info.status, settleKey, gatesTick]);

  // The triage model PenguPool needs: read on connecting, every 30 s (its check may fail after the first
  // read, or it may die mid-day) and whenever something settles (settleKey) or the page changes (back from Settings).
  const [triage, setTriage] = useState<TriageStatus | null>(null);
  useEffect(() => {
    if (info.status !== "connected") return;
    return watchTriage(() => connection.request<TriageStatus>("triage.status", {}), setTriage);
  }, [connection, info.status, settleKey, nav]);

  // The go-aheads to check: read every 30 s, and after each action (gatesTick) so a verdict clears at once.
  const [spots, setSpots] = useState<SpotCheck[]>([]);
  useEffect(() => {
    if (info.status !== "connected") return;
    const load = (): void => void connection.request<SpotCheck[]>("compass.spot_checks", {}).then((r) => setSpots(r ?? []), () => setSpots([]));
    load();
    const t = window.setInterval(load, 30_000);
    return () => window.clearInterval(t);
  }, [connection, info.status, gatesTick]);

  // One list of what waits on the owner: the dock badge counts it, a native notification announces each
  // new item, and one that leaves the list (answered anywhere, or dismissed) has its notification withdrawn.
  // Dismissals live in memory only: a restart shows everything again.
  const [dismissed, setDismissed] = useState<ReadonlySet<string>>(new Set());
  const dismiss = useCallback((key: string) => setDismissed((d) => new Set(d).add(key)), []);
  const notified = useRef(new Set<string>());
  useEffect(() => {
    const { items } = waitingOnOwner(view.domain.approvals, view.sessions, view.domain.messages, gates, spots, dismissed);
    desktop?.setBadge(items.length);
    const now = new Set(items.map((i) => i.key));
    for (const i of items) if (!notified.current.has(i.key)) desktop?.notify(i.title, i.body, i.key);
    const gone = [...notified.current].filter((k) => !now.has(k));
    if (gone.length > 0) desktop?.unnotify?.(gone);
    notified.current = now;
  }, [view.domain.approvals, view.domain.messages, view.sessions, gates, spots, dismissed]);

  // Unread dots: output since the owner last viewed a session (the selected one is always read).
  const [viewed, setViewed] = usePersisted<Viewed>("viewed", {});
  useEffect(() => setViewed(markViewed(viewed, view.sessions, selected, new Date().toISOString())), [view.sessions, selected]);
  const unread = useMemo(() => new Set(view.sessions.filter((s) => isUnread(s, viewed)).map((s) => s.id)), [view.sessions, viewed]);

  const call = useCallback(
    async <R,>(type: string, params?: unknown): Promise<R | undefined> => {
      try {
        return await connection.request<R>(type, params ?? {});
      } catch (e) {
        // Offline is already on the header's connection pill; a read made before the socket opens is no error.
        const code = (e as { code?: string }).code;
        const msg = (e as Error).message;
        // The host's words, without the protocol's code word in front ("invalid_argument: …").
        if (code !== "unavailable") toast.error(code !== undefined && msg.startsWith(`${code}: `) ? msg.slice(code.length + 2) : msg);
        return undefined;
      } finally {
        setGatesTick((n) => n + 1); // an action may have settled a gate: read them again
      }
    },
    [connection],
  );

  const select = useCallback((id: string | null) => {
    justSelected.current = id === null ? null : { id, at: Date.now() };
    setSelected(id);
    setNav("workspace");
    if (panels.terminal.current?.isCollapsed()) panels.terminal.current.expand();
    window.setTimeout(() => document.querySelector<HTMLTextAreaElement>(".xterm-helper-textarea")?.focus(), 60);
  }, [panels]);

  const openTab = useCallback((t: EditorTab) => {
    setTabs((xs) => (xs.some((x) => x.key === t.key) ? xs : [...xs, t]));
    setActiveTab(t.key);
    setNav("workspace");
  }, []);

  const toggle = (ref: { current: { isCollapsed(): boolean; collapse(): void; expand(): void } | null }): void => {
    const p = ref.current;
    if (p === null) return;
    if (p.isCollapsed()) p.expand();
    else p.collapse();
  };

  // Keyboard: ⌘N new session, ⌘1–3 pages, ⌘B sidebar, ⌘J terminal, ⌘\ Agent messages.
  useEffect(() => {
    const onKey = (e: KeyboardEvent): void => {
      if (!(e.metaKey || e.ctrlKey) || e.altKey) return;
      const k = e.key.toLowerCase();
      const pages: Nav[] = ["workspace", "skills", "settings"];
      if (k === "n" && !e.shiftKey) {
        e.preventDefault();
        setDialog(<NewSessionDialog onClose={() => setDialog(null)} />);
      } else if (["1", "2", "3"].includes(k)) {
        e.preventDefault();
        setNav(pages[Number(k) - 1]);
      } else if (k === "b") {
        e.preventDefault();
        toggle(sidebarRef);
      } else if (k === "j") {
        e.preventDefault();
        toggle(panels.terminal);
      } else if (k === "\\") {
        e.preventDefault();
        setMessagesOpen(!messagesOpen);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [sidebarRef, panels, messagesOpen, setMessagesOpen]);

  // A session started from anywhere (Start in a folder, ⌘N) closes a Welcome opened over the Workspace.
  useEffect(() => {
    if (view.sessions.length > sessionCount.current) setWelcomeOpen(false);
    sessionCount.current = view.sessions.length;
  }, [view.sessions.length]);

  const ctx: AppCtx = useMemo(
    () => ({
      conn: connection,
      connected: info.status === "connected",
      sessions: view.sessions,
      allSessions: view.sessions,
      domain: view.domain,
      selected,
      unread,
      gates,
      spots,
      dismissed,
      dismiss,
      select,
      nav,
      setNav,
      call,
      openTab,
      showDialog: setDialog,
      welcome: {
        show: welcomeShow,
        setShow: setWelcomeShow,
        open: () => {
          setWelcomeOpen(true);
          setNav("workspace");
        },
      },
    }),
    [connection, info.status, view, selected, unread, gates, spots, dismissed, dismiss, select, nav, call, openTab, welcomeShow],
  );

  const onAttach = useCallback((attach: AttachSession | null) => {
    attachRef.current = attach;
    setAttachState(attach === null ? null : "detached");
  }, []);
  const onStateChange = useCallback((state: AttachState) => setAttachState(state), []);
  const onNotice = useCallback((next: { code: string; message: string } | null) => {
    if (next !== null) toast.error(next.message, { description: next.code });
  }, []);

  const selectedView = view.sessions.find((s) => s.id === selected);

  const terminal =
    selectedView === undefined ? (
      <div className="flex h-full flex-col items-center justify-center gap-3 bg-terminal text-label text-[#9aa1ae]">
        <p>No session selected.</p>
        <Button variant="default" onClick={() => setDialog(<NewSessionDialog onClose={() => setDialog(null)} />)}>
          New session
        </Button>
      </div>
    ) : selectedView.state !== "running" ? (
      <div className="flex h-full flex-col items-center justify-center gap-3 bg-terminal text-label text-[#c9d1d9]">
        <p>
          <strong>{selectedView.name}</strong> has {selectedView.state === "exited" ? "exited" : "stopped"}
          {selectedView.exit_code !== undefined ? ` (exit ${selectedView.exit_code})` : ""}.
        </p>
        <div className="flex gap-2">
          {isAgent(selectedView) ? (
            <Button variant="default" onClick={() => {
                const name = selectedView.name;
                void call<{ fresh?: boolean }>("session.resume", { session_id: selectedView.id }).then((r) => {
                  if (r?.fresh === true) toast(`${name} had no saved conversation, so it started fresh in the same place.`);
                });
              }}>
              Resume conversation
            </Button>
          ) : null}
          <Button onClick={() => void call("session.forget", { session_id: selectedView.id })}>Remove from list</Button>
        </div>
      </div>
    ) : (
      <TerminalPane
        key={selectedView.id}
        sessionId={selectedView.id}
        harness={selectedView.harness}
        instance={instanceOf(storeRef.current.currentEpoch, selectedView)}
        channel={channelFor(selectedView.id)}
        connection={connection}
        clientKind={connection.clientKind}
        connected={info.status === "connected"}
        sessionName={selectedView.name}
        onAttach={onAttach}
        onState={onStateChange}
        onNotice={onNotice}
        header={<TerminalHeader />}
      />
    );

  // A browser with no token, or one the host refused (a restarted host issues a new one), signs in
  // here; the desktop app gets its own token from the host it started.
  if (desktop === undefined && info.status === "unauthorized")
    return (
      <Login
        stale={connection.token !== ""}
        refusals={refusals}
        onSignIn={(token) => connection.retarget("", token)}
      />
    );

  return (
    <Ctx.Provider value={ctx}>
      <Tooltip.Provider>
        <Group orientation="horizontal" className="h-screen" defaultLayout={shell.defaultLayout} onLayoutChanged={shell.onLayoutChanged}>
          <Panel id="sidebar" panelRef={sidebarRef} collapsible defaultSize={260} minSize={200} maxSize={420}>
            <Sidebar />
          </Panel>
          <Handle dir="x" />
          <Panel id="main" minSize={480}>
            <div className="flex h-full min-w-0 flex-col">
              <header className="drag flex h-11 shrink-0 items-center gap-2 border-b border-border px-3">
                <Tip label="Toggle sidebar (⌘B)">
                  <Button size="icon" variant="ghost" onClick={() => toggle(sidebarRef)} aria-label="Toggle sidebar">
                    <PanelLeft />
                  </Button>
                </Tip>
                <span className="text-label font-semibold">{NAV_TITLE[nav]}</span>
                {nav === "workspace" && selectedView !== undefined ? (
                  <span className="truncate text-label text-muted-foreground">
                    › {selectedView.name} <SessionRole id={selectedView.id} /> <span className="text-faint">· {harnessLabel(selectedView.harness, selectedView.via)}</span>
                  </span>
                ) : null}
                {nav === "workspace" && selectedView?.hooks_missing === true ? (
                  <Tip label={hooksAction(selectedView.harness, selectedView.via)}>
                    <span tabIndex={0} aria-label={`${HOOKS_LONG} ${hooksAction(selectedView.harness, selectedView.via)}`} className="inline-flex shrink-0 items-center gap-1 text-label text-foreground">
                      <Unplug className="size-3.5" aria-hidden />
                      No hooks
                    </span>
                  </Tip>
                ) : null}
                <span className="flex-1" />
                <ConnectionPill info={info} />
                {nav === "workspace" ? (
                  <>
                    <Tip label="Agent messages (⌘\)">
                      <Button size="icon" variant={messagesOpen ? "secondary" : "ghost"} onClick={() => setMessagesOpen(!messagesOpen)} aria-label="Toggle Agent messages">
                        <MessagesSquare />
                      </Button>
                    </Tip>
                    <Tip label={view.sessions.length === 0 ? "Start a session first" : "Compass"}>
                      <Button size="icon" variant={compassOpen ? "secondary" : "ghost"} disabled={view.sessions.length === 0} onClick={() => setCompassOpen(!compassOpen)} aria-label="Toggle Compass">
                        <Compass />
                      </Button>
                    </Tip>
                    <Tip label="Terminal (⌘J)">
                      <Button size="icon" variant="ghost" onClick={() => toggle(panels.terminal)} aria-label="Toggle terminal">
                        <PanelBottom />
                      </Button>
                    </Tip>
                  </>
                ) : null}
                <UpdatePill />
                <ApprovalsBell />
                <Tip label={theme === "dark" ? "Light theme" : "Dark theme"}>
                  <Button size="icon" variant="ghost" onClick={() => setTheme(theme === "dark" ? "light" : "dark")} aria-label="Toggle theme">
                    {theme === "dark" ? <Sun /> : <Moon />}
                  </Button>
                </Tip>
              </header>
              {triagePrompt(triage) !== null ? (
                <div role="alert" className="flex items-center gap-2 border-b border-warning/30 bg-warning/15 px-3 py-1.5 text-label">
                  <span className="min-w-0 flex-1">{triagePrompt(triage)}</span>
                  <Button
                    size="sm"
                    variant="default"
                    onClick={() => {
                      setSettingsSection("models");
                      setNav("settings");
                    }}
                  >
                    Open Settings
                  </Button>
                </div>
              ) : null}
              <main className="relative min-h-0 flex-1">
                {/* The workbench stays mounted on other pages, so terminals keep their attachment. */}
                <div className={cn("absolute inset-0", nav !== "workspace" && "invisible")}>
                  {/* Nothing until the first snapshot: an owner with sessions, or with Welcome hidden, sees no flash of it. */}
                  {view.sessions.length === 0 && view.epoch === "" ? null : view.sessions.length === 0 && welcomeShow ? (
                    <Welcome />
                  ) : (
                    <Workbench
                      tabs={tabs}
                      activeTab={activeTab}
                      setActiveTab={setActiveTab}
                      closeTab={(k) => {
                        setTabs((xs) => xs.filter((x) => x.key !== k));
                        setActiveTab((cur) => (cur === k ? "map" : cur));
                      }}
                      terminal={terminal}
                      panels={panels}
                      compassOpen={compassOpen}
                      messagesOpen={messagesOpen}
                    />
                  )}
                  {welcomeOpen && !(view.sessions.length === 0 && welcomeShow) ? <Welcome onBack={() => setWelcomeOpen(false)} /> : null}
                </div>
                {nav !== "workspace" ? (
                  <div className="absolute inset-0 bg-background">{nav === "skills" ? <SkillLibrary /> : <Settings />}</div>
                ) : null}
              </main>
            </div>
          </Panel>
        </Group>
        {dialog}
        <Toaster theme={theme} position="bottom-right" richColors closeButton />
      </Tooltip.Provider>
    </Ctx.Provider>
  );
}

function ConnectionPill({ info }: { info: ConnectionInfo }): ReactElement {
  const tone = info.status === "connected" ? "bg-success" : info.status === "connecting" || info.status === "reconnecting" ? "bg-warning animate-pulse" : "bg-danger";
  const label = { connected: "Host connected", connecting: "Connecting…", reconnecting: "Reconnecting…", unauthorized: "Not authorized", incompatible: "Incompatible host", closed: "Disconnected" }[
    info.status
  ];
  return (
    <Tip label={info.detail}>
      <span className="no-drag flex items-center gap-1.5 rounded-full border border-border px-2 py-0.5 text-caption text-muted-foreground">
        <span className={cn("size-1.5 rounded-full", tone)} />
        {label}
      </span>
    </Tip>
  );
}

/** The session's role tag when it is on a team (the terminal bar passes "dark": that bar is dark in both themes). */
function SessionRole({ id, className }: { id: string; className?: string }): ReactElement | null {
  const app = useApp();
  const role = roleOf(app.domain, app.sessions, id);
  return role !== undefined ? <RoleTag role={role} className={className} /> : null;
}

function TerminalHeader(): ReactElement {
  const app = useApp();
  const hostMac = useHostIsMac();
  const s = app.sessions.find((x) => x.id === app.selected);
  const [confirm, setConfirm] = useState(false);
  if (s === undefined) return <></>;
  return (
    <div className="flex h-9 shrink-0 items-center gap-2 border-b border-white/10 px-3 text-[#c9d1d9]">
      <span className="text-label font-semibold">{s.name}</span>
      <SessionRole id={s.id} className="dark" />
      <span className="font-mono text-micro text-[#8b949e]">
        {harnessLabel(s.harness, s.via)} · {s.cols}×{s.rows}
        {s.context_pct !== undefined ? ` · ${s.context_pct}% context` : ""}
      </span>
      {s.hooks_missing === true ? (
        <span title={`${HOOKS_LONG} ${hooksAction(s.harness, s.via)}`} className="inline-flex shrink-0 items-center gap-1 text-micro text-[#c9d1d9]">
          <Unplug className="size-3" aria-hidden />
          No hooks
        </span>
      ) : null}
      {!isAgent(s) ? (
        <span className="rounded-sm bg-[#f59e0b]/20 px-1.5 text-micro text-[#fcd34d]" title="Started before sessions were bound to an agent. Stop it and start a Claude Code or OMP session instead.">
          Not an agent session
        </span>
      ) : null}
      <span className="flex-1" />
      {onSSHHost || !hostMac ? null : (
        <Tip label="Open in your terminal app">
          <button type="button" className="flex h-6 items-center gap-1 rounded-md px-2 text-caption hover:bg-white/10" onClick={() => void app.call("session.open_terminal", { session_id: s.id })}>
            <ExternalLink className="size-3.5" /> Open in Terminal
          </button>
        </Tip>
      )}
      {confirm ? (
        <>
          <button
            type="button"
            className="h-6 rounded-md bg-[#f87171]/20 px-2 text-caption text-[#fca5a5] hover:bg-[#f87171]/30"
            onClick={() => {
              setConfirm(false);
              app.conn.send({ type: T.SessionKill, session_id: s.id });
            }}
          >
            Stop {s.name}
          </button>
          <button type="button" className="h-6 rounded-md px-2 text-caption hover:bg-white/10" onClick={() => setConfirm(false)}>
            Keep
          </button>
        </>
      ) : (
        <button type="button" className="flex h-6 items-center gap-1 rounded-md px-2 text-caption hover:bg-white/10" onClick={() => setConfirm(true)}>
          <Square className="size-3" /> Stop
        </button>
      )}
    </div>
  );
}
