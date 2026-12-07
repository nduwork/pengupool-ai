// The PenguPool host (the Go daemon) as the desktop app sees it: find the running one for this
// store when it is this build (restart it when it is not: after an update installed by hand the
// old daemon still runs, and the new renderer asks it for requests it does not know), or start
// the bundled binary with the user's login-shell PATH. The host is never tied to the app's
// lifetime: quitting the app leaves it, and every session, running.
//
// The owner token is never at rest: the daemon this app starts writes it once to an inherited pipe
// (--token-fd 3) and the app keeps it in memory. A host the app did not start (or started before it
// was relaunched) is replaced by one it starts, so the app always holds its host's token; the app's
// own CLI calls pass it on stdin (--owner-stdin), never in argv or the environment.
import { execFile, spawn, type ExecFileException } from "node:child_process";
import { chmodSync, existsSync, mkdirSync, openSync, readFileSync, statSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";
import type { Readable } from "node:stream";

import { hostOutdated, isStoreDaemon, readHostVersion } from "./hostversion";

export interface HostConnection {
  url: string;
  token: string;
}

/** An environment the app can work in: this machine, or an SSH host set up in Settings. */
export interface Environment {
  id: string;
  name: string;
  kind: string; // local | ssh
  address?: string;
  status: string;
  reason?: string;
}

/** The store, decided as store.DefaultDir does (internal/store/store.go): $PENGUPOOL_HOME/v2 when set;
 * else ~/.pengupool-ai when a store is there; else ~/.pengupool-ai/v2 when a store is there; else
 * ~/.pengupool-ai. A store: any of state.json, state.json.bak or config.json, as files. */
export function storeDir(): string {
  const home = process.env.PENGUPOOL_HOME;
  if (home !== undefined && home !== "") return join(home, "v2");
  const base = join(homedir(), ".pengupool-ai");
  const holds = (d: string): boolean => ["state.json", "state.json.bak", "config.json"].some((f) => statSync(join(d, f), { throwIfNoEntry: false })?.isFile() === true);
  return !holds(base) && holds(join(base, "v2")) ? join(base, "v2") : base;
}

function run(file: string, args: string[], env: NodeJS.ProcessEnv, timeoutMs: number): Promise<string | null> {
  return new Promise((resolve) => {
    execFile(file, args, { env, timeout: timeoutMs }, (err, stdout) => resolve(err === null ? stdout.trim() : null));
  });
}

let loginEnv: NodeJS.ProcessEnv | undefined;

/** The user's login-shell PATH, so claude, omp, git and ssh resolve as in their terminal. Only PATH and SSH_AUTH_SOCK
 * come from the login shell: its other variables (an exported API key, say) are not forwarded, so the host starts
 * with a clean environment and an env: key is for a host the owner starts. The shell's SSH_AUTH_SOCK (1Password's
 * agent, say) wins over the app's own, so the owner's ssh-agent works for SSH hosts. */
export async function userEnv(): Promise<NodeJS.ProcessEnv> {
  if (loginEnv !== undefined) return loginEnv;
  const env: NodeJS.ProcessEnv = { ...process.env };
  const shell = env.SHELL ?? "/bin/zsh";
  // A cold first launch (after an update, say) can be slow to run the shell's startup files.
  const out = await run(shell, ["-l", "-i", "-c", 'printf "__PATH__%s__END____SOCK__%s__END__" "$PATH" "$SSH_AUTH_SOCK"'], env, 20000);
  const path = out?.match(/.*__PATH__(.*?)__END__/s)?.[1]; // the last marker, as build-app.sh's sed takes; a .zlogout may print after it
  const found = path !== undefined && path !== "";
  if (found) env.PATH = path;
  // The ssh-agent the terminal uses (a socket path, not a secret), so SSH hosts log in with its keys;
  // launchd's own is kept when the shell sets none. No other login-shell variable is passed.
  const sock = out?.match(/.*__SOCK__(.*?)__END__/s)?.[1];
  if (sock !== undefined && sock !== "") env.SSH_AUTH_SOCK = sock;
  // Never leak Electron's own variables into agents.
  delete env.ELECTRON_RUN_AS_NODE;
  delete env.ELECTRON_NO_ATTACH_CONSOLE;
  env.PENGUPOOL_APP = "desktop";
  // A failed lookup is tried again at the next start (Restart host), not kept for the app's life;
  // meanwhile the host adds the usual install folders to the bare PATH itself.
  if (found) loginEnv = env;
  return env;
}

export class Host {
  constructor(private readonly binary: string) {}

  /** The owner token of the host this app started, from its pipe; in memory only. */
  private token: string | null = null;
  /** That host's address and process id, from the same pipe and spawn: the token goes nowhere else. The
   * run directory's address file and socket are any same-user process's to replace, so neither is
   * trusted with the token. */
  private addr: string | null = null;
  private pid = 0;

  get cli(): string {
    return this.binary;
  }

  /** Whether a host answers at the address the store names (the run directory's file): sent no token. */
  private async alive(): Promise<boolean> {
    const out = await run(this.binary, ["web", "--store", storeDir()], process.env, 3000);
    if (out === null) return false;
    try {
      return (await fetch(`${new URL(out).origin}/api/healthz`, { signal: AbortSignal.timeout(1500) })).ok;
    } catch {
      return false;
    }
  }

  /** The host this app started, if it answers at the address it handed over and takes its token. */
  async probe(): Promise<HostConnection | null> {
    if (this.token === null || this.addr === null) return null;
    const url = `http://${this.addr}`;
    try {
      const res = await fetch(`${url}/api/healthz`, { headers: { "X-PenguPool-Token": this.token }, signal: AbortSignal.timeout(1500) });
      if (!res.ok || ((await res.json()) as { owner?: boolean }).owner !== true) return null;
    } catch {
      return null;
    }
    return { url, token: this.token };
  }

  /** Starts the host detached from the app; its output goes to logs/daemon.log. */
  async start(): Promise<void> {
    const dir = storeDir();
    // Private to the owner: mode only applies to what is created now, so tighten existing ones too.
    mkdirSync(join(dir, "logs"), { recursive: true, mode: 0o700 });
    const logPath = join(dir, "logs", "daemon.log");
    const log = openSync(logPath, "a", 0o600);
    for (const [p, m] of [[dir, 0o700], [join(dir, "logs"), 0o700], [logPath, 0o600]] as const) {
      try {
        chmodSync(p, m);
      } catch {
        // best effort: the host tightens the store again when it opens it
      }
    }
    this.token = this.addr = null;
    const child = spawn(this.binary, ["daemon", "--store", dir, "--token-fd", "3"], {
      env: await userEnv(),
      detached: true,
      stdio: ["ignore", log, log, "pipe"],
    });
    child.unref();
    this.pid = child.pid ?? 0;
    // The daemon writes the token and its bound address once, then closes its end; one that cannot start closes it unwritten.
    // Node's "pipe" is a Unix socketpair, which another process can't reopen through /proc/<pid>/fd.
    const pipe = child.stdio[3] as Readable;
    const line = await new Promise<string | null>((resolve) => {
      let buf = "";
      const done = (t: string | null): void => {
        clearTimeout(timer);
        pipe.destroy();
        resolve(t !== null && t !== "" ? t : null);
      };
      const timer = setTimeout(() => done(null), 20_000);
      pipe.on("data", (b: Buffer) => {
        buf += b.toString();
        const i = buf.indexOf("\n");
        if (i >= 0) done(buf.slice(0, i).trim());
      });
      pipe.on("end", () => done(null));
      pipe.on("error", () => done(null));
    });
    const [token, addr] = (line ?? "").split(" ");
    if (token && addr && /^127\.0\.0\.1:\d+$/.test(addr)) [this.token, this.addr] = [token, addr];
  }

  /**
   * Finds the host or starts it, waiting up to 20 s for its health check. A running host that is
   * not this build is restarted once, so the renderer never talks to requests the host does not
   * know; sessions keep running across the restart. A host of this store that holds its lock but
   * does not answer (one run from a disk image since ejected cannot load its own code) is stopped
   * first, or the new one could never take the lock: only after a second miss 3 s later, so a host
   * that is slow or still starting is left to answer. One ensure runs at a time; a second caller
   * gets the first one's answer instead of stopping the host it is starting. A host that answers
   * but not to the token this app holds (none yet after a relaunch) is replaced by one this app starts.
   */
  ensure(): Promise<HostConnection | null> {
    this.pending ??= this.ensureOnce().finally(() => (this.pending = undefined));
    return this.pending;
  }

  private pending?: Promise<HostConnection | null>;

  private async ensureOnce(retried = false): Promise<HostConnection | null> {
    let found = await this.probe();
    if (found === null) {
      if (!existsSync(this.binary)) throw new Error(`the bundled host is missing at ${this.binary}`);
      if (this.token !== null && (await this.hostPids()).length > 0) {
        await new Promise((r) => setTimeout(r, 3000));
        found = await this.probe();
      }
    }
    if (found === null) {
      if ((await this.stop()) > 0) console.error("local host did not answer; stopped it (sessions keep running)");
      await this.start();
      for (let i = 0; i < 100 && found === null; i++) {
        await new Promise((r) => setTimeout(r, 200));
        found = await this.probe();
      }
      if (found === null) return null;
    }
    if (!retried && (await this.outdated())) {
      console.error("local host is not this build; restarting it (sessions keep running)");
      await this.stop();
      await this.waitDown();
      return this.ensureOnce(true);
    }
    return found;
  }

  /** Whether the running host is not the bundled build. A missing bundled version leaves the healthy host alone. */
  private async outdated(): Promise<boolean> {
    const bundled = await run(this.binary, ["version"], process.env, 3000);
    if (bundled === null) return false;
    return hostOutdated(readHostVersion(storeDir()), bundled.trim());
  }

  /** Stops this store's host: the lock file's pid and any process pgrep finds for this binary's
   * daemon, each only when ps shows a PenguPool daemon of this store (a reused pid, a wrapper or an
   * editor whose command line merely names one are left alone). One that has not exited after 5 s
   * is killed: a host whose code is gone cannot handle SIGTERM. Returns how many it stopped. */
  private async stop(): Promise<number> {
    const hosts: number[] = [];
    for (const pid of await this.hostPids()) if (signal(pid, "SIGTERM")) hosts.push(pid);
    for (let i = 0; i < 50 && hosts.some((pid) => signal(pid, 0)); i++) await new Promise((r) => setTimeout(r, 100));
    for (const pid of hosts) if (signal(pid, 0)) signal(pid, "SIGKILL");
    return hosts.length;
  }

  /** This store's running hosts: the lock file's pid and what pgrep finds for this binary's daemon,
   * each only when ps shows a PenguPool daemon of this store (a reused pid, a wrapper or an editor
   * whose command line merely names one are left out). */
  private async hostPids(): Promise<number[]> {
    const pids = new Set<number>();
    const found = await run("/usr/bin/pgrep", ["-f", `${this.binary} daemon`], process.env, 3000);
    for (const pid of (found ?? "").split("\n").filter(Boolean)) pids.add(Number(pid));
    try {
      const locked = readFileSync(join(storeDir(), "daemon.lock"), "utf8").trim();
      if (/^\d+$/.test(locked)) pids.add(Number(locked));
    } catch {
      /* no lock file: nothing was ever started here */
    }
    const out: number[] = [];
    for (const pid of pids) {
      const cmd = await run("/bin/ps", ["-o", "command=", "-p", String(pid)], process.env, 3000);
      if (cmd !== null && isStoreDaemon(cmd.trim(), storeDir())) out.push(pid);
    }
    return out;
  }

  private async waitDown(): Promise<void> {
    for (let i = 0; i < 50 && (await this.alive()); i++) await new Promise((r) => setTimeout(r, 100));
  }

  /** Runs the CLI as the owner: the token goes on its stdin (--owner-stdin), never in argv or the environment. */
  owner(args: string[], env: NodeJS.ProcessEnv, timeout: number, cb: (err: ExecFileException | null, stdout: string, stderr: string) => void): void {
    const c = execFile(this.binary, ["--owner-stdin", "--host-pid", String(this.pid), ...args], { env, timeout }, cb);
    c.stdin?.end(`${this.token ?? ""}\n`);
  }

  /** Runs a pool request on this machine's host through the CLI; it rejects with the host's message. */
  rpc<T>(type: string, params: unknown): Promise<T> {
    return new Promise((resolve, reject) => {
      this.owner(["rpc", "--store", storeDir(), type, JSON.stringify(params)], process.env, 6 * 60_000, (err, stdout, stderr) => {
        if (err !== null) {
          // The exit status goes with it: 4 is a refused sign-in (cmd/pengupool ExitUnauthorized).
          reject(Object.assign(new Error(stderr.trim().replace(/^pengupool[^:]*: /, "") || err.message), { exitCode: typeof err.code === "number" ? err.code : undefined }));
          return;
        }
        try {
          resolve(JSON.parse(stdout) as T);
        } catch {
          reject(new Error(`unexpected answer to ${type}`));
        }
      });
    });
  }

  /** Stops the host (sessions keep running and are adopted again) and starts it fresh. */
  async restart(): Promise<HostConnection | null> {
    await this.stop();
    await this.waitDown();
    return this.ensure();
  }

  /** Finishes the owner's Shut down: host.shutdown has stopped every session and is stopping the host.
   * Waits for it to go (300 probes, 100 ms apart), then stops whatever is left. */
  async shutdown(): Promise<void> {
    for (let i = 0; i < 300 && (await this.alive()); i++) await new Promise((r) => setTimeout(r, 100));
    await this.stop();
    await this.waitDown();
  }
}

/** Sends sig to pid (0 only tests it is alive); false when there is no such process. */
function signal(pid: number, sig: NodeJS.Signals | 0): boolean {
  try {
    process.kill(pid, sig);
    return true;
  } catch {
    return false;
  }
}
