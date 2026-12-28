import { FolderOpen, FolderPlus, GitBranch, Folder } from "lucide-react";
import { useEffect, useId, useRef, useState, type DragEvent, type ReactElement, type ReactNode } from "react";

import { useApp, type AppCtx } from "../app/ctx";
import { localDesktop } from "../app/desktop";
import { errorText, joinPath, parentPath, pathOK, type PathCheck, type PathMode } from "../lib/paths";
import { cn } from "../lib/utils";
import { PATH_MIME } from "../views/explorerPaths";
import { FolderBrowser, rememberPath, useRecentProjects } from "./FolderBrowser";
import { Button } from "./ui/button";
import { Input } from "./ui/controls";

export function usePathCheck(value: string, mode: PathMode = "existing"): { check: PathCheck | null; pending: boolean; invalid: boolean } {
  const app = useApp();
  const path = value.trim();
  const key = `${mode}\0${path}`;
  const [result, setResult] = useState<{ key: string; check: PathCheck | null } | null>(null);
  const conn = app.conn;
  useEffect(() => {
    if (path === "") {
      setResult(null);
      return;
    }
    let live = true;
    const t = setTimeout(() => {
      void conn.request<PathCheck>("fs.check", { path, mode }).then(
        (check) => live && setResult({ key, check }),
        () => live && setResult({ key, check: null }), // the host still checks the path on submission
      );
    }, 200);
    return () => {
      live = false;
      clearTimeout(t);
    };
  }, [conn, key, path, mode]);
  const current = result?.key === key ? result : null;
  const check = path === "" ? null : (current?.check ?? null);
  return {
    check,
    pending: path !== "" && current === null,
    invalid: check !== null && (!pathOK(check) || (mode === "worktree" && !check.git)),
  };
}

type Defaults = { home: string; helpers: string };
const defaultsCache = new WeakMap<AppCtx["conn"], Promise<Defaults>>();

export function usePathDefaults(): Defaults {
  const app = useApp();
  const [defaults, setDefaults] = useState<Defaults>({ home: "", helpers: "" });
  useEffect(() => {
    let live = true;
    let pending = defaultsCache.get(app.conn);
    if (pending === undefined) {
      pending = app.conn.request<Defaults>("fs.defaults", {});
      defaultsCache.set(app.conn, pending);
      const conn = app.conn;
      void pending.catch(() => defaultsCache.delete(conn));
    }
    void pending.then(
      (r) => live && setDefaults(r),
      () => undefined,
    );
    return () => {
      live = false;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [app.conn]);
  return defaults;
}

interface Props {
  label: string;
  value: string;
  onChange: (value: string) => void;
  mode?: PathMode;
  hint?: ReactNode;
  /** The parent to open when a destination is still empty. */
  defaultParent?: string;
  /** The name to give a destination when the user chooses its parent. */
  suggestedName?: string;
  optional?: boolean;
  recent?: boolean;
  register?: boolean;
  onRegistered?: (repo: { id: string; path: string }) => void;
  /** Custom handling when the parent of a destination is chosen. */
  onParent?: (parent: string) => void;
}

export function FolderField({ label, value, onChange, mode = "existing", hint, defaultParent = "~/repos", suggestedName = "", optional = false, recent: showRecent = false, register = false, onRegistered, onParent }: Props): ReactElement {
  const app = useApp();
  const id = useId();
  const destination = mode === "new" || mode === "create";
  const [browsing, setBrowsing] = useState<string | null>(null);
  const [dragging, setDragging] = useState(false);
  const [dropError, setDropError] = useState("");
  const [showAll, setShowAll] = useState(false);
  const [registering, setRegistering] = useState(false);
  const recent = useRecentProjects();
  const defaults = usePathDefaults();
  const { check, pending } = usePathCheck(value, mode);

  // Destination fields keep the two parts while the user edits one of them.
  const split = (v: string): { parent: string; name: string } => {
    if (v === "") return { parent: "", name: "" };
    const i = v.lastIndexOf("/");
    if (i < 0) return { parent: "", name: v };
    return { parent: i === 0 ? "/" : v.slice(0, i), name: v.slice(i + 1) };
  };
  const [parts, setParts] = useState(() => split(value));
  const emitted = useRef(value);
  useEffect(() => {
    if (value !== emitted.current) {
      emitted.current = value;
      setParts(split(value));
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [value]);

  const emit = (v: string): void => {
    emitted.current = v;
    onChange(v);
  };
  const setDestination = (parent: string, name: string): void => {
    setParts({ parent, name });
    if (parent === "" && name === "") emit("");
    else if (parent === "") emit(name);
    else emit(joinPath(parent, name));
  };

  const pick = (p: string): void => {
    setDropError("");
    if (destination) {
      const currentName = parts.name.trim();
      const name = currentName !== "" ? currentName : suggestedName;
      if (onParent !== undefined) {
        onParent(p);
      } else {
        setDestination(p, name);
      }
    } else {
      emit(p);
    }
  };

  const startLocation = (): string => {
    if (destination) {
      if (parts.parent !== "") return parts.parent;
      return defaultParent;
    }
    return value.trim() === "" ? (recent[0] !== undefined ? parentPath(recent[0].path) : "~") : value.trim();
  };

  const choose = async (): Promise<void> => {
    const start = startLocation();
    if (localDesktop !== undefined) {
      try {
        const p = await localDesktop.pickFolder(start);
        if (p !== null && p !== undefined) pick(p);
      } catch (e) {
        setDropError(errorText(e));
      }
      return;
    }
    setBrowsing(start);
  };

  const accepts = (e: DragEvent): boolean => e.dataTransfer.types.includes(PATH_MIME) || (localDesktop !== undefined && e.dataTransfer.types.includes("Files"));
  const drop = (e: DragEvent): void => {
    if (!accepts(e)) return;
    e.preventDefault();
    e.stopPropagation();
    setDragging(false);
    const internal = e.dataTransfer.getData(PATH_MIME);
    const files = [...e.dataTransfer.files];
    if (internal === "" && files.length !== 1) {
      setDropError("Drop one folder here.");
      return;
    }
    const p = internal !== "" ? internal : files[0] !== undefined ? (localDesktop?.pathForFile(files[0]) ?? "") : "";
    if (p === "") {
      setDropError("Could not read the dropped folder's path.");
      return;
    }
    pick(p);
  };

  const registered = check !== null && app.domain.repos.some((r) => r.path === check.path);
  const saveProject = async (): Promise<void> => {
    setRegistering(true);
    const r = await app.call<{ id: string; path: string }>("repo.add", { path: value.trim() });
    setRegistering(false);
    if (r !== undefined) {
      rememberPath(r.path);
      emit(r.path);
      onRegistered?.(r);
    }
  };

  const home = defaults.home;
  const display = (p: string): string => (home !== "" && (p === home || p.startsWith(home + "/")) ? "~" + p.slice(home.length) : p);
  const visibleRecent = showAll ? recent : recent.slice(0, 3);
  const bad = check !== null && (!pathOK(check) || (mode === "worktree" && !check.git));

  return (
    <div
      className={cn("grid min-w-0 grid-cols-1 gap-1.5 rounded-md", dragging && "bg-selected outline-2 outline-dashed outline-ring")}
      onDragOver={(e) => {
        if (!accepts(e)) return;
        e.preventDefault();
        e.stopPropagation();
        e.dataTransfer.dropEffect = "copy";
        setDragging(true);
      }}
      onDragLeave={(e) => {
        if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setDragging(false);
      }}
      onDrop={drop}
    >
      <label htmlFor={id} className="text-label font-medium">
        {label}
      </label>

      {showRecent && !destination && recent.length > 0 ? (
        <div className="grid gap-1" role="group" aria-label="Recent projects">
          <span className="text-caption text-muted-foreground">Recent projects</span>
          <div className="grid grid-cols-1 gap-1 sm:grid-cols-3">
            {visibleRecent.map((r) => {
              const repo = app.domain.repos.find((x) => x.path === r.path);
              const on = value === r.path || check?.path === r.path;
              return (
                <button
                  key={r.path}
                  type="button"
                  title={r.path}
                  aria-pressed={on}
                  onClick={() => emit(r.path)}
                  className={cn("flex min-w-0 items-start gap-1.5 rounded-md border border-border px-2 py-1.5 text-left hover:bg-hover focus-visible:outline-2 focus-visible:outline-ring", on && "border-primary bg-selected")}
                >
                  {repo?.git === true ? <GitBranch className="mt-0.5 size-3.5 shrink-0 text-primary" /> : <Folder className="mt-0.5 size-3.5 shrink-0 text-muted-foreground" />}
                  <span className="min-w-0 flex-1">
                    <span className="block truncate text-label font-medium">{r.name}</span>
                    <span className="block truncate text-micro text-muted-foreground">{display(r.path)}</span>
                    {r.busy !== "" ? <span className="block truncate text-micro text-warning">In use by {r.busy}</span> : null}
                  </span>
                </button>
              );
            })}
          </div>
          {recent.length > 3 ? (
            <button type="button" className="justify-self-start text-caption text-muted-foreground underline" onClick={() => setShowAll(!showAll)}>
              {showAll ? "Show fewer" : `Show all ${recent.length} projects`}
            </button>
          ) : null}
        </div>
      ) : null}

      {destination ? (
        <div className="grid gap-1.5">
          <div className="flex gap-2">
            <Input
              id={id}
              aria-label={`${label}: parent folder`}
              aria-describedby={`${id}-status`}
              value={parts.parent}
              onChange={(e) => {
                const v = e.target.value;
                setDestination(v, parts.name === "" && v !== "" ? suggestedName : parts.name);
              }}
              placeholder={optional ? "Default: inside PenguPool's store" : `Parent folder, e.g. ${display(defaultParent)}`}
              className="min-w-0 font-mono"
            />
            <Button onClick={() => void choose()} className="shrink-0">
              <FolderOpen /> Choose parent…
            </Button>
          </div>
          <Input
            aria-label={`${label}: new folder name`}
            aria-describedby={`${id}-status`}
            aria-invalid={bad}
            value={parts.name}
            onChange={(e) => {
              const v = e.target.value;
              // A full path pasted here replaces both parts.
              if (v.startsWith("/") || v.startsWith("~/") || v.startsWith("file://")) {
                setParts(split(v));
                emit(v);
              } else {
                setDestination(parts.parent === "" && v !== "" ? defaultParent : parts.parent, v);
              }
            }}
            placeholder={suggestedName !== "" ? suggestedName : "New folder name"}
            className="min-w-0 font-mono"
          />
        </div>
      ) : (
        <>
          <div className="flex gap-2">
            <Input
              id={id}
              value={value}
              onChange={(e) => {
                setDropError("");
                emit(e.target.value);
              }}
              placeholder="~/code/project"
              list={recent.length > 0 ? `${id}-recent` : undefined}
              aria-describedby={`${id}-status`}
              aria-invalid={bad}
              className="min-w-0 font-mono"
            />
            <Button onClick={() => void choose()} className="shrink-0">
              <FolderOpen /> Choose folder…
            </Button>
          </div>
          {recent.length > 0 ? (
            <datalist id={`${id}-recent`}>
              {recent.map((r) => (
                <option key={r.path} value={r.path} />
              ))}
            </datalist>
          ) : null}
        </>
      )}

      <div id={`${id}-status`} aria-live="polite" className="grid gap-1 text-caption">
        {pending ? <span className="text-muted-foreground">Checking folder…</span> : null}
        {check !== null ? (
          <div className={cn("flex flex-wrap items-center gap-x-2 gap-y-1 [overflow-wrap:anywhere]", bad ? "text-danger" : "text-muted-foreground")}>
            <span>
              {check.skills !== undefined ? (check.skills === 0 ? "Folder found. No skills/<name>/SKILL.md files in it." : `Folder found with ${check.skills} ${check.skills === 1 ? "skill" : "skills"}.`) : check.message}
              {pathOK(check) && (destination || check.path !== value.trim()) ? <span className="font-mono"> {check.path}</span> : null}
            </span>
            {register && pathOK(check) && !registered ? (
              <button type="button" disabled={registering} className="inline-flex items-center gap-1 underline" onClick={() => void saveProject()}>
                <FolderPlus className="size-3.5" /> Save as project
              </button>
            ) : null}
          </div>
        ) : null}
        {dropError !== "" ? <span role="alert" className="text-danger">{dropError}</span> : null}
      </div>
      {hint !== undefined ? <div className="text-caption text-muted-foreground">{hint}</div> : null}
      {localDesktop !== undefined ? <div className="sr-only">You can also drop a folder here.</div> : null}

      {browsing !== null ? (
        <FolderBrowser
          start={browsing}
          parent={destination}
          onPick={(p) => {
            pick(p);
            setBrowsing(null);
          }}
          onCancel={() => setBrowsing(null)}
        />
      ) : null}
    </div>
  );
}
