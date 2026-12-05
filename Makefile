# PenguPool AI. `make install` builds PenguPool AI.app into /Applications (or ~/Applications) and links the
# `pengupool-ai` (host) CLI into ~/.local/bin; `make uninstall` removes them.
# `make dist` builds the app once as a disk image others install without
# Go, Node or Xcode, and `make release` publishes it. Every target is safe to re-run.

# Only a plain version (1.2.3, 1.2.3-rc.1) is read; anything else leaves VERSION empty and dist/publish refuse.
VERSION          := $(shell sed -nE 's/^const Version = "([0-9]+\.[0-9]+\.[0-9]+([-.][0-9A-Za-z.]+)?)"$$/\1/p' cmd/pengupool/main.go)
DIST             := build/PenguPool-AI-$(VERSION)-mac-arm64.dmg
LINUX            := build/PenguPool-AI-$(VERSION)-linux-amd64.tar.gz build/PenguPool-AI-$(VERSION)-linux-arm64.tar.gz

.PHONY: install install-app uninstall dist linux release publish app web build test test-scripts smoke clean

install: install-app

# Build the Apple Silicon (arm64) Electron app with the Go host inside, install it, link the CLI.
install-app:
	scripts/build-app.sh

# Remove the app and the CLI link; the data in ~/.pengupool-ai stays (scripts/uninstall.sh --purge).
uninstall:
	scripts/uninstall.sh

# The prebuilt app as a disk image: open it, drag PenguPool AI.app onto Applications. With a Developer ID
# identity in the keychain the app and the image are signed, notarized and stapled (scripts/notarize.sh).
dist:
	@test -n "$(VERSION)" || { echo "no valid Version in cmd/pengupool/main.go" >&2; exit 1; }
	env -u ASC_KEY_P8 -u ASC_KEY_ID -u ASC_ISSUER_ID SIGN=1 scripts/build-app.sh --no-install # the npm and electron build never sees the notary key
	scripts/notarize.sh "desktop/dist/mac-arm64/PenguPool AI.app"
	rm -rf build/dmg $(DIST) && mkdir -p build/dmg
	ditto "desktop/dist/mac-arm64/PenguPool AI.app" build/dmg/PenguPool\ AI.app
	ln -s /Applications build/dmg/Applications
	hdiutil create -volname PenguPool-AI -srcfolder build/dmg -fs HFS+ -format ULFO -ov $(DIST) >/dev/null
	rm -rf build/dmg
	scripts/notarize.sh $(DIST) "desktop/dist/mac-arm64/PenguPool AI.app" || { rm -f $(DIST); exit 1; } # no un-notarized image left behind
	find build -maxdepth 1 -name 'PenguPool-AI-*-mac-arm64.dmg' ! -name '$(notdir $(DIST))' -delete # the new one replaces older images
	@echo "built $(DIST)"

# The Linux server host: build/PenguPool-AI-$(VERSION)-linux-{amd64,arm64}.tar.gz with their .sha256, and
# build/install.sh, the installer the release serves (scripts/install.sh).
linux:
	@test -n "$(VERSION)" || { echo "no valid Version in cmd/pengupool/main.go" >&2; exit 1; }
	scripts/package-linux.sh build

# Releases are made from the latest main only (HEAD is origin/main after a fetch).
ON_MAIN          = git fetch -q origin main && [ "$$(git rev-parse HEAD)" = "$$(git rev-parse origin/main)" ]

# Build the disk image and publish it as GitHub release v$(VERSION) of this repository, from a clean checkout
# of the latest main.
release:
	$(ON_MAIN) && [ -z "$$(git status --porcelain)" ] || { echo "make release runs on a clean, up-to-date main" >&2; exit 1; }
	$(MAKE) dist
	$(MAKE) linux
	$(MAKE) publish

# Attach the built disk image to release v$(VERSION), made at this commit when it does not exist yet. The release's
# tag must be at this commit (gh release create reuses an existing tag). Re-running replaces the image. The tree
# isn't checked for changes here: the build rewrites internal/webapp/dist.
publish:
	@test -n "$(VERSION)" || { echo "no valid Version in cmd/pengupool/main.go" >&2; exit 1; }
	test -f $(DIST) || { echo "no $(DIST): run make dist first" >&2; exit 1; }
	for f in $(LINUX); do test -f $$f && test -f $$f.sha256 || { echo "no $$f: run make linux first" >&2; exit 1; }; done
	test -f build/install.sh || { echo "no build/install.sh: run make linux first" >&2; exit 1; }
	$(ON_MAIN) || { echo "make publish runs on the latest main" >&2; exit 1; }
	gh release view v$(VERSION) >/dev/null 2>&1 || gh release create v$(VERSION) --target $$(git rev-parse HEAD) --title "PenguPool AI $(VERSION)" --notes "Mac: open the disk image, drag PenguPool AI.app onto Applications, open it. Linux server: curl -fsSL https://github.com/nduwork/pengupool-ai/releases/latest/download/install.sh | sh. See the README's Install section."
	[ "$$(gh api 'repos/{owner}/{repo}/commits/refs/tags/v$(VERSION)' --jq .sha)" = "$$(git rev-parse HEAD)" ] || { echo "tag v$(VERSION) is not at HEAD (or gh could not say): no image attached" >&2; exit 1; }
	gh release upload v$(VERSION) $(DIST) $(LINUX) $(addsuffix .sha256,$(LINUX)) build/install.sh --clobber
	# Older releases keep their notes and tags; their disk images and Linux tarballs go, so the repository stores one. Only when this
	# release is the latest (never a prerelease or a backport), and only when gh can say so: otherwise none go.
	latest=$$(gh release view --json tagName -q .tagName) && [ "$$latest" = v$(VERSION) ] || { echo "v$(VERSION) is not the latest release: older disk images kept"; exit 0; }; \
	gh release list --limit 200 --json tagName -q '.[].tagName | select(. != "v$(VERSION)")' | while read -r t; do \
		gh release view "$$t" --json assets -q '.assets[].name' | grep -E '\.dmg$$|-linux-(amd64|arm64)\.tar\.gz(\.sha256)?$$' | while read -r a; do gh release delete-asset "$$t" "$$a" --yes; done; \
	done

# Build PenguPool AI.app into desktop/dist/mac-arm64 without installing it.
app:
	scripts/build-app.sh --no-install

# The browser app, into internal/webapp/dist.
web:
	cd web && { [ -d node_modules ] || npm ci; } && npm run build

build:
	go build ./...

test:
	go test ./... -race

# The shell scripts' own tests (scripts/*_test.sh); CI runs the stop-host, uninstall and install ones.
test-scripts:
	@for t in scripts/*_test.sh; do sh "$$t" || exit 1; done

smoke:
	scripts/smoke.sh

clean:
	rm -rf build desktop/dist desktop/out
