import { describe, expect, it } from "vitest";

import { agentsRestartable, agentsRunning, restartActive, restartLabel, restartPlan, restartSummary, signalExit, type RestartItem } from "./restartAll";

const item = (state: string): RestartItem => ({ session_id: state, name: state, harness: "claude", state });
const agent = (s: { harness?: string }): boolean => s.harness !== "shell";

describe("restartAll", () => {
  it("labels each state", () => {
    expect(restartLabel("resumed")).toEqual({ label: "resumed", tone: "success" });
    expect(restartLabel("fresh").label).toBe("restarted fresh");
    expect(restartLabel("queued").label).toBe("waits its turn");
    expect(restartLabel("queued", true).label).toBe("waits for its turn to end");
    expect(restartLabel("failed").tone).toBe("danger");
  });
  it("is active while something is queued or restarting", () => {
    expect(restartActive([item("resumed"), item("queued")])).toBe(true);
    expect(restartActive([item("restarting")])).toBe(true);
    expect(restartActive(["resumed", "fresh", "failed", "cancelled"].map(item))).toBe(false);
  });
  it("sums up a run", () => {
    expect(restartSummary(["queued", "resumed", "fresh", "resumed"].map(item))).toBe("2 resumed · 1 restarted fresh · 1 waiting");
    expect(restartSummary([])).toBe("No agent session can be restarted.");
  });
  it("sees whether an agent session runs", () => {
    expect(agentsRunning([], agent, "here")).toBe(false);
    expect(agentsRunning([{ id: "a", state: "running", harness: "shell" }, { id: "b", state: "exited", harness: "claude" }], agent, "here")).toBe(false);
    expect(agentsRunning([{ id: "c", state: "running", harness: "codex" }], agent, "here")).toBe(true);
    expect(agentsRunning([{ id: "c", state: "running", harness: "codex", node_id: "here" }], agent, "here")).toBe(true);
    expect(agentsRunning([{ id: "r", state: "running", harness: "codex", node_id: "ssh-box" }], agent, "here")).toBe(false);
  });
  it("treats a shutdown exit as restartable", () => {
    expect(signalExit({ state: "lost" })).toBe(true);
    expect(signalExit({ state: "exited", exit_code: 143 })).toBe(true);
    expect(signalExit({ state: "exited" })).toBe(true);
    expect(signalExit({ state: "exited", exit_code: 0 })).toBe(false);
    expect(signalExit({ state: "exited", exit_code: 1 })).toBe(false);
    expect(agentsRestartable([{ id: "b", state: "exited", harness: "claude", exit_code: 143 }], agent, "here")).toBe(true);
    expect(agentsRestartable([{ id: "b", state: "exited", harness: "claude", exit_code: 0 }], agent, "here")).toBe(false);
  });
  it("plans running agents and shutdown exits, marking the busy ones", () => {
    const plan = restartPlan(
      [
        { id: "1", state: "running", harness: "claude", status: "idle" },
        { id: "2", state: "running", harness: "codex", status: "working" },
        { id: "3", state: "running", harness: "claude", status: "approval" },
        { id: "4", state: "running", harness: "omp", status: "starting" },
        { id: "5", state: "exited", harness: "claude", status: "ended", exit_code: 0 },
        { id: "6", state: "running", harness: "shell", status: "idle" },
        { id: "7", state: "running", harness: "claude", status: "idle", node_id: "ssh-box" },
        { id: "8", state: "exited", harness: "claude", status: "ended", exit_code: 143 },
        { id: "9", state: "lost", harness: "grok" },
        { id: "10", state: "exited", harness: "pi", status: "ended", exit_code: 1 },
      ],
      agent,
      "here",
    );
    expect(plan.map((e) => [e.s.id, e.waits])).toEqual([["1", false], ["2", true], ["3", true], ["4", true], ["8", false], ["9", false]]);
  });
});
