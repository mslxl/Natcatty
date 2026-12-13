# Native window and tab model

We reproduce the original window topology natively: one main window with a fixed root
surface set (`vault`, `sftp`), ordered work tabs, and a separate editor-tab namespace; a
singleton settings window; detached session and editor windows; and a tray entry point.
This preserves navigation and restore behavior users already rely on; the cost is that
UI state must be partitioned per window and the app-lock gate must wrap every window.

**Status**: accepted

**Amended by [ADR-0021](0021-dropdown-panel-and-four-mode-hotkey.md)**: a
fourth native window kind, the Dropdown Panel, is added beside the main,
settings, and detached windows. It is not a detached window and does not own
the main Workspace: Follow Mode and top-down only borrow its rendering, while
Quake own mode gives the Panel a memory-only Workspace of its own. The
window-scoped state rule and the one shared App Lock gate below still hold.

**Considered Options**:
- A single-window app with an in-window settings page: simpler state, but breaks
  existing detach/settings workflows and persisted layout expectations.
- A web-style router: no fit for native windows and multi-window state.

**Consequences**:
- Window-scoped state lives in `ui/<area>/state`; shared state stays in `application`.
- Editor tabs remain a separate namespace. Plugin views become tabs only through the
  view placement model (ADR-0019): they share the work-tab strip under the
  `view:<instanceId>` namespace and are not editor tabs; `page` is singleton per view.
- A plugin `window` placement opens plugin-owned detached windows, not new root
  surfaces. The main window's fixed root surface set (`vault`, `sftp`) is unchanged.
- Tray on Linux degrades to a small native window because AppIndicator exposes a menu
  only.
