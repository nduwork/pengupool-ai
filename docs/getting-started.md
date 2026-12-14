# Getting started

## What you need

- A Mac with Apple Silicon, or a Linux server (x86_64 or arm64) used from a browser
  ([Linux server](install.md#linux-server)).
- At least one coding agent installed and signed in on its own: Claude Code, Grok, Codex, pi or OMP. This
  walkthrough uses **Claude Code**. PenguPool runs the agents it finds on your login `PATH`; it never
  installs or signs in to them.
- A decision model for triage: a System One model, local through [Ollama](https://ollama.com) or
  online. PenguPool uses it to decide where your preferences belong, whether a check-in can go on and
  who does a task. It is required.

## Install or update

Install the app from the latest release, and update it from the title bar's update pill (on a Linux
server, the pill shows the install line to run again): [Install and update](install.md). Your sessions, settings and record live in `~/.pengupool-ai`
(set `PENGUPOOL_HOME` to move it) and are kept across updates. An install from before 0.12.4 keeps its
store in `~/.pengupool-ai/v2`.

## First launch: the Setup card and Welcome

An empty Workspace shows the map, with a **Setup** card in the sidebar. It has five rows, and each
row opens the setting that fixes it. **Welcome** adds two ways to start (*Start with a helper*,
*Start in a folder*) beside the same card. It is off by default: open it from the empty map's
*show Welcome* link or Settings → General → **Open Welcome**.

| Setup row | Done when |
| --- | --- |
| Git | Git is installed. On a Mac it comes with Apple's Command Line Tools: Settings › Agents gives the command (`xcode-select --install`), and macOS then shows its own install dialog |
| Agent | at least one supported agent is installed. Settings › Agents gives each missing agent's install command |
| Decision model | a model is in use for triage (it passed its check) |
| Agent permissions | you chose either way |
| GitHub | a GitHub account is signed in through the GitHub CLI (Settings › GitHub). The sign-in page opens in the app by itself once GitHub's code is there; in a browser or on a phone, open the link shown with the code |

Turn on *Show Welcome when Workspace is empty* in Settings → General to see Welcome whenever the
Workspace is empty.

## Set the decision model

For **Local hosted**, install [Ollama](https://ollama.com) and pull PenguPool's default System One model,
about 1.5 GB. Its model record requires Ollama 0.40.4 or later:

```bash
ollama pull tev1:0.8b
```

General chat models don't pass the check: triage needs a model with Ollama's *decision* capability.
Until one is pulled, the Model list offers no model to use.

Then Settings → **Decision model**:

1. Pick **Local hosted** (a System One decision model served by Ollama) or **Online / cloud** (a System
   One endpoint).
2. Fill in the address and model. An online model needs an API key: pick one saved under
   Settings → **Environment**, choose **Add a key…** to save one there, or name an environment
   variable ([Environment and API keys](guide.md#environment-and-api-keys)). Then **Save provider**.
3. **Check connection.** PenguPool asks the model a yes/no, a pick-one and a score question with
   plain answers, and shows how it did.
4. When the check passes, **Use for triage**.

The status line under the buttons always says where the saved settings stand. Saving again means
checking again. Until a model is in use, a banner says so and memory work waits.

## Decide agent permissions

Agents in a team message each other and search past work with PenguPool's command-line tool, and
each call can stop on the agent's own permission prompt. Settings → Agents → **Agent permissions** lets
Claude Code and Codex run PenguPool's team commands without asking: `send`, `search`, `experience
search`, `experience show`, `ask`, `answer`, `decide`, `team request add`, `team request remove` and
`compass word`.
Nothing else is included; PenguPool still checks every call. Turning it off removes exactly what PenguPool wrote.
Details: [Agents (harnesses)](harnesses.md#agent-permissions).

## Start your first session

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../assets/screenshots/screen-start-dark.webp">
  <img alt="Start with a helper: team-lead-agent leads a new team; research-agent and pr-review-agent are ticked from the suggested list" src="../assets/screenshots/screen-start-light.webp">
</picture>

- **Start with a helper.** Starts a new team led by team-lead-agent. Tick the installed helpers you want
  (seven common ones are suggested; search reaches the rest), choose the work folder they will use,
  select an installed agent in the agent picker, and **Start team**. The lead alone needs no folder. team-lead-agent and the other
  helpers come from the Helper hub (the *Helpers* page).
  On a fresh install no helper is installed yet. In 0.12.2, install team-lead-agent first: **Helpers**,
  find team-lead-agent under *Available*, **Install**. From 0.12.3, *Start team* installs it for you.
  Install other helpers the same way.
- **Start in a folder** (⌘N, also *New session* in the sidebar). One agent in a folder, a new worktree
  of a repository, or a fresh clone.

### A first task with Claude Code

Choose **Start in a folder**, select a small demo repository and pick **Claude Code**. Ask it to inspect
the project and propose one small improvement, with a clear question for you before changing it.

When it needs you (a question, a permission prompt, or a check-in at the end of a turn) it appears
under the bell as **Waiting on you**, and as a notification. Answer the question there. Permission prompts
are answered in the agent's terminal.

Each agent uses its own default model; PenguPool passes one only when you set it. To start a session
on another model (a cheaper one for a quick check, say), start it from the
[command line](cli.md) with `--model`, for example `pengupool new --model haiku` for Claude Code, or
switch models inside the agent (Claude Code's `/model`). The New session and Start team dialogs have
no model field.

Next: the [Guide](guide.md).
