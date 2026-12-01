# Wallpaper is a per-surface paint layer, and video is the one window-root exception

A Wallpaper is drawn by each participating surface, not once at the window
root. Every surface keeps the fill it already had as its base, asks the
Wallpaper renderer for that base and a draw callback, paints the callback into
its own box, and then draws its content over it. The image is sampled in window
coordinates, so all surfaces show the same window-anchored picture and content
motion, scrolling, or a moving copy never drags it along. Moving Pane and Tab
copies are built muted and paint the stationary crop themselves.

**Status**: accepted; the per-surface desktop path is implemented here, and the
video window-root exception is documented here for the later video work.

**Context**: IntelliJ draws its background image as a paint layer under each
component's own background, so every component either exposes the image or
paints an opaque background over it. ADR 0020 fixes the window material at
window creation, ADR 0021 keeps the terminal grid untouched, and ADR 0026
forbids reflow or decode during Pane and Tab motion. MyGo's video player has no
public bitmap: a video can only be composited by MyGo as a window-root element,
outside the widget paint order. The prototype compared two implementations of
the same surface table: a Layered composition, in which each surface paints the
image over its base, and a Deepest shortcut, which paints the image once at the
deepest participating surface that the layout happens to expose.

**Decision**: Use the Layered composition. The renderer exposes
`Surface(c, base) (color, draw)` and a mute scope. A participating surface
calls `Surface`, passes the returned color to `Element.Background`, and the draw
callback to `Element.Draw`; the image therefore sits between the surface's base
and its children. Nested participating surfaces each repeat the composition
over their own base, which is why N image draws happen per frame instead of
one. A base that is already opaque hides the outer image, so content cards,
explicit terminal backgrounds, selections, the cursor, terminal images, and VNC
remote pixels stay visible over it.

Motion copies are the exception to moving surfaces. A Pane or Tab copy is built
inside `Muted`, where every nested `Surface` returns its plain base and paints
no image. The copy's outermost element calls `Mask` instead, which ignores the
mute scope, so the copy paints the stationary window crop while its content
moves over it. Direct fills inside the copy (warp and reclaim shapes, blank
bodies) use `Mask` too. This keeps the image glued to the window for the whole
motion and keeps the copy from painting a second, moving image.

The Deepest shortcut is rejected. It saves image draws, but it leaves the
exposed gaps between surfaces unpainted because the "deepest" surface differs
by layout and style: the prototype measured a 1.6 % exposed-gap pixel
difference at 15 % opacity, with a maximum channel difference of 29. Home,
the floating sidebar, and the phone layouts expose more gaps, not fewer, and a
gap cannot be repaired without returning to per-surface painting.

Video is the one window-root exception. MyGo exposes no video bitmap, so a
video is a single element at the window root and every surface above it paints
no base: participating surfaces return `Transparent` in video mode. The window
theme background is the base under the video, and motion masks paint that
background rather than an image. Still and animated Wallpapers never take this
exception.

**Considered Options**:
- Layered per-surface painting (chosen): each surface owns its base, image, and
  content in that order. It is correct for every layout and keeps content
  z-order automatic, at the cost of several clipped image draws per frame.
- Deepest-surface painting: one image draw at the deepest exposed surface.
  Rejected because exposed gaps stay unpainted (1.6 % of the prototype's
  pixels at the acceptance opacity), and no single depth is correct across
  Home, the floating sidebar, Pane splits, and the phone shells.
- A window-root image with transparent surfaces: it would mimic video, but it
  would remove every surface's own base tint and make opaque content surfaces
  depend on a global transparency mode. Rejected for still and animated
  Wallpapers; this is exactly the accepted video exception.
- Restoring any OS window transparency: rejected. The Wallpaper is drawn, not
  an OS material, and ADR 0020 keeps window material a creation-time setting.

**Consequences**:
- N image draws happen per frame instead of one. The draws are clipped to
  surface boxes and reuse one uploaded bitmap; tests assert that scrolling,
  motion, and draw-time display edits cause no decode, upload, or tile build.
- Inner opaque bases hide the outer image. This is how content cards, terminal
  cells with explicit backgrounds, selection, the cursor, and VNC pixels stay
  opaque without a second z-order mechanism.
- Motion copies show the copy owner's base for the brief run, and the
  terminal's usual base tint can shift to the Pane base inside a moving copy.
  The transient is accepted and tested for stationarity.
- Video loses the per-surface base tints (title bar and terminal background);
  the measured Δ is up to 172 at 50 % for a root-layer-like composition.
- Vibrancy is suppressed while a Wallpaper is active; the window frame paints
  its opaque base instead, and the Window opacity setting stays orthogonal
  because it multiplies the whole native window.
- The animated software-raster path may drop frames at 2x display scale. This
  cost is recorded in the animation design and accepted; still and video modes
  are unaffected by it.
- No OS transparency and no MyGo patch are needed.
