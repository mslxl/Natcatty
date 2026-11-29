# Animated and video wallpaper feasibility

Date: 2026-11-29
Scope: Natcatty at `dfb28675a` with MyGo v0.10.0 pinned at
`third_party/mygo` commit `ebde9399` (`go.mod:21`, `go.mod:116`).
Question: what can Natcatty + MyGo decode and play for an animated or video
wallpaper on desktop, iOS, and Android, and what would it cost?

Method: read the pinned MyGo tree, Natcatty's media plumbing, and the Go
toolchain's build-constraint rules; confirmed backend selection with the Go
1.27.4 `go list` for `darwin`, `ios`, `android`, `linux`, and `windows`;
reproduced animated-WebP decoding with a 140-byte, 2-frame `img2webp` file and
`golang.org/x/image` v0.48.0; and ran MyGo's GIF/APNG/video headless tests on
`darwin/arm64` (`go test github.com/egoist/mygo/ui -run
'TestGIFDecoderFrames|TestAPNGDecoderFrames|TestVideoDropsLateFrames|TestVideoPause|TestVideoSeek|TestVideoReduceMotion|TestVideoStopsWhileHidden'
-count=1` → `ok`). No device or simulator run was made; claims that depend on
runtime behaviour are labelled **unverified**. Every claim cites the source
that owns it as `path:line`.

## Verdict

MyGo v0.10.0 already ships an animation stack that covers most of a wallpaper
feature without a new dependency or host patch:

- Animated GIF and APNG decode **in pure Go on every platform**, with correct
  disposal/blending, frame durations, looping, pause, and seek
  (`third_party/mygo/ui/gif.go:24-43`, `third_party/mygo/ui/apng.go:46-51`).
- `ui/video` plays system-decoded video on macOS (AVFoundation), Windows
  (Media Foundation), Linux (GStreamer), and browsers
  (`third_party/mygo/ui/video/video.go:1-26`, `third_party/mygo/docs/ui/video.md:172-192`).
  It is the same kind of element as `ui.Image`, and MyGo documents it for "a
  clip looping behind the content" (`third_party/mygo/docs/ui/video.md:5-9`).
- iOS compiles the same AVFoundation backend: the file's build tag is
  `darwin`, and Go satisfies `darwin` for `GOOS=ios`
  (`third_party/mygo/ui/video/avf_darwin.go:1`,
  `go/build/build.go:1965,1994` in Go 1.27.4). The iOS host links AVFoundation
  and Metal (`third_party/mygo/cmd/mygo/ios.go:128`,
  `third_party/mygo/ui/gpu_darwin.go:1`). MyGo's docs do not promise iOS video,
  so this is **available in code but unverified on a device**.
- Android has **no `ui/video` backend**: GStreamer is explicitly excluded and
  the fallback returns `ErrUnsupported`
  (`third_party/mygo/ui/video/gst_linux.go:1`,
  `third_party/mygo/ui/video/other.go:1-5`). Android video exists only as a
  native platform view through `plugins/videoplayer` (MediaPlayer +
  `TextureView`), which draws under the content in a hole of its frames
  (`third_party/mygo/plugins/videoplayer/android/VideoPlayerPlugin.kt:14-15`,
  `third_party/mygo/docs/mobile/plugins.md:156-159`).
- Animated WebP and AVIF are **not supported**. `golang.org/x/image/webp`
  only decodes a still WebP: it declares the animation bit but has no
  `ANIM`/`ANMF` case, so it skips those chunks and returns
  `webp: invalid format` at end of file
  (`golang.org/x/image@v0.48.0/webp/decode.go:48-56,57-195,164`). This is a
  hard decode error, not a first-frame fallback; a 2-frame `img2webp` file
  reproduced it. Natcatty's native libwebp path is a still-image incremental
  decoder, not the `WebPAnimDecoder`
  (`ui/terminal/lensview/webp_tolerant.go:1-20`).

No new third-party Go dependency is needed for GIF/APNG anywhere, or for
H.264/AAC MP4/MOV video on desktop and iOS through `ui/video`. Android video
works only through the native `plugins/videoplayer` view: no Go dependency, but
also no composited texture. No MyGo host patch is needed for those routes. A
*composited texture* video wallpaper on Android would need a new MyGo backend
(host patch, ADR-0022 approval); supporting animated WebP or AVIF would need a
new dependency.

## 1. Animated images

| Format | Decode path | Frames? | Platforms | Notes |
| --- | --- | --- | --- | --- |
| GIF (animated) | `ui.NewGIFDecoder` (`third_party/mygo/ui/gif.go:29`) | All frames, correct disposal | All (pure Go) | Decodes the whole animation up front |
| APNG | `ui.NewAPNGDecoder` (`third_party/mygo/ui/apng.go:51`) | All frames, correct dispose/blend | All (pure Go) | Keeps frames compressed, decodes each at play |
| GIF via `ui.DecodeBitmap` | `image/gif` registration (`third_party/mygo/ui/bitmap.go:7`) | **First frame only** | All | Documented: "GIF (its first frame)" (`third_party/mygo/ui/bitmap.go:124`) |
| Static WebP | `golang.org/x/image/webp` registration (`third_party/mygo/ui/bitmap.go:14`) | First/only image | All (pure Go) | No animation support |
| Animated WebP | none | **No — hard decode error** | — | `x/image/webp` has no `ANIM`/`ANMF` case; a real animated WebP returns `webp: invalid format` (`golang.org/x/image@v0.48.0/webp/decode.go:48-56,57-195`) |
| AVIF | none | **No** | — | No decoder in the dependency graph |

GIF specifics:

- `NewGIFDecoder` calls `gif.DecodeAll`, so the entire animation is in memory
  before playback (`third_party/mygo/ui/gif.go:29-30`); MyGo documents "a byte a pixel for each
  frame" (`third_party/mygo/docs/ui/video.md:128-133`).
- Each frame is composited over the previous one according to disposal
  background/previous (`third_party/mygo/ui/gif.go:46-60`, `third_party/mygo/ui/gif.go:86-134`).
- Delays of 10 ms or less become 100 ms, as browsers do (`third_party/mygo/ui/gif.go:63-68`).
- The GIF's own loop count is ignored; `VideoPlayer.SetLoop` decides
  (`third_party/mygo/ui/gif.go:24-28`).

APNG specifics:

- Frames stay compressed as per-frame PNGs and are decoded as they play
  (`third_party/mygo/ui/apng.go:16-19`, `third_party/mygo/ui/apng.go:186-208`), so memory is the compressed file
  plus one RGBA canvas (plus a second saved canvas while a frame uses
  `DisposalPrevious`) rather than all frames expanded
  (`third_party/mygo/ui/apng.go:20-27,199-201`).
- Disposal (`APNG_DISPOSE_OP_BACKGROUND`/`PREVIOUS`) and blend
  (`APNG_BLEND_OP_OVER`) are implemented (`third_party/mygo/ui/apng.go:38-42`,
  `third_party/mygo/ui/apng.go:196-208`).
- A plain PNG is accepted as a one-frame video (`third_party/mygo/ui/apng.go:46-51`,
  `third_party/mygo/ui/apng.go:146-152`).
- The only built-in dimension guard is `w*h > MaxInt/4`, plus frame-bounds
  checks (`third_party/mygo/ui/apng.go:93`, `third_party/mygo/ui/apng.go:110-112`). There is no byte, frame-count,
  or megapixel cap.

`ui.DecodeBitmap` and `DecodeBitmapScaled` still matter as the fallback for a
poster frame: they decode PNG/JPEG/GIF(first frame)/WebP/BMP
(`third_party/mygo/ui/bitmap.go:124-148`, `third_party/mygo/docs/ui/image.md:20`).

## 2. Video

### 2.1 `ui/video` (system frameworks)

The package API is `video.Open(path)`, `video.OpenURL(url)`, and
`video.OpenData(bytes)`, each returning a `*ui.VideoPlayer`
(`third_party/mygo/ui/video/video.go:47-78`). It reports
`ErrUnsupported` when the system has no usable framework
(`third_party/mygo/ui/video/video.go:33-38`).

| System | Framework | Frame handoff | Source |
| --- | --- | --- | --- |
| macOS | AVFoundation `AVPlayer` + `AVPlayerItemVideoOutput`, VideoToolbox decode | NV12 `CVPixelBuffer` backed by IOSurface, wrapped as a Metal texture with no copy | `third_party/mygo/ui/video/avf_darwin.go:20-25`, `third_party/mygo/docs/ui/video.md:177-183` |
| Windows | Media Foundation `IMFMediaEngine` (frame-server), DXVA | engine-owned BGRA Direct3D textures, copy on GPU | `third_party/mygo/ui/video/mf_windows.go:1`, `third_party/mygo/docs/ui/video.md:180` |
| Linux | GStreamer 1.x `playbin` + `appsink`, VA-API where installed | NV12 planes uploaded by OpenGL, converted in shader | `third_party/mygo/ui/video/gst_linux.go:1,21-33`, `third_party/mygo/docs/ui/video.md:181` |
| Browsers | `<video>` element | WebGL uploads the element GPU-to-GPU | `third_party/mygo/ui/video/element_js.go:1`, `third_party/mygo/docs/ui/video.md:182` |
| iOS | same `darwin` AVFoundation file (Go matches `darwin` for `ios`) | Metal via `third_party/mygo/internal/gpu/metal/video.go` | `third_party/mygo/ui/video/avf_darwin.go:1`, `go/build/build.go:1965,1994`, `third_party/mygo/internal/gpu/metal/video.go:1` |
| Android | **none**; falls back to `ErrUnsupported` | — | `third_party/mygo/ui/video/gst_linux.go:1`, `third_party/mygo/ui/video/other.go:1-5` |

Format support is the system's, not MyGo's:

- H.264 + AAC in MP4/MOV play on every supported system; HEVC, VP9, and AV1
  play "where the system has their decoders"; HLS on macOS, Windows, and
  browsers (`third_party/mygo/ui/video/video.go:19-21`,
  `third_party/mygo/docs/ui/video.md:189-192`).
- Linux needs `gstreamer1.0-plugins-base` at runtime and an H.264 decoder such
  as `gstreamer1.0-libav`; missing pieces surface as `ErrUnsupported` or a
  player `Err` (`third_party/mygo/ui/video/gst_linux.go:129-146,242-260`,
  `third_party/mygo/docs/ui/video.md:187-192`). GStreamer is a runtime/packaging dependency, not
  a Go module.
- Windows on Arm has a known B-frame reorder delay; MyGo recommends encoding
  without B-frames where it matters (`third_party/mygo/docs/ui/video.md:194-199`).
- On iOS the AVFoundation backend is compiled and the framework is linked, but
  MyGo's documented support matrix stops at macOS/Windows/Linux/browsers
  (`third_party/mygo/docs/ui/video.md:177-183`) and `avf_darwin.go`'s own comment says "On
  macOS" (`third_party/mygo/ui/video/avf_darwin.go:20`). Treat iOS video as **needs a device
  test**, not as a guaranteed feature.

### 2.2 Phone-native video plugin

`plugins/videoplayer` is the documented phone route:

- iOS: `AVPlayerLayer` in a `UIView`, `AVPlayer` + `AVPlayerItem`, periodic
  state updates, loop/mute/autoplay (`third_party/mygo/plugins/videoplayer/ios/VideoPlayerPlugin.swift:5-6,44-56`).
- Android: `MediaPlayer` rendering into a `TextureView`, loop/mute, prepared
  listener, video-size fitting (`third_party/mygo/plugins/videoplayer/android/VideoPlayerPlugin.kt:14-15,30-48,61`).
- The manifest declares the iOS framework dependency explicitly
  (`third_party/mygo/plugins/videoplayer/mygo-plugin.json:4`).
- It exposes `Play`, `Pause`, `Seek`, `SetVolume`, `SetRate`, `State`, and
  `Destroy` (`third_party/mygo/plugins/videoplayer/videoplayer.go:127-147`).
- **Compositing constraint:** the native view "shows under the content, in a
  hole of its frames, as a web view does" (`third_party/mygo/docs/mobile/plugins.md:156-159`,
  `third_party/mygo/plugins/videoplayer/videoplayer.go:7-10`). It is not a `ui.Bitmap`/texture
  that can sit behind opaque terminal cells. A wallpaper drawn behind an opaque
  terminal background would be hidden; making it visible requires the terminal
  surface to be transparent in that region. That is a design decision, not a
  drop-in.

### 2.3 No video decoder in Natcatty

Natcatty has no `ui/video`, `ui.VideoPlayer`, `ui.NewGIFDecoder`, or
`ui.NewAPNGDecoder` call today (repository-wide grep; the only image decode is
`ui.DecodeBitmap` at `ui/terminal/lensview/lensview.go:3509` and
`ui/browser/polish.go:419`). Everything in section 5 is still-image plumbing.

## 3. Frame pacing, upload, dropping, pause

### 3.1 Pure-Go decoders (`ui.VideoPlayer`)

- A `VideoDecoder` is pulled one frame at a time; the player owns the clock
  (`third_party/mygo/ui/video.go:17-29`).
- A goroutine decodes `videoAhead = 2` frames ahead of the playhead
  (`third_party/mygo/ui/video.go:53-54`, `third_party/mygo/ui/video.go:491-498`,
  `third_party/mygo/ui/video.go:641-709`).
- Frames are copied into reused RGBA buffers so a decoder may draw the next
  frame into the same image (`third_party/mygo/ui/video.go:42-51`, `third_party/mygo/ui/video.go:716-723`);
  returned buffers are recycled through a free channel (`third_party/mygo/ui/video.go:592-620`).
- `VideoPlayer.advance` runs while the view builds the window frame, on the
  main thread. It advances the playhead by elapsed visible time and consumes
  frames until the current one is due; if several came due it shows only the
  last, so a late decoder catches up instead of lagging
  (`third_party/mygo/ui/video.go:421-480`). MyGo documents this at
  `third_party/mygo/docs/ui/video.md:101-109`.
- `c.After` schedules the next window frame at the video frame boundary
  (`third_party/mygo/ui/video.go:477-485`).
- The texture is uploaded by `Bitmap.Update`, which **must be called on the
  main thread** and reuses the bitmap's GPU texture
  (`third_party/mygo/ui/bitmap.go:198-229`). A same-size update calls `Changed()`
  (`third_party/mygo/ui/bitmap.go:222-228`), which bumps the scene image version that renderers
  watch (`third_party/mygo/internal/scene/scene.go:452-454`). `scene.Image.Resize` keeps the
  texture-cache identity across size changes so an animated clip does not
  create a new cached texture per frame
  (`third_party/mygo/internal/scene/scene.go:563-565,570`).
- Pause/Play/Seek/SetRate are implemented for decoder videos
  (`third_party/mygo/ui/video.go:190-213`, `third_party/mygo/ui/video.go:294-338`, `third_party/mygo/ui/video.go:516-588`); a
  `VideoSeeker` can seek without decoding every prior frame
  (`third_party/mygo/ui/video.go:33-40`).
- Out-of-sight and reduced-motion policy is already background-friendly:
  a decoder video does not move while the view is not built or the window is
  occluded; under `Preferences.ReduceMotion` it shows its first frame
  (`third_party/mygo/ui/video.go:439-452`, `third_party/mygo/docs/ui/video.md:116-124`).
- For a system-engine video, `SetMuted(true)` turns it into "a picture only,
  as a background is": paused while out of sight or under reduced motion
  (`third_party/mygo/ui/video.go:343-356`, `third_party/mygo/ui/engine_video.go:159-163`).
  A pure-Go decoder video has no sound and already pauses when occluded or
  under reduced motion regardless of `SetMuted`
  (`third_party/mygo/docs/ui/video.md:123-124`).
- Loop is gapless and controlled by `SetLoop`, not by the container's loop
  metadata (`third_party/mygo/ui/video.go:171-188`, `third_party/mygo/ui/video.go:685-689`).

### 3.2 System video (`third_party/mygo/ui/engine_video.go`)

- The system framework decodes and keeps the clock; each window frame asks for
  the picture due, so a 24 fps video on a 120 Hz display draws 24 frames a
  second (`third_party/mygo/docs/ui/video.md:111-114`,
  `third_party/mygo/docs/architecture.md:3646-3655`).
- Frames stay where the decoder left them on the GPU; Metal/D3D/GL wrap or
  upload them (`third_party/mygo/docs/ui/video.md:177-183`).
- Muted system video is held when occluded or under reduced motion
  (`third_party/mygo/ui/engine_video.go:159-163`, `third_party/mygo/ui/engine_video.go:231-244`); a video with
  sound keeps playing out of sight, as a browser tab does
  (`third_party/mygo/docs/ui/video.md:116-124`). A wallpaper must therefore be muted.
- Pause/Play/Seek/Rate/Volume map to the engine
  (`third_party/mygo/ui/engine_video.go:62-115`, `third_party/mygo/plugins/videoplayer/videoplayer.go:127-147`).

## 4. Resource limits and failure modes

- GIF: entire animation in memory at once, one byte per pixel per frame plus
  the RGBA canvas (`third_party/mygo/ui/gif.go:24-30`, `third_party/mygo/docs/ui/video.md:128-133`). A 4K,
  300-frame GIF is ≈2.49 GB of frame storage (3840×2160×300) before the canvas.
  Natcatty must cap this itself; MyGo does not.
- APNG: compressed frames plus one RGBA canvas, plus a saved full canvas while
  a frame uses `DisposalPrevious` (`third_party/mygo/ui/apng.go:16-19,20-27,199-201`),
  but each frame costs a PNG decode on the playback goroutine at its due time
  (`third_party/mygo/ui/apng.go:186-208`). Large APNGs trade memory for per-frame CPU.
- A decoder player keeps a bounded RGBA pool: the first frame, a 2-frame send
  channel, a 4-slot recycle channel, and the frame being decoded — roughly
  7-8 RGBA buffers (`third_party/mygo/ui/video.go:54,130-139,163,495`). At 4K
  (4 bytes/pixel) that is roughly 33 MB per buffer and 230-260 MB total
  (estimate from those counts, not measured).
- APNG has a dimension-overflow guard (`third_party/mygo/ui/apng.go:93`) and frame-bounds check
  (`third_party/mygo/ui/apng.go:110-112`); GIF has neither.
- System video memory is the platform decoder's concern, but dimensions and
  codec availability differ per machine; `ErrUnsupported` means no framework,
  and `VideoPlayer.Err()` reports a decode/stream failure after the first frame
  (`third_party/mygo/ui/video/video.go:33-38`, `third_party/mygo/docs/ui/video.md:94-99,184-192`).
- Texture uploads require the main thread (`third_party/mygo/ui/bitmap.go:203-205`); decoding is
  off-thread (`third_party/mygo/ui/video.go:491-498,641-709`). This is exactly the split a
  wallpaper needs.
- cgo:
  - GIF/APNG are pure Go (`third_party/mygo/ui/gif.go:3-9`, `third_party/mygo/ui/apng.go:3-14`).
  - `ui/video` reaches the desktop frameworks without cgo (purego / syscall /
    syscall/js) per `third_party/mygo/docs/architecture.md:3651-3653`; iOS builds already enable
    cgo and link AVFoundation (`third_party/mygo/cmd/mygo/ios.go:98,128`).
  - Natcatty's progressive WebP/JPEG decoders are cgo (`#cgo pkg-config:
    libwebp`, `ui/terminal/lensview/webp_tolerant.go:1-20`) with a pure-Go
    fallback for non-cgo builds (`ui/terminal/lensview/native_nocgo.go:1-8`).
    They are still-image streaming decoders and unnecessary for the
    recommended animated formats.
  - Those cgo files are also selected on phones: `GOOS=ios` matches `darwin`
    and `GOOS=android` matches `linux` (`go/build/build.go:1965-1994`).
    `go list` confirms the cgo files are selected for both, but the iOS and
    Android nix shells declare neither libjpeg nor libwebp, so phone linking
    of these native decoders is **unverified**
    (`flake.nix:178-218` versus the default shell at `flake.nix:150-172`).
    GIF/APNG do not depend on them.
  - Natcatty's release desktop build is `CGO_ENABLED=0`
    (`.github/workflows/release.yml:38`), so the shipped app uses the pure-Go
    `native_nocgo.go` path, not the native JPEG/WebP decoders.
- There is no software video codec or demuxer in either dependency graph:
  MyGo's `third_party/mygo/go.mod:5-13` has audio decoders (MP3, Vorbis, FLAC,
  AAC) but no video codec, and Natcatty has no video library. All video
  decoding is the platform's.
- Existing Natcatty caps are useful precedents, not guarantees for wallpaper:
  - 32 MiB per image read by the file lens:
    `application/lens/lens/builtin/viewfile.go:83-84`.
  - 32 MiB per terminal graphics image:
    `application/lens/graphics/graphics.go:37`.
  - Sixel maximum 4096×4096: `application/lens/graphics/sixel.go:36`.
  - VT image limit 320 MiB and 10000 px per side:
    `ui/terminal/terminal.go:657`, `ui/terminal/internal/vt/images.go:215-225`.
  - Lensview bitmap cache capped at 64 entries:
    `ui/terminal/lensview/lensview.go:3521-3523`.
- Mobile constraints: Android's native player runs through `MediaPlayer` and
  only on the main looper (`third_party/mygo/plugins/videoplayer/android/VideoPlayerPlugin.kt:14-48`);
  it can decode only what the device's codecs and container support. iOS's
  AVPlayer handles the system's formats. Neither is a composited texture on
  Android, and neither guarantees hardware decode for arbitrary codecs.

## 5. Existing Natcatty media plumbing worth reusing

| Plumbing | What it does | Animation? | Source |
| --- | --- | --- | --- |
| `ui/terminal/lensview` progressive decode | PNG/BMP stream row by row; JPEG/WebP decode incrementally (native libjpeg/libwebp) | No; still images only | `ui/terminal/lensview/png_partial.go:1-15`, `ui/terminal/lensview/webp_tolerant.go:1-20`, `ui/terminal/lensview/native_nocgo.go:1-8` |
| `ui.DecodeBitmap` | PNG/JPEG/GIF-first-frame/WebP/BMP → `*ui.Bitmap` | GIF first frame only | `third_party/mygo/ui/bitmap.go:124-134`, `ui/terminal/lensview/lensview.go:3509` |
| `application/lens/graphics` | Kitty APC and iTerm2 OSC 1337 → PNG bytes for `ui.DecodeBitmap` | No; animation actions are discarded | `application/lens/graphics/graphics.go:1-3,18,189-193` |
| Sixel decoder | Sixel DCS → PNG, 4096×4096 cap | No | `application/lens/graphics/sixel.go:15-40` |
| libghostty VT image callback | Ghostty Kitty graphics PNG → RGBA via `sysDecodePNG`, still placements only | No | `ui/terminal/internal/vt/images.go:11-12,42-45,204-265` |
| `application/lens/vt` tap | Block/command stream parser; defers pictures to the graphics parser | No | `application/lens/vt/tap.go:332,543-568` |

None of this provides animation. It is useful only for: (a) a static poster
frame, (b) existing size-limit and decode-robustness patterns, and (c) the
terminal's own image surfaces, which are separate from a window wallpaper. The
animated/video wallpaper should reuse `ui.NewGIFDecoder`,
`ui.NewAPNGDecoder`, `ui.NewVideoPlayer`, and `ui.Video` directly rather than
extend lensview.

## 6. Host patch, dependency, and ADR-0022 cost

| Need | New Go dependency? | New MyGo host patch? | Approval |
| --- | --- | --- | --- |
| Animated GIF | No (`image/gif`) | No | — |
| APNG | No (`image/png`) | No | — |
| macOS/Windows/Linux video (H.264/AAC MP4/MOV) | No; `ui/video` is in MyGo v0.10.0 and purego is already a MyGo dependency (`third_party/mygo/go.mod:6`) | No | — |
| iOS video | No | No (AVFoundation linked; needs device verification) | Product verification |
| Android composited video (texture behind UI) | No | **Yes**: a new `ui/video` MediaCodec → SurfaceTexture/GL backend; today Android falls to `other.go` | ADR-0022: new patch needs maintainer approval (`docs/adr/0022-vendored-mygo-with-host-patch.md:36-40`) |
| Android video as a native view | No | No (`plugins/videoplayer` exists) | Product design (compositing/z-order) |
| Animated WebP | **Yes** (cgo `WebPAnimDecoder`, or a pure-Go decoder) | No | New dependency + product decision |
| AVIF | **Yes** (e.g. libavif or a Go AVIF decoder) | No | New dependency + product decision |
| Linux packaged builds | No Go module | No | Packaging must add GStreamer base + H.264 decoder at runtime (`third_party/mygo/docs/ui/video.md:187-192`) |

Notes:

- Natcatty replaces MyGo with the submodule (`go.mod:116`), so importing
  `ui/video` adds no module to `go.mod`; purego v0.11.1 is already resolved
  (`third_party/mygo/go.mod:6`, root `go.sum:79-80`).
- ADR-0022 says a *new* MyGo patch is a product decision and requires asking
  the maintainer (`docs/adr/0022-vendored-mygo-with-host-patch.md:36-40`).
  Nothing in the desktop/iOS/GIF/APNG routes requires one.
- Android texture video is the only path that would need that approval. The
  native-view route avoids it but is not a wallpaper-compatible composited
  layer.

## 7. Smallest viable format set

### Desktop

- **Animated:** GIF and APNG only, via `ui.NewGIFDecoder` and
  `ui.NewAPNGDecoder`. Pure Go, no dependency, disposal/blending/loop/pause
  already correct (`third_party/mygo/ui/gif.go:29`, `third_party/mygo/ui/apng.go:51`).
- **Video:** H.264/AAC in MP4 (accept MOV as well) via `ui/video`. This is the
  one combination MyGo says plays on all desktop systems
  (`third_party/mygo/docs/ui/video.md:189-192`). Treat HEVC/VP9/AV1 as opportunistic: try
  `video.Open`, fall back to a poster frame on `ErrUnsupported`/`Err`
  (`third_party/mygo/docs/ui/video.md:184-192`).
- **Static fallback:** PNG/JPEG/GIF-first-frame/WebP via `ui.DecodeBitmap` for
  the poster, reduced-motion, and unsupported cases (`third_party/mygo/ui/bitmap.go:124-134`).
- Linux packaging must ship GStreamer base plugins and an H.264 decoder, or
  video is unavailable there.

### Phone

- **Animated:** GIF and APNG only. Pure Go and identical on iOS and Android, so
  no platform split and no codec risk. This is the smallest viable phone set.
- **Video (if the product requires it):** H.264/AAC in MP4 only.
  - iOS: AVFoundation, either through `ui/video` (after device verification) or
    the documented `plugins/videoplayer` view.
  - Android: `plugins/videoplayer` (MediaPlayer) only; there is no texture
    backend. If the wallpaper must be composited behind opaque terminal
    content, Android needs the MyGo host patch and ADR-0022 approval.
  - For `ui/video` on iOS, mute it: a muted system video pauses when occluded
    and under reduced motion (`third_party/mygo/ui/engine_video.go:159-163`).
    The native `plugins/videoplayer` views do not observe window visibility,
    so the app must call `Pause` itself when the wallpaper is hidden.
- Do not plan on animated WebP or AVIF on phones.

## 8. Product decisions needed

1. **Android compositing route.** Accept a native view under content
   (`plugins/videoplayer`, no patch) or require a texture and approve a new
   MyGo Android video backend (host patch, ADR-0022). The native view cannot
   show through an opaque terminal background (`third_party/mygo/docs/mobile/plugins.md:156-159`).
2. **Whether phones get video at all.** GIF/APNG is enough for many
   wallpapers and avoids battery, thermal, codec, and z-order costs. If video
   is included, is H.264/AAC MP4 alone acceptable?
3. **Animated WebP / AVIF.** Skip, or add a dependency (and possibly cgo on
   mobile). Neither works today.
4. **iOS `ui/video` verification.** Device-test AVFoundation playback through
   `ui.Video` (Metal/IOSurface path) or standardize on
   `plugins/videoplayer` for phones.
5. **Caps.** Set explicit maximum file bytes, dimensions, frame count, and
   decoded-pixel budget. GIF expands every frame; APNG costs a PNG decode per
   frame. Decide reject vs downscale on oversize.
6. **Linux packaging.** Add GStreamer base + H.264 decoder dependencies, or
   ship desktop video as unsupported on Linux.
7. **Audio policy.** Wallpapers must be muted; a video with sound keeps playing
   out of sight and under reduced motion (`third_party/mygo/docs/ui/video.md:116-124`).
8. **Reduced motion / occlusion.** Confirm the existing first-frame-on-reduced-
   motion and pause-when-occluded behavior is the desired wallpaper policy
   (`third_party/mygo/ui/video.go:439-452`, `third_party/mygo/ui/engine_video.go:159-163`).
9. **Storage and distribution.** Decide whether wallpaper files are device-local
   or synced, and whether bundled sample videos raise H.264 licensing
   questions.

## Sources

Repo-relative (MyGo in `third_party/mygo`):

- `go.mod:21,28,97,116`; `go.sum:79-80`
- `third_party/mygo/go.mod:6,13`
- `third_party/mygo/ui/bitmap.go:7-14,124-148,198-229`
- `third_party/mygo/ui/gif.go:3-9,11-12,24-68,86-134`
- `third_party/mygo/ui/apng.go:3-19,38-51,93,110-120,146-152,186-208`
- `third_party/mygo/ui/video.go:17-54,56-69,150-213,294-356,421-498,516-620,624-634,641-731`
- `third_party/mygo/ui/engine_video.go:13-45,62-115,126-163,231-244`
- `third_party/mygo/ui/video/video.go:1-26,33-38,47-78`
- `third_party/mygo/ui/video/avf_darwin.go:1,20-25`
- `third_party/mygo/ui/video/gst_linux.go:1,21-33,129-146,242-260`
- `third_party/mygo/ui/video/mf_windows.go:1`
- `third_party/mygo/ui/video/element_js.go:1`
- `third_party/mygo/ui/video/other.go:1-5`
- `third_party/mygo/ui/gpu_darwin.go:1`
- `third_party/mygo/internal/gpu/metal/video.go:1`
- `third_party/mygo/internal/scene/scene.go:452-470,563-565,570`
- `third_party/mygo/cmd/mygo/ios.go:98,128`
- `third_party/mygo/plugins/videoplayer/videoplayer.go:1-11,62-97,127-147`
- `third_party/mygo/plugins/videoplayer/mygo-plugin.json:4-5`
- `third_party/mygo/plugins/videoplayer/ios/VideoPlayerPlugin.swift:5-6,44-56`
- `third_party/mygo/plugins/videoplayer/android/VideoPlayerPlugin.kt:14-15,30-48,61`
- `third_party/mygo/docs/ui/video.md:5-22,60-74,94-124,126-170,172-202`
- `third_party/mygo/docs/ui/image.md:19-20,75`
- `third_party/mygo/docs/mobile/plugins.md:27-29,156-159`
- `third_party/mygo/docs/architecture.md:3646-3655`
- `docs/adr/0022-vendored-mygo-with-host-patch.md:36-40`
- `flake.nix:150-172,178-218`
- `.github/workflows/release.yml:38`
- `ui/terminal/lensview/lensview.go:3473,3509,3521-3523`
- `ui/terminal/lensview/png_partial.go:1-15`
- `ui/terminal/lensview/webp_tolerant.go:1-20`
- `ui/terminal/lensview/native_nocgo.go:1-8`
- `ui/terminal/internal/vt/images.go:11-12,42-45,50-52,204-225`
- `ui/terminal/mirror_images.go:1-40`
- `ui/terminal/terminal.go:657`
- `application/lens/graphics/graphics.go:1-3,18,37,189-193`
- `application/lens/graphics/sixel.go:15-40`
- `application/lens/lens/builtin/viewfile.go:83-91`
- `application/lens/vt/tap.go:332,543-568`

External primary sources:

- Go 1.27.4 toolchain: `src/go/build/build.go:1965,1994` — files with
  `GOOS=darwin` are also matched when `GOOS=ios`.
- `golang.org/x/image@v0.48.0/webp/decode.go:48-56,57-195,164` — only
  `ALPH`/`VP8`/`VP8L`/`VP8X` chunks handled; no `ANIM`/`ANMF` case, so an
  animated WebP reaches `errInvalidFormat`. Reproduced: `img2webp -loop 0 -d
  100 red.png green.png` produced a 140-byte 2-frame file; `image.Decode` with
  `x/image/webp` v0.48.0 returned `webp: invalid format`, while a `cwebp`
  still decoded as 8×8.
- `github.com/ebitengine/purego@v0.11.1` (via
  `third_party/mygo/go.mod:6`): `is_ios.go:4-9` and `func.go:682-683` show iOS
  is supported when cgo is enabled, which `third_party/mygo/cmd/mygo/ios.go:98` already does.
- Go 1.27.4 `go list` confirmed backend selection: `ios` →
  `avf_darwin.go`, `android` → `other.go`, `linux` → `gst_linux.go`,
  `windows` → `mf_windows.go`, `js` → `element_js.go`.
- MyGo headless tests, run on `darwin/arm64`:
  `go test github.com/egoist/mygo/ui -run
  'TestGIFDecoderFrames|TestAPNGDecoderFrames|TestVideoDropsLateFrames|TestVideoPause|TestVideoSeek|TestVideoReduceMotion|TestVideoStopsWhileHidden'
  -count=1` → `ok` (0.613s).

Unverified:

- Whether `ui/video`'s AVFoundation backend plays correctly on iOS through
  MyGo's Metal renderer (code compiles and links; no iOS test found).
- Whether the iOS/Android builds link lensview's cgo libjpeg/libwebp: the
  phone shells declare neither library. This does not affect GIF/APNG.
- Whether `plugins/videoplayer` can be layered as a full-window wallpaper
  behind all content; no z-order test was run.
- Exact codec support for any particular macOS/Windows/iOS/Android version;
  only the per-system "where the system has the decoder" contract is in-tree.
- Runtime memory figures are estimates from buffer counts, not measured.
