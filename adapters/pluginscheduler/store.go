// Package pluginscheduler persists host-initiated plugin timer jobs beside a
// plugin's private data. The payload is opaque to the host and is stored
// byte-for-byte; it never leaves this store for any purpose other than a
// scheduled dispatch.
package pluginscheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	appplugin "github.com/mslxl/natcatty/application/plugin"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

// FileName is the job file inside a plugin's data directory.
const FileName = "scheduler.json"

var pluginIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// Store implements application/plugin.SchedulerStore.
type Store struct {
	dataDir func(pluginID string) string
}

var _ appplugin.SchedulerStore = (*Store)(nil)
var _ appplugin.SchedulerJobDeleter = (*Store)(nil)

// Open returns a store that writes one scheduler.json per plugin below the
// directory the function returns.
func Open(dataDir func(pluginID string) string) *Store {
	return &Store{dataDir: dataDir}
}

type fileFormat struct {
	Jobs []domainplugin.ScheduledJob `json:"jobs"`
}

// Load implements SchedulerStore. A missing file is an empty job set.
func (s *Store) Load(_ context.Context, pluginID string) ([]domainplugin.ScheduledJob, error) {
	path, err := s.path(pluginID)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("plugin scheduler: read %q: %w", path, err)
	}
	var file fileFormat
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("plugin scheduler: decode %q: %w", path, err)
	}
	jobs := make([]domainplugin.ScheduledJob, 0, len(file.Jobs))
	for _, job := range file.Jobs {
		// A job whose owner does not match this file is corrupt and is dropped
		// rather than handed to another plugin.
		if job.PluginID != pluginID || job.ID == "" || job.IntervalMS <= 0 {
			continue
		}
		jobs = append(jobs, job)
	}
	return jobs, nil
}

// Delete implements application/plugin.SchedulerJobDeleter. A missing file is
// already the desired state.
func (s *Store) Delete(_ context.Context, pluginID string) error {
	path, err := s.path(pluginID)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("plugin scheduler: delete %q: %w", path, err)
	}
	return nil
}

// Save implements SchedulerStore with an atomic replace.
func (s *Store) Save(_ context.Context, pluginID string,
	jobs []domainplugin.ScheduledJob) error {
	path, err := s.path(pluginID)
	if err != nil {
		return err
	}
	for _, job := range jobs {
		if job.PluginID != pluginID {
			return fmt.Errorf("plugin scheduler: job %q belongs to another plugin", job.ID)
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("plugin scheduler: create directory: %w", err)
	}
	data, err := json.Marshal(fileFormat{Jobs: jobs})
	if err != nil {
		return fmt.Errorf("plugin scheduler: encode: %w", err)
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".scheduler-*.tmp")
	if err != nil {
		return fmt.Errorf("plugin scheduler: create temporary file: %w", err)
	}
	name := temp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(name)
		}
	}()
	if err := temp.Chmod(0o600); err != nil {
		temp.Close()
		return fmt.Errorf("plugin scheduler: set permissions: %w", err)
	}
	if _, err := temp.Write(data); err != nil {
		temp.Close()
		return fmt.Errorf("plugin scheduler: write: %w", err)
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return fmt.Errorf("plugin scheduler: sync: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("plugin scheduler: close: %w", err)
	}
	if err := os.Rename(name, path); err != nil {
		return fmt.Errorf("plugin scheduler: commit: %w", err)
	}
	cleanup = false
	return nil
}

func (s *Store) path(pluginID string) (string, error) {
	if s == nil || s.dataDir == nil {
		return "", errors.New("plugin scheduler: data directory is not configured")
	}
	if !pluginIDPattern.MatchString(pluginID) || filepath.Base(pluginID) != pluginID {
		return "", fmt.Errorf("plugin scheduler: invalid plugin id %q", pluginID)
	}
	return filepath.Join(s.dataDir(pluginID), FileName), nil
}
