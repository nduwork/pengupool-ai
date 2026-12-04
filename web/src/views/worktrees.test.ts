import { describe, expect, it } from "vitest";

import { branchLabel, branchesInUse, cardBranch, cardPlace, checkoutOf, freeOf, gitReason, inCheckout, midSplit } from "./worktrees";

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
  it("lets a helper share a worktree: it does not write there", () => {
    const ws = [{ path: "/w/a", branch: "feat", main: false }];
    expect(freeOf(ws, [{ cwd: "/w/a", state: "running", skill_id: "sk-rev" }])).toEqual(ws);
  });
  it("counts a session in a worktree's subfolder as using it", () => {
    const ws = [{ path: "/w/a", branch: "feat", main: false }];
    expect(freeOf(ws, [{ cwd: "/w/a/src", state: "running" }])).toEqual([]);
    expect(freeOf(ws, [{ cwd: "/w/ab", state: "running" }])).toEqual(ws);
  });
});

describe("gitReason", () => {
  it("keeps the lines that say why a push failed, without the transport prefix", () => {
    const e = new Error("conflict: git push to origin/feat: To /tmp/origin.git\n!\trefs/heads/feat:refs/heads/feat\t[remote rejected] (pre-receive hook declined)\nremote: no pushes today\nDone; nothing was changed");
    expect(gitReason(e)).toBe("!\trefs/heads/feat:refs/heads/feat\t[remote rejected] (pre-receive hook declined) remote: no pushes today Done; nothing was changed");
  });
  it("leaves git's hints out and keeps the rejected line", () => {
    const e = new Error("conflict: git push to origin/feat: To /tmp/o.git\n! [rejected] feat -> feat (fetch first)\nerror: failed to push some refs to '/tmp/o.git'\nhint: Updates were rejected because the remote contains work\nhint: that you do not have locally.");
    expect(gitReason(e)).toBe("! [rejected] feat -> feat (fetch first) error: failed to push some refs to '/tmp/o.git'");
  });
  it("falls back to the message itself", () => {
    expect(gitReason(new Error("conflict: busy is working in wt, and two sessions that write must not share a folder"))).toBe("busy is working in wt, and two sessions that write must not share a folder");
  });
});

describe("cardBranch", () => {
  it("shows no branch for a helper, keyed on its skill", () => {
    expect(cardBranch({ branch: "main", skill_id: "sk1" })).toBe("");
    expect(cardBranch({ branch: "HEAD", skill_id: "sk1" })).toBe("");
    expect(cardBranch({ branch: "main", skill_id: "" })).toBe("main");
    expect(cardBranch({ branch: "HEAD" })).toBe("detached");
  });
});

describe("cardPlace", () => {
  const names = (id: string): string => (id === "sk1" ? "reviewer" : "");
  it("shows a helper's agent name in place of its folder, keyed on its skill", () => {
    expect(cardPlace({ cwd: "/s/tmp/01abc", skill_id: "sk1" }, names)).toBe("reviewer");
    expect(cardPlace({ cwd: "/repos/app", skill_id: "" }, names)).toBe("app");
    expect(cardPlace({ cwd: "/repos/app" }, names)).toBe("app");
    expect(cardPlace({ cwd: "/s/tmp/01abc", skill_id: "gone" }, names)).toBe("helper removed");
  });
});
