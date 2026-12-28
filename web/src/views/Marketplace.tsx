import { Check, Download, FolderOpen, Store } from "lucide-react";
import { localDesktop } from "../app/desktop";
import { FolderBrowser } from "../components/FolderBrowser";
import { FolderField, usePathCheck, usePathDefaults } from "../components/FolderField";
import { useEffect, useState, type ReactElement } from "react";
import { toast } from "sonner";

import { AGENTS, useApp } from "../app/ctx";
import { Button } from "../components/ui/button";
import { Empty, Input } from "../components/ui/controls";
import { Sheet } from "../components/ui/dialog";
import type { Credit } from "../protocol/domain";

// The Helper hub: a catalog of skill repositories (the hub's .pengupool/catalog.json). Install clones
// the helper into the Skill library, at its pinned commit or, with none, the latest of its ref.

interface Entry {
  name: string;
  description?: string;
  capabilities?: string[];
  harness?: string;
  category?: string;
  credits?: Credit[];
  requires?: string[];
  repo: string;
  ref?: string;
  commit: string;
  skill_id?: string;
  installed_commit?: string;
}

interface MarketView {
  url: string;
  default: string;
  name: string;
  description?: string;
  error?: string;
  skipped?: number;
  notices?: string[];
  skills: Entry[];
}

/** What the last library sync left for the owner (a kept old clone, a clone it could not update), one a line. */
export function HubNotices({ notices, className = "" }: { notices?: string[]; className?: string }): ReactElement | null {
  if ((notices ?? []).length === 0) return null;
  return (
    <ul className={`space-y-1 ${className}`}>
      {(notices ?? []).map((n) => (
        <li key={n} className="break-words rounded-md bg-warning/10 p-2 text-caption text-warning">
          {n}
        </li>
      ))}
    </ul>
  );
}

const short = (sha?: string): string => (sha ?? "").slice(0, 7);

/** "Adapted from …" under a helper's description; nothing when it has no credits. Only http(s) links open. */
export function Credits({ credits, className }: { credits?: Credit[]; className?: string }): ReactElement | null {
  const cs = (credits ?? []).filter((c) => c.name !== "");
  if (cs.length === 0) return null;
  return (
    <span className={`block text-caption text-faint ${className ?? ""}`}>
      Adapted from{" "}
      {cs.map((c, i) => (
        <span key={i}>
          {i > 0 ? ", " : null}
          {/^https?:\/\//.test(c.url) ? (
            <a className="underline hover:text-muted-foreground" href={c.url} target="_blank" rel="noreferrer">
              {c.name}
            </a>
          ) : (
            c.name
          )}
        </span>
      ))}
    </span>
  );
}

export function useMarketplace(rev = 0): MarketView | null {
  const app = useApp();
  const [view, setView] = useState<MarketView | null>(null);
  useEffect(() => {
    void app.call<MarketView>("marketplace.list", {}).then((r) => setView(r ?? null));
  }, [rev, app.domain.skills.length]);
  return view;
}

export function MarketplaceSheet(): ReactElement {
  const app = useApp();
  const close = (): void => app.showDialog(null);
  const [rev, setRev] = useState(0);
  const m = useMarketplace(rev);
  const [busy, setBusy] = useState<string | null>(null);
  const run = async (key: string, fn: () => Promise<unknown>): Promise<void> => {
    setBusy(key);
    await fn();
    setBusy(null);
    setRev((n) => n + 1);
  };
  return (
    <Sheet title="Helper hub" description="Helpers from the hub's catalog. Install one, then put it on a team." onClose={close} wide>
      <div className="grid grid-cols-1 gap-3">
        {m === null ? <p className="text-label text-faint">Loading…</p> : null}
        {m !== null ? (
          <>
            <header className="flex flex-wrap items-center gap-2">
              <div className="min-w-0 flex-1">
                <h3 className="text-body font-semibold">{m.name}</h3>
                {m.description !== undefined ? <p className="text-caption text-muted-foreground">{m.description}</p> : null}
              </div>
            </header>
            <RepoField url={m.url} fallback={m.default} onSaved={() => setRev((n) => n + 1)} />
            {m.error !== undefined ? <p className="rounded-md bg-danger/10 p-2 text-caption text-danger">{m.error}</p> : null}
            <HubNotices notices={m.notices} />
            {(m.skipped ?? 0) > 0 ? (
              <p className="text-caption text-faint">
                {m.skipped} more {m.skipped === 1 ? "entry is" : "entries are"} malformed, bundled in the catalog or not pinned to a commit, so PenguPool cannot install {m.skipped === 1 ? "it" : "them"}.
              </p>
            ) : null}
            {m.error === undefined && m.skills.length === 0 ? (
              <Empty icon={<Store />} title="No helpers yet">
                The Helper hub lists none yet.
              </Empty>
            ) : (
              <div className="divide-y divide-border rounded-lg border border-border bg-raised">
                {m.skills.map((e) => (
                  <EntryRow key={e.name} e={e} busy={busy} run={run} />
                ))}
              </div>
            )}
          </>
        ) : null}
      </div>
    </Sheet>
  );
}

// The hub's repository: the default hub unless the owner sets another; the catalog is fetched from it on refresh.
function RepoField({ url, fallback, onSaved }: { url: string; fallback: string; onSaved: () => void }): ReactElement {
  const app = useApp();
  const [repo, setRepo] = useState(url);
  const [browsing, setBrowsing] = useState(false);
  useEffect(() => setRepo(url), [url]);
  const save = async (value: string): Promise<void> => {
    if ((await app.call("marketplace.set", { repo: value.trim() })) === undefined) return;
    await app.call("marketplace.refresh", {});
    toast.success("Hub repository saved");
    onSaved();
  };
  return (
    <div className="flex flex-wrap items-center gap-2">
      <Input className="min-w-0 flex-1 font-mono" value={repo} onChange={(e) => setRepo(e.target.value)} placeholder={fallback} aria-label="Hub repository" />
      <Button
        onClick={async () => {
          if (localDesktop !== undefined) {
            const p = await localDesktop.pickFolder(repo.startsWith("/") ? repo : undefined);
            if (p !== null && p !== undefined) setRepo(p);
          } else {
            setBrowsing(true);
          }
        }}
      >
        <FolderOpen /> Choose local folder…
      </Button>
      {browsing ? (
        <FolderBrowser
          start={repo.startsWith("/") || repo.startsWith("~/") ? repo : "~"}
          onPick={(p) => {
            setRepo(p);
            setBrowsing(false);
          }}
          onCancel={() => setBrowsing(false)}
        />
      ) : null}
      <Button disabled={repo.trim() === url} onClick={() => void save(repo)}>
        Save
      </Button>
      <Button variant="ghost" disabled={url === fallback} onClick={() => void save("")}>
        Use default
      </Button>
    </div>
  );
}

function EntryRow({ e, busy, run }: { e: Entry; busy: string | null; run: (k: string, fn: () => Promise<unknown>) => Promise<void> }): ReactElement {
  const app = useApp();
  const [path, setPath] = useState("");
  const [asking, setAsking] = useState(false);
  const defaults = usePathDefaults();
  const pathCheck = usePathCheck(path, "new");
  const installed = e.skill_id !== undefined;
  // An entry without a commit follows the latest of its ref: the library sync keeps it current.
  const behind = installed && e.commit !== "" && e.installed_commit !== undefined && e.installed_commit !== e.commit;
  const harness = AGENTS.find((a) => a.id === e.harness)?.label;
  return (
    <div className="grid grid-cols-1 gap-1.5 p-3">
      <div className="flex flex-wrap items-center gap-2">
        <span className="text-label font-semibold">{e.name}</span>
        <span className="font-mono text-micro text-faint" title={e.commit}>
          {e.commit === "" ? `${e.ref !== undefined && e.ref !== "" ? e.ref : "latest"}` : `${e.ref !== undefined && e.ref !== "" ? `${e.ref} @ ` : "@ "}${short(e.commit)}`}
        </span>
        {harness !== undefined ? <span className="text-micro text-muted-foreground">runs best on {harness}</span> : null}
        {(e.requires ?? []).length > 0 ? (
          <span className="text-micro text-muted-foreground">only on {(e.requires ?? []).map((r) => AGENTS.find((a) => a.id === r)?.label ?? r).join(" or ")}</span>
        ) : null}
        <span className="flex-1" />
        {installed ? (
          <span className="flex items-center gap-1 text-caption text-success" title={behind ? `Your checkout is at ${short(e.installed_commit)}` : undefined}>
            <Check className="size-3.5" />
            {behind ? `Installed (at ${short(e.installed_commit)})` : "Installed"}
          </span>
        ) : asking ? null : (
          <Button size="sm" variant="default" disabled={busy !== null} onClick={() => setAsking(true)}>
            <Download /> Install
          </Button>
        )}
      </div>
      {e.description !== undefined ? <p className="text-label text-muted-foreground">{e.description}</p> : null}
      <Credits credits={e.credits} />
      {(e.capabilities ?? []).length > 0 ? <p className="text-caption text-faint">{(e.capabilities ?? []).join(" · ")}</p> : null}
      {asking ? (
        <form
          className="mt-1 flex flex-wrap justify-end gap-2"
          onSubmit={(ev) => {
            ev.preventDefault();
            void run(`i${e.name}`, async () => {
              const r = await app.call("marketplace.install", { name: e.name, path: path.trim() });
              if (r !== undefined) {
                toast.success(e.commit === "" ? `Installed ${e.name}` : `Installed ${e.name} at ${short(e.commit)}`);
                setAsking(false);
              }
            });
          }}
        >
          <div className="w-full min-w-0">
            <FolderField label="Clone folder" mode="new" optional value={path} onChange={setPath} defaultParent={defaults.helpers || "~"} suggestedName={e.name} hint={path === "" ? "Leave empty to install inside PenguPool's store." : undefined} />
          </div>
          <Button type="button" variant="ghost" onClick={() => setAsking(false)}>
            Cancel
          </Button>
          <Button type="submit" variant="default" disabled={busy !== null || pathCheck.invalid || path.endsWith("/")}>
            {busy === `i${e.name}` ? "Cloning…" : "Clone and install"}
          </Button>
        </form>
      ) : null}
    </div>
  );
}
