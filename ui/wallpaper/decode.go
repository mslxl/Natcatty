// Package wallpaper decodes and composes the image media drawn behind
// workspace content. This file is the decoder adapter for still images and
// animated WebP; the manager, windows, and surfaces arrive in later slices.
package wallpaper

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	// Register the still formats a Wallpaper may carry.
	_ "image/jpeg"
	_ "image/png"
	"time"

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

// Animation is an animated WebP decoded into immutable frames and delays.
type Animation struct {
	// Frames are the composited canvases, one per animation frame. Each frame
	// is its own image and may be uploaded independently.
	Frames []image.Image
	// Delays holds each frame's display duration. A delay the file omits is
	// zero; the playback layer applies its own fallback.
	Delays []time.Duration
}

// DecodeAnimatedWebP decodes every frame of an animated WebP file. The
// gen2brain decoder returns full-canvas frames and per-frame millisecond
// delays. The caller charges frames × canvas against its decode budget before
// calling this.
func DecodeAnimatedWebP(data []byte) (*Animation, error) {
	decoded, err := webp.DecodeAll(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("wallpaper: decode animated WebP: %w", err)
	}
	if len(decoded.Image) == 0 {
		return nil, errors.New("wallpaper: animated WebP has no frames")
	}

	anim := &Animation{
		Frames: decoded.Image,
		Delays: make([]time.Duration, len(decoded.Image)),
	}
	for i := range anim.Frames {
		if i < len(decoded.Delay) {
			anim.Delays[i] = time.Duration(decoded.Delay[i]) * time.Millisecond
		}
	}
	return anim, nil
}

// isWebP reports the RIFF/WEBP signature that starts every WebP container.
func isWebP(data []byte) bool {
	return len(data) >= 12 &&
		string(data[0:4]) == "RIFF" &&
		string(data[8:12]) == "WEBP"
}
