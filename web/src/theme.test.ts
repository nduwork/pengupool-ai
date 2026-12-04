import { readFileSync } from "node:fs";
import { join } from "node:path";

import { describe, expect, it } from "vitest";

// The theme's colours as index.css sets them, light (:root) and dark (.dark).
const css = readFileSync(join(import.meta.dirname, "index.css"), "utf8");
const block = (sel: string): Record<string, string> => {
  const body = css.split(`${sel} {`)[1]?.split("}")[0] ?? "";
  return Object.fromEntries([...body.matchAll(/--([\w-]+):\s*(#[0-9a-f]{6})/gi)].map((m) => [m[1], m[2]]));
};
const rgb = (h: string): number[] => [1, 3, 5].map((i) => parseInt(h.slice(i, i + 2), 16));
const lum = (c: number[]): number => {
  const [r, g, b] = c.map((v) => (v / 255 <= 0.04045 ? v / 255 / 12.92 : ((v / 255 + 0.055) / 1.055) ** 2.4));
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
};
const ratio = (a: number[], b: number[]): number => {
  const [hi, lo] = [lum(a), lum(b)].sort((x, y) => y - x);
  return (hi + 0.05) / (lo + 0.05);
};
const tint = (c: number[], bg: number[], t: number): number[] => c.map((v, i) => Math.round(v * t + bg[i] * (1 - t)));

describe("theme", () => {
  // A warning note is text-warning on bg-warning/10: it must read at AA (4.5:1) on every surface it sits on.
  it.each([":root", ".dark"])("%s: warning text reads at AA on its own tint", (sel) => {
    const t = block(sel);
    const w = rgb(t.warning);
    for (const s of ["background", "panel", "raised", "sidebar", "muted", "hover", "selected"]) {
      expect(ratio(w, tint(w, rgb(t[s]), 0.1)), s).toBeGreaterThanOrEqual(4.5);
    }
  });
  // A count on a solid warning badge (the Approvals bell) is text-warning-foreground on bg-warning.
  it.each([":root", ".dark"])("%s: warning-foreground reads at AA on solid warning", (sel) => {
    const t = block(sel);
    expect(ratio(rgb(t["warning-foreground"]), rgb(t.warning))).toBeGreaterThanOrEqual(4.5);
  });
});
