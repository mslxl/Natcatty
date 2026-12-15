# Plugin UI surfaces and view placement

Plugin UI is native-first with an optional sandboxed web surface, and a plugin view must
keep its logical state when the user moves it between placements. We define a native
`netcatty.ui` ABI over a retained node tree with atomic patch batches, plus a sandboxed
WebView for web-based plugins, and a view model with five placements. This keeps
host-owned focus, IME, accessibility, theming, and localization while letting one View
Instance survive a move; the cost is a large host-owned UI ABI and a strict WebView
sandbox. The ABI defines the full widget set now, including data grids, graphs, canvas,
rich text, virtual lists, custom fonts, animations, and an embedded WebView node.

**Status**: accepted

**Amends**: ADR-0006 (view tab clause), ADR-0007 (WebView boundary).

**Considered Options**:
- WebView-only plugin UI: one rendering model, but abandons native accessibility,
  theming, and performance, and makes every plugin a browser application.
- Native-only plugin UI: stronger consistency, but blocks web-based plugins and rich
  embedded content.
- Recreate the view on every placement move: simpler containers, but loses unsaved state
  and contradicts instance identity.

**Consequences**:
- The native ABI is a retained tree with atomic patch batches, host-owned layout,
  focus, IME, and accessibility, a closed widget set, and an SDK declarative layer.
  Text nodes carry strings the plugin has already resolved.
- Plugin WebViews use the sandbox from ADR-0007: per-plugin origin
  `natcatty-plugin://<plugin-id>/`, strict CSP, a verified bridge, and no access to the
  host browser session. The host-routed browser remains the only WebView outside that
  sandbox.
- The Note WebView-first exception does not relax that sandbox. Its rich-Markdown CSP
  profile and DOM-sanitizer policy are host-owned and reviewed per View; another
  plugin cannot declare or inherit the Note profile, and raw HTML never becomes a
  trusted script surface. The richer profile is bound to the Note View's opened entry;
  no other View, embedded WebView, or asset of the plugin inherits it.
- Placements are `pane`, `tab`, `page`, `window`, and `aside`. Moving a view preserves
  the same View Instance and its logical state. `page` supports both policies: a
  singleton View Contribution keeps one page, while a multi-instance View Contribution
  may open one page per page/tab/window with a stable instance id and restore every
  instance by id. View tabs share the work-tab strip under the `view:<instanceId>`
  namespace and are not editor tabs.
- View Contributions declare a context kind (`global` or `host`). `page` requires
  `global`; `aside`, `pane`, `tab`, and `window` may be host-scoped, and the host
  derives the Host id from the Host target or active Host Tab. A View target (Host Tab
  id plus split slot) lets an open or move place a pane beside the active Tab's
  terminal. Home-sidebar metadata adds each Page contribution once, including
  multi-instance pages.
- Each View Instance has its own UI session, native tree, focus, and event routing.
  `ui.open_view`/`ui.restore` return an instance handle and `ui.attach(handle)` selects
  the session for subsequent `ui.*` calls; the plugin fiber still serializes calls. A
  plugin with no View keeps a default session. A guest trap or deadline fails the fibers
  and closes all of the plugin's Views with a host-rendered error; a host-side protocol,
  patch, or target error closes only the affected instance.
- The native UI ABI adds a code editor with range-based chunked text (≤64 KiB per
  chunk, a 1 MiB buffer per editor, cursor/diagnostic mapping to the full buffer), real
  tabs, anchored popup/modal/context menus, editable multi-select grids, split layouts,
  status/progress, toast, and local/remote file pickers. The host's built-in SQL
  language id, keyword table, comment rule, and `.sql` mapping are removed; language
  grammar and semantic spans are supplied by the View's plugin through the generic
  language-provider surface.
- Plugin strings resolve through the host i18n service at display time. The UI ABI gains
  logical `start`/`end` layout mirrored under RTL and a `locale_changed` event. There is
  no per-plugin locale override; numbers, dates, and relative times follow the host
  locale.
- The Home page, home sidebar, and side tool become contribution-driven registries; the
  main window's fixed root surface set is unchanged.
- System panel and System manager contributions are data-only typed descriptors rendered
  by the host inside one host-owned Extensions tab; the native UI ABI is reached only
  through `aside`, `page`, or `window` View Instances, never inside the built-in system
  surfaces.
