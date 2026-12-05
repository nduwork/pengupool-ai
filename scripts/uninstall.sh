#!/bin/sh
# Removes PenguPool AI.app and the `pengupool-ai` link: everything `make install`
# or the prebuilt app put on this Mac. On Linux, what scripts/install.sh put there: the host in
# ~/.local/share/pengupool-ai, the link, and the marked PATH line. The agents' memory, logs, Compass and team records
# in the store (~/.pengupool-ai, or ~/.pengupool-ai/v2 for a store made before 0.12.4) stay unless --purge.
#   scripts/uninstall.sh            remove the app and the links, keep the data
#   scripts/uninstall.sh --purge    also delete the store in use (memory, Compass, logs: gone for good);
#                                   with PENGUPOOL_HOME, only its v2, nothing else in the folder
# PENGUPOOL_HOME moves the data folder as for the app; PENGUPOOL_APP_DIR names the app to remove.
set -eu
PATH="$PATH:/usr/sbin:/usr/bin:/bin" # lsof, ps and pgrep, whatever PATH it was started with
# The app as make install finds it: /Applications (the disk image's place) when it is there, else ~/Applications.
SYS="${PENGUPOOL_SYSTEM_APPS:-/Applications}" # a stand-in folder in uninstall_test.sh only
APP="$SYS/PenguPool AI.app"
OTHER="$HOME/Applications/PenguPool AI.app"
[ -d "$APP" ] || { APP="$OTHER"; OTHER="$SYS/PenguPool AI.app"; }
if [ -n "${PENGUPOOL_APP_DIR:-}" ]; then
  # It is deleted with rm -rf: only an absolute path to a PenguPool AI.app itself, never a folder that holds one.
  case "$PENGUPOOL_APP_DIR" in
    /*"/PenguPool AI.app" | /*"/PenguPool AI.app/") ;;
    *) echo "PENGUPOOL_APP_DIR must be the absolute path of a PenguPool AI.app, not $PENGUPOOL_APP_DIR" >&2; exit 1 ;;
  esac
  APP="${PENGUPOOL_APP_DIR%/}"
  if [ -L "$APP" ]; then
    echo "PENGUPOOL_APP_DIR is a symbolic link; name the app itself, not $APP" >&2
    exit 1
  fi
  OTHER=""
fi
# A relative PENGUPOOL_HOME would resolve against wherever this runs: --purge must never guess.
if [ "${1:-}" = "--purge" ] && [ -n "${PENGUPOOL_HOME:-}" ]; then
  case "$PENGUPOOL_HOME" in
  /*) ;;
  *) echo "PENGUPOOL_HOME must be an absolute path for --purge, not $PENGUPOOL_HOME; nothing was removed" >&2; exit 1 ;;
  esac
fi
LINK="$HOME/.local/bin/pengupool-ai"
PENGU_LINK="$HOME/.local/bin/pengu" # left by v0.2–v0.3, which shipped the pengu CLI
. "$(dirname "$0")/lib/store-dir.sh"
DATA=$(store_dir) # the store in use, as the app and the CLI decide
CLI="$APP/Contents/Resources/bin/pengupool"
LINUX=""
SHARE="$HOME/.local/share/pengupool-ai"
if [ "$(uname -s)" = Linux ]; then LINUX=1 CLI="$LINK"; fi
sha256() { if command -v sha256sum >/dev/null 2>&1; then sha256sum; else shasum -a 256; fi; }
# Each process's command line, one per line: /proc on Linux (slim images have no pgrep), else pgrep.
workers_running() {
  if [ -n "$LINUX" ]; then
    for f in /proc/[0-9]*/cmdline; do tr '[:cntrl:]' ' ' <"$f" 2>/dev/null && echo; done | grep "pengupool.* worker --session-id" || true
  else
    pgrep -l -f "pengupool worker --session-id" 2>/dev/null
  fi
}

# Running sessions are the owner's work: stop them in the app first.
if [ -x "$CLI" ] && "$CLI" ls --json 2>/dev/null | grep -q '"state": "running"'; then
  echo "PenguPool AI still has running sessions:" >&2
  "$CLI" ls >&2 || true
  echo "Stop them in the app, then run this again." >&2
  exit 1
fi

# A session's worker outlives its host, and ls needs a running host. A worker counts when its session is
# this store's (its id is in the store's state.json, or its handshake file is in the store's run folder,
# for a worker the host never recorded): another store's PenguPool, or a developer's build, is left alone.
# A check that cannot run stops too. A store path too long for a socket keeps its run folder in
# $TMPDIR/pengupool-<sha256 of the path, 8 hex>, as session.RunDir does.
rc=0
workers=$(workers_running) || rc=$?
if [ "$rc" -gt 1 ]; then
  echo "Could not check for running PenguPool AI sessions (pgrep failed)." >&2
  echo "Stop them in the app, then run this again." >&2
  exit 1
fi
tmp=${TMPDIR:-/tmp}
fb="${tmp%/}/pengupool-$(printf '%s' "$DATA" | sha256 | cut -c1-8)"
for id in $(printf '%s\n' "$workers" | sed -n 's/.*--session-id \([^ ]*\).*/\1/p'); do
  if [ -f "$DATA/run/$id.json" ] || [ -f "$fb/$id.json" ] ||
    { [ -f "$DATA/state.json" ] && grep -qF "\"$id\"" "$DATA/state.json"; }; then
    echo "PenguPool AI still has running sessions (pengupool worker processes)." >&2
    echo "Stop them in the app, then run this again." >&2
    exit 1
  fi
done

# This app, only if it is the copy running (by its path), not any PenguPool AI.
app_re="^$(printf '%s' "$APP" | sed 's/[][\\.^$*+?(){}|/]/\\&/g')/Contents/MacOS/"
if [ -z "$LINUX" ] && pgrep -f "$app_re" >/dev/null 2>&1; then
  osascript -e "tell application \"$APP\" to quit" >/dev/null 2>&1 || true
fi
# Only this store's host; another store's keeps running.
. "$(dirname "$0")/lib/stop-host.sh"
rc=0
stop_store_host "$DATA" || rc=$?
if [ "$rc" = 2 ]; then
  echo "A PenguPool host (pid $HOST_UNSURE) may own $DATA, but its open files can't be read." >&2
  echo "Stop it, then run this again; nothing was removed." >&2
  exit 1
fi
[ "$rc" = 0 ] || kill -KILL "$HOST_PID" 2>/dev/null || true

# A link names the app by its real path. Only the folder is resolved: an app that is itself a symbolic link loses
# just that link (rm -rf), so a link into the real app it points at stays.
APP_REAL="$(cd "$(dirname "$APP")" 2>/dev/null && pwd -P || dirname "$APP")/PenguPool AI.app"
if [ -d "$APP" ]; then
  # A copy it may not delete (a root-owned /Applications one, say) stops here: the link and the data stay with it.
  rm -rf "$APP" || { echo "could not remove $APP; the link and the data are kept. Remove it in Finder, then run this again." >&2; exit 1; }
  echo "removed $APP"
fi
[ -n "$OTHER" ] && [ -d "$OTHER" ] && echo "another copy is still at $OTHER; remove it with PENGUPOOL_APP_DIR=\"$OTHER\" $0"
# The link only when it points into the copy just removed: a link to another copy keeps working.
case "$(readlink "$LINK" 2>/dev/null || true)" in
"$APP"/* | "$APP_REAL"/*) rm "$LINK" && echo "removed $LINK" ;;
esac
# Linux: the link into the installed host and the host's versions.
if [ -n "$LINUX" ]; then
  case "$(readlink "$LINK" 2>/dev/null || true)" in
  "$SHARE"/*) rm "$LINK" && echo "removed $LINK" ;;
  esac
  if [ -d "$SHARE" ] && [ ! -L "$SHARE" ]; then rm -rf "$SHARE" && echo "removed $SHARE"; fi
fi
# The PATH line install.sh or make install added, by its mark.
for f in "$HOME/.zprofile" "$HOME/.bash_profile" "$HOME/.profile"; do
  if [ ! -f "$f" ] || ! grep -qF '# added by PenguPool AI' "$f"; then continue; fi
  # The marked line and the blank line install.sh put before it go. Written back over the same file,
  # so its owner, mode and any link to it stay.
  awk '
    index($0, "# added by PenguPool AI") { blank = 0; next }
    blank { print ""; blank = 0 }
    $0 == "" { blank = 1; next }
    { print }
    END { if (blank) print "" }
  ' "$f" >"$f.pengupool-tmp" || { rm -f "$f.pengupool-tmp"; continue; }
  cat "$f.pengupool-tmp" >"$f" && rm -f "$f.pengupool-tmp" && echo "removed the PATH line from $f"
done
# Only our own: a pengu link into a PenguPool app, never someone else's pengu.
case "$(readlink "$PENGU_LINK" 2>/dev/null || true)" in
*PenguPool*) rm "$PENGU_LINK" && echo "removed $PENGU_LINK" ;;
esac
if [ "${1:-}" = "--purge" ]; then
  # Only the store: PENGUPOOL_HOME may be a folder that holds other things.
  if [ -d "$DATA" ]; then rm -rf "$DATA" && echo "removed $DATA"; fi
  case "$DATA" in
  */v2) rmdir "$(dirname "$DATA")" 2>/dev/null || true ;; # the parent too, only when nothing else is in it
  esac
else
  echo "kept $DATA (agents' memory, Compass, logs); --purge deletes it"
fi
