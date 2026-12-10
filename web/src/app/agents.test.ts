import { describe, expect, it } from "vitest";

import { CLAUDE_OLLAMA, checkFailed, choosePick, harnessLabel, memberPick, pickHint, pickReady, launchAgent, parentPick, pickable, AGENTS, type Found } from "./ctx";

const yes = { version: "1.0" };
const no = { version: "", error: "harness_unavailable: not on PATH" };
const ollama = { version: "/opt/homebrew/bin/ollama", model: "qwen3-coder" };

describe("the agent list (New session, Start with a helper, adding a member or helper)", () => {
  it("offers installed agents only, Claude Code (Ollama) right after Claude Code", () => {
    const found: Found = { claude: yes, codex: yes, pi: no, omp: yes, ollama };
    expect(pickable(found).map((o) => o.value)).toEqual(["claude", CLAUDE_OLLAMA, "codex", "omp"]);
  });
  it("Claude Code (Ollama) needs Claude Code and the ollama CLI; without a model it shows why, disabled", () => {
    expect(pickable({ codex: yes, ollama }).map((o) => o.value)).toEqual(["codex"]);
    expect(pickable({ claude: yes, ollama: { version: "", error: "needs the ollama CLI" } }).map((o) => o.value)).toEqual(["claude"]);
    const noModel = pickable({ claude: yes, ollama: { version: "/x/ollama", error: "Ollama does not have glm: run ollama pull glm" } });
    expect(noModel.find((o) => o.value === CLAUDE_OLLAMA)?.disabled).toContain("ollama pull glm");
    expect(choosePick(noModel, CLAUDE_OLLAMA, true)).toBe("claude"); // what is shown can start
  });
  it("a member or helper may run on Claude Code (Ollama) when it may run on Claude Code", () => {
    const found: Found = { claude: yes, codex: yes, ollama };
    expect(pickable(found, AGENTS.filter((a) => a.id === "claude")).map((o) => o.value)).toEqual(["claude", CLAUDE_OLLAMA]);
    expect(pickable(found, AGENTS.filter((a) => a.id === "codex")).map((o) => o.value)).toEqual(["codex"]); // a helper that needs Codex
    const noModel = pickable({ claude: yes, ollama: { version: "/x/ollama", error: "run ollama pull glm" } }, AGENTS.filter((a) => a.id === "claude"));
    expect(choosePick(noModel, CLAUDE_OLLAMA, false)).toBe("claude"); // a helper whose default can't start shows one that can
  });
  it("says what the pick runs on, and why Claude Code (Ollama) can't start", () => {
    const found: Found = { claude: yes, ollama };
    expect(pickHint(pickable(found), found, CLAUDE_OLLAMA)).toBe("Anthropic's coding agent · 1.0 · through Ollama on qwen3-coder");
    const off: Found = { claude: yes, ollama: { version: "/x/ollama", error: "run ollama pull glm" } };
    expect(pickHint(pickable(off), off, "claude")).toBe("Anthropic's coding agent · 1.0 · Claude Code (Ollama): run ollama pull glm");
  });
  it("a member starts through Ollama when the member it joins runs there, or that is the default", () => {
    expect(memberPick("claude", true)).toBe(CLAUDE_OLLAMA);
    expect(memberPick("claude", false)).toBe("claude");
    expect(memberPick("codex", true)).toBe("codex"); // a helper that prefers another agent keeps it
  });
  it("names a session on Claude Code through Ollama as Claude Code (Ollama)", () => {
    expect(harnessLabel("claude", "ollama")).toBe("Claude Code (Ollama)");
    expect(harnessLabel("claude")).toBe("Claude Code");
    expect(harnessLabel("codex", "ollama")).toBe("Codex");
    expect(harnessLabel("claude", "ollama", true)).toBe("Claude/Ollama"); // fits a map card
  });
  it("never offers a hidden agent, even when installed", () => {
    expect(pickable({ claude: yes, copilot: yes, gemini: yes }).map((o) => o.value)).toEqual(["claude"]);
  });
  it("offers nothing until the install check answers", () => {
    expect(pickable(null)).toEqual([]);
  });
  it("a failed install check blocks nothing", () => {
    expect(pickable(checkFailed()).map((o) => o.value)).toEqual(["claude", CLAUDE_OLLAMA, "grok", "codex", "pi", "omp"]);
  });
  it("launches Claude Code (Ollama) as Claude via Ollama, on Ollama's model", () => {
    expect(launchAgent(CLAUDE_OLLAMA)).toEqual({ harness: "claude", via: "ollama" });
  });
  it("launches every agent on its own default model: no model is sent", () => {
    for (const a of ["claude", "grok", "codex", "pi", "omp", "shell"]) expect(launchAgent(a)).toEqual({ harness: a });
  });
  it("a child starts on its parent's agent, through Ollama when its parent was", () => {
    expect(parentPick({ harness: "claude", via: "ollama" })).toBe(CLAUDE_OLLAMA);
    expect(parentPick({ harness: "codex" })).toBe("codex");
    expect(parentPick({ harness: "shell" })).toBeUndefined();
  });
  it("the Ollama default beats a pick that is not offered", () => {
    const options = pickable({ claude: yes, codex: yes, ollama });
    expect(choosePick(options, "", true)).toBe(CLAUDE_OLLAMA);
    expect(choosePick(options, "gone", true)).toBe(CLAUDE_OLLAMA);
    expect(choosePick(options, "codex", true)).toBe("codex");
    expect(choosePick(options, "", false)).toBe("claude");
    expect(choosePick(pickable({ codex: yes, ollama }), "", true)).toBe("codex"); // Claude Code is not installed
  });
  it("waits for both the install check and the settings", () => {
    expect(pickReady({ claude: yes }, false)).toBe(false);
    expect(pickReady(null, true)).toBe(false);
    expect(pickReady({ claude: yes }, true)).toBe(true);
  });
});
