import { describe, expect, it } from "vitest";

import { branchLabel, branchesInUse, checkoutOf, inCheckout, midSplit } from "./worktrees";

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
