/** An API key as secrets.list shows it: its name, the decision models using it, when it was last saved. Never its value. */
export interface APIKey {
  name: string;
  used_by: string[];
  updated: string;
}

/** What a decision model's key_ref picks: no key, an API key saved under Settings › Environment, or a variable of the host's own environment. */
export type KeyChoice = { mode: "none" } | { mode: "secret"; name: string } | { mode: "env"; variable: string };

/** A secret's name, as the host checks it (internal/secrets). */
export const KEY_NAME = /^[a-z0-9][a-z0-9._-]{0,63}$/;

export function keyChoice(ref: string | undefined): KeyChoice {
  if (ref === undefined || ref === "") return { mode: "none" };
  if (ref.startsWith("env:")) return { mode: "env", variable: ref.slice(4) };
  if (ref.startsWith("secret:model/")) return { mode: "secret", name: ref.slice("secret:model/".length) };
  return { mode: "none" }; // an earlier version's reference: the host shows it as not set
}

export function keyRef(c: KeyChoice): string {
  return c.mode === "none" ? "" : c.mode === "env" ? `env:${c.variable}` : `secret:model/${c.name}`;
}

/** The API keys the key picker offers: exactly the saved model/ names, in the host's order. */
export function keyOptions(keys: APIKey[] | string[] | null | undefined): string[] {
  return (keys ?? []).map((k) => (typeof k === "string" ? k : k.name));
}

/** "used by Online / cloud" or "not used", naming each model by its label. */
export function usedByLabel(usedBy: string[], labels: Record<string, string>): string {
  return usedBy.length === 0 ? "not used" : `used by ${usedBy.map((t) => labels[t] ?? t).join(" and ")}`;
}
