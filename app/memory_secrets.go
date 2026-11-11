//go:build uitour || launchsmoke

package app

import (
	"sync"

	platformsecrets "github.com/mslxl/natcatty/platform/secrets"
)

// memorySecrets keeps secrets in memory so an unattended harness (the UI tour
// and the launch smoke) never reaches the OS keychain or blocks on its
// permission prompt.
type memorySecrets struct {
	mu     sync.Mutex
	values map[string][]byte
}

func (s *memorySecrets) Get(key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.values[key]
	if !ok {
		return nil, platformsecrets.ErrNotFound
	}
	return append([]byte(nil), value...), nil
}

func (s *memorySecrets) Set(key string, value []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.values == nil {
		s.values = map[string][]byte{}
	}
	s.values[key] = append([]byte(nil), value...)
	return nil
}

func (s *memorySecrets) Delete(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.values, key)
	return nil
}
