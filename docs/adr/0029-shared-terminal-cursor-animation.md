# One cursor-animation core animates both terminal renderers

Natcatty's terminal cursor moves smoothly from cell to cell, the way Neovide's
does: four corners pulled by critically damped springs, a rectangle that
stretches in the direction of travel, and optional particle or landing effects.
The animation is computed once by a dependency-free package,
`ui/terminal/cursoranim`, and drawn by both renderers — the native terminal
view that paints the grid directly, and the Lens flow that rebuilds its cell
grid every frame. Only the drawing differs. The settings live in the
device-local `Motion` block, default to on at 150 ms with the maximum trail and
no effects, and Reduce Motion, a disabled setting, an unfocused or hidden
cursor, and any structural change snap the cursor instead of animating it.

**Status**: accepted; implementation follows the terminal cursor-animation
implementation spec.

**Context**: The app has two cursor renderers. `ui/terminal/view.go` paints a
persistent terminal grid imperatively, so it can update an animation in the
paint pass and ask for another frame without rebuilding anything.
`ui/terminal/appview` rebuilds the Lens flow from a snapshot every frame, so its
animation state has to live above the per-frame `Pane`, in `Surface` and the
phone's `ghosttyScreen`. Both render block, bar and underline cursors, blink, and
respect the program's DECSCUSR shape; the Lens grid additionally replays the
cursor cell in reverse video. The desktop and the phone share the same terminal
view, so whatever is decided for one has to hold for the other.

Neovide's behavior is a useful reference because it is small and well defined:
the spring is critically damped with `omega = 4/T`, the trail comes from giving
the leading corners a shorter duration than the trailing ones, the jump is
aligned to the direction of travel, short one- or two-cell hops use a fixed
40 ms, and six optional VFX are simple geometric draws over the text. Natcatty
does not want a second animation framework: MyGo's `ElementTransition` with a
changing size asks a terminal to lay out at every intermediate size, which
[ADR 0026](0026-pane-motion-no-reflow.md) already rejects for a Pane's content.

**Decision**:

- **One core, stdlib only.** `ui/terminal/cursoranim` owns the spring, jump,
  trail, shape morph, snap rules, time model and VFX state. It takes a target
  rectangle in DIP and returns a four-corner quad plus an ordered effect list;
  it does not know about shapes, wide cells, fonts, blink, MyGo or preferences.
  It is an exported package, not `internal`, because `ui/session` and
  `ui/phoneshell` hold its `State` for the Lens flow.
- **The renderers keep ownership of presentation.** Each computes the target
  geometry (block, bar, underline, wide block), the cursor color, blink timing
  and clipping. The native view updates the state in its paint pass with
  `p.Now()` and asks for another frame only while the animation is active; the
  appview updates it in the build pass with `c.Now()` and draws a grid-level
  overlay. The native view requests the display's refresh rate on the desktop
  and 60 Hz on the phone.
- **At rest, both renderers keep their existing drawing.** The native path
  still fills the block behind the text and re-cuts the glyphs in reverse
  video; the appview still replays the cell in reverse video and draws its
  static box. Only while the cursor is moving does a renderer draw a
  four-corner quad instead, and then it does not repaint glyph colors. This
  keeps the settled cursor pixel-identical to today and confines the transient
  to the animation.
- **Structural changes snap.** Resize, font or DPI change, terminal
  replacement, alternate-screen entrance or exit, own-view, tab, Pane or focus
  change, hiding, Reduce Motion, a disabled setting, a first frame, and a jump
  beyond half the viewport all place the cursor on its target and clear VFX
  instead of animating. A shape change is not structural: it morphs the new
  rectangle using the previous jump's duration, restarts landing highlights and
  keeps existing trailing particles, as Neovide does.
- **Settings are a device-local motion preference.** `Motion.TerminalCursor`
  carries `enabled`, `length`, `trailSize` and `vfxModes`. The defaults are on,
  0.15 s, 1.0 and none. `Motion` is already stripped by `Portable` and kept by
  `MergePortable`, so the animation never travels through device sync. Particle
  parameters are internal constants in the first version.
- **The terminal owns the drawn column.** A write that ends in a line feed or
  a carriage return leaves the emulator's cursor on a row's first column
  before that line is drawn (a shell prompt, a program's gutter). While no
  command runs — the OSC 133;C..D window, which the terminal tracks from the
  marks themselves — the Terminal keeps reporting the column the cursor had
  before that write until the line supplies its own, and both renderers
  (`paint.go` for the native view, `ScreenFrameWithCursorTheme` for the
  appview) place the cursor there instead of on the first column. A running
  program keeps its own column, so bulk output never oscillates. A program's
  synchronized update (mode 2026) holds its starting column for the same
  reason, since the screen shows as it was when the update began. This is a
  placement rule, not an animation one: the core is never handed a cell the
  terminal would not show, so an Enter moves the cursor straight to the
  prompt or indent column rather than dashing to the left edge and back.
- **Effects are off by default and bounded.** All six Neovide VFX are
  implemented faithfully, but a cursor generates at most 64 particles on the
  desktop and 24 on the phone, with no global counter. There is no global frame
  or particle scheduler; MyGo already coalesces repaint requests, and the
  visible Pane count bounds the total.

**Considered Options**:

- **Animate separately in each renderer.** It avoids one shared package, but
  the spring, trail, jump and VFX would drift between desktop and phone, and
  the appview would need a second implementation of the same math. Rejected.
- **Put the core in `ui/terminal/internal/cursoranim`.** The smaller surface
  looks attractive, but Go forbids `ui/session` and `ui/phoneshell` from
  importing it, and those are exactly the owners of the Lens animation state.
  Rejected.
- **Animate the cursor with MyGo's `ElementTransition`.** It would reuse an
  existing animation facility, but it animates layout: the terminal would be
  laid out per frame, which is the reflow problem ADR 0026 rejects, and it
  cannot express four independent corners with per-corner durations. Rejected.
- **Draw a live cursor overlay even at rest.** It gives one drawing path, but
  the appview and native renderers both show the character under a block cursor
  by reversing the cell; an always-filled overlay would cover that glyph. At
  rest the existing path is kept instead.
- **Sync the cursor animation with the Vault.** It would give every device the
  same look, but motion is a per-device ergonomic and battery preference, and
  `Motion` is already device-local for exactly that reason. Rejected.
- **Turn VFX on by default and expose every particle parameter.** It shows off
  the port, but particles are the most expensive part on phones and the
  least-likely-wanted default; six modes with fixed parameters already cover
  the taste space. Rejected for the first version.
- **Add a global animation scheduler with a shared particle budget.** It would
  make worst-case cost explicit, but it adds a central lifecycle for four
  visible Panes at most and duplicates what MyGo's frame coalescing already
  does. Rejected; renderers may lower their per-instance limit instead.

**Consequences**:

- A cursor lags the text by up to the animation length while the user types.
  The lag is bounded, the cursor is always converging, and Reduce Motion or the
  setting turns it off. This is the same trade Neovide makes.
- Structural changes are visibly instantaneous. The cursor never flies across a
  resized, replaced, background or freshly focused terminal, and an unfocused
  or hidden terminal emits no animation frames.
- Output and the PTY are untouched. The animation only changes how the cursor
  is painted, so no terminal content reflows as a side effect. The existing
  replay, selection and scroll paths keep working.
- At-rest rendering must stay pixel-identical, so the animation is opted into
  by the renderers rather than replacing the static path. A future change to
  the static cursor rendering must keep the moving path in sync.
- The blink is a renderer concern. The core reports that the target moved; the
  renderers reset their blink timers, and both hide the cursor and its VFX
  while the blink is off.
- The phone and desktop share behavior but not budgets: the phone caps frames
  at 60 Hz and particles at 24. Those numbers are initial values to revisit on
  low-end hardware, not contracts.
- Tests are headless: pure unit tests for the core, and `ui.Tester` pixel-band
  and `FramePending` assertions for the two renderers. There are no golden
  images, because fonts and platforms differ.
- Smooth scrolling and a multi-cursor global budget remain out of scope; if
  either arrives, it must integrate with this core rather than bypass it.
