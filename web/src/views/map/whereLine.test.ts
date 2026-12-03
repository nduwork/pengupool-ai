import { describe, expect, it } from "vitest";

import type { SessionView } from "../../protocol/control";
import { whereLine } from "./whereLine";

const s = (x: Partial<SessionView>): SessionView => ({ id: "a", name: "web", node_id: "", cwd: "/r", state: "running", cols: 80, rows: 24, started_at: "", ...x }) as SessionView;

describe("whereLine: the card's worktree line leads with what a cut must keep", () => {
  it("offers the worktrees made outside PenguPool first, compact or roomy", () => {
    expect(whereLine(s({ stray: ["/w/one"] }), false)).toBe("Open 1 worktree as a card…");
    expect(whereLine(s({ stray: ["/w/one", "/w/two"], outside: "/elsewhere" }), true)).toBe("Open 2 worktrees as cards…");
  });
  it("names the folder the agent works in outside its own, on roomy cards only", () => {
    expect(whereLine(s({ outside: "/tmp/sub-folder" }), true)).toBe("outside: sub-folder");
    expect(whereLine(s({ outside: "/tmp/sub-folder" }), false)).toBe("");
  });
  it("is empty with neither, so the card gets no extra row", () => {
    expect(whereLine(s({}), true)).toBe("");
    expect(whereLine(undefined, true)).toBe("");
  });
});
