//go:build !cgo || ios || android || !(darwin || linux || windows)

package lensview

// MyGo's mobile toolchains enable cgo for the app host but do not ship the
// desktop libjpeg and libwebp libraries.

import "image"

const (
	// nativeJPEGAvailable and nativeWebPAvailable say whether the native
	// decoders are linked in. This build has neither.
	nativeJPEGAvailable = false
	nativeWebPAvailable = false
)

// decodeJPEGTolerant reports that this build cannot decode a JPEG prefix.
func decodeJPEGTolerant(data []byte) (*image.RGBA, int, bool) { return nil, 0, false }

// webpDecoder is the stand-in for a build without libwebp: it never decodes
// anything, so the block waits for the whole file.
type webpDecoder struct{ bad bool }

// newWebPDecoder makes the stand-in.
func newWebPDecoder() webpDecoder { return webpDecoder{} }

func (w *webpDecoder) close() {}

func (w *webpDecoder) decode(data []byte) (*image.RGBA, int, bool) { return nil, 0, false }
