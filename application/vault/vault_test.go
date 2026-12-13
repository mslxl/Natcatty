package vault

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/mslxl/natcatty/domain/model"
	"github.com/mslxl/natcatty/domain/model/plugindata"
	domainvault "github.com/mslxl/natcatty/domain/vault"
)

// fakeHosts is the in-memory HostRepository the Service is tested against.
type fakeHosts struct {
	hosts   []domainvault.Host
	saves   int
	saveErr error
	// failSaveAt fails exactly the nth Save, 1-based, and lets later writes
	// through, so a rollback can be observed.
	failSaveAt int
}

func (f *fakeHosts) List(context.Context) ([]domainvault.Host, error) {
	return append([]domainvault.Host(nil), f.hosts...), nil
}

func (f *fakeHosts) Get(_ context.Context, id model.HostID) (domainvault.Host, error) {
	for _, host := range f.hosts {
		if host.ID == id {
			return host, nil
		}
	}
	return domainvault.Host{}, ErrNotFound
}

func (f *fakeHosts) Save(_ context.Context, host domainvault.Host) error {
	f.saves++
	if f.saveErr != nil {
		return f.saveErr
	}
	if f.failSaveAt > 0 && f.saves == f.failSaveAt {
		return errors.New("write failed")
	}
	for i, existing := range f.hosts {
		if existing.ID == host.ID {
			f.hosts[i] = host
			return nil
		}
	}
	f.hosts = append(f.hosts, host)
	return nil
}

func (f *fakeHosts) Delete(_ context.Context, id model.HostID) error {
	for i, host := range f.hosts {
		if host.ID == id {
			f.hosts = append(f.hosts[:i], f.hosts[i+1:]...)
			return nil
		}
	}
	return ErrNotFound
}

func newTestService(t *testing.T, hosts *fakeHosts) *Service {
	t.Helper()
	var hostIDs, groupIDs int
	return NewService(hosts,
		WithIDGenerator(func() model.HostID {
			hostIDs++
			return model.HostID("host-" + strconv.Itoa(hostIDs))
		}),
		WithClock(func() time.Time { return time.Unix(1700000000, 0).UTC() }),
		// Host membership is a stable group ID, so a draft that names a group
		// needs the group repository even in the Host-only tests.
		WithGroups(&fakeGroups{}),
		WithGroupIDGenerator(func() string {
			groupIDs++
			return "group-" + strconv.Itoa(groupIDs)
		}),
	)
}

// TestAcknowledgePlaintextWarningPersistsPerHost proves the one-time VNC
// transport warning is remembered on the Host record and ignored for protocols
// that never show it.
func TestHostDistroKeepsTheFirstDetectionAndTheManualAppearance(t *testing.T) {
	ctx := context.Background()
	repo := &fakeHosts{}
	service := newTestService(t, repo)
	draft := domainvault.Draft{
		Label: "Database", Hostname: "db.example.com",
		DistroMode: domainvault.DistroModeManual, IconMode: domainvault.HostIconModeCustom,
		IconID: "database", IconColorMode: domainvault.HostIconColorManual, IconColorCustom: "#318275",
	}
	host, err := service.Create(ctx, draft)
	if err != nil {
		t.Fatal(err)
	}
	for _, detected := range []string{"ubuntu", "fedora"} {
		if err := service.SetHostDistro(ctx, host.ID, detected); err != nil {
			t.Fatal(err)
		}
	}
	host, err = repo.Get(ctx, host.ID)
	if err != nil {
		t.Fatal(err)
	}
	if preview := host.AvatarAppearance(); host.Distro != "ubuntu" || preview.IconID != "database" || preview.ColorHex != "#318275" {
		t.Fatalf("detection changed the manual appearance: Host distro %q, appearance %+v", host.Distro, preview)
	}
	draft.DistroMode = domainvault.DistroModeAuto
	draft.IconMode, draft.IconID = "", ""
	host, err = service.Update(ctx, host.ID, draft)
	if err != nil {
		t.Fatal(err)
	}
	if preview := host.AvatarAppearance(); preview.Distro != "ubuntu" || preview.IconID != "" || preview.ColorHex != "#318275" {
		t.Fatalf("automatic appearance after the edit = %+v", preview)
	}
}

func TestAcknowledgePlaintextWarningPersistsPerHost(t *testing.T) {
	configuration := domainvault.DefaultVNCConfig()
	repo := &fakeHosts{hosts: []domainvault.Host{
		{ID: "vnc-desk", Protocol: domainvault.ProtocolVNC, VNC: &configuration},
		{ID: "ssh-box", Protocol: domainvault.ProtocolSSH},
	}}
	service := newTestService(t, repo)

	acknowledged, err := service.PlaintextWarningAcknowledged(context.Background(), "vnc-desk")
	if err != nil {
		t.Fatalf("PlaintextWarningAcknowledged: %v", err)
	}
	if acknowledged {
		t.Fatal("a fresh VNC Host already acknowledged the warning")
	}
	if err := service.AcknowledgePlaintextWarning(context.Background(), "vnc-desk"); err != nil {
		t.Fatalf("AcknowledgePlaintextWarning: %v", err)
	}
	acknowledged, err = service.PlaintextWarningAcknowledged(context.Background(), "vnc-desk")
	if err != nil || !acknowledged {
		t.Fatalf("after acknowledgement = %v, %v; want true", acknowledged, err)
	}
	if repo.hosts[0].VNC == nil || !repo.hosts[0].VNC.PlaintextWarningAcknowledged {
		t.Fatalf("stored VNC config = %+v, want the acknowledgement", repo.hosts[0].VNC)
	}
	// A non-VNC Host is a no-op: the acknowledgement belongs only to VNC.
	if err := service.AcknowledgePlaintextWarning(context.Background(), "ssh-box"); err != nil {
		t.Fatalf("AcknowledgePlaintextWarning for SSH: %v", err)
	}
	if repo.hosts[1].VNC != nil {
		t.Fatalf("an SSH Host gained a VNC configuration: %+v", repo.hosts[1].VNC)
	}
}

func TestCreateHostNormalizesAndPersists(t *testing.T) {
	repo := &fakeHosts{}
	service := newTestService(t, repo)

	host, err := service.Create(context.Background(), domainvault.Draft{
		Hostname: "  example.com ",
		Username: " root ",
		Group:    "/prod/web/",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if host.ID != "host-1" {
		t.Errorf("ID = %q, want host-1", host.ID)
	}
	if host.Label != "example.com" || host.Port != 0 || host.Protocol != domainvault.ProtocolSSH {
		t.Errorf("Host = %+v, want a normalized SSH Host with an empty port for fallback", host)
	}
	if host.OrderKey != 1000 {
		t.Errorf("OrderKey = %d, want 1000", host.OrderKey)
	}
	if !host.CreatedAt.Equal(time.Unix(1700000000, 0)) || !host.UpdatedAt.Equal(host.CreatedAt) {
		t.Errorf("timestamps = %v / %v, want the injected clock", host.CreatedAt, host.UpdatedAt)
	}
	if repo.saves != 1 || len(repo.hosts) != 1 {
		t.Fatalf("saves = %d, hosts = %d, want 1 and 1", repo.saves, len(repo.hosts))
	}
}

// A blank Username saves as root, the default the editor's placeholder shows,
// so the connection never authenticates as an empty user.
func TestCreateHostStoresRootForABlankUsername(t *testing.T) {
	repo := &fakeHosts{}
	service := newTestService(t, repo)

	host, err := service.Create(context.Background(), domainvault.Draft{
		Hostname: "example.com",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if host.Username != "root" {
		t.Fatalf("Username = %q, want root", host.Username)
	}
	if repo.hosts[0].Username != "root" {
		t.Fatalf("stored Username = %q, want root", repo.hosts[0].Username)
	}
}

func TestCreateHostRejectsInvalidDraftsWithATypedError(t *testing.T) {
	repo := &fakeHosts{}
	service := newTestService(t, repo)

	_, err := service.Create(context.Background(), domainvault.Draft{Label: "web"})
	var typed *Error
	if !errors.As(err, &typed) || typed.Kind != KindValidation {
		t.Fatalf("Create error = %v, want a validation Error", err)
	}
	var invalid *domainvault.ValidationError
	if !errors.As(err, &invalid) || invalid.Field != domainvault.FieldHostname {
		t.Fatalf("validation detail = %+v, want FieldHostname", invalid)
	}
	if repo.saves != 0 {
		t.Fatalf("saves = %d after an invalid draft, want 0", repo.saves)
	}
}

func TestCreateHostRejectsADuplicateEndpoint(t *testing.T) {
	repo := &fakeHosts{}
	service := newTestService(t, repo)

	first := domainvault.Draft{Label: "web", Hostname: "example.com", Username: "root", Group: "prod"}
	if _, err := service.Create(context.Background(), first); err != nil {
		t.Fatal(err)
	}
	duplicate := first
	duplicate.Label = "web again"
	duplicate.Hostname = "EXAMPLE.com"
	duplicate.Protocol = domainvault.ProtocolSSH

	_, err := service.Create(context.Background(), duplicate)
	var typed *Error
	if !errors.As(err, &typed) || typed.Kind != KindConflict {
		t.Fatalf("Create duplicate error = %v, want a conflict Error", err)
	}
	if len(repo.hosts) != 1 {
		t.Fatalf("hosts = %d, want 1", len(repo.hosts))
	}
}

func TestUpdateHostPreservesIdentityAndOrder(t *testing.T) {
	repo := &fakeHosts{}
	service := newTestService(t, repo)
	created, err := service.Create(context.Background(), domainvault.Draft{
		Label: "web", Hostname: "example.com", Username: "root", Group: "prod",
	})
	if err != nil {
		t.Fatal(err)
	}

	updated, err := service.Update(context.Background(), created.ID, domainvault.Draft{
		Label: "web-2", Hostname: "example.org", Port: 2222, Username: "admin", Group: "prod/web", Pinned: true,
	})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if updated.ID != created.ID {
		t.Errorf("ID = %q, want %q", updated.ID, created.ID)
	}
	if updated.OrderKey != created.OrderKey {
		t.Errorf("OrderKey = %d, want %d", updated.OrderKey, created.OrderKey)
	}
	if !updated.CreatedAt.Equal(created.CreatedAt) {
		t.Errorf("CreatedAt = %v, want %v", updated.CreatedAt, created.CreatedAt)
	}
	if updated.Label != "web-2" || updated.Hostname != "example.org" || updated.Port != 2222 || !updated.Pinned {
		t.Errorf("updated Host = %+v, want the edited values", updated)
	}
}

func TestUpdateHostRejectsAnotherHostsEndpoint(t *testing.T) {
	repo := &fakeHosts{}
	service := newTestService(t, repo)
	first, err := service.Create(context.Background(), domainvault.Draft{Hostname: "a.example", Username: "root"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := service.Create(context.Background(), domainvault.Draft{Hostname: "b.example", Username: "root"})
	if err != nil {
		t.Fatal(err)
	}

	_, err = service.Update(context.Background(), second.ID, domainvault.Draft{
		Hostname: first.Hostname, Username: first.Username,
	})
	var typed *Error
	if !errors.As(err, &typed) || typed.Kind != KindConflict {
		t.Fatalf("Update error = %v, want a conflict Error", err)
	}
}

func TestUpdateHostReportsANotFoundHost(t *testing.T) {
	service := newTestService(t, &fakeHosts{})

	_, err := service.Update(context.Background(), "missing", domainvault.Draft{Hostname: "example.com"})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("Update error = %v, want ErrNotFound", err)
	}
}

func TestCreateHostOrdersAfterTheCurrentMaximum(t *testing.T) {
	repo := &fakeHosts{hosts: []domainvault.Host{{ID: "old", OrderKey: 4000}}}
	service := newTestService(t, repo)

	host, err := service.Create(context.Background(), domainvault.Draft{Hostname: "new.example"})
	if err != nil {
		t.Fatal(err)
	}
	if host.OrderKey != 5000 {
		t.Fatalf("OrderKey = %d, want 5000", host.OrderKey)
	}
}

func TestDeleteHostLeavesOtherHosts(t *testing.T) {
	repo := &fakeHosts{}
	service := newTestService(t, repo)
	first, err := service.Create(context.Background(), domainvault.Draft{Hostname: "a.example"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := service.Create(context.Background(), domainvault.Draft{Hostname: "b.example"})
	if err != nil {
		t.Fatal(err)
	}

	if err := service.Delete(context.Background(), first.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	hosts, err := service.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(hosts) != 1 || hosts[0].ID != second.ID {
		t.Fatalf("hosts = %+v, want only %q", hosts, second.ID)
	}
	if err := service.Delete(context.Background(), first.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second Delete error = %v, want ErrNotFound", err)
	}
}

func TestUpdateHostPreservesPluginData(t *testing.T) {
	repo := &fakeHosts{}
	service := newTestService(t, repo)
	created, err := service.Create(context.Background(), domainvault.Draft{
		Label: "web", Hostname: "example.com", Username: "root",
	})
	if err != nil {
		t.Fatal(err)
	}
	providerData := map[string]json.RawMessage{"name": json.RawMessage(`"ok"`)}
	stored, err := repo.Get(context.Background(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	stored.PluginData = plugindata.Map{
		"acme.data": {SchemaVersion: 1, Fields: providerData},
	}
	if err := repo.Save(context.Background(), stored); err != nil {
		t.Fatal(err)
	}

	updated, err := service.Update(context.Background(), created.ID, domainvault.Draft{
		Label: "web-2", Hostname: "example.org", Username: "admin",
	})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if len(updated.PluginData) != 1 ||
		string(updated.PluginData["acme.data"].Fields["name"]) != `"ok"` {
		t.Fatalf("Update dropped provider data: %+v", updated.PluginData)
	}
	persisted, err := repo.Get(context.Background(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(persisted.PluginData) != 1 ||
		string(persisted.PluginData["acme.data"].Fields["name"]) != `"ok"` {
		t.Fatalf("persisted Host lost provider data: %+v", persisted.PluginData)
	}
	if updated.Label != "web-2" || updated.Hostname != "example.org" {
		t.Fatalf("the ordinary edit was not applied: %+v", updated)
	}
}
