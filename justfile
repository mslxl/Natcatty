# The picture decoders under ui/terminal/lensview call libjpeg and libwebp
# through cgo, so a drawing block can show the rows of an image that is still
# arriving. The nix dev shells supply both libraries (see flake.nix).
export CGO_ENABLED := "1"

# Every recipe builds the Wallpaper decoder as the pure-Go gen2brain/webp one;
# without the tag the library dlopens a system libwebp at run time. A command
# line -tags overrides GOFLAGS, so explicit tag lists must append nodynamic.
export GOFLAGS := "-tags=nodynamic"

# Apply the MyGo patches to the submodule after checking it out.
prepare-mygo:
    scripts/apply-mygo-patches.sh

# Install the tracked Git hooks (gofmt on staged Go files).
hooks:
    git config core.hooksPath .githooks

# Run all tests without using cached results.
test: prepare-mygo
    go test ./... -count=1

race *packages="./...": prepare-mygo
    go test -race -count=1 -timeout=40m {{packages}}

# Run a development build. Its Vault and secrets stay in ./.natcatty-test/.
dev: prepare-mygo
    go run .

# Stage the natcatty-mcp stdio helper for every desktop target. The helper is
# not committed; it rides inside each artifact's resource tree. Pass the release
# version to stamp it, e.g. `just mcp-helper 0.2.19`.
mcp-helper version="dev":
    scripts/build-mcp-helper.sh --version "{{version}}"

# Package the app for the current operating system and architecture in build/.
build: prepare-mygo mcp-helper
    go tool mygo build

# Rebuild the committed Note WebView with the pinned Node/npm toolchain.
notes-ui:
    npm --prefix plugins/notes/web ci
    npm --prefix plugins/notes/web run build

# Build the Note UI and fail when the committed package output is stale.
notes-ui-check: notes-ui
    git diff --exit-code -- plugins/notes/ui plugins/notes/web/source-manifest.json resources/THIRD-PARTY-NOTICES.md

# Stage the Note package into the install-relative resources tree without Node.
notes-stage:
    go run ./internal/tools/pluginstage -src plugins/notes -root resources -expected resources/plugins.expected.json
