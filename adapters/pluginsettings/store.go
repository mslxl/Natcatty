// Package pluginsettings owns host-side, schema-validated plugin
// configuration under the version-independent plugin data directory. Values
// are written as TOML beside a plugin's private storage and are never visible
// to the guest: the host hands the guest only the effective configuration at
// activation.
package pluginsettings

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/BurntSushi/toml"

	appplugin "github.com/mslxl/natcatty/application/plugin"
)

// FileName is the configuration file inside a plugin's data directory.
const FileName = "settings.toml"

// GenerationFileName persists the host-owned monotonic settings generation
// beside the configuration. It is separate from settings.toml so a schema
// change or a hand-edited configuration can never reset it.
const GenerationFileName = "settings.generation"

var pluginIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// Store implements application/plugin.ConfigStore.
type Store struct {
	dataDir func(pluginID string) string

	// mu serializes generation reads and writes and guards known, the highest
	// generation this store instance has successfully observed. The floor
	// survives a corrupt or unreadable file so a fresh host over the same
	// store never reports or persists a lower value.
	mu    sync.Mutex
	known map[string]uint64
}

// GenerationError reports an unreadable or corrupt generation file. Floor is
// the last generation this store instance successfully observed, or zero when
// none is known. Callers must fail closed and must not overwrite the file.
type GenerationError struct {
	PluginID string
	Path     string
	Floor    uint64
	Err      error
}

func (e *GenerationError) Error() string {
	return fmt.Sprintf("plugin settings: generation for %q is unusable: %v", e.PluginID, e.Err)
}

// Unwrap preserves the underlying read or decode error.
func (e *GenerationError) Unwrap() error { return e.Err }

// GenerationFloor returns the last successfully observed generation. The host
// raises its in-memory counter to this floor even while reporting the error.
func (e *GenerationError) GenerationFloor() uint64 { return e.Floor }

var _ appplugin.ConfigStore = (*Store)(nil)
var _ appplugin.SettingsGenerationStore = (*Store)(nil)

// Open returns a store that writes one settings.toml per plugin below the
// directory the function returns.
func Open(dataDir func(pluginID string) string) *Store {
	return &Store{dataDir: dataDir, known: make(map[string]uint64)}
}

// Load implements ConfigStore. A missing file is an empty configuration.
func (s *Store) Load(_ context.Context, pluginID string) (map[string]any, error) {
	path, err := s.path(pluginID)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("plugin settings: read %q: %w", path, err)
	}
	values := make(map[string]any)
	if err := toml.Unmarshal(data, &values); err != nil {
		return nil, fmt.Errorf("plugin settings: decode %q: %w", path, err)
	}
	return values, nil
}

// Save implements ConfigStore with an atomic replace.
func (s *Store) Save(_ context.Context, pluginID string, values map[string]any) error {
	path, err := s.path(pluginID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("plugin settings: create directory: %w", err)
	}
	var buffer bytes.Buffer
	if err := toml.NewEncoder(&buffer).Encode(values); err != nil {
		return fmt.Errorf("plugin settings: encode: %w", err)
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".settings-*.tmp")
	if err != nil {
		return fmt.Errorf("plugin settings: create temporary file: %w", err)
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
		return fmt.Errorf("plugin settings: set permissions: %w", err)
	}
	if _, err := temp.Write(buffer.Bytes()); err != nil {
		temp.Close()
		return fmt.Errorf("plugin settings: write: %w", err)
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return fmt.Errorf("plugin settings: sync: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("plugin settings: close: %w", err)
	}
	if err := os.Rename(name, path); err != nil {
		return fmt.Errorf("plugin settings: commit: %w", err)
	}
	cleanup = false
	return nil
}

// LoadGeneration implements application/plugin.SettingsGenerationStore. A
// missing file means no generation has been persisted yet. A corrupt or
// unreadable file is a typed GenerationError carrying the last known floor;
// the caller must not treat it as zero and must not overwrite it.
func (s *Store) LoadGeneration(_ context.Context, pluginID string) (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadGenerationLocked(pluginID)
}

func (s *Store) loadGenerationLocked(pluginID string) (uint64, error) {
	path, err := s.generationPath(pluginID)
	if err != nil {
		return 0, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return s.known[pluginID], &GenerationError{
			PluginID: pluginID, Path: path, Floor: s.known[pluginID], Err: err,
		}
	}
	generation, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
	if err != nil {
		return s.known[pluginID], &GenerationError{
			PluginID: pluginID, Path: path, Floor: s.known[pluginID], Err: err,
		}
	}
	if generation > s.known[pluginID] {
		s.known[pluginID] = generation
	}
	return generation, nil
}

// SaveGeneration implements SettingsGenerationStore with an atomic replace. A
// value at or below the persisted one is a no-op, so concurrent or stale saves
// can never lower the generation a restarted host restores. A corrupt file is
// never overwritten: the load error is returned so the caller can fail closed
// and repair the file explicitly.
func (s *Store) SaveGeneration(_ context.Context, pluginID string, generation uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	path, err := s.generationPath(pluginID)
	if err != nil {
		return err
	}
	stored, err := s.loadGenerationLocked(pluginID)
	if err != nil {
		return err
	}
	if stored >= generation {
		return nil
	}
	if err := s.writeGenerationLocked(path, generation); err != nil {
		return err
	}
	s.known[pluginID] = generation
	return nil
}

// RepairGeneration is the explicit repair path for a corrupt or unreadable
// generation file. The caller supplies a floor explicitly; the write is
// refused when it would move below the last generation this store instance
// observed. A valid file is only ever raised, never lowered.
func (s *Store) RepairGeneration(_ context.Context, pluginID string, floor uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	path, err := s.generationPath(pluginID)
	if err != nil {
		return err
	}
	if known := s.known[pluginID]; floor < known {
		return fmt.Errorf("plugin settings: repair generation for %q with %d is below the last known %d",
			pluginID, floor, known)
	}
	stored, loadErr := s.loadGenerationLocked(pluginID)
	if loadErr == nil && stored > floor {
		floor = stored
	}
	if err := s.writeGenerationLocked(path, floor); err != nil {
		return err
	}
	s.known[pluginID] = floor
	return nil
}

func (s *Store) writeGenerationLocked(path string, generation uint64) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("plugin settings: create directory: %w", err)
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".generation-*.tmp")
	if err != nil {
		return fmt.Errorf("plugin settings: create temporary generation: %w", err)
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
		return fmt.Errorf("plugin settings: set generation permissions: %w", err)
	}
	if _, err := temp.WriteString(strconv.FormatUint(generation, 10) + "\n"); err != nil {
		temp.Close()
		return fmt.Errorf("plugin settings: write generation: %w", err)
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return fmt.Errorf("plugin settings: sync generation: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("plugin settings: close generation: %w", err)
	}
	if err := os.Rename(name, path); err != nil {
		return fmt.Errorf("plugin settings: commit generation: %w", err)
	}
	cleanup = false
	return nil
}

func (s *Store) generationPath(pluginID string) (string, error) {
	if s == nil || s.dataDir == nil {
		return "", errors.New("plugin settings: data directory is not configured")
	}
	if !pluginIDPattern.MatchString(pluginID) || filepath.Base(pluginID) != pluginID {
		return "", fmt.Errorf("plugin settings: invalid plugin id %q", pluginID)
	}
	return filepath.Join(s.dataDir(pluginID), GenerationFileName), nil
}

func (s *Store) path(pluginID string) (string, error) {
	if s == nil || s.dataDir == nil {
		return "", errors.New("plugin settings: data directory is not configured")
	}
	if !pluginIDPattern.MatchString(pluginID) || filepath.Base(pluginID) != pluginID {
		return "", fmt.Errorf("plugin settings: invalid plugin id %q", pluginID)
	}
	return filepath.Join(s.dataDir(pluginID), FileName), nil
}
