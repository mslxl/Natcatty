# App-directory plugin source and trust

A first-party plugin can ship inside the application's install-relative `plugins/`
directory, but the install directory is not a trust anchor: macOS builds may be
ad-hoc signed, Windows installs may be user-writable, and portable builds are
arbitrary directories. We add a distinct **app-directory** plugin source with
read-only in-place discovery, user approval on first enable, and a TOFU digest
record. There is no compiled-in digest pin and no separate install-directory trust
tier. This lets a shipped wasm plugin auto-load when enabled without silently
trusting whatever is on disk; the cost is one approval on first enable and one
re-approval when the package changes.

**Status**: accepted

**Amends**: ADR-0018 (third-party runtime and trust boundary), ADR-0006
(plugin installation and lifecycle).

**Considered Options**:
- Compile the plugin's SHA-256 into the app binary and treat a mismatch as fatal:
  strong integrity, but every app build must pin every shipped plugin and the
  install directory is still writable/replaceable, so the pin does not establish
  the claimed trust; it also blocks an unpacked first-party package.
- Seed a copy into the user-data plugin directory on first launch: gives a stable
  writable path, but duplicates the package, complicates app upgrades, and makes
  it unclear which copy is authoritative.
- Treat the app-directory package as an ordinary installed plugin with no
  special trust: simplest, but would load replaced code without the user seeing
  the change.

**Consequences**:
- The loader scans `<install>/plugins` read-only at startup, validates each
  package structurally, and lists it with path, version, digest, declared static
  permissions, and contributed Views. The scan never loads code and never writes
  to the install root.
- First enable is an explicit approval that records the package digest in the
  user-data install record (TOFU). A later digest change leaves the plugin
  unloaded until the user reviews old and new digests and re-approves; denial
  keeps it disabled. Runtime resource grants remain separate and per-use.
- Enable state is per user in the install record keyed by plugin id. First
  discovery is available-but-disabled; after approval the plugin auto-loads on
  every subsequent start. Disabling unloads it, closes its Views, and suspends
  runtime grants. Re-enabling does not re-prompt unless the digest changed.
- The source class is `app-directory`, labeled “App directory”. Duplicate-id
  precedence is development > built-in > app-directory. The reserved `natcatty.`
  namespace is rejected for registry and local-file installs; built-in and
  app-directory packages may use it. A duplicate id with a different digest is a
  surfaced conflict, and the lower-precedence copy is not loaded.
- The package is an unpacked, read-only directory (manifest, wasm, catalogs,
  digest) in the install-relative resource root. It is not a `.natplug` archive.
- The normal disable/update/uninstall lifecycle applies when the install
  directory is writable. When it is read-only, the user may disable but not
  uninstall; updates ship with the app and preserve enable state and grants,
  prompting for the new digest. No single-plugin rollback is offered for the
  app-shipped package.
- Uninstall with purge removes the plugin's private storage and, through the
  generic provider-profile purge, every Data Profile owned by the plugin's
  providers and its referenced secrets; uninstall without purge keeps them
  dormant. The purge is audited and is not triggered by disable.
- The mechanism is generic: the loader, enable-state record, and install record
  contain no database/vendor-specific branch, hardcoded plugin id, or product
  policy. The user-facing plugin name and resource values shown in consent
  (including protocol and TLS policy) are data, not mechanism vocabulary.
- The release build emits the package into every supported artifact and CI
  checks presence, structure, and digest. An artifact without runtime support
  marks the plugin unavailable on that platform rather than hiding it.
