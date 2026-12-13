package plugindirectory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"

	appplugin "github.com/mslxl/natcatty/application/plugin"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

// StateFile is the per-user app-directory state file. It is deliberately not
// install.json and not builtins.json: the package stays in the install root,
// and this file records only enable state, the approved digest, and grants.
const StateFile = "app-directory-plugins.json"

// StateStore persists app-directory enable state in one user-data file.
type StateStore struct {
	path string
	mu   sync.Mutex
}

var _ appplugin.AppDirectoryStateStore = (*StateStore)(nil)

// OpenState opens the state store rooted at userData. It creates nothing until
// the first save.
func OpenState(userData string) *StateStore {
	return &StateStore{path: filepath.Join(userData, StateFile)}
}

type stateDocument struct {
	Version int                          `json:"version"`
	Records []domainplugin.InstallRecord `json:"records"`
}

const stateVersion = 1

// AppDirectoryRecords implements AppDirectoryStateStore.
func (s *StateStore) AppDirectoryRecords(
	ctx context.Context) ([]domainplugin.InstallRecord, error) {
	if s == nil {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	records, err := s.load()
	if err != nil {
		return nil, err
	}
	sort.Slice(records, func(i, j int) bool { return records[i].ID < records[j].ID })
	return records, nil
}

// AppDirectoryRecord implements AppDirectoryStateStore.
func (s *StateStore) AppDirectoryRecord(ctx context.Context,
	id string) (domainplugin.InstallRecord, bool, error) {
	if s == nil {
		return domainplugin.InstallRecord{}, false, nil
	}
	if err := ctx.Err(); err != nil {
		return domainplugin.InstallRecord{}, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	records, err := s.load()
	if err != nil {
		return domainplugin.InstallRecord{}, false, err
	}
	for _, record := range records {
		if record.ID == id {
			return record, true, nil
		}
	}
	return domainplugin.InstallRecord{}, false, nil
}

// SaveAppDirectoryRecord implements AppDirectoryStateStore.
func (s *StateStore) SaveAppDirectoryRecord(ctx context.Context,
	record domainplugin.InstallRecord) error {
	if s == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if record.ID == "" {
		return errors.New("plugin directory: app-directory record has no id")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	records, err := s.load()
	if err != nil {
		return err
	}
	replaced := false
	for i := range records {
		if records[i].ID == record.ID {
			records[i] = record
			replaced = true
			break
		}
	}
	if !replaced {
		records = append(records, record)
	}
	return s.save(records)
}

// DeleteAppDirectoryRecord implements AppDirectoryStateStore.
func (s *StateStore) DeleteAppDirectoryRecord(ctx context.Context, id string) error {
	if s == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	records, err := s.load()
	if err != nil {
		return err
	}
	out := records[:0]
	for _, record := range records {
		if record.ID != id {
			out = append(out, record)
		}
	}
	return s.save(out)
}

func (s *StateStore) load() ([]domainplugin.InstallRecord, error) {
	data, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("plugin directory: read %s: %w", s.path, err)
	}
	var document stateDocument
	if err := json.Unmarshal(data, &document); err != nil {
		return nil, fmt.Errorf("plugin directory: decode %s: %w", s.path, err)
	}
	if document.Version != 0 && document.Version != stateVersion {
		return nil, fmt.Errorf("plugin directory: unsupported state version %d in %s",
			document.Version, s.path)
	}
	return document.Records, nil
}

func (s *StateStore) save(records []domainplugin.InstallRecord) error {
	sort.Slice(records, func(i, j int) bool { return records[i].ID < records[j].ID })
	document := stateDocument{Version: stateVersion, Records: records}
	if document.Records == nil {
		document.Records = []domainplugin.InstallRecord{}
	}
	data, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return fmt.Errorf("plugin directory: encode state: %w", err)
	}
	data = append(data, '\n')
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("plugin directory: create state directory: %w", err)
	}
	temp, err := os.CreateTemp(dir, ".app-directory-*.tmp")
	if err != nil {
		return fmt.Errorf("plugin directory: create state file: %w", err)
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	if err := temp.Chmod(0o600); err != nil {
		temp.Close()
		return fmt.Errorf("plugin directory: protect state file: %w", err)
	}
	if _, err := temp.Write(data); err != nil {
		temp.Close()
		return fmt.Errorf("plugin directory: write state file: %w", err)
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return fmt.Errorf("plugin directory: sync state file: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("plugin directory: close state file: %w", err)
	}
	if err := os.Rename(tempPath, s.path); err != nil {
		return fmt.Errorf("plugin directory: replace state file: %w", err)
	}
	return nil
}
