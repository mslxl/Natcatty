// Package wallpaper owns the app's Wallpaper media files: it validates and
// imports still images into content-addressed storage and describes stored
// files by their header. It touches no UI state and imports no ui package.
package wallpaper

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
)

// MediaKind is the media family a stored Wallpaper file belongs to.
type MediaKind int

const (
	// MediaStill is a non-animated PNG, JPEG, or WebP image.
	MediaStill MediaKind = iota
	// MediaAnimated is an animated GIF, APNG, or WebP image.
	MediaAnimated
	// MediaVideo is a muted H.264 video.
	MediaVideo
)

// MediaInfo describes a stored Wallpaper's decoded shape.
type MediaInfo struct {
	Kind     MediaKind
	Width    int // canvas pixels
	Height   int
	Frames   int           // 1 for a still
	Duration time.Duration // clips and video
	FPS      float64       // video only; 0 when unknown
	Pixels   int64         // the decoded-pixel charge
}

// Problem names why media could not be imported or described. It is a stable
// value the UI maps to a localized message.
type Problem string

const (
	ProblemNone             Problem = ""
	ProblemRead             Problem = "read"
	ProblemTooLarge         Problem = "too-large"
	ProblemTooManyPixels    Problem = "too-many-pixels"
	ProblemDimension        Problem = "dimension"
	ProblemUnsupported      Problem = "unsupported"
	ProblemCorrupt          Problem = "corrupt"
	ProblemAnimationBudget  Problem = "animation-budget"
	ProblemVideoUnsupported Problem = "video-unsupported"
	ProblemVideoBudget      Problem = "video-budget"
	ProblemMissing          Problem = "missing"
)

// Static media limits. Static images use the same caps on every platform, as
// the design's limits table states.
const (
	// MaxStaticFileBytes is the largest accepted source file.
	MaxStaticFileBytes int64 = 32 << 20
	// MaxStaticSide is the largest accepted width or height.
	MaxStaticSide = 8192
	// MaxStaticPixels is the largest accepted decoded-pixel charge. Animated
	// media charges frames times the canvas; a still charges its one canvas.
	MaxStaticPixels int64 = 32 << 20
)

// Animated GIF and APNG limits. Both platforms charge every frame a full
// canvas, because the decoder allocates one per frame, and the file-size and
// side caps keep the decoded frames within the platform's memory budget.
const (
	MaxDesktopAnimatedFileBytes int64 = 32 << 20
	MaxDesktopAnimatedSide            = 2048
	MaxDesktopAnimatedPixels    int64 = 256 << 20

	MaxPhoneAnimatedFileBytes int64 = 16 << 20
	MaxPhoneAnimatedSide            = 1080
	MaxPhoneAnimatedPixels    int64 = 64 << 20
)

// Animated WebP limits. They are deliberately smaller than GIF/APNG's: the
// design budgets animated WebP for a 512 MB peak on desktop and 12 MP on
// phone, even though the pixel charge is frame count times canvas for every
// animated format.
const (
	MaxDesktopAnimatedWebPFileBytes int64 = 32 << 20
	MaxDesktopAnimatedWebPSide            = 2048
	MaxDesktopAnimatedWebPPixels    int64 = 32 << 20

	MaxPhoneAnimatedWebPFileBytes int64 = 16 << 20
	MaxPhoneAnimatedWebPSide            = 1080
	MaxPhoneAnimatedWebPPixels    int64 = 12 << 20
)

// Video limits. Video is desktop-only: phones reject an import with
// ProblemVideoUnsupported before copying it. The duration cap uses the movie
// header; the fps cap uses the video track's sample table.
const (
	// MaxVideoFileBytes is the largest accepted source video.
	MaxVideoFileBytes int64 = 128 << 20
	// MaxVideoWidth and MaxVideoHeight bound the video track's picture.
	MaxVideoWidth  = 1920
	MaxVideoHeight = 1080
	// MaxVideoFPS is the largest average frame rate accepted.
	MaxVideoFPS float64 = 30
	// MaxVideoDuration is the longest accepted movie.
	MaxVideoDuration = 60 * time.Second
)

// Limits selects the platform's import caps. Still media uses the same caps
// on desktop and phone; Phone selects the smaller animated caps and refuses
// video, which phones never render.
type Limits struct {
	Phone bool
}

// VideoAllowed reports whether video Wallpapers may be imported and rendered.
// Phones never play video: they reject the import before copying and render a
// block naming one as base-only.
func (s *Service) VideoAllowed() bool { return !s.limits.Phone }

// caps returns the file-size, side, and decoded-pixel caps for a sniffed
// media format. The animated caps are selected by media kind: GIF/APNG and
// animated WebP have separate budgets on each platform. A still, including a
// still WebP, uses the shared static caps.
func (l Limits) caps(format mediaFormat) (fileBytes int64, side int, pixels int64) {
	switch {
	case format.kind == MediaVideo:
		return MaxVideoFileBytes, MaxVideoWidth, 0
	case format.kind != MediaAnimated:
		return MaxStaticFileBytes, MaxStaticSide, MaxStaticPixels
	case format.ext == "webp" && l.Phone:
		return MaxPhoneAnimatedWebPFileBytes, MaxPhoneAnimatedWebPSide, MaxPhoneAnimatedWebPPixels
	case format.ext == "webp":
		return MaxDesktopAnimatedWebPFileBytes, MaxDesktopAnimatedWebPSide, MaxDesktopAnimatedWebPPixels
	case l.Phone:
		return MaxPhoneAnimatedFileBytes, MaxPhoneAnimatedSide, MaxPhoneAnimatedPixels
	default:
		return MaxDesktopAnimatedFileBytes, MaxDesktopAnimatedSide, MaxDesktopAnimatedPixels
	}
}

// tempFilePrefix names an import's same-directory temporary file. The startup
// sweep removes leftovers older than tempFileMaxAge.
const (
	tempFilePrefix = ".tmp-"
	tempFileMaxAge = 24 * time.Hour
)

// SweepReport records what a startup sweep removed and what it could not.
type SweepReport struct {
	// Removed lists the canonical stored names deleted as unreferenced.
	Removed []string
	// Temps lists the stale temporary files deleted.
	Temps []string
	// Errors lists the files the sweep could not remove. A failed delete is
	// left for the next startup.
	Errors []error
}

// ImportResult is a successful import.
type ImportResult struct {
	// Name is the canonical stored name, <sha256>.<ext>.
	Name string
	Info MediaInfo
	// Deduped reports that identical content was already stored.
	Deduped bool
}

// Service stores Wallpaper media in one directory. It is safe from any
// goroutine; its header cache is guarded because imports and descriptions may
// run off the UI thread.
type Service struct {
	dir    string
	limits Limits

	mu    sync.Mutex
	cache map[string]described
}

type described struct {
	info    MediaInfo
	problem Problem
}

// NewService returns a Service whose files live in dir. The directory is
// created lazily with mode 0700 on the first import.
func NewService(dir string, limits Limits) *Service {
	return &Service{dir: dir, limits: limits, cache: make(map[string]described)}
}

// Dir returns the media directory. It is the only place Import writes and the
// only place the startup sweep will read.
func (s *Service) Dir() string { return s.dir }

// Import copies a still PNG, JPEG, or WebP image, or an animated GIF, APNG, or
// WebP, into content-addressed storage. The sequence is header scan, temp
// file, sync, animated pre-scan, hash, rename; identical content dedupes to
// the existing file. Animated frame counts and canvases are scanned before any
// decode. A rejected source leaves no temp file and never replaces anything.
func (s *Service) Import(path string) (ImportResult, Problem, error) {
	source, err := os.Open(path)
	if err != nil {
		return ImportResult{}, ProblemRead, fmt.Errorf("wallpaper: open source: %w", err)
	}
	defer source.Close()

	stat, err := source.Stat()
	if err != nil {
		return ImportResult{}, ProblemRead, fmt.Errorf("wallpaper: stat source: %w", err)
	}
	if stat.IsDir() {
		return ImportResult{}, ProblemRead, errors.New("wallpaper: source is a directory")
	}

	// The header scan runs before any copy, so an unsupported, corrupt, or
	// over-limit file is rejected without touching the media directory.
	header := make([]byte, headerBytes)
	n, err := io.ReadFull(source, header)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return ImportResult{}, ProblemRead, fmt.Errorf("wallpaper: read source header: %w", err)
	}
	format, problem := sniffMedia(header[:n])
	if problem != ProblemNone {
		return ImportResult{}, problem, nil
	}
	if format.kind == MediaVideo && !s.VideoAllowed() {
		// Video is rejected before any copy, so a phone never stores bytes it
		// cannot render.
		return ImportResult{}, ProblemVideoUnsupported, nil
	}
	fileBytes, side, pixels := s.limits.caps(format)
	if problem := checkHeaderLimits(format, side, pixels); problem != ProblemNone {
		return ImportResult{}, problem, nil
	}
	if stat.Size() > fileBytes {
		return ImportResult{}, ProblemTooLarge, nil
	}

	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return ImportResult{}, ProblemRead, fmt.Errorf("wallpaper: create media directory: %w", err)
	}
	if _, err := source.Seek(0, io.SeekStart); err != nil {
		return ImportResult{}, ProblemRead, fmt.Errorf("wallpaper: rewind source: %w", err)
	}

	temp, err := os.CreateTemp(s.dir, tempFilePrefix+"*")
	if err != nil {
		return ImportResult{}, ProblemRead, fmt.Errorf("wallpaper: create temporary media file: %w", err)
	}
	tempPath := temp.Name()
	defer func() {
		if tempPath != "" {
			_ = os.Remove(tempPath)
		}
	}()
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return ImportResult{}, ProblemRead, fmt.Errorf("wallpaper: set media file mode: %w", err)
	}

	hasher := sha256.New()
	written, err := io.Copy(io.MultiWriter(temp, hasher), io.LimitReader(source, fileBytes+1))
	if err != nil {
		_ = temp.Close()
		return ImportResult{}, ProblemRead, fmt.Errorf("wallpaper: copy media: %w", err)
	}
	if written > fileBytes {
		_ = temp.Close()
		return ImportResult{}, ProblemTooLarge, nil
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return ImportResult{}, ProblemRead, fmt.Errorf("wallpaper: sync media: %w", err)
	}
	if err := temp.Close(); err != nil {
		return ImportResult{}, ProblemRead, fmt.Errorf("wallpaper: close media: %w", err)
	}

	// Re-sniff what was actually written. The source could have changed
	// between the first read and the copy.
	tempHeader, problem := readHeader(tempPath)
	if problem != ProblemNone {
		return ImportResult{}, problem, nil
	}
	format, problem = sniffMedia(tempHeader)
	if problem != ProblemNone {
		return ImportResult{}, problem, nil
	}
	info, problem := s.describeFormat(tempPath, format)
	if problem != ProblemNone {
		return ImportResult{}, problem, nil
	}

	name := hex.EncodeToString(hasher.Sum(nil)) + "." + format.ext
	finalPath := filepath.Join(s.dir, name)
	if _, err := os.Stat(finalPath); err == nil {
		return ImportResult{
			Name:    name,
			Info:    info,
			Deduped: true,
		}, ProblemNone, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return ImportResult{}, ProblemRead, fmt.Errorf("wallpaper: check stored media: %w", err)
	}
	if err := os.Rename(tempPath, finalPath); err != nil {
		return ImportResult{}, ProblemRead, fmt.Errorf("wallpaper: store media: %w", err)
	}
	tempPath = ""
	return ImportResult{
		Name: name,
		Info: info,
	}, ProblemNone, nil
}

// describeFormat scans a sniffed stored file and applies the platform's caps.
// Animated media is walked for its frame count and delays; a still is checked
// from its header. Nothing is decoded.
func (s *Service) describeFormat(path string, format mediaFormat) (MediaInfo, Problem) {
	if format.kind == MediaVideo {
		return s.describeVideo(path)
	}
	_, side, pixels := s.limits.caps(format)
	if problem := checkHeaderLimits(format, side, pixels); problem != ProblemNone {
		return MediaInfo{}, problem
	}
	if format.kind != MediaAnimated {
		return stillInfo(format.width, format.height), ProblemNone
	}
	maxFrames := maxAnimatedFrames(format.width, format.height, pixels)
	frames, duration, problem := scanAnimatedFile(path, format, maxFrames)
	if problem != ProblemNone {
		return MediaInfo{}, problem
	}
	if problem := checkAnimatedLimits(format.width, format.height, frames, side, pixels); problem != ProblemNone {
		return MediaInfo{}, problem
	}
	return animatedInfo(format.width, format.height, frames, duration), ProblemNone
}

// describeVideo probes a stored video. Phones never describe one as playable,
// and the desktop probe enforces the video fps, size, and duration caps.
func (s *Service) describeVideo(path string) (MediaInfo, Problem) {
	if !s.VideoAllowed() {
		return MediaInfo{}, ProblemVideoUnsupported
	}
	probe, problem := scanMP4(path)
	if problem != ProblemNone {
		return MediaInfo{}, problem
	}
	return MediaInfo{
		Kind:     MediaVideo,
		Width:    probe.width,
		Height:   probe.height,
		Frames:   probe.frames,
		Duration: probe.duration,
		FPS:      probe.fps,
		Pixels:   int64(probe.width) * int64(probe.height),
	}, ProblemNone
}

// Describe reads a stored file's header and returns its media info. Names are
// content-addressed, so a readable file's result is cached forever. Presence
// is not content: a missing file reports ProblemMissing without an error and
// is not cached, so a file that reappears (say, after a restore) is described
// on the next call rather than staying Missing for the process's lifetime.
func (s *Service) Describe(name string) (MediaInfo, Problem, error) {
	if !domainpreferences.ValidWallpaperFile(name) {
		return MediaInfo{}, ProblemRead, errors.New("wallpaper: invalid media name")
	}
	s.mu.Lock()
	if cached, ok := s.cache[name]; ok {
		s.mu.Unlock()
		return cached.info, cached.problem, nil
	}
	s.mu.Unlock()

	path := filepath.Join(s.dir, name)
	header, problem := readHeader(path)
	if problem == ProblemMissing {
		return MediaInfo{}, ProblemMissing, nil
	}
	if problem != ProblemNone {
		return MediaInfo{}, problem, nil
	}
	format, problem := sniffMedia(header)
	if problem != ProblemNone {
		s.storeDescription(name, MediaInfo{}, problem)
		return MediaInfo{}, problem, nil
	}
	info, problem := s.describeFormat(path, format)
	if problem != ProblemNone {
		s.storeDescription(name, MediaInfo{}, problem)
		return MediaInfo{}, problem, nil
	}
	s.storeDescription(name, info, ProblemNone)
	return info, ProblemNone, nil
}

func (s *Service) storeDescription(name string, info MediaInfo, problem Problem) {
	s.mu.Lock()
	s.cache[name] = described{info: info, problem: problem}
	s.mu.Unlock()
}

// Path returns the absolute path of a stored file, or "" for a name that is
// not canonical. It never touches the filesystem.
func (s *Service) Path(name string) string {
	if !domainpreferences.ValidWallpaperFile(name) {
		return ""
	}
	return filepath.Join(s.dir, name)
}

// Exists reports whether the stored file is present.
func (s *Service) Exists(name string) bool {
	path := s.Path(name)
	if path == "" {
		return false
	}
	_, err := os.Stat(path)
	return err == nil
}

// Remove deletes a stored file. A missing file is not an error. A name that is
// not canonical is refused, so a malformed block can never delete outside the
// media directory.
func (s *Service) Remove(name string) error {
	path := s.Path(name)
	if path == "" {
		return errors.New("wallpaper: invalid media name")
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Sweep is the startup cleanup for media orphaned by a crash or a failed
// delete. It removes only regular files directly inside the media directory
// whose names have the canonical stored shape and that no reference names, and
// temporary files older than a day. Every name in referenced is kept even when
// its file is absent: an unresolved reference is still a reference, so the
// sweep can never mistake it for an orphan. Unknown names, directories, and a
// missing media directory are left alone.
//
// The caller must have loaded the preferences successfully and acquired the
// references of the loaded state; the phone wires its own call with the rest
// of the phone Wallpaper slice.
func (s *Service) Sweep(referenced map[string]bool) SweepReport {
	var report SweepReport
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			report.Errors = append(report.Errors, fmt.Errorf("wallpaper: read media directory: %w", err))
		}
		return report
	}

	cutoff := time.Now().Add(-tempFileMaxAge)
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, tempFilePrefix) {
			info, err := entry.Info()
			if err != nil {
				report.Errors = append(report.Errors, fmt.Errorf("wallpaper: stat temporary file %s: %w", name, err))
				continue
			}
			if !info.ModTime().Before(cutoff) {
				continue
			}
			if err := os.Remove(filepath.Join(s.dir, name)); err != nil {
				report.Errors = append(report.Errors, fmt.Errorf("wallpaper: remove temporary file %s: %w", name, err))
				continue
			}
			report.Temps = append(report.Temps, name)
			continue
		}
		if !domainpreferences.ValidWallpaperFile(name) || referenced[name] {
			continue
		}
		if err := os.Remove(filepath.Join(s.dir, name)); err != nil {
			report.Errors = append(report.Errors, fmt.Errorf("wallpaper: remove orphaned media %s: %w", name, err))
			continue
		}
		report.Removed = append(report.Removed, name)
	}
	return report
}

// readHeader reads the bounded header region of a stored file.
func readHeader(path string) ([]byte, Problem) {
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ProblemMissing
		}
		return nil, ProblemRead
	}
	defer file.Close()
	header := make([]byte, headerBytes)
	n, err := io.ReadFull(file, header)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return nil, ProblemRead
	}
	return header[:n], ProblemNone
}

// stillInfo is the media description of a validated still image.
func stillInfo(width, height int) MediaInfo {
	return MediaInfo{
		Kind:   MediaStill,
		Width:  width,
		Height: height,
		Frames: 1,
		Pixels: int64(width) * int64(height),
	}
}

// animatedInfo is the media description of a validated animated image. Its
// charge is one full canvas per frame, which is what the decoder allocates:
// the sum of the frames' cropped rectangles undercounts it.
func animatedInfo(width, height, frames int, duration time.Duration) MediaInfo {
	return MediaInfo{
		Kind:     MediaAnimated,
		Width:    width,
		Height:   height,
		Frames:   frames,
		Duration: duration,
		Pixels:   int64(frames) * int64(width) * int64(height),
	}
}

// checkStaticLimits applies the side and decoded-pixel caps. A zero dimension
// means the header did not carry one and is corrupt.
func checkStaticLimits(width, height int) Problem {
	if width <= 0 || height <= 0 {
		return ProblemCorrupt
	}
	if width > MaxStaticSide || height > MaxStaticSide {
		return ProblemDimension
	}
	if int64(width)*int64(height) > MaxStaticPixels {
		return ProblemTooManyPixels
	}
	return ProblemNone
}

// checkHeaderLimits applies the caps a sniffed header alone can prove. An
// animated GIF's and animated WebP's frame counts are unknown before the file
// is walked, so their pixel budgets are checked after the copy; an APNG's acTL
// count is checked now.
func checkHeaderLimits(format mediaFormat, side int, pixels int64) Problem {
	if format.kind == MediaVideo {
		// The sample table carries the video's shape; the probe checks it
		// after the copy.
		return ProblemNone
	}
	if format.kind != MediaAnimated {
		return checkStaticLimits(format.width, format.height)
	}
	if format.width <= 0 || format.height <= 0 {
		return ProblemCorrupt
	}
	if format.width > side || format.height > side {
		return ProblemDimension
	}
	if format.frames > 0 {
		return checkAnimatedLimits(format.width, format.height, format.frames, side, pixels)
	}
	return ProblemNone
}

// checkAnimatedLimits applies the animated side and frame-times-canvas caps.
func checkAnimatedLimits(width, height, frames, side int, pixels int64) Problem {
	if width <= 0 || height <= 0 || frames <= 0 {
		return ProblemCorrupt
	}
	if width > side || height > side {
		return ProblemDimension
	}
	canvas := int64(width) * int64(height)
	if canvas <= 0 {
		return ProblemCorrupt
	}
	if int64(frames) > pixels/canvas {
		return ProblemAnimationBudget
	}
	return ProblemNone
}

// maxAnimatedFrames is the most frames a canvas may charge: the budget
// divided by one full canvas.
func maxAnimatedFrames(width, height int, pixels int64) int {
	canvas := int64(width) * int64(height)
	if canvas <= 0 {
		return 0
	}
	return int(pixels / canvas)
}
