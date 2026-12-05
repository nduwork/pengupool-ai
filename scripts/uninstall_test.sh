#!/bin/sh
# Checks that uninstall.sh --purge deletes only this version's data folder. Runs in a temporary
# HOME with a stand-in app and stand-in hosts, and stubs osascript, so no real app or daemon is touched.
#   scripts/uninstall_test.sh
set -eu
unset PENGUPOOL_HOME PENGUPOOL_APP_DIR PENGUPOOL_SYSTEM_APPS # a developer's own settings must never reach the script under test
cd "$(dirname "$0")"
T=$(mktemp -d)
T=$(cd "$T" && pwd -P)
trap '[ -f "$T/hosts" ] && while read -r p; do kill -KILL "$p" 2>/dev/null || true; done <"$T/hosts"; chmod -R u+w "$T"; rm -rf "$T"' EXIT
mkdir -p "$T/bin" "$T/home" "$T/app/PenguPool AI.app"
printf '#!/bin/sh\nexit 0\n' >"$T/bin/osascript"
chmod +x "$T/bin/osascript"
run() { HOME="$T/home" PATH="$T/bin:$PATH" PENGUPOOL_APP_DIR="$T/app/PenguPool AI.app" sh ./uninstall.sh "$@" >/dev/null; }
fail() { echo "uninstall_test: $*" >&2; exit 1; }

# PENGUPOOL_HOME holds other files: --purge removes v2 and keeps them.
PH="$T/home/shared"
mkdir -p "$PH/v2/logs" && touch "$PH/v2/state.json" "$PH/keep-me"
(PENGUPOOL_HOME="$PH" run --purge) # a subshell: sh 3.2 keeps a prefix assignment after a function call
[ -e "$PH/v2" ] && fail "v2 was not removed"
[ -e "$PH/keep-me" ] || fail "a file beside v2 in PENGUPOOL_HOME was deleted"
[ -e "$T/app/PenguPool AI.app" ] && fail "the app was not removed"

# The default home: v2 goes, and the then-empty ~/.pengupool-ai with it.
mkdir -p "$T/app/PenguPool AI.app" "$T/home/.pengupool-ai/v2" && touch "$T/home/.pengupool-ai/v2/state.json"
run --purge
[ -e "$T/home/.pengupool-ai" ] && fail "the empty ~/.pengupool-ai was kept"

# A store made from 0.12.4 on is ~/.pengupool-ai itself: --purge removes it; a v2 folder that holds no
# store (no state.json) does not make it the store.
mkdir -p "$T/app/PenguPool AI.app" "$T/home/.pengupool-ai/logs" && touch "$T/home/.pengupool-ai/state.json"
run
[ -f "$T/home/.pengupool-ai/state.json" ] || fail "the ~/.pengupool-ai store was removed without --purge"
mkdir -p "$T/app/PenguPool AI.app"
run --purge
[ -e "$T/home/.pengupool-ai" ] && fail "--purge kept the ~/.pengupool-ai store"
[ -d "$T/home" ] || fail "--purge went above the store"

# Without --purge the data stays.
mkdir -p "$T/app/PenguPool AI.app" "$T/home/.pengupool-ai/v2"
run
[ -d "$T/home/.pengupool-ai/v2" ] || fail "data removed without --purge"
# Only this store's host is stopped: another store's keeps running. Stand-in hosts hold their lock.
cat >"$T/bin/pengupool" <<'HOST'
#!/bin/sh
mkdir -p "$3"; echo $$ >"$3/daemon.lock"; exec 3<"$3/daemon.lock"
while :; do sleep 1; done
HOST
chmod +x "$T/bin/pengupool"
host() {
  "$T/bin/pengupool" daemon --store "$1" & HOSTPID=$!; echo "$HOSTPID" >>"$T/hosts"
  for _ in $(seq 1 40); do lsof -a -p "$HOSTPID" -Fn 2>/dev/null | grep -q 'daemon.lock$' && return; sleep 0.1; done
  fail "the stand-in host did not take its lock"
}
host "$T/home/one/v2"; ONE=$HOSTPID
host "$T/home/two/v2"; TWO=$HOSTPID
mkdir -p "$T/app/PenguPool AI.app"
(PENGUPOOL_HOME="$T/home/one" run)
for _ in $(seq 1 20); do kill -0 "$ONE" 2>/dev/null || break; sleep 0.1; done
kill -0 "$ONE" 2>/dev/null && fail "this store's host is still running"
kill -0 "$TWO" 2>/dev/null || fail "another store's host was stopped"
grep -q 'pgrep.*daemon' uninstall.sh && fail "uninstall.sh still finds hosts with pgrep"

# A worker of this store stops the uninstall, whether the host recorded it (state.json) or not (its
# handshake file in the store's run folder); another store's worker does not. Stand-in workers are
# named as the real ones are, so pgrep sees "pengupool worker --session-id ID".
mkdir -p "$T/wbin" && printf '#!/bin/sh\nwhile :; do sleep 1; done\n' >"$T/wbin/pengupool" && chmod +x "$T/wbin/pengupool"
worker() { "$T/wbin/pengupool" worker --session-id "$1" & echo $! >>"$T/hosts"; sleep 0.3; }
W="$T/home/w"
mkdir -p "$W/v2/run" "$T/app/PenguPool AI.app"
worker sess-recorded-1
echo '{"sessions":[{"id":"sess-recorded-1"}]}' >"$W/v2/state.json"
(PENGUPOOL_HOME="$W" run 2>/dev/null) && fail "a recorded worker of this store did not stop the uninstall"
[ -d "$T/app/PenguPool AI.app" ] || fail "the app was removed while this store's worker runs"
echo '{"sessions":[]}' >"$W/v2/state.json"
worker sess-unrecorded-1
touch "$W/v2/run/sess-unrecorded-1.json"
(PENGUPOOL_HOME="$W" run 2>/dev/null) && fail "an unrecorded worker (handshake only) did not stop the uninstall"
rm "$W/v2/run/sess-unrecorded-1.json"
(PENGUPOOL_HOME="$W" run) || fail "another store's workers stopped the uninstall"
[ -e "$T/app/PenguPool AI.app" ] && fail "the app was not removed"

# The app is asked to quit by its own path, and only when that copy runs: never by bundle id.
grep -q 'application id' uninstall.sh && fail "uninstall.sh quits by bundle id"
printf '#!/bin/sh\necho "$@" >>"%s/osascript.log"\n' "$T" >"$T/bin/osascript"
# A process whose command line starts with the app's executable path, as the real app's does.
bash -c 'exec -a "$1" sleep 60' _ "$T/app/PenguPool AI.app/Contents/MacOS/PenguPool AI" & APPPID=$!; echo $APPPID >>"$T/hosts"; sleep 0.3
run
grep -qF "tell application \"$T/app/PenguPool AI.app\" to quit" "$T/osascript.log" 2>/dev/null || fail "the running app was not asked to quit by its path"
rm -f "$T/osascript.log"
kill "$APPPID"; wait "$APPPID" 2>/dev/null || true # the stub osascript quits nothing
mkdir -p "$T/app/PenguPool AI.app"
run
[ -e "$T/osascript.log" ] && fail "an app that is not running was asked to quit"

# PENGUPOOL_APP_DIR is deleted with rm -rf: a folder that holds the app, a relative path, a symbolic link
# or HOME itself is refused, and nothing is removed.
mkdir -p "$T/home/Tools/PenguPool AI.app" "$T/home/Tools/other-tool" && touch "$T/home/Tools/other-tool/keep"
mkdir -p "$T/home/rel" && ln -s "$T/home/Tools/PenguPool AI.app" "$T/home/rel/PenguPool AI.app"
for dir in "$T/home/Tools" "$T/home" "Tools/PenguPool AI.app" "$T/home/rel/PenguPool AI.app"; do
  (cd "$T/home" && HOME="$T/home" PATH="$T/bin:$PATH" PENGUPOOL_APP_DIR="$dir" sh "$OLDPWD/uninstall.sh" >/dev/null 2>&1) && fail "PENGUPOOL_APP_DIR=$dir was not refused"
done
[ -f "$T/home/Tools/other-tool/keep" ] && [ -d "$T/home/Tools/PenguPool AI.app" ] || fail "a refused PENGUPOOL_APP_DIR removed something"
rm -rf "$T/home/Tools" "$T/home/rel"

# Without PENGUPOOL_APP_DIR the app is the one make install replaces: /Applications first (a stand-in
# here), then ~/Applications. A second copy is named, not removed.
mkdir -p "$T/sys/PenguPool AI.app/Contents/Resources/bin" "$T/home/Applications/PenguPool AI.app/Contents/Resources/bin" "$T/home/.local/bin"
touch "$T/home/Applications/PenguPool AI.app/Contents/Resources/bin/pengupool"
ln -s "$T/home/Applications/PenguPool AI.app/Contents/Resources/bin/pengupool" "$T/home/.local/bin/pengupool-ai"
out=$(HOME="$T/home" PATH="$T/bin:$PATH" PENGUPOOL_SYSTEM_APPS="$T/sys" sh ./uninstall.sh)
[ -e "$T/sys/PenguPool AI.app" ] && fail "the /Applications copy, which make install replaces, was not removed"
[ -d "$T/home/Applications/PenguPool AI.app" ] || fail "the ~/Applications copy was removed too"
printf '%s' "$out" | grep -qF "another copy is still at $T/home/Applications/PenguPool AI.app" || fail "the other copy was not named: $out"
[ -L "$T/home/.local/bin/pengupool-ai" ] || fail "the link into the copy that stays was removed"
# A copy it cannot delete stops the uninstall with an error, and the link into it stays.
chmod 500 "$T/home/Applications"
(HOME="$T/home" PATH="$T/bin:$PATH" PENGUPOOL_SYSTEM_APPS="$T/sys" sh ./uninstall.sh >/dev/null 2>&1) && fail "a copy it could not remove did not fail the uninstall"
chmod 700 "$T/home/Applications"
[ -L "$T/home/.local/bin/pengupool-ai" ] || fail "the link was removed though its copy could not be"
HOME="$T/home" PATH="$T/bin:$PATH" PENGUPOOL_SYSTEM_APPS="$T/sys" sh ./uninstall.sh >/dev/null
[ -e "$T/home/Applications/PenguPool AI.app" ] && fail "the ~/Applications copy was not removed once it was the only one"
[ -L "$T/home/.local/bin/pengupool-ai" ] && fail "the link into the removed copy was kept"
# PENGUPOOL_APP_DIR spelled another way (a doubled slash, through a linked folder) still takes the link with the app.
mkdir -p "$T/home/Apps/PenguPool AI.app/Contents/Resources/bin" && touch "$T/home/Apps/PenguPool AI.app/Contents/Resources/bin/pengupool"
ln -s "$T/home/Apps/PenguPool AI.app/Contents/Resources/bin/pengupool" "$T/home/.local/bin/pengupool-ai"
ln -s "$T/home/Apps" "$T/home/AppsLink"
(HOME="$T/home" PATH="$T/bin:$PATH" PENGUPOOL_APP_DIR="$T/home/AppsLink//PenguPool AI.app" sh ./uninstall.sh >/dev/null)
[ -e "$T/home/Apps/PenguPool AI.app" ] && fail "the app named through a linked folder was not removed"
[ -L "$T/home/.local/bin/pengupool-ai" ] && fail "the link into an app named another way was kept"
rm -f "$T/home/AppsLink"
# A default ~/Applications copy that is itself a symbolic link to an app elsewhere: only that link goes, and
# the CLI link into the real app stays.
mkdir -p "$T/real/PenguPool AI.app/Contents/Resources/bin" && touch "$T/real/PenguPool AI.app/Contents/Resources/bin/pengupool"
ln -s "$T/real/PenguPool AI.app" "$T/home/Applications/PenguPool AI.app"
ln -s "$T/real/PenguPool AI.app/Contents/Resources/bin/pengupool" "$T/home/.local/bin/pengupool-ai"
(HOME="$T/home" PATH="$T/bin:$PATH" PENGUPOOL_SYSTEM_APPS="$T/sys" sh ./uninstall.sh >/dev/null)
[ -d "$T/real/PenguPool AI.app" ] || fail "the real app behind a linked ~/Applications copy was removed"
[ -L "$T/home/.local/bin/pengupool-ai" ] || fail "the link into the real app behind a linked copy was removed"
rm -f "$T/home/.local/bin/pengupool-ai"
echo "uninstall_test: ok"
