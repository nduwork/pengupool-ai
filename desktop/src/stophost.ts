// The text of scripts/lib/stop-host.sh, byte for byte (update.test.ts checks it), for the generated
// update script, which runs with no repository at hand. Edit the .sh file and copy it here.
export const STOP_HOST_SH = `# stop-host.sh: find and stop the PenguPool host that owns one store. POSIX sh; safe under set -eu.
# No dollar-brace, backquote or backslash here: desktop/src/stophost.ts carries this text verbatim.

# store_host STORE: sets HOST_PID to the pid of the host that owns STORE, or to "" when there is none.
# HOST_UNSURE names a pengupool host whose open files can't be read: it may own STORE, so nothing that
# needs the store free (an uninstall's purge) may go ahead.
# The pid comes from the store's own lock; the process must be a pengupool host and must hold that
# very lock open, so a stale lock whose pid now belongs to another program or another store's host
# is never matched.
store_host() {
  HOST_PID=
  HOST_UNSURE=
  [ -d "$1" ] || return 0
  _sh_dir=$(cd "$1" && pwd -P) || return 0
  _sh_pid=$(head -n 1 "$_sh_dir/daemon.lock" 2>/dev/null | tr -cd '0-9') || return 0
  [ -n "$_sh_pid" ] || return 0
  if [ -d /proc/self/fd ]; then # Linux: /proc, no ps -ww or lsof needed (busybox has neither)
    _sh_cmd=$(tr '[:cntrl:]' ' ' <"/proc/$_sh_pid/cmdline" 2>/dev/null) || return 0
  else
    _sh_cmd=$(ps -ww -o command= -p "$_sh_pid" 2>/dev/null) || return 0
  fi
  case "$_sh_cmd" in
  *pengupool*" daemon" | *pengupool*" daemon "* | *pengupool*" serve" | *pengupool*" serve "*) ;;
  *) return 0 ;;
  esac
  if holds_open "$_sh_pid" "$_sh_dir/daemon.lock"; then
    HOST_PID=$_sh_pid
  elif [ "$?" = 2 ]; then
    HOST_UNSURE=$_sh_pid
  fi
  return 0
}

# holds_open PID FILE: 0 when the process has FILE open, 1 when not, 2 when its open files can't be read.
holds_open() {
  if [ -d /proc/self/fd ]; then
    [ -d "/proc/$1" ] || return 1
    ls "/proc/$1/fd" >/dev/null 2>&1 || return 2
    for _sh_fd in /proc/"$1"/fd/*; do
      [ "$(readlink "$_sh_fd" 2>/dev/null)" != "$2" ] || return 0
    done
    return 1
  fi
  lsof -a -p "$1" -Fn 2>/dev/null | grep -qxF "n$2"
}

# stop_store_host STORE [TRIES]: SIGTERM, then wait TRIES half-seconds (default 20, 10 s).
# Returns 0 when there was no host or it exited; 1 when it still runs (HOST_PID names it); 2 when a
# host's open files can't be read, so whether it owns STORE is unknown (HOST_UNSURE names it).
stop_store_host() {
  store_host "$1"
  [ -z "$HOST_UNSURE" ] || return 2
  [ -n "$HOST_PID" ] || return 0
  _sh_n=20
  [ "$#" -lt 2 ] || _sh_n=$2
  kill "$HOST_PID" 2>/dev/null || return 0
  _sh_i=0
  while kill -0 "$HOST_PID" 2>/dev/null; do
    _sh_i=$((_sh_i + 1))
    [ "$_sh_i" -lt "$_sh_n" ] || return 1
    sleep 0.5
  done
  return 0
}
`;
