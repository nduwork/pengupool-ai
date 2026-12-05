#!/bin/sh
# Checks scripts/install.sh on Linux with a fake HOME and stand-in tarballs (a stub pengupool-ai, no
# download): the install and link, the PATH line once per login shell, earlier versions removed, and
# every refusal (checksum, a member outside the folder, a link member) leaving nothing installed; then
# uninstall.sh's Linux branch.
#   scripts/install_test.sh      (skips on anything but Linux)
set -eu
cd "$(dirname "$0")"
[ "$(uname -s)" = Linux ] || { echo "install_test: skipped (Linux only)"; exit 0; }
T=$(mktemp -d)
trap 'rm -rf "$T"' EXIT
fail() { echo "install_test: $*" >&2; exit 1; }
sha() { if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1"; else shasum -a 256 "$1"; fi; }
INSTALL=$(pwd)/install.sh

# pkg VERSION [extra]: a tarball in $T/rel, with its .sha256. extra: dotdot, abs or link adds a bad member.
pkg() {
  rm -rf "$T/rel" "$T/src" && mkdir -p "$T/rel" "$T/src/pengupool-ai-$1"
  printf '#!/bin/sh\necho "pengupool %s (protocol v1)"\n' "$1" >"$T/src/pengupool-ai-$1/pengupool-ai"
  chmod 755 "$T/src/pengupool-ai-$1/pengupool-ai"
  set -- "$1" "${2:-}" "pengupool-ai-$1"
  case "$2" in
  link) ln -s /etc/passwd "$T/src/$3/evil" ;;
  hard) ln "$T/src/$3/pengupool-ai" "$T/src/$3/evil" ;;
  dotdot) mkdir -p "$T/src/x" && echo x >"$T/src/x/evil" ;;
  esac
  f="$T/rel/PenguPool-AI-$1-linux-$ARCH.tar.gz"
  case "$2" in
  dotdot) (cd "$T/src/$3" && tar -czf "$f" -P ../"$3"/pengupool-ai ../x/evil) ;;
  abs) (cd "$T/src" && tar -czf "$f" -P "$3" /etc/hostname) ;;
  *) (cd "$T/src" && tar -czf "$f" "$3") ;;
  esac
  (cd "$T/rel" && sha "${f##*/}" >"${f##*/}.sha256")
  PKG=$f
}
# run SHELL: the installer as in a fresh login, HOME fake, ~/.local/bin off PATH.
run() {
  env -i PATH=/usr/bin:/bin HOME="$T/home" SHELL="$1" PENGUPOOL_TARBALL="$PKG" sh "$INSTALL" >"$T/out" 2>&1
}
case "$(uname -m)" in x86_64 | amd64) ARCH=amd64 ;; *) ARCH=arm64 ;; esac
mkdir -p "$T/home"

# 1. A first install: the binary, the link, the PATH line in ~/.profile (bash, no ~/.bash_profile).
pkg 0.13.0
run /bin/bash || { cat "$T/out"; fail "case 1: install failed"; }
[ "$(readlink "$T/home/.local/bin/pengupool-ai")" = "$T/home/.local/share/pengupool-ai/0.13.0/pengupool-ai" ] || fail "case 1: link $(readlink "$T/home/.local/bin/pengupool-ai")"
"$T/home/.local/bin/pengupool-ai" version | grep -q "pengupool 0.13.0" || fail "case 1: the linked binary does not run"
[ "$(grep -c '# added by PenguPool AI' "$T/home/.profile")" = 1 ] || fail "case 1: PATH line"
[ -z "$(find "$T/home/.local/share/pengupool-ai" -name '.install.*')" ] || fail "case 1: scratch folder left"
grep -q "pengupool-ai serve" "$T/out" || fail "case 1: no next step printed"

# 2. Again, then a newer version: the PATH line stays one line; the earlier version goes.
run /bin/bash || fail "case 2: reinstall failed"
pkg 0.13.1
run /bin/bash || { cat "$T/out"; fail "case 2: update failed"; }
[ "$(grep -c '# added by PenguPool AI' "$T/home/.profile")" = 1 ] || fail "case 2: PATH line added twice"
[ ! -e "$T/home/.local/share/pengupool-ai/0.13.0" ] || fail "case 2: the earlier version was kept"
"$T/home/.local/bin/pengupool-ai" version | grep -q "pengupool 0.13.1" || fail "case 2: link not swapped"

# 2b. A link to a folder in its place is replaced, not filled.
rm -f "$T/home/.local/bin/pengupool-ai" && mkdir -p "$T/elsewhere" && ln -s "$T/elsewhere" "$T/home/.local/bin/pengupool-ai"
run /bin/bash || { cat "$T/out"; fail "case 2b: install failed"; }
[ "$(readlink "$T/home/.local/bin/pengupool-ai")" = "$T/home/.local/share/pengupool-ai/0.13.1/pengupool-ai" ] || fail "case 2b: link $(readlink "$T/home/.local/bin/pengupool-ai")"
[ -z "$(ls -A "$T/elsewhere")" ] || fail "case 2b: the new link went inside the folder"

# 3. zsh writes ~/.zprofile; another shell gets the line printed, no file written.
run /usr/bin/zsh || fail "case 3: zsh install failed"
grep -q '# added by PenguPool AI' "$T/home/.zprofile" || fail "case 3: no ~/.zprofile line"
rm -f "$T/home/.zprofile"
run /usr/bin/fish || fail "case 3: fish install failed"
if [ -e "$T/home/.zprofile" ] || ! grep -q 'add ~/.local/bin to your PATH' "$T/out"; then fail "case 3: another shell"; fi

# 4. Refusals leave the installed version as it was.
refused() {
  if run /bin/bash; then cat "$T/out"; fail "case 4 ($1): installed"; fi
  grep -q "$2" "$T/out" || { cat "$T/out"; fail "case 4 ($1): message"; }
  "$T/home/.local/bin/pengupool-ai" version | grep -q "pengupool 0.13.1" || fail "case 4 ($1): the installed version changed"
  [ ! -e "$T/home/.local/share/pengupool-ai/0.14.0" ] || fail "case 4 ($1): the new version was unpacked"
}
pkg 0.14.0 && echo 0000 >"$PKG.sha256" && refused checksum "checksum mismatch"
pkg 0.14.0 dotdot && refused dotdot "outside its folder"
pkg 0.14.0 abs && refused abs "outside its folder"
pkg 0.14.0 link && refused link "not a file or folder"
pkg 0.14.0 hard && refused hard "not a file or folder"

# 5. uninstall.sh takes back what the install put there and keeps the store; --purge removes the store.
mkdir -p "$T/home/.pengupool-ai" && touch "$T/home/.pengupool-ai/state.json"
blank_before=$(($(grep -c '^$' "$T/home/.profile") - 1)) # install.sh put one blank line before its PATH line
echo 'export KEEP=1' >>"$T/home/.profile"
env -i PATH=/usr/bin:/bin HOME="$T/home" sh ./uninstall.sh >"$T/out" 2>&1 || { cat "$T/out"; fail "case 5: uninstall failed"; }
[ ! -e "$T/home/.local/bin/pengupool-ai" ] && [ ! -L "$T/home/.local/bin/pengupool-ai" ] || fail "case 5: link kept"
[ ! -e "$T/home/.local/share/pengupool-ai" ] || fail "case 5: the host's folder kept"
if grep -qF '# added by PenguPool AI' "$T/home/.profile"; then fail "case 5: PATH line kept"; fi
grep -qx 'export KEEP=1' "$T/home/.profile" || fail "case 5: another line of ~/.profile went"
if [ "$(grep -c '^$' "$T/home/.profile")" != "$blank_before" ]; then fail "case 5: the blank line before the PATH line was kept (or another removed)"; fi
[ -f "$T/home/.pengupool-ai/state.json" ] || fail "case 5: the store was removed without --purge"
if env -i PATH=/usr/bin:/bin HOME="$T/home" PENGUPOOL_HOME=rel sh ./uninstall.sh --purge >"$T/out" 2>&1; then fail "case 5: --purge took a relative PENGUPOOL_HOME"; fi
[ -f "$T/home/.pengupool-ai/state.json" ] || fail "case 5: a refused --purge removed the store"
env -i PATH=/usr/bin:/bin HOME="$T/home" sh ./uninstall.sh --purge >"$T/out" 2>&1 || fail "case 5: --purge failed"
[ ! -e "$T/home/.pengupool-ai" ] || fail "case 5: --purge kept the store"

echo "install_test: ok"
