# Install and update

PenguPool is a Mac app for Apple Silicon. Each release on GitHub has one disk image,
`PenguPool-AI-<version>-mac-arm64.dmg`. It is signed with a Developer ID and notarized by Apple.
From 0.13.0 the host also runs on a Linux server, reached from a browser: see [Linux server](#linux-server).

## What you need

- A Mac with Apple Silicon (M1 or later). There is no Intel build.
- Git, which comes with Apple's Command Line Tools (`xcode-select --install`; macOS shows its own
  dialog). The Setup card checks for it, and Settings › Agents gives the command. Node.js and Go are
  not needed for the app itself.
- At least one coding agent installed and signed in on its own: Claude Code, Grok, Codex, pi or OMP.
  PenguPool runs the agents it finds on your login `PATH`; it never installs them or signs in to them.
- A decision model for triage, set up after install: a System One model, local through
  [Ollama](https://ollama.com) or online. See [Getting started](getting-started.md#set-the-decision-model).
- For updates from inside the app: the [GitHub CLI](https://cli.github.com) (`gh`), signed in. See [Update](#update).
  With Homebrew, `brew install gh`; without it, gh's macOS installer (`gh_<version>_macOS_universal.pkg`)
  from its [latest release](https://github.com/cli/cli/releases/latest).

## Install

1. Download `PenguPool-AI-<version>-mac-arm64.dmg` from the
   [latest release](https://github.com/nduwork/pengupool-ai/releases/latest).
2. Open the disk image and drag **PenguPool AI.app** onto **Applications**.
3. Open PenguPool AI from Applications. macOS asks once whether to open an app downloaded from the
   internet. Because the app is notarized, there is no unidentified-developer warning.

The app starts its host in the background. Your sessions, settings and record live in
`~/.pengupool-ai`. Set `PENGUPOOL_HOME` to keep them somewhere else (in `$PENGUPOOL_HOME/v2`). If you
installed before 0.12.4, your store is in `~/.pengupool-ai/v2`, and PenguPool keeps using it there:
nothing moves. Next:
[your first session](getting-started.md).

### Download and check from the terminal (optional)

With the GitHub CLI, signed in (`gh auth login`; it asks even for this public repository), download the
latest release's disk image into the current folder. Without `gh`, download it from the
[release page](https://github.com/nduwork/pengupool-ai/releases/latest); the Gatekeeper check below
works on it too.

```bash
gh release download -R nduwork/pengupool-ai -p 'PenguPool-AI-*-mac-arm64.dmg'
```

Compare its checksum with the one GitHub shows for the release. GitHub prints it as `sha256:<hex>`;
the hex after `sha256:` must match the first word `shasum` prints:

```bash
shasum -a 256 PenguPool-AI-*-mac-arm64.dmg
gh release view -R nduwork/pengupool-ai --json assets -q '.assets[].digest'
```

Ask Gatekeeper about the image. It should say `accepted` and `source=Notarized Developer ID`, from team
`M5RU2CW98S`:

```bash
spctl --assess --type open --context context:primary-signature -vv PenguPool-AI-*-mac-arm64.dmg
```

Then open the image and drag the app onto Applications, as in step 2 above.

## Linux server

On a Linux server (x86_64 or arm64) PenguPool is the host alone, with no desktop app: you open it in a
browser, over an SSH tunnel. Each release has `PenguPool-AI-<version>-linux-{amd64,arm64}.tar.gz`, a
static binary with the browser app inside, a `.sha256` for each, and `install.sh`.

### Install

```sh
curl -fsSL https://github.com/nduwork/pengupool-ai/releases/latest/download/install.sh | sh
```

The installer is POSIX `sh` (dash and busybox work) and needs `curl`, `tar` and `gzip`. It runs as you,
never with `sudo`, and writes only under your home folder:

1. It downloads this machine's tarball and checks it against its `.sha256`. It refuses a tarball with a
   member that is absolute, climbs out with `..`, or is not a plain file or folder (a link, say). Nothing is installed on a refusal.
2. It puts the host in `~/.local/share/pengupool-ai/<version>/pengupool-ai` and links it as
   `~/.local/bin/pengupool-ai`. The link is swapped in one rename, so the command always resolves.
   Earlier versions are removed.
3. When `~/.local/bin` isn't on your `PATH`, it adds one line marked `# added by PenguPool AI` to your
   login shell's file: `~/.zprofile` for zsh; for bash, `~/.bash_profile` if you have one, else
   `~/.profile`. For another shell it prints the line for you to add. Open a new terminal afterwards, or
   run `. ~/.profile`.

`PENGUPOOL_VERSION=v0.13.0` before `sh` installs that release instead of the latest.

### Run the host

```sh
pengupool-ai serve
```

The host listens on `127.0.0.1:7787` only, or on a free port if another host (another user's, say)
already has 7787: `pengupool-ai server list` shows the address, and the tunnel line `serve` prints uses
it. Once it's up, `serve` prints a signed-in link: open it in a browser, or paste it into the Mac app's
Settings → SSH hosts to open this server from your Mac. It goes to your terminal only, and its token is
kept nowhere else: not on disk, not in a log, and no command prints it again. When `serve`'s output is a
file or a pipe, it prints the address alone. Inside an SSH login it also prints the tunnel to run on
your own machine:

```sh
ssh -N -L 7787:127.0.0.1:7787 you@server
```

Then open the link on your own machine. The token changes each time the host starts.
`pengupool-ai server list` shows the hosts running for your account, and `pengupool-ai server stop 7787`
(its port) or Ctrl-C stops one; agent sessions keep running either way. Running `serve` again while a
host runs on the store prints that host's address, not a token: to sign in again, stop the host and run
`serve` again.

To keep the host running after you log out, run `serve` in `tmux` (`tmux new -s pengupool
'pengupool-ai serve'`; `tmux attach -t pengupool` shows the link again). A systemd service can't do
this since 0.13.1: a host started without a terminal has no way to give you its token. If you set one up
before, remove it (`systemctl --user disable --now pengupool`, then delete
`~/.config/systemd/user/pengupool.service`) and use `tmux`.

**Accepted risk.** Anything shown in a terminal or `tmux`, including the sign-in link `pengupool-ai serve` prints, is readable by agents and other programs running as you, and the link stays good until the host restarts. A browser keeps its sign-in in the tab's `sessionStorage`, which Chromium writes to its profile on disk, so a browser on the machine where your agents run is readable to them too.

Your store is `~/.pengupool-ai` (or `$PENGUPOOL_HOME/v2`), as on a Mac. API keys and saved SSH passwords
are files in the store's `secrets/` folder that only your account can read; there is no Keychain.

### What works differently on Linux

- **SSH hosts need `lsof` where the opening host runs.** Before an SSH host's token goes through the
  forward, PenguPool checks with `lsof` that the forwarded port belongs to its own ssh connection.
  macOS has it; a Linux host that opens SSH hosts needs it installed (your package manager's `lsof`).

- **Open in Terminal, Move to Trash and every Reveal** (Reveal in Finder, Reveal session folder, the
  Data folder's Reveal in Settings → General and an agent's Reveal in the Helper hub) are macOS-only and
  hidden. For a terminal, run `pengupool-ai attach <session>` in your own.
- **GitHub sign-in** shows the code and a link to open on any device; the server opens no browser.
  Install the [GitHub CLI](https://cli.github.com) with your package manager.
- **Updates** need the GitHub CLI signed in (Settings → GitHub); without it the host doesn't check. The
  update pill shows the install line. Run it again on the server: it replaces the binary and stops a
  running host, then says how to start it again (`pengupool-ai serve`, in `tmux`) for a new link. Agent
  sessions keep running.
- **Restart host** in Settings → General is the desktop app's and is off in a browser. Stop the host with
  Ctrl-C or `pengupool-ai server stop <port>` (its port, as `pengupool-ai server list` shows), and start it
  again with `pengupool-ai serve`; sessions keep running. **Shut down**
  stops every session too.

### Uninstall

From a checkout of the repository, `scripts/uninstall.sh` stops the host, removes the link,
`~/.local/share/pengupool-ai` and the marked `PATH` line, and keeps your store. `--purge` deletes the
store too. It refuses while sessions are running: stop them first. If you set up a systemd service
before 0.13.1, run `systemctl --user disable --now pengupool` and delete `~/.config/systemd/user/pengupool.service` first. Without a checkout, stop the host and remove the same three by hand:

```sh
pengupool-ai server stop 7787
rm -rf ~/.local/bin/pengupool-ai ~/.local/share/pengupool-ai
```

Then delete the line marked `# added by PenguPool AI` from your shell's file.

## The command line

The app includes the `pengupool` command-line tool, inside the app and not on your `PATH`:
`/Applications/PenguPool AI.app/Contents/Resources/bin/pengupool`. To run it as `pengupool`, link it
into `~/.local/bin`:

```bash
mkdir -p ~/.local/bin
ln -sf "/Applications/PenguPool AI.app/Contents/Resources/bin/pengupool" ~/.local/bin/pengupool
```

A new Mac's shell doesn't look in `~/.local/bin`. If `pengupool version` says *command not found*, add
it to your `PATH` and open a new terminal:

```bash
echo 'export PATH="$HOME/.local/bin:$PATH"' >> ~/.zprofile
```

Every command is on the [CLI](cli.md) page.

## Update

When a newer release is out, the title bar shows an update pill. You can also check in
Settings → General → **About PenguPool** → **Check for updates**.

1. Click the pill (or **Update…**) to see the release notes, then click **Update and restart**.
2. PenguPool downloads the new disk image and quits. It replaces the app only if the new one has a
   valid Developer ID signature from the same team. Then it restarts the host and opens the new app.
3. Your agent sessions keep running through the update, and the new host picks them up again.
   Your store (`~/.pengupool-ai`, or `~/.pengupool-ai/v2` from before 0.12.4) is kept.

**Updating to 0.13.0 or later from an earlier release: enter your secrets again once.** Secrets now
live in Settings → **Environment**, and nothing is carried over from the Keychain or the old key files.
The first start clears a decision model's `keychain:` or `keyfile:` key and every saved SSH password,
removes the old `keys/` folder, deletes the Keychain items this store's records name, and lists what to
re-enter at the top of Settings. Other PenguPool Keychain items stay; to delete
them, open Keychain Access, search for `PenguPool`, and delete the passwords named `PenguPool` or
`PenguPool SSH`. A key named by environment variable (`env:`) is kept. See
[Environment and API keys](guide.md#environment-and-api-keys).

If the update fails, PenguPool puts the installed app back and reopens it, and keeps the download so you
can try again. What happened is written to `logs/update.log` in your store (`~/.pengupool-ai/logs/update.log`, or
`~/.pengupool-ai/v2/logs/update.log` for a store from before 0.12.4).

The in-app update reaches GitHub through the GitHub CLI. Without it, PenguPool says *install the GitHub
CLI (brew install gh), then sign in to GitHub in Settings to check for updates*. Install `gh`, then sign
in under Settings → **GitHub**.

To update by hand, install as above and let the new **PenguPool AI.app** replace the old one in
Applications. Your data and sessions are kept either way.

## Build from source

What you need and the commands (`make install`, `make app`, `make uninstall`) are in
[Contributing → Build from source](../CONTRIBUTING.md#build-from-source). A build from source has an
ad-hoc signature, so the in-app update skips its team check.

## Uninstall

1. In PenguPool, Settings → General → **Shut down**. It stops every session, then the host, then the app.
   Quitting the app alone leaves the host and sessions running.
2. Move **PenguPool AI.app** from Applications to the Trash.
3. If you linked the command line, remove the link:

   ```bash
   rm ~/.local/bin/pengupool
   ```

Your data stays in `~/.pengupool-ai`. Delete that folder too if you want everything gone. From a source
checkout, `make uninstall` removes the app and the `pengupool-ai` link that `make install` made, and keeps
the data. It removes the copy `make install` replaces (`/Applications`, else `~/Applications`) and names any
other copy. To remove that one, run `PENGUPOOL_APP_DIR="$HOME/Applications/PenguPool AI.app" make uninstall`;
`PENGUPOOL_APP_DIR` must be the full path of a `PenguPool AI.app` itself, never the folder that holds it.
