# Packaging and release artifacts

Natcatty builds its native artifacts with MyGo v0.10.0. `mygo.json` is the
single source of the product name, identifier, version, and packaging
configuration; `go tool mygo build` reads it directly.

## Artifacts

Every published asset follows the same
`natcatty-<version>-<os>-<arch>[-<kind>].<ext>` scheme. MyGo writes the DMG,
the Setup executable, and the `.deb` files under its own names; the build job
renames them with `scripts/release.nu rename-assets` before writing any
checksum.
The `.deb`'s own `Version` field is Debian-encoded, so a SemVer pre-release
`0.1.0-rc.1` becomes `0.1.0~rc.1` inside the package; the published file name
keeps the SemVer form.

| Platform | Artifact | Notes |
| --- | --- | --- |
| macOS arm64 (Apple Silicon) | `natcatty-0.1.0-macos-arm64.dmg` | Contains a native arm64 `Natcatty.app`. Ad hoc signed only. |
| macOS amd64 (Intel) | `natcatty-0.1.0-macos-amd64.dmg` | Contains a native amd64 `Natcatty.app`. Ad hoc signed only. |
| Windows amd64 | `natcatty-0.1.0-windows-amd64-setup.exe` | NSIS installer, unsigned. The raw `Natcatty.exe` and its resources are the build inputs. |
| Windows amd64 | `natcatty-0.1.0-windows-amd64-portable.zip` | The raw executable and resources, without the NSIS installer. |
| Linux amd64 | `natcatty-0.1.0-linux-amd64.tar.gz`, `natcatty-0.1.0-linux-amd64.deb` | The tarball holds the executable and resources. MyGo's standalone `install.sh` is removed and not published. |
| Linux arm64 | `natcatty-0.1.0-linux-arm64.tar.gz`, `natcatty-0.1.0-linux-arm64.deb` | Same shape. |
| Android (universal) | `natcatty-0.1.0-android.apk` | One APK with the `arm64-v8a`, `armeabi-v7a` and `x86_64` libraries, all 16 KB page compatible. Signed with the project's release keystore. Installed from the file, not a store. See [android-release.md](android-release.md). |
| iOS arm64 (unsigned) | `natcatty-0.1.0-ios-unsigned.ipa` | Device build with no signature and no provisioning profile. A sideloading tool signs it with the installer's Apple ID before installing. See [ios-unsigned.md](releases/ios-unsigned.md). |
| All platforms | `natcatty-0.1.0-sources.tar.gz` | Exact upstream sources, build recipes, and notices required to rebuild the Note WebView assets. Published beside the binaries and covered by `SHA256SUMS`; not embedded in the app. |

Every desktop artifact copies the `resources/` tree next to the executable
(inside `Contents/Resources` on macOS). That includes `THIRD-PARTY-NOTICES.md`,
`LICENSE`, `NOTICE`, `SOURCE-OFFER.md`, `CHANGELOG.md`, the bundled terminal
font files and OFL license under `fonts/maple-mono-nf/`, `icon.png`, and the
`mygo.json` release manifest. `CHANGELOG.md` ships as product documentation.
`LICENSE`, `NOTICE`, and the third-party notices are also read by the in-app
**Settings → About & Licenses** area. The five locale catalogs (`en`, `es`,
`ru`, `zh-CN`, `zh-TW`) are compiled into the executable with `go:embed`; they
are not loose files. `SOURCE-OFFER.md` is generated for the release version by
`internal/tools/sourceoffer`; it is not committed.

## Building

Build the platform you can package on its own machine:

```sh
go tool mygo build -platform windows/amd64 -o dist
go tool mygo build -platform linux/amd64,linux/arm64 -o dist
go tool mygo build -platform darwin/arm64,darwin/amd64 -o dist
go tool mygo build -platform android -o dist
```

The DMG and its `hdiutil` steps need macOS. Windows NSIS needs Windows, where
MyGo downloads NSIS when it is not installed. Cross-compiling the executables
needs no cgo, but the installers are a convenience of the native host.

The Android build needs the pinned SDK/NDK in `nix develop .#android`, the
libghostty-vt archive for each ABI staged by `scripts/mobile/android-libs.sh`,
and (for a release) the keystore described in
[android-release.md](android-release.md). Without a keystore it produces a
debug-signed APK, which is enough for development.

No transport client binary needs to be fetched or placed before packaging:
every Mosh and EternalTerminal Session runs in process.

The Note WebView output in `plugins/notes/ui/` is committed and rebuilt with
the pinned Node toolchain:

```sh
npm --prefix plugins/notes/web ci
npm --prefix plugins/notes/web run sources:manifest:check
npm --prefix plugins/notes/web run build
```

Build the per-release corresponding-source bundle after the version in
`mygo.json` is final:

```sh
npm --prefix plugins/notes/web run sources:bundle -- \
  --version 0.1.0 --out dist/natcatty-0.1.0-sources.tar.gz
node plugins/notes/web/scripts/source-bundle.mjs \
  --verify dist/natcatty-0.1.0-sources.tar.gz --version 0.1.0
```

The bundle is deterministic for a given source tree and pinned upstream
archives. It carries `source-manifest.json`, `source-recipes.json`,
`BUILD-RECIPE.md`, the Vditor patch, every pinned upstream archive, and the
full third-party notices. The self-contained Note UI notice and license texts
under `plugins/notes/ui/licenses/` are part of the `ui/` package closure.

## MCP stdio helper

Every desktop artifact carries the `natcatty-mcp` stdio server, so an external
MCP client can launch it without building from source. Release CI cross-builds
it from `./cmd/natcatty-mcp` with cgo disabled, `-trimpath`, stripped symbols, a
console subsystem, and the manifest version stamped into
`internal/buildinfo.Version`, then stages it under `resources/<goos>-<arch>/`
before `go tool mygo build`. MyGo copies that tree into the app bundle on macOS
and beside the executable on Windows and Linux. The helper is not a separate
release asset, is not added to `PATH`, and is not registered with any MCP
client automatically.

The installed path depends on how the desktop package was installed:

| Platform | Installed path |
| --- | --- |
| macOS | `/Applications/Natcatty.app/Contents/Resources/natcatty-mcp` (inside the signed bundle, wherever the app is installed) |
| Windows (Setup) | `%LOCALAPPDATA%\Programs\Natcatty\natcatty-mcp.exe`, or the folder chosen in the installer |
| Windows (portable) | `natcatty-mcp.exe` in the extracted archive |
| Linux | `natcatty-mcp` beside `natcatty`: the tarball extraction root, `~/.local/natcatty.app/` after `install.sh`, and `/opt/natcatty/` from the `.deb` or `.rpm` |

Point an MCP client at the installed path. For example, a client that reads
`mcpServers` JSON:

```json
{"mcpServers":{"natcatty":{"command":"/Applications/Natcatty.app/Contents/Resources/natcatty-mcp","args":[]}}}
```

On Windows, use the `.exe` path:

```json
{"mcpServers":{"natcatty":{"command":"%LOCALAPPDATA%\\Programs\\Natcatty\\natcatty-mcp.exe","args":[]}}}
```

The helper writes protocol messages to stdout and diagnostics to stderr. It
finds the running app through the discovery file or the
`NETCATTY_MCP_PORT`/`NETCATTY_MCP_TOKEN` overrides, so the app must be running
with External MCP enabled. `natcatty-mcp --version` prints
`natcatty-mcp <version>`. The discovery file records the app's release version;
a helper whose own stamped version differs exits non-zero with a message
telling the user to use the helper installed with that app. A build from source
reports `dev`.

### Release verification

The `build` job stages the helper on every desktop matrix row. The
packaged-layout step checks that the executable exists in each unpacked target
tree, and `internal/tools/mcphandshake` runs against the helper extracted from
the produced DMG, portable zip, NSIS installer, tarball, and `.deb`. The tool
answers the `auth/verify` handshake with a loopback stub, drives MCP
`initialize`, calls `load_netcatty_tools` with `all`, requires `tools/list` to
include that loader tool, checks the `--version` output, and requires a clean
exit when stdin closes. A runner executes only its own instruction set, so the
non-native macOS slice and the non-native Linux architecture are checked
statically (presence, permissions, file type, Mach-O slice, and signature).

### Manual desktop smoke test (one per release)

Release automation cannot exercise Gatekeeper or SmartScreen, so run one
manual check for each release and record the result in the release pull
request or release notes:

1. On macOS, download the published DMG, install `Natcatty.app`, and run
   `/Applications/Natcatty.app/Contents/Resources/natcatty-mcp --version`.
   With Natcatty running and External MCP enabled, complete one
   `initialize`/`tools/list` handshake from a configured client. Confirm
   Gatekeeper adds no block beyond the app's existing unsigned-app bypass.
2. On Windows, download the published portable zip, extract it, and run
   `natcatty-mcp.exe --version` plus one client handshake. Confirm SmartScreen
   adds no prompt beyond the one the unsigned `Natcatty.exe` already shows.
3. Record the date, release version, platform, and result. A failed check
   should block publication.
## App-directory plugin packages

Natcatty ships first-party plugin packages as install-relative app-directory
packages. The package *source* lives under `plugins/<id>`; the *runtime
closure* is a build product and is never committed. `resources/plugins/` is
ignored, and the only committed release input is
`resources/plugins.expected.json`.

Stage the closure before every build that packages resources:

```sh
nu scripts/release.nu stage-plugins
# or, without Nushell:
go run ./internal/tools/pluginstage \
  -src plugins/notes -root resources \
  -expected resources/plugins.expected.json
```

For the shipped Note package, `just notes-stage` runs the same Go staging step
without Node.

Staging derives the file closure from the package manifest and conventional
runtime directories. It copies the manifest, the declared module, `i18n/`,
`assets/`, `remote-worker/` (the worker assets and their digest record), and
any web-view entry directory, with mode `0644` and no symlinks. Source-only
files (`src/`, `csrc/`, `Cargo.*`, `build.rs`, test data, build scripts,
top-level documentation) never enter the closure. Staging then regenerates
`package.sha256` over the staged tree and upserts the package's id, version,
tree digest, and worker digests in `resources/plugins.expected.json`.

`nu scripts/release.nu stage-plugins --check-stale` (or the tool's
`-check-stale`) fails when an existing staged tree, digest file, or
declaration no longer matches the source package. CI stages first and then
runs `git diff --exit-code -- resources/plugins.expected.json`, so a source
change that was not re-staged fails the build instead of shipping a stale
declaration. Re-run staging after any package source or worker change.

Every packaged artifact must contain `plugins/<id>/plugin.toml`, `plugin.wasm`,
`package.sha256`, and the declared worker assets, with the manifest's wasm
digest, each worker's digest record, and the tree digest matching the
declaration. The release checks extract each artifact and run
`plugindigest -check -expected` against the extracted install root:

| Artifact | Install-relative package root |
| --- | --- |
| macOS DMG (arm64, amd64) | `Natcatty.app/Contents/Resources/plugins` |
| Windows Setup (NSIS) | `plugins` beside `Natcatty.exe` |
| Windows portable zip | `plugins` beside `Natcatty.exe` |
| Linux tar.gz | `plugins` beside `natcatty` |
| Linux deb | `/opt/natcatty/plugins` |
| Nix | `$out/bin/plugins` |

On macOS the resources copy — including `Contents/Resources/plugins` — happens
before MyGo applies the ad hoc signature, so the staged closure is covered by
the same signature as the rest of the bundle. The remote worker is a Linux
ELF with mode `0644`; it is package data, not Mach-O code, so it needs no
nested signature. Windows arm64 ships the package and its integrity record but
reports the WebAssembly runtime as unavailable; its artifact job verifies the
package content and does not run the activation smoke.

The Nix derivation runs the same staging tool in `postInstall`, compares the
generated declaration with the committed one, and copies only the staged
closure into `$out/bin/plugins`. `nix build .#natcatty` must produce
`$out/bin/plugins/<id>/package.sha256`; `nix flake check --no-build` plus
`nix build .#checks.<system>.plugins` asserts the layout.

The app never pins a package digest in compiled code. First enable goes
through the existing app-directory approval flow and TOFU record; release
checks validate the artifact against the committed declaration, not a constant
baked into the binary. See [plugin-lifecycle.md](plugin-lifecycle.md) for the
user-facing behavior.

Staging is deterministic: the closure set, file bytes, and digest do not
depend on checkout timestamps, so a rebuild from the same source produces the
same `package.sha256`.

## Packaged artifact tests

Ticket 34 Phase 3A adds a hidden packaged-artifact test mode to the normal,
untagged app. The binary that ships is the binary CI exercises; there is no
`launchsmoke`-style
build tag for this path. The mode is dormant unless `NATCATTY_SMOKE` is exactly
`1`; the boolean flags below are exact for the same reason.

`scripts/artifact-tests.nu` unwraps the shipped artifact, launches the app,
waits for its exit, and validates the result JSON. Phase 3B added
`.github/workflows/artifact-tests.yml`, which runs this driver on macOS, Linux,
and Windows arm64. See [Packaged artifact tests in CI](ci/artifact-tests.md)
for the six jobs, pinned lab servers, dispatch instructions, and residual
CI-only risks. The workflow is not wired into `release.yml` and publishes
nothing; its evidence is recorded in
[transport-rollout.md](releases/transport-rollout.md#flip-evidence).

### Environment contract

All values are read once, before MyGo opens a window. The first four are
required. Session-only values are ignored in launch and plugin modes.

| Variable | Meaning |
| --- | --- |
| `NATCATTY_SMOKE=1` | The only activation trigger. Any other value leaves the normal app completely inert. |
| `NATCATTY_SMOKE_MODE=launch\|session\|plugin` | `launch` proves a visible main window. `session` also opens real in-process Mosh and ET Sessions. `plugin` enables the first package the artifact's declaration ships, activates it, and opens its declared Page and Host Pane Views. |
| `NATCATTY_SMOKE_RESULT=<path>` | Atomic result file. The result file and the process exit code are authoritative; a Windows GUI build has no usable stdout. |
| `NATCATTY_SMOKE_PROFILE=<dir>` | Isolated MyGo user-data directory. The app calls `mygo.App.SetPath(PathUserData, ...)` before opening the database or preferences. |
| `NATCATTY_SMOKE_SSH_PORT=<port>` | Lab sshd port for session mode; default `22`. |
| `NATCATTY_SMOKE_ET_PORT=<port>` | Lab etserver port for session mode; default `2022`. |
| `NATCATTY_SMOKE_PASSWORD=<value>` | Password for the lab SSH account. Required in session mode, passed only through the environment, and never written to the result or logs. |
| `NATCATTY_SMOKE_SSH_USER=<name>` | Lab SSH account for session mode; defaults to the current OS user. Set it when the local account cannot authenticate, for example a macOS runner account whose Secure Token blocks a scripted password reset. |
| `NATCATTY_SMOKE_SESSION_SECRETS=1` | Puts the Vault in session-only credential mode. Use it on a headless Linux runner whose OS credential store is unavailable. |
| `NATCATTY_SMOKE_ALLOW_UNSUPPORTED_SESSION=1` | Lab-only escape hatch for session mode on a platform outside the Phase 3A gate. It changes no check or result semantics. |

The isolated profile covers user-data files and the Vault database, not every
OS integration. When an OS credential store is available the app still opens
it, using a profile-scoped service name so the run does not read or write the
user's real entries; session-only credential mode is available only when that
store is missing. The test mode skips the real shell-history import and does not
register the `ssh` URL handler, so a temporary artifact cannot change the
user's handler.

Session mode uses the current OS user as the SSH account. It creates two Hosts
in the temporary profile (`127.0.0.1`, the configured SSH port, the current
user, the lab secret) with `TransportImplementation=in_process` explicitly,
so the per-Host choice wins regardless of the release default the build
ships with.
It dials the lab sshd with `x/crypto/ssh`, captures the host key before
authenticating, inserts a `domainconn.KnownHost` through the normal database
`UpsertKnownHost` path, then opens each Host through the shell's
`OpenHostForMCP` and runs one fixed command:

```text
printf 'NATCATTY_SMOKE_MOSH_OK\n'
printf 'NATCATTY_SMOKE_ET_OK\n'
```

Opening the Session proves the transport handshake; the command proves a live
remote shell. Both Sessions are closed afterwards. The only commands the mode
can run are those two compile-time constants: it reads no command, executable,
or script path from the environment, and it opens no listener. An internal 90
second watchdog writes a failure result and exits non-zero so a wedged dial,
trust prompt, or remote server cannot hang CI. A successful run sets
`Security.ConfirmCloseSessions=false` and quits through the normal MyGo quit
sequence.

The host-key capture probe must offer the dialer's preference order
(`sshadapter.DefaultHostKeyAlgorithms()`), not x/crypto's default order: the
seeded Known Host is only useful if it names the key the live session actually
negotiates. On macOS, session runs omit `--session-secrets`; session-only
credential mode applies only when the OS credential store is unavailable (for
example, a headless Linux runner).

### Result and exit codes

The result is written atomically in the destination directory:

```json
{
  "mode": "launch",
  "platform": "darwin/arm64",
  "checks": [
    { "name": "window_visible", "ok": true },
    { "name": "close_confirmation_disabled", "ok": true }
  ]
}
```

A failed check includes an `error` string. Session mode adds
`session_secrets` (when requested), `host_key`, `known_host_trust`, and
`<kind>_host_create`, `<kind>_session_open`, `<kind>_command`, and
`<kind>_session_close` for `mosh` and `et`. The app exits `0` only when every
check passed; a failure exits `1` without entering the quit sequence. The
driver also accepts a result file written for an invalid contract (for example,
session mode on Windows) with a failed `activation` check.

The driver is strict about the result it calls green. It rejects a missing or
empty `checks` list, a `mode` that differs from `--mode`, a missing `platform`,
and a platform that does not match the driver host's GOOS/GOARCH (`macos` maps
to `darwin`, `aarch64` to `arm64`, and `x86_64` to `amd64`). It also requires
every check the selected mode must produce to be present and true: launch
requires `window_visible`; plugin requires `window_visible`, `plugin_declared`,
`plugin_approval_required`, `plugin_active`, `plugin_runtime`,
`plugin_page_open`, and `plugin_pane_open`; session requires `host_key`,
`known_host_trust`, `mosh_host_create`, `mosh_session_open`, `mosh_command`,
`mosh_session_close`, `et_host_create`, `et_session_open`, `et_command`,
`et_session_close`, and `close_confirmation_disabled`, plus `session_secrets`
when `--session-secrets` was requested. A missing result, malformed JSON,
non-zero exit, or any failed check still fails as before.

Plugin mode reads `plugins.expected.json` and the manifest from the artifact's
own resource root. It names no package or domain: the first declared package is
selected, its first-enable approval is exercised, the package is enabled with
its required permissions, and its first Page View and first Host Pane View are
opened through the real shell. Before launching, the driver extracts the
artifact and runs `plugindigest -check -expected` against its install-relative
`plugins/` directory. A missing package, missing module or digest record,
altered worker, or declaration mismatch fails before the app starts.

### What each platform proves

| Artifact | Launch | Plugin | Session | Notes |
| --- | --- | --- | --- | --- |
| macOS DMG (CI universal build; releases publish `natcatty-<version>-macos-arm64.dmg` and `natcatty-<version>-macos-amd64.dmg`) | Yes | Yes | Yes, against local stock `sshd`/`etserver` (and `mosh-server` for Mosh) | `hdiutil attach`, run `Natcatty.app/Contents/MacOS/Natcatty`, detach. |
| Linux `.tar.gz` (`natcatty-<version>-linux-<arch>.tar.gz`) | Yes | Yes | Yes, with a lab server on the runner | Extracts the tarball and runs under `xvfb-run` when no display is available. |
| Windows portable zip (`natcatty-<version>-windows-amd64-portable.zip`; the artifact-tests workflow builds a windows-arm64 artifact that is not published) | Yes on the CI-only arm64 artifact; the amd64 release zip is not launched here | No | No by default | Launch mode asserts the window on the arm64 artifact. No Windows artifact runs `--mode plugin`: plugin activation is proven on macOS and Linux only. The amd64 release zip is built and its packaged plugin tree is digest-verified. |

Windows arm64 is **launch-only**: hosted arm64 runners cannot provide native
arm64 mosh/ET servers, and the Windows GUI gives CI no stdout. The
`launch-windows-arm64` job in `.github/workflows/artifact-tests.yml` asserts
that the packaged app reaches a visible window; the result file plus exit code
are the evidence. Full Windows arm64 session coverage remains a ticket-35 gap. Do
not treat a green launch result as session evidence. The Windows arm64 package
is CI-only and is not part of the release asset set.

### Running the driver locally

```sh
# Launch test on a packaged artifact.
nu scripts/artifact-tests.nu dist/natcatty-0.1.0-macos-arm64.dmg \
  --mode launch --result build/artifact-tests/launch.json

# Shipped-package test: verify the declared package, approve and enable it,
# and open its Page and Host Pane Views.
nu scripts/artifact-tests.nu dist/natcatty-0.1.0-macos-arm64.dmg \
  --mode plugin --result build/artifact-tests/plugin.json

# Session test against a lab server (macOS/Linux).
NATCATTY_SMOKE_PASSWORD=... \
nu scripts/artifact-tests.nu dist/natcatty-0.1.0-linux-arm64.tar.gz \
  --mode session --result build/artifact-tests/session.json \
  --ssh-port 2222 --et-port 2022 --session-secrets
```

The app binary is discovered inside the artifact (`*.app/Contents/MacOS/*`,
`natcatty`/`Natcatty`, or `Natcatty.exe`). An unexpected layout fails with the
paths the driver searched. The driver reads the secret only from
`NATCATTY_SMOKE_PASSWORD`; it is not a command-line argument.
## Release workflow

`.github/workflows/release.yml` runs on `workflow_dispatch` with an explicit
tag or on a pushed `v*` tag. A pushed tag publishes a GitHub release; a
`workflow_dispatch` run validates and builds only, as a dry run. There is no
workflow input that selects a commit: every job checks out `github.sha`, the
commit of the pushed tag or the dispatched ref, and `validate` asserts that
`git rev-parse HEAD` equals it.

1. **validate** reads the version and pre-release flag from `mygo.json` with
   `nu scripts/release.nu`, builds and verifies
   `natcatty-<version>-sources.tar.gz` against `source-manifest.json`, checks
   that `NOTICE` points at the bundle and `plugins/notes/ui/licenses/` is
   present, computes the Android version code with
   `internal/tools/androidversion` and fails unless it is greater than the
   previous release tag's, refuses updater or desktop signing environment
   variables, rejects committed keystore files and any committed
   `android.keystore` path, checks the plugin runtime size budget with
   `go run ./internal/tools/sizecheck`, and pins the release commit to
   `github.sha`.
2. **quality-gates** runs formatting, `go build ./...`, `go vet ./...`,
   `go test ./internal/archtest` (the plugin-layer and WebView allowlist
   rules), `go run ./sdk/idl/gen -check`, and the full `go test ./...` suite.
3. **plugin-conformance** runs the full `./sdk/...` conformance suite on
   linux/amd64 and darwin/arm64. **language-sdks** builds and checks the C,
   TinyGo, and Zig samples with the flake-pinned toolchains and sets
   `NATCATTY_REQUIRE_LANGUAGE_SDKS=1`, so a missing pinned tool fails instead
   of silently skipping.
4. **build** depends on the four jobs above, runs on `macos-latest`,
   `windows-latest`, and `ubuntu-latest`, writes `resources/SOURCE-OFFER.md` for the
   manifest version with `go run ./internal/tools/sourceoffer`, builds with
   MyGo, stages the version-stamped `natcatty-mcp` helper for the row's
   targets with `scripts/build-mcp-helper.sh`, renames every release artifact
   to its canonical name with
   `nu scripts/release.nu rename-assets`, and removes MyGo's standalone Linux
   `install.sh`. Windows also gets the portable archive, built from the app
   directory without the Setup executable by
   `nu scripts/release.nu make-portable`. Every platform then verifies the
   artifact's layout and required resources, including the helper, and runs
   `internal/tools/mcphandshake` against the helper extracted from the
   artifact:
   - macOS: `hdiutil verify`, mounts the DMG, checks `Info.plist`, the version,
     the resources (including `CHANGELOG.md` and the legal documents), and
     `codesign -dv` (ad hoc, no `Authority`).
   - Windows: `7z l` must identify the NSIS installer and list the app and
     resources (including `CHANGELOG.md` and the legal documents); it is
     extracted and `Get-AuthenticodeSignature` must report `NotSigned`. The
     portable zip is listed too and must hold the app and resources without
     the Setup.
   - Linux: `dpkg-deb -f`/`-c` and `tar -tzf` must list the app, resources
     (including `CHANGELOG.md` and the legal documents), and platform transport
     clients.

   A separate **build-android** job installs the pinned SDK, NDK and
   build-tools, builds the pinned libghostty-vt archives from the commit and
   Zig version in `ui/terminal/artifacts.json` with
   `scripts/mobile/build-ghostty-vt.sh`, stages them with
   `scripts/mobile/android-libs.sh`, decodes the release keystore from
   secrets into `$RUNNER_TEMP`, writes the computed version code into the
   disposable manifest, and builds the universal APK. It deletes the `.aab`,
   then verifies the version code with `apkanalyzer manifest version-code`
   and every ABI's 16 KB `LOAD` alignment with `zipalign -c -P 16` and
   `llvm-readelf`.

   A **build-ios-unsigned** job fetches and stages the iOS device slices, then
   builds the device app with `go tool mygo build -platform ios -unsigned`
   (patch 0009). It needs no Apple account: the package carries no signature
   and no provisioning profile, so a sideloading tool signs it later. The job
   verifies that the executable is device-targeted (`vtool -show-build`
   reports `platform IOS`) and that the archive holds neither a
   `_CodeSignature` directory nor an `embedded.mobileprovision`.
5. **checksums** downloads the platform and source-bundle artifacts, flattens
   the release set with `nu scripts/release.nu collect`, asserts the exact
   eleven-file set, and
   generates one aggregate checksum manifest with relative names. Both the
   platform artifacts and the aggregate manifest are uploaded as workflow
   artifacts. It depends on `build`, `build-android` and `build-ios-unsigned`,
   so a failed build prevents the release set from being assembled.
6. **publish** runs only for a pushed tag, depends on `validate`, `build`,
   `build-android`, `build-ios-unsigned`, and `checksums`, and is the only job with
   `contents: write`. Its condition is
   `success() && github.event_name == 'push' && startsWith(github.ref, 'refs/tags/')`;
   it never uses `if: always()`, so a failed or skipped prerequisite blocks
   publication even when the tag condition is true. It downloads the platform
   artifacts and flattens them again. It regenerates the aggregate checksum
   manifest and requires it to be byte-identical to the one the `checksums`
   job produced. It then creates a GitHub release titled
   `Natcatty <version>` for the tag, or edits the existing release when the
   tag is re-pushed or force-moved, and attaches the release assets with
   `--clobber`. The body is generated by GitHub's release-notes API from the
   tag's commits and merged pull requests; apart from the one-time
   identifier-migration note described under Release page, it is not read from
   the repository.
   A version with a SemVer pre-release suffix is marked as a GitHub pre-release
   and is never marked Latest. The tag and the release are
   never deleted. A `workflow_dispatch` run skips this job and publishes
   nothing.

### Transport parity

Transport parity runs as ordinary CI, not as part of a release.
`.github/workflows/mosh-parity.yml` and `.github/workflows/et-parity.yml` are
triggered by pull requests and pushes to `main` that touch the corresponding
client, the session layer, or the parity tool, and can also be started
manually with `workflow_dispatch`. Each workflow fails closed over its matrix
cells and uploads a machine-readable summary as `mosh-parity-summary` /
`et-parity-summary`, so a failed gate still leaves per-cell or per-fuzz
evidence on the run.

The same verdict can be checked locally over a report directory with:

```sh
go run ./internal/tools/moshparity verify -dir build/mosh-parity \
  -commit "$(git rev-parse HEAD)" -require-summary
go run ./internal/tools/etparity verify -dir build/et-parity -require-summary
```

ET summaries are bound to the CI run that produced them. To check a summary
downloaded from CI, set `GITHUB_RUN_ID` to the originating run ID; otherwise
the required-summary check fails closed because the verifier is not bound to
that run.

## Release page

A tag push creates a GitHub release for that tag. Its body is generated by
GitHub's release-notes API from the tag's commits and merged pull requests; it
is not written by hand and is not derived from `CHANGELOG.md`. Two checked-in
notes are appended. The first release whose `mygo.json` identifier differs
from the previous release's gets the checked-in
`docs/releases/identifier-migration.md` note, so a reader who sees only the
release page learns about the one-time reset; later releases do not repeat it.
Every release also appends the checked-in
`docs/releases/android-apk.md` note, which says the Android app is installed
from the APK file rather than a store, and the
`docs/releases/ios-unsigned.md` note, which says the iOS package must be
signed by a sideloading tool first. The assets are the ten installers and the
checksum manifest:

- `natcatty-<version>-macos-arm64.dmg`
- `natcatty-<version>-macos-amd64.dmg`
- `natcatty-<version>-windows-amd64-setup.exe`
- `natcatty-<version>-windows-amd64-portable.zip`
- `natcatty-<version>-linux-amd64.tar.gz`
- `natcatty-<version>-linux-arm64.tar.gz`
- `natcatty-<version>-linux-amd64.deb`
- `natcatty-<version>-linux-arm64.deb`
- `natcatty-<version>-android.apk`
- `natcatty-<version>-ios-unsigned.ipa`
- the checksum manifest, which lists all ten with relative names

A tag whose version has a pre-release suffix (for example
`v0.1.0-rc.1`) produces a GitHub pre-release instead of a normal release, and
is never marked Latest. The license, modification notice, complete third-party
notices, and corresponding-source offer are carried inside each installer next
to the executable. The workflow asserts the offer is in every extracted package
before publishing; the release body does not repeat it.

The desktop release stays unsigned apart from MyGo's ad hoc macOS signature
and carries no notarization or update metadata; publishing it does not relax
any of the checks above. The Android APK is signed with the project keystore
as described under Signing, notarization, and updates.

`scripts/release.nu` is the checked release tooling. It reads `mygo.json`,
renames the built packages, writes the Windows portable archive, and generates
and flattens the checksum manifests. The release workflow installs the pinned
Nushell release with `.github/actions/setup-nu`; install Nushell locally to run
the same commands:

```sh
nu scripts/release.nu version --manifest mygo.json
nu scripts/release.nu version --manifest mygo.json --debian
nu scripts/release.nu prerelease --manifest mygo.json
nu scripts/release.nu rename-assets --dir dist --version 0.1.0
nu scripts/release.nu make-portable --dir dist/windows-amd64 \
  --out dist/natcatty-0.1.0-windows-amd64-portable.zip \
  --exclude natcatty-0.1.0-windows-amd64-setup.exe
nu scripts/release.nu generate-sums --dir dist
nu scripts/release.nu collect --from downloads --to release
```

`make-portable` needs `7z`; the Windows runner provides it. The aggregate
manifest uses names relative to the collected artifact directory, so verify it
from that directory with `sha256sum -c SHA256SUMS`.

## Release notes and the source offer

`CHANGELOG.md` follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).
The GitHub release body is generated by GitHub's release-notes API from the
commits and merged pull requests between the previous tag and the new tag. The
workflow calls `repos/<owner>/<repo>/releases/generate-notes` with the tag and
passes the result to `gh release create` or `gh release edit` with
`--notes-file`; a re-pushed tag gets the same generated notes regenerated for
its new commit. `CHANGELOG.md` remains the human-maintained changelog, but the
release body is not parsed from it.

The publish job then runs `internal/tools/releasebody`. It reads the identifier
from `mygo.json`, reads the manifest at the nearest tag reachable from the new
tag's parent, and appends `docs/releases/identifier-migration.md` only when
that previous identifier differs or no previous tag exists. An unreadable
previous manifest counts as different, so the note errs toward being shown;
running the tool again on existing notes is idempotent. Compose a body locally
with:

```sh
go run ./internal/tools/releasebody -notes NOTES.md -out NOTES.md \
  -manifest mygo.json -previous-manifest PREVIOUS-MYGO.json \
  -fragment docs/releases/identifier-migration.md
```

The GPL corresponding-source offer is separate from the release notes. The
checked tool in `internal/tools/sourceoffer` writes it for one version:

```sh
go run ./internal/tools/sourceoffer -version 0.1.0 -out SOURCE-OFFER.md
```

It uses `internal/legal.SourceOfferDocument`, the same legal text the packaged
application exposes, so the offer cannot drift from the in-app documents. The
document names the GPL-3.0-or-later license, the repository URL at the release
tag, the per-release `natcatty-<version>-sources.tar.gz` bundle, the
in-process Mosh and EternalTerminal attributions, and the warranty disclaimer.
The build job
writes it to `resources/SOURCE-OFFER.md` for the manifest version, and every
artifact check requires the file in the package.

## Signing, notarization, and updates

The desktop release is deliberately unsigned apart from MyGo's **ad hoc**
macOS signature, which only makes the bundle internally consistent; it is not
a Developer ID signature and Gatekeeper will not trust it. There is no
desktop notarization, no Authenticode certificate, and no `mygo keygen`.
`mygo.json` has no `updates` block, `macos.signingIdentity`,
`macos.notarize`, or Windows signing configuration, and the workflow refuses
those inputs and rejects `update-*.json`, `latest*.yml`, appcast files, and
delta archives in the built artifacts.

The Android APK is different: it is signed with natcatty's own release
keystore, whose material lives only in repository secrets and never in the
checkout; the build fails closed when a secret is missing. There is still no
store account: users install the APK from the release file. Development builds
with no keystore fall back to the Android debug key. Keystore creation, backup,
and the unrecoverable loss of the key are documented in
[android-release.md](android-release.md).

## Plugin runtime

The plugin runtime is pure Go and does not change the artifact matrix or enable cgo
(`CGO_ENABLED=0`). Every artifact ships both the wazero compiler and interpreter; no
build tag strips either engine. Supported plugin platforms are macOS arm64, macOS amd64
(the universal Intel slice, including Rosetta), Windows amd64, and Linux amd64/arm64.
Windows arm64, Linux 386/armv7, and BSD build and run the rest of the app, but report
plugins as unavailable instead of attempting a best-effort engine.

The first-party Notes package (`natcatty.notes`) is staged into every release
artifact under the install-relative `plugins/` root and is discovered as an
app-directory package. It is not compiled into the executable; removing the
staged tree removes the package from discovery. See
[App-directory plugin packages](#app-directory-plugin-packages) for the
closure, digest, and per-artifact checks.

The runtime uses `wazero.NewRuntimeConfig()` automatic compiler/interpreter selection
and never forces the compiler. It shares one in-memory `wazero.NewCompilationCache()`
across plugin instances, compiles lazily on activation, and writes no on-disk
compilation cache. The macOS amd64 slice runs a bounded startup self-test that compiles
and calls a tiny bundled module; when executable memory or the self-test fails, that
slice uses the interpreter and marks the process as compatibility mode. Every other
supported platform trusts wazero's own automatic fallback.

The selected mode is written once to the startup log, for example
`natcatty: plugin runtime: engine=compiler platform=darwin/arm64` or
`natcatty: plugin runtime: engine=interpreter platform=darwin/amd64 compatibility=true ...`.
The same status is exposed by the container for the plugin diagnostics view as
`compiler`, `interpreter` (compatibility), or `unavailable`; the view's own tickets
render it. Until that view lands, the startup log also prints the non-blocking notice.
Interpreter mode is a supported degraded mode: every timeout keeps its normal value,
and a deadline failure carries the compatibility hint. An unsupported platform reports
the unavailable state and leaves the rest of the app working.

The full `go test ./...` suite includes the `./adapters/wasm` runtime tests for
fixture lifecycle, memory limits, trap recovery, and host-import round trips.
CI and release also run the `./sdk/...` conformance suite on linux/amd64 and
macOS arm64.

The plugin runtime has a soft 10 MiB per-target growth budget. `go run
./internal/tools/sizecheck` links a minimal program with and without the
real `adapters/wasm` runtime for every supported target, reports the delta, and fails
over budget unless run with `-justify <reason>`; the release validate job runs it
without a justification. The probe constructs a runtime, so the linker keeps both the
wazero compiler and interpreter reachable; a blank import or an unused constructor
would be dead-code-eliminated and understate the cost. The measured growth is about
4.19 MB on linux/arm64, 4.35 MB on darwin/arm64, 4.53 MB on linux/amd64, 4.65 MB on
darwin/amd64, and 4.72 MB on windows/amd64, all under the 10 MiB budget. These figures
cover the adapter and its host wiring as linked into the probe, not only vendored
wazero, and should be remeasured when either changes.

The current ad-hoc macOS build needs no additional entitlement: hardened runtime is not
enabled, so the compiler can allocate executable memory. A future Developer ID or
notarized build must add `com.apple.security.cs.allow-jit` and
`com.apple.security.cs.allow-unsigned-executable-memory` and rerun the compiler smoke
test on both universal slices. The release workflow continues to reject signing and
notarization configuration until that build exists.

## Bundled terminal font and Linux CJK fonts

Natcatty bundles unmodified Maple Mono NF (`v7.9`, SIL OFL 1.1, Latin + Nerd
Font glyphs) under `resources/fonts/maple-mono-nf/` and registers it at startup
with `ui.RegisterFont` as the default terminal font on desktop and phone
builds.

MyGo still renders UI text and CJK fallback through the system font collection.
A Linux system with no CJK font draws no glyphs for `zh-CN` or `zh-TW`; the
window and layout still work, but the Chinese labels appear blank. Install a
CJK font before running the app, for example on Debian/Ubuntu:

```sh
sudo apt-get install fonts-noto-cjk
fc-cache -f
```

The CI images install `fonts-noto-cjk` for the same reason. The app does not
bundle a CJK font and the `.deb` does not declare a font dependency; shipping a
full CJK font would add tens of megabytes, so CJK glyphs rely on the system
font fallback.

## Reproducibility

The Go executables themselves are byte-reproducible for identical sources,
inputs, and toolchain; two local Linux builds produced identical `natcatty`
binaries. The tarballs and `.deb` packages
are not byte-reproducible because MyGo embeds build timestamps in their
archives, so two builds differ in those container files even when every payload
is identical. Treat the aggregate checksum manifest as identifying the
artifacts of one workflow run, not as a promise that rebuilding later gives the
same container bytes.

The first-party Notes module (`plugins/notes/plugin.wasm`) is built from a
neutral checkout with the pinned dev-shell toolchain: TinyGo 0.43, `wasm-opt`
from binaryen, and the target settings in `plugins/notes/target.json`. The
build script uses `-trimpath` and `-buildvcs=false`, so the module bytes do not
depend on checkout paths or git metadata. Run `sh plugins/notes/build.sh`, put
the printed sha256 into `[wasm].sha256` in `plugins/notes/plugin.toml`, and run
`just notes-stage` so `resources/plugins.expected.json` records the matching
package tree digest. A different TinyGo or `wasm-opt` version produces
different bytes.
