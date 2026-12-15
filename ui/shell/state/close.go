package state

import (
	"context"
	"time"
)

// closePreflightTimeout bounds one Surface BeforeClose hook. A page that never
// settles must not pin its container open forever.
const closePreflightTimeout = 10 * time.Second

// closeOutcome is one completed Surface close preflight. Flush applies it on
// the UI thread so container mutation and instance disposal stay there.
type closeOutcome struct {
	key    string
	err    error
	commit func()
}

// beforeCloseAll runs every guarded Surface's optional close hook before
// commit. Surfaces without ClosePreflight keep the synchronous close path: the
// commit runs immediately and true is returned. When a hook is needed the
// close is deferred until Flush applies the result, and a duplicate request
// for the same key is ignored while it is pending.
func (s *State) beforeCloseAll(key string, surfaces []Surface, commit func()) bool {
	var guards []ClosePreflight
	for _, surface := range surfaces {
		if guard, ok := surface.(ClosePreflight); ok && guard != nil {
			guards = append(guards, guard)
		}
	}
	if len(guards) == 0 {
		if commit != nil {
			commit()
		}
		return true
	}
	if s.closePending == nil {
		s.closePending = make(map[string]bool)
	}
	if s.closePending[key] {
		return false
	}
	s.closePending[key] = true
	parent := s.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, closePreflightTimeout)
	go func() {
		defer cancel()
		var err error
		for _, guard := range guards {
			if err = guard.BeforeClose(ctx); err != nil {
				break
			}
		}
		s.mu.Lock()
		s.closeOutcomes = append(s.closeOutcomes, closeOutcome{
			key:    key,
			err:    err,
			commit: commit,
		})
		s.mu.Unlock()
		s.RequestRedraw()
	}()
	return false
}

// applyCloseOutcome commits a preflight that allowed the close and re-arms the
// target after a refusal, on the UI thread.
func (s *State) applyCloseOutcome(outcome closeOutcome) {
	delete(s.closePending, outcome.key)
	if outcome.err != nil {
		return
	}
	if outcome.commit != nil {
		outcome.commit()
	}
}
