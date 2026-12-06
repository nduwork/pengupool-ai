#!/bin/sh
# The Linux install end to end, as a fresh account on a clean machine (CI runs it in a container as a
# non-root user): install.sh from a release folder (the tarball for this machine, its .sha256 and
# install.sh, from scripts/package-linux.sh), then `pengupool-ai serve`, an update while it serves, and
# `pengupool-ai server stop`. Asserts nothing is written outside $HOME, one PATH line, serve on
# 127.0.0.1:7787 within 10 s, the host stopped by the update with how to start it again, and no token
# at rest: none in any log or output file (serve's stdout here is a file, not a terminal), none in the
# store, and web prints the address only.
#   scripts/install_e2e.sh RELEASE_DIR
set -eu
REL=$1
fail() {
  echo "install_e2e: $*" >&2
  exit 1
}
case "$(uname -m)" in x86_64 | amd64) A=amd64 ;; *) A=arm64 ;; esac
P=$(ls "$REL"/PenguPool-AI-*-linux-$A.tar.gz)
install() { env -i PATH=/usr/bin:/bin HOME="$HOME" SHELL=/bin/bash PENGUPOOL_TARBALL="$P" sh "$REL/install.sh"; }
marker=$(mktemp)
install >"$HOME/install.out" 2>&1 || { cat "$HOME/install.out"; fail "install failed"; }
outside=$(find / -xdev -newer "$marker" -type f ! -path "$HOME/*" ! -path "$marker" ! -path '/proc/*' ! -path '/sys/*' ! -path '/dev/*' 2>/dev/null | head -n 5)
[ -z "$outside" ] || fail "wrote outside HOME: $outside"
[ "$(grep -c '# added by PenguPool AI' "$HOME/.profile")" = 1 ] || fail "PATH line in ~/.profile"
BIN="$HOME/.local/bin/pengupool-ai"
"$BIN" version | grep -q '^pengupool ' || fail "the installed binary does not run"

nohup "$BIN" serve >"$HOME/serve.out" 2>"$HOME/serve.err" &
i=0
until grep -q 'http://127.0.0.1:7787/' "$HOME/serve.out" 2>/dev/null; do
  i=$((i + 1))
  [ "$i" -lt 100 ] || { cat "$HOME/serve.err"; fail "serve printed no address on 127.0.0.1:7787 within 10 s"; }
  sleep 0.1
done
grep -q 'only in the terminal that started this host' "$HOME/serve.out" || fail "serve to a file does not say where the token is shown"
[ "$("$BIN" web)" = "http://127.0.0.1:7787/" ] || fail "web printed more than the address"
# No token at rest: no signed-in link in anything written, and no token file in the store.
notoken() {
  if grep -rlF -- '#token=' "$HOME/serve.out" "$HOME/serve.err" "$HOME/install.out" "$HOME/update.out" "$HOME/.pengupool-ai" 2>/dev/null; then
    fail "a signed-in link is in the file(s) above"
  fi
  [ ! -e "$HOME/.pengupool-ai/run/hub.token" ] || fail "the store holds a token file"
}
: >"$HOME/update.out"
notoken

install >"$HOME/update.out" 2>&1 || { cat "$HOME/update.out"; fail "update failed"; }
grep -q 'stopping the host' "$HOME/update.out" || fail "the update did not stop the host"
grep -q 'Start it again in a terminal (tmux keeps it running): pengupool-ai serve' "$HOME/update.out" || { cat "$HOME/update.out"; fail "the update did not say how to start the host again"; }
"$BIN" server list | grep -q 'No PenguPool host is running' || fail "the update started a host"
notoken
nohup "$BIN" serve >"$HOME/serve.out" 2>"$HOME/serve.err" &
i=0
until grep -q 'http://127.0.0.1:7787/' "$HOME/serve.out" 2>/dev/null; do
  i=$((i + 1))
  [ "$i" -lt 100 ] || { cat "$HOME/serve.err"; fail "serve after the update printed no address within 10 s"; }
  sleep 0.1
done
notoken
"$BIN" server list | grep -q 'http://127.0.0.1:7787/' || fail "server list does not show the host"
"$BIN" server stop 7787 || fail "server stop failed"
"$BIN" server list | grep -q 'No PenguPool host is running' || fail "the host still runs"
echo "install_e2e: ok"
