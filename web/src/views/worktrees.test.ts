import { describe, expect, it } from "vitest";

import { branchLabel, branchesInUse, checkoutOf, freeOf, inCheckout, midSplit } from "./worktrees";

describe("branchesInUse", () => {
  it("names the session in a worktree, else the folder", () => {
    const ws = [
      { path: "/w/a", branch: "feat", main: false },
      { path: "/w/b", branch: "fix", main: false },
      { path: "/w/c", branch: "", main: false },
    ];
    expect([...branchesInUse(ws, [{ cwd: "/w/a", name: "web" }])]).toEqual([
      ["feat", "web"],
      ["fix", "b"],
    ]);
  });
});

describe("checkoutOf", () => {
  const ws = [
    { path: "/r", branch: "main", main: true },
    { path: "/r/.wt/a", branch: "feat", main: false },
  ];
  it("finds the worktree a subfolder is in", () => {
    expect(checkoutOf("/r/src", ws)).toBe("/r");
    expect(checkoutOf("/r/.wt/a/src", ws)).toBe("/r/.wt/a");
    expect(checkoutOf("/elsewhere", ws)).toBe("/elsewhere");
  });
  it("counts a session in a subfolder as in the checkout", () => {
    expect([inCheckout("/r", "/r/sub"), inCheckout("/r", "/r"), inCheckout("/r", "/rx")]).toEqual([true, true, false]);
  });
});

describe("branchLabel", () => {
  it("reads a detached checkout as on worktree rows", () => {
    expect([branchLabel("HEAD"), branchLabel("main"), branchLabel(undefined)]).toEqual(["detached", "main", ""]);
  });
});

describe("midSplit", () => {
  it("leaves a short name whole and splits a long one before its last 10 characters", () => {
    expect(midSplit("main")).toBeNull();
    expect(midSplit("feat/stack-ab")).toBeNull();
    expect(midSplit("feature/an-exceptionally-long-branch-for-audit")).toEqual(["feature/an-exceptionally-long-branch", "-for-audit"]);
  });
});

describe("freeOf", () => {
  it("keeps the worktrees no running session is in: New session's Existing worktree list", () => {
    const ws = [
      { path: "/w/a", branch: "feat", main: false },
      { path: "/w/b", branch: "fix", main: false },
      { path: "/w/c", branch: "old", main: false },
    ];
    const sessions = [
      { cwd: "/w/a", state: "running" },
      { cwd: "/w/c", state: "exited" },
    ];
    expect(freeOf(ws, sessions).map((w) => w.path)).toEqual(["/w/b", "/w/c"]);
  });
  it("counts a session in a worktree's subfolder as using it", () => {
    const ws = [{ path: "/w/a", branch: "feat", main: false }];
    expect(freeOf(ws, [{ cwd: "/w/a/src", state: "running" }])).toEqual([]);
    expect(freeOf(ws, [{ cwd: "/w/ab", state: "running" }])).toEqual(ws);
  });
});
