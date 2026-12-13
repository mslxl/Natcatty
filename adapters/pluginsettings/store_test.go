package pluginsettings

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestStoreRoundTripsScalarsAndCreatesMissingAsEmpty(t *testing.T) {
	root := t.TempDir()
	store := Open(func(id string) string { return filepath.Join(root, id) })
	values, err := store.Load(context.Background(), "acme.settings")
	if err != nil || len(values) != 0 {
		t.Fatalf("Load missing = %v, %v", values, err)
	}
	want := map[string]any{
		"mode":    "slow",
		"retries": int64(5),
		"ratio":   0.25,
		"enabled": true,
	}
	if err := store.Save(context.Background(), "acme.settings", want); err != nil {
		t.Fatalf("Save: %v", err)
	}
	path := filepath.Join(root, "acme.settings", FileName)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat settings: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("settings mode = %o, want 600", info.Mode().Perm())
	}
	got, err := store.Load(context.Background(), "acme.settings")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	for key, value := range want {
		if got[key] != value {
			t.Fatalf("%s = %#v, want %#v", key, got[key], value)
		}
	}

	// Replacing values leaves no stale key behind.
	if err := store.Save(context.Background(), "acme.settings",
		map[string]any{"mode": "fast"}); err != nil {
		t.Fatalf("second Save: %v", err)
	}
	got, err = store.Load(context.Background(), "acme.settings")
	if err != nil || len(got) != 1 || got["mode"] != "fast" {
		t.Fatalf("Load after replace = %v, %v", got, err)
	}
}

func TestStorePersistsMonotonicGenerationBesideSettings(t *testing.T) {
	root := t.TempDir()
	store := Open(func(id string) string { return filepath.Join(root, id) })
	if generation, err := store.LoadGeneration(context.Background(), "acme.settings"); err != nil ||
		generation != 0 {
		t.Fatalf("LoadGeneration missing = %d, %v", generation, err)
	}
	if err := store.SaveGeneration(context.Background(), "acme.settings", 3); err != nil {
		t.Fatalf("SaveGeneration: %v", err)
	}
	// Rewriting the schema/configuration does not touch the generation file.
	if err := store.Save(context.Background(), "acme.settings",
		map[string]any{"mode": "slow"}); err != nil {
		t.Fatalf("Save settings: %v", err)
	}
	// A stale save cannot lower the persisted floor.
	if err := store.SaveGeneration(context.Background(), "acme.settings", 1); err != nil {
		t.Fatalf("stale SaveGeneration: %v", err)
	}
	generation, err := store.LoadGeneration(context.Background(), "acme.settings")
	if err != nil || generation != 3 {
		t.Fatalf("LoadGeneration = %d, %v; want 3", generation, err)
	}
	info, err := os.Stat(filepath.Join(root, "acme.settings", GenerationFileName))
	if err != nil {
		t.Fatalf("stat generation: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("generation mode = %o, want 600", info.Mode().Perm())
	}
	if _, err := store.LoadGeneration(context.Background(), "../escape"); err == nil {
		t.Fatal("unsafe id was accepted by LoadGeneration")
	}
}

func TestStoreRejectsUnsafePluginIDs(t *testing.T) {
	root := t.TempDir()
	store := Open(func(id string) string { return filepath.Join(root, id) })
	if _, err := store.Load(context.Background(), "../escape"); err == nil {
		t.Fatal("unsafe id was accepted")
	}
	if err := store.Save(context.Background(), "Acme..Bad", map[string]any{}); err == nil {
		t.Fatal("unsafe id was accepted by Save")
	}
}

// TestStoreCorruptGenerationFailsClosedAndCanBeRepaired proves a corrupt
// generation file is never read as zero, never overwritten by a lower value,
// and only becomes writable again through an explicit monotonic repair floor.
func TestStoreCorruptGenerationFailsClosedAndCanBeRepaired(t *testing.T) {
	root := t.TempDir()
	store := Open(func(id string) string { return filepath.Join(root, id) })
	ctx := context.Background()
	const pluginID = "acme.settings"
	if err := store.SaveGeneration(ctx, pluginID, 41); err != nil {
		t.Fatalf("seed SaveGeneration: %v", err)
	}
	path := filepath.Join(root, pluginID, GenerationFileName)
	const corrupt = "not a number\n"
	if err := os.WriteFile(path, []byte(corrupt), 0o600); err != nil {
		t.Fatalf("corrupt generation: %v", err)
	}

	generation, err := store.LoadGeneration(ctx, pluginID)
	if err == nil || generation != 41 {
		t.Fatalf("LoadGeneration corrupt = %d, %v; want floor 41 and an error", generation, err)
	}
	var corruptErr *GenerationError
	if !errors.As(err, &corruptErr) || corruptErr.Floor != 41 {
		t.Fatalf("corrupt error = %v, want GenerationError with floor 41", err)
	}
	for _, value := range []uint64{1, 42} {
		if err := store.SaveGeneration(ctx, pluginID, value); err == nil {
			t.Fatalf("SaveGeneration(%d) overwrote the corrupt file", value)
		}
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != corrupt {
		t.Fatalf("corrupt file changed to %q, %v", data, err)
	}

	// A fresh store instance has no in-memory floor, so it must still refuse
	// rather than infer zero and persist a lower value.
	fresh := Open(func(id string) string { return filepath.Join(root, id) })
	if _, err := fresh.LoadGeneration(ctx, pluginID); err == nil {
		t.Fatal("fresh store accepted a corrupt generation file")
	}
	if err := fresh.SaveGeneration(ctx, pluginID, 1); err == nil {
		t.Fatal("fresh store overwrote a corrupt generation file")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != corrupt {
		t.Fatalf("fresh store changed the corrupt file to %q, %v", data, err)
	}

	// Missing is not corrupt: it starts at zero.
	if value, err := fresh.LoadGeneration(ctx, "acme.missing"); err != nil || value != 0 {
		t.Fatalf("missing generation = %d, %v; want 0", value, err)
	}

	// Repair needs an explicit floor and never moves below the known one.
	if err := store.RepairGeneration(ctx, pluginID, 40); err == nil {
		t.Fatal("repair below the known floor succeeded")
	}
	if err := store.RepairGeneration(ctx, pluginID, 41); err != nil {
		t.Fatalf("RepairGeneration: %v", err)
	}
	if value, err := store.LoadGeneration(ctx, pluginID); err != nil || value != 41 {
		t.Fatalf("LoadGeneration after repair = %d, %v; want 41", value, err)
	}
	if err := store.SaveGeneration(ctx, pluginID, 42); err != nil {
		t.Fatalf("SaveGeneration after repair: %v", err)
	}
	if value, err := store.LoadGeneration(ctx, pluginID); err != nil || value != 42 {
		t.Fatalf("LoadGeneration after save = %d, %v; want 42", value, err)
	}
	// A repair below the last known floor is refused, so a valid file is never
	// lowered.
	if err := store.RepairGeneration(ctx, pluginID, 7); err == nil {
		t.Fatal("repair below a valid generation succeeded")
	}
	if value, err := store.LoadGeneration(ctx, pluginID); err != nil || value != 42 {
		t.Fatalf("valid generation was lowered to %d, %v", value, err)
	}
}
