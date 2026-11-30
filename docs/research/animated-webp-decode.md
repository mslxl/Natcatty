# Animated WebP decode path

Status: research complete; product decision required (ticket
`.scratch/terminal-wallpaper/issues/10-animated-webp-decode-path.md`)
Date: 2026-11-30
Scope: how Natcatty decodes animated WebP on desktop and phone under the resolved
playback policy (ticket 05), with source verification of libwebp 1.6.0's demux /
animation API, the MyGo v0.10.0 playback interfaces, the actual desktop and phone
build paths, the four mobile options, licensing/packaging, and the decoded-pixel
budget.

Sources read in full or at the cited lines:

- libwebp **v1.6.0**, source tree from
  <https://github.com/webmproject/libwebp/tree/v1.6.0> (read at
  `/tmp/libwebp-src-1.6.0/libwebp-1.6.0`), and the installed headers and
  libraries from nixpkgs rev `d5cc6833999746cffdfe0598f7bc801a57b887a9`
  (`flake.lock:20-35`), package `/nix/store/2bxhb2qfvbr894mvi7m96apg5kzj4yvl-libwebp-1.6.0`.
- MyGo **v0.10.0**, pinned at `ebde9399baf2734b3361856a53f4036859973d1d`
  (`flake.lock:3-18`), under `third_party/mygo/`.
- `github.com/gen2brain/webp` **v0.6.4** (module zip origin hash
  `3dcf526886104be4bfe266de93ebcd22923bcc70`, tagged 2026-07-01).
- `golang.org/x/image` **v0.48.0**, `github.com/HugoSmits86/nativewebp`
  **v1.3.0**, and `github.com/sizeofint/webpanimation`
  `v0.0.0-20210809145948-1d2b32119882`.
- Go **1.27.4** source and cgo documentation.

Measurements were made on an Apple Silicon macOS host (Darwin 27.2.0) with
Go 1.27.4; the benchmark method and results are in
[Measurements](#measurements). They are desktop numbers, not phone numbers.

---

## Summary and recommendation

- **The ticket's phone premise is wrong.** Go treats `GOOS=ios` as also matching
  the `darwin` build tag and `GOOS=android` as also matching `linux`
  (`go/src/cmd/go/internal/help/helpdoc.go:995-996,1001-1002`), and MyGo builds phones
  with `CGO_ENABLED=1` (`third_party/mygo/cmd/mygo/ios.go:98`,
  `third_party/mygo/cmd/mygo/android.go:149`). With cgo on, the cgo lensview
  files are selected on phones and `native_nocgo.go` is not
  (`ui/terminal/lensview/webp_tolerant.go:1`,
  `ui/terminal/lensview/native_nocgo.go:1`). What phones lack is not the build
  tag but target-built libwebp archives and `pkg-config` in their shells
  (`flake.nix:155-171,178-229`).
- **Desktop libwebp is the right decoder, but not through `ui.VideoPlayer`.**
  `WebPDemux` + `WebPAnimDecoder` produce a full RGBA canvas per frame with
  cumulative timestamps, a `Reset`, no automatic looping, and memory bounded by
  the canvas rather than the frame count. A Natcatty decoder can implement
  `ui.VideoDecoder` and would work with `ui.VideoPlayer`, but ticket 03 requires
  one wallpaper bitmap shared by every surface (`03-wallpaper-composition-surfaces.md:97-98,109-110`),
  while `VideoPlayer`'s bitmap is private and documented for one `Video` at a
  time (`third_party/mygo/ui/video.go:67-68`). Animated wallpapers therefore
  need a Natcatty-owned playback loop over a shared `*ui.Bitmap`. No MyGo host
  patch is required for that loop.
- **The real choice is caps versus packaging, not codec API.**
  - **Native libwebp streaming** preserves the resolved caps: memory is
    O(canvas + compressed file), independent of frame count. Measured decode
    was 4.6 ms/frame at 512x512 and 8.6-9.5 ms/frame at 1080x1080, about
    2-3.3x faster than pure Go. Cost: cgo must be enabled for desktop releases
    (today they are `CGO_ENABLED=0`: `.github/workflows/release.yml:38`,
    `flake.nix:74`), and libwebp must be built/bundled for five desktop targets
    (`release.yml:190-199`) plus five phone slices if phones get the format.
  - **Pure-Go `gen2brain/webp`** needs no packaging and cross-builds for the
    phones, but it decodes **all** frames to RGBA up front: the current caps
    become 1 GiB of raw desktop frames and 256 MiB of raw phone frames, before
    the measured 2.9-3.5x allocator/wasm growth. It cannot honor the policy's
    "256 MP approximately 256 MB" assumption (ticket 05:70), and at 2048x2048
    it decoded a frame in about 92 ms versus 28 ms natively.
- **Recommendation for the phone path: option (d), desktop-only for the first
  release.** The policy explicitly permits phones to omit animated WebP
  (`05-animated-video-playback-policy.md:50,58-60`). If phones must have it
  later, use option (a), cgo libwebp per target, reusing the existing
  libghostty static-archive pipeline; do not use the pure-Go decoder at the
  1080 px phone cap.
- **Recommended desktop path:** native libwebp streaming into a Natcatty
  shared-bitmap loop. **Fallback if enabling cgo in desktop releases is
  rejected:** `gen2brain/webp` v0.6.4 with `nodynamic`, desktop-only, plus a
  policy amendment that replaces the MP budget with an RGBA-byte budget
  (roughly 20-40 MP total, not 256 MP).

### Platform / format matrix

| Format | Desktop | Phone |
|---|---|---|
| Static PNG / JPEG / WebP | Unchanged. `x/image/webp` decodes still WebP; the cgo lensview incremental decoders are compiled only in cgo builds, and shipped desktop releases are `CGO_ENABLED=0` (`release.yml:38`, `flake.nix:74`), so release desktop uses the pure-Go fallback (`ui/terminal/lensview/native_nocgo.go:3-31`). | Unchanged; phone builds are cgo but do not currently stage libwebp. |
| Animated GIF | MyGo `ui.NewGIFDecoder`: all frames in memory, one byte per pixel (`third_party/mygo/ui/gif.go:25-33`). | Same. |
| Animated APNG | MyGo `ui.NewAPNGDecoder`: frames stay compressed, one RGBA canvas (`third_party/mygo/ui/apng.go:18-20,49-51`). | Same. |
| Animated WebP | **Recommended:** native libwebp streaming (this note, section 1-2). Fallback: `gen2brain/webp` with lowered caps. | **Deferred (option d).** If enabled later: cgo libwebp per ABI (option a); pure Go rejected on memory/throughput. |
| Video | Muted H.264/AAC MP4/MOV through MyGo `ui/video` (ticket 05:52-54). | None (ticket 05:55-57). |

Animated WebP would be the phone's only additional animated format beyond
GIF/APNG, and phones have no video wallpapers; that is the value being deferred.

---

## 1. Desktop libwebp 1.6.0: what the pinned API actually does

### 1.1 Version and available interfaces

The pinned package is libwebp 1.6.0 (`libwebp.pc` / `libwebpdemux.pc` report
`Version: 1.6.0`). It exposes:

- decoder ABI `0x0210` (`include/webp/decode.h:25`),
- demux and animation-decoder ABI `0x0107` (`include/webp/demux.h:61`),
- `libwebpdecoder`, `libwebpdemux`, `libsharpyuv` libraries and pkg-config
  files in a single nix output (verified by `ls` and the `.pc` files).

The default development shell already supplies libwebp and `pkg-config` with
cgo enabled (`flake.nix:155-171`), and `just dev` exports `CGO_ENABLED=1`
(`justfile:1-4`). The existing lensview decoder is a still-image incremental
decoder: `WebPINewRGB` / `WebPIAppend` / `WebPIDecGetRGB`
(`ui/terminal/lensview/webp_tolerant.go:12-44,82-115`). It has no animation
state and is unrelated to the animation decoder below.

Adding the animation calls to the existing package is mechanically simple in
the development shell: change the cgo directive to
`#cgo pkg-config: libwebp libwebpdemux` and include `<webp/demux.h>`; both
libraries and their pkg-config files are in the pinned nix output, which the
default shell already puts on `PKG_CONFIG_PATH` (`flake.nix:155-171`;
`ui/terminal/lensview/webp_tolerant.go:6`). The obstacle is not the API or the
dev environment; it is release packaging, because shipped desktop builds are
`CGO_ENABLED=0` (section 4.4).

The public animation surface in 1.6.0 is exactly:

| API | Purpose | Citation |
|---|---|---|
| `WebPGetFeatures` | canvas dimensions, `has_animation`, alpha | `include/webp/decode.h:415-444` |
| `WebPDemux`, `WebPDemuxPartial`, `WebPDemuxDelete` | RIFF container parse; strict vs partial | `include/webp/demux.h:91-115` |
| `WebPDemuxGetI` | canvas width/height, loop count, frame count, background colour | `include/webp/demux.h:120-141`; `demux.c:708-741` |
| `WebPDemuxGetFrame`, `WebPIterator` | per-frame rect, duration, dispose/blend, compressed fragment | `include/webp/demux.h:146-171` |
| `WebPAnimDecoderOptionsInit` / `New` | colour mode, thread option, build decoder | `include/webp/demux.h:252-295` |
| `WebPAnimDecoderGetInfo` | `WebPAnimInfo` | `include/webp/demux.h:298-314` |
| `WebPAnimDecoderGetNext` | next reconstructed canvas and cumulative timestamp | `include/webp/demux.h:316-330` |
| `WebPAnimDecoderHasMoreFrames` | frames of the current cycle only | `include/webp/demux.h:332-339` |
| `WebPAnimDecoderReset` | restart at frame 1 | `include/webp/demux.h:341-347` |
| `WebPAnimDecoderGetDemuxer` | borrow the demuxer | `include/webp/demux.h:349-358` |
| `WebPAnimDecoderDelete` | free the decoder | `include/webp/demux.h:360-363` |

The exact public signatures in the pinned headers:

```c
/* include/webp/decode.h:53-54,440-445 */
int WebPGetInfo(const uint8_t* data, size_t data_size, int* width, int* height);
VP8StatusCode WebPGetFeatures(const uint8_t* data, size_t data_size,
                              WebPBitstreamFeatures* features);

/* include/webp/demux.h:97-115,140-141,170-171 */
WebPDemuxer* WebPDemux(const WebPData* data);
WebPDemuxer* WebPDemuxPartial(const WebPData* data, WebPDemuxState* state);
void WebPDemuxDelete(WebPDemuxer* dmux);
uint32_t WebPDemuxGetI(const WebPDemuxer* dmux, WebPFormatFeature feature);
int WebPDemuxGetFrame(const WebPDemuxer* dmux, int frame_number,
                      WebPIterator* iter);

/* include/webp/demux.h:252-363 */
typedef struct WebPAnimDecoder WebPAnimDecoder;
struct WebPAnimDecoderOptions {
  WEBP_CSP_MODE color_mode;  // MODE_RGBA, MODE_BGRA, MODE_rgbA, MODE_bgrA
  int use_threads;
  uint32_t padding[7];
};
struct WebPAnimInfo {
  uint32_t canvas_width;
  uint32_t canvas_height;
  uint32_t loop_count;
  uint32_t bgcolor;
  uint32_t frame_count;
  uint32_t pad[4];
};
int WebPAnimDecoderOptionsInit(WebPAnimDecoderOptions* dec_options);
WebPAnimDecoder* WebPAnimDecoderNew(const WebPData* webp_data,
                                    const WebPAnimDecoderOptions* dec_options);
int WebPAnimDecoderGetInfo(const WebPAnimDecoder* dec, WebPAnimInfo* info);
int WebPAnimDecoderGetNext(WebPAnimDecoder* dec, uint8_t** buf, int* timestamp);
int WebPAnimDecoderHasMoreFrames(const WebPAnimDecoder* dec);
void WebPAnimDecoderReset(WebPAnimDecoder* dec);
const WebPDemuxer* WebPAnimDecoderGetDemuxer(const WebPAnimDecoder* dec);
void WebPAnimDecoderDelete(WebPAnimDecoder* dec);
```

`WebPIterator` carries `frame_num`, `num_frames`, `x_offset`, `y_offset`,
`width`, `height`, `duration` (milliseconds), `dispose_method`, `complete`,
the compressed `fragment`, `has_alpha`, and `blend_method`
(`include/webp/demux.h:146-162`).

`WebPAnimDecoderOptionsInit` and `WebPAnimDecoderNew` are `static WEBP_INLINE`
wrappers around the `*Internal` entry points (`include/webp/demux.h:264-295`),
so a cgo binding must call them from a small C helper (as the existing
lensview code already does for `WebPINewRGB`,
`ui/terminal/lensview/webp_tolerant.go:17-19`) or call the versioned
`*Internal` symbols directly. The other functions in the table are ordinary
exported symbols.

There is **no** `WebPAnimDecoderGetDecoder`, no `LOOP_FOREVER`, no
`WebPMuxAnimDelayToDuration`, and no seek/frame-index API. A search of the
v1.6.0 headers and `src/demux` finds none; the only restart primitive is
`WebPAnimDecoderReset` (`demux.h:341-347`).

### 1.2 Construction and validation

`WebPAnimDecoderNew` is strict:

1. it validates the bitstream with `WebPGetFeatures`
   (`libwebp-1.6.0 src/demux/anim_decode.c:110-115`; a truncated file returns
   `VP8_STATUS_NOT_ENOUGH_DATA`, `include/webp/decode.h:235-244`);
2. it parses with strict `WebPDemux`, not `WebPDemuxPartial`
   (`anim_decode.c:128`; `demux.c:741` rejects a partial parse when partial is
   not allowed);
3. it reads `WebPAnimInfo` from the demuxer (`anim_decode.c:130-135`);
4. it allocates **two** canvases of `canvas_width * 4 * canvas_height`
   (`anim_decode.c:137-143`) and calls `Reset` (`anim_decode.c:145`).

So import-time corruption is a hard failure with no allocated frame buffers
beyond the two canvases. There is no partial-animation playback path; the
decoder does not use `WebPDemuxPartial`. This matches the policy's
"corrupt or unsupported at import - reject" rule
(`05-animated-video-playback-policy.md:105-108`).

A still (non-animated) WebP can be passed to the same decoder and yields one
frame, but Natcatty should route it to the existing static decoder instead.

### 1.3 Frame images, timing, RGBA order, stride

- `GetNext` returns a **fully reconstructed canvas**, not a sub-rectangle:
  `canvas_width * 4 * canvas_height` bytes, tightly packed with stride
  `width * 4` (`include/webp/demux.h:316-322`;
  `anim_decode.c:369-372`). The returned buffer is valid only until the next
  `GetNext`, `Reset`, or `Delete` (`demux.h:319-321`). It must be copied (or
  handed to `Bitmap.Update` and not touched again) before the next call.
- Timestamps are **cumulative end times in milliseconds**:
  `timestamp = prev_frame_timestamp + iter.duration`
  (`anim_decode.c:351`), and libwebp's own dump utility computes a frame's
  duration as `timestamp - prev_frame_timestamp`
  (`examples/anim_util.c:263`). The first timestamp is therefore the first
  frame's duration. A player should compute deltas; do not treat the timestamp
  as a start time.
- Colour modes accepted by the animation decoder are `MODE_RGBA`, `MODE_BGRA`,
  `MODE_rgbA`, and `MODE_bgrA` (`include/webp/demux.h:256-260`;
  `anim_decode.c:80-90`). The default is `MODE_RGBA`
  (`anim_decode.c:59-63`). `MODE_RGBA` is straight alpha; `MODE_rgbA` is
  **alpha-premultiplied** (`include/webp/decode.h:150-156`), and the decoder
  selects premultiplied blending for it (`anim_decode.c:91-96`).
- Go's `image.RGBA` is alpha-premultiplied (`go/src/image/color/color.go:21-24`),
  and MyGo copies a frame with `draw.Draw(..., draw.Src)` without converting it
  (`third_party/mygo/ui/video.go:716-723`). A Natcatty decoder must therefore
  request **`MODE_rgbA`** (or premultiply explicitly). Returning `MODE_RGBA`
  bytes inside an `*image.RGBA` would produce wrong blending for partially
  transparent frames. For fully opaque wallpapers the difference is invisible,
  but the contract should be right.
- The first frame after `Reset` is treated as a key frame and its canvas is
  zero-filled (transparent); later non-key frames copy the previous disposed
  canvas and composite onto it (`anim_decode.c:353-365,171-172`). The ANIM
  background colour is
  parsed into `WebPAnimInfo.bgcolor` (`anim_decode.c:133`) but the animation
  decoder does not paint it. Transparent areas therefore reveal whatever
  Natcatty draws underneath - the per-surface base colour required by ticket 03
  (`03-wallpaper-composition-surfaces.md:37-41`), which is the desired
  composition.

### 1.4 Loop, pause, seek

- **Loop:** the container's loop count is parsed (`anim_decode.c:133`; `0`
  means infinite per `include/webp/mux.h:297`), but
  `WebPAnimDecoderHasMoreFrames` ignores it and returns frames of one cycle
  only (`anim_decode.c:453-456`). The policy always loops infinitely and
  ignores the container count (`05-animated-video-playback-policy.md:100-101`),
  so call `Reset` at EOF and continue; no loop-count handling is needed.
- **Pause:** there is no pause API. Stop calling `GetNext`; the decoder keeps
  its canvases and resumes on the next call. This is exactly MyGo's decoder
  pause model (a paused player simply does not pull frames:
  `third_party/mygo/ui/video.go:439-444,192-213`).
- **Seek:** there is no seek API. `Reset` goes to frame 1 only
  (`anim_decode.c:458-466`). Seeking to time `t` means `Reset` plus repeated
  `GetNext` until the cumulative timestamp reaches `t` - O(frames). The demuxer
  can iterate compressed frames in any order (`demux.h:164-171`), but the
  animation decoder's blend/dispose canvases are private, so starting at an
  arbitrary ANMF would require reimplementing WebP's compositing
  (`anim_decode.c:388-440`). For a wallpaper with no seek UI, Reset+skip is
  sufficient. If the implementation advertises `ui.VideoSeeker`
  (`third_party/mygo/ui/video.go:34-40`), this is its cost; MyGo's
  `VideoPlayer.Seek` otherwise decodes from the start anyway
  (`ui/video.go:297-311`).

### 1.5 Memory and lifetime

- The demuxer **references the caller's input bytes**: `dmux->mem = *mem`
  (`demux.c:670`), and each iterator's `fragment` points into that buffer
  (`demux.c:831,857`; `include/webp/demux.h:146-171`). The animation decoder
  documentation requires the bitstream to remain unchanged for the decoder's
  lifetime (`demux.h:278-282`). Compressed frames are therefore not copied.
- Because C keeps a pointer into Go memory, the input must either be copied into
  C memory (e.g. `C.CBytes`, as the existing lensview code does per chunk,
  `webp_tolerant.go:88-90`) or pinned with `runtime.Pinner`. Go's cgo rules
  allow C to retain a Go pointer only while the memory is pinned
  (`go/src/cmd/cgo/doc.go:382-395`). The simple, bounded choice is a C copy of
  the file (at most 32 MiB desktop / 16 MiB phone); pinning avoids the copy but
  adds lifetime bookkeeping.
- The decoder allocates two canvases once (`anim_decode.c:137-143`) and reuses
  them; `GetNext` writes into external memory configured at
  `anim_decode.c:369-384`. There is no per-frame C allocation.
- The Go side needs stable copies because the returned canvas is overwritten by
  the next `GetNext`. A Natcatty loop needs one buffer being uploaded plus one
  being decoded (or MyGo's free-list of about five buffers: `first`, `cur`,
  `shows`, up to `videoAhead = 2` in flight, and a free buffer;
  `third_party/mygo/ui/video.go:54,612-634,698-705,716-723`).
- Therefore memory is **O(canvas + compressed file)**, not O(total frame
  pixels). At 2048x2048: two C canvases = 33.6 MiB, two Go buffers = 33.6 MiB,
  input at most 32 MiB, plus transient - roughly 100-130 MiB, inside the
  policy's roughly 256 MB envelope (`05-animated-video-playback-policy.md:70`).
  At 1080x1080: about 35-50 MiB. Frame count is bounded only by file size and
  CPU, not by memory.
- `WebPAnimDecoderOptions.use_threads` can parallelise frame decode
  (`demux.h:256-260`; `anim_decode.c:88-90`); the default is off
  (`anim_decode.c:59-63`). The prototype should measure it at 2048 px before
  enabling it, since it spends more CPU cores.

### 1.6 Corruption, truncation, and format limits

- Truncated or malformed files fail `New` (strict features check and strict
  demux; `anim_decode.c:110-130`, `demux.c:741`). A late parse/decode error in
  `GetNext` returns false (`anim_decode.c:341-346,448-450`); the player should
  show the poster frame or disable the wallpaper (policy:
  `05-animated-video-playback-policy.md:107-110`).
- The format's own limits are far larger than the policy's caps: maximum canvas
  side 2^24, maximum canvas area 2^32, maximum loop count 2^16, maximum
  duration 2^24 (`libwebp-1.6.0 src/webp/format_constants.h:82-85`). Natcatty's
  policy caps must be enforced by Natcatty; libwebp will happily allocate a
  canvas up to those format limits.
- The animation decoder has no frame-count limit beyond the file's ANMF chunks
  and the demuxer's parse checks (`demux.c:301-345,600-642`).
- Animated and still WebP are distinguished by `WebPBitstreamFeatures.has_animation`
  (`include/webp/decode.h:415-424`) or the VP8X animation bit. Natcatty needs
  this to route a file to the static decoder, the animation decoder, or the
  "unsupported on this platform" import error.

---

## 2. Desktop integration: decoder vs player

### 2.1 A Natcatty decoder can drive `ui.VideoPlayer` - but should not

The MyGo interface is small:

```go
// third_party/mygo/ui/video.go:23-29
type VideoDecoder interface {
    Next() (VideoFrame, error)
    Rewind() error
}
```

with `VideoFrame{Image image.Image; Duration time.Duration}`
(`ui/video.go:43-51`) and an optional `VideoSeeker` (`ui/video.go:34-40`). A
libwebp animation decoder fits directly: `Next` returns a copied
`*image.RGBA` canvas and the timestamp delta as `Duration`; `Rewind` calls
`WebPAnimDecoderReset`.

If used with `ui.NewVideoPlayer` (`ui/video.go:154-169`), MyGo supplies:

- decode-ahead of two frames on a goroutine (`ui/video.go:54,641-709`),
- per-frame copy into `*image.RGBA` (`ui/video.go:698-705,716-723`),
- looping by `Rewind` + `Next` on EOF (`ui/video.go:684-690`),
- pause by not pulling (`ui/video.go:192-213,439-444`),
- `Seek` via `VideoSeeker` or decode-from-start (`ui/video.go:297-311`),
- zero/negative duration clamped to 100 ms (`ui/video.go:725-731`),
- Reduce Motion shows the first frame (`ui/video.go:439-443`) and occlusion
  pauses (`ui/video.go:444`),
- a private `Bitmap` and `ui.Video` element (`ui/api_gen.go:3209-3239`).

Policy's infinite loop, no idle pause, and frame-drop requirements map onto
this player. But **ticket 03 requires one wallpaper texture shared by every
surface** (`03-wallpaper-composition-surfaces.md:97-98`) and cached bitmap
access for motion masks (`:109-110`). `VideoPlayer` exposes no bitmap, and its
documentation says "show it in one Video at a time"
(`third_party/mygo/ui/video.go:67-68`). A `Video` element paints the player's
private bitmap inside one element, so one player cannot paint the window frame,
sidebar, tab strip, pane body, lens, raw output, and VNC letterbox bands that
ticket 03 lists (`03-wallpaper-composition-surfaces.md:66-86`).

A MyGo host patch could expose the player's bitmap or allow one player in many
`Video`s. That is a vendored MyGo patch and needs maintainer approval before
writing (`docs/adr/0022-vendored-mygo-with-host-patch.md:15-40`, especially
`:39-40`); it is not recommended.

### 2.2 Recommended seam: one shared bitmap, one playback loop

Natcatty should own the animated-wallpaper playback loop and use MyGo only for
the bitmap, scheduling, visibility, and drawing:

1. **One `*ui.Bitmap` per window**, created once. `Image` draws it; it is a
   standalone image source, not an element tied to one view
   (`third_party/mygo/ui/bitmap.go:20-24`;
   `third_party/mygo/ui/api_gen.go:1663-1666`). Every surface's wallpaper helper
   paints that same bitmap, satisfying ticket 03's shared-texture rule.
2. **Decode off the UI thread.** `ui.NewGIFDecoder` and `ui.NewAPNGDecoder`
   return `ui.VideoDecoder` (`third_party/mygo/ui/gif.go:29-33`;
   `ui/apng.go:51-60`), so the same loop can drive GIF, APNG, and the new WebP
   decoder. The loop decodes ahead, converts each frame into a stable
   premultiplied `*image.RGBA`, and drops frames that are already late.
3. **Deliver on the main thread** with `mygo.Window.Update`
   (`third_party/mygo/content.go:160-194`, asynchronous) or
   `mygo.RunOnMain` (`third_party/mygo/loop.go:82-88`, waits). Both are
   exported; no patch.
4. **Upload without copying.** `Bitmap.Update` must run on the main thread and
   takes an `*image.RGBA` whose rows are `4*width` bytes from the origin as-is,
   without a copy; the pixels must not change until the next `Update`
   (`third_party/mygo/ui/bitmap.go:200-222`, comment at `:43`). Double-buffer
   accordingly. This is the same path MyGo's player uses (`ui/video.go:698-705`).
5. **Pace with `Context.After`** (`third_party/mygo/ui/context.go:549-551`;
   `ui/api_gen.go:288-296`) or a paced main-thread timer; never block the UI
   thread on decode.
6. **Pause conditions** use exported state where possible:
   `Context.WindowHidden` covers minimized, hidden, other desktop, and covered
   windows (`third_party/mygo/ui/visibility.go:3-16`),
   `Context.WindowActive` covers focus (`ui/context.go:484-496`),
   `Preferences.ReduceMotion` covers Reduce Motion (`ui/preferences.go:1-20`),
   and Natcatty adds app-level low-power/battery-saver. Show the poster frame
   on Reduce Motion, resume when all clear, and keep no idle pause
   (`05-animated-video-playback-policy.md:80-89`).
7. **Loop** by calling the decoder's `Rewind` (WebP: `Reset`) and ignoring the
   container loop count (`05-animated-video-playback-policy.md:100-101`).
8. **Composition** stays at draw time: SCALE/PLAIN only, TILE rejected for
   animated media, opacity/anchor/flip applied to the cached bitmap, no
   per-frame re-decode or CPU rescale
   (`05-animated-video-playback-policy.md:93-96`). The decoder always produces
   the native canvas; scaling is the wallpaper helper's job.
9. **Multi-window**: one loop and bitmap per window, independent phase and
   pause, matching the policy (`05-animated-video-playback-policy.md:97-98`).
   Compressed bytes may be shared, but each window needs its own decoder state
   (native canvases, or an independent frame index into an all-frames decode).

This seam also works for GIF and APNG, giving the implementation spec one
animated-wallpaper state machine instead of three. Video (`ui/video`) cannot
supply a bitmap, so the policy's shared-texture rule and its desktop video
format remain a separate composition problem; this decoder decision does not
solve video z-order/composition.

### 2.3 Side effect of enabling cgo on desktop

Shipping the native decoder means turning cgo on for desktop release builds.
That also selects the existing cgo lensview files
(`ui/terminal/lensview/webp_tolerant.go:1`, `jpeg_tolerant.go:1`) in shipped
builds instead of the pure-Go stubs
(`ui/terminal/lensview/native_nocgo.go:1-31`). Desktop release binaries would
then require libjpeg and libwebp at build and run time (statically linked or
bundled), and their static-image progressive decode path changes. This is part
of the packaging decision below, not a WebP-only change.

---

## 3. Phone path

### 3.1 The build-tag premise is wrong

Ticket 10 says "the cgo decoder is build-tagged `darwin || linux || windows`,
so iOS and Android use `native_nocgo.go`"
(`10-animated-webp-decode-path.md:21-23`). That is not how Go evaluates
constraints:

- `GOOS=android` matches build tags and files as for `linux` in addition to
  android (`go/src/cmd/go/internal/help/helpdoc.go:995-996`).
- `GOOS=ios` matches build tags and files as for `darwin` in addition to ios
  (`helpdoc.go:1001-1002`).
- `cgo` is set when cgo is enabled.

The files are:

- `webp_tolerant.go`: `//go:build cgo && (darwin || linux || windows)`
  (`ui/terminal/lensview/webp_tolerant.go:1`);
- `jpeg_tolerant.go`: the same constraint;
- `native_nocgo.go`: `//go:build !cgo || !(darwin || linux || windows)`
  (`ui/terminal/lensview/native_nocgo.go:1`).

MyGo forces cgo on for phones:

- iOS builds a c-archive with `GOOS=ios`, `GOARCH=arm64`,
  `CGO_ENABLED=1` and the Xcode clang
  (`third_party/mygo/cmd/mygo/ios.go:98`);
- Android builds a c-shared library per ABI with `CGO_ENABLED=1` and the NDK
  clang (`third_party/mygo/cmd/mygo/android.go:149`);
- Natcatty's own phone compile gate uses the same settings
  (`scripts/mobile/check-compile.sh:94,231`).

Verified with `go list` in this research: for `GOOS=ios` and `GOOS=android`
with `CGO_ENABLED=1`, `webp_tolerant.go` is in `CgoFiles` and
`native_nocgo.go` is in `IgnoredGoFiles`; see
[Measurements](#measurements).

So phones already compile the cgo WebP/JPEG files. What they do not have is a
target libwebp and a `pkg-config` that can describe it.

### 3.2 What phone builds actually need

- The iOS and Android dev shells do **not** declare libwebp or pkg-config:
  iOS lists only Go and `just` (`flake.nix:178-196`); Android lists Go, `just`,
  JDK 17, and the Android SDK (`flake.nix:200-229`). Only the default shell
  declares `pkgs.libwebp` and `pkgs.pkg-config` (`flake.nix:155-171`).
- `webp_tolerant.go` uses `#cgo pkg-config: libwebp`
  (`ui/terminal/lensview/webp_tolerant.go:6`). In this research,
  `GOOS=android GOARCH=arm64 CGO_ENABLED=1 CC=<NDK aarch64-linux-android26-clang>
  go build ./ui/terminal/lensview` failed with
  `exec: "pkg-config": executable file not found in $PATH`. Even with
  pkg-config installed, the host headers/libraries are the wrong target; a
  phone build needs an Android/iOS-built libwebp.
- This is not a new dependency for animated WebP: the existing lensview cgo
  files already need it in any cgo phone build. Neither phone release job
  installs libwebp explicitly (`release.yml:451-657,658-727`); this research
  verified the package selection and the package compile failure above, not a
  full phone release build. A phone implementation must make the dependency
  explicit either way.
- The app already links a native static library on phones, so the pattern is
  established:
  - Android: per-ABI archives named by `#cgo LDFLAGS`
    (`ui/terminal/mobile/mobile.go:16-19`), staged and ABI-verified by
    `scripts/mobile/android-libs.sh:1-20`. The shipped ABIs are `arm64-v8a`,
    `armeabi-v7a`, and `x86_64` (`scripts/mobile/android-abis.txt:16-20`;
    MyGo's list is `cmd/mygo/android.go:40-42`).
  - iOS: a device or simulator arm64 `.syso` object staged next to
    `ui/terminal/mobile` (`scripts/mobile/ios-syso.sh:1-20`;
    `mobile.go:5-8`), so no `#cgo LDFLAGS` and MyGo's final Swift link is
    untouched.

libwebp can follow exactly this shape: build `libwebpdecoder.a`,
`libwebpdemux.a`, and `libsharpyuv.a` per target, stage them, and add `#cgo`
LDFLAGS (Android) or a staged object (iOS). The static decoder archives are
small: 337,128 B / 13,264 B / 24,232 B measured from the v1.6.0 source on macOS;
per-slice sizes will vary.

### 3.3 The four options, source-verified

| Option | What it is | Frame support / memory | Cost and risk | Verdict |
|---|---|---|---|---|
| **(a) cgo + libwebp per target** | Native `WebPDemux` + `WebPAnimDecoder` built for each phone target and linked like libghostty. | Full animation; memory O(canvas + input), not frame count (section 1.5); same decoder as desktop. | Five slices: iOS device arm64, iOS simulator arm64, Android arm64-v8a, armeabi-v7a, x86_64. Build scripts, CI artifact storage, pkg-config or explicit LDFLAGS, notices. | **Recommended if phones get animated WebP.** cgo is already on; the staging pattern exists. |
| **(b) pure-Go `gen2brain/webp` v0.6.4** | libwebp 1.6.0 compiled to WASM, transpiled to Go with wasm2go; no cgo. `DecodeAll` returns every frame. | Full animation; all frames in one wasm memory, 4 bytes/pixel. Measured 141 MB peak for 40x512x512 frames (42 MB raw) and 162 MB for 12x1080x1080 frames (56 MB raw); 20.9-25.1 ms/frame at 1080x1080 on this Mac. At the 64 MP phone cap, 256 MiB raw plus growth, roughly 0.7-0.9 GB. | No native packaging. +2.5 MB stripped binary. `purego` is already a Natcatty dependency (v0.11.1). Needs `nodynamic` on phones to avoid dlopen; caps must drop well below 64 MP. | **Fallback only, desktop-first.** Not recommended for phones at 1080 px under the policy caps. |
| **(c) vendor a decoder** | Copy libwebp C into the repo, or fork/vendor the wasm2go decoder, or write an ANMF compositor over `x/image/webp`. | Same as (a) or (b), depending. | Native targets still needed for C; a pure-Go ANMF compositor is a correctness project (blend/dispose/keyframes/alpha) with no upstream. | **Reject.** No new capability; more maintenance. |
| **(d) desktop-only** | Phones keep GIF/APNG; animated WebP is rejected at import with a clear message. | n/a. | Phones lose the additional animated format (they have no video). No build work. Policy explicitly permits it. | **Recommended for the first release.** |

Supporting source details for (b):

- The public API is `Decode`, `DecodeConfig`, and `DecodeAll`
  (`gen2brain/webp@v0.6.4 webp.go:69-128`); only `DecodeAll` returns all
  frames and delays (`webp.go:103-128`).
- Its bundled C shim uses `WebPAnimDecoder`, `MODE_rgbA`, `frame_count`, and
  duration deltas (`lib/webp.c:24-79`), so frame semantics match the native
  decoder, including premultiplied RGBA and cumulative-timestamp deltas.
- The generated wasm path allocates `count * width * height * 4` once and wraps
  each frame as an `*image.RGBA` whose `Pix` aliases that one wasm buffer
  (`webp_wasm2go.go:90-128`; `read` returns a view into module memory at
  `webp_wasm2go.go:298-304`). The whole grown wasm memory stays alive while any
  frame is alive; that explains the 2.9-3.5x peak-to-raw ratio. `LoopCount` is
  never set by decode (it is only used by the encoder, `webp.go:225`), so the
  container loop is effectively ignored, which matches policy.
- The package prefers a dynamically loaded system libwebp unless built with
  `nodynamic` (`README.md:9-13`; `webp_dynamic.go:1`;
  `purego_other.go:1`). On phones there is no system libwebp, so build with
  `-tags nodynamic` to make the transpiled path unconditional and avoid
  dlopen/App Review questions. MyGo passes build tags only through `GOFLAGS`
  (`third_party/mygo/cmd/mygo/build.go:532-549`), so the build scripts/CI set
  `GOFLAGS=-tags=nodynamic`.
- Cross-builds verified in this research: iOS arm64 c-archive, and Android
  arm64/arm/amd64 c-shared, all succeeded with the Xcode/NDK clang toolchains
  (see [Measurements](#measurements)). This proves the pure-Go option is real,
  not that its resource cost is acceptable.
- Dependency/licence: `go.mod` requires Go 1.23 and only
  `github.com/ebitengine/purego v0.10.1`; Natcatty already pins purego v0.11.1
  (`go.mod:18-28`), so module selection stays at v0.11.1; a build of
  gen2brain v0.6.4 against purego v0.11.1 was verified on darwin/arm64 and
  Android/arm64 in this research. MIT plus bundled
  libwebp BSD-3 (`LICENSE:1-10`; `lib/LICENSE.libwebp:1-10`).
- Maintenance risk: v0.6.4 is the version evaluated (origin tag 2026-07-01);
  the checked-in transpiled module advertises decoder ABI `0x0209` and demux
  ABI `0x0107` (`webp.go:23-27`) while the generation Makefile pins libwebp
  `v1.6.0` (`lib/Makefile:1`) and 1.6.0's decoder ABI is `0x0210`
  (`include/webp/decode.h:25`). The ABI check compares only the major byte
  (`libwebp-1.6.0 src/webp/types.h:75`), so it is compatible, but the bundled
  decoder is not byte-for-byte the pinned 1.6.0 build. Regenerating or
  upgrading needs its own audit.

Supporting source details for (c):

- `nativewebp` v1.3.0 is an **encoder** (VP8L lossless only) with a decoder
  wrapper that just calls `x/image/webp`; it adds no animation decoder
  (`nativewebp@v1.3.0 README.md:7-13`; `reader.go:19-37`;
  `writer.go:51-64,141`). It cannot help.
- `webpanimation` is a cgo binding that bundles libwebp C sources but exposes
  only encoder/mux APIs (`WebPAnimEncoder*`, `WebPMux*`) in `capi.go`; no Go
  decoder API. It is pinned to a 2021 commit (`@v0.0.0-20210809145948-...`,
  `.info` time 2021-08-09), `go 1.16` (`go.mod:3`), and BSD-3. Vendoring it
  would give an unmaintained encoder, not a decoder.
- `golang.org/x/image/webp` v0.48.0 still understands only `ALPH`, `VP8 `,
  `VP8L`, and `VP8X` chunks (`webp/decode.go:19-26,56-153`); it reads the VP8X
  animation bit but never handles `ANIM`/`ANMF`, so a full animated decode
  reaches EOF without a still-image chunk and returns `webp: invalid format`
  (`decode.go:45-52,152-205`). `DecodeConfig` can return the VP8X canvas size
  early (`decode.go:186-204`), but `Decode` does not.

### 3.4 Phone recommendation and cost

**Recommend option (d) for the first release: desktop-only animated WebP.**
It is explicitly allowed by the resolved policy
(`05-animated-video-playback-policy.md:50,58-60`), keeps phones on GIF/APNG
(which already animate), avoids the pure-Go phone memory/throughput risk, and
avoids five native slices before the desktop decoder has even shipped.

**If the product later requires animated WebP on phones, choose option (a).**
It is the same decoder and the same policy caps, cgo is already forced on, and
the libghostty staging pattern is a working precedent. The incremental cost is
five native slices and their build/verification scripts, plus notices.

**Do not choose option (b) for phones at 1080 px.** A 12-frame 1080x1080 file
within the 16 MiB phone file cap had a 162 MB single-decode peak and decoded at
about 21-25 ms/frame on this Mac; the 64 MP phone budget would retain roughly
256 MiB of RGBA before allocator growth. That is not a phone-safe envelope,
and phone CPUs will be slower than the measurement host.

Cost of (a), concretely: five target builds (not the two the ticket implies),
an artifact fetch/stage step like `scripts/mobile/fetch-artifacts.sh` /
`android-libs.sh` / `ios-syso.sh`, target-specific cgo flags, 16 KB-page link
verification for Android (the gate already does this for libghostty,
`check-compile.sh:190-219`), and third-party notices. The decoder libraries are
small; the build plumbing is the cost. If the pre-existing lensview cgo
dependency is fixed by staging libwebp per target rather than by reverting
those files to pure Go, the same archives serve both uses and option (a)'s
incremental cost is only the animation-decoder binding.

---

## 4. Licensing and packaging

### 4.1 Licences

- libwebp is BSD-3-Clause (`libwebp-1.6.0 COPYING:1-30`) with an additional
  patent grant (`PATENTS:1-25`). BSD-3 is compatible with Natcatty's
  GPL-3.0-or-later (`README.md:210-214`). Binary redistribution requires
  retaining the copyright notice, conditions, and disclaimer in the
  documentation/materials. Natcatty already has the right place:
  `resources/THIRD-PARTY-NOTICES.md`, which states it lists every third-party
  component that the desktop distribution includes and must be regenerated when
  the dependency set changes (`resources/THIRD-PARTY-NOTICES.md:1-16,64-70`).
  Add libwebp (and `nodynamic` gen2brain if chosen) there with the full
  notices.
- `gen2brain/webp` is MIT (`LICENSE:1-10`) and bundles libwebp under BSD-3
  (`lib/LICENSE.libwebp:1-10`); MIT is GPL-compatible. Its only module
  dependency, purego, is already listed in Natcatty's notices at v0.11.1
  (`resources/THIRD-PARTY-NOTICES.md:76`).
- No audio codec is involved in WebP, so the policy's "always muted"
  (`05-animated-video-playback-policy.md:99`) is trivially satisfied.

### 4.2 App Store

Natcatty is GPL-3.0-or-later (`README.md:210-214`) and distributes its iOS
build as an **unsigned, sideloaded IPA**, not an App Store app: the release job
explicitly builds `-unsigned` and verifies there is no signature or
provisioning profile to strip (`.github/workflows/release.yml:658-707`).
libwebp's BSD-3/patent grant adds **no** App Store obstacle; if App Store
distribution were ever attempted, the application's own GPL licensing is the
binding constraint, not libwebp. This ticket does not change that.

### 4.3 Binary size

- Native: static `libwebpdecoder.a` 337,128 B + `libwebpdemux.a` 13,264 B +
  `libsharpyuv.a` 24,232 B = about 374 KB per target (measured from the v1.6.0
  source on macOS). Shared macOS dylibs are 277.5 KB and 34.6 KB. Statically
  linking avoids shipping a DLL/dylib for Windows/macOS/Linux and is the safer
  release choice.
- Pure Go: adding `gen2brain/webp` to a trivial program increased the
  darwin/arm64 binary by **2,500,016 B stripped** and **4,802,288 B
  unstripped** (measured; see [Measurements](#measurements)). The generated
  wasm2go source is 2.69 MB.

### 4.4 Packaging work for the desktop path

The current shipped desktop binaries cannot use the native path as-is:

- The release workflow sets `CGO_ENABLED: "0"` globally
  (`.github/workflows/release.yml:38`) and builds five desktop targets on
  three native runners: darwin/arm64 + darwin/amd64, windows/amd64, and
  linux/amd64 + linux/arm64 (`release.yml:190-199,243`).
- The Nix package sets `env.CGO_ENABLED = "0"` (`flake.nix:74`) and builds only
  aarch64-darwin, aarch64-linux, and x86_64-linux (`flake.nix:17-21,46-92`).
- The dev shell is different: libwebp, libjpeg, pkg-config, and
  `CGO_ENABLED=1` (`flake.nix:155-171`; `justfile:1-4`). So the existing cgo
  lensview decoder is a development/test path, not a release path.

Shipping native libwebp therefore requires:

1. enabling cgo for each desktop release target;
2. building or bundling a target libwebp for all five targets (Windows is the
   hard one: it has no system libwebp and needs a static MSVC/mingw-compatible
   build; macOS needs both architectures; linux/arm64 needs a cross toolchain or
   an arm64 runner);
3. adding libwebp as a build input to the Nix package;
4. accepting that lensview's cgo static-image decoders become part of the
   shipped desktop binary and its dependency/testing surface.

If that cost is rejected, the pure-Go fallback avoids all of items 1-4 but
requires the cap rewrite in section 5.

### 4.5 MyGo host patch

None is required for the recommended path. The shared-bitmap loop uses only
exported MyGo APIs (`Window.Update`, `RunOnMain`, `Context.After`,
`Context.WindowHidden`, `Context.WindowActive`, `Context.Preferences`,
`Bitmap.Update`, `Image`, and the `ui.VideoDecoder` interface). A MyGo patch is
needed only if the implementation insists on exposing `VideoPlayer`'s private
bitmap or allowing one player in multiple `Video` elements. A new patch is a
product decision requiring maintainer approval
(`docs/adr/0022-vendored-mygo-with-host-patch.md:36-40`), and every build path
must apply it (`:15-26`). Avoid it.

---

## 5. Caps mapping

### 5.1 The policy's numbers and their assumed byte cost

Ticket 05 sets:

| Media | File | Side | Total decoded pixels | Stated storage |
|---|---|---|---|---|
| Desktop animation | 32 MiB | 2048 px | 256 MP across frames | about 256 MB |
| Phone animation | 16 MiB | 1080 px | 64 MP across frames | - |

(`05-animated-video-playback-policy.md:65-76`)

The approximately 256 MB figure is only true for a **one-byte-per-pixel**
decoder. It comes from the 4K/300-frame GIF measurement of about 2.49 GB
(`05-animated-video-playback-policy.md:75`), and MyGo's GIF decoder indeed keeps
`*image.Paletted` frames, "its frames' pixels a byte each"
(`third_party/mygo/ui/gif.go:25-33`). RGBA is four bytes per pixel:

- 256 MP x 4 B = 1,024 MiB, not 256 MB;
- 64 MP x 4 B = 256 MiB.

Any RGBA decoder must either charge four times the pixels or quarter the pixel
budget. This is the central caps finding.

### 5.2 Per-decoder memory model

| Decoder | What is held | Memory scaling |
|---|---|---|
| GIF (MyGo) | all frames, paletted, 1 B/px (`gif.go:25-33`) | total frame pixels x 1 B - matches the policy's assumption |
| APNG (MyGo) | compressed frame PNGs + one RGBA canvas + a saved canvas for dispose-previous (`apng.go:18-20,49-51,186-201`) | O(canvas), not total frame pixels |
| WebP native | compressed input referenced by the demuxer + two C canvases + 1-2 Go frame buffers (`demux.c:670,831-857`; `anim_decode.c:137-143,331-451`) | O(canvas + file), not total frame count |
| WebP `gen2brain` | all frames as `*image.RGBA` aliasing one wasm buffer; wasm memory grows and stays alive (`webp_wasm2go.go:90-128,298-304`) | total frame pixels x 4 B x measured 2.9-3.5 growth |

At the current caps:

- **Native:** at 2048x2048, two C canvases 33.6 MiB + two Go buffers 33.6 MiB +
  input up to 32 MiB + transient is roughly 100-130 MiB. At 1080x1080 it is
  roughly 35-50 MiB. Frame count does not change the memory bound (it changes
  CPU per loop). This fits the policy's roughly 256 MB envelope even with the
  256 MP work budget unchanged.
- **Pure Go:** 256 MP x 4 B = 1 GiB raw, times the measured 2.9-3.5 growth,
  roughly 3 GiB peak on desktop. 64 MP x 4 B = 256 MiB raw, roughly 0.7-0.9 GiB
  peak on phone. Measured examples: 40 frames of 512x512 (42 MB raw) peaked at
  141 MB; 12 frames of 1080x1080 (56 MB raw) peaked at 162 MB. These are not
  comfortable desktop values and are not phone-safe values.

To fit a 256 MB peak with the pure-Go decoder, the total WebP frame budget must
be about 16-22 MP, e.g. 2048x2048 x 4 frames or 1024x1024 x 16 frames. To fit
512 MB, about 32-44 MP. That makes the format nearly unusable at the policy's
2048 px side cap for normal short animations. This is the strongest technical
argument for native streaming.

### 5.3 What to charge and when

**Native libwebp:**

- charge compressed file size (32 MiB desktop / 16 MiB phone) - demux references
  it, no frame copies;
- charge canvas pixels, not total frame pixels, for memory: two C canvases plus
  the loop's one or two Go frame buffers, about 16-24 B/px of canvas;
- keep 256 MP / 64 MP as a **decode-work** ceiling (sum of full-canvas frame
  areas), not a memory multiplier; also cap frame count and total duration for
  CPU;
- enforce before `WebPAnimDecoderNew` allocates its two canvases: use
  `WebPGetFeatures` for animation/canvas dimensions and `WebPDemux`/`GetI` for
  frame count and canvas size, or parse the ANMF records directly. `New` itself
  is strict and allocates canvases (`anim_decode.c:110-145`), so dimensions
  must be checked first;
- pin or copy the input bytes for the decoder's lifetime (section 1.5).

**`gen2brain/webp`:**

- charge total frame pixels x 4 B x a conservative growth factor (measured
  2.9-3.5), against an explicit RGBA byte budget; the existing 256 MP / 64 MP
  numbers cannot be reused;
- enforce before `DecodeAll`, not after: `DecodeConfig` does not report frame
  count, and its config-only path returns `count = 1`
  (`gen2brain/webp@v0.6.4 lib/webp.c:27-36`; `webp.go:93-101`). Parse the
  RIFF/VP8X/ANIM/ANMF headers in Natcatty to count frames, get canvas
  dimensions, and sum frame areas; then decode only if within budget. Otherwise
  an over-limit file allocates and decodes all frames before the rejection;
- the decoded frames are retained for the wallpaper's lifetime; pausing does
  not free them. Dropping and re-decoding on resume would cause a visible
  hitch, so budget them as resident while the wallpaper is active.

**Both:**

- reject at import with an inline message and keep the previous wallpaper
  (`05-animated-video-playback-policy.md:74,105-106`); do not wait for a
  runtime decode failure;
- route non-animated WebP to the existing static decoder; reject animated WebP
  on a platform where the format is disabled (phones under option (d)) with an
  explicit "animated WebP is not supported on this platform" message rather
  than x/image's generic "invalid format";
- enforce the side cap before any canvas allocation; libwebp's own limits are
  far larger (`format_constants.h:82-85`), so it will not protect Natcatty;
- poster/disable on runtime failure and drop late frames
  (`05-animated-video-playback-policy.md:103-110`).

---

## 6. Product decision still required

The research supports a clear default, but the remaining choice is a product
one because it trades release engineering against the resolved caps:

**Decision A - desktop packaging.** Enable cgo in the desktop release builds
and build/bundle libwebp for darwin arm64/amd64, windows amd64, linux
amd64/arm64 (and add it to the Nix package), or keep `CGO_ENABLED=0` and use
the pure-Go decoder with a rewritten RGBA-byte cap.

- Choose **native** if the 2048 px / 256 MP policy is a hard requirement and a
  roughly 100-130 MiB decoder footprint at 2048 px is the target. Cost: the
  desktop cgo/packaging work in section 4.4, Windows being the hardest target.
- Choose **pure Go** if no-cgo release builds are a hard requirement. Cost:
  all-frames memory, about 20-40 MP total WebP budget instead of 256 MP,
  roughly 2-3.3x slower decode (about 92 ms/frame at 2048x2048 versus 28 ms
  native), and +2.5 MB per binary.

**Decision B - phones.** Keep animated WebP desktop-only for the first release
(option d, recommended; no work), or fund the five native slices for option (a)
if phones need animated WebP now. Pure-Go on phones is not recommended at the
1080 px/64 MP cap for the measured memory and throughput reasons.

If both defaults are accepted, the implementation is: native libwebp streaming
on desktop, shared-bitmap Natcatty loop, no MyGo patch, animated WebP rejected
on phones with an explicit message, GIF/APNG unchanged. The policy then needs
only the caps clarification in section 5.3, not a format or platform change.

---

## Measurements

All measurements are from this research on an Apple Silicon macOS host (Darwin
27.2.0) with Go 1.27.4. They are not phone measurements. The two test files
were generated with Go/PNG, `cwebp -q 75`, and `img2webp -loop 0`:

| File | Canvas | Frames | Delay | Size |
|---|---|---|---|---|
| `anim40.webp` | 512x512 | 40 | 50 ms | 4,974,340 B |
| `anim1080.webp` | 1080x1080 | 12 | 100 ms | 1,453,914 B |

The native benchmark was a C program using libwebp 1.6.0's
`WebPAnimDecoderNew` / `HasMoreFrames` / `GetNext` with default `MODE_RGBA`;
the images are opaque so premultiplication does not affect timing. The pure-Go
benchmark used `gen2brain/webp` v0.6.4 `DecodeAll` (wasm2go path, no system
libwebp). Peak memory is `/usr/bin/time -l` maximum resident set size.

| File / reps | Native total / per frame | Native peak RSS | Pure Go total / per frame | Pure Go peak RSS |
|---|---|---|---|---|
| 512x512, 40 frames, 3 reps | 0.466 s / 3.885 ms | 13,942,784 B | 1.382 s / 11.520 ms | 268,271,616 B |
| 512x512, 40 frames, 1 rep | 0.286 s / 7.150 ms | 11,862,016 B | 0.675 s / 16.863 ms | 140,918,784 B |
| 1080x1080, 12 frames, 2 reps | 0.228 s / 9.518 ms | 18,071,552 B | 0.601 s / 25.057 ms | 240,025,600 B |
| 1080x1080, 12 frames, 1 rep | 0.103 s / 8.584 ms | 18,022,400 B | 0.250 s / 20.873 ms | 162,070,528 B |

A separate 2048x2048 still image decoded at 27.531 ms/frame natively and
91.680 ms/frame pure Go (36.3 fps versus 10.9 fps); it was a still file, so it
exercises the same libwebp decode path but not animation compositing.

Binary-size measurement (darwin/arm64, Go 1.27.4): a trivial `main` was
1,195,250 B stripped; the same program calling `webp.DecodeAll` was 3,695,266 B
stripped and 5,997,538 B unstripped, a delta of 2,500,016 B / 4,802,288 B.

Cross-build verification for `gen2brain/webp` v0.6.4:

- `GOOS=ios GOARCH=arm64 CGO_ENABLED=1 CC="clang -target arm64-apple-ios17.0
  -isysroot <iPhoneOS SDK>" go build -buildmode=c-archive` - succeeded.
- `GOOS=android GOARCH=arm64 CGO_ENABLED=1 CC=<NDK aarch64-linux-android26-clang>
  go build -buildmode=c-shared` - succeeded, as did `GOARCH=arm` and
  `GOARCH=amd64`. The darwin/arm64 and Android/arm64 builds also succeeded
  with `-tags nodynamic`; the module also built against purego v0.11.1 (the
  version Natcatty selects) on both targets.

Build-tag verification: with `CGO_ENABLED=1`,
`GOOS=ios GOARCH=arm64 go list` and `GOOS=android GOARCH=arm64 go list` over
`./ui/terminal/lensview` list `webp_tolerant.go` and `jpeg_tolerant.go` in
`CgoFiles`, and `native_nocgo.go` in `IgnoredGoFiles`. The Android compile with
the NDK clang and no pkg-config on `PATH` fails with
`exec: "pkg-config": executable file not found in $PATH`, confirming that the
cgo file is selected and needs a target libwebp/pkg-config.

The measurements overstate steady-state cost for one-rep runs because they
include module/decoder initialisation; the multi-rep averages are the better
per-frame figures. The pure-Go peak RSS includes the geometrically grown wasm
linear memory, which is why 42-56 MB of raw frames can produce a 140-162 MB
peak.

---

## Sources

Tickets (paths relative to the repository root; `.scratch` is the local issue
tracker):

- `.scratch/terminal-wallpaper/issues/03-wallpaper-composition-surfaces.md`
- `.scratch/terminal-wallpaper/issues/05-animated-video-playback-policy.md`
- `.scratch/terminal-wallpaper/issues/10-animated-webp-decode-path.md`

Natcatty:

- `flake.nix`, `flake.lock`, `justfile`, `go.mod`
- `.github/workflows/release.yml`
- `scripts/mobile/check-compile.sh`, `scripts/mobile/android-abis.txt`,
  `scripts/mobile/android-libs.sh`, `scripts/mobile/ios-syso.sh`
- `ui/terminal/lensview/webp_tolerant.go`, `jpeg_tolerant.go`,
  `native_nocgo.go`
- `ui/terminal/mobile/mobile.go`
- `resources/THIRD-PARTY-NOTICES.md`
- `README.md`
- `docs/adr/0022-vendored-mygo-with-host-patch.md`

MyGo v0.10.0 (`third_party/mygo/`):

- `ui/video.go`, `ui/gif.go`, `ui/apng.go`, `ui/bitmap.go`, `ui/api_gen.go`,
  `ui/context.go`, `ui/visibility.go`, `ui/preferences.go`
- `content.go`, `loop.go`
- `cmd/mygo/ios.go`, `cmd/mygo/android.go`, `cmd/mygo/build.go`

Go 1.27.4:

- `go/src/cmd/go/internal/help/helpdoc.go` (GOOS matches for android/ios)
- `go/src/cmd/cgo/doc.go` (pointer retention/pinning)
- `go/src/image/color/color.go` (alpha-premultiplied RGBA)

libwebp v1.6.0 (upstream
<https://github.com/webmproject/libwebp/tree/v1.6.0>, installed headers from the
pinned nixpkgs package):

- `include/webp/demux.h`, `include/webp/decode.h`, `include/webp/mux.h`
- `src/demux/anim_decode.c`, `src/demux/demux.c`, `src/webp/types.h`,
  `src/webp/format_constants.h`
- `examples/anim_util.c`
- `COPYING`, `PATENTS`

Third-party Go modules:

- `github.com/gen2brain/webp@v0.6.4`: `webp.go`, `webp_wasm2go.go`,
  `webp_dynamic.go`, `purego_other.go`, `lib/webp.c`, `lib/Makefile`,
  `go.mod`, `README.md`, `LICENSE`, `lib/LICENSE.libwebp`, module `.info`.
- `golang.org/x/image@v0.48.0`: `webp/decode.go`.
- `github.com/HugoSmits86/nativewebp@v1.3.0`: `reader.go`, `writer.go`,
  `README.md`, `go.mod`, `LICENSE`.
- `github.com/sizeofint/webpanimation@v0.0.0-20210809145948-1d2b32119882`:
  `capi.go`, `webpanimation.go`, `go.mod`, `README.md`, `LICENSE`, module
  `.info`.
