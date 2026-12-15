package app

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"time"

	adapterplugininstall "github.com/mslxl/natcatty/adapters/plugininstall"
	adapterstore "github.com/mslxl/natcatty/adapters/store"
	appplugin "github.com/mslxl/natcatty/application/plugin"
	notesengine "github.com/mslxl/natcatty/plugins/notes/engine"
)

const notesPluginID = "natcatty.notes"

type noteMigrationKV struct {
	storage *appplugin.PrivateStorage
}

func (kv noteMigrationKV) Get(key string) ([]byte, bool, error) {
	value, ok, err := kv.storage.Get(notesPluginID, key)
	if err != nil {
		return nil, false, mapNoteMigrationStorageError(err)
	}
	return value, ok, nil
}

func (kv noteMigrationKV) Set(key string, value []byte) error {
	return mapNoteMigrationStorageError(kv.storage.Set(notesPluginID, key, value))
}

func (kv noteMigrationKV) Delete(key string) error {
	return mapNoteMigrationStorageError(kv.storage.Delete(notesPluginID, key))
}

func (kv noteMigrationKV) List(prefix string) ([]string, error) {
	keys, err := kv.storage.List(notesPluginID, prefix)
	return keys, mapNoteMigrationStorageError(err)
}

func mapNoteMigrationStorageError(err error) error {
	if err == nil {
		return nil
	}
	var limit *appplugin.LimitError
	if errors.As(err, &limit) {
		return notesengine.ErrKVQuota
	}
	var missing *appplugin.StorageNotFoundError
	if errors.As(err, &missing) {
		return notesengine.ErrKVNotFound
	}
	return err
}

type noteMigrationRuntime struct{}

func (noteMigrationRuntime) Now() int64 { return time.Now().UnixNano() }

func (noteMigrationRuntime) Random(destination []byte) error {
	_, err := rand.Read(destination)
	return err
}

// migrateLegacyNotes runs before plugin activation and before any host Note
// backup, sync, or MCP registration. A failure is intentionally non-fatal to
// the app: the caller's activation guard keeps Notes unavailable until a later
// launch retries with the legacy tables intact.
func migrateLegacyNotes(ctx context.Context, database *adapterstore.Store,
	pluginStore *adapterplugininstall.Store) error {
	present, err := database.LegacyNotesTablesPresent(ctx)
	if err != nil {
		return err
	}
	if !present {
		return nil
	}
	storage := appplugin.NewPrivateStorage(pluginStore.DataDir, 0, 0)
	kv := noteMigrationKV{storage: storage}
	migrated, err := notesengine.LegacyMigrationDone(kv)
	if err != nil {
		return err
	}
	if migrated {
		return database.DropLegacyNotesTables(ctx)
	}
	legacy, err := database.ReadLegacyNotesSnapshot(ctx)
	if err != nil {
		return err
	}
	snapshot := notesengine.LegacySnapshot{}
	for _, group := range legacy.Groups {
		snapshot.Groups = append(snapshot.Groups, notesengine.LegacyGroup{
			Path: group.Path, OrderKey: group.OrderKey,
			CreatedAt: group.CreatedAt.UnixNano(), UpdatedAt: group.UpdatedAt.UnixNano(),
		})
	}
	for _, note := range legacy.Notes {
		snapshot.Notes = append(snapshot.Notes, notesengine.LegacyNote{
			ID: note.ID, Title: note.Title, Content: note.Content, Group: note.Group,
			OrderKey: note.OrderKey, CreatedAt: note.CreatedAt.UnixNano(),
			UpdatedAt: note.UpdatedAt.UnixNano(),
		})
	}
	if err := notesengine.MigrateLegacy(kv, noteMigrationRuntime{}, snapshot); err != nil {
		return err
	}
	return database.DropLegacyNotesTables(ctx)
}

func reportLegacyNoteMigrationError(err error) {
	if err != nil {
		fmt.Fprintf(os.Stderr, "natcatty: legacy Notes migration failed: %v\n", err)
	}
}

func legacyNoteActivationGuard(pluginID string, migrationErr error) error {
	if pluginID != notesPluginID || migrationErr == nil {
		return nil
	}
	return fmt.Errorf("legacy Notes migration failed: %w", migrationErr)
}
