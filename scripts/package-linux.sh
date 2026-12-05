#!/bin/sh
# Builds the Linux host for a release, as scripts/install.sh downloads it:
#   scripts/package-linux.sh [OUT_DIR]   writes OUT_DIR/PenguPool-AI-<version>-linux-{amd64,arm64}.tar.gz{,.sha256}
#                                        and OUT_DIR/install.sh
# Each tarball holds pengupool-ai-<version>/{pengupool-ai,LICENSE,README.md}: a static executable with the
# web app inside (internal/webapp/dist, committed), so only Go is needed. OUT_DIR defaults to build.
# Runs on macOS or Linux.
set -eu
OUT="${1:-}"
case "$OUT" in "" | /*) ;; *) OUT="$(pwd)/$OUT" ;; esac
cd "$(dirname "$0")/.."
OUT="${OUT:-$(pwd)/build}"
sha256() { if command -v sha256sum >/dev/null 2>&1; then sha256sum "$@"; else shasum -a 256 "$@"; fi; }
VERSION=$(sed -n 's/^const Version = "\(.*\)"/\1/p' cmd/pengupool/main.go)
[ -n "$VERSION" ] || { echo "no Version in cmd/pengupool/main.go" >&2; exit 1; }
# The build id, as scripts/build-app.sh makes it: none for a clean checkout at its release tag.
BUILD=$(git rev-parse --short HEAD 2>/dev/null || echo dev)
if [ -n "$(git status --porcelain 2>/dev/null)" ]; then
  BUILD="$BUILD-$( (git diff HEAD; git ls-files --others --exclude-standard | xargs cat 2>/dev/null) | sha256 | cut -c1-8)"
elif [ "$(git rev-parse HEAD 2>/dev/null)" = "$(git rev-parse -q --verify "refs/tags/v$VERSION^{commit}" 2>/dev/null)" ]; then
  BUILD=""
fi
mkdir -p "$OUT"
STAGE=$(mktemp -d "${TMPDIR:-/tmp}/pengupool-package.XXXXXX")
trap 'rm -rf "$STAGE"' EXIT
for arch in amd64 arm64; do
  NAME="PenguPool-AI-$VERSION-linux-$arch.tar.gz"
  dir="$STAGE/$arch/pengupool-ai-$VERSION"
  mkdir -p "$dir"
  CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -ldflags "-X main.Build=$BUILD" -o "$dir/pengupool-ai" ./cmd/pengupool
  cp LICENSE README.md "$dir/"
  rm -f "$OUT/$NAME" "$OUT/$NAME.sha256"
  # No macOS metadata (._ files, extended attributes), and owner root:root rather than the builder's
  # account; both tars take --no-xattrs, the owner flags differ.
  if tar --version 2>/dev/null | grep -q bsdtar; then own="--uid 0 --gid 0 --uname root --gname root"; else own="--owner=0 --group=0 --numeric-owner"; fi
  # shellcheck disable=SC2086 # own is several flags
  (cd "$STAGE/$arch" && COPYFILE_DISABLE=1 tar --no-xattrs $own -czf "$OUT/$NAME" "pengupool-ai-$VERSION")
  (cd "$OUT" && sha256 "$NAME" >"$NAME.sha256")
  echo "packaged $OUT/$NAME"
done
find "$OUT" -maxdepth 1 -name 'PenguPool-AI-*-linux-*.tar.gz*' ! -name "PenguPool-AI-$VERSION-linux-*" -delete # the new ones replace older builds
cp scripts/install.sh "$OUT/install.sh"
