package plugindirectory_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/mslxl/natcatty/adapters/plugindirectory"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

func stateRecord(id, version, digest string, enabled bool) domainplugin.InstallRecord {
	return domainplugin.InstallRecord{
		ID:            id,
		Name:          "Test " + id,
		Version:       version,
		Source:        domainplugin.SourceAppDirectory,
		PackageSHA256: digest,
		Enabled:       enabled,
	}
}

func TestStateStoreIsSeparateFromOtherPluginStateFiles(t *testing.T) {
	if plugindirectory.StateFile == "install.json" ||
		plugindirectory.StateFile == "builtins.json" {
		t.Fatalf("the app-directory state reuses %q", plugindirectory.StateFile)
	}
}

func TestStateStoreMissingFileIsEmpty(t *testing.T) {
	dir := t.TempDir()
	store := plugindirectory.OpenState(dir)
	records, err := store.AppDirectoryRecords(context.Background())
	if err != nil {
		t.Fatalf("AppDirectoryRecords: %v", err)
	}
	if len(records) != 0 {
		t.Fatalf("records = %+v", records)
	}
	if _, found, err := store.AppDirectoryRecord(context.Background(), "acme.alpha"); err != nil || found {
		t.Fatalf("record = %v, %v", found, err)
	}
	if _, err := os.Stat(filepath.Join(dir, plugindirectory.StateFile)); !os.IsNotExist(err) {
		t.Fatalf("opening the store created a file: %v", err)
	}
}

func TestStateStorePersistsSortedRecordsAndReplacesByID(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store := plugindirectory.OpenState(dir)
	for _, record := range []domainplugin.InstallRecord{
		stateRecord("acme.beta", "1.0.0", "bbbb", true),
		stateRecord("acme.alpha", "1.0.0", "aaaa", true),
	} {
		if err := store.SaveAppDirectoryRecord(ctx, record); err != nil {
			t.Fatalf("SaveAppDirectoryRecord: %v", err)
		}
	}
	if err := store.SaveAppDirectoryRecord(ctx,
		stateRecord("acme.beta", "2.0.0", "cccc", false)); err != nil {
		t.Fatalf("SaveAppDirectoryRecord(replace): %v", err)
	}

	records, err := plugindirectory.OpenState(dir).AppDirectoryRecords(ctx)
	if err != nil {
		t.Fatalf("AppDirectoryRecords: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("records = %+v", records)
	}
	if records[0].ID != "acme.alpha" || records[1].ID != "acme.beta" {
		t.Fatalf("records are not sorted: %+v", records)
	}
	if records[1].Version != "2.0.0" || records[1].PackageSHA256 != "cccc" || records[1].Enabled {
		t.Fatalf("replaced record = %+v", records[1])
	}

	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(dir, plugindirectory.StateFile))
		if err != nil {
			t.Fatal(err)
		}
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Fatalf("state file mode = %o, want 0600", mode)
		}
	}
}

func TestStateStoreDeletesRecords(t *testing.T) {
	ctx := context.Background()
	store := plugindirectory.OpenState(t.TempDir())
	if err := store.SaveAppDirectoryRecord(ctx, stateRecord("acme.alpha", "1.0.0", "aa", true)); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveAppDirectoryRecord(ctx, stateRecord("acme.beta", "1.0.0", "bb", true)); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteAppDirectoryRecord(ctx, "acme.alpha"); err != nil {
		t.Fatalf("DeleteAppDirectoryRecord: %v", err)
	}
	if _, found, err := store.AppDirectoryRecord(ctx, "acme.alpha"); err != nil || found {
		t.Fatalf("deleted record still present: %v, %v", found, err)
	}
	if _, found, err := store.AppDirectoryRecord(ctx, "acme.beta"); err != nil || !found {
		t.Fatalf("other record was lost: %v, %v", found, err)
	}
	if err := store.DeleteAppDirectoryRecord(ctx, "acme.missing"); err != nil {
		t.Fatalf("deleting an absent record: %v", err)
	}
}

func TestStateStoreRejectsAnUnsupportedVersion(t *testing.T) {
	data, err := json.Marshal(map[string]any{"version": 99, "records": []any{}})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, plugindirectory.StateFile), data, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = plugindirectory.OpenState(dir).AppDirectoryRecords(context.Background())
	if err == nil {
		t.Fatal("an unsupported state version was accepted")
	}
}

func TestStateStoreReportsCorruptState(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, plugindirectory.StateFile),
		[]byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err := plugindirectory.OpenState(dir).AppDirectoryRecord(context.Background(), "acme.alpha")
	if err == nil {
		t.Fatal("corrupt state was accepted")
	}
}

func TestStateStoreHonorsContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	store := plugindirectory.OpenState(t.TempDir())
	if _, err := store.AppDirectoryRecords(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("AppDirectoryRecords error = %v, want context.Canceled", err)
	}
	if err := store.SaveAppDirectoryRecord(ctx,
		stateRecord("acme.alpha", "1.0.0", "aa", true)); !errors.Is(err, context.Canceled) {
		t.Fatalf("SaveAppDirectoryRecord error = %v, want context.Canceled", err)
	}
}
