package wallpaper

import (
	"bytes"
	"encoding/binary"
)

// headerBytes is how much of a file is read for format sniffing. Every header
// field the still formats need sits well inside it, and an APNG's acTL or a
// WebP's animation chunks are before the image data.
const headerBytes = 64 << 10

// stillFormat is a sniffed still image header.
type stillFormat struct {
	ext           string
	width, height int
}

// sniffStill identifies a still PNG, JPEG, or WebP header and reads its
// dimensions. Animated containers are rejected with ProblemUnsupported: this
// slice imports still media only.
func sniffStill(header []byte) (stillFormat, Problem) {
	switch {
	case bytes.HasPrefix(header, pngSignature):
		return sniffPNG(header)
	case len(header) >= 2 && header[0] == 0xFF && header[1] == 0xD8:
		return sniffJPEG(header)
	case len(header) >= 12 && string(header[0:4]) == "RIFF" && string(header[8:12]) == "WEBP":
		return sniffWebP(header)
	default:
		return stillFormat{}, ProblemUnsupported
	}
}

var pngSignature = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

// sniffPNG reads the IHDR dimensions and rejects an APNG (an acTL chunk before
// the image data), which is animated media this slice does not import.
func sniffPNG(header []byte) (stillFormat, Problem) {
	if len(header) < 8+8+8 {
		return stillFormat{}, ProblemCorrupt
	}
	var format stillFormat
	sawIHDR := false
	offset := len(pngSignature)
	for offset+8 <= len(header) {
		length := int(binary.BigEndian.Uint32(header[offset:]))
		chunk := string(header[offset+4 : offset+8])
		switch chunk {
		case "IHDR":
			if length < 8 || offset+16+8 > len(header) {
				return stillFormat{}, ProblemCorrupt
			}
			format.width = int(binary.BigEndian.Uint32(header[offset+8:]))
			format.height = int(binary.BigEndian.Uint32(header[offset+12:]))
			sawIHDR = true
		case "acTL":
			return stillFormat{}, ProblemUnsupported
		case "IDAT", "IEND":
			if !sawIHDR {
				return stillFormat{}, ProblemCorrupt
			}
			format.ext = "png"
			return format, ProblemNone
		}
		if length < 0 || offset+12+length > len(header) {
			// The chunk runs past the header region. The IHDR precedes every
			// chunk this function needs, so stop once we have it.
			break
		}
		offset += 12 + length
	}
	if !sawIHDR {
		return stillFormat{}, ProblemCorrupt
	}
	format.ext = "png"
	return format, ProblemNone
}

// sniffJPEG walks the marker segments to the frame header that carries the
// dimensions.
func sniffJPEG(header []byte) (stillFormat, Problem) {
	if len(header) < 4 {
		return stillFormat{}, ProblemCorrupt
	}
	offset := 2
	for offset+2 <= len(header) {
		if header[offset] != 0xFF {
			// A JPEG's marker segments are contiguous; a stray byte here means
			// a broken header rather than a marker we can skip.
			return stillFormat{}, ProblemCorrupt
		}
		for offset < len(header) && header[offset] == 0xFF {
			offset++
		}
		if offset >= len(header) {
			break
		}
		marker := header[offset]
		offset++
		switch marker {
		case 0xD8, 0x01, 0xD0, 0xD1, 0xD2, 0xD3, 0xD4, 0xD5, 0xD6, 0xD7:
			// Standalone markers carry no length.
			continue
		case 0xD9:
			return stillFormat{}, ProblemCorrupt
		}
		if offset+2 > len(header) {
			break
		}
		length := int(binary.BigEndian.Uint16(header[offset:]))
		if length < 2 || offset+length > len(header) {
			break
		}
		switch marker {
		case 0xC0, 0xC1, 0xC2:
			// SOF0/SOF1/SOF2: precision, height, width.
			if length < 7 {
				return stillFormat{}, ProblemCorrupt
			}
			return stillFormat{
				ext:    "jpg",
				width:  int(binary.BigEndian.Uint16(header[offset+5:])),
				height: int(binary.BigEndian.Uint16(header[offset+3:])),
			}, ProblemNone
		}
		offset += length
	}
	return stillFormat{}, ProblemCorrupt
}

// sniffWebP reads the VP8, VP8L, or VP8X image header. Animation (VP8X's
// animation flag or an ANIM chunk) is rejected as unsupported for now.
func sniffWebP(header []byte) (stillFormat, Problem) {
	var format stillFormat
	offset := 12
	for offset+8 <= len(header) {
		chunk := string(header[offset : offset+4])
		size := int(binary.LittleEndian.Uint32(header[offset+4:]))
		payload := offset + 8
		if chunk == "ANIM" {
			return stillFormat{}, ProblemUnsupported
		}
		available := len(header) - payload
		if size > available {
			// The chunk runs past the header region. The first chunk carries
			// the dimensions, so only it is worth parsing from this read.
			if offset != 12 {
				break
			}
			size = available
		}
		switch chunk {
		case "VP8X":
			if size < 10 {
				return stillFormat{}, ProblemCorrupt
			}
			if header[payload]&0x02 != 0 {
				return stillFormat{}, ProblemUnsupported // animation flag
			}
			format.width = 1 + (int(header[payload+4]) | int(header[payload+5])<<8 | int(header[payload+6])<<16)
			format.height = 1 + (int(header[payload+7]) | int(header[payload+8])<<8 | int(header[payload+9])<<16)
			format.ext = "webp"
			return format, ProblemNone
		case "VP8 ":
			if size < 10 {
				return stillFormat{}, ProblemCorrupt
			}
			// Three frame-tag bytes, the 9D 01 2A start code, then 14-bit
			// dimensions.
			if header[payload+3] != 0x9D || header[payload+4] != 0x01 || header[payload+5] != 0x2A {
				return stillFormat{}, ProblemCorrupt
			}
			format.width = int(binary.LittleEndian.Uint16(header[payload+6:]) & 0x3FFF)
			format.height = int(binary.LittleEndian.Uint16(header[payload+8:]) & 0x3FFF)
			format.ext = "webp"
			return format, ProblemNone
		case "VP8L":
			if size < 5 {
				return stillFormat{}, ProblemCorrupt
			}
			if header[payload] != 0x2F {
				return stillFormat{}, ProblemCorrupt
			}
			bits := binary.LittleEndian.Uint32(header[payload+1:])
			format.width = int(bits&0x3FFF) + 1
			format.height = int((bits>>14)&0x3FFF) + 1
			format.ext = "webp"
			return format, ProblemNone
		}
		offset = payload + size + size&1
	}
	return stillFormat{}, ProblemCorrupt
}
