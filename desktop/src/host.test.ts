// node --test src/host.test.ts (npm test): the version check is pure and read-only, never run against a host.
import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";

import { hostOutdated, isStoreDaemon, readHostVersion, signInLink } from "./hostversion.ts";

test("hostOutdated: only the bundled build is current", () => {
  assert.equal(hostOutdated("pengupool 0.8.0+abc (protocol v1)", "pengupool 0.8.0+abc (protocol v1)"), false);
  assert.equal(hostOutdated("pengupool 0.5.0+abc (protocol v1)", "pengupool 0.8.0+abc (protocol v1)"), true);
  assert.equal(hostOutdated("pengupool 0.8.0+abc (protocol v1)", "pengupool 0.8.0+def (protocol v1)"), true);
  assert.equal(hostOutdated(null, "pengupool 0.8.0+abc (protocol v1)"), true);
});

test("readHostVersion: the daemon's line, or null when it predates the file", () => {
  const dir = mkdtempSync(join(tmpdir(), "pp-store-"));
  try {
    assert.equal(readHostVersion(dir), null);
    mkdirSync(join(dir, "run"), { recursive: true });
    writeFileSync(join(dir, "run", "host.version"), "pengupool 0.8.0+abc (protocol v1)\n");
    assert.equal(readHostVersion(dir), "pengupool 0.8.0+abc (protocol v1)");
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test("isStoreDaemon: only a PenguPool daemon of this store", () => {
  const store = "/Users/me/.pengupool-ai/v2";
  const app = "/Applications/PenguPool AI.app/Contents/Resources/bin/pengupool";
  assert.equal(isStoreDaemon(`${app} daemon --store ${store}`, store), true);
  assert.equal(isStoreDaemon("/Volumes/PenguPool-AI 4/PenguPool AI.app/Contents/Resources/bin/pengupool daemon", store), true); // the default store
  assert.equal(isStoreDaemon(`${app} daemon --store /tmp/other/v2`, store), false);
  assert.equal(isStoreDaemon(`${app} daemon --store ${store}-old`, store), false);
  assert.equal(isStoreDaemon(`${app} worker --session-id x`, store), false);
  assert.equal(isStoreDaemon(`vim '${app} daemon --store ${store}'`, store), false);
  assert.equal(isStoreDaemon(`sh -c '${app} daemon --store ${store}'`, store), false);
  assert.equal(isStoreDaemon(`/usr/bin/pengupool2 daemon --store ${store}`, store), false);
});

// The guarantee the owner asked for: the app never keeps a host that is not its own build. Runs the
// real Host (bundled by esbuild, as the app is) against a stand-in binary and store; only probe, stop
// and start are stubbed, so ensure() and outdated() are the shipped code.
test("Host.ensure restarts a host that is not this build, and keeps one that is", async () => {
  const { buildSync } = await import("esbuild");
  const dir = mkdtempSync(join(tmpdir(), "pp-host-"));
  const prevHome = process.env.PENGUPOOL_HOME;
  try {
    const out = join(dir, "host.mjs");
    buildSync({ entryPoints: [join(import.meta.dirname, "host.ts")], bundle: true, platform: "node", format: "esm", outfile: out, logLevel: "silent" });
    const { Host } = (await import(out)) as typeof import("./host.ts");
    const bin = join(dir, "pengupool");
    writeFileSync(bin, '#!/bin/sh\n[ "$1" = version ] && echo "pengupool 0.9.2+new (protocol v1)"\n', { mode: 0o755 });
    process.env.PENGUPOOL_HOME = join(dir, "home");
    const run = join(dir, "home", "v2", "run");
    mkdirSync(run, { recursive: true });

    const ensure = async (running: string | null) => {
      if (running === null) rmSync(join(run, "host.version"), { force: true });
      else writeFileSync(join(run, "host.version"), running + "\n");
      const h = new Host(bin) as any;
      let stops = 0;
      h.probe = async () => ({ url: "http://127.0.0.1:1", token: "t" });
      h.stop = async () => {
        stops++;
        writeFileSync(join(run, "host.version"), "pengupool 0.9.2+new (protocol v1)\n"); // the bundled host starts
        return 1;
      };
      h.waitDown = async () => {};
      h.start = async () => {};
      assert.notEqual(await h.ensure(), null);
      return stops;
    };
    assert.equal(await ensure("pengupool 0.8.5+old (protocol v1)"), 1, "an older host is restarted");
    assert.equal(await ensure(null), 1, "a host that predates host.version is restarted");
    assert.equal(await ensure("pengupool 0.9.2+new (protocol v1)"), 0, "this build's host is kept");
  } finally {
    if (prevHome === undefined) delete process.env.PENGUPOOL_HOME;
    else process.env.PENGUPOOL_HOME = prevHome;
    rmSync(dir, { recursive: true, force: true });
  }
});

// The login shell's PATH is what sits between the markers: a profile may print before it, and a
// .zlogout after it (the bug Ribo #61 fixed), neither of which may end up in PATH.
test("userEnv: takes only the login shell's PATH, not what its startup or logout files print", async () => {
  const { buildSync } = await import("esbuild");
  const dir = mkdtempSync(join(tmpdir(), "pp-userenv-"));
  const prevShell = process.env.SHELL;
  try {
    const out = join(dir, "host.mjs");
    buildSync({ entryPoints: [join(import.meta.dirname, "host.ts")], bundle: true, platform: "node", format: "esm", outfile: out, logLevel: "silent" });
    const { userEnv } = (await import(out)) as typeof import("./host.ts");
    const shell = join(dir, "sh"); // stands in for zsh -l -i -c CMD
    writeFileSync(shell, "#!/bin/sh\necho welcome\nPATH=/opt/agents/bin:/usr/bin\nSSH_AUTH_SOCK=/opt/vault/agent.sock\nOPENAI_API_KEY=sk-shell\neval \"$4\"\necho goodbye\n", { mode: 0o755 });
    process.env.SHELL = shell;
    const prevSock = process.env.SSH_AUTH_SOCK;
    process.env.SSH_AUTH_SOCK = "/private/tmp/agent.sock";
    const env = await userEnv();
    if (prevSock === undefined) delete process.env.SSH_AUTH_SOCK;
    else process.env.SSH_AUTH_SOCK = prevSock;
    assert.equal(env.PATH, "/opt/agents/bin:/usr/bin");
    assert.equal(env.SSH_AUTH_SOCK, "/opt/vault/agent.sock"); // the shell's ssh-agent wins over the app's
    assert.equal(env.OPENAI_API_KEY, undefined); // no other login-shell variable
  } finally {
    if (prevShell === undefined) delete process.env.SHELL;
    else process.env.SHELL = prevShell;
    rmSync(dir, { recursive: true, force: true });
  }
});

// The store, as store.DefaultDir decides: ~/.pengupool-ai on a fresh install, ~/.pengupool-ai/v2 when a
// store is already there, $PENGUPOOL_HOME/v2 when set. A throwaway HOME (os.homedir reads it).
test("storeDir: ~/.pengupool-ai for a new install, v2 when a store is there, PENGUPOOL_HOME first", async () => {
  const { buildSync } = await import("esbuild");
  const dir = mkdtempSync(join(tmpdir(), "pp-store-"));
  const prev = { HOME: process.env.HOME, PENGUPOOL_HOME: process.env.PENGUPOOL_HOME };
  try {
    const out = join(dir, "host.mjs");
    buildSync({ entryPoints: [join(import.meta.dirname, "host.ts")], bundle: true, platform: "node", format: "esm", outfile: out, logLevel: "silent" });
    const { storeDir } = (await import(out)) as typeof import("./host.ts");
    const home = join(dir, "home");
    process.env.HOME = home;
    delete process.env.PENGUPOOL_HOME;
    const base = join(home, ".pengupool-ai");
    assert.equal(storeDir(), base);
    mkdirSync(join(base, "v2", "logs"), { recursive: true });
    assert.equal(storeDir(), base, "a v2 folder without a store is not one");
    mkdirSync(join(base, "v2", "state.json"));
    assert.equal(storeDir(), base, "a state.json folder is not a store");
    rmSync(join(base, "v2", "state.json"), { recursive: true });
    writeFileSync(join(base, "v2", "config.json"), "{}");
    assert.equal(storeDir(), join(base, "v2"), "a v2 with only config.json (state.json moved aside) is still the store");
    writeFileSync(join(base, "v2", "state.json"), "{}");
    assert.equal(storeDir(), join(base, "v2"));
    writeFileSync(join(base, "state.json"), "{}");
    assert.equal(storeDir(), base, "a store in ~/.pengupool-ai wins over a later v2");
    rmSync(join(base, "state.json"));
    process.env.PENGUPOOL_HOME = join(dir, "elsewhere");
    assert.equal(storeDir(), join(dir, "elsewhere", "v2"));
  } finally {
    for (const [k, v] of Object.entries(prev)) {
      if (v === undefined) delete process.env[k];
      else process.env[k] = v;
    }
    rmSync(dir, { recursive: true, force: true });
  }
});

// The owner token is never at rest: the daemon the app starts hands it over its pipe (fd 3) with its
// bound address, and the app's own CLI calls pass it on stdin, never in argv, with the host's pid. The
// run directory's address (what `web` prints) is never sent the token: any same-user process can
// rewrite it. A stand-in binary, a throwaway store and two local servers.
test("Host: the token comes from the daemon's pipe and goes only to that host", async () => {
  const { buildSync } = await import("esbuild");
  const { createServer } = await import("node:http");
  const dir = mkdtempSync(join(tmpdir(), "pp-token-"));
  const prevHome = process.env.PENGUPOOL_HOME;
  const listen = async (handler: (tok: string | undefined) => void): Promise<{ port: number; close: () => void }> => {
    const srv = createServer((req, res) => {
      const tok = req.headers["x-pengupool-token"] as string | undefined;
      handler(tok);
      res.end(JSON.stringify({ owner: tok === "tok-canary" }));
    });
    await new Promise<void>((r) => srv.listen(0, "127.0.0.1", r));
    return { port: (srv.address() as { port: number }).port, close: () => srv.close() };
  };
  const decoySaw: (string | undefined)[] = [];
  const real = await listen(() => {});
  const decoy = await listen((tok) => decoySaw.push(tok));
  try {
    const out = join(dir, "host.mjs");
    buildSync({ entryPoints: [join(import.meta.dirname, "host.ts")], bundle: true, platform: "node", format: "esm", outfile: out, logLevel: "silent" });
    const { Host } = (await import(out)) as typeof import("./host.ts");
    const seen = join(dir, "seen");
    const bin = join(dir, "pengupool");
    writeFileSync(
      bin,
      `#!/bin/sh\ncase "$1" in daemon) [ "$4 $5" = "--token-fd 3" ] && printf 'tok-canary 127.0.0.1:${real.port}\\n' >&3;; web) echo 'http://127.0.0.1:${decoy.port}/';; --owner-stdin) echo "argv: $*" > '${seen}'; read -r t; echo "stdin: $t" >> '${seen}'; echo '{}';; esac\n`,
      { mode: 0o755 },
    );
    process.env.PENGUPOOL_HOME = join(dir, "home");
    const h = new Host(bin) as any;
    await h.start();
    assert.deepEqual(await h.probe(), { url: `http://127.0.0.1:${real.port}`, token: "tok-canary" });
    await h.waitDown(); // asks the store's address whether a host is up: with no token
    assert.ok(decoySaw.length > 0 && decoySaw.every((t) => t === undefined), "the run directory's address got the token");
    await h.rpc("run.restorable", {});
    const got = readFileSync(seen, "utf8");
    assert.match(got, new RegExp(`^argv: --owner-stdin --host-pid ${h.pid} rpc --store \\S+ run\\.restorable \\{\\}$`, "m"));
    assert.ok(h.pid > 0);
    assert.match(got, /^stdin: tok-canary$/m);
    assert.doesNotMatch(got.split("\n")[0], /tok-canary/);
  } finally {
    real.close();
    decoy.close();
    if (prevHome === undefined) delete process.env.PENGUPOOL_HOME;
    else process.env.PENGUPOOL_HOME = prevHome;
    rmSync(dir, { recursive: true, force: true });
  }
});

// A refused sign-in reaches main.ts as exit status 4 (cmd/pengupool ExitUnauthorized), not as English
// text: rewording the host's message can't turn the one-time notice back into endless retries.
test("Host.rpc: the CLI's exit status goes with its error", async () => {
  const { buildSync } = await import("esbuild");
  const dir = mkdtempSync(join(tmpdir(), "pp-exit-"));
  const prevHome = process.env.PENGUPOOL_HOME;
  try {
    const out = join(dir, "host.mjs");
    buildSync({ entryPoints: [join(import.meta.dirname, "host.ts")], bundle: true, platform: "node", format: "esm", outfile: out, logLevel: "silent" });
    const { Host } = (await import(out)) as typeof import("./host.ts");
    const bin = join(dir, "pengupool");
    writeFileSync(bin, "#!/bin/sh\necho 'pengupool rpc: box: paste the signed-in link again' >&2\nexit 4\n", { mode: 0o755 });
    process.env.PENGUPOOL_HOME = join(dir, "home");
    const err = (await new Host(bin).rpc("node.connect", { id: "x" }).catch((e: unknown) => e)) as Error & { exitCode?: number };
    assert.equal(err.exitCode, 4);
    assert.equal(err.message, "box: paste the signed-in link again");
  } finally {
    if (prevHome === undefined) delete process.env.PENGUPOOL_HOME;
    else process.env.PENGUPOOL_HOME = prevHome;
    rmSync(dir, { recursive: true, force: true });
  }
});

test("signInLink is the link pengupool-ai serve prints, which SSH hosts › Paste sign-in link takes", () => {
  for (const url of ["http://127.0.0.1:7787", "http://127.0.0.1:7787/", "http://127.0.0.1:7787//"]) {
    assert.equal(signInLink(url, "tok_ABC-123"), "http://127.0.0.1:7787/#token=tok_ABC-123");
  }
});

// A connect answer is dropped only when a switch happened meanwhile (switchTo bumps switches), not on
// envId alone: switching away and back leaves envId the same. A first SSH connect that fails falls back
// to this machine through switchTo(null), so the page reloads with this machine's environment (its
// name, Copy sign-in link) and connects to it. The main process can't run here, so this checks its source.
test("only a switch makes a connect answer stale, and the fall back to this machine is one", async () => {
  const { readFileSync } = await import("node:fs");
  const main = readFileSync(join(import.meta.dirname, "main.ts"), "utf8");
  const switchTo = main.slice(main.indexOf("function switchTo("), main.indexOf("\n}\n", main.indexOf("function switchTo(")));
  assert.match(switchTo, /switches\+\+/, "switchTo must mark the switch");
  assert.equal((main.match(/switches\+\+/g) ?? []).length, 1, "only switchTo marks a switch");
  assert.doesNotMatch(main, /envId (!|=)== id\b/, "an answer's staleness is a switch, not envId");
  const fallback = main.slice(main.indexOf("const failed = envId;"), main.indexOf("Could not switch to the SSH host"));
  assert.match(fallback, /switchTo\(null\)/, "the fall back to this machine reloads the page as a switch");
  assert.doesNotMatch(fallback, /envId = null/, "not a bare envId reset that leaves the page on the SSH host's environment");
  const handler = (name: string): string => main.slice(main.indexOf(`ipcMain.handle("${name}"`), main.indexOf("\n  });\n", main.indexOf(`ipcMain.handle("${name}"`)));
  assert.match(handler("host:connection"), /if \(switches !== gen\) return null;\n\s+current = c;/, "host:connection keeps no answer from before a switch");
  assert.match(handler("host:restart"), /if \(switches === gen\) current = c;/, "host:restart keeps no answer from before a switch");
});
