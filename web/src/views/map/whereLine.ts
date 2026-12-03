import type { SessionView } from "../../protocol/control";

export const tailOf = (p: string): string => p.split("/").filter(Boolean).pop() ?? p;

/** The card's one line about worktrees, leading with what matters when it is cut: the offer of the
 *  worktrees its agent made outside PenguPool, else (roomy cards) the folder it works in outside its
 *  own. "" for none: the card then has no such line, and sizeOf no row for it. */
export function whereLine(s: SessionView | undefined, roomy: boolean): string {
  const n = (s?.stray ?? []).length;
  if (n > 0) return n === 1 ? "Open 1 worktree as a card…" : `Open ${n} worktrees as cards…`;
  if (roomy && (s?.outside ?? "") !== "") return `outside: ${tailOf(s?.outside ?? "")}`;
  return "";
}
