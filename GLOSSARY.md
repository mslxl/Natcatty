# Netcatty Native

The language of the SSH workspace: connections, sessions, layouts, vault records,
transfers, forwarding, and synchronization. Use these terms consistently in code,
tickets, tests, and UI strings.

## Language

**Host**:
A saved target the user can connect to, identified by an opaque `HostID` and carrying
connection settings, credentials references, and display metadata.
_Avoid_: server, target, machine

**Host Protocol**:
What a Host's endpoint speaks: `ssh`, `telnet`, or `vnc`. It decides the default
port, the credential bundle, and which Session kind opens. A blank value is the
SSH default. A Local shell and the Mosh and EternalTerminal transports are not
Host protocols.
_Avoid_: connection type, mode

**SSH Transport**:
The way an SSH Host carries its interactive Session: plain SSH, Mosh, or
EternalTerminal. It is meaningful only when the Host protocol is SSH and is
empty for the other protocols. Mosh and ET reuse SSH authentication, routing,
forwarding, and monitoring, but have no file transfer or X11 forwarding.
_Avoid_: protocol, connection method

**Host Group**:
A user-defined grouping of hosts for display and organization. Connection
settings live on each Host, not on its group. In Go, `domain/vault.Group` is a
Host Group with a stable ID and a `(ParentID, Name)` position; its `Path` is
derived from the tree. A Host belongs to at most one group through
`Host.GroupID`; `Host.Group` is the derived path used for display and for the
portable payload.
_Avoid_: folder, category

**Host TOTP**:
A Host's time-based one-time-password authenticator, stored as a canonical
`otpauth://totp/...` URI in the Vault field secret store. The Host record carries only
`HasTOTP`. The keyboard-interactive handler may answer one recognized verification-code
prompt with the current code; the secret and generated codes are never logged.
_Avoid_: MFA secret, 2FA token, OTP password

**Backing**:
The tree a transfer pane reads and writes. Two panes share a Backing exactly when
they address the same tree - one local device, or one Host - even when they are
separate connections or Tabs. Canonical paths are compared within one Backing.
_Avoid_: filesystem, connection, adapter

**File protocol**:
A Host's preferred way to browse and transfer files: automatic, SFTP only, or SCP
mode. Automatic tries SFTP first and may fall back to SCP. SCP mode uses shell exec
and `scp -t/-f` for servers without an SFTP subsystem. Sudo SFTP elevates the
subsystem through a password-on-stdin handshake. A single-channel Host permits one
SSH channel, so it refuses a second one and any SCP fallback that would need it.
_Avoid_: transfer mode, legacy SCP

**Unsaved Host**:
A connection target the user typed but did not save as a Host, so it has no
`HostID`. Records keep the typed label and address and mark it as unsaved; it is
not the local shell and must not be reported or filtered as one. "Draft Host"
means the same thing but is not the preferred term in code or UI.
_Avoid_: local terminal, typed target, ad-hoc host, temporary host

**VNC Host**:
A Host whose protocol is `vnc`, the RFB remote-desktop protocol. It is an
ordinary Host for groups, tags, search, routing, export, and sync, and it opens
a pixel Session in a normal Pane instead of a shell. The saved endpoint is
always the real TCP port (default 5900; display 0-99 maps to 5900-5999), so the
editor's display-number/port toggle is presentation only. Its viewer defaults
live in `VNCConfig`, and its password lives in its own secret slot, independent
of the SSH password. A Host may also carry the RFB stream inside a WebSocket
(`VNCConfig.WebSocket`, the transport a noVNC/websockify page uses); the Port
is then the HTTP port and the display-number input does not apply. Route
controls reuse the Host Chain, Proxy Profile, and Network Profile a Host
already has.
_Avoid_: remote desktop host, screen host, GUI host

**SSH Key**:
A saved private/public key pair, optionally protected by a passphrase.
_Avoid_: credential, keypair

**Identity**:
A named authentication identity that can be attached to one or more hosts.
_Avoid_: account, user

**Snippet**:
A reusable command or script fragment the user can run in a session.
_Avoid_: macro, command

**Snippet Package**:
A hierarchical path that groups Snippets in the Vault.
_Avoid_: folder, category

**Snippet Variable**:
A named placeholder in a Snippet command, optionally with a default, substituted before the command runs.
_Avoid_: parameter, macro

**Vault Note**:
Free-form Markdown documentation kept in the Vault, optionally under a Note Group.
_Avoid_: comment, memo

**Note Group**:
A hierarchical path that groups Vault Notes. It is independent of a Host Group;
deleting a Note Group moves its Notes to the Vault root and never deletes them.
_Avoid_: folder, category

**Known Host**:
A recorded host-key fingerprint and its trust decision.
_Avoid_: fingerprint entry

**Proxy Profile**:
A saved proxy configuration (ProxyCommand, HTTP CONNECT, or SOCKS5) usable by hosts.
_Avoid_: proxy, tunnel

**Network Profile**:
A saved Vault record describing how to join one virtual network, identified by a
Kind (`tailscale` or `wireguard`). Hosts select it by soft reference, like a
Proxy Profile. Its credentials live only in the field secret store; the record
carries `HasAuthKey`, `HasPrivateKey`, and `HasPresharedKey` presence markers.
_Avoid_: VPN, network, tunnel

**Network Provider**:
The runtime dialing port that opens connections through one Network Profile: TCP
for the first SSH dial, plus an optional datagram capability that carries the
in-process mosh client's UDP flow. Tailscale Net and WireGuard Net are its two
implementations.
_Avoid_: VPN client, tunnel, sidecar

**Tailscale Net**:
A Network Provider that joins a tailnet through tsnet, identified by a Control URL,
an optional auth key, a hostname, tags, and the Ephemeral preference.
_Avoid_: Tailscale profile, tailnet

**WireGuard Net**:
A Network Provider that joins a WireGuard network from addresses, DNS servers, an
MTU, an optional listen port, and a peer list, using the embedded netstack. A
wg-quick `.conf` can fill its editor after a reviewed import.
_Avoid_: WireGuard profile, VPN

**First endpoint**:
The first dial target of a whole route: the first jump when a jump chain exists,
otherwise the target Host. A Network Profile applies to the First endpoint.
_Avoid_: destination, final host

**Port Forwarding Rule**:
A saved local, remote, or dynamic forwarding definition and its runtime status.
_Avoid_: tunnel, forward

**Connection**:
An authenticated transport to a single endpoint, shared by reference-counted leases.
_Avoid_: client, socket

**Connection Lease**:
A counted claim on a shared Connection held by a session or forwarding rule.
_Avoid_: reference, handle

**Connection Log**:
One recorded connect attempt or outcome for a Host or the local shell: Host, kind,
status, error, and start/end timestamps. Connection Logs are browsed in the Logs
surface and bounded by retention.
_Avoid_: session log, terminal log, connection history

**Idle Parking**:
The zero-lease state of a Connection kept open for reuse until its idle TTL expires
or the app quits.
_Avoid_: cache, warm pool

**Session**:
A user-visible connection instance (local, SSH, serial, telnet, mosh,
EternalTerminal, or VNC) with its own lifecycle, transport, and surface: a
terminal for a byte stream, or a pixel display for VNC.
_Avoid_: terminal, tab, shell

**Display Session**:
The pixel half of a VNC Session. It carries framebuffer events and display
input instead of a byte stream, so scrollback, capture, compose, broadcast, and
terminal resize do not apply. It is the only new seam a VNC Host adds; the
viewer, the Session, and tests all depend on it.
_Avoid_: VNC terminal, screen session

**View-only**:
A VNC viewer state in which the client writes no keyboard, pointer, or
clipboard-send input, while frame updates, bell, desktop name, and clipboard
pull continue. Local pointer tracking and clip panning still work, and the Pane
still splits, detaches, renames, and closes. A VNC Host's
`VNCConfig.ViewOnly` is the default a new Session starts with.
_Avoid_: read-only, observer, locked view

**Editing Session**:
The service's record of one file handed to an opener: the materialized local copy,
its remote write-back target, and the version it read. An internal editor or an
external application owns the document; the editing session is released when that
document or its pane Tab closes. It is not a terminal Session.
_Avoid_: edit, file session

**Command History**:
The persisted record of commands executed in Sessions and local shells, one row per
execution with Session and Host context, command, cwd, shell, start and finish times,
duration, exit code, origin, author, source, capture tier, and deletion state.
Autocomplete aggregates the same rows instead of keeping its own copy.
_Avoid_: shell history, command log

**Delete Everywhere**:
The explicit, confirmed bulk action that soft-deletes every live Command History
row this device knows, including imported and synced rows, and uploads a delete
record for each row with a UUID identity. Rows this device never downloaded are
out of reach, and the action never calls the Atuin delete-all-store endpoint.
_Avoid_: remote wipe, purge everywhere

**Origin**:
The immutable `host:user` captured when a command ran, recording where it executed
even after a Host is renamed or relabelled. Imported and synced rows keep the origin
from their Atuin record.
_Avoid_: hostname, remote

**Capture Tier**:
How much of one execution Netcatty could observe: Tier 1 from the authoritative
session hook, Tier 2 from native OSC 133/7 integration, and Tier 3 from typed input
plus prompt detection. Imported and synced rows have no tier.
_Avoid_: confidence, quality level

**Shell History File**:
A zsh, bash, or fish history file imported once into Command History. It belongs
to the user's shell and is distinct from the app's Command History; it is never
read live as an autocomplete suggestion source.
_Avoid_: history, command history

**Record Log**:
The append-only local plaintext log of Atuin records: one `create` record per
recorded command and one `delete` record per deleted command, grouped into writer
series. It is not the Vault and is not carried by Vault backups.
_Avoid_: journal, queue, outbox

**Writer UUID**:
The per-install UUIDv7 that owns this device's writer series. It is generated
once, survives restarts, and is reused across account reconnects; it is unrelated
to a command's Origin.
_Avoid_: device id, client id, series id

**Writer Series**:
The ordered records identified by `(writer UUID, tag, index)`. Indexes are
assigned inside the writing transaction, start at 0 for a new series, and are
never reused.
_Avoid_: stream, channel

**Sync Checkpoint**:
The highest writer-series index this device has applied from another writer and
the highest index the server has acknowledged for this device's uploads.
_Avoid_: cursor, offset

**Reindex**:
Moving an unsynced local capture to a new writer-series index because a
downloaded record already occupies that index. The capture keeps its command
and identity; only its position changes, so the server's record and the unsent
capture both survive. A reindexed capture is never acknowledged by the move
itself.
_Avoid_: rewrite, renumber

**Atuin Account**:
The one Atuin service identity this install connects to: a base URL (`atuin.sh`
or a self-hosted Atuin v18.x server), username, auth mode, session token, and
master key. One account exists per install; switching accounts requires logout
first. It is distinct from a Sync Profile, which is a Vault cloud-sync target.
_Avoid_: sync account, Atuin profile

**Session Token**:
The credential an Atuin username/password login mints, or one the user pastes in
advanced mode. It travels as a `Token` or `Bearer` authorization header and is
stored only in the field-secret store; it is never displayed again.
_Avoid_: password, API key

**Master Key**:
The 32-byte Atuin account secret, entered as a BIP39 English mnemonic or a
base64-encoded 32-byte value. It encrypts and decrypts remote Atuin records and
is held only for one remote operation. It does not protect local Command History
and is never written to settings, logs, a portable export, Vault cloud sync, or
a Host.
_Avoid_: encryption key, sync password

**Key Fingerprint**:
A short hash prefix of the Master Key shown in place of the key and retained
after logout, so entering a different key can be recognized and confirmed.
_Avoid_: key hash, checksum

**Remote**:
The single external Atuin sync port. It authenticates the Atuin Account, reads
capabilities and record status, and downloads or uploads domain sync records.
HTTP, MessagePack, PASETO, ciphertext, and wire types stay inside its adapter.
_Avoid_: client, API, transport

**Sync Status**:
The account panel's sanitized account and sync view: disabled, not configured,
locked, idle, syncing, offline, auth expired, key mismatch, incompatible
server, or error, plus the server version, key fingerprint, pending uploads,
and next retry. It never contains the Session Token, Master Key, server
response text, or record payload.
_Avoid_: sync state, error message

**Hibernate**:
The state of a running Session whose one live terminal view is detached while its
transport and application state stay alive, so Resume can reattach a view.
_Avoid_: suspend, park, freeze

**Observer**:
A read-only view of a Session's bounded screen snapshot and later output, fed to a
shadow terminal without claiming the Session's one live view.
_Avoid_: mirror, duplicate view, second terminal

**Render Owner**:
The one window that renders a shell Surface in a frame: `main` or `dropdown`.
While the Dropdown Panel owns rendering, the main window draws a neutral
placeholder, so a Session's one live view is never mounted twice. Render
ownership is a per-frame routing choice, not a Session lifecycle state: it
does not Hibernate or detach the Session and does not move Tabs. It is not an
Observer either: the owner draws the live Surface, not a read-only snapshot.
_Avoid_: focus owner, active window, control owner

**Cursor Animation**:
The terminal cursor's smooth travel from one cell to the next, and its morph when
its shape changes, instead of jumping to the new cell. It changes only how the
cursor is drawn: terminal content, the program's cursor state, and the PTY size
are untouched. It is a device-local motion preference, is suppressed by Reduce
Motion, and places the cursor without animating across structural changes.
_Avoid_: smooth cursor, cursor easing, cursor transition

**Cursor Trail**:
The transient stretch of a moving cursor's rectangle along its direction of
travel. Trail size 0 keeps the rectangle rigid; 1 lets the leading edge arrive
immediately while the trailing edge catches up, giving the longest stretch.
_Avoid_: motion blur, smear, tail

**Cursor VFX**:
The optional particle and landing effects drawn over the terminal cursor:
railgun, torpedo, and pixiedust trails as it moves, and sonicboom, ripple, and
wireframe highlights where it lands. They take the cursor's color, draw above
the text, disappear while the cursor blinks off, and are off by default.
_Avoid_: cursor effects, particles, flair

**Cursor Snap**:
A cursor update that places the cursor on its target with no interpolation and
clears its VFX. Structural changes — resize, font or grid change, alternate
screen, tab, Pane or focus change, hiding, Reduce Motion, or a jump beyond half
the viewport — snap.
_Avoid_: warp, teleport, instant move

**Critically Damped Spring**:
The motion model behind Cursor Animation: each of the cursor rectangle's four
corners approaches its target on a spring tuned to settle as quickly as possible
without overshooting or oscillating. The cursor animation length sets its
stiffness.
_Avoid_: easing curve, tween, lerp

**Hotkey Mode**:
The user-selected action of the global shortcut: `none` releases the
accelerator to the system, `toggle` shows or hides the main window, `quake`
toggles the Dropdown Panel's terminal, and `topdown` toggles the Dropdown Panel
showing the complete application shell. Quake is the default. It replaces the
old enable flag; one `ToggleWindowHotkey` accelerator serves every mode that
registers.
_Avoid_: hotkey action, global hotkey switch, shortcut mode

**Dropdown Panel**:
The frameless, always-on-top, non-activating native Panel that shows the Quake
Workspace or the main shell. It is a singleton created lazily on its first
show and hidden rather than destroyed, with no persisted geometry and no
natural window controls. It is not a detached window and not a Tab, and it
never counts as a window that keeps the application alive.
_Avoid_: dropdown window, Quake window, popup window

**Quake Workspace**:
The Dropdown Panel's own flat terminal Workspace in Quake own mode: an ordered
list of Tabs, one Session and Surface each, with no split Panes and no disk
persistence. Each Tab carries an ordinary Session from the shared Session
service, so history, notifications, and logging behave like any other Session.
It is window-scoped state separate from the main Workspace, and its Tabs never
enter the main Tab strip. "Persistent" here means across hiding, showing, and
mode switches, not across an application restart.
_Avoid_: dropdown Workspace, second Workspace, Quake Tabs

**Follow Mode**:
The Quake source that renders the main Workspace's active Tab in the Dropdown
Panel. The Tab stays in the main Workspace: Follow Mode changes only which
window renders it, never its order, active index, split tree, or Session
ownership, and it never calls Detach, Hibernate, or Resume. The terminal is
resized to the Panel while shown, so scrollback may reflow.
_Avoid_: mirror mode, duplicate view, second terminal

**Workspace**:
The ordered Tabs and split layout of one window, independent of the live
Sessions it currently displays. The main window and detached windows have their
own persisted Workspace. The Dropdown Panel owns the memory-only Quake
Workspace in Quake own mode and otherwise renders the main window's Workspace
without owning it.
_Avoid_: layout, arrangement

**Tab**:
One ordered entry in a Workspace's Tab strip. A Tab owns a recursive split tree of one
or more Panes and is shown as a single strip item.
_Avoid_: session, window, pane

**Pane**:
One leaf of a Tab's recursive split tree, bound to one content: a Session, a file
editor, or a plugin View. A Tab with one Pane looks like a plain terminal tab.
_Avoid_: split, terminal, tab

**Transfer**:
A single tracked file or directory operation in the transfer queue.
_Avoid_: job, task, copy

**Transfer Checkpoint**:
A bounded, fixed-width record of the completed prefix of a directory Transfer.
It lets a resumed Transfer skip entries it already copied after validating them
against a fresh walk. It is not a per-file manifest.
_Avoid_: resume list, file log, progress cache

**Reattach**:
Binding live Backings to a Transfer restored after a restart or cut off by a
lost transport, so the same row can resume from its checkpoint. The surface
reattaches a Host's rows when that Host's SFTP pane reconnects, using the
durable `sourceHost`/`destHost` identity of each row. Reattach keeps the row
identity; Retry is a separate full replay.
_Avoid_: reconnect, rebind, resume

**Pause Latch**:
The sticky request that a running Transfer stop and become paused. It survives
until Resume or Cancel; a second Pause is a no-op.
_Avoid_: pause flag, stop request

**Cancel Latch**:
The sticky, winning request that a Transfer stop for good. It clears the Pause
Latch, drops the checkpoint, and makes a later Retry start over.
_Avoid_: abort flag, stop flag

**Sync Profile**:
A configured cloud-sync target (Gist, Google Drive, OneDrive, WebDAV, S3) with its
own credentials and strategy.
_Avoid_: account, backend

**Vault**:
The complete set of stored hosts, groups, keys, identities, snippets, notes, proxies,
forwarding rules, data profiles, and known hosts.
_Avoid_: database, store

**Export**:
A written document of selected Vault records in one of the portable formats, produced
deterministically. A destructive Export includes credential plaintext and requires
confirmation.
_Avoid_: dump, backup, download

**Local Backup**:
An encrypted, format-versioned snapshot of every Vault table, including the
field-secret ciphertext table, kept under `vault-backups/` on this device so the
user can undo a Vault change locally. It is not an Export and it is not a Sync
Profile copy; it never travels to a Host or cloud service by itself.
_Avoid_: export, dump, cloud copy

**Backup Retention**:
The configured number of Local Backups kept, clamped to 1-100 and defaulting to 20;
older entries beyond it are pruned immediately.
_Avoid_: limit, cap, quota

**Protective Backup**:
The mandatory `before_restore` Local Backup taken immediately before a Restore or a
bulk apply. If it cannot be written, the destructive operation aborts.
_Avoid_: safety copy, pre-restore export

**Restore**:
Replacing every backed-up Vault family with one Local Backup's snapshot in a single
transaction. A failed Restore leaves the current Vault unchanged.
_Avoid_: import, sync down, rollback

**Interface Style**:
The look of the interface's shapes and materials: radii, control and bar sizes, type
scale, translucency, and layout. Classic is the original's shadcn look; macOS is the
macOS Liquid Glass look. It is independent of the color preset, which decides colors
only, and it is device-local: sync never carries it.
_Avoid_: theme, skin, UI mode

**Plugin**:
An installed extension identified by an opaque Plugin ID, carrying a manifest,
permissions, and code. A Plugin is either first-party (built into the app) or
third-party (installed by the user).
_Avoid_: addon, extension, module

**Plugin Package**:
The versioned artifact the user installs: a manifest, code, and assets, identified by
Plugin ID and version. Package identity is not a running identity.
_Avoid_: install, bundle, archive

**App Directory Plugin**:
A Plugin discovered read-only in the install-relative `plugins/` directory, with source
class `app-directory`. Its first enable requires user approval and records a TOFU digest;
a changed digest requires re-approval. It is not a built-in and has no separate trust
tier. When the install directory is read-only it can be disabled but not uninstalled.
_Avoid_: bundled plugin, preinstalled plugin, built-in plugin

**Plugin Manifest**:
The declarative description inside a Plugin Package: identity, version, compatibility,
requested permissions, contributions, and catalogs. The host reads it before any code
runs.
_Avoid_: config, metadata, descriptor

**Plugin Instance**:
One running activation of a Plugin entry, with its own lifecycle, configuration, and
grants. Stopping and restarting preserves configuration but not volatile state.
_Avoid_: process, fiber, worker

**Plugin Permission**:
A user-granted, resource-scoped capability a Plugin Instance needs for a host service or
contribution. Permissions are requested by the manifest and granted by the user; they
are never ambient.
_Avoid_: right, scope, access

**Plugin Runtime Mode**:
The engine a process uses for Plugin Instances: `compiler`, `interpreter` compatibility
mode, or `unavailable` on an unsupported platform. The host records it in the startup
log and exposes it to plugin diagnostics; interpreter mode never relaxes timeouts.
_Avoid_: engine fallback, slow mode, degraded mode

**Plugin Contribution**:
A declared extension point a Plugin adds to the host, such as a command, menu item,
keybinding, view, setting, language service, MCP tool, or provider. A contribution is
declared in the manifest, not created at runtime.
_Avoid_: hook, extension point, registration

**View Contribution**:
A Plugin Contribution describing a named view the host may present, including its
allowed placements, whether it is singleton or multi-instance, its context kind
(`global` or `host`), and optional home-sidebar metadata.
_Avoid_: panel, widget, screen

**View Instance**:
One live presentation of a View Contribution for a fixed context, with its own UI
session, native tree, focus, and event routing. The same View Instance keeps its logical
state when moved between placements; it is not recreated.
_Avoid_: view, tab, window

**View Surface**:
The host container that shows a View Instance in one placement. Surfaces are owned by
the host; a Plugin never creates or moves them directly.
_Avoid_: host, container, mount

**Placement**:
Where a View Instance is shown: pane, tab, page, window, or aside. Placement is a
property of the instance's current surface, not of the View Contribution's identity.
`page` holds one instance for a singleton contribution and one instance per open
page/tab/window for a multi-instance contribution.
_Avoid_: location, slot, position

**Connection Provider**:
A Plugin Contribution that opens a non-built-in protocol and returns a terminal byte
stream. It is distinct from a Host and a Session, and authentication stays host-owned.
_Avoid_: driver, protocol, transport

**Data Provider**:
A Plugin Contribution that opens non-terminal data connections and returns typed result
envelopes. It is distinct from a Host, a Session, and a Connection Provider.
_Avoid_: database driver, connector, adapter

**Data Profile**:
A saved, user-selected data-provider configuration: provider-defined fields, secret
references into the Vault, and an access mode. It is distinct from a Host, a Session,
a Data Connection, and a Data Provider.
_Avoid_: connection string, data source, DSN

**Connection Profile**:
The user-facing name for a Data Profile owned by a DataDeck provider. One Connection
Profile names one target; profiles, not databases, are children of a Host.
_Avoid_: database, connection, data source

**Driver Support Level**:
A data-provider plugin's declaration of how much of its provider it implements: `full`,
`partial`, `minimal`, or `unsupported`, with capability flags. It is plugin metadata
rendered by the plugin, not a host contract.
_Avoid_: tier, compatibility, feature matrix

**DataDeck**:
The first-party database workbench Plugin (`natcatty.datadeck`) that owns database
providers, Connection Profiles, the in-guest engine, and the workbench views. The app and
plugin system contain no database features.
_Avoid_: DBX, database plugin, DB client

**Workbench**:
The shared DataDeck surface for a connection: connection rail, object explorer, editor,
result/messages/plan area, inspector, and status strip. It is used by both the Database
page and the Host view.
_Avoid_: database window, query window, IDE

**Plugin Data**:
The host-opaque, schema-versioned namespace a Plugin owns on a Host or Data Profile. The
host preserves, exports, backs up, restores, and syncs it verbatim without interpreting
its fields; while the owning Plugin is not ACTIVE it is dormant and read-only.
_Avoid_: custom fields, provider fields, extra metadata

**Plugin Private Storage**:
A per-plugin local key/value store under the application data directory, with per-value
and per-plugin quotas. It is not Vault-synced Plugin Data; clearing it never deletes
user-owned files on disk.
_Avoid_: cache, plugin data, scratch space

**Host Service**:
A capability the host exposes to Plugin Instances through the runtime boundary, mediated
by Plugin Permissions. Plugins never call each other directly.
_Avoid_: API, SDK, syscall

**Remote Runtime**:
A declared program or digest-verified plugin-package asset run by the host-owned remote
process service on an exact saved Host, with user consent, stdio streaming, timeout,
cleanup, and audit. It runs on the Host, not on the Natcatty machine, and is not a local
sidecar, JVM, or external driver runtime.
_Avoid_: sidecar, helper process, remote shell

**Plugin Service**:
A service a Plugin offers to other Plugin Instances through the host broker, declared by
name and version and invoked only under an explicit grant. It is not a Host Service and
never carries the host's authority.
_Avoid_: API, RPC, endpoint
