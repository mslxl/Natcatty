package store

import (
	"context"
	"slices"
	"testing"

	domainvault "github.com/mslxl/natcatty/domain/vault"
)

func TestHostChangeHookReportsCreateUpdateAndDelete(t *testing.T) {
	store, _ := openTestStore(t)
	ctx := context.Background()
	var changes []HostChange
	store.SetHostChangeHook(func(change HostChange) {
		changes = append(changes, change)
	})
	host := domainvault.Host{
		ID: "host-1", Label: "web", Hostname: "web.example.com", Port: 22,
		Username: "root", Protocol: domainvault.ProtocolSSH,
	}
	if err := store.Save(ctx, host); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if len(changes) != 1 {
		t.Fatalf("changes after create = %+v", changes)
	}
	if !changes[0].Created || changes[0].Deleted || changes[0].ID != "host-1" ||
		changes[0].Label != "web" || len(changes[0].Changed) != 0 {
		t.Fatalf("create change = %+v", changes[0])
	}

	// A save that stores identical values is not a change.
	if err := store.Save(ctx, host); err != nil {
		t.Fatalf("Save unchanged: %v", err)
	}
	if len(changes) != 1 {
		t.Fatalf("unchanged save emitted %+v", changes[1:])
	}

	host.Label = "db"
	host.Hostname = "db.example.com"
	if err := store.Save(ctx, host); err != nil {
		t.Fatalf("Save rename: %v", err)
	}
	if len(changes) != 2 {
		t.Fatalf("changes after rename = %+v", changes)
	}
	rename := changes[1]
	if rename.Created || rename.Deleted || rename.Label != "db" ||
		!slices.Equal(rename.Changed, []string{"hostname", "label"}) {
		t.Fatalf("rename change = %+v", rename)
	}

	if err := store.Delete(ctx, host.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if len(changes) != 3 {
		t.Fatalf("changes after delete = %+v", changes)
	}
	removed := changes[2]
	if !removed.Deleted || removed.Created || removed.ID != "host-1" ||
		removed.Label != "db" || len(removed.Changed) != 0 {
		t.Fatalf("delete change = %+v", removed)
	}

	// Deleting an absent Host is not a change.
	if err := store.Delete(ctx, "missing"); err == nil {
		t.Fatal("Delete accepted a missing Host")
	}
	if len(changes) != 3 {
		t.Fatalf("missing delete emitted %+v", changes[3:])
	}
}

func TestHostChangeHookSeesNoChangeForAnIdenticalOverwrite(t *testing.T) {
	store, _ := openTestStore(t)
	ctx := context.Background()
	host := domainvault.Host{
		ID: "host-1", Label: "web", Hostname: "web.example.com", Port: 22,
		Username: "root", Protocol: domainvault.ProtocolSSH,
	}
	if err := store.Save(ctx, host); err != nil {
		t.Fatalf("Save: %v", err)
	}
	loaded, err := store.Get(ctx, host.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	var changes int
	store.SetHostChangeHook(func(HostChange) { changes++ })
	if err := store.Save(ctx, loaded); err != nil {
		t.Fatalf("Save loaded: %v", err)
	}
	if changes != 0 {
		t.Fatalf("a round-tripped Host emitted %d changes", changes)
	}
}
