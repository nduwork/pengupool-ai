export type PathMode = "existing" | "worktree" | "new" | "create" | "helper";

export interface PathCheck {
  path: string;
  status: "ready" | "available" | "missing" | "file" | "unreadable" | "invalid" | "exists";
  message: string;
  git: boolean;
  busy?: string;
  skills?: number;
}

export const baseName = (p: string): string => p.split("/").filter(Boolean).pop() ?? (p === "/" ? "/" : "");

export const parentPath = (p: string): string => {
  const clean = p.length > 1 ? p.replace(/\/+$/, "") : p;
  const i = clean.lastIndexOf("/");
  if (i < 0) return "~";
  return i === 0 ? "/" : clean.slice(0, i);
};

export const joinPath = (parent: string, name: string): string => (parent === "/" ? `/${name}` : `${parent.replace(/\/+$/, "")}/${name}`);

/** The repository's name in a Git URL, with or without a trailing slash or .git. */
export function repoName(url: string): string {
  const clean = url.trim().replace(/\/+$/, "");
  const last = clean.split(/[/:]/).pop() ?? "";
  return last.replace(/\.git$/, "");
}

export function breadcrumbs(path: string): { name: string; path: string }[] {
  const out = [{ name: "/", path: "/" }];
  let at = "";
  for (const part of path.split("/").filter(Boolean)) {
    at += `/${part}`;
    out.push({ name: part, path: at });
  }
  return out;
}

export const validFolderName = (name: string): boolean => {
  const n = name.trim();
  return n !== "" && n !== "." && n !== ".." && !n.includes("/") && !n.includes("\0");
};

export function errorText(e: unknown): string {
  const msg = e instanceof Error ? e.message : String(e);
  const code = (e as { code?: string } | null)?.code;
  if (code !== undefined && msg.startsWith(`${code}: `)) return msg.slice(code.length + 2);
  return msg.replace(/^(invalid_argument|not_found|conflict|unavailable):\s*/, "");
}

export const pathOK = (c: PathCheck | null): boolean => c !== null && (c.status === "ready" || c.status === "available");
