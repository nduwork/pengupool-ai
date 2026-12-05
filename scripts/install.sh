#!/bin/sh
# Installs the PenguPool AI host on a Linux server (x86_64 or arm64) from a GitHub release:
#
#   curl -fsSL https://github.com/nduwork/pengupool-ai/releases/latest/download/install.sh | sh
#
# The host goes into ~/.local/share/pengupool-ai/<version>/pengupool-ai, linked as
# ~/.local/bin/pengupool-ai. As you, never with sudo, and nothing outside your home folder. POSIX sh
# (dash, busybox ash); needs curl, tar and gzip. On a Mac, install the disk image instead.
#
# The tarball is checked against the release's .sha256 before anything is touched, and refused when a
# member is absolute, climbs out with .., or is not a plain file or folder. That proves the download is
# the file the release holds; trust rests on who can publish releases in the repository.
#
# A host running on your store is stopped (its sessions keep running) and started again from the new
# version, on the same --http address. Earlier versions are removed. When ~/.local/bin is not on your
# PATH, one marked line adds it to your login shell's file (zsh: ~/.zprofile; bash: ~/.bash_profile if
# you have one, else ~/.profile); for another shell the line is printed for you to add. Your data
# (~/.pengupool-ai, or $PENGUPOOL_HOME/v2) is left alone.
#
#   PENGUPOOL_VERSION=v0.13.0     install that release instead of the latest
#   PENGUPOOL_TARBALL=/path/x.tar.gz   install a local tarball (its .sha256 beside it), for testing a build
#
# Everything is in main, called on the last line: a download cut short runs nothing.
set -eu

REPO=nduwork/pengupool-ai
NAME=pengupool-ai
step() { printf '==> %s\n' "$*"; }
die() {
  printf 'pengupool-ai install: %s\n' "$*" >&2
  exit 1
}
sha256() { if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1"; else shasum -a 256 "$1"; fi | awk '{print $1}'; }
# The login shell: $SHELL, else the account's (getent, 5 s at most), else sh.
login_shell() {
  _s=${SHELL:-}
  # getent may ask a directory service that hangs: 5 s at most where timeout(1) exists (coreutils, busybox).
  _to=
  command -v timeout >/dev/null 2>&1 && _to="timeout 5"
  # shellcheck disable=SC2086 # _to is a command and its argument, or nothing
  [ -n "$_s" ] || _s=$($_to getent passwd "$(id -un)" 2>/dev/null | cut -d: -f7) || true
  printf '%s\n' "${_s:-/bin/sh}"
}
# The store, decided as store.DefaultDir does (scripts/lib/store-dir.sh, verbatim).
store_dir() { _sd_b="$HOME/.pengupool-ai"; _sd_s() { [ -f "$1/state.json" ] || [ -f "$1/state.json.bak" ] || [ -f "$1/config.json" ]; }; if [ -n "${PENGUPOOL_HOME:-}" ]; then printf '%s\n' "${PENGUPOOL_HOME%/}/v2"; elif ! _sd_s "$_sd_b" && _sd_s "$_sd_b/v2"; then printf '%s\n' "$_sd_b/v2"; else printf '%s\n' "$_sd_b"; fi; }
is_tag() { printf '%s\n' "$1" | grep -Eqx 'v[0-9]+\.[0-9]+\.[0-9]+([-.][0-9A-Za-z.]+)?'; }

# The tarball and its .sha256 into $TMP: a local one, else the release's.
fetch() {
  if [ -n "${PENGUPOOL_TARBALL:-}" ]; then
    step "using local $PENGUPOOL_TARBALL"
    cp "$PENGUPOOL_TARBALL" "$PENGUPOOL_TARBALL.sha256" "$TMP/"
    return
  fi
  command -v curl >/dev/null 2>&1 || die "installing needs curl"
  if [ -n "${PENGUPOOL_VERSION:-}" ]; then
    tag=$PENGUPOOL_VERSION
  else
    # The latest release's page redirects to .../tag/vX.Y.Z: no API call, no rate limit.
    tag=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/$REPO/releases/latest") || die "could not reach github.com"
    tag=${tag##*/}
  fi
  is_tag "$tag" || die "not a release tag: '$tag' (PENGUPOOL_VERSION takes vX.Y.Z)"
  pkg="PenguPool-AI-${tag#v}-linux-$ARCH.tar.gz"
  step "downloading $pkg ($tag)"
  for f in "$pkg" "$pkg.sha256"; do
    curl -fsSL -o "$TMP/$f" "https://github.com/$REPO/releases/download/$tag/$f" || die "could not download $f from release $tag (nothing was installed)"
  done
}

# The host that owns $STORE: the pid in its lock, when that process is a pengupool daemon or serve and
# holds the store's very lock open (as scripts/lib/stop-host.sh decides). Stopped, its --http kept,
# and noted in HOST so restore starts it again.
stop_host() {
  [ -d "$STORE" ] || return 0
  _dir=$(cd "$STORE" && pwd -P)
  _pid=$(head -n 1 "$_dir/daemon.lock" 2>/dev/null | tr -cd '0-9') || true
  [ -n "$_pid" ] || return 0
  _cmd=$(tr '[:cntrl:]' ' ' <"/proc/$_pid/cmdline" 2>/dev/null) || return 0
  case "$_cmd" in
  *pengupool*" daemon "* | *pengupool*" serve "* | *pengupool*" daemon" | *pengupool*" serve") ;;
  *) return 0 ;;
  esac
  _held=
  for _fd in /proc/"$_pid"/fd/*; do
    [ "$(readlink "$_fd" 2>/dev/null)" != "$_dir/daemon.lock" ] || _held=1
  done
  [ -n "$_held" ] || return 0
  HOST_HTTP=$(printf '%s\n' "$_cmd" | sed -n 's/.* --http[= ]\([^ ]*\).*/\1/p')
  step "stopping the host (pid $_pid); its sessions keep running"
  kill "$_pid" || die "could not stop the host (pid $_pid); stop it and run this again (nothing was installed)"
  _i=0
  while kill -0 "$_pid" 2>/dev/null; do
    _i=$((_i + 1))
    [ "$_i" -lt 20 ] || die "the host (pid $_pid) did not stop; stop it and run this again (nothing was installed)"
    sleep 0.5
  done
  HOST=$_pid
}

# Bring back the host that was running: as `pengupool-ai daemon` (serve would print its token into
# the log), same store and address. A new host means a new token: the fresh link goes to this terminal,
# and only to a terminal (an installer run by a script or a service gets the pointer to web).
restore() {
  [ -n "$HOST" ] && [ -x "$BIN" ] || return 0
  mkdir -p "$STORE/logs"
  if [ -n "$HOST_HTTP" ]; then
    nohup "$BIN" daemon --store "$STORE" --http "$HOST_HTTP" >>"$STORE/logs/daemon.log" 2>&1 </dev/null &
  else
    nohup "$BIN" daemon --store "$STORE" >>"$STORE/logs/daemon.log" 2>&1 </dev/null &
  fi
  step "started the host again (log: $STORE/logs/daemon.log)"
  if [ ! -t 1 ]; then
    step "run 'pengupool-ai web' in your terminal for a fresh browser link"
    return 0
  fi
  _i=0
  while [ "$_i" -lt 40 ]; do
    _now=$(head -n 1 "$STORE/daemon.lock" 2>/dev/null | tr -cd '0-9') || true
    if [ -n "$_now" ] && [ "$_now" != "$HOST" ] && kill -0 "$_now" 2>/dev/null; then
      _link=$("$BIN" web --store "$STORE" 2>/dev/null) || _link=
      case "$_link" in *"#token="*)
        step "open PenguPool in your browser again: $_link"
        return 0
        ;;
      esac
    fi
    _i=$((_i + 1))
    sleep 0.5
  done
  step "run 'pengupool-ai web' for a fresh browser link once the host is up"
}

# When ~/.local/bin is not on PATH: one marked line in the login shell's file, once.
path_line() {
  case ":$PATH:" in *":$HOME/.local/bin:"*) return 0 ;; esac
  # shellcheck disable=SC2016 # $HOME and $PATH are the login shell's, expanded there
  _line='export PATH="$HOME/.local/bin:$PATH" # added by PenguPool AI'
  _sh=$(login_shell)
  case "${_sh##*/}" in
  zsh) _file="$HOME/.zprofile" ;;
  bash) if [ -f "$HOME/.bash_profile" ]; then _file="$HOME/.bash_profile"; else _file="$HOME/.profile"; fi ;;
  *)
    step "add ~/.local/bin to your PATH; for a POSIX shell: $_line"
    return 0
    ;;
  esac
  if ! grep -qF '# added by PenguPool AI' "$_file" 2>/dev/null; then
    printf '\n%s\n' "$_line" >>"$_file"
    step "added ~/.local/bin to your PATH in $_file (open a new terminal, or run: . $_file)"
  fi
}

main() {
  HOST="" HOST_HTTP="" BIN=""
  [ "$(uname -s)" = Linux ] || die "this installer is for Linux servers; on a Mac, install the disk image from the release page"
  case "$(uname -m)" in
  x86_64 | amd64) ARCH=amd64 ;;
  aarch64 | arm64) ARCH=arm64 ;;
  *) die "PenguPool AI runs on Linux x86_64 or arm64, not $(uname -m)" ;;
  esac
  [ -n "${HOME:-}" ] && [ -d "$HOME" ] || die "HOME is not set to a folder"
  command -v tar >/dev/null 2>&1 || die "installing needs tar"
  STORE=$(store_dir)
  share="$HOME/.local/share/$NAME"
  mkdir -p "$share" "$HOME/.local/bin"
  # The scratch folder is under your home too: nothing is written outside it.
  TMP=$(mktemp -d "$share/.install.XXXXXX")
  trap 'rm -rf "$TMP"' EXIT
  trap 'exit 1' HUP INT TERM

  # 1. The tarball and its checksum: exactly one of each.
  fetch
  set -- "$TMP"/PenguPool-AI-*-linux-"$ARCH".tar.gz
  [ "$#" = 1 ] && [ -f "$1" ] || die "expected one PenguPool-AI-*-linux-$ARCH.tar.gz, found none or several"
  pkg=$1
  [ -f "$pkg.sha256" ] || die "the release has no ${pkg##*/}.sha256"

  # 2. Verify this tarball (not whichever file the .sha256 names), check its members, unpack.
  step "verifying ${pkg##*/} against ${pkg##*/}.sha256"
  want=$(awk '{print $1; exit}' "$pkg.sha256")
  got=$(sha256 "$pkg")
  [ -n "$want" ] && [ "$got" = "$want" ] || die "checksum mismatch ($got, the release says $want): nothing was installed"
  tar -tzf "$pkg" >"$TMP/members" || die "the tarball can't be read (nothing was installed)"
  if grep -qE '^/|(^|/)\.\.(/|$)' "$TMP/members"; then
    die "the tarball has a member outside its folder ($(grep -E '^/|(^|/)\.\.(/|$)' "$TMP/members" | head -n 1)); nothing was installed"
  fi
  # Only files and folders: a link (l; h, a hard link) or a device could point a later member outside.
  # The first column of tar -tv is the type, in GNU tar, bsdtar and busybox alike.
  tar -tvzf "$pkg" >"$TMP/types" || die "the tarball can't be read (nothing was installed)"
  # bsdtar lists a hard link as "link to", busybox as "->", whatever the first column says.
  if grep -qv '^[-d]' "$TMP/types" || grep -qE ' link to | -> ' "$TMP/types"; then
    die "the tarball has a member that is not a file or folder ($(grep -vE '^[-d]' "$TMP/types" | head -n 1)$(grep -E ' link to | -> ' "$TMP/types" | head -n 1)); nothing was installed"
  fi
  mkdir "$TMP/x"
  tar -xzf "$pkg" -C "$TMP/x"
  set -- "$TMP"/x/"$NAME"-*
  [ "$#" = 1 ] && [ -d "$1" ] || die "the tarball holds no $NAME-<version> folder (nothing was installed)"
  ver=${1##*/"$NAME"-}
  printf '%s\n' "$ver" | grep -Eqx '[0-9][0-9A-Za-z.-]*' || die "the tarball's folder $NAME-$ver is not a version (nothing was installed)"
  [ -f "$1/$NAME" ] && [ ! -L "$1/$NAME" ] || die "the tarball holds no $NAME (nothing was installed)"

  # 3. The new binary goes beside where it will live and must run there (a home folder mounted noexec
  # can't run it) before anything running is stopped.
  dest="$share/$ver"
  BIN="$dest/$NAME"
  mkdir -p "$dest"
  cp "$1/$NAME" "$dest/.$NAME.new"
  chmod 755 "$dest/.$NAME.new"
  if ! got=$("$dest/.$NAME.new" version 2>&1); then
    rm -f "$dest/.$NAME.new"
    rmdir "$dest" 2>/dev/null || true
    die "the new $NAME does not run in $dest ($got); is your home folder mounted noexec? (nothing was installed)"
  fi
  link="$HOME/.local/bin/$NAME"
  [ ! -d "$link" ] || [ -L "$link" ] || die "$link is a folder; remove it and run this again (nothing was installed)"

  # 4. Stop the store's host, put the new binary in place, link it in one rename.
  trap 'restore; rm -rf "$TMP"' EXIT
  stop_host
  mv -f "$dest/.$NAME.new" "$BIN" # a rename: a running copy keeps its file
  step "installed $BIN ($got)"
  # A link to a folder would take the new link inside it (mv has no -T everywhere): it goes first.
  if [ -L "$link" ] && [ -d "$link" ]; then rm -f "$link"; fi
  # A temporary link in the same folder moved over the old one: pengupool-ai always resolves.
  ln -s "$BIN" "$HOME/.local/bin/.$NAME.$$"
  mv -f "$HOME/.local/bin/.$NAME.$$" "$link"
  step "linked $link"
  # Earlier versions: only folders named like a version, holding the binary, under this one folder.
  for d in "$share"/*; do
    [ "$d" != "$dest" ] && [ -d "$d" ] && [ ! -L "$d" ] && [ -e "$d/$NAME" ] || continue
    printf '%s\n' "${d##*/}" | grep -Eqx '[0-9][0-9A-Za-z.-]*' || continue
    rm -rf "$d" && step "removed the earlier version ${d##*/}"
  done
  path_line
  step "done; your data in $STORE was not touched"
  if [ -z "$HOST" ]; then
    step "start the host with: $NAME serve   (it listens on 127.0.0.1:7787 only)"
    step "from your own machine, tunnel to it: ssh -N -L 7787:127.0.0.1:7787 $(id -un)@$(hostname 2>/dev/null || echo this-server), then open the link $NAME serve prints"
  fi
}

main "$@"
