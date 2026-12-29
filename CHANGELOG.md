# Changelog

Every PenguPool AI release, newest first. Each entry describes that release as it shipped; later releases may have changed or removed what it describes. Downloads are on [GitHub Releases](https://github.com/nduwork/pengupool-ai/releases).

## Unreleased

- **Sessions a computer shutdown stopped are offered at the next start.** A shutdown, restart or logout sends every process SIGTERM, so an agent ended with code 143 and was recorded as exited, which the restore question never offered. The worker now records the signal that stopped it. A session stopped by a signal PenguPool didn't send is marked lost and offered, for every agent (Claude Code, Codex, OMP and the others). PenguPool's own stops (Stop, Restart all, Shut down, team stops) are marked before anything is signalled, so they are never offered by mistake, even when the host dies mid-stop. The next host finishes such a stop before it opens.
- **Shut down's sessions are offered too.** Shut down now records every running session for the restore question before it stops them, so at the next start PenguPool asks whether to restore them, as after a reboot. A session you stopped yourself earlier is not offered. The question now reads "These were running when PenguPool or the computer last stopped".
- **Restart all also resumes stopped agents.** Restart all now takes every agent session on the map, exited and lost ones as well as running ones. Each resumes its conversation in its team place and folder, one at a time. Busy running sessions still wait for their turn to end, and terminals are still skipped.

## 0.13.6

- **One way to choose a folder in every form.** New session, Start with a helper, Add helper and the Helper hub show recent projects and open the system folder picker on local desktop, where you can also drop a folder. In a browser or over SSH, the built-in picker has Home and recent projects, back and forward navigation, breadcrumbs, an editable path, search, keyboard navigation, hidden folders and **New folder**. If a folder cannot be opened, it shows the nearest accessible parent.
- **Folders are checked before you submit.** Every form accepts `~`, surrounding quotes and local `file://` paths, and says what it finds. A busy Git folder offers **Create a separate worktree**. Clones and new helpers take a parent folder and a new folder name; new helpers can use PenguPool's default location. **Save as project** registers a folder without starting an agent, and only successfully used paths are remembered. The Helper hub can load a catalog from a local Git repository.
- **A slow Mac no longer loses running sessions on a host restart.** When the host restarts, it checks that each running session's process is still the one it started, by its start time. The session records that time only once it has loaded, and on a busy or slow Mac that can be more than 2 seconds after the process began, so a live session was marked lost. The check now allows the session up to 10 seconds to record its start, never a time before the process began. A process ID reused by another program still fails it.
- **GitHub sign-in opens GitHub's page every time.** The host used to wait 15 seconds for GitHub's code and open the page itself, so a slow first run of the GitHub CLI left "Approve PenguPool in your browser" with nothing open. Now the app's window opens the page as soon as the code is there. Until then it says it is getting a code. Signing in again while a sign-in waits keeps its code and opens the page again. In a browser or on a phone the link and the code are shown instead, rather than a page opening on the host. The code is read from either GitHub CLI wording, `one-time code: AB12-CD34` or `One-time code (AB12-CD34)`, and the page stays `https://github.com/login/device`. Cancel stops the sign-in without showing the CLI's output or the code.
- **Setup checks Git and GitHub.** The Setup card gains Git (on a Mac, it says first that macOS will ask to install its Command Line Tools) and GitHub. Settings › Agents shows Git, with `xcode-select --install` when it is missing. Start with a helper links to Settings › Agents when no agent is installed, instead of a dead end.
- **Install commands for every agent.** Settings › Agents now gives Codex, pi and OMP their install commands, with what each needs first (Node.js 16 for Codex, 22.19 for pi, Bun 1.4.4 for OMP), as it did for Claude Code and Grok. Without Homebrew, the GitHub CLI's hint points to gh's own macOS installer instead of `brew install gh`.
- **Team members and helpers can run on Claude Code (Ollama).** Until now only New session offered it. Start with a helper now offers it too, and the lead and every helper start on it. So do adding a team member or helper, approving a member's request to add one, and starting a helper on its own. It is the same full Claude Code session through `ollama launch claude`, with hooks, teams, Compass and resume, and a resumed member stays on Ollama. When Ollama can't start a model, the choice is shown but can't be picked, with the reason. A new member joining one that runs on Ollama starts on it too, and every picker named above starts on it when Claude Code (Ollama) is the default (members of a team proposal you launch keep the proposal's agent), and the sidebar and the title bar now say "Claude Code (Ollama)" for such sessions (map cards, short of room, say "Claude/Ollama").

## 0.13.5

- **The guard on PenguPool's own files no longer blocks unrelated work.** An agent's edit anywhere whose text merely mentioned `agents.db` (another project's `ribo-agents.db`, say) was refused as if it touched PenguPool's store. Now a file edit is judged by the file it changes, and a command by the paths in it: each word naming a protected file is resolved, through symlinks, against the folder the command runs in and any store it names, so `kubectl logs` or `cat config.json` in a worktree that sits inside a store goes through, while a symlink to a store does not. Deleting or moving a whole data folder (`rm -rf ~/.pengupool-ai`, `mv` of a store, `find <store> -delete`) is now refused too; a helper's own worktree or temp folder is not one. The hosts' `run/` folder is protected too, and the guard refuses a call it can't check within 1.5 seconds instead of letting it run unchecked. Every store is guarded: this host's, the default `~/.pengupool-ai`, and those of the other hosts running. `config.json` is now protected too, and on macOS paths are compared without case.

## 0.13.4

- **Copy sign-in link.** Settings › SSH hosts › This window in a browser has **Copy sign-in link** next to Copy token, in the app's window on this machine: the whole `http://127.0.0.1:PORT/#token=…` link of this machine's host, for another PenguPool app's SSH hosts › **Paste sign-in link**, so you no longer type the address and paste the token apart. The app copies it, like the token, from its own connection, not from the page, and takes it off the clipboard after 30 seconds or when it quits. It isn't offered in an SSH host's window or in a browser, where the address may be a forward's port.
- **Switching environments quickly no longer shows the wrong host.** A slow connect to an SSH host that the owner switched away from (and even back to) no longer answers for the new page, and a first connect that fails falls back to this machine with the page reloaded as this machine's, not left showing the SSH host's name.
- **The Muse app connection is removed.** PenguPool no longer pairs phones running the Muse app: Settings › Muse app, the device API under `/api/muse/v1`, the team sheet's **Allow iOS access** switch, the Muse companion under `tools/muse` and the Phone access page are gone. Questions, check-ins and approvals are answered in the app. The owner WebSocket API for agent clients is now documented in [docs/websocket-api.md](docs/websocket-api.md).
- **Settings › Tailscale is removed.** PenguPool no longer sets up or watches Tailscale Serve, and it answers only on this machine or through an SSH port forward. SSH hosts never used it: they need only a host they can reach. PenguPool leaves your Tailscale configuration alone. If you turned Serve on from PenguPool and no longer want it, run `tailscale serve status` to see the route and `tailscale serve --https=443 off` (or `--http=80 off`) to turn it off. The paired devices and the Serve name in `config.json`, and each team's iOS access, are dropped the next time PenguPool saves them, so going back to 0.13.3 after that means pairing the phone and setting up Serve again.

## 0.13.3

- **This window in a browser.** Settings › SSH hosts shows the address of the host this window uses and its sign-in token (hidden until **Show**), with **Copy token** and **Open in browser**. Open goes to the bare address, never a `#token=` link, so the token stays out of browser history; the browser's new sign-in page takes the pasted token or the whole link `serve` printed, and says so when a tab's saved sign-in stopped working because the host restarted. In the app, Copy token copies the app's own token and clears the clipboard after 30 seconds, or when the app quits, if nothing else was copied; a clipboard manager or Universal Clipboard may keep a copy. This brings back a way to open the app's host in a browser, which 0.13.1 removed with Host › Open in Browser.
- **Settings › SSH hosts no longer says PenguPool installs itself on a host.** Since 0.13.1 it doesn't: run `pengupool-ai serve` there and paste its link.
- **Start anyway confirms only the folder that was busy.** If you changed the kind, folder or agent in New session while a launch was still answering, its "already working in this folder" reply could show for the new choice, and Start anyway would have started there without asking about it. That reply is now ignored, and Start session asks again.
- **The same-folder question: Escape, the close button or a click outside acts as Back**, instead of closing New session, and Back returns focus to Start session.
- **`pengupool doctor` checks the agent-permission rules on disk**, as Settings does. It warns when lines PenguPool wrote were removed from the file outside PenguPool, or the file can't be read, instead of saying "on" from PenguPool's own record alone.

## 0.13.2

- **Links an agent prints as terminal hyperlinks open.** Links in OSC 8 form (the kind a program prints with hidden link text) did nothing: xterm asked with its own confirm and opened a blank window the app dropped. They now open in your browser, as plain links do.
- **A second session in a folder another live session works in asks first.** New session › Local folder says which session is already working there, that two agents editing one folder can overwrite each other's changes, and offers **Start anyway** or **Back**. **Start anyway** starts it (a second session that only reads, say); `pengupool new --same-folder` does the same.
- **A Local folder that isn't a Git repository gets a warning** in New session: nothing records what the agent changes there. A folder that doesn't exist says so.
- **`pengupool doctor` no longer reads as "permissions are off".** The Claude settings line now says nothing is left from PenguPool v1, and a line per agent (Claude Code, Codex) says whether agent permissions are on and the file their rules are in.
- **Worktree hints.** Where a branch is in use (New session's Existing branch, *Switch branch…*), a line says why: a branch can be checked out in only one worktree. New session also says how to work on a pull request's branch. The guide has a new [Worktrees](docs/guide.md#worktrees-one-branch-one-worktree-one-session) section. Start Team's Work folder hint says builders each get a worktree of it and helpers work from a folder of their own.

## 0.13.1

- **Security: an agent can no longer act as the owner by reading the host's token.** The host kept its owner token in `run/hub.token`, a file any process of your account could read, and its browser socket took a request with no `Origin`. An agent could read the file and start, stop or reconfigure anything as you; detached from its session (`( cmd & )`), the CLI could also start and stop sessions. Now the token is kept nowhere at rest: the host removes the old file at start, and no file, log, command line or environment variable holds it. The desktop app gets it from the host it starts, once, over an inherited pipe (`daemon --token-fd 3`), keeps it in memory, and passes it to its own CLI calls on stdin. `serve` prints it once, from memory, to its terminal only. The browser socket refuses a request with no `Origin`, and none of its answers, nor the file routes', may be cached (a URL can carry the token).
- **The token goes only to the host it belongs to.** The app trusts the address its host handed over with the token, never the run directory's address file, and its CLI calls send the token only to a socket whose other end is that host's process (`--host-pid`), so an agent that rewrites the address file or replaces the socket gets nothing. Before an SSH host's token goes through the forward, each time, PenguPool checks with `lsof` that the forwarded port belongs to its own ssh connection, and a dropped connection asks again instead of retrying the old address; under an SSH host's page, a failed reconnect never swaps in this machine's host. A refused sign-in there (the host restarted, so its link changed) is shown once, not retried, and this machine's page opens to paste the new link.
- **A refused command fails.** `kill` said "stopped" and `ls` said "no sessions" when the host had refused them; every reply is now checked, and a refusal names the command (`pengupool kill: this is for the owner, in the PenguPool app`).
- **What you lose, and what replaces it:**
  - **Starting and stopping sessions from a terminal**: `new`, `kill`, `experience import`/`export` and `doctor --fix`/`--restore` are refused with "for the owner, in the PenguPool app". Use the app (its first launch still offers the `doctor` fix). `ls`, `attach` and the agents' own commands work as before.
  - **`web` prints the address only**, never a signed-in link; **Open in Browser** is gone from the app's Host menu.
  - **On a Linux server, run `serve` in `tmux`, not as a systemd service**, and run it again after an update: a host started without a terminal can't give you its token. The installer no longer restarts the host after an update; it stops it and says how to start it again. If you set up the systemd unit, remove it (see [Linux server](docs/install.md#linux-server)). A sign-in passphrase may come later.
  - **SSH hosts: paste the link once per host start.** The app no longer installs, updates, starts or restarts PenguPool on an SSH host, nor asks it for a token. Run `pengupool-ai serve` there (in `tmux`) and paste the link it prints into Settings → SSH hosts → **Paste sign-in link**. The token is kept in this Mac's host's memory only, so after either host restarts you paste it again. This Mac's host restarts each time the app is relaunched or updated.
  - **Accepted risk:** Anything shown in a terminal or `tmux`, including the sign-in link `pengupool-ai serve` prints, is readable by agents and other programs running as you, and the link stays good until the host restarts. A browser keeps its sign-in in the tab's `sessionStorage`, which Chromium writes to its profile on disk, so a browser on the machine where your agents run is readable to them too.
  - **The app starts its own host.** A host it didn't start (or started before the app was relaunched) is stopped and replaced, so the app holds the token; sessions keep running.
- **jev's default is now OpenRouter.** Settings › Decision model offers jev at `https://openrouter.ai/api/alpha/decisions` with the model `~typesafe/jev-latest`. A jev model you already saved is not changed.
- **Messages name the command to run on a Linux server.** `web` with no host running, the browser's **Shut down** hint and the daemon log's line for the browser app said `pengupool daemon`; on a Linux server they now say `pengupool-ai serve`.
- **The desktop app no longer restarts a current host by reading `run/host.version` mid-write.** The host wrote that file in place, so for a moment it was empty, and the app takes an empty version for another build. The host now writes a temp file and renames it into place, so the app always reads a whole line.
- **A program that exits at once always fails the session start with its exit code.** The host sometimes read the worker's handshake after the program had already exited and recorded the session as started; it now reports "it exited right after starting (exit code N)" every time.
- **Host GitHub CLI calls no longer wait on a process `gh` leaves behind.** A child still holding `gh`'s output open (a credential helper, say) kept an update check or release download waiting until it ended; the host now stops waiting a second after `gh` itself exits.

## 0.13.0

- **PenguPool runs on a Linux server.** `curl -fsSL https://github.com/nduwork/pengupool-ai/releases/latest/download/install.sh | sh` installs the host on x86_64 or arm64 into `~/.local/share/pengupool-ai/<version>`, linked as `~/.local/bin/pengupool-ai`, as you, never with `sudo`, writing only under your home folder. The installer is POSIX `sh`. It checks the tarball against its `.sha256` and refuses one with an absolute, `..` or link member. It swaps the link in one rename, restarts a running host on the same address, and adds one marked `PATH` line (zsh: `~/.zprofile`; bash: `~/.bash_profile` or `~/.profile`). Each release now carries `PenguPool-AI-<version>-linux-{amd64,arm64}.tar.gz`, their `.sha256` and `install.sh`. To keep it running, the systemd `--user` unit in the docs runs `pengupool-ai daemon` (it never prints a token to the journal); `pengupool-ai web` prints the signed-in link, and the SSH tunnel line reaches it from your own machine. Stop the service before updating. See [Linux server](docs/install.md#linux-server).
- **`pengupool-ai serve`** (`pengupool serve` from the app bundle) runs the host in the foreground for a browser. Once it listens it prints the signed-in link, the address and the token, only when its output is a terminal (to a file, pipe or journal it prints the address and points to `pengupool-ai web`), and inside an SSH login the `ssh -N -L 7787:127.0.0.1:7787 …` line to run on your own machine. Run again while a host runs on the store, it prints that host's link. **`pengupool-ai server list`** and **`server stop PORT|ADDRESS|--store DIR`** list and stop the hosts running for your account; sessions keep running.
- **On a Linux host, the macOS-only controls are hidden**: Open in Terminal (header and map card), Move to Trash, and Reveal in Finder / Reveal session folder / Reveal. The GitHub CLI hint shows the host's own way to install `gh`, and the GitHub sign-in page shows its link to open on any device. The update pill shows the install line, in a block that wraps with a **Copy** button: the host never downloads or replaces itself on Linux.
- **The host's own environment holds no decision key, and sessions don't inherit its GitHub token.** Each variable an `env:` key names is taken out of the host's environment at start (and when a model is saved), so nothing the host starts without an explicit environment, its login-shell `PATH` lookup included, inherits it. `GH_TOKEN` and `GITHUB_TOKEN` are no longer passed to agent sessions, helper workers or the git that runs for the Explorer. The host's own `gh` calls, pulls, pushes and Helper hub clones still use them. While `gh` is signed in to github.com, those pulls and pushes make it the only credential helper for github.com, so a helper set in a repository's own config never runs; signed out, your own helper (osxkeychain, GCM) answers as before. Whether `gh` is signed in is decided once per pull or save, from `gh auth token` (local, no network), within 5 seconds; a `gh` that stalls counts as signed out. That check doesn't notice a revoked `gh` token: pulls and pushes then fail with an authentication error until you run `gh auth login`, and a refused push undoes the save's commit. An `env:` key can't name a variable sessions need (`PATH`, `HOME`, `SHELL`, `TZ`, `DISPLAY`, any `LC_*` or `PENGUPOOL_*`, and others).
- **`make install` adds the marked `PATH` line** when `~/.local/bin` isn't on your `PATH`, and `make uninstall` removes it.
- **Secrets live in Settings › Environment; enter them again once after this upgrade.** A decision model's API key is now saved under Settings › Environment › **API keys**, each in a file of the store's `secrets/model` folder that only your account can read. A key is never shown again: you can replace it, or delete it once no model uses it. **Add key** never overwrites: a name already saved is refused, and only Replace changes a key. A decision model picks a saved key by name, adds one on the spot, or names an environment variable (`env:OPENAI_API_KEY`) read from the host's own environment; the app starts the host with a clean environment, so that is for a host you start yourself. API keys, and any `env:` variable a model names, are never passed to agent sessions or the tools PenguPool runs, and agents can't list, read, add or delete secrets.
- **Nothing moves from the Keychain or the old key files.** The first start clears every decision model's `keychain:` or `keyfile:` key and every saved SSH password and removes the old `keys/` folder; if that folder can't be removed, the setup runs again at the next start. A banner at the top of Settings lists what to enter again ("the Online / cloud decision model's API key", "the SSH password for box"). A key named by environment variable is kept.
- **On a Mac, only the Keychain items this store's records name are deleted.** That is the account of each `keychain:` key (service `PenguPool`) and the id of each host that had a saved password (service `PenguPool SSH`), by exact name, never by search or guess. Any other PenguPool item (another store's, or an older install's) stays: to remove it, open Keychain Access, search for `PenguPool`, and delete the application passwords named `PenguPool` or `PenguPool SSH`. A delete that fails is tried again at the next start, and `pengupool doctor` names it; the deletes run in the background, so a locked keychain never delays a start, and a password you save again in this version is never cleared by a retry.
- **Saved SSH passwords no longer use the Keychain.** **Save the password** keeps it in the store's `secrets/ssh` folder, readable only by you, so saving works on Linux too. **Forget password** removes it. A model's key that isn't set now says so (*Secret not set*, or *isn't set in the host's environment*) where you pick it, and triage waits instead of failing at each call.
- **Listing a provider's models sends a key only where a saved provider already sends it.** `provider.models` takes `key_ref`, and sends that key only to the saved address of a provider that already uses it; any other address, or a host variable no provider uses, gets no key.
- **SSH gets only what it needs of the host's environment** (`HOME`, `USER`, `LOGNAME`, `PATH`, `SHELL`, `TMPDIR`, `SSH_AUTH_SOCK`, `LANG`, `LC_*`), so a key held in a variable never sits in a long-lived SSH connection. The app now takes `SSH_AUTH_SOCK` from your login shell when it sets one (1Password's agent, say), so SSH hosts log in with that agent's keys.
- **`keyfile:` and `keychain:` references are refused.** Saving a decision model with one says to enter the secret under Settings › Environment. `provider.save` no longer takes a key.

## 0.12.6

- **Start with a helper reads the Helper hub's tags as an install does.** A team-lead-agent entry whose capabilities or requirements are written in capitals (`Team-Hub`, `Claude`) was refused at Start team ("can't lead a team", or "needs Claude" with Claude installed), though it leads once installed. Its tags are now lowercased first, as installing it does.

- **A helper's files follow their session in more cases when helpers move to their own folders.**
  - If the latest helper session was starting when the move began but its start failed, the session moved and its files stayed behind with no session to follow. They now go with it. Another session still starting in the old clone keeps both back, as before.
  - If moving the files failed after their session had moved, nothing tried again. A later Refresh now moves them.
  - A session that isn't a helper's, still running or starting in the old clone, now keeps the files there too, and with them the helper session they belong to. The Helper hub says so ("its files wait for …, still running there"). The old clone was already kept while such a session worked in it.

- **`scripts/uninstall.sh` deletes only a PenguPool AI.app.** `PENGUPOOL_APP_DIR` used to be deleted with `rm -rf` whatever it named, so naming the folder that holds the app (or your home folder) deleted all of it. It must now be the absolute path of a `PenguPool AI.app` itself, not a symbolic link; anything else is refused and nothing is removed.
- **`make uninstall` removes the copy `make install` replaces.** With copies in both `/Applications` and `~/Applications`, it removed the `~/Applications` one while `make install` updates the `/Applications` one. It now removes the `/Applications` copy first, like `make install`, and names the other copy instead of leaving it unmentioned. The `pengupool-ai` link is removed only when it points into the copy removed, so a link to the copy that stays keeps working. A copy it can't delete (a root-owned one in `/Applications`, say) now stops the uninstall with an error and keeps the link and the data, instead of reporting success.

## 0.12.5

- **A helper session moved after a refused move resumes its whole conversation.** When a move to a helper's own folder was refused (the session was running), the copy of its conversation file stayed in the new folder. The session went on writing to the original, and the next move kept the old copy, so a resume lost every turn since. Every move now copies the conversation afresh.
- **A helper's files wait for every session in the old clone.** On a later Refresh, the session the files belong to no longer moves while another session still runs in the old clone; the Helper hub says so ("its files wait for …, still running there"), and both move, files and all, once that one stops. If the record of which session the files belong to couldn't be written, the latest session in the clone gets them.
- **A helper session that is still starting keeps its folder.** A session counts as running only once its agent has started. A helper resumed in an old clone during that time could have its folder moved, its helper's files moved away, and the clone removed, under it. The move, the files and the clean-up now wait for it, as for a running session.

## 0.12.4

- **A new install keeps its data in `~/.pengupool-ai`.** The store used to be `~/.pengupool-ai/v2`. If you already have a store there, PenguPool keeps using it and nothing moves; only a Mac with no store yet starts in `~/.pengupool-ai`. `--store` and `PENGUPOOL_HOME` (which keeps the store in `$PENGUPOOL_HOME/v2`) still win. The app, the command line, `make install`, `scripts/uninstall.sh` and remote hosts all decide the same way, and `scripts/uninstall.sh --purge` removes whichever store is in use.
- **The app reads your login shell's `PATH` exactly.** If a shell file printed something when the shell exits (a `.zlogout` saying goodbye), that text used to end up in the `PATH` the app gave its host and agents, so agents could go missing. The app and `make install` now read only the `PATH` itself.
- **A host started from a terminal finds agents as the app's does.** `pengupool daemon` run by hand takes your login shell's `PATH`, not the terminal's, so an agent your shell profile puts on `PATH` is found.
- **`scripts/uninstall.sh` leaves other copies alone and waits for this store's sessions.** It asks the app to quit only when that copy (by its path) is running, not any PenguPool AI. A running session of its own store stops it even when no host is running, including one the host never recorded; another store's sessions don't.
- **A signal while `pengupool attach` connects ends it cleanly.** Ctrl-C (or another signal) before the session answered used to end with `context canceled`; it now ends as one after does.
- **Moving helpers to their own folders waits for the session the files belong to.** When the latest helper session of an old clone could not move yet (its conversation file couldn't be copied), the files helpers wrote there (such as `tmp-backup/`) already moved to its new folder. They now stay with it in the old clone and follow it, and only it, when a later Refresh moves it. A session that hasn't moved and is running keeps its Helper hub note ("PenguPool did not move … it is still running") instead of losing it at the next Refresh. An old clone is no longer removed while any session, a helper's or not, still works in it.
- **Start with a helper checks the hub's team-lead-agent before installing it.** On a fresh install, a start is checked first on this Mac (helpers, folder, agent), then against the Helper hub's entry for team-lead-agent: the agent it runs on, what it requires, and that it can lead. A start that would be refused installs nothing. Before, an entry that couldn't lead was installed and then refused.
- **A slow first start says what happened.** If installing team-lead-agent takes longer than the dialog's 10-minute wait, the dialog says the team may still start, so look on the map before starting again. The note in the dialog says the install can take a few minutes.
- **Warning notes are easier to read in the light theme.** Warning text is darker, so it reads at 5.2:1 or more on its tinted note (it was about 4:1). The Approvals bell's count is white on the darker amber in light mode. The Helper hub's notices drop their amber left border to match the other warning notes.
- **Check connection names the Ollama the default model needs.** The hint after a failed Ollama check says the default model, tev1:0.8b, needs Ollama 0.40.4 or later (its model record says so), not only System One's 0.35. Getting started and Troubleshooting say 0.40.4 too.

## 0.12.3

- **Start with a helper works on a fresh install.** With no helpers installed yet, *Start team* installs team-lead-agent from the Helper hub and starts the team with it, instead of sending you to Helpers first.
- **No decision model is pre-selected that isn't there.** On a fresh install, Settings → Decision model no longer pre-selects tev1:0.8b when Ollama doesn't have it (it showed "(not offered)"). The picker starts at *Pick a model*, and when Ollama lists no decision model it names the command to get the default: `ollama pull tev1:0.8b` (about 1.5 GB). A saved model is still shown even when Ollama no longer offers it.
- **A helper dragged onto a team shows as a helper.** A helper started on its own (on empty canvas) and then dragged onto a card or a team's frame used to join without its skill, so its card showed no HELPER tag. It now joins as a helper, on every agent: Claude Code, Codex, Grok, OMP and Pi.

## 0.12.2

0.12.2 changes where helpers live: they read their skills from one clone per repository, and work in a folder of their own.

- **One read-only clone per skill repository, on main.** A helper's skills now come from `<store>/helper-repos/<owner>/<repo>-<hash>`, one clone shared by every helper in that repository, always on `main`; a helper reads only its own `agents/<group>/<name>` folder, by path. Updating is one fast-forward of `main` per repository, and catalog pins are no longer followed. A repository without a `main` branch can't be installed, and says so. Their files are read-only, and an agent's file-editing tools (Write, Edit and the like) are refused anywhere in them; a shell command is left to the read-only files.
- **Each helper session works in its own folder.** Every helper, started on its own or in a team, runs in `<store>/tmp/<session>`, where its agent keeps its own settings; scratch files go to the system temp folder. A helper's skills load from its first turn on every agent: Claude Code, Grok, OMP and Pi get the skill folder at launch, and a Codex helper gets `.agents/skills` linked to it.
- **Cleaned up afterwards.** A stopped helper's folder is removed 7 days after it stopped (never while it runs); a folder no session names, the scratch folder of a session that is gone, a deleted team's scratch, and a clone no helper uses any more go too.
- **Moving off the old per-helper clones.** On the first start, each helper moves to its folder of the shared clone. Anything a helper wrote in its old clone (`tmp-backup/`, say) moves, never deleted, to the folder of the last session that worked there, and that session resumes in its own folder with its conversation; the moved files are kept 7 days from the move. If its conversation can't be copied, the session stays where it was, the Helper hub says so, and PenguPool tries again at the next Refresh. An old clone with nothing left in it is removed; one holding something that couldn't be moved (a changed file, a commit on no remote) stays, and the Helper hub names it and what is left, for as long as it stays: "PenguPool kept <folder>: it can't move agents/x/AGENTS.md. Move or delete it yourself, then Refresh." A file a helper wrote in its own `agents/<name>/` folder lands at the top of its new folder, where it now works. A clone the library sync can't update (local changes, or no fast-forward to `origin/main`) is named there too.
- **Helper cards show the agent's name, and no branch**, on the map card and its hover card; a helper whose agent was removed shows "helper removed", muted.

## 0.12.1

0.12.1 finishes the worktree model 0.12.0 started: a card stays in its folder, and a new worktree is always a new card.

A worktree an agent makes becomes a new card. When a Claude agent calls EnterWorktree, or runs `git worktree add`, PenguPool makes the worktree itself, starts a new card there in the agent's team, under the agent, and tells the agent to give it the work by message; the agent stays in its own folder. Limits: a card made this way makes no more; an agent has at most 3 of them running; a team makes at most 5 in 10 minutes; asking again for the same path returns the same card. A worktree that slips past (a command the catch misses) is offered on the agent's card at the turn's end ("Open 1 worktree as a card…"), never started by itself. The worktree goes in the repository the command runs in (`git -C` or the folder the agent is in), never just the card's; a `cd` before `git worktree add` is refused with how to name the repository (`git -C <path>`). Claude's own subagent worktrees are left alone. A card whose agent works in another folder says so ("outside: X") and stays where it is.

The branch on a card (with the worktree mark) is a label: a click on it selects the card, and the card's right-click menu (Shift+F10 on a focused card opens it too) has Switch branch… for that card's own folder.

A helper picks only its agent. Dropping a helper on empty map space opens Start helper (the agent, nothing else) in place of New session, and starts it as a helper. A helper works in its own folder on its main branch: its card shows the branch as a label and has no Switch branch; the host refuses to switch the branch of a folder a helper runs in, makes no worktree card for a helper's request, and never offers a helper's worktree as a card.

In the Close sheet, Keep now really takes the focus, so Enter keeps.

A decision model's API key no longer goes to the macOS Keychain, so saving it no longer fails with "a keychain cannot be found". A key pasted in Settings → Decision model is saved in a file of its own in PenguPool's data folder (for example `~/.pengupool-ai/v2/keys/jev-…`), which only your account can read (folder 0700, file 0600); settings keep only a `keyfile:` reference, switched in the same write as the address, so a new address is never sent the old key, and the earlier key's file is removed a minute later (so a decision already under way still finds it); a save without a pasted key keeps the key saved now, even from a Settings tab opened earlier, and a tab that still shows an address another window has since replaced is asked to reload rather than pairing that old address with the new key; a replaced key's file is kept a full minute from when it was replaced, even when another key was replaced shortly before it; and the key is read when it is used, never put into any agent's environment. A key an earlier version saved in the Keychain moves to the file the first time PenguPool reads it; the Keychain item is left as it was, and you can delete it in Keychain Access (service `PenguPool`, account `provider-<type>`). An `env:` reference still reads the host's own environment; switching a model to one removes the pasted key's file. The API key hint names the folder.

Check connection no longer shows your API key when a provider repeats it in its refusal: a provider that rejects the key (HTTP 401 or 403) now shows "The provider rejected the API key: check the key and address." and keeps none of the reply, and any other refusal shows the key, and a printed prefix of it, as `[key]`, and no longer starts with `provider_refused:`. "Not in the decision format" shows only when the model really answered off-format, not for an HTTP error such as a 500 or a 429. The Key reference field lines up with the API key field.

## 0.12.0

PenguPool is now a general application, no longer tied to one vendor's tools. Muse Code and Muse Spark are removed; the Muse app on your phone works as before (pairing, waiting questions, Chat, the companion tools).

Muse Code is no longer an agent PenguPool runs. It is gone from New session, Start with a helper, Settings → Agents and Agent permissions, and PenguPool no longer installs its plugin. A session saved on Muse Code says "Muse Code is no longer supported" when you resume it; start a new session on another agent. To remove the plugin an earlier version installed, run `muse plugins remove pengupool`; until then its hooks do nothing.

Muse Spark is no longer a decision model: Settings → Decision model offers Local hosted and Online / cloud, both System One. A saved Muse Spark model is removed at start; when it was the triage model in use, PenguPool says so until you save another one. Its API key stays in your Keychain (item `provider-meta`, service `PenguPool`); delete it in Keychain Access if you no longer need it. The task record no longer carries a model's reasoning, only its probability, and a session no longer shows a "· Meta" label.

The Muse app connection is quicker and quieter. A waiting `GET /next` answers as soon as a new ask arrives instead of on its next 2-second check. Each status the device API returns now comes from the error itself, not its wording: the troubleshooting statuses are unchanged, a host that is briefly unreachable is `503` instead of `502`, and `502` now means a fault on the host's side. The host log names an answer or a message as done only when it was, and logs a refusal with its code; a phone polling the same card logs it once. **Pair a Muse device** is greyed out until Tailscale Serve is set up, with the first missing step and a link to Settings › Tailscale, instead of showing a code for an address that does not exist. The companion tools retry a dropped connection, a `502` and a `503` (honouring `Retry-After`), never send a message or an action twice, and say plainly when the device token is refused or the address is wrong.

The README no longer carries the hackathon banner, demo or Credits section, and CONTRIBUTING drops its Credits pointer; the docs walk through Claude Code. `pengupool help` now lists `--type task` for `send`.

Restarting or resuming a session that never got a prompt no longer fails: an agent saves its conversation only after its first prompt, so PenguPool now checks that the conversation is on disk and, when it isn't, starts the session fresh in the same place, team role and folder, and says so in a toast and in its run log ("restarted fresh"). **Restart & resume** refuses a session on a removed agent or of a deleted helper before it stops it. A session that exits within 2 seconds of a restart or a resume is reported as failed with its exit code (in a toast from **Restart & resume** and **Resume conversation**, and in the host log at restore) instead of being logged as resumed. Starting a session again after its agent exited on its own no longer sometimes marks it lost: the host now waits for the new worker, not the one that had ended.

A worktree reached through a symlink (`/tmp` and `/var` on macOS) is now seen as in use by the session running there, so it can't be removed under that session, and the worktree list names it the way the session does. Closing a sheet puts keyboard focus back on what opened it (for a sheet opened from a menu, the card or row the menu was for). A new session stays selected even when its first update arrives after the launch answer. The environment switcher's accessible name now starts with the host name it shows, and the Setup card's rows wrap instead of overflowing a narrow Sidebar.

Switch branch: a card in a Git folder now shows its branch in place of the folder's name, and that mark is a button. It opens Switch branch for the card's own folder, as does Switch branch… on the card's right-click menu. The list filters as you type, ticks the current branch and dims a branch another worktree has checked out, with who holds it. When an agent in that checkout is mid-turn or waiting on a prompt, switching takes a second click. git's own refusal is shown in its words and nothing changes; a team builder's worktree is refused, because its branch belongs to the team. A hook git-lfs wrote into the checkout no longer blocks a switch. A card's branch now also follows the agent: when it switches branches during a turn, the card shows the new one when the turn ends. A shell in a Git folder shows its branch like an agent there. When git switches and one of the branch's hooks then fails, the switch is reported as done with the hook's words as a warning, instead of as a failure. A refusal is shown once: the reply to a request no longer also appears as a second, raw message from the open terminal.

New session has a fourth choice, Existing worktree: the repository's worktrees no running session is in, whether PenguPool made them or an agent, another tool or you did, each with its branch, its full path and who made it. Pick one to start the session there. Each row can also be removed with two separate clicks (a double-click never removes, Escape disarms): at once when nothing would be lost, otherwise a Discard changes sheet lists first what would be deleted and says the branch is kept: the changed and untracked files, and what git ignores there (a `.env`, build output), which git itself would delete with the folder without a word. The four choices sit two by two. Opened from no card, New session starts on the repository's main checkout when the folder remembered from last time was a linked worktree, so a session never lands in a worktree you did not pick. Deleting a closed team uses the same two-click confirm.

Closing a session in a linked worktree asks what becomes of the worktree: keep it (as before, and the default), Commit, push and remove, or Remove without saving. Commit, push and remove lists the files it commits (never ignored ones) and says which remote branch it pushes to: only a branch of the same name on the repository the push really goes to, never that repository's default branch. A failed commit or a push the remote refuses changes nothing and says why; a push with no answer in time keeps the commit and the worktree. The branch stays either way.

Team builders work in a worktree you pick when adding one: an existing free worktree of the repository, or a new one made there and then. Never the main checkout, never a folder another session that writes is in (a helper may share it), and PenguPool no longer makes a worktree for a builder by itself. A builder switches branches in its folder (Switch branch now works on a builder's card, and the team's record follows), and closing it keeps the folder. Builders already running in a worktree PenguPool made keep working as before. Because the folder is picked in the app, a request to add a builder can't be approved from the Muse app on your phone: it says so and stays waiting in the app.

A fresh worktree of a repository that keeps its Git hooks in the tree (`core.hooksPath`) and uses Git LFS is no longer taken to hold work: git-lfs writes a missing `pre-push` there on checkout, so closing a helper or a team refused to remove a worktree nobody touched, and a failed New worktree session left its worktree and branch behind. Only hooks exactly as git-lfs writes them are passed over; any other untracked hook is work. Closing a team now checks every helper's worktree before closing any, so a refusal leaves the team as it was instead of half closed. For the host's `worktree.remove`: the branch stays, so commits on it no longer refuse a remove (only a detached HEAD's commits that no branch or tag holds do), `worktree.changes` lists the files a remove would discard, and `force` removes them.

Deleting a closed team no longer deletes the folder its lead still works in: the lead keeps running after the close and can be resumed there, and the team's other scratch folders still go. Closing a helper whose worker cannot be stopped now fails and keeps the helper, instead of reporting it closed while the agent ran on untracked.

Updating, `make install` and `scripts/uninstall.sh` now stop only the host of their own store: a second host on another store (a throwaway one, a test) keeps running. The host is found through the store's lock, and only when it really holds it, so a stale lock never stops another program.

An in-app update leaves nothing behind: once the new app is in place, the downloaded disk image, the old app and the updater's temporary folders are removed (your data and `backups/` are never touched). A failed update keeps the download so you can try again, and the app reopens however the update ends (short of the Mac losing power), including a failed swap, where the earlier app is put back. A host also removes, at start, any download that is not newer than itself, so an update installed by dragging the disk image is tidied too. The update log and the download are readable by you only.

About no longer says "This is the newest version." when a newer release is still being published without a disk image: it says the release is out and when to try again. When GitHub can't be reached it says so, after at most 20 seconds instead of two minutes.

**Restart all** restarts every agent session running on this Mac after you update an agent, in Settings → Agents, on the map's toolbar and in its menu. Each session restarts in turn, resumes its conversation in its team and folder, and is never cut off: a busy session waits for its turn to end, one you type into just before its restart is left running, and a team message sent to it meanwhile reaches the restarted session once. Settings → Agents follows the run and can cancel a waiting session. **Restart & resume** on a busy session now asks whether to restart it now or once its turn ends.

**Shut down** (Settings → General) stops every session on this Mac, then the host and, in the desktop app, the app. Closing or quitting the app still leaves everything running. No session can start while the host shuts down, and a paired phone keeps its pairing for the next start.

The Muse app connection heals itself and shows what is wrong. PenguPool checks Tailscale Serve every minute, and when you open Settings › Tailscale or › Muse app: it points its own route back at the host after Tailscale restarts and follows a rename of the machine or tailnet, with no click; it never adds a route you removed or touches another app's. Settings › Muse app shows whether devices can reach the host and the last 20 requests it refused (a wrong address, a revoked device, an unknown token, a wrong pairing code), kept in memory until the host restarts. **Re-pair…** gives a device that lost its token a new one under the same name; the old token gets 401. A device can check its own connection with `GET /api/muse/v1/status` (its name, the host's version and start epoch, the asks waiting for it), and the companion has `pp.status()`.

Opening Settings no longer crashes the host when an agent's `--version` is slow to start (macOS scanning a newly installed agent, for example): the check gives up after 10 seconds and says so.

## 0.11.4

Muse Spark is now an ordinary decision model. In Settings → Decision model, Local hosted, Online / cloud and **Meta · Muse Spark** are three choices for one slot; each is saved, checked and chosen with **Use for triage**. An earlier Muse Spark setup becomes a saved Meta model, and the triage model in use stays as it is. Muse Spark is uncalibrated, so when it is the triage model nothing acts on its answers alone: check-ins go to you, the Compass asks, every Done report is kept, and team proposals keep each helper's own agent.

The task check now runs with whichever decision model is in use. When a member hands one of its children work, marked `Task:` or sent with `--type task`, the model picks who should do it, and the pick governs delivery as before (`--override` keeps the sender's pick). A calibrated model (Jev, Ollama) reroutes only when it is sure, at a probability of 0.80 or more; a less sure pick leaves the task as addressed, marked **unsure**, with the pick and its probability on the record. Plain notes are not checked, so a message about a member's work no longer goes to that member. The Lead's per-turn check no longer names a member: before its next step, the decision model answers one question, whether the Lead should hand the work off rather than do it itself. A sure yes from a calibrated model (0.80 or more) holds the Lead's working tools until it sends one of its members a task, and the task check then picks who; a less sure yes, or any yes from Muse Spark, is a note only. Short answers, notices and owner prompts that name a member or say "yourself" are not checked. While a decision model is set, a Claude Code member cannot message its children with Claude's own SendMessage (replies and notes included): it is told to use `pengupool send`, so every message to a child is on the team's record and every task goes through the task check.

Each team session gets its own temporary folder, `/tmp/pengupool/<team id>/<session id>` (named by /tmp's real path, /private/tmp on macOS), made when it starts (or when it joins a team), private to you at each level; macOS clears /tmp at restart, so nothing in it persists, and PenguPool deletes nothing there. A folder on that path that is a symlink, or another user's, is not used. Its context tells it to put reports, notes and scratch work there, not in its working directory or a repository, to send its parent the path of anything it should read, and to put anything that must outlive the session in the message or its Done report. Claude Code, Copilot and Gemini get that one folder as an added directory, so writing there needs no prompt.

In Settings → Decision model, the three tabs share one row of buttons (Save provider, Discard changes, Check connection, Use for triage) with the status line in one place. The Local hosted tab no longer shows "could not reach 127.0.0.1:11434 … connection refused" when Ollama is not the model in use; until it is, or until you press Check connection, it says only that Ollama isn't reachable at that address. The Meta tab's long notes are gone; its address hint says what goes to Meta.

Each item under the bell's **Waiting on you** has a dismiss button (×). A dismissed item leaves the list, the bell's count, the dock badge and its macOS notification, though it still waits on you; it comes back when it changes (a new question, a new prompt) or when the app restarts. A member's unanswered ask keeps its button that closes the ask for good, now named **Close ask** (it was **Dismiss**).

Refresh in the Library failed with "Not possible to fast-forward, aborting" once the Helper hub's history had been replaced (pushed again from scratch); only a restart recovered. Refresh now drops the catalog's clone, which is only a cache of the hub, and clones it again, the same way the app already did at start.

## 0.11.3

A Muse Code session now shows **Muse Spark · Meta** and its model on its map card and session header, read from Muse's own status line; the session log records the model each turn. When Muse does not show its model, the label reads **Muse Code · Meta**.

Muse Spark, through the Meta Model API, is the default check on tasks: when a member sends a task to one of its children, Muse Spark weighs the team's layout and picks who should do it. When it picks another child, the task goes there, marked rerouted, and the sender is told why; the sender can send it back with `pengupool send --override "<reason>"`, and the reason is recorded. Each checked task carries Muse Spark's model, pick and reasoning on the message, in both sessions' logs and as a **Muse Spark · Meta** badge in Agent messages. Set it up in Settings → Decision model → **Meta · Muse Spark** with a Meta API key; until a key is stored, nothing changes. Muse Spark answers with minimal reasoning. When it cannot be reached, the task goes as addressed, marked triage unavailable, so the team never waits on it. A `-contributor` model shows a note that Meta may train on the tasks sent.

Whether a helper's finished job is kept in its Experience is now decided by the triage model; a job is skipped only on a confident no, and kept otherwise. A helper with no entries yet is told its Experience exists and how to search it.

With the Tailscale app installed but no `tailscale` command on PATH, Settings showed "invalid character 'T'" under Logged in. The host now runs the app's own binary as the CLI, and when it prints something other than JSON, Settings shows the CLI's own words.

## 0.11.2

A Muse session no longer stays Active after its turn ends. Muse runs subagents, such as its memory reminder, in the session after a turn; their tool calls were taken for a new turn, so the session read Active until its next real turn and messages sent to it waited. Now the session reads Waiting when its turn ends, and messages reach it. A subagent's tool calls are still checked, as before. A Muse session stuck this way before updating recovers at its next turn.

The map now shows a session as **? Need input** while it has a pending ask: an approval or question that the bell and the phone already showed. This includes Muse sessions.

A terminal glitch after a resize can no longer crash a session's worker and take its agent down. Two open panes of the same session no longer fight over its size.

The team roles read **Helper** again, in place of Specialist (the Helper hub, the Helpers page, the Helper pool), and **Builder** in place of SME. This covers the app, the team context agents read, the CLI and the docs. A team member's `role` in the Muse app API reads `BUILDER` or `HELPER` where it read `SME` or `SPECIALIST`. Nothing stored changes.

A helper's page no longer shows the "Does not pass the checklist yet" box. Its checks flagged harmless lines as possible secrets; a helper is checked in its pull request to the hub instead.

0.11.1 was tagged but never published; this release carries its changes, described below.

## 0.11.1

A Specialist hub entry no longer needs a `sha`. An entry without one installs at the latest commit of its `ref` (the repository's default branch when it names none), and each library sync moves the helper to that branch's latest commit, waiting while a session of it runs or its folder has local changes. A renamed default branch is followed. An entry with a `sha` stays pinned to that commit as before. To control what a helper runs, fork its repository and point the entry at the fork. Builds before 0.11.1 skip entries without a `sha`.

A hub entry can credit the work it adapts: its optional `credits` show as a muted *Adapted from* line, with links, in the Specialist hub, the Specialists page and an installed specialist's description. Credits are display-only and never reach an agent's context. A malformed `credits` value drops only that entry's credits.

One wrongly typed field in a hub entry, such as `capabilities` given as a string, no longer empties the whole Specialist hub. Only that entry is skipped, with the reason in the log, and the others load. A helper already installed from it stays as it is.

## 0.11.0

The app is signed with a Developer ID and notarized by Apple. Download the disk image, drag PenguPool AI.app onto Applications and open it: macOS opens it after its usual confirmation for downloaded apps, with no unidentified-developer warning and no Gatekeeper workaround. The app and the disk image each carry their notarization ticket, so the first launch works without the network too. Installing from the disk image is now the one documented way; `make install` stays the development build (CONTRIBUTING.md). Coming from an earlier build, macOS may ask once more for permissions it granted the old one, such as controlling Finder for Move to Trash and local network access.

The in-app updater takes only an update signed by the same Developer ID team as the running app. Before copying the new app out of the disk image it verifies the signature and checks the team against Apple's certificate chain; an update that fails is refused, the installed app reopens, and the update log says why. An ad-hoc development build skips this check.

## 0.10.24

Text an agent copies in the app's terminal now reaches the clipboard. Claude Code copies with the OSC 52 escape sequence, which the terminal dropped, so Cmd/Ctrl+V pasted whatever was copied before. The copy lands on the clipboard of the device viewing the session: in the app window and in Chrome. Safari (including iPhone), Firefox and the plain-HTTP connection refuse a clipboard write outside a click or key press; there a notice says the copy didn't reach the clipboard. A program in a session can never read the clipboard through the terminal. Switching back to a session or reconnecting never puts an old copy back on the clipboard. Other agents and tools that copy the same way (Codex, Gemini CLI, tmux or Neovim with OSC 52 on) work too.

A specialist can join a group with no work repository, such as one made by grouping sessions on the map. Before, adding one failed with "the team has no work repository (a manual group); specialists need one". It now works in a scratch folder of its own. A specialist dropped on a card goes under that card's session instead of the group's main member.

Welcome is off by default: an empty Workspace shows the map, with the Setup card in the sidebar. Welcome is still there: open it from the empty map's *show Welcome* link or Settings → General → **Open Welcome**, or turn on *Show Welcome when Workspace is empty*. A window where that switch was turned on keeps it.

## 0.10.23

Settings → Tailscale switches Serve between HTTP and HTTPS. *Serve over HTTP* turns off PenguPool's own HTTPS route once HTTP serves, so the two no longer both serve. *Serve over HTTPS* now works from HTTP: it serves HTTPS, then turns off PenguPool's own HTTP route. The old mode is turned off only after the new address answers; a 502, a refused connection or a TLS error keeps the old mode up. Another app's route on either port is never touched. If HTTPS cannot start (no certificates on the tailnet), HTTP stays up with its address, and the error is shown.

Tailscale Serve no longer answers 502 after a login or restart until the next click. At start-up the daemon keeps retrying, with backoff for about 2 minutes, until its listener is bound and tailscaled answers. Then it re-points PenguPool's own stale route. Before, it gave up after 2 s, or after one try when tailscaled was not up yet.

Switching Serve between HTTP and HTTPS finishes even if the page reloads mid-switch: turning the old mode off, or turning a new mode that did not answer back off, now runs to the end instead of leaving both modes up. Both Serve buttons are disabled while a switch runs, so a second click cannot queue behind it.

Agent permissions cover the team commands agents are told to run: besides `send`, `search`, `experience search` and `experience show`, now also `ask`, `answer`, `decide`, `team request add`, `team request remove` and `compass word`. PenguPool still checks every call: an answer only from the owner's own prompt, a team change only as a request the owner approves, a Compass line only from the session PenguPool asked. If you turned this on before, the new commands keep asking until you turn the switch off and on; Settings shows them as new.

Text in the app's terminal can now be selected while an agent such as Claude Code has mouse reporting on: hold Option and drag. Option still works as Meta for keys, so Option+Enter types a new line as before. Option-drag now selects lines; column selection is no longer available.

## 0.10.22

A specialist can join a team more than once, each copy in its own session. A further copy gets
its own name (pr-review-agent-2) and its own folder, fixed when it joins, so renaming a copy never
makes two share one. Messages reach each copy by its session. Triage offers one option per
specialist and picks the copy that is idle; the owner may name any copy, and handing the work to
any copy counts. The Add member sheet lists every specialist, including ones already on the team.

Re-proposing a task whose work repository was removed reports that the repository is gone instead of crashing the host.

`scripts/uninstall.sh --purge` deletes only this version's data folder (`~/.pengupool-ai/v2`, or `v2` under PENGUPOOL_HOME) and the parent only when it is then empty, never the whole PENGUPOOL_HOME.

A restarted or restored team specialist keeps the model it was started with and its read access to the team's repositories.

The daemon log no longer records the owner token: it names only the browser app's address (`pengupool web` prints the signed-in link). The store, its logs folder and daemon.log are now private to the owner (folders 0700, the log 0600), including stores made by earlier versions. A daemon.log written before this release still holds the token; delete it to remove the token from disk.

The README opens with an at-a-glance section: what PenguPool is, how to run it, and an architecture sketch that links CONTRIBUTING's package map.

Internal: a dead variable in team proposals is removed (no behaviour change).

## 0.10.21

The map's Compact context and Clear actions work on Muse sessions (Muse /compact and /new).

Muse sessions idle reliably at turn end. A tool hook processed after its turn's Stop no longer
flips the session back to working (it arrived before the Stop, so it is ignored as stale), so
queued team messages deliver at turn end instead of waiting for hours. Status changes to working
are logged like idle ones.

Tailscale Serve follows the daemon instead of guessing it. Enabling Serve and the start-up heal
wait for the daemon's bound port rather than assuming 7787, so a restart onto a new port no longer
leaves Serve pointing at nothing. Both Serve modes are first-class: a stale HTTPS setup is
re-pointed over HTTPS and a stale plain-HTTP setup over HTTP, never switched; a fresh setup gets
HTTPS, and on a tailnet without HTTPS certificates Serve reports that instead of silently
falling back to plain HTTP. PenguPool remembers the
port it served and re-points only its own Serve routes, so another app published through Serve is
left alone: the Serve button reports a route it would take over instead of replacing it. The Settings checklist accepts either mode.

**Serve over HTTP.** Settings has a second Tailscale button that serves plain HTTP on :80 even on a
tailnet with HTTPS certificates; it is allowed, never gated, and Settings shows a warning that
plain HTTP is WireGuard-encrypted but not TLS. The pairing URL a device scans keeps that scheme, and the
checklist's Reachable row probes http:// when only HTTP serves the app.

The Muse companion reaches the device API through Tailscale Serve: HTTPS by
default, plain HTTP where the tailnet has no HTTPS certificates. The
workstation is set with `PENGUPOOL_HOST` (name or IP, required) and
`PENGUPOOL_HOST_HEADER` (the tailnet name, defaulting from the host); the
device token still lives beside the installed code only. `PENGUPOOL_HOST` may
also be the pairing URL the app shows: its scheme picks HTTPS or HTTP and an explicit port in it
is kept. Plain HTTP stays allowed for tailnets without HTTPS certificates and prints one warning
that it is WireGuard-encrypted but not TLS.

Removed: the companion setup's **Local network** path (turn Local network on,
no Serve needed) is gone from SETUP.md and README.md, since the daemon no
longer listens on the network; the plaintext daemon-port transport is no
longer the default and stays only as `PENGUPOOL_TRANSPORT=direct` for older
builds. install.sh no longer asks to place the daemon bootstrap token on the
Muse machine; it holds the paired device token only.

## 0.10.20

An optional Welcome with two ways to start. **Start with a specialist** starts a new team led by
team-lead-agent, with the specialists you tick as members: seven commonly useful ones are suggested
(research, PR review, dev workflow, security, API design, CI and data analysis), and a search reaches
every installed specialist. A folder is asked for whenever a specialist is picked, since they work in a
repository; the lead alone needs none. If the lead does not start, no team is created; a specialist that
does not start is reported, with Retry, and the team keeps its lead. **Start in a folder** opens New
session. A three-row Setup card (agent, decision model, agent permissions) links to each setting.
"Show Welcome when Workspace is empty" turns it off, per window; Settings → General and the empty
map reopen it. The triage banner's Open Settings goes straight to the Decision model.

## 0.10.19

A status report no longer reads as waiting on the owner. The turn-end question "does the
reply end by asking the owner to confirm, approve or choose" now says that a report is not waiting,
even when it says the agent will bring something to the owner later or is waiting on a teammate,
unless it also ends by asking the owner to confirm, approve or choose.

## 0.10.18

Triage uses System One decision models only. The "Ollama chat" format (a general model
over /v1/chat/completions) is removed: it gave no calibrated confidence, yet several checks took its
yes as sure. A saved chat-format model is removed at start, and the app says so: a notice in Settings
until that model is saved again, and the triage banner when it was the active one. The Decision model
panel drops the API format menu, always lists Ollama's decision models, and shows one status line for
where the saved settings stand (not saved, unsaved changes, not checked, checking, failed, passed, in
use); the filled button follows the next step: Save, then Check connection, then Use for triage.
Agent permissions (Settings → Agents): once the owner allows it, PenguPool writes rules into Claude
Code's settings.json and its own file in Codex's rules folder so agents run four PenguPool commands
(send, search, experience search, experience show) without a permission prompt, in every session of
those agents, also outside PenguPool. Turning it off removes exactly those lines; a moved app gets
its lines rewritten at start. Agents are now told to run the CLI with its path shell-quoted, the
spelling the rules match. Theme font sizes no longer drop when a colour class follows them, so
default buttons keep their 13px label size.

## 0.10.17

A model is used for triage only after its connection check passes. Settings keeps Use for
triage off, with a line saying why, until Check connection passes for the provider's saved settings; the
host holds that pass and refuses to make a model active without it ("Run Check connection first"), and
saving the provider again clears it. A model already active stays active: its check at start still
decides whether the app shows it as answering.

## 0.10.16

Agents wait for the triage model instead of cutting it off. A turn's route question and the
go-ahead decided in an agent's Stop now give the model 8 seconds (they gave it 1.5 and 2, while a local
model can take several), and the hooks around them wait long enough (the CLI 11 s for a prompt, 12 s for
a Stop; Claude Code and the pi/OMP extension now give a hook 15 s, as Codex, Gemini and Copilot already
did). A call cut short by its caller's own time limit no longer marks the triage model as not
answering, unless it had already waited as long as the model's own 30-second limit: a model that
fails, or never answers in that time, still does.

## 0.10.15

The Waiting on you panel shows each question whole, wrapped inside the panel. Every item
reads the same way: who asks, their role, their team and how long it has waited; then the question,
cut at four lines with Show all; then the agent's last words for a check-in or the call for a permission
prompt, cut at three lines; then the buttons on their own line. Long choices wrap inside their buttons,
the panel is a little wider and never taller than the window (the list scrolls, the header stays), and
a go-ahead to check has Right and Wrong in words. A check-in now carries the last 1200 characters of the
agent's reply, up from 300.

## 0.10.14

A terminal restored from a snapshot (a reattach, a second viewer) keeps the agent's whole
stack of kitty keyboard modes, not only the top one, so when the agent pops a mode its keys read as
they do on the original terminal; popping past the bottom of the stack clears the modes, as the kitty
spec says. In the web terminal Shift+Enter now types a new line in pi (Ctrl+J; ESC CR submitted
there) and stays ESC CR elsewhere. Checked live: pi; established: Claude Code; the other harnesses
are not checked live. A test lists every harness against what Shift+Enter sends, so a new harness
cannot be added without that being checked.

## 0.10.13

Codex and OMP sessions raise the same needs-input alerts as Claude. A Codex approval prompt
(its PermissionRequest hook) and an OMP approval dialog or ask-tool question put the session in the one
list and notify; the alert goes once it is approved, denied, interrupted (Codex Interrupt) or the turn
ends. pi has no approval dialog or ask tool, so it raises none; its check-ins still come, as for every agent.

## 0.10.12

The helper role is now SPECIALIST, beside LEAD and SME: a skill-backed member that carries its
own journal across teams. The app says Specialists (the page, the hub, the map's pool), a member card
reads SPEC with the tooltip Specialist, and the team member list and guidance agents read name the
role SPECIALIST; so do the CLI help, errors and run log lines. Stored data and the protocol keep the
value "helper".

## 0.10.11

A team whose LEAD is a SPECIALIST keeps one project entry in that specialist's journal. The
lead's context asks it to preserve a self-contained picture of the project when its harness compacts the
session; at the lead's next turn end PenguPool keeps that compaction summary (Claude Code, pi and OMP
sessions; Codex encrypts its compactions, so a Codex LEAD keeps none), under the host's facts about
the team at that moment (team, latest owner instruction, members with their labels and assignments,
repositories, and the compaction it came from), and it replaces the team's previous project entry. Only
compactions that happen anyway count: PenguPool types nothing. A team led by an SME or a session with no
skill gets nothing new, and a team that closes without a compaction keeps no project entry. The entry is
read like any other, through the specialist's own `experience search` and `show`.

## 0.10.10

The map's hover card shows a session's question, last message and folder whole, and a card
taller than the room it has scrolls; the pointer can move into it to scroll, and it keeps clear of the
screen edges. The same holds for every tip in the app.

## 0.10.9

No rules stand in for the triage model. Without one, or when a call to it fails, PenguPool
judges nothing: the owner's words are not read for preferences (no sentence patterns, no session agent
linking lines), a turn is not placed by its tool count or length, a check-in decision makes no line, a team
proposal is the main worker with a note, and a lead's per-Compass decision is refused with "no triage
model is set up". Words left unjudged are not judged later either; the app's prompt keeps that gap in view
until a model works. Check-ins, permissions and asks still go to the owner. `compass word` loses
`--supports` and `--contradicts`: which existing lines the owner's words move is the model's call, and the
session's agent only words new lines.

## 0.10.8

PenguPool needs a triage model, local (Ollama) or remote. Settings can no longer set it to
none, and a model becomes active only once its check passes. The app asks for one under the title bar on
every page while none is set or the set one stops answering, and the prompt goes as soon as one works.
"If the model fails, use simple matching" is removed; a config that still has it is told so once.

## 0.10.7

One place for what waits on the owner. The bell's count, the dock badge and the bell's panel
are one list: team launches and changes, an agent's question, check-ins, permission dialogs, go-aheads to
check and unanswered asks, each with its action. An item leaves it as soon as it is answered anywhere (the
app, the phone, its terminal, through the lead), and its desktop notification is withdrawn. The Inbox,
which kept a copy of agent messages for a day, is gone; the needs-you bar lives in the panel.

## 0.10.6

Needs input stays true to what waits on the owner. A permission prompt keeps its needs-input
status until that same call runs or the turn ends; an unrelated parallel tool no longer clears it. An
AskUserQuestion needs the owner from its first moment. A session stuck on a first-run dialog (trust,
login, setup) shows in Needs input, and an agent's question notifies as "An agent asks you", not
"Team launch ready".

## 0.10.5

Memory reads honestly. Experience search ranks by relevance first; the same team only
breaks ties, then the newest. A helper's past-work list leaves common words out of its query, and with
no match it says "Recent work (no matching entries)" instead of offering the newest as a best match; it
shows whole rows only, within 2 KiB and at most 10. A Compass line is shown whole or not at all (no
clipping that loses its condition), and a condition worded "when …" no longer reads "when when".

## 0.10.4

A helper's journal entry is its Done report itself, kept whole: PenguPool no longer types the
agent's compact command or reads its compaction summary, which mixed every task since the last
compact. Helpers are told how to write that report: a title of the subject and its result, one
task's transferable lesson (not the diff git holds), durable know-how dated, the evidence and its
limit, and never a credential's value. The owner's `pengupool experience export FILE` writes every entry
in full, and `experience import` takes a `drop` list (each with a reason) that it deletes first, so a
rebuild is one export and one import.

## 0.10.3

A typed answer to an ask or check-in (the owner's words PenguPool types into the member, such
as "Answer to your ask ID: …") answers only that: it no longer becomes the team's current task.

## 0.10.2

Three stability fixes in the Compass and journal. A line the owner wrote or confirmed holds
until they replace or delete it: it no longer fades with time, and evidence against it never sweeps it
(inferred lines still do both). A helper's done report waiting for its compaction is kept as its
journal entry when the host shuts down, and an entry with a summary keeps the report under it. A
Compass signal and its effects are written together, so none is left without the effects it had.

## 0.10.1

Two fixes to answers through the lead. The shown check reads the last 8192 characters of the
lead's previous reply, not 1500, so an id near the top of a long reply is no longer missed. A reply that failed no longer closes an ask; any
other reply from the asked member still does, also one still queued for a busy asker.

## 0.10.0

Release of 0.9.39 to 0.9.48 as one build: the Compass curation (0.9.39, 0.9.40), answers
through the lead (0.9.41, 0.9.47, 0.9.48), OpenCode and Local network removed (0.9.44, 0.9.45) and Sync
with GitHub waiting for a picked repository (0.9.46). No changes of its own.

## 0.9.48

The lead may ask PenguPool to decide a waiting item from the owner's Compass:
`pengupool answer ID --per-compass`. PenguPool decides, never the lead: only the owner's confident,
trusted lines (not permission lines), judged by a calibrated decision model at 0.9 for every ask and
check-in, once per item per Compass version, so a refused item is asked again only after the owner's
lines change. Owner-only asks are never decided this way. An ask is answered with the chosen option
("lead per Compass line <uid>"); a check-in gets triage's go-ahead quoting the line. The app's bell
lists what was decided for the owner, with "That was wrong" (a correction against the line, and a
notice to the member), and each team's settings have "Lead decides from your Compass" to turn it off.

## 0.9.47

The owner's words reach the whole subtree. Any active member above another on the team's
tree (a closed member between them doesn't break the chain) sees the questions waiting on the owner
below it, asks and check-ins, at most 20 listed, and carries the owner's answer with `pengupool
answer ITEM_ID` (`ask answer` stays as an alias). The previous reply must show the item's id and
quote its question as it stands: an ask's first 200 characters, a check-in's last 200 (case,
spacing, `>` and backticks aside), so a paraphrase answers nothing. A check-in (`checkin:<id>`) is
answered by typing the owner's whole prompt into the member as the owner's own words, with the app's
check-in guards; the gate records the session it came through, and both run logs carry the full
text. `pengupool ask --owner-only` marks a question only the owner may answer, and helpers are told
to use it when one of their own rules stops them. Every #63 guard stays.

## 0.9.46

Sync with GitHub starts only once the owner picks its repository. Turning it on with none
picked syncs nothing and creates nothing; Settings says to choose a repository, suggesting
pengupool-memory, which is created only if the owner saves that name. A config that already names a
repository syncs as before.

## 0.9.45

Removed: Local network (Settings, `--lan`, and the plain-HTTP pairing URL on the tailnet
name). Phones and other devices reach PenguPool only through Tailscale Serve; the host listens on
loopback alone and refuses any `--http` that is not a loopback address (`:PORT` means
`127.0.0.1:PORT`). A config.json with Local network on is ignored,
with a log line saying so.

## 0.9.44

OpenCode support is removed: it is no longer offered, launched or resumed, and its plugin
is gone. A stored OpenCode session fails to resume with a clear error ("OpenCode is no longer
supported"); start a new session on another agent. The plugin file earlier launches wrote stays on
disk, unread.

## 0.9.41

An ask the owner answers through the lead reaches the member as the owner's own prompt. When
the member is no longer waiting in `pengupool ask`, the owner's whole words are typed in as its next
prompt ("Answer to your ask ID: …"), credited to the owner, so the member's harness sees the owner's
prompt and not a teammate's relay; a waiting member still gets the answer from its wait, and a busy one
gets the words typed at its next stop, once. `pengupool ask "QUESTION" --option A --option B` keeps its options: flags after the question
were read as words of it.

## 0.9.40

A change of mind gets its own Compass line, and the Compass review shows lines that
contradict. When the owner's words only go against existing lines ("red is my favorite" after
"yellow"), the contradiction is recorded at once and the words are worded as a new line, so agents
still see the owner's current preference. With a decision model, the review lists preference lines
that contradict where their conditions overlap: a connected group is one item, each line shown with
its condition. The owner keeps one, and the lines that contradict it directly are deleted with their
evidence; a line that only contradicted another stays for the next review, and the kept line is
unchanged. A line edited since the review is refused ("refresh"). Without a decision model there are
no conflict items, and a review asks the model again only when a shown line changes.

## 0.9.39

The compass agents read holds the owner's prose lines only, guiding lines first, within 8 KiB
for the whole section. Permission answers ("The owner allows Bash for …") stay stored for answering
permission prompts but no longer fill agents' context, and every line is a candidate before any limit,
so a run of newer permission answers can no longer push the owner's preferences out. Each line shows
at most 360 characters, and a line that doesn't fit is skipped rather than ending the list, so one
long line can't hide the rest.

## 0.9.38

The owner can answer a child's waiting ask from the lead's session. The lead's context lists
its direct children's asks, and `pengupool ask answer ASK_ID [--option N]` carries the owner's answer.
The lead chooses no content: the answer is the owner's whole prompt, word for word (with anything
secret-looking left out; a prompt over 2000 characters is refused, never clipped), for the child to read. It is option N only when the whole prompt
is exactly N, "option N" or that option's text. It is accepted only when all of these hold:
- it comes from the lead's own process on this host;
- the lead's turn was opened by a prompt the owner typed;
- no teammate's message could have reached the lead since its previous reply: none pending, none
  delivered since, and no SendMessage to it let through since;
- the ask is a direct child's, made before that prompt, and the lead's previous reply showed it;
- that reply showed exactly one waiting question, or the owner's prompt names this one by its id.

A teammate's message, triage or a notice answers nothing. The answer is recorded as the owner's ("owner
via <session>") with the owner's words; harness permission prompts are not covered.

## 0.9.37

The host keeps each session's terminal history (2000 lines, tmux's default), and snapshots
carry it ahead of the screen (at most 512 KiB, newest lines first). The web app resets before every
snapshot, so it gets the history each time and every viewer shows the same one after a reconnect, a
resize or a session switch. `pengupool attach` writes snapshots into your terminal, so it gets the
history once, on attach. Memory: 112 bytes a cell, so about 27 MB per session at worst with full
120-column lines, 56 MB at 250 columns; typical output far less. Live output is unchanged, and so is
the phone and Muse API. Known limit: Claude Code repaints its live area in place (synchronized
output), and those repaints never become history lines, here or in any terminal
(stablyai/orca#18490).

## 0.9.36

A Claude SendMessage is checked against the session Claude actually delivers it to, the
Claude session of that name. A name shared with another team's session no longer slips past the
team check, and a name two Claude sessions share is refused with a pointer to `pengupool send
--to <session id>`.

## 0.9.35

Team members know each other by session id, not display name, so renaming a session no
longer breaks who reaches whom. The Team members list maps each session id to its current name,
and the send and reply commands PenguPool hands agents name the session id. Agents still call
teammates by display name when they talk to the owner. Sending by name still works.

## 0.9.34

Removed: the team group password backend, unused since v0.9.32 took away the browser
phone view: the team.lock and team.unlock calls, the phone unlock check and the stored password
verifiers. A state.json from an older version still loads; its stored verifiers are ignored, with
no error, and gone from state.json at the next save and from its backup, state.json.bak, at the
save after (backups you made yourself keep them). A team's iOS access still decides whether paired devices see
it.

## 0.9.33

The Muse companion (change detector, status card, answer cards, mini status site) ships
at tools/muse/companion. It uses only the paired-device API with a device token; it never holds the
owner's app token. The mini status site on this machine is a paired device of its own, and its URL
carries a key without which every page is 404. `/sessions` also gives each running agent's status
(working, idle...).

## 0.9.32

The PenguPool app stays on this machine. Over the network (Local network, the tailnet
name, Tailscale Serve) only the paired-device API and the health check answer; the app, its
WebSocket and every other route are 404 there, reachable on this machine or through an SSH
port forward. Removed: the browser phone view (the app opened without the token from a phone or
another machine on the network), and with it the team's group password, which only that view
asked for. Phones use a paired Muse device. A raw TCP forward you set up to the port (SSH,
socat, Serve in TCP mode) counts as this machine, as an SSH forward does; PenguPool's own Serve is
the HTTPS kind.

## 0.9.31

A paired Muse device manages your agent teams: `/sessions` shows each session's team,
role, parent and assignment; a member's ask the team left to you waits on `/next` (go on, reply,
dismiss); `POST /sessions/{id}/action` stops, interrupts or resumes an agent session, with no
error when it already is so; `POST /teams/{id}/members` asks for a team change that waits for
your allow. Teams without iOS access stay hidden, and no agent can use any of it.

## 0.9.30

An agent can put a question only you can settle to you directly (`pengupool ask
[--option A]... "question"`). It waits for your answer, given in the app's Approvals or from a
paired Muse device: one of its options, or a reply in your own words. Other agents cannot answer it. An ask left
unanswered for 15 minutes expires, and the agent goes on with a safe default of its own.

## 0.9.29

A session waiting on you shows what it asks (the permission, the question and its
choices, or the plan to approve) on hover in the app, in `session.list` and in the Muse app's
session list. It is still answered in the session's terminal.

## 0.9.28

The Muse app reaches PenguPool on this machine's own Tailscale name, without Serve
(Local network on); the pairing URL names it. With Local network on, the desktop app no longer
sits at Reconnecting. Pairing a name already paired, or with no name, says so (409, 400) instead
of 502. New guide: tools/muse/muse-app-management.md.

## 0.9.25

New session ▸ New worktree is back: an agent starts in a new worktree of a local
repository, kept in PenguPool's own folder, on a new branch (`pengupool/<name>` by default) or
an existing one.

## 0.9.8

New session and Add member start every agent on its own default model.
Removed: the Model field in New session and in Add member (`pengupool new --model` still
works, and a session resumes on its recorded model).

## 0.9.7

team roles LEAD, SME and HELPER replace the anchor (old anchor data is ignored).
Settings is grouped by topic (General, Agents, Decision model, GitHub, Local network,
Tailscale, Muse app, SSH hosts). New session offers installed agents only, plus Claude Code
(Ollama): Claude through `ollama launch claude` on Ollama's own default model (a missing model
is refused with the `ollama pull` to run). A session waiting on you reads "? Need input" with
a red outline. Muse sessions become ready when their prompt shows, so team messages reach them.
Removed: Set anchor; the Claude Code on Ollama card (address, model, "every session on
Ollama", which moves to New session's default); per-session Ollama models; Ollama for helpers,
team members and the other agents; GitHub Copilot and Gemini CLI from the pickers (their old
sessions still resume); the "(experimental)" labels.

## 0.9.6

the restore question after a reboot also offers Start fresh: the stopped sessions
leave the map and a team with none of its members running is closed (under Closed groups).
Nothing is deleted on disk; scrollback, worktrees, team notes and journals stay.

## 0.9.5

after a reboot or crash ended running sessions, the app asks whether to
restore them (agents resume their conversations). Sessions keep running through an
app quit and an update, and are not asked about.

## 0.9.4

the file preview shows Mermaid diagrams, PDFs and HTML that runs its own
scripts again, and follows a file as an agent writes it. The Tailscale setup is back:
the checklist in Phone connections, the Tailscale app's CLI found when it is not on
PATH, the approval link when Serve needs one, and Serve re-pointed after the host's
port changes.

## 0.9.3

tests hold the host to the app's build (the app restarts an older host;
the daemon writes the version line the app compares). Saving settings no longer
races a Muse device being revoked. `pengupool new` lists muse again.

## 0.9.2

the app again restarts a host that is not its own build (and one that holds
the store but does not answer), so after an update the host runs the new version;
0.9.0 had lost this. `make install` replaces the app in /Applications when it is
there.

## 0.9.1

a session opened by hand in a helper's folder works as that helper again
when the helper lives in a subfolder of its repository, so `experience search`
reaches its journal. Update checks look at this repository's releases (they
answered 404). A remote host whose PenguPool sits in the app, in a folder with a
space, is reached again.

## 0.9.0

updated host and app. Muse Code is an agent (plugin hooks, the hook answer
cap, Muse's read tools, the Muse app API and device pairing). No Teams page: group
settings and close are on the map's group frame, closed groups in the map's
background menu. Copilot and Gemini CLI are experimental agents (OpenCode was, until v0.9.44);
`pengupool doctor` can clean PenguPool v1 out of Claude's settings. A record
written by 0.4–0.8 opens: its search indexes are remade and the experience lessons
column is not kept; update every machine that shares the record together.

## 0.8.5

`pengupool doctor` checks the machine and only reads: PenguPool v1
leftovers, the agent CLIs, a leftover PenguPool MCP server, a Muse plugin that is
off or calls a missing binary or another store, and a host that is doubled, runs
from a disk image, or does not answer.

## 0.8.4

the Helper agent hub: the owner can set the hub's
repository in the Helper agents page; an install still on the old
pengupool-marketplace hub moves to pengupool-agent-hub once (helpers, keys and
journals follow); a bad catalog entry is skipped and named, not fatal.

## 0.8.3

a host that holds the store but no longer answers (run from a disk
image since ejected) is stopped, killed if it must be, and replaced.

## 0.8.2

the app replaces a running host that is not its own build (one from an
older or ejected disk image could not start sessions); a Muse session's hook
answer fits Muse's 16 KiB limit, and Muse's read tools pass a triage hold. Two builds
sharing one store (a dev app and a release app) restart each other's host at
each launch; the app's log says so.

## 0.8.1

the file preview draws Mermaid diagrams in Markdown, runs an HTML
page's scripts with its own assets (isolated), shows PDFs, and follows the
file as it changes; Muse sessions get their hooks again (the app replaces a
PenguPool plugin left from another build instead of failing on it).

## 0.8.0

the Teams page folds into the map (group settings and close on each
group's frame, closed groups from the background menu); a helper's journal
entries carry a one-line lesson from its Done report, and the helper sees the
matching entries with every task, each once per session.

## 0.7.1

a correction is read as a change of preference with PAHF's cue
phrases, and a narrower rule in it is kept as a new line; the drift
benchmark adds PAHF's shopping drift; PAHF credited.

## 0.7.0

Compass lines read as the owner's rule or only likely; search
stems words; hedged words weigh half; lines pulled both ways go to review
(restate or remove); a Gaussian belief runs in shadow beside the Beta one,
reported by `pengupool eval` with a drift benchmark.

## 0.6.2

PenguPool adds no questions beyond the agent's own: a tool call the
host cannot check goes to the agent's permissions, and agents check the
Compass before asking the owner anything else.

## 0.6.1

messages the owner queues while an agent is busy, joined by the
agent into one prompt, still count as the owner's.

## 0.6.0

terminal scrollback kept across session
switches, flexible teams (no size cap, drop on a group, split a subtree) and
backup renamed to sync; agent sessions are resumed automatically after a
power off or crash.

## 0.5.0

the Helper agent hub is `pengupool-agent-hub` (reads its
`.pengupool/catalog.json`); the agent picker lists only installed agents plus
a Terminal option for any other; Settings lists detected agents and drops the
OMP/pi binary-path fields.

## 0.4.0

harness-first. Muse gets hooks (context, Compass, journal), Codex,
OMP and pi promoted (Codex sandbox rule; OMP/pi binary path), Copilot,
Gemini and OpenCode removed; the separate Compass layer (`pengu` CLI, MCP,
owner API) folded into the built-in Compass with a one-time import; a
designated Muse app API with per-device pairing; Tailscale setup checklist.

## 0.3.0

Muse Code harness (interactive sessions in the app, MSP host
client with wire approvals, `muse exec` worker) alongside Claude Code
(account or Ollama-backed).

## 0.2.0

app base (host daemon/gateway/PTY workers, Electron shell,
full web terminal UI) rebranded as PenguPool AI, with the owner-confirmed
Compass integrated into session context and shipped as the `pengu` CLI + MCP
server in the same DMG.
