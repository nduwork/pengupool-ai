import { describe, expect, it } from "vitest";

import { anyToRestart, restartActive, restartLabel, restartPlan, restartSummary, type RestartItem } from "./restartAll";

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
    expect(restartSummary([])).toBe("No agent session to restart.");
  });
  it("sees whether an agent session of this Mac is on the map, running or stopped", () => {
    expect(anyToRestart([], agent, "here")).toBe(false);
    expect(anyToRestart([{ id: "a", state: "running", harness: "shell" }], agent, "here")).toBe(false);
    expect(anyToRestart([{ id: "b", state: "exited", harness: "claude" }], agent, "here")).toBe(true);
    expect(anyToRestart([{ id: "l", state: "lost", harness: "claude" }], agent, "here")).toBe(true);
    expect(anyToRestart([{ id: "c", state: "running", harness: "codex", node_id: "here" }], agent, "here")).toBe(true);
    expect(anyToRestart([{ id: "r", state: "exited", harness: "codex", node_id: "ssh-box" }], agent, "here")).toBe(false);
  });
  it("plans the agents, running or stopped, marking the busy running ones", () => {
    const plan = restartPlan(
      [
        { id: "1", state: "running", harness: "claude", status: "idle" },
        { id: "2", state: "running", harness: "codex", status: "working" },
        { id: "3", state: "running", harness: "claude", status: "approval" },
        { id: "4", state: "running", harness: "omp", status: "starting" },
        { id: "5", state: "exited", harness: "claude", status: "ended" },
        { id: "6", state: "running", harness: "shell", status: "idle" },
        { id: "7", state: "running", harness: "claude", status: "idle", node_id: "ssh-box" },
        { id: "8", state: "lost", harness: "codex", status: "working" },
      ],
      agent,
      "here",
    );
    expect(plan.map((e) => [e.s.id, e.waits])).toEqual([["1", false], ["2", true], ["3", true], ["4", true], ["5", false], ["8", false]]);
  });
});
