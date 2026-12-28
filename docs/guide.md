# Guide

Running several coding agents usually means repeating the same instructions in every session, losing
track of which one needs you, and re-explaining a project to an agent that did similar work last week.
PenguPool keeps your preferences in one Compass that every session reads, gives helpers a memory of
their finished jobs, and collects everything waiting on you in one place.

## Sessions

A session is one agent (or a plain terminal) running in its own terminal. Sessions run in workers
of their own, so they keep running when the app or its host restarts; the app reattaches to them.
An agent session that ended can be resumed from its own transcript; one that never got a prompt has
nothing saved, so it starts fresh in the same place.

## Teams and roles

A team is a tree of sessions. Each member's role comes from its place in the tree; nobody stores or
chooses it.

| Role | Who |
| --- | --- |
| **Lead** | The root of the tree. It combines the team's results and reports to you. It is a hub, not a boss: it cannot approve, merge or change the team's direction for you. |
| **Builder** | A member you added that works in a repository, usually in its own Git worktree under PenguPool's data folder. |
| **Helper** | A skill-backed agent from the Helper hub. It works outside the team's repositories and keeps its own journal across teams. |

Build a team by starting with a helper from Welcome, by dragging sessions onto each other on the
map, or by dragging a helper from the Helper pool onto a session. Helpers you add from Welcome or a
team request join under the Lead; to build a deeper tree (a builder with its own helpers, say), drag a
member onto another member on the map, and it moves there with everything under it. Members talk with
`pengupool send`, only to their parent and children on the tree; every message is recorded on the
team's message log.

A session stays in the folder it starts in. When an agent asks for a worktree of its own, PenguPool
makes it as a new card under that agent, without asking you (at most 3 running per agent and 5 per
team in 10 minutes, and that card makes no more), and the agent stays put; an agent on no team then
starts one as its Lead. A worktree an agent made some other way is offered on its card as *Open as
card…*. A card's branch is a label: a click selects the card, and *Switch branch…* is in the card's
right-click menu (Shift+F10 on a focused card). A helper picks only its agent, works in its own
folder on its main branch, and has no Switch branch; PenguPool refuses a branch switch of its folder or
a worktree it asks for while it runs.

When a member hands one of its children work (`Task:`, or `--type task`), your decision model checks
who should do it, whichever model it is. If it picks another running child, the task goes there and
the sender is told; the sender can send it back with `--override "<reason>"`, and the reason is
recorded. The pick, with the model's probability, is on the message. A message that
hands over no work, such as a note or a cancel, is not checked.

## Choosing a folder

Every form that asks for a folder lets you pick a recent project, type a path, or choose **Choose
folder…**. On the local desktop app this opens the system folder picker; you can also drop a folder
onto the field. In a browser or on an SSH host, the built-in picker shows Home and recent projects in
a sidebar. Use its back and forward buttons, breadcrumbs or editable path to move between folders,
search the current folder, show hidden folders, or create a new folder. Click a folder to select it;
double-click it or use its arrow to open it. The arrow keys move through the list, Enter opens the
selected folder, and Ctrl/⌘+Enter confirms the selection.

Typed paths can start with `~`, be surrounded by quotes, or be a local `file://` URL. The form checks
the path as you type. For a clone or a new helper, choose the parent folder and enter the new folder's
name; leave a new helper's location empty to store it in PenguPool's data folder. **Save as project**
adds a folder to your projects without starting an agent.

## Worktrees: one branch, one worktree, one session

Two agents editing one folder overwrite each other's changes. Git keeps work apart with worktrees:
each worktree is a folder of its own with its own branch checked out, and Git lets a branch be checked
out in only one worktree at a time. PenguPool builds on that: one branch, one worktree, one session.

- **New session › New worktree** makes the worktree in PenguPool's own folder, on a new branch or on
  an existing branch no other worktree has checked out. A branch in use is dimmed with who has it, in
  New session and in *Switch branch…*.
- **Local branches only.** A worktree starts from one of the repository's own local branches. Its
  folder is trusted when the repository is, so it never starts from a fork's or a remote's commits you
  haven't seen.
- **Working on a pull request's branch:** make a local branch of it first, then pick it under
  **Existing branch**: `git fetch origin <branch>` and `git branch <branch> origin/<branch>` (for a
  pull request from a fork, `git fetch origin pull/<number>/head:<branch>`). If another worktree (your
  editor's, another tool's) has the branch checked out, switch that one off it first.
- **Use this folder** uses a folder as it is. When another live session already works there, PenguPool
  asks before starting a second one: a second agent that only reads is fine, two that edit can
  overwrite each other's changes. A folder that isn't a Git repository gets a warning: nothing records what the agent
  changes, so there is no diff to review and no commit to go back to.

## The Compass

Your Compass is your preferences and restrictions, learned from your own words. When you tell any
session how you want things, PenguPool has that session word it as one general line,
merging it with a line that already says it. Edit, merge or delete lines in the Compass panel.

- Only your words become lines; an agent's words never do.
- Every session gets your Compass in its context, as data, at start and whenever it changes.
- A line is guidance. It never overrides an approval or answers a question for you.

## Helpers' journals

When a helper reports `Done: <title>` to its parent, that report becomes an entry in its journal,
unless your triage model is sure it is trivial or a duplicate of a recent entry (only a calibrated System One model can be sure); each decision is on
the helper's session log.
The next time the helper works, it starts with the index of its past jobs and the entries that
match the task, and reads one in full with `pengupool experience show`. Each journal is private to its
helper. You can list, open and delete entries on the Helpers page.

## Waiting on you

Questions, check-ins and permission prompts collect under the bell. Each shows who asks, their team,
the question with its options, and the agent's last words, so you can decide from there. Questions and
check-ins are answered right there; a permission prompt is answered in the agent's own terminal. A decision
model answers some check-ins for you from your recorded decisions; anything on the floor (pushes,
merges, deletions, releases and similar) still comes to you.

## Environment and API keys

Settings → **Environment** keeps the secrets the host uses itself. Today these are the decision
model's **API keys**. Each is a file in your store's `secrets/model` folder that only your account can
read (`0600`, in a `0700` folder). A key is never shown again once saved: you can **Replace** it or
**Delete** it, and Delete is off while a decision model uses it. API keys are never passed to agent
sessions or to the tools PenguPool runs.

A decision model's **API key** picks one of:

- **a saved key**, by name (or **Add a key…** to save one on the spot);
- **Environment variable…**, a variable such as `OPENAI_API_KEY` read from the host's own environment
  at each call. The app starts the host with a clean environment, so this is for a host you start
  yourself (`pengupool daemon` from a shell or a container, or `pengupool-ai serve` on a Linux server). If the variable isn't set, the
  model shows *isn't set in the host's environment*. The variable is removed from every session's
  environment.

Agents can't list, read, add or delete secrets; only you can, from the app or the browser.

**SSH passwords.** When you unlock an SSH host with its password and choose **Save the password**,
PenguPool keeps it in `secrets/ssh` in your store, in a file only your account can read; it no longer
uses the Keychain, so saving works on Linux too. **Forget password** removes it. A key in your ssh-agent
(`ssh-add <key>`) needs no saved password.

**Opening an SSH host.** PenguPool must already run there: install it, run `pengupool-ai serve` in
`tmux` on the host, and paste the signed-in link it prints into Settings → **SSH hosts** → **Paste
sign-in link**. If that machine runs the PenguPool app instead, its Settings → **SSH hosts** → **This
window in a browser** → **Copy sign-in link** copies the same link; paste it into **Paste sign-in link**
here, not into a browser. The app keeps the link's token in memory only, never on disk on either machine, so
after either host restarts you paste the link again. The app never installs, updates or restarts
PenguPool on an SSH host. Anything shown in a terminal or `tmux`, including the sign-in link `pengupool-ai serve` prints, is readable by agents and other programs running as you, and the link stays good until the host restarts. A browser keeps its sign-in in the tab's `sessionStorage`, which Chromium writes to its profile on disk, so a browser on the machine where your agents run is readable to them too.

**This window in a browser.** Settings → **SSH hosts** → **This window in a browser** shows the
address of the host this window uses (this machine's, or an SSH host's through its forward) and its
sign-in token, hidden until you press **Show**. **Open in browser** opens the bare address; paste the
token on its sign-in page (**Copy token** copies it, and the app clears it from the clipboard after 30
seconds, or when the app quits, if nothing else was copied; a clipboard manager or Universal
Clipboard may keep a copy). The token is never put in a link, so it stays out of the
browser's history. While it is on the clipboard or shown on screen, programs running as you can read
it, like the link `serve` prints; it changes each time that host starts.

In the app's window on this machine, **Copy sign-in link** copies the whole signed-in link
(`http://127.0.0.1:PORT/#token=…`, the form `pengupool-ai serve` prints), for another PenguPool app's
SSH hosts → **Paste sign-in link**, so you don't type the address and paste the token apart. It is
cleared from the clipboard like the token. Don't open it in a browser: a browser keeps links in its
history. It is not offered in an SSH host's window or in a browser, where the address may be a
forward's port, not the host's own.

**After an upgrade to 0.13.0.** Earlier releases kept these secrets in the macOS Keychain or in key
files. On its first start 0.13.0 clears them instead of moving them: a decision model's `keychain:`
and `keyfile:` keys, every saved SSH password and the old `keys/` folder. A banner at the top of every
Settings page lists what to enter again, until you dismiss it. Keys named by environment variable are kept.
On a Mac it also deletes the Keychain items this store's own records name, by exact name: the account
of each `keychain:` key, and the `PenguPool SSH` item of each host that had a saved password. If one
couldn't be deleted (a locked keychain, or a host started from an SSH login), `pengupool doctor` names it
and the next start from the desktop app tries again. Any other PenguPool item stays in the Keychain (one this store's records don't name, such as another
store's or an older install's). To remove one, open **Keychain Access**, search for `PenguPool`, and delete the
items whose kind is *application password* and whose name is `PenguPool` or `PenguPool SSH`.

## Restart and quit

Quitting the app leaves the host and its sessions running. Settings → General → **Restart host**
restarts the host; every session keeps running. **Shut down**, in the same place, stops every
session on this Mac, then the host, then the app (sessions on an SSH host keep running); a stopped session can be resumed later from its transcript.

After you update an agent (Claude Code, Grok, Codex, pi or OMP), **Restart all** (Settings → Agents, or
the map's toolbar) restarts every agent session running on this Mac on the new version, one at a time, in its
team and folder. A session mid-turn or waiting on you restarts only once its turn ends, and a
message sent to a session while it restarts reaches the restarted session. **Restart & resume** on
a busy session asks whether to cut its turn off now or wait for it to end.
