package session

import "github.com/mslxl/natcatty/domain/model"

// WithOutputHook observes the decoded output stream of every Session. The hook
// runs on the Session read loop, so it must return promptly; it does not
// consume or alter the stream. The app uses it to scan for onOutput script
// triggers.
func WithOutputHook(fn func(model.SessionID, []byte)) Option {
	return func(s *Service) { s.onOutput = fn }
}
