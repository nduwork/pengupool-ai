// A reply to one of this page's requests goes to that request alone: an attached terminal, which
// listens for errors on the same connection, must not take a request's error for its own.
import { describe, expect, it, vi } from "vitest";

import { T, type ControlMessage } from "../protocol/control";
import { HEADER_SIZE } from "../protocol/frame";
import { Connection } from "./connection";

describe("Connection.request", () => {
  it("delivers its reply only to the request", async () => {
    vi.stubGlobal("WebSocket", { OPEN: 1 });
    vi.stubGlobal("window", { setTimeout, clearTimeout });
    const c = new Connection();
    const sent: Uint8Array[] = [];
    // A socket that is open and records what is sent.
    const internals = c as unknown as { ws: unknown; dispatchControl(m: ControlMessage): void };
    internals.ws = { readyState: 1, send: (b: Uint8Array) => sent.push(b) };
    const seen: ControlMessage[] = [];
    c.onControl((m) => seen.push(m));
    const p = c.request("repo.checkout", { path: "/r", branch: "x" });
    // Answer the request with an error under its id.
    const { id } = JSON.parse(new TextDecoder().decode(sent[0].subarray(HEADER_SIZE))) as { id: string }; // the request's id
    internals.dispatchControl({ type: T.Error, id, code: "conflict", message: "git switch: error: no" } as ControlMessage);
    await expect(p).rejects.toThrow("git switch: error: no");
    expect(seen).toEqual([]);
    // A message that answers no request still reaches the listeners.
    internals.dispatchControl({ type: T.Error, id: "other", code: "not_found", message: "x" } as ControlMessage);
    expect(seen).toHaveLength(1);
    expect(sent).toHaveLength(1);
    vi.unstubAllGlobals();
  });
});

describe("Connection reconnect", () => {
  it("asks refresh for the address and token before retrying, never the old one blindly", async () => {
    vi.stubGlobal("WebSocket", { OPEN: 1 });
    vi.stubGlobal("window", { setTimeout, clearTimeout });
    const c = new Connection({ baseURL: "http://127.0.0.1:1", token: "old" });
    const internals = c as unknown as { reconnect(): Promise<void>; probeUnauthorized(): Promise<boolean>; open(): void; opts: { baseURL: string; token: string }; timer: unknown };
    const probed: string[] = [];
    internals.probeUnauthorized = async () => (probed.push(`${internals.opts.baseURL} ${internals.opts.token}`), false);
    internals.open = () => {};
    c.refresh = async () => ({ url: "http://127.0.0.1:2", token: "new" });
    await internals.reconnect();
    expect(probed).toEqual(["http://127.0.0.1:2 new"]);
    // Not reachable now: nothing is sent anywhere, and it tries again later.
    c.refresh = async () => null;
    await internals.reconnect();
    expect(probed).toHaveLength(1);
    expect(internals.timer).toBeDefined();
    c.stop();
    vi.unstubAllGlobals();
  });
});
