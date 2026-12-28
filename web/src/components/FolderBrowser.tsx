import { ArrowLeft, ArrowRight, ArrowUp, ChevronRight, Eye, EyeOff, Folder, FolderPlus, GitBranch, HardDrive, Home, Pencil, Search } from "lucide-react";
import { useEffect, useId, useRef, useState, type KeyboardEvent, type ReactElement } from "react";

import { useApp, usePersisted } from "../app/ctx";
import { baseName, breadcrumbs, errorText, joinPath, validFolderName } from "../lib/paths";
import { cn } from "../lib/utils";
import { Button } from "./ui/button";
import { Input } from "./ui/controls";
import { Sheet } from "./ui/dialog";

interface Dirs {
  path: string;
  parent?: string;
  home: string;
  dirs: { name: string; git?: boolean }[];
  truncated?: boolean;
  warning?: string;
}

export interface RecentProject {
  path: string;
  name: string;
  busy: string;
}

/** Records a folder only after the action that used it succeeded. */
export function rememberPath(path: string): void {
  const p = path.trim();
  if (p === "") return;
  try {
    const raw = localStorage.getItem("pengupool.paths.recent");
    const old: unknown = raw === null ? [] : JSON.parse(raw);
    const list = Array.isArray(old) ? old.filter((x): x is string => typeof x === "string") : [];
    localStorage.setItem("pengupool.paths.recent", JSON.stringify([p, ...list.filter((x) => x !== p)].slice(0, 20)));
  } catch {
    // Browser storage is optional.
  }
}

export function useRecentProjects(): RecentProject[] {
  const app = useApp();
  let stored: string[] = [];
  try {
    const raw: unknown = JSON.parse(localStorage.getItem("pengupool.paths.recent") ?? "[]");
    if (Array.isArray(raw)) stored = raw.filter((x): x is string => typeof x === "string");
  } catch {
    // Ignore unavailable or invalid storage.
  }
  const repos = app.domain.repos;
  const registered = new Set(repos.map((r) => r.path));
  // PenguPool's own worktrees belong to their repository; the worktree modes list them.
  const internal = (p: string): boolean => p.includes("/worktrees/sessions/");
  const order = [...stored, ...[...repos].reverse().map((r) => r.path)];
  const seen = new Set<string>();
  const out: RecentProject[] = [];
  for (const path of order) {
    if (seen.has(path) || !registered.has(path) || internal(path)) continue;
    seen.add(path);
    const repo = repos.find((r) => r.path === path);
    const busy = app.sessions.find((s) => s.state === "running" && s.cwd === path)?.name ?? "";
    out.push({ path, name: repo?.name || baseName(path), busy });
  }
  return out;
}

// A folder browser over the host's fs.dirs: it works wherever the host runs (this machine, an SSH host)
// and in a browser, where the desktop app's native picker does not reach.
export function FolderBrowser({ start, onPick, onCancel, parent = false }: { start: string; onPick: (path: string) => void; onCancel: () => void; parent?: boolean }): ReactElement {
  const app = useApp();
  const recent = useRecentProjects();
  const [history, setHistory] = useState<{ items: string[]; index: number }>({ items: [start.trim() === "" ? "~" : start.trim()], index: 0 });
  const [d, setD] = useState<Dirs | null>(null);
  const [err, setErr] = useState("");
  const [loading, setLoading] = useState(true);
  const [selected, setSelected] = useState<string | null>(null);
  const [hidden, setHidden] = usePersisted("folders.hidden", false);
  const [query, setQuery] = useState("");
  const [editing, setEditing] = useState<string | null>(null);
  const [creating, setCreating] = useState<string | null>(null);
  const [createErr, setCreateErr] = useState("");
  const [making, setMaking] = useState(false);
  const [reload, setReload] = useState(0);
  const listRef = useRef<HTMLDivElement>(null);
  const searchRef = useRef<HTMLInputElement>(null);
  const typed = useRef({ text: "", at: 0 });
  const id = useId();
  const at = history.items[history.index] ?? "~";
  const legacy = useRef(false);
  const skip = useRef<string | null>(null);

  useEffect(() => {
    if (skip.current === `${history.index}:${at}`) {
      skip.current = null;
      setLoading(false);
      return;
    }
    let live = true;
    setLoading(true);
    const load = async (): Promise<void> => {
      try {
        let r: Dirs;
        const params = { path: at, hidden, query: query.trim(), fallback: true };
        if (legacy.current) {
          r = await app.conn.request<Dirs>("fs.dirs", { path: at });
        } else {
          try {
            r = await app.conn.request<Dirs>("fs.dirs", params);
          } catch (e) {
            if (!/unknown field/.test(errorText(e))) throw e;
            legacy.current = true;
            r = await app.conn.request<Dirs>("fs.dirs", { path: at });
          }
        }
        if (!live) return;
        setD(r);
        setErr(r.warning ?? "");
        // History keeps the folder actually shown, so Back and searching use it.
        if (r.path !== at) {
          skip.current = `${history.index}:${r.path}`;
          setHistory((h) => {
            if (h.items[h.index] !== at) return h;
            const items = [...h.items];
            items[h.index] = r.path;
            return { ...h, items };
          });
        }
      } catch (e) {
        if (!live) return;
        setD(null);
        setErr(errorText(e));
      } finally {
        if (live) setLoading(false);
      }
    };
    const t = setTimeout(() => void load(), query === "" ? 0 : 150);
    return () => {
      live = false;
      clearTimeout(t);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [at, history.index, hidden, query, reload]);

  const crumbsRef = useRef<HTMLElement>(null);
  const shownPath = d?.path;
  useEffect(() => {
    if (crumbsRef.current !== null) crumbsRef.current.scrollLeft = crumbsRef.current.scrollWidth;
    if (shownPath !== undefined) {
      const active = document.activeElement;
      if (active === document.body || active === null) listRef.current?.focus();
    }
  }, [shownPath]);

  const reset = (): void => {
    setSelected(null);
    setQuery("");
    setEditing(null);
    setCreating(null);
    setCreateErr("");
  };

  const go = (path: string): void => {
    reset();
    listRef.current?.focus();
    setHistory((h) => {
      if (h.items[h.index] === path) return h;
      return { items: [...h.items.slice(0, h.index + 1), path], index: h.index + 1 };
    });
    if (history.items[history.index] === path) setReload((n) => n + 1);
  };
  const back = (): void => {
    if (history.index === 0) return;
    reset();
    setHistory((h) => ({ ...h, index: Math.max(0, h.index - 1) }));
  };
  const forward = (): void => {
    if (history.index >= history.items.length - 1) return;
    reset();
    setHistory((h) => ({ ...h, index: Math.min(h.items.length - 1, h.index + 1) }));
  };
  const up = (): void => {
    if (d?.parent !== undefined) go(d.parent);
  };

  const dirs = (d?.dirs ?? []).filter((x) => query.trim() === "" || x.name.toLowerCase().includes(query.trim().toLowerCase()));
  const otherMatches =
    query.trim() === "" || d === null
      ? []
      : recent.filter((r) => (r.name.toLowerCase().includes(query.trim().toLowerCase()) || r.path.toLowerCase().includes(query.trim().toLowerCase())) && !dirs.some((x) => joinPath(d.path, x.name) === r.path));
  const chosen = selected !== null && d !== null ? joinPath(d.path, selected) : (d?.path ?? "");
  const canUse = d !== null && !loading && creating === null;

  const use = (): void => {
    if (canUse && chosen !== "") onPick(chosen);
  };

  const create = async (): Promise<void> => {
    if (d === null || creating === null || making) return;
    if (!validFolderName(creating)) {
      setCreateErr("Enter one folder name, without slashes.");
      return;
    }
    setMaking(true);
    try {
      const r = await app.conn.request<{ path: string }>("fs.mkdir", { parent: d.path, name: creating.trim() });
      go(r.path);
    } catch (e) {
      setCreateErr(errorText(e));
    } finally {
      setMaking(false);
    }
  };

  const selectIndex = (i: number): void => {
    if (dirs.length === 0) return;
    const n = Math.max(0, Math.min(dirs.length - 1, i));
    const x = dirs[n];
    if (x === undefined) return;
    setSelected(x.name);
    document.getElementById(`${id}-${n}`)?.scrollIntoView({ block: "nearest" });
  };

  const keys = (e: KeyboardEvent<HTMLDivElement>): void => {
    // The picker is portaled, but React still bubbles its events to the form that opened it.
    e.stopPropagation();
    if (e.nativeEvent.isComposing) return;
    const mod = e.metaKey || e.ctrlKey;
    const target = e.target as HTMLElement;
    const inInput = target.tagName === "INPUT";
    const handled = (): void => {
      e.preventDefault();
    };

    if (mod && e.key.toLowerCase() === "l") {
      handled();
      setEditing(d?.path ?? at);
      return;
    }
    if (mod && e.key.toLowerCase() === "f") {
      handled();
      searchRef.current?.focus();
      return;
    }
    if ((mod && e.shiftKey && (e.key === "." || e.key === ">")) || (e.ctrlKey && !e.shiftKey && e.key.toLowerCase() === "h" && !inInput)) {
      handled();
      setSelected(null);
      setHidden(!hidden);
      return;
    }
    if ((e.altKey && e.key === "ArrowLeft") || (e.metaKey && e.key === "[")) {
      handled();
      back();
      return;
    }
    if ((e.altKey && e.key === "ArrowRight") || (e.metaKey && e.key === "]")) {
      handled();
      forward();
      return;
    }
    if ((e.altKey || e.metaKey) && e.key === "ArrowUp") {
      handled();
      up();
      return;
    }
    if (mod && e.key === "Enter") {
      handled();
      use();
      return;
    }
    if (inInput) return;
    if (target !== listRef.current) return;

    const index = dirs.findIndex((x) => x.name === selected);
    switch (e.key) {
      case "ArrowDown":
        handled();
        if (e.metaKey && selected !== null && d !== null) go(joinPath(d.path, selected));
        else selectIndex(index + 1);
        return;
      case "ArrowUp":
        handled();
        selectIndex(index <= 0 ? 0 : index - 1);
        return;
      case "Home":
        handled();
        selectIndex(0);
        return;
      case "End":
        handled();
        selectIndex(dirs.length - 1);
        return;
      case "ArrowRight":
      case "Enter":
        handled();
        if (selected !== null && d !== null) go(joinPath(d.path, selected));
        else if (e.key === "Enter") use();
        return;
      case "ArrowLeft":
      case "Backspace":
        handled();
        up();
        return;
    }
    if (!mod && !e.altKey && e.key.length === 1 && e.key !== " ") {
      const now = Date.now();
      const text = (now - typed.current.at < 800 ? typed.current.text : "") + e.key.toLowerCase();
      typed.current = { text, at: now };
      const found = dirs.findIndex((x) => x.name.toLowerCase().startsWith(text));
      if (found >= 0) {
        handled();
        selectIndex(found);
      }
    }
  };

  const sideButton = "flex w-full min-w-0 items-center gap-2 rounded-md px-2 py-1.5 text-left text-label hover:bg-hover focus-visible:outline-2 focus-visible:outline-ring max-sm:w-auto max-sm:shrink-0 max-sm:max-w-44";
  const activeIndex = dirs.findIndex((x) => x.name === selected);

  return (
    <div
      onKeyDown={keys}
      onSubmit={(e) => {
        e.preventDefault();
        e.stopPropagation();
      }}
      onClick={(e) => e.stopPropagation()}
    >
      <Sheet
        wide
        title={parent ? "Choose a parent folder" : "Choose a folder"}
        description={parent ? "Choose the folder that will contain the new folder." : "Folders on the computer running PenguPool."}
        onClose={onCancel}
        onEscape={() => {
          if (creating !== null) {
            setCreating(null);
            setCreateErr("");
            return true;
          }
          if (editing !== null) {
            setEditing(null);
            return true;
          }
          if (query !== "") {
            setQuery("");
            setSelected(null);
            return true;
          }
          return false;
        }}
        footer={
          <div className="flex w-full min-w-0 flex-wrap items-center justify-end gap-2">
            <span className="min-w-0 flex-1 truncate text-left font-mono text-caption text-muted-foreground max-sm:basis-full" title={chosen}>
              {chosen !== "" ? `Selected: ${chosen}` : ""}
            </span>
            <Button onClick={onCancel}>Cancel</Button>
            <Button variant="default" disabled={!canUse} onClick={use}>
              {parent ? "Use as parent" : "Use this folder"}
            </Button>
          </div>
        }
      >
        <div className="grid gap-3" role="group" aria-label="Choose a folder">
          <div className="flex flex-wrap items-center gap-1">
            <Button size="sm" variant="ghost" disabled={history.index === 0} onClick={back} aria-label="Back" title="Back (Alt+Left)">
              <ArrowLeft />
            </Button>
            <Button size="sm" variant="ghost" disabled={history.index >= history.items.length - 1} onClick={forward} aria-label="Forward" title="Forward (Alt+Right)">
              <ArrowRight />
            </Button>
            <Button size="sm" variant="ghost" disabled={d?.parent === undefined} onClick={up} aria-label="Up one folder" title="Parent folder">
              <ArrowUp />
            </Button>
            <div className="flex min-w-0 flex-1 items-center rounded-md border border-input bg-panel max-sm:order-last max-sm:basis-full">
              {editing !== null ? (
                <input
                  autoFocus
                  aria-label="Folder path"
                  className="h-8 min-w-0 flex-1 bg-transparent px-2 font-mono text-caption outline-none"
                  value={editing}
                  onFocus={(e) => e.currentTarget.select()}
                  onChange={(e) => setEditing(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") {
                      e.preventDefault();
                      if (editing.trim() !== "") go(editing.trim());
                    }
                  }}
                />
              ) : (
                <nav ref={crumbsRef} aria-label="Breadcrumbs" className="flex h-8 min-w-0 flex-1 items-center overflow-x-auto px-1 text-caption">
                  {breadcrumbs(d?.path ?? "/").map((b, i, all) => (
                    <span key={b.path} className="flex shrink-0 items-center">
                      {i > 1 ? <ChevronRight className="size-3 text-faint" aria-hidden /> : null}
                      <button type="button" className={cn("rounded px-1 py-0.5 hover:bg-hover", i === all.length - 1 && "font-medium")} aria-current={i === all.length - 1 ? "location" : undefined} onClick={() => go(b.path)}>
                        {b.name}
                      </button>
                    </span>
                  ))}
                </nav>
              )}
              <button
                type="button"
                className="shrink-0 rounded px-2 py-1 text-muted-foreground hover:bg-hover"
                aria-label={editing !== null ? "Go to path" : "Edit path"}
                title="Edit path (Ctrl/⌘+L)"
                onClick={() => {
                  if (editing === null) setEditing(d?.path ?? at);
                  else if (editing.trim() !== "") go(editing.trim());
                }}
              >
                {editing !== null ? <span className="text-caption">Go</span> : <Pencil className="size-3.5" />}
              </button>
            </div>
          </div>

          <div className="flex items-center gap-2">
            <div className="relative min-w-0 flex-1">
              <Search className="pointer-events-none absolute left-2 top-1/2 size-3.5 -translate-y-1/2 text-faint" aria-hidden />
              <Input
                ref={searchRef}
                aria-label="Search folders"
                placeholder="Search this folder and recent projects"
                className="pl-7"
                value={query}
                onChange={(e) => {
                  setQuery(e.target.value);
                  setSelected(null);
                }}
                onKeyDown={(e) => {
                  if (e.key === "ArrowDown") {
                    e.preventDefault();
                    listRef.current?.focus();
                    selectIndex(0);
                  } else if (e.key === "Enter") {
                    e.preventDefault();
                    const first = dirs[0];
                    if (first !== undefined && d !== null && !loading) go(joinPath(d.path, first.name));
                    else if (otherMatches[0] !== undefined) go(otherMatches[0].path);
                  }
                }}
              />
            </div>
            <Button
              size="sm"
              variant="ghost"
              aria-pressed={hidden}
              aria-label="Show hidden folders"
              title="Show hidden folders"
              onClick={() => {
                setSelected(null);
                setHidden(!hidden);
              }}
            >
              {hidden ? <Eye /> : <EyeOff />}
              <span className="max-sm:hidden">Hidden</span>
            </Button>
            <Button
              size="sm"
              disabled={d === null || loading}
              onClick={() => {
                setCreating("");
                setCreateErr("");
              }}
            >
              <FolderPlus /> New folder
            </Button>
          </div>

          {creating !== null ? (
            <div className="grid gap-1 rounded-md border border-border bg-raised p-2">
              <div className="flex gap-2">
                <Input
                  autoFocus
                  aria-label="New folder name"
                  placeholder="New folder name"
                  value={creating}
                  onChange={(e) => {
                    setCreating(e.target.value);
                    setCreateErr("");
                  }}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") {
                      e.preventDefault();
                      void create();
                    }
                  }}
                />
                <Button variant="ghost" onClick={() => setCreating(null)}>
                  Cancel
                </Button>
                <Button variant="default" disabled={making || creating.trim() === ""} onClick={() => void create()}>
                  Create
                </Button>
              </div>
              {createErr !== "" ? <p role="alert" className="text-caption text-danger">{createErr}</p> : null}
            </div>
          ) : null}

          {err !== "" ? (
            <p role="alert" className="rounded-md bg-warning/10 p-2 text-caption text-warning [overflow-wrap:anywhere]">
              {err}
              {d !== null ? `. Showing ${d.path}.` : ""}
            </p>
          ) : null}

          <div className="flex h-[min(42vh,380px)] min-h-48 overflow-hidden rounded-md border border-border max-sm:flex-col">
            <nav aria-label="Places" className="w-52 shrink-0 overflow-auto border-r border-border bg-raised p-1.5 max-sm:flex max-sm:w-full max-sm:items-center max-sm:gap-1 max-sm:overflow-x-auto max-sm:border-r-0 max-sm:border-b">
              <button type="button" className={cn(sideButton, d !== null && d.path === d.home && "bg-selected")} onClick={() => go(d?.home ?? "~")}>
                <Home className="size-4 shrink-0" /> Home
              </button>
              <button type="button" className={cn(sideButton, d?.path === "/" && "bg-selected")} onClick={() => go("/")}>
                <HardDrive className="size-4 shrink-0" /> Computer
              </button>
              {recent.length > 0 ? <p className="px-2 pb-1 pt-3 text-micro font-medium text-muted-foreground max-sm:hidden">Recent projects</p> : null}
              {recent.map((r) => (
                <button key={r.path} type="button" className={cn(sideButton, d?.path === r.path && "bg-selected")} title={r.path} onClick={() => go(r.path)}>
                  <Folder className="size-4 shrink-0 text-muted-foreground" />
                  <span className="min-w-0">
                    <span className="block truncate">{r.name}</span>
                    <span className="block truncate text-micro text-muted-foreground max-sm:hidden">{d !== null && d.home !== "" && r.path.startsWith(d.home + "/") ? "~" + r.path.slice(d.home.length) : r.path}</span>
                  </span>
                </button>
              ))}
            </nav>

            <div
              ref={listRef}
              role="listbox"
              aria-label="Folders"
              aria-busy={loading}
              aria-activedescendant={activeIndex >= 0 ? `${id}-${activeIndex}` : undefined}
              tabIndex={0}
              className="min-h-0 min-w-0 flex-1 overflow-auto p-1 outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring"
            >
              {dirs.map((x, i) => (
                <div
                  key={x.name}
                  id={`${id}-${i}`}
                  role="option"
                  aria-selected={selected === x.name}
                  className={cn("flex cursor-default items-center rounded px-2 text-label hover:bg-hover", selected === x.name && "bg-selected")}
                  onClick={() => {
                    setSelected(x.name);
                    listRef.current?.focus();
                  }}
                  onDoubleClick={() => d !== null && go(joinPath(d.path, x.name))}
                >
                  {x.git === true ? <GitBranch className="size-4 shrink-0 text-primary" aria-label="Git repository" /> : <Folder className="size-4 shrink-0 text-muted-foreground" aria-hidden />}
                  <span className={cn("min-w-0 flex-1 truncate px-2 py-1.5", x.name.startsWith(".") && "text-muted-foreground")}>{x.name}</span>
                  <button
                    type="button"
                    tabIndex={-1}
                    aria-label={`Open ${x.name}`}
                    title={`Open ${x.name}`}
                    className="rounded p-1.5 text-muted-foreground hover:bg-panel"
                    onClick={(e) => {
                      e.stopPropagation();
                      if (d !== null) go(joinPath(d.path, x.name));
                    }}
                    onDoubleClick={(e) => e.stopPropagation()}
                  >
                    <ChevronRight className="size-4" />
                  </button>
                </div>
              ))}
              {loading && d === null ? <p className="px-2 py-2 text-caption text-muted-foreground">Loading folders…</p> : null}
              {!loading && d !== null && dirs.length === 0 ? <p className="px-2 py-2 text-caption text-muted-foreground">{query.trim() !== "" ? "No folders here match your search." : "No folders here."}</p> : null}
              {d?.truncated === true ? <p className="px-2 py-2 text-caption text-muted-foreground">Showing the first 500 folders. Search to find others.</p> : null}
              {otherMatches.length > 0 ? (
                <div className="mt-2 border-t border-border pt-2">
                  <p className="px-2 pb-1 text-micro text-muted-foreground">Recent projects</p>
                  {otherMatches.map((r) => (
                    <button key={r.path} type="button" className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left text-label hover:bg-hover" onClick={() => go(r.path)}>
                      <Folder className="size-4 shrink-0 text-muted-foreground" />
                      <span className="shrink-0">{r.name}</span>
                      <span className="truncate text-caption text-muted-foreground">{r.path}</span>
                    </button>
                  ))}
                </div>
              ) : null}
            </div>
          </div>
          <p className="text-caption text-muted-foreground max-sm:hidden">Click a folder to select it. Double-click it or use the arrow to open it.</p>
        </div>
      </Sheet>
    </div>
  );
}
