package wallpaper

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"os"
	"time"
)

// headerBytes is how much of a file is read for format sniffing. Every header
// field the still formats and the animated formats' frame counts need sits
// well inside it: a PNG's acTL, a GIF's logical screen descriptor, and a
// WebP's animation chunks are all before the image data.
const headerBytes = 64 << 10

// mediaFormat is a sniffed media header: the container family, the canvas, and
// the frame count when the header carries one. An animated GIF's and animated
// WebP's frame counts need the whole file walked, so frames is zero and
// scanAnimatedFile counts them.
type mediaFormat struct {
	ext           string
	kind          MediaKind
	width, height int
	frames        int
}

// sniffMedia identifies a supported media header and reads its canvas. Stills
// are PNG, JPEG, and WebP; animated media is GIF, APNG, and WebP.
func sniffMedia(header []byte) (mediaFormat, Problem) {
	switch {
	case bytes.HasPrefix(header, pngSignature):
		return sniffPNG(header)
	case len(header) >= 6 && (string(header[0:6]) == "GIF87a" || string(header[0:6]) == "GIF89a"):
		return sniffGIF(header)
	case len(header) >= 2 && header[0] == 0xFF && header[1] == 0xD8:
		return sniffJPEG(header)
	case len(header) >= 12 && string(header[0:4]) == "RIFF" && string(header[8:12]) == "WEBP":
		return sniffWebP(header)
	case len(header) >= 12 && string(header[4:8]) == "ftyp":
		return sniffMP4(header)
	default:
		return mediaFormat{}, ProblemUnsupported
	}
}

var pngSignature = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

// sniffPNG reads the IHDR canvas and the acTL frame count. A PNG with an acTL
// chunk is an APNG whose frame count the header carries; one without is a
// still.
func sniffPNG(header []byte) (mediaFormat, Problem) {
	if len(header) < 8+8+8 {
		return mediaFormat{}, ProblemCorrupt
	}
	var format mediaFormat
	sawIHDR := false
	offset := len(pngSignature)
	for offset+8 <= len(header) {
		length := int(binary.BigEndian.Uint32(header[offset:]))
		chunk := string(header[offset+4 : offset+8])
		switch chunk {
		case "IHDR":
			if length < 8 || offset+16+8 > len(header) {
				return mediaFormat{}, ProblemCorrupt
			}
			format.width = int(binary.BigEndian.Uint32(header[offset+8:]))
			format.height = int(binary.BigEndian.Uint32(header[offset+12:]))
			sawIHDR = true
		case "acTL":
			if !sawIHDR || length < 8 || offset+8+8 > len(header) {
				return mediaFormat{}, ProblemCorrupt
			}
			format.kind = MediaAnimated
			format.frames = int(binary.BigEndian.Uint32(header[offset+8:]))
			if format.frames <= 0 {
				return mediaFormat{}, ProblemCorrupt
			}
		case "IDAT", "IEND":
			if !sawIHDR {
				return mediaFormat{}, ProblemCorrupt
			}
			if format.kind == MediaAnimated {
				format.ext = "apng"
			} else {
				format.ext = "png"
			}
			return format, ProblemNone
		}
		if length < 0 || offset+12+length > len(header) {
			// The chunk runs past the header region. The IHDR and any acTL
			// precede every chunk this function needs, so stop once they are
			// read.
			break
		}
		offset += 12 + length
	}
	if !sawIHDR {
		return mediaFormat{}, ProblemCorrupt
	}
	if format.kind == MediaAnimated {
		format.ext = "apng"
	} else {
		format.ext = "png"
	}
	return format, ProblemNone
}

// sniffGIF reads the logical screen descriptor's canvas. Every GIF is animated
// media (a one-frame GIF is a clip of one frame); its frame count is counted
// after the file is copied, before any decode.
func sniffGIF(header []byte) (mediaFormat, Problem) {
	if len(header) < 13 {
		return mediaFormat{}, ProblemCorrupt
	}
	width := int(binary.LittleEndian.Uint16(header[6:]))
	height := int(binary.LittleEndian.Uint16(header[8:]))
	if width <= 0 || height <= 0 {
		return mediaFormat{}, ProblemCorrupt
	}
	return mediaFormat{ext: "gif", kind: MediaAnimated, width: width, height: height}, ProblemNone
}

// sniffJPEG walks the marker segments to the frame header that carries the
// dimensions.
func sniffJPEG(header []byte) (mediaFormat, Problem) {
	if len(header) < 4 {
		return mediaFormat{}, ProblemCorrupt
	}
	offset := 2
	for offset+2 <= len(header) {
		if header[offset] != 0xFF {
			// A JPEG's marker segments are contiguous; a stray byte here means
			// a broken header rather than a marker we can skip.
			return mediaFormat{}, ProblemCorrupt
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
			return mediaFormat{}, ProblemCorrupt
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
				return mediaFormat{}, ProblemCorrupt
			}
			return mediaFormat{
				ext:    "jpg",
				width:  int(binary.BigEndian.Uint16(header[offset+5:])),
				height: int(binary.BigEndian.Uint16(header[offset+3:])),
			}, ProblemNone
		}
		offset += length
	}
	return mediaFormat{}, ProblemCorrupt
}

// sniffWebP reads the VP8, VP8L, or VP8X image header. A VP8X with the
// animation flag is animated media; its canvas is VP8X's, and its frame count
// is counted after the file is copied, before any decode. The flag is
// authoritative, so an ANIM or ANMF chunk without it is an inconsistent
// container rather than an animation the decoder would not play. A VP8X
// without the flag (an extended still) and a simple VP8/VP8L are stills.
func sniffWebP(header []byte) (mediaFormat, Problem) {
	var format mediaFormat
	offset := 12
	for offset+8 <= len(header) {
		chunk := string(header[offset : offset+4])
		size := int(binary.LittleEndian.Uint32(header[offset+4:]))
		payload := offset + 8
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
				return mediaFormat{}, ProblemCorrupt
			}
			format.width = 1 + (int(header[payload+4]) | int(header[payload+5])<<8 | int(header[payload+6])<<16)
			format.height = 1 + (int(header[payload+7]) | int(header[payload+8])<<8 | int(header[payload+9])<<16)
			format.ext = "webp"
			if header[payload]&0x02 != 0 {
				format.kind = MediaAnimated
				return format, ProblemNone
			}
		case "ANIM", "ANMF":
			// The VP8X animation flag is authoritative. An animation chunk
			// without it would make the pre-scan's frame count disagree with
			// what the decoder plays, so the container is corrupt instead.
			return mediaFormat{}, ProblemCorrupt
		case "VP8 ":
			if size < 10 {
				return mediaFormat{}, ProblemCorrupt
			}
			// An extended still's canvas is VP8X's; the VP8 header then holds
			// the frame rectangle, which may be smaller.
			if format.ext == "webp" {
				return format, ProblemNone
			}
			// Three frame-tag bytes, the 9D 01 2A start code, then 14-bit
			// dimensions.
			if header[payload+3] != 0x9D || header[payload+4] != 0x01 || header[payload+5] != 0x2A {
				return mediaFormat{}, ProblemCorrupt
			}
			format.width = int(binary.LittleEndian.Uint16(header[payload+6:]) & 0x3FFF)
			format.height = int(binary.LittleEndian.Uint16(header[payload+8:]) & 0x3FFF)
			format.ext = "webp"
			if format.width <= 0 || format.height <= 0 {
				return mediaFormat{}, ProblemCorrupt
			}
			return format, ProblemNone
		case "VP8L":
			if size < 5 {
				return mediaFormat{}, ProblemCorrupt
			}
			if format.ext == "webp" {
				return format, ProblemNone
			}
			if header[payload] != 0x2F {
				return mediaFormat{}, ProblemCorrupt
			}
			bits := binary.LittleEndian.Uint32(header[payload+1:])
			format.width = int(bits&0x3FFF) + 1
			format.height = int((bits>>14)&0x3FFF) + 1
			format.ext = "webp"
			return format, ProblemNone
		}
		offset = payload + size + size&1
	}
	if format.ext == "webp" {
		return format, ProblemNone
	}
	return mediaFormat{}, ProblemCorrupt
}

// sniffMP4 identifies an ISO base media file from its ftyp brand. A QuickTime
// brand, major or compatible, names a mov; every other brand names an mp4. The
// shape of the video track is probed after the copy.
func sniffMP4(header []byte) (mediaFormat, Problem) {
	size := int64(binary.BigEndian.Uint32(header[0:4]))
	payload := int64(8)
	if size == 1 {
		if len(header) < 16 {
			return mediaFormat{}, ProblemCorrupt
		}
		payload = 16
	}
	if len(header) < int(payload)+8 {
		return mediaFormat{}, ProblemCorrupt
	}
	if size > 1 && size < payload+8 {
		return mediaFormat{}, ProblemCorrupt
	}
	brands := []string{string(header[payload : payload+4])}
	end := int64(len(header))
	if size > 1 && payload+size < end {
		end = payload + size
	}
	for offset := payload + 8; offset+4 <= end; offset += 4 {
		brands = append(brands, string(header[offset:offset+4]))
	}
	ext := "mp4"
	for _, brand := range brands {
		if brand == "qt  " {
			ext = "mov"
			break
		}
	}
	return mediaFormat{ext: ext, kind: MediaVideo}, ProblemNone
}

// scanAnimatedFile counts the frames of a stored GIF, APNG, or animated WebP
// and sums their display times. It reads the file as a stream in bounded
// chunks and decodes nothing. maxFrames is one more than the frame budget
// allows (the scan stops as soon as a file exceeds it), so a huge animation
// fails fast.
func scanAnimatedFile(path string, format mediaFormat, maxFrames int) (int, time.Duration, Problem) {
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, 0, ProblemMissing
		}
		return 0, 0, ProblemRead
	}
	defer file.Close()
	switch format.ext {
	case "gif":
		return scanGIF(file, maxFrames)
	case "apng":
		return scanAPNG(file, maxFrames)
	case "webp":
		return scanWebP(file, maxFrames)
	default:
		return 0, 0, ProblemUnsupported
	}
}

// defaultFrameDelay is how long a frame the file gives no usable delay for
// shows, as browsers and the playback layer show it.
const defaultFrameDelay = 100 * time.Millisecond

// scanGIF walks a GIF's blocks after the logical screen descriptor, counting
// image descriptors and summing each frame's graphic-control delay. Only block
// lengths are read, never the LZW data.
func scanGIF(file *os.File, maxFrames int) (int, time.Duration, Problem) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return 0, 0, ProblemRead
	}
	reader := bufio.NewReader(file)
	head := make([]byte, 13)
	if _, err := io.ReadFull(reader, head); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return 0, 0, ProblemCorrupt
		}
		return 0, 0, ProblemRead
	}
	if string(head[0:6]) != "GIF87a" && string(head[0:6]) != "GIF89a" {
		return 0, 0, ProblemCorrupt
	}
	packed := head[10]
	if packed&0x80 != 0 {
		tableSize := 3 << ((packed & 0x07) + 1)
		if err := skipBytes(reader, int64(tableSize)); err != nil {
			return 0, 0, scanProblem(err)
		}
	}

	var (
		frames   int
		duration time.Duration
		pending  = defaultFrameDelay
		hasDelay bool
	)
	for {
		tag, err := reader.ReadByte()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return 0, 0, scanProblem(err)
		}
		switch tag {
		case 0x3B: // trailer
			if frames == 0 {
				return 0, 0, ProblemCorrupt
			}
			return frames, duration, ProblemNone
		case 0x21: // extension
			label, err := reader.ReadByte()
			if err != nil {
				return 0, 0, scanProblem(err)
			}
			first := true
			for {
				size, err := reader.ReadByte()
				if err != nil {
					return 0, 0, scanProblem(err)
				}
				if size == 0 {
					break
				}
				if label == 0xF9 && first {
					if size < 3 {
						return 0, 0, ProblemCorrupt
					}
					block := make([]byte, size)
					if _, err := io.ReadFull(reader, block); err != nil {
						return 0, 0, scanProblem(err)
					}
					centiseconds := int(binary.LittleEndian.Uint16(block[1:3]))
					if centiseconds > 1 {
						pending = time.Duration(centiseconds) * 10 * time.Millisecond
					} else {
						pending = defaultFrameDelay
					}
					hasDelay = true
					first = false
					continue
				}
				first = false
				if err := skipBytes(reader, int64(size)); err != nil {
					return 0, 0, scanProblem(err)
				}
			}
		case 0x2C: // image descriptor
			descriptor := make([]byte, 9)
			if _, err := io.ReadFull(reader, descriptor); err != nil {
				return 0, 0, scanProblem(err)
			}
			width := int(binary.LittleEndian.Uint16(descriptor[4:]))
			height := int(binary.LittleEndian.Uint16(descriptor[6:]))
			if width <= 0 || height <= 0 {
				return 0, 0, ProblemCorrupt
			}
			if descriptor[8]&0x80 != 0 {
				tableSize := 3 << ((descriptor[8] & 0x07) + 1)
				if err := skipBytes(reader, int64(tableSize)); err != nil {
					return 0, 0, scanProblem(err)
				}
			}
			// The LZW minimum code size, then the image data's sub-blocks.
			if _, err := reader.ReadByte(); err != nil {
				return 0, 0, scanProblem(err)
			}
			if err := skipSubBlocks(reader); err != nil {
				return 0, 0, scanProblem(err)
			}
			frames++
			if hasDelay {
				duration = addDuration(duration, pending)
			} else {
				duration = addDuration(duration, defaultFrameDelay)
			}
			pending, hasDelay = defaultFrameDelay, false
			if frames > maxFrames {
				return frames, duration, ProblemAnimationBudget
			}
		default:
			return 0, 0, ProblemCorrupt
		}
	}
	if frames == 0 {
		return 0, 0, ProblemCorrupt
	}
	return frames, duration, ProblemNone
}

// scanAPNG walks an APNG's chunks, counting frame controls and summing their
// delays. The acTL frame count is authoritative for the cap; frame controls
// are counted too, so a file whose header under-reports cannot slip past it.
func scanAPNG(file *os.File, maxFrames int) (int, time.Duration, Problem) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return 0, 0, ProblemRead
	}
	reader := bufio.NewReader(file)
	signature := make([]byte, len(pngSignature))
	if _, err := io.ReadFull(reader, signature); err != nil {
		return 0, 0, scanProblem(err)
	}
	if !bytes.Equal(signature, pngSignature) {
		return 0, 0, ProblemCorrupt
	}

	var (
		declared int
		frames   int
		duration time.Duration
	)
	for {
		var header [8]byte
		if _, err := io.ReadFull(reader, header[:]); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			if errors.Is(err, io.ErrUnexpectedEOF) {
				return 0, 0, ProblemCorrupt
			}
			return 0, 0, ProblemRead
		}
		length := int64(binary.BigEndian.Uint32(header[:4]))
		kind := string(header[4:8])
		if length < 0 {
			return 0, 0, ProblemCorrupt
		}
		switch kind {
		case "acTL":
			if length < 8 {
				return 0, 0, ProblemCorrupt
			}
			data := make([]byte, 8)
			if _, err := io.ReadFull(reader, data); err != nil {
				return 0, 0, scanProblem(err)
			}
			declared = int(binary.BigEndian.Uint32(data))
			if err := skipBytes(reader, length-8+4); err != nil {
				return 0, 0, scanProblem(err)
			}
			if declared > maxFrames {
				return declared, duration, ProblemAnimationBudget
			}
		case "fcTL":
			if length != 26 {
				return 0, 0, ProblemCorrupt
			}
			data := make([]byte, 26)
			if _, err := io.ReadFull(reader, data); err != nil {
				return 0, 0, scanProblem(err)
			}
			delay := apngDelay(binary.BigEndian.Uint16(data[20:]), binary.BigEndian.Uint16(data[22:]))
			duration = addDuration(duration, delay)
			frames++
			if err := skipBytes(reader, 4); err != nil { // CRC
				return 0, 0, scanProblem(err)
			}
			if frames > maxFrames {
				return frames, duration, ProblemAnimationBudget
			}
		case "IEND":
			if declared < frames {
				declared = frames
			}
			if declared <= 0 || frames <= 0 {
				return 0, 0, ProblemCorrupt
			}
			return declared, duration, ProblemNone
		default:
			if err := skipBytes(reader, length+4); err != nil {
				return 0, 0, scanProblem(err)
			}
		}
	}
	if declared < frames {
		declared = frames
	}
	if declared <= 0 || frames <= 0 {
		return 0, 0, ProblemCorrupt
	}
	return declared, duration, ProblemNone
}

// scanWebP walks an animated WebP's RIFF chunks, counting ANMF frames and
// summing their millisecond delays. Only chunk headers and each frame's
// 16-byte header are read, never the image data. The declared RIFF size bounds
// the walk, so trailing bytes (a source padded to a file-size cap, say) are
// never mistaken for chunks.
func scanWebP(file *os.File, maxFrames int) (int, time.Duration, Problem) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return 0, 0, ProblemRead
	}
	reader := bufio.NewReader(file)
	var header [12]byte
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		return 0, 0, scanProblem(err)
	}
	if string(header[0:4]) != "RIFF" || string(header[8:12]) != "WEBP" {
		return 0, 0, ProblemCorrupt
	}
	riffSize := int64(binary.LittleEndian.Uint32(header[4:]))
	if riffSize < 4 {
		return 0, 0, ProblemCorrupt
	}
	// The RIFF size counts everything after its 8-byte header, so it ends the
	// container at riffSize+8 bytes from the file start.
	end := riffSize + 8

	var (
		frames   int
		duration time.Duration
		offset   int64 = 12
	)
	for offset+8 <= end {
		var chunk [8]byte
		if _, err := io.ReadFull(reader, chunk[:]); err != nil {
			return 0, 0, scanProblem(err)
		}
		kind := string(chunk[0:4])
		size := int64(binary.LittleEndian.Uint32(chunk[4:]))
		padded := size + size&1 // chunks are padded to an even size
		offset += 8
		if offset+padded > end {
			return 0, 0, ProblemCorrupt
		}
		if kind != "ANMF" {
			if err := skipBytes(reader, padded); err != nil {
				return 0, 0, scanProblem(err)
			}
			offset += padded
			continue
		}
		if size < 16 {
			return 0, 0, ProblemCorrupt
		}
		var frame [16]byte
		if _, err := io.ReadFull(reader, frame[:]); err != nil {
			return 0, 0, scanProblem(err)
		}
		delay := int(frame[12]) | int(frame[13])<<8 | int(frame[14])<<16
		duration = addDuration(duration, webpDelay(delay))
		frames++
		if err := skipBytes(reader, padded-16); err != nil {
			return 0, 0, scanProblem(err)
		}
		offset += padded
		if frames > maxFrames {
			return frames, duration, ProblemAnimationBudget
		}
	}
	if frames <= 0 {
		return 0, 0, ProblemCorrupt
	}
	return frames, duration, ProblemNone
}

// webpDelay is how long a WebP frame shows. A zero duration gets the same
// 100 ms fallback the playback layer gives it; other durations are the file's
// milliseconds.
func webpDelay(milliseconds int) time.Duration {
	if milliseconds <= 0 {
		return defaultFrameDelay
	}
	return time.Duration(milliseconds) * time.Millisecond
}

// apngDelay is how long a frame shows, with the same 100 ms floor browsers and
// the MyGo decoder give a frame of 10 ms or less.
func apngDelay(numerator, denominator uint16) time.Duration {
	if denominator == 0 {
		denominator = 100
	}
	delay := time.Duration(numerator) * time.Second / time.Duration(denominator)
	if delay <= 10*time.Millisecond {
		return defaultFrameDelay
	}
	return delay
}

// addDuration sums frame delays, saturating at the largest duration instead of
// wrapping on a malformed file.
func addDuration(total, delay time.Duration) time.Duration {
	if delay <= 0 {
		return total
	}
	if total > math.MaxInt64-delay {
		return math.MaxInt64
	}
	return total + delay
}

// skipBytes discards n bytes.
func skipBytes(reader io.Reader, n int64) error {
	if n <= 0 {
		return nil
	}
	_, err := io.CopyN(io.Discard, reader, n)
	return err
}

// skipSubBlocks discards a GIF sub-block sequence up to and including its
// zero-length terminator.
func skipSubBlocks(reader *bufio.Reader) error {
	for {
		size, err := reader.ReadByte()
		if err != nil {
			return err
		}
		if size == 0 {
			return nil
		}
		if err := skipBytes(reader, int64(size)); err != nil {
			return err
		}
	}
}

// scanProblem maps a read failure while scanning to a Problem. A truncated
// file is corrupt, not unreadable.
func scanProblem(err error) Problem {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return ProblemCorrupt
	}
	return ProblemRead
}

// The MP4/MOV probe. It walks the ISO base media file format boxes with no
// dependency and reads only header fields: the movie timescale and duration,
// one video track's sample table, and its H.264 sample entry. Nothing is
// decoded, and media data (mdat) is skipped by seeking over it.

// maxMP4Boxes bounds one probe's walk. A malformed file can chain boxes
// forever without leaving its parent; the cap rejects it long before that.
const maxMP4Boxes = 10000

// videoProbe is the header description of a stored video.
type videoProbe struct {
	width, height int
	frames        int
	fps           float64
	duration      time.Duration
}

// mp4Box is one box's kind and payload range [data, end).
type mp4Box struct {
	kind string
	data int64
	end  int64
}

// mp4Walker reads boxes from one file without loading its media data.
type mp4Walker struct {
	r     io.ReaderAt
	size  int64
	boxes int
}

// scanMP4 probes a stored MP4 or MOV. It accepts only H.264 (avc1/avc3) video
// tracks and ignores every other track; the fps and track geometry come from
// the first video track, and the duration limit from the movie header.
func scanMP4(path string) (videoProbe, Problem) {
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return videoProbe{}, ProblemMissing
		}
		return videoProbe{}, ProblemRead
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return videoProbe{}, ProblemRead
	}
	walker := &mp4Walker{r: file, size: info.Size()}
	if info.Size() <= 0 {
		return videoProbe{}, ProblemCorrupt
	}

	var (
		sawFTYP bool
		moov    *mp4Box
	)
	if problem := walker.walk(0, info.Size(), func(box mp4Box) {
		switch box.kind {
		case "ftyp":
			sawFTYP = true
		case "moov":
			if moov == nil {
				box := box
				moov = &box
			}
		}
	}); problem != ProblemNone {
		return videoProbe{}, problem
	}
	if !sawFTYP || moov == nil {
		return videoProbe{}, ProblemCorrupt
	}

	var (
		mvhd  *mp4Box
		traks []mp4Box
	)
	if problem := walker.walk(moov.data, moov.end, func(box mp4Box) {
		switch box.kind {
		case "mvhd":
			if mvhd == nil {
				box := box
				mvhd = &box
			}
		case "trak":
			traks = append(traks, box)
		}
	}); problem != ProblemNone {
		return videoProbe{}, problem
	}
	if mvhd == nil {
		return videoProbe{}, ProblemCorrupt
	}
	movieTimescale, movieDuration, ok := walker.readMovieHeader(*mvhd)
	if !ok || movieTimescale == 0 || movieDuration == 0 {
		return videoProbe{}, ProblemCorrupt
	}
	seconds := float64(movieDuration) / float64(movieTimescale)
	if seconds > MaxVideoDuration.Seconds() {
		return videoProbe{}, ProblemVideoBudget
	}

	for _, trak := range traks {
		probe, problem, isVideo := walker.readVideoTrack(trak)
		if !isVideo {
			continue
		}
		if problem != ProblemNone {
			return videoProbe{}, problem
		}
		probe.duration = time.Duration(seconds * float64(time.Second))
		if probe.width <= 0 || probe.height <= 0 ||
			probe.width > MaxVideoWidth || probe.height > MaxVideoHeight {
			return videoProbe{}, ProblemVideoBudget
		}
		if probe.fps > MaxVideoFPS+1e-9 {
			return videoProbe{}, ProblemVideoBudget
		}
		return probe, ProblemNone
	}
	// A file with no video track (an audio-only MP4, say) is not a video
	// Wallpaper.
	return videoProbe{}, ProblemCorrupt
}

// walk calls visit for every box in [start, end) and skips each box's payload.
func (w *mp4Walker) walk(start, end int64, visit func(mp4Box)) Problem {
	if start < 0 || end > w.size || start > end {
		return ProblemCorrupt
	}
	for offset := start; offset < end; {
		w.boxes++
		if w.boxes > maxMP4Boxes {
			return ProblemCorrupt
		}
		box, problem := w.boxAt(offset, end)
		if problem != ProblemNone {
			return problem
		}
		visit(box)
		offset = box.end
	}
	return ProblemNone
}

// boxAt reads one box header at offset, bounded by limit. A 32-bit size, a
// 64-bit largesize, and an open-ended size (0) to the parent's end are all
// understood.
func (w *mp4Walker) boxAt(offset, limit int64) (mp4Box, Problem) {
	if offset < 0 || limit > w.size || offset+8 > limit {
		return mp4Box{}, ProblemCorrupt
	}
	header, problem := w.readAt(offset, 8)
	if problem != ProblemNone {
		return mp4Box{}, problem
	}
	size := int64(binary.BigEndian.Uint32(header[0:4]))
	kind := string(header[4:8])
	headerLen := int64(8)
	switch size {
	case 1:
		if offset+16 > limit {
			return mp4Box{}, ProblemCorrupt
		}
		large, problem := w.readAt(offset+8, 8)
		if problem != ProblemNone {
			return mp4Box{}, problem
		}
		value := binary.BigEndian.Uint64(large)
		if value > uint64(limit-offset) {
			return mp4Box{}, ProblemCorrupt
		}
		size, headerLen = int64(value), 16
	case 0:
		size = limit - offset
	}
	if size < headerLen || size > limit-offset {
		return mp4Box{}, ProblemCorrupt
	}
	return mp4Box{kind: kind, data: offset + headerLen, end: offset + size}, ProblemNone
}

// readAt reads n bytes at offset, reporting a truncated read as corruption.
func (w *mp4Walker) readAt(offset int64, n int) ([]byte, Problem) {
	if offset < 0 || int64(n) < 0 || offset+int64(n) > w.size {
		return nil, ProblemCorrupt
	}
	buffer := make([]byte, n)
	if _, err := w.r.ReadAt(buffer, offset); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, ProblemCorrupt
		}
		return nil, ProblemRead
	}
	return buffer, ProblemNone
}

// readMovieHeader reads mvhd's version 0 or 1 timescale and duration.
func (w *mp4Walker) readMovieHeader(box mp4Box) (timescale uint32, duration uint64, ok bool) {
	head, problem := w.readAt(box.data, 4)
	if problem != ProblemNone || box.end-box.data < 4 {
		return 0, 0, false
	}
	switch head[0] {
	case 0:
		if box.end-box.data < 20 {
			return 0, 0, false
		}
		data, problem := w.readAt(box.data, 20)
		if problem != ProblemNone {
			return 0, 0, false
		}
		return binary.BigEndian.Uint32(data[12:16]), uint64(binary.BigEndian.Uint32(data[16:20])), true
	case 1:
		if box.end-box.data < 32 {
			return 0, 0, false
		}
		data, problem := w.readAt(box.data, 32)
		if problem != ProblemNone {
			return 0, 0, false
		}
		return binary.BigEndian.Uint32(data[20:24]), binary.BigEndian.Uint64(data[24:32]), true
	default:
		return 0, 0, false
	}
}

// readMediaHeader reads mdhd's version 0 or 1 timescale and duration.
func (w *mp4Walker) readMediaHeader(box mp4Box) (timescale uint32, duration uint64, ok bool) {
	head, problem := w.readAt(box.data, 4)
	if problem != ProblemNone || box.end-box.data < 4 {
		return 0, 0, false
	}
	switch head[0] {
	case 0:
		if box.end-box.data < 20 {
			return 0, 0, false
		}
		data, problem := w.readAt(box.data, 20)
		if problem != ProblemNone {
			return 0, 0, false
		}
		return binary.BigEndian.Uint32(data[12:16]), uint64(binary.BigEndian.Uint32(data[16:20])), true
	case 1:
		if box.end-box.data < 32 {
			return 0, 0, false
		}
		data, problem := w.readAt(box.data, 32)
		if problem != ProblemNone {
			return 0, 0, false
		}
		return binary.BigEndian.Uint32(data[20:24]), binary.BigEndian.Uint64(data[24:32]), true
	default:
		return 0, 0, false
	}
}

// readVideoTrack probes one trak. isVideo reports whether its media handler
// is a video track, so callers can ignore audio and other tracks; a video
// track that cannot be read is corrupt or carries an unsupported codec.
func (w *mp4Walker) readVideoTrack(trak mp4Box) (probe videoProbe, problem Problem, isVideo bool) {
	var (
		mdia    *mp4Box
		mdhd    *mp4Box
		minf    *mp4Box
		handler string
	)
	if problem := w.walk(trak.data, trak.end, func(box mp4Box) {
		switch box.kind {
		case "mdia":
			if mdia == nil {
				box := box
				mdia = &box
			}
		}
	}); problem != ProblemNone || mdia == nil {
		return videoProbe{}, ProblemCorrupt, false
	}
	if problem := w.walk(mdia.data, mdia.end, func(box mp4Box) {
		switch box.kind {
		case "hdlr":
			if handler == "" && box.end-box.data >= 12 {
				if data, p := w.readAt(box.data, 12); p == ProblemNone {
					handler = string(data[8:12])
				}
			}
		case "mdhd":
			if mdhd == nil {
				box := box
				mdhd = &box
			}
		case "minf":
			if minf == nil {
				box := box
				minf = &box
			}
		}
	}); problem != ProblemNone {
		return videoProbe{}, ProblemCorrupt, false
	}
	if handler != "vide" {
		return videoProbe{}, ProblemNone, false
	}
	if mdhd == nil {
		return videoProbe{}, ProblemCorrupt, true
	}
	mediaTimescale, _, ok := w.readMediaHeader(*mdhd)
	if !ok || mediaTimescale == 0 {
		return videoProbe{}, ProblemCorrupt, true
	}
	if minf == nil {
		return videoProbe{}, ProblemCorrupt, true
	}
	var stbl *mp4Box
	if problem := w.walk(minf.data, minf.end, func(box mp4Box) {
		if box.kind == "stbl" && stbl == nil {
			box := box
			stbl = &box
		}
	}); problem != ProblemNone || stbl == nil {
		return videoProbe{}, ProblemCorrupt, true
	}

	var (
		stsd *mp4Box
		stts *mp4Box
	)
	if problem := w.walk(stbl.data, stbl.end, func(box mp4Box) {
		switch box.kind {
		case "stsd":
			if stsd == nil {
				box := box
				stsd = &box
			}
		case "stts":
			if stts == nil {
				box := box
				stts = &box
			}
		}
	}); problem != ProblemNone || stsd == nil || stts == nil {
		return videoProbe{}, ProblemCorrupt, true
	}

	codec, width, height, ok := w.readSampleDescription(*stsd)
	if !ok {
		return videoProbe{}, ProblemCorrupt, true
	}
	if codec != "avc1" && codec != "avc3" {
		return videoProbe{}, ProblemUnsupported, true
	}
	samples, ticks, ok := w.readTimeToSample(*stts)
	if !ok || samples == 0 || ticks == 0 {
		return videoProbe{}, ProblemCorrupt, true
	}
	if samples > uint64(math.MaxInt) {
		return videoProbe{}, ProblemCorrupt, true
	}
	probe.width, probe.height = width, height
	probe.frames = int(samples)
	probe.fps = float64(samples) * float64(mediaTimescale) / float64(ticks)
	return probe, ProblemNone, true
}

// readSampleDescription reads the first sample entry's format and, for a
// visual entry, its width and height.
func (w *mp4Walker) readSampleDescription(box mp4Box) (codec string, width, height int, ok bool) {
	if box.end-box.data < 8 {
		return "", 0, 0, false
	}
	head, problem := w.readAt(box.data, 8)
	if problem != ProblemNone {
		return "", 0, 0, false
	}
	entries := binary.BigEndian.Uint32(head[4:8])
	if entries == 0 {
		return "", 0, 0, false
	}
	entry, problem := w.boxAt(box.data+8, box.end)
	if problem != ProblemNone || entry.kind == "" {
		return "", 0, 0, false
	}
	// The visual sample entry's width and height follow its reserved fields
	// at payload bytes 24 and 26.
	if entry.end-entry.data < 28 {
		return "", 0, 0, false
	}
	size, problem := w.readAt(entry.data, 28)
	if problem != ProblemNone {
		return "", 0, 0, false
	}
	return entry.kind, int(binary.BigEndian.Uint16(size[24:26])), int(binary.BigEndian.Uint16(size[26:28])), true
}

// readTimeToSample reads stts's total sample count and total duration in the
// media timescale.
func (w *mp4Walker) readTimeToSample(box mp4Box) (samples, ticks uint64, ok bool) {
	if box.end-box.data < 8 {
		return 0, 0, false
	}
	head, problem := w.readAt(box.data, 8)
	if problem != ProblemNone {
		return 0, 0, false
	}
	entries := binary.BigEndian.Uint32(head[4:8])
	if entries == 0 {
		return 0, 0, false
	}
	reader := bufio.NewReader(io.NewSectionReader(w.r, box.data+8, box.end-box.data-8))
	var entry [8]byte
	for i := uint32(0); i < entries; i++ {
		if _, err := io.ReadFull(reader, entry[:]); err != nil {
			return 0, 0, false
		}
		count := uint64(binary.BigEndian.Uint32(entry[0:4]))
		delta := uint64(binary.BigEndian.Uint32(entry[4:8]))
		if count > 0 && delta > (math.MaxUint64-ticks)/count {
			return 0, 0, false
		}
		samples += count
		ticks += count * delta
	}
	return samples, ticks, true
}
