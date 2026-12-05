#!/bin/sh
# The Linux install end to end, as a fresh account on a clean machine (CI runs it in a container as a
# non-root user): install.sh from a release folder (the tarball for this machine, its .sha256 and
# install.sh, from scripts/package-linux.sh), then `pengupool-ai serve`, an update while it serves, and
# `pengupool-ai server stop`. Asserts nothing is written outside $HOME, one PATH line, serve on
# 127.0.0.1:7787 within 10 s, the host restarted by the update, and the token (taken from
# `pengupool-ai web`, a canary) in no log or output file: serve's stdout here is a file, not a terminal.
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
grep -q 'pengupool-ai web' "$HOME/serve.out" || fail "serve to a file does not point to pengupool-ai web"
# canary: the token as web prints it, looked for in everything written so far.
canary() {
  tok=$("$BIN" web | sed -n 's/.*#token=//p')
  [ -n "$tok" ] || fail "pengupool-ai web printed no signed-in link"
  if grep -rlF -- "$tok" "$HOME/serve.out" "$HOME/serve.err" "$HOME/install.out" "$HOME/update.out" "$HOME/.pengupool-ai/logs" 2>/dev/null; then
    fail "the token is in the file(s) above"
  fi
}
: >"$HOME/update.out"
canary

install >"$HOME/update.out" 2>&1 || { cat "$HOME/update.out"; fail "update failed"; }
grep -q 'stopping the host' "$HOME/update.out" || fail "the update did not stop the host"
grep -q 'started the host again' "$HOME/update.out" || { cat "$HOME/update.out"; fail "the update did not restart the host"; }
grep -q "run 'pengupool-ai web'" "$HOME/update.out" || fail "the update, not in a terminal, did not point to pengupool-ai web"
old=$tok # the restarted host has a new token: wait for it, then look for it everywhere
i=0
until now=$("$BIN" web 2>/dev/null | sed -n 's/.*#token=//p') && [ -n "$now" ] && [ "$now" != "$old" ]; do
  i=$((i + 1))
  [ "$i" -lt 100 ] || fail "the restarted host gave no new link within 10 s"
  sleep 0.1
done
canary
"$BIN" server list | grep -q 'http://127.0.0.1:7787/' || fail "server list does not show the host"
"$BIN" server stop 7787 || fail "server stop failed"
"$BIN" server list | grep -q 'No PenguPool host is running' || fail "the host still runs"
echo "install_e2e: ok"
