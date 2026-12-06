# Contributing

Thanks for helping. Bugs and feature ideas go in
[Issues](https://github.com/nduwork/pengupool-ai/issues/new/choose); changes come as pull requests.

## Build from source

You need macOS on Apple Silicon, Go 1.26.1 and Node 22.

```bash
make install    # build PenguPool AI.app (Electron, with the Go host inside), install it, link the CLI
make app        # build the app into desktop/dist/mac-arm64 without installing it
make dist       # the disk image, build/PenguPool-AI-<version>-mac-arm64.dmg
make web        # the browser app, into internal/webapp/dist (embedded in the host)
make linux      # the Linux server host: build/PenguPool-AI-<version>-linux-{amd64,arm64}.tar.gz, their .sha256 and build/install.sh (needs only Go)
make uninstall  # remove the app and the CLI link; your data in ~/.pengupool-ai stays
```

## Test

```bash
go test ./...                 # the Go suite (make test adds -race)
cd web && npx vitest run      # the web app's unit tests
bash scripts/smoke.sh         # host smoke test: daemon, PTY session, attach, worker adoption
make test-scripts             # the install, uninstall and release scripts' own tests
cd desktop && npm test        # the desktop app's tests; on a Mac they also run the update script
```

Tests never touch your real home: anything that writes an agent's settings runs on a temporary
directory.

## Docs site

The site (`docs/site`, Astro Starlight) renders README.md, `docs/*.md`, this file and CHANGELOG.md, so edit
those, never the copies under `docs/site/src/content/docs`. Only `docs/site/src/content/docs/index.mdx`, the
home page, lives in the site. You need Node 22.

```bash
cd docs/site && npm ci && npm run build   # the site into docs/site/dist; fails on a broken internal link
cd docs/site && npm run dev               # serve it on localhost while you edit
```

The `pages` workflow deploys it to GitHub Pages after each release, or with "Run workflow".

## Releasing

Releases are built, signed and notarized on the maintainer's Mac, with the Developer ID identity in that Mac's
keychain, and published by nduworker:

1. Bump `Version` in `cmd/pengupool/main.go`, add the release's entry to `CHANGELOG.md`, and merge to main.
2. In the Actions tab, open **release** and choose **Run workflow** on main. On the maintainer's Mac runner the
   job builds the disk image (`make dist`), checks that it is stapled and accepted by Gatekeeper, builds the
   Linux tarballs (`make linux`, each checked against its `.sha256`), and only then publishes them with
   `install.sh` (`make publish`, the one step given a token). Only nduworker can start it, and only on main;
   the runner refuses any other job before its first step (`scripts/release-runner-gate.sh`, checked by
   `scripts/release-runner-gate_test.sh`). The gate knows the account, not the person: anything holding
   nduworker's GitHub login can start a release, so an agent asks the maintainer before it does.
   The job signs with the Developer ID identity in the runner's keychain, and notarizes with an App Store Connect
   API key from the `release` environment's secrets `ASC_KEY_P8`, `ASC_KEY_ID` and `ASC_ISSUER_ID`. Only main
   can use that environment, and only the job's build step gets them.

`make release` still works by hand, notarizing with the keychain profile `pengupool` unless all three
`ASC_*` variables are set: on a clean checkout of the latest main (it refuses another commit or
uncommitted changes), it builds the disk image (`make dist`) and the Linux tarballs (`make linux`), then `make publish` creates release
`v<version>` at that commit (or uses it if it already exists) and attaches the image, the Linux tarballs with their
`.sha256` and `install.sh` (it refuses if any is missing). Re-running replaces them. When the
new release is the latest, older releases lose their disk images and Linux tarballs; a prerelease or a backport
keeps them.

Pull requests and pushes to main are tested on the maintainer's Mac (`test.yml`), and on GitHub-hosted Ubuntu
runners: the whole Go suite (`go-linux`), and the Linux install end to end in Debian and busybox
(`linux-install`). Pull requests from forks never run on the maintainer's Mac: the test runner refuses them before their first step, even when a run is approved
(`scripts/test-runner-gate.sh`, checked by `scripts/test-runner-gate_test.sh`), and no pull request reaches the
release runner. To merge a fork's pull request, a maintainer reads its changes, then pushes its commits to a
branch here, and the tests run on that branch's pull request: they run on the maintainer's Mac.

## How it fits together

```
 PenguPool AI.app (Electron, desktop/)        browser (web/, built into internal/webapp/dist)
          │  loads the web app, starts the host        │
          └────────────── gateway (internal/gateway) ──┘   unix socket for the CLI, loopback HTTP/WebSocket
                                   │
                            pool (internal/pool): teams, sessions, helpers, Compass, triage
                       ┌───────────┼───────────────┬───────────────────┐
             hub (internal/hub)  store (JSON)   agentdb (SQLite)   decision (System One)
                  │               state/config   Compass, journals   triage questions
         workers (internal/session): one PTY per session, outliving the host
                  │
         agents launched with PenguPool hooks (internal/harness)
```

| Package | Role |
| --- | --- |
| `cmd/pengupool` | The CLI and the host daemon entry point |
| `internal/pool` | PenguPool's domain: repositories, sessions, teams, helpers, the Compass, triage, the Muse app API |
| `internal/harness` | How each agent is launched, resumed and hooked; the agent permission rules |
| `internal/hub`, `internal/session`, `internal/vt` | Workers: one PTY per session, its terminal state, adoption after a host restart |
| `internal/gateway` | The daemon's front door: unix socket, HTTP and WebSocket, the Muse device API |
| `internal/store` | Durable state as JSON in the store (`store.DefaultDir`: `~/.pengupool-ai`, an existing `~/.pengupool-ai/v2`, or `$PENGUPOOL_HOME/v2`) |
| `internal/agentdb` | The record: Compass lines, helpers' journals, gates (SQLite) |
| `internal/decision` | The System One triage client |
| `internal/node` | SSH hosts the app can switch to |
| `internal/pool/skilltemplate` | Templates shipped inside helpers; changing them changes the product |
| `web/` | The React app (Vite, Tailwind, Radix) |
| `desktop/` | The Electron shell |
| `tools/muse/` | The Muse app guide and the Muse companion |

## Pull requests

- Keep a change small and about one thing; describe what it changes and how you checked it.
- Add or update a test for logic you change. Run the Go and web suites before you push.
- If you change the web app, rebuild `internal/webapp/dist` (`make web`) and commit it; the host
  embeds it.
- A user-facing change bumps the version in `cmd/pengupool/main.go`, `desktop/package.json`,
  `desktop/package-lock.json`, `web/package.json` and `web/package-lock.json`, and adds an entry at the top
  of [CHANGELOG.md](CHANGELOG.md).
- Keep the PR description in step with the code when you push more commits.
- Never include API keys, tokens, customer data or private paths in code, tests, logs or screenshots.
