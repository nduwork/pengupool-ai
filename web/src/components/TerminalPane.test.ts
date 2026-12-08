import { describe, expect, it } from "vitest";
import { Terminal } from "@xterm/xterm";

import { AttachSession } from "../client/attach";
import { T, type ControlMessage } from "../protocol/control";
import { FrameType } from "../protocol/frame";

import { COPY_BLOCKED, deliverCopy, isShiftEnter, macOptionKeys, oncePerAttach, openLink, osc52Handler, osc52Text, shellQuote, shiftEnter, terminalSink } from "./TerminalPane";

describe("openLink", () => {
  it("hands a link to the desktop app's openExternal, else opens a new tab with no opener", () => {
    const sent: string[] = [];
    const opened: string[][] = [];
    openLink("https://example.com/a", { openExternal: (u) => sent.push(u) }, (...a) => opened.push(a));
    expect(sent).toEqual(["https://example.com/a"]);
    expect(opened).toEqual([]);
    openLink("https://example.com/b", undefined, (...a) => opened.push(a));
    expect(opened).toEqual([["https://example.com/b", "_blank", "noopener"]]);
  });
});

describe("shellQuote", () => {
  it("escapes what a shell would split or expand, as Terminal.app does", () => {
    expect(shellQuote("/Users/me/a-b_c.v2/file.png")).toBe("/Users/me/a-b_c.v2/file.png");
    expect(shellQuote("/Users/me/My Shots/it's (1).png")).toBe("/Users/me/My\\ Shots/it\\'s\\ \\(1\\).png");
    expect(shellQuote("/tmp/$x&y;z")).toBe("/tmp/\\$x\\&y\\;z");
  });
});

describe("oncePerAttach", () => {
  it("claims when the attach becomes usable, not again on the snapshot another client's resize sends", () => {
    let n = 0;
    const on = oncePerAttach(() => n++);
    for (const st of ["attaching", "snapshot", "live", "snapshot", "live", "snapshot", "live"] as const) on(st);
    expect(n).toBe(1);
    // A reconnect is a fresh attach and may claim once more.
    for (const st of ["detached", "attaching", "replay", "live"] as const) on(st);
    expect(n).toBe(2);
  });
});

describe("isShiftEnter", () => {
  const k = { key: "Enter", shiftKey: false, ctrlKey: false, altKey: false, metaKey: false };
  it("catches Shift+Enter only; Enter and other chords pass through to xterm", () => {
    expect(isShiftEnter({ ...k, shiftKey: true })).toBe(true);
    expect(isShiftEnter(k)).toBe(false);
    expect(isShiftEnter({ ...k, shiftKey: true, metaKey: true })).toBe(false);
    expect(isShiftEnter({ ...k, key: "a", shiftKey: true })).toBe(false);
  });
});

describe("shiftEnter", () => {
  it("types Ctrl+J for pi, whose input submits on ESC CR, and ESC CR for every other harness", () => {
    expect(shiftEnter("pi")).toBe("\n");
    for (const h of ["claude", "grok", "codex", "omp", "copilot", "gemini", "shell", "custom", undefined]) expect(shiftEnter(h)).toBe("\x1b\r");
  });
});

describe("macOptionKeys", () => {
  it("keeps Option as Meta for keys and lets Option-drag select over an agent's mouse mode", () => {
    expect(macOptionKeys).toEqual({ macOptionIsMeta: true, macOptionClickForcesSelection: true });
  });
});

describe("osc52Text", () => {
  it("decodes a clipboard write, UTF-8 included", () => {
    expect(osc52Text("c;" + btoa("hello world"))).toBe("hello world");
    expect(osc52Text(";" + btoa(String.fromCharCode(...new TextEncoder().encode("héllo ✓"))))).toBe("héllo ✓");
  });
  it("never answers a read query, and ignores empty or broken payloads", () => {
    expect(osc52Text("c;?")).toBeUndefined();
    expect(osc52Text("c;")).toBeUndefined();
    expect(osc52Text("c")).toBeUndefined();
    expect(osc52Text("c;not base64!")).toBeUndefined();
  });
});

describe("osc52Handler", () => {
  it("writes a decoded copy to the clipboard while live, and consumes every OSC 52", () => {
    const writes: string[] = [];
    let live = true;
    const h = osc52Handler(() => live, (t) => writes.push(t));
    expect(h("c;" + btoa("copied"))).toBe(true);
    expect(h("c;?")).toBe(true); // read query: consumed, not answered, no write
    live = false;
    expect(h("c;" + btoa("replayed"))).toBe(true);
    expect(writes).toEqual(["copied"]);
  });
});

describe("OSC 52 through a real attach and xterm.js", () => {
  it("does not copy what a replay redraws, though xterm.js parses it after the session is live; copies what follows", async () => {
    const term = new Terminal({ allowProposedApi: true });
    const replaying = { n: 0 };
    const copied: string[] = [];
    term.parser.registerOscHandler(52, osc52Handler(() => replaying.n === 0, (t) => copied.push(t)));
    const session = new AttachSession({
      sessionId: "s",
      channel: 1,
      sink: terminalSink(term, replaying),
      send: () => true,
      sendFrame: () => true,
      events: { state: () => {}, error: () => {}, exit: () => {} },
    });
    const output = (seq: number, text: string): number => {
      const payload = new TextEncoder().encode(text);
      session.handleFrame({ header: { type: FrameType.Output, channel: 1, seq: BigInt(seq), length: payload.length }, payload });
      return seq + payload.length;
    };
    const osc = (s: string): string => `\x1b]52;c;${btoa(s)}\x07`;

    session.attach();
    const old = osc("old copy");
    session.handleControl({ id: "r", type: T.SessionAttached, mode: "replay", generation: 1, cols: 80, rows: 24, offset: 0, end: old.length } as ControlMessage);
    const next = output(0, old); // ring bytes up to `end`: replay
    expect(session.attachState).toBe("live"); // already live before xterm.js parses the replayed copy
    output(next, osc("new copy"));
    await new Promise<void>((r) => term.write("", r));
    expect(copied).toEqual(["new copy"]);
    term.dispose();
  });
});

describe("deliverCopy", () => {
  it("writes the copy, and says so when the browser has no clipboard or refuses the write", async () => {
    const written: string[] = [];
    const failed: string[] = [];
    await deliverCopy("a", { writeText: async (t) => void written.push(t) }, (m) => failed.push(m));
    expect(written).toEqual(["a"]);
    expect(failed).toEqual([]);
    await deliverCopy("b", undefined, (m) => failed.push(m)); // plain HTTP
    await deliverCopy("c", { writeText: () => Promise.reject(new DOMException("not allowed", "NotAllowedError")) }, (m) => failed.push(m)); // Safari, Firefox
    expect(failed).toEqual([COPY_BLOCKED, COPY_BLOCKED]);
  });
});

describe("terminalSink", () => {
  it("does not count a replayed write xterm.js refused, so OSC 52 is not held off", () => {
    const replaying = { n: 0 };
    const sink = terminalSink({ write: () => { throw new Error("write data discarded"); }, reset: () => {} }, replaying);
    expect(() => sink.write(new Uint8Array([1]), true)).toThrow();
    expect(replaying.n).toBe(0);
  });
});

describe("terminalSink after user input", () => {
  it("skips a replayed copy that xterm.js parses synchronously, as it does right after a key press", async () => {
    const term = new Terminal({ allowProposedApi: true });
    const replaying = { n: 0 };
    const copied: string[] = [];
    term.parser.registerOscHandler(52, osc52Handler(() => replaying.n === 0, (t) => copied.push(t)));
    term.input("x", true);
    terminalSink(term, replaying).write(new TextEncoder().encode(`old \x1b]52;c;${btoa("replayed")}\x07`), true);
    await new Promise<void>((r) => term.write("", r));
    expect(copied).toEqual([]);
    expect(replaying.n).toBe(0);
    term.dispose();
  });
});
