package wallpaper

import (
	"math"
	"time"
)

const (
	// maxCatchUp is how much animation time a stalled window may replay. More
	// than this came due while the UI thread was busy, so the late frames are
	// dropped and the frame due now is shown, never a burst.
	maxCatchUp = time.Second
	// fallbackFrameDelay is how long a frame the file gives no delay for
	// shows, as browsers show GIF frames of 10 ms or less.
	fallbackFrameDelay = 100 * time.Millisecond
	// lowPowerPollInterval is how often the low-power provider is read. It is
	// polled from begin only, never from a timer of its own.
	lowPowerPollInterval = 30 * time.Second
)

// clipPlayhead is one window's position in a shared Animation. It owns no
// pixels: the window uploads the due frame into its own bitmap, so every
// window plays the same immutable frames independently. UI-thread only.
type clipPlayhead struct {
	animation *Animation
	// frame is the frame due now; frameStart is when it began showing.
	frame      int
	frameStart time.Time
	// shown is the frame currently in the window's bitmap, -1 before the
	// first upload.
	shown int
	// paused records that the last step held, so a resume gives the current
	// frame its full duration instead of replaying the pause.
	paused bool
}

// adopt points the playhead at animation. A different animation restarts at
// its first frame; the same one keeps its position, so a file that is still
// loading or a Host swap that resolves to the same file does not restart it.
func (p *clipPlayhead) adopt(animation *Animation, now time.Time) bool {
	if p.animation == animation {
		return false
	}
	p.animation = animation
	p.frame = 0
	p.frameStart = now
	p.shown = -1
	p.paused = false
	return true
}

// step returns the frame due at now, whether the window must upload it, and
// how long until the next frame change. A wait of zero means nothing is
// scheduled: the window is paused or showing Reduce Motion's frame 0.
//
// A pause holds the current frame and schedules nothing. The first step after
// a pause gives that frame its full duration again, so a long pause is not a
// burst. When more than maxCatchUp came due while stalled, the playhead jumps
// to the frame due now and re-bases it, dropping the frames in between. Reduce
// Motion always shows frame 0 and schedules nothing.
func (p *clipPlayhead) step(now time.Time, paused, reduce bool) (frame int, upload bool, wait time.Duration) {
	if p.animation == nil {
		return 0, false, 0
	}
	frames := len(p.animation.Frames)
	if frames == 0 {
		return 0, false, 0
	}
	if p.frame < 0 || p.frame >= frames {
		p.frame = 0
	}
	if reduce {
		p.frame = 0
		p.frameStart = time.Time{}
		p.paused = false
		return 0, p.shown != 0, 0
	}
	if paused {
		p.paused = true
		// A paused window still shows the current frame. Before its first
		// upload it must upload once, or it would show the base only.
		return p.frame, p.shown < 0, 0
	}
	if p.paused || p.frameStart.IsZero() {
		p.frameStart = now
		p.paused = false
	}
	elapsed := now.Sub(p.frameStart)
	if elapsed < 0 {
		elapsed = 0
	}
	if elapsed > maxCatchUp {
		p.frame, _ = advanceFrames(p.frame, p.animation.Delays, elapsedWithinOneLoop(p.animation.Delays, elapsed))
		p.frameStart = now
	} else if next, consumed := advanceFrames(p.frame, p.animation.Delays, elapsed); consumed > 0 {
		// Advance the frame's start even when the walk wrapped back to the
		// same index: a whole loop has still elapsed, and without the rebase
		// the next wait would be zero and force a burst at every wrap.
		p.frame = next
		p.frameStart = p.frameStart.Add(consumed)
	}
	wait = delayAt(p.animation.Delays, p.frame) - now.Sub(p.frameStart)
	if wait <= 0 {
		// The next frame is due now; the next build advances it. A floor
		// keeps a zero-delay file from asking for frames in a tight loop.
		wait = time.Millisecond
	}
	return p.frame, p.shown != p.frame, wait
}

// elapsedWithinOneLoop reduces a long stall to the same position in one pass
// of the animation. A clock jump or a many-hour pause would otherwise walk the
// frame list once per elapsed delay before dropping the late frames.
func elapsedWithinOneLoop(delays []time.Duration, elapsed time.Duration) time.Duration {
	var total time.Duration
	for frame := range delays {
		delay := delayAt(delays, frame)
		if total > math.MaxInt64-delay {
			return elapsed
		}
		total += delay
	}
	if total <= 0 || elapsed <= total {
		return elapsed
	}
	return elapsed % total
}

// advanceFrames returns the frame due after elapsed and the time the walk
// consumed moving to it. The walk wraps at the end of the animation.
func advanceFrames(frame int, delays []time.Duration, elapsed time.Duration) (int, time.Duration) {
	count := len(delays)
	if count == 0 {
		return 0, 0
	}
	frame %= count
	if frame < 0 {
		frame += count
	}
	var consumed time.Duration
	for elapsed >= delayAt(delays, frame) {
		delay := delayAt(delays, frame)
		elapsed -= delay
		consumed += delay
		frame = (frame + 1) % count
	}
	return frame, consumed
}

// delayAt is how long a frame shows, with the fallback for a file that gives
// none.
func delayAt(delays []time.Duration, frame int) time.Duration {
	if frame >= 0 && frame < len(delays) && delays[frame] > 0 {
		return delays[frame]
	}
	return fallbackFrameDelay
}
