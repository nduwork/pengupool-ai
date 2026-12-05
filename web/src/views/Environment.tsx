import { useEffect, useState, type FormEvent, type ReactElement } from "react";
import { toast } from "sonner";

import { useApp } from "../app/ctx";
import { Button } from "../components/ui/button";
import { Card, Input, Label, Select } from "../components/ui/controls";
import { KEY_NAME, keyChoice, keyOptions, keyRef, usedByLabel, type APIKey } from "./apiKeys";

// Settings › Environment: the secrets the host keeps for itself. Today that is the API keys of the
// decision model; each is a file in the store's secrets folder that only the owner's account can
// read. A key goes in and is never shown again: no call returns it.

/** The decision model kinds, as Settings names them. */
export const MODEL_LABELS: Record<string, string> = {
  ollama: "Local hosted",
  jev: "Online / cloud",
};

export function Environment(): ReactElement {
  const app = useApp();
  const [keys, setKeys] = useState<APIKey[] | null>(null);
  const [store, setStore] = useState("");
  const [n, setN] = useState(0);
  useEffect(() => {
    void app.call<APIKey[]>("secrets.list", { kind: "model" }).then((r) => setKeys(r ?? []));
    void app.call<{ store?: string }>("settings.get").then((r) => setStore(r?.store ?? ""));
  }, [n]);
  return (
    <div>
      <div className="mb-4">
        <h2 className="text-title font-semibold">Environment</h2>
        <p className="mt-1 text-label text-muted-foreground">Secrets the host keeps for itself, each in a file only your account can read.</p>
      </div>
      <section aria-labelledby="api-keys">
        <h3 id="api-keys" className="text-label font-semibold">
          API keys
        </h3>
        <p className="mt-1 mb-3 text-caption text-muted-foreground">
          Used by the host itself (the decision model). Never passed to sessions. Saved in {store === "" ? "the store's" : <span className="font-mono">{store}/secrets/model</span>}
          {store === "" ? " secrets folder" : ""}, readable only by you; a key is never shown again.
        </p>
        <Card className="divide-y divide-border px-3">
          {keys === null ? (
            <p className="py-3 text-label text-faint">Loading…</p>
          ) : keys.length === 0 ? (
            <p className="py-3 text-label text-muted-foreground">No API keys yet.</p>
          ) : (
            keys.map((k) => <KeyRow key={k.name} k={k} onChanged={() => setN(n + 1)} />)
          )}
        </Card>
        <div className="mt-3">
          <AddKeyForm taken={(keys ?? []).map((k) => k.name)} onAdded={() => setN(n + 1)} />
        </div>
      </section>
    </div>
  );
}

/** The clean setup's one-time notice, shown across Settings until dismissed: what to enter again. */
export function SecretsNotice(): ReactElement | null {
  const app = useApp();
  const [notice, setNotice] = useState<string[]>([]);
  useEffect(() => {
    void app.call<{ secrets_cleared?: string[] | null }>("settings.get").then((r) => setNotice(r?.secrets_cleared ?? []));
  }, []);
  if (notice.length === 0) return null;
  return (
    <div role="status" className="mb-4">
      <Card className="flex items-start gap-3 border-warning/40 bg-warning/10 p-3 text-label">
        <span className="min-w-0 flex-1">Secrets now live in Settings › Environment. Re-enter: {notice.join(", ")}.</span>
        <Button
          size="sm"
          variant="ghost"
          onClick={async () => {
            if (
              (await app.call("settings.save", {
                secrets_notice_seen: true,
              })) !== undefined
            )
              setNotice([]);
          }}
        >
          Dismiss
        </Button>
      </Card>
    </div>
  );
}

function KeyRow({ k, onChanged }: { k: APIKey; onChanged: () => void }): ReactElement {
  const app = useApp();
  const [replacing, setReplacing] = useState(false);
  const [value, setValue] = useState("");
  const used = k.used_by.length > 0;
  const replace = async (e: FormEvent): Promise<void> => {
    e.preventDefault();
    if (
      (await app.call("secrets.set", {
        kind: "model",
        name: k.name,
        value,
      })) === undefined
    )
      return;
    setValue("");
    setReplacing(false);
    toast.success(used ? `Replaced ${k.name}. Check the connection of each model that uses it again.` : `Replaced ${k.name}.`);
    onChanged();
  };
  return (
    <div className="py-2.5">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <span className="font-mono text-label">{k.name}</span>
        <span className="text-caption text-muted-foreground">set · {usedByLabel(k.used_by, MODEL_LABELS)}</span>
        <span className="ml-auto flex gap-2">
          <Button size="sm" variant="secondary" aria-expanded={replacing} onClick={() => setReplacing(!replacing)}>
            Replace
          </Button>
          <Button
            size="sm"
            variant="ghost"
            disabled={used}
            title={used ? `${k.used_by.map((t) => MODEL_LABELS[t] ?? t).join(" and ")} uses ${k.name}: pick another key there first` : undefined}
            onClick={async () => {
              if (!window.confirm(`Delete the API key ${k.name}? It can't be shown or recovered.`)) return;
              if (
                (await app.call("secrets.delete", {
                  kind: "model",
                  name: k.name,
                })) !== undefined
              )
                onChanged();
            }}
          >
            Delete
          </Button>
        </span>
      </div>
      {used ? <p className="mt-1 text-caption text-muted-foreground">Delete is off while a model uses it: pick another key there first.</p> : null}
      {replacing ? (
        <form onSubmit={(e) => void replace(e)} className="mt-2 flex gap-2">
          <Input
            type="password"
            aria-label={`New value for ${k.name}`}
            value={value}
            onChange={(e) => setValue(e.target.value)}
            autoComplete="off"
            spellCheck={false}
            placeholder="New key"
            autoFocus
          />
          <Button
            size="sm"
            variant="ghost"
            type="button"
            onClick={() => {
              setValue("");
              setReplacing(false);
            }}
          >
            Cancel
          </Button>
          <Button size="sm" type="submit" disabled={value === ""}>
            Replace
          </Button>
        </form>
      ) : null}
    </div>
  );
}

/** Name + Key → secrets.set. The value is cleared from the form once saved. */
export function AddKeyForm({ onAdded, taken, suggest = "" }: { onAdded: (name: string) => void; taken: string[]; suggest?: string }): ReactElement {
  const app = useApp();
  const [name, setName] = useState(suggest);
  const [value, setValue] = useState("");
  const badName = name !== "" && !KEY_NAME.test(name);
  const exists = taken.includes(name);
  const add = async (e: FormEvent): Promise<void> => {
    e.preventDefault();
    if ((await app.call("secrets.set", { kind: "model", name, value, new: true })) === undefined) return;
    setValue("");
    setName("");
    toast.success(`Saved the API key ${name}.`);
    onAdded(name);
  };
  return (
    <form onSubmit={(e) => void add(e)} className="grid grid-cols-[1fr_1fr_auto] items-end gap-2">
      <Label
        hint={
          badName
            ? "Lowercase letters, digits, '.', '_' and '-', starting with a letter or digit."
            : exists
              ? `A key named ${name} is saved already: use Replace under Settings › Environment, or pick another name.`
              : undefined
        }
      >
        Name
        <Input value={name} onChange={(e) => setName(e.target.value.toLowerCase())} placeholder="openai-work" className="font-mono" autoComplete="off" spellCheck={false} />
      </Label>
      <Label>
        Key
        <Input type="password" value={value} onChange={(e) => setValue(e.target.value)} autoComplete="off" spellCheck={false} />
      </Label>
      <Button type="submit" disabled={name === "" || badName || exists || value === ""}>
        Add key
      </Button>
    </form>
  );
}

/** A decision model's key: a saved API key, a variable of the host's environment, or a new key added here. */
export function KeyPicker({
  value,
  keys,
  onChange,
  onAdded,
  error,
}: {
  value: string;
  keys: string[];
  onChange: (ref: string) => void;
  onAdded: () => void;
  error?: string;
}): ReactElement {
  const c = keyChoice(value);
  const [adding, setAdding] = useState(false);
  const names = keyOptions(keys);
  const selected = adding ? "__add" : c.mode === "env" ? "__env" : c.mode === "secret" && names.includes(c.name) ? c.name : "";
  return (
    <div className="space-y-3">
      <Label hint="An API key saved under Settings › Environment, or a variable of the host's own environment.">
        API key
        <Select
          value={selected}
          onChange={(e) => {
            const v = e.target.value;
            setAdding(v === "__add");
            if (v === "__env") onChange("env:");
            else if (v === "") onChange("");
            else if (v !== "__add") onChange(keyRef({ mode: "secret", name: v }));
          }}
        >
          <option value="">Pick a key</option>
          {names.map((k) => (
            <option key={k} value={k}>
              {k}
            </option>
          ))}
          <option value="__add">Add a key…</option>
          <option value="__env">Environment variable…</option>
        </Select>
      </Label>
      {c.mode === "env" && !adding ? (
        <Label hint="Read from the host's own environment at each call. The app starts the host with a clean environment, so this is for a host you start yourself (a shell, systemd, a container).">
          Variable name
          <Input
            value={c.variable}
            onChange={(e) => onChange(`env:${e.target.value.toUpperCase()}`)}
            placeholder="OPENAI_API_KEY"
            className="font-mono"
            autoComplete="off"
            spellCheck={false}
          />
        </Label>
      ) : null}
      {adding ? (
        <AddKeyForm
          taken={names}
          onAdded={(name) => {
            setAdding(false);
            onChange(keyRef({ mode: "secret", name }));
            onAdded();
          }}
        />
      ) : null}
      {error !== undefined && error !== "" ? (
        <p role="status" className="text-caption text-warning">
          {error}
        </p>
      ) : null}
    </div>
  );
}
