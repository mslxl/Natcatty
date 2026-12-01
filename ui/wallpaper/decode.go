// Package wallpaper decodes and composes the image media drawn behind
// workspace content. This file is the decoder adapter for still images and
// animated media.
package wallpaper

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/draw"
	// Register the still formats a Wallpaper may carry.
	_ "image/jpeg"
	_ "image/png"
	"io"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/gen2brain/webp"
)

// DecodeStill decodes a still PNG, JPEG, or WebP image. PNG and JPEG use the
// standard library decoders. WebP goes through the pure-Go gen2brain/webp
// decoder, which every Natcatty build selects with the nodynamic build tag, so
// no system libwebp is loaded.
func DecodeStill(data []byte) (image.Image, error) {
	if isWebP(data) {
		img, err := webp.Decode(bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("wallpaper: decode WebP image: %w", err)
		}
		return img, nil
	}

	img, format, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("wallpaper: decode image: %w", err)
	}
	switch format {
	case "png", "jpeg":
		return img, nil
	default:
		return nil, fmt.Errorf("wallpaper: unsupported still image format %q", format)
	}
}

// Animation is an animated image decoded into immutable frames and delays.
type Animation struct {
	// Frames are the composited canvases, one per animation frame. Each frame
	// is its own image and may be uploaded independently.
	Frames []image.Image
	// Delays holds each frame's display duration. A delay the file omits is
	// zero; the playback layer applies its own fallback.
	Delays []time.Duration
}

// DecodeAnimatedGIF decodes every frame of a GIF into immutable full-canvas
// frames. The MyGo decoder composites disposal and transparency as browsers
// do; each frame is copied out of its shared canvas so the returned frames
// never change under a playing window. The caller charges frames × canvas
// against its decode budget before calling this.
func DecodeAnimatedGIF(data []byte) (*Animation, error) {
	decoder, err := ui.NewGIFDecoder(data)
	if err != nil {
		return nil, fmt.Errorf("wallpaper: decode animated GIF: %w", err)
	}
	return decodeAnimationFrames(decoder, "GIF")
}

// DecodeAnimatedAPNG decodes every frame of an APNG into immutable full-canvas
// frames. The MyGo decoder keeps each frame compressed and decodes it as it
// plays; the frames are copied out for the same reason as a GIF's. A PNG with
// no acTL decodes as an animation of one frame.
func DecodeAnimatedAPNG(data []byte) (*Animation, error) {
	decoder, err := ui.NewAPNGDecoder(data)
	if err != nil {
		return nil, fmt.Errorf("wallpaper: decode animated APNG: %w", err)
	}
	return decodeAnimationFrames(decoder, "APNG")
}

// decodeAnimationFrames decodes a MyGo frame decoder to its end, copying each
// frame and keeping its delay. The playhead applies the fallback for a zero
// delay, so the decoder here keeps the file's own value.
func decodeAnimationFrames(decoder ui.VideoDecoder, format string) (*Animation, error) {
	animation := &Animation{}
	for {
		frame, err := decoder.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("wallpaper: decode animated %s: %w", format, err)
		}
		if frame.Image == nil {
			continue
		}
		animation.Frames = append(animation.Frames, copyFrame(frame.Image))
		animation.Delays = append(animation.Delays, frame.Duration)
	}
	if len(animation.Frames) == 0 {
		return nil, fmt.Errorf("wallpaper: animated %s has no frames", format)
	}
	return animation, nil
}

// copyFrame copies a decoder's frame into a canvas of its own, so a later
// frame the decoder draws into the same picture cannot change it.
func copyFrame(source image.Image) *image.RGBA {
	bounds := source.Bounds()
	copied := image.NewRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	draw.Draw(copied, copied.Bounds(), source, bounds.Min, draw.Src)
	return copied
}

// DecodeAnimatedWebP decodes every frame of an animated WebP file. The
// gen2brain decoder returns independent full-canvas frames and per-frame
// millisecond delays, so they feed the same shared clip pipeline as GIF and
// APNG. The caller charges frames × canvas against its decode budget before
// calling this.
func DecodeAnimatedWebP(data []byte) (*Animation, error) {
	decoded, err := webp.DecodeAll(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("wallpaper: decode animated WebP: %w", err)
	}
	if len(decoded.Image) == 0 {
		return nil, errors.New("wallpaper: animated WebP has no frames")
	}

	animation := &Animation{
		Frames: decoded.Image,
		Delays: make([]time.Duration, len(decoded.Image)),
	}
	for i := range animation.Frames {
		if i < len(decoded.Delay) {
			animation.Delays[i] = time.Duration(decoded.Delay[i]) * time.Millisecond
		}
	}
	return animation, nil
}

// isWebP reports the RIFF/WEBP signature that starts every WebP container.
func isWebP(data []byte) bool {
	return len(data) >= 12 &&
		string(data[0:4]) == "RIFF" &&
		string(data[8:12]) == "WEBP"
}
