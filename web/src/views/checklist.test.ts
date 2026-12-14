import { describe, expect, it } from "vitest";

import { stepsOf } from "./checklist";

describe("stepsOf", () => {
  it("detects each step from the setup, with its value or why it matters", () => {
    const none = stepsOf({ git: "", mac: true, agent: "", decision: "", permissions: "", github: "", ghCli: false });
    expect(none.map((x) => x.id)).toEqual(["git", "agent", "decision", "permissions", "github"]);
    expect(none.map((x) => x.done)).toEqual([false, false, false, false, false]);
    expect(none.map((x) => x.detail)).toEqual([
      "macOS will ask to install its Command Line Tools",
      "No agent installed",
      "Required for memory and triage",
      "Not decided",
      "Install the GitHub CLI, then sign in",
    ]);
    const set = stepsOf({ git: "Installed", mac: true, agent: "Codex 0.166.0", decision: "Local hosted · tev1:0.8b", permissions: "off", github: "octocat", ghCli: true });
    expect(set.map((x) => x.done)).toEqual([true, true, true, true, true]);
    expect(set.map((x) => x.detail)).toEqual(["Installed", "Codex 0.166.0", "Local hosted · tev1:0.8b", "Asking each time", "octocat"]);
  });
  it("names the Mac's dialog only on a Mac, and asks to sign in once gh is there", () => {
    const linux = stepsOf({ git: "", mac: false, agent: "", decision: "", permissions: "", github: "", ghCli: true });
    expect(linux[0].detail).toBe("Not installed");
    expect(linux[4]).toMatchObject({ detail: "For clones, pull requests, sync and updates", action: "Sign in", section: "github" });
  });
  it("shows GitHub as still checking, not done, while gh answers", () => {
    const waiting = stepsOf({ git: "Installed", mac: true, agent: "Codex", decision: "x", permissions: "off", github: null, ghCli: true });
    expect(waiting[4]).toMatchObject({ done: false, detail: "Checking…" });
  });
});
