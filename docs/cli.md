# Command line

The app includes the `pengupool` command-line tool, at
`/Applications/PenguPool AI.app/Contents/Resources/bin/pengupool` when you installed from the disk
image. Building from source with `make install` also links it into `~/.local/bin` as `pengupool-ai`, as the
[Linux installer](install.md#linux-server) does: on a Linux server the command is `pengupool-ai`. Inside agent
sessions PenguPool passes the full path. `pengupool help` lists every command with its flags; the tables below
cover the common ones. The store is `~/.pengupool-ai` (override with
`--store`, or `PENGUPOOL_HOME`, which keeps it in `$PENGUPOOL_HOME/v2`). A store made before 0.12.4 lives in
`~/.pengupool-ai/v2` and stays there: when that folder holds a store, PenguPool keeps using it.

## Your own terminal

| Command | Does |
| --- | --- |
| `new [--name N] [--cwd DIR] [--harness claude\|grok\|codex\|pi\|omp] [--model M]` | Refused since 0.13.1: start sessions in the app |
| `ls [--json]` | List sessions |
| `attach <session>` | Attach this terminal to a session |
| `kill <session>` | Refused since 0.13.1: stop sessions in the app |
| `web [--store DIR]` | Print the running host's browser address. Never a token: only `serve` shows one, once, in its terminal |
| `doctor [--fix [--yes]] [--restore [ID]]` | Check this machine: agent CLIs, the Keychain items left to clear after an upgrade (macOS), what reaches the Compass. `--fix` and `--restore` are the app's since 0.13.1 |
| `experience export FILE` / `experience import FILE` | Back up or restore helpers' journals. Refused from a terminal since 0.13.1 |
| `daemon [--store DIR] [--http ADDR]` | Run the host yourself (the app normally does this). `--http` takes a loopback address (`:PORT` means `127.0.0.1:PORT`); without it, `127.0.0.1:7787`, or a free port if that is taken |
| `serve [--store DIR] [--http ADDR]` | Run the host in the foreground for a browser (a [Linux server](install.md#linux-server)): prints the signed-in link, and inside SSH the tunnel line, to this terminal only; the token is kept nowhere else |
| `server list [--json]` | List the hosts running for your account, on any store |
| `server stop PORT\|ADDRESS\|--store DIR` | Stop one host; its sessions keep running |
| `version` | Print the version |

## Inside an agent session

Agents run these themselves; PenguPool tells each agent the exact command, with the tool's full path
quoted.

| Command | Does |
| --- | --- |
| `send --to MEMBER [--type tell\|task\|ask\|done\|blocked] TEXT` | Message a teammate (parent or child on the team's tree) |
| `search WORDS` | Search your Compass and the helper's own journal |
| `experience search WORDS` / `experience show ID` | A helper's own journal entries |
| `ask [--owner-only] [--option O]... QUESTION` | Ask you a question; waits for the answer |
| `answer ITEM_ID` | Carry your answer, typed in this session, to a question waiting below it on the team's tree |
| `team request add --skill S \| remove MEMBER` | Ask you to change who is on the team |
| `compass word` | Word your last words as Compass lines, when PenguPool asks this session to |
| `decide` | Ask your decision model typed questions (JSON in, JSON out) |

The commands in this table can be allowed without a prompt (see
[Agent permissions](harnesses.md#agent-permissions)); every other command still asks. The host checks
each call either way: requests that change teams, approvals or the Compass come from agents only as
requests you answer.

For agent clients, see [the owner WebSocket API](websocket-api.md).
