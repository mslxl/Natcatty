package pluginscheduler

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

func schedulerTestDir(root string) func(string) string {
	return func(pluginID string) string { return filepath.Join(root, pluginID) }
}

func TestStorePersistsJobsAcrossRestart(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)
	const payload = "opaque \"payload\"\n with unicode-α"
	jobs := []domainplugin.ScheduledJob{{
		ID:         "job-1",
		PluginID:   "acme.services",
		Command:    "refresh",
		Payload:    payload,
		IntervalMS: int64(time.Minute / time.Millisecond),
		MissedRun:  domainplugin.MissedRunCatchUp,
		NextRun:    now.Add(time.Minute),
		CreatedAt:  now,
	}}
	store := Open(schedulerTestDir(root))
	if err := store.Save(context.Background(), "acme.services", jobs); err != nil {
		t.Fatalf("Save: %v", err)
	}
	info, err := os.Stat(filepath.Join(root, "acme.services", FileName))
	if err != nil {
		t.Fatalf("stat scheduler file: %v", err)
	}
	if mode := info.Mode().Perm(); runtime.GOOS != "windows" && mode != 0o600 {
		t.Fatalf("scheduler file mode = %o, want 600", mode)
	}

	// A fresh Store over the same directory is the app-restart seam.
	restarted := Open(schedulerTestDir(root))
	loaded, err := restarted.Load(context.Background(), "acme.services")
	if err != nil {
		t.Fatalf("Load after restart: %v", err)
	}
	if len(loaded) != 1 {
		t.Fatalf("loaded jobs = %+v", loaded)
	}
	job := loaded[0]
	if job.ID != jobs[0].ID || job.PluginID != jobs[0].PluginID ||
		job.Command != jobs[0].Command || job.Payload != payload ||
		job.IntervalMS != jobs[0].IntervalMS || job.MissedRun != jobs[0].MissedRun ||
		!job.NextRun.Equal(jobs[0].NextRun) || !job.CreatedAt.Equal(jobs[0].CreatedAt) {
		t.Fatalf("loaded job = %+v, want %+v", job, jobs[0])
	}

	// A missing file is an empty job set, not an error.
	empty, err := restarted.Load(context.Background(), "acme.missing")
	if err != nil || len(empty) != 0 {
		t.Fatalf("missing plugin Load = %+v, %v", empty, err)
	}
}

func TestStoreDropsForeignAndCorruptJobs(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)
	valid := domainplugin.ScheduledJob{
		ID: "job-valid", PluginID: "acme.services", Command: "refresh",
		IntervalMS: 60000, MissedRun: domainplugin.MissedRunSkip,
		NextRun: now, CreatedAt: now,
	}
	file := fileFormat{Jobs: []domainplugin.ScheduledJob{
		valid,
		{ID: "job-foreign", PluginID: "acme.other", Command: "refresh", IntervalMS: 60000},
		{ID: "", PluginID: "acme.services", Command: "refresh", IntervalMS: 60000},
		{ID: "job-zero", PluginID: "acme.services", Command: "refresh", IntervalMS: 0},
	}}
	data, err := json.Marshal(file)
	if err != nil {
		t.Fatalf("marshal fixture: %v", err)
	}
	dir := filepath.Join(root, "acme.services")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	path := filepath.Join(dir, FileName)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	loaded, err := Open(schedulerTestDir(root)).Load(context.Background(), "acme.services")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(loaded) != 1 || loaded[0].ID != "job-valid" {
		t.Fatalf("loaded jobs = %+v", loaded)
	}

	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatalf("write malformed fixture: %v", err)
	}
	if _, err := Open(schedulerTestDir(root)).Load(context.Background(), "acme.services"); err == nil {
		t.Fatal("malformed scheduler file did not fail")
	}
}

// TestStoreDeleteForgetsJobsAndIsIdempotent covers the uninstall purge seam:
// the persisted job file is removed, a fresh Store loads an empty set, and a
// repeated Delete or an invalid plugin id is handled without touching another
// plugin's directory.
func TestStoreDeleteForgetsJobsAndIsIdempotent(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)
	store := Open(schedulerTestDir(root))
	err := store.Save(context.Background(), "acme.services", []domainplugin.ScheduledJob{{
		ID: "job-1", PluginID: "acme.services", Command: "refresh",
		IntervalMS: 60000, MissedRun: domainplugin.MissedRunSkip,
		NextRun: now, CreatedAt: now,
	}})
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	path := filepath.Join(root, "acme.services", FileName)
	if err := store.Delete(context.Background(), "acme.services"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("scheduler file after Delete exists: %v", err)
	}
	loaded, err := Open(schedulerTestDir(root)).Load(context.Background(), "acme.services")
	if err != nil || len(loaded) != 0 {
		t.Fatalf("Load after Delete = %+v, %v", loaded, err)
	}
	if err := store.Delete(context.Background(), "acme.services"); err != nil {
		t.Fatalf("repeated Delete: %v", err)
	}
	if err := store.Delete(context.Background(), "../escape"); err == nil {
		t.Fatal("Delete accepted an invalid plugin id")
	}
}

func TestStoreRejectsForeignJobsAndInvalidPluginIDs(t *testing.T) {
	root := t.TempDir()
	store := Open(schedulerTestDir(root))
	now := time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)
	err := store.Save(context.Background(), "acme.other", []domainplugin.ScheduledJob{{
		ID: "job-1", PluginID: "acme.services", Command: "refresh",
		IntervalMS: 60000, NextRun: now, CreatedAt: now,
	}})
	if err == nil || !strings.Contains(err.Error(), "another plugin") {
		t.Fatalf("foreign job Save error = %v", err)
	}
	for _, id := range []string{"", "../escape", "UPPER", "with space", strings.Repeat("a", 65)} {
		if _, err := store.Load(context.Background(), id); err == nil {
			t.Fatalf("invalid plugin id %q was accepted", id)
		}
	}
}
