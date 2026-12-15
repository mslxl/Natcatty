# Plugin lifecycle

Natcatty runs plugins as app-directory packages: a directory under the
installation's resource root that the host discovers at startup. This page
covers where packages install, how the first enable is approved, what happens
when a package changes, and how disable, update, and uninstall behave.

First-party packages use the same app-directory path as other plugins. The
rules below are generic: no package id has a privileged lifecycle.

## Install locations

The host reads packages from `<resource root>/plugins/<package id>`. The
resource root is the executable's directory, except on macOS where MyGo uses
the app bundle:

| Platform | Install-relative package root |
| --- | --- |
| macOS | `Natcatty.app/Contents/Resources/plugins` |
| Windows | `plugins` beside `Natcatty.exe` |
| Linux tarball | `plugins` beside `natcatty` |
| Linux deb | `/opt/natcatty/plugins` |
| Nix | `$out/bin/plugins` |

A package directory contains at least `plugin.toml`, the module named by the
manifest, the package catalogs and assets, any worker assets, and
`package.sha256`, which records the tree digest. There is no hidden copy in the
user data directory: the host reads the package in place and stores only enable
state and approved digests in a separate state file.

The release ships one package, `natcatty.notes`. The application directory
also lists the complete shipped set in `plugins.expected.json`; release
tooling uses that declaration to verify artifacts. It is not a runtime trust
pin.

The Note WebView contract is verified in the real WKWebView, WebView2, and
WebKitGTK engines before release artifacts can be built. Each platform records
the rich-markdown CSP, input-event, image, and save/reopen checks; the release
gate requires evidence for all three engines and preserves it as workflow
artifacts.

## First enable: approval and trust-on-first-use

Discovery never executes package code. A newly discovered package is listed as
needing approval, and enabling it opens a consent review that shows:

- the package id, version, author, and source path;
- the required and optional permissions and their scopes;
- the Views, commands, menus, and keybindings the package contributes;
- the tree digest the host computed from the staged files.

Nothing runs until you approve the required permissions. Approving one package
records its digest as trusted for this install. This is
trust-on-first-use (TOFU): Natcatty does not carry a compiled-in digest pin,
and it does not treat a package as trusted just because it arrived in the
installation directory.

Optional permissions are shown separately and stay ungranted unless you allow
them. A package can still enable with optional permissions denied; a required
permission must be granted.

## Disable and enable

Disabling a package unloads its runtime, removes its contributions from menus,
the command palette, and Views, and keeps its stored state and data. Enabling
it again does not repeat the full consent review when the package bytes are
unchanged: the recorded digest still matches, so the host restores the prior
grants and approval.

Disable/enable availability depends on where the package lives:

- **Writable install root** (a user-managed tarball, portable zip, or deb
  installed by an administrator who allows writes): the app can remove or
  replace package directories and persist enable decisions normally.
- **Read-only install root** (a macOS app bundle in `/Applications`, a Nix
  store path, or a system-owned directory): the package bytes cannot be
  changed by the app. Enable state still lives in the user profile, so you can
  disable and enable the shipped package, record its digest, and keep plugin
  data. Updating or removing the package itself is done by replacing the app
  or install tree, not by editing the read-only directory.

## Update and digest changes

An update replaces the package directory with different bytes. On the next
startup the host recomputes the tree digest and compares it with the approved
value:

- **Same digest**: the package is treated as unchanged; existing approval and
  enable state apply.
- **Different digest**: the package is marked as changed and needs approval
  again. The consent review runs before the new bytes execute. A package
  version bump alone does not skip this step, and an unchanged digest with a
  different version is still shown for review.
- **Worker asset change**: the artifact check compares each shipped worker
  with the package's digest record and the release declaration. A changed
  worker without a matching record fails the release check and the package is
  rejected before enable.

Updating Natcatty itself can replace the shipped package as part of the app
update. If the new shipped bytes differ, the next enable prompts again. If a
platform update removes the package, discovery simply reports no package; the
rest of the app keeps working.

## Uninstall

There are two separate actions:

- **Uninstall** removes or stops using the package and clears its enable
  record. Plugin-owned data (settings, profiles, history, caches) is kept, so
  reinstalling and re-enabling the same package can recover it.
- **Uninstall with purge** (or the explicit **Purge data** action) also deletes
  the package's namespaces and stored data. Purge is irreversible.

On a writable install root, uninstall may also remove the package directory.
On a read-only root the directory is managed by the app installer or package
manager; uninstall clears the user-level enable state and data, and the
directory disappears when the install is replaced. A release artifact always
contains the shipped package; deleting the staged directory from a writable
installation removes it from discovery until it is staged again.

## Failure behavior

The host fails closed and never runs unvalidated bytes. Common cases:

| Condition | Behavior |
| --- | --- |
| Package directory missing | The package is absent from the list; no error dialog, and the rest of the app runs. |
| `plugin.toml` missing or malformed | The package is rejected at discovery; it cannot be enabled. The reason is shown in the plugin diagnostics. |
| Module missing, or its sha256 does not match the manifest | The package is rejected; enable is unavailable. |
| Catalog or asset missing | The package is rejected before enable, with the failing file named. |
| `package.sha256` missing or not a valid digest | The package is rejected; the host cannot bind consent to the bytes. |
| Staged tree digest differs from the approved digest | The package needs approval again before it executes. |
| Worker asset missing, altered, or not in the digest record | Validation fails; the package is rejected. Release checks also fail. |
| Runtime unavailable on the platform | The package is listed but cannot activate; the plugin panel reports the runtime as unavailable. Windows arm64 and some 32-bit or BSD targets are in this group. |
| First enable declined | The package stays installed and disabled; no guest code runs and no enable record is written. |

Validation and consent happen before any guest code executes. A failed
validation is not repaired automatically; reinstall or re-stage the package
and enable it again.

## Related documentation

- [Packaging and release artifacts](packaging.md) covers staging, closure
  contents, digests, and per-artifact checks.
- [Packaged artifact tests](ci/artifact-tests.md) covers the CI smoke that
  enables the shipped package from each artifact.
