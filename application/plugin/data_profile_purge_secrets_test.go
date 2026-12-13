package plugin

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

// failingSecretDelete injects a Vault delete failure while keeping the
// deterministic memory behaviour for every other operation.
type failingSecretDelete struct {
	*MemoryDataProfileSecrets
	mu   sync.Mutex
	fail bool
}

func (s *failingSecretDelete) Delete(ctx context.Context, ref string) error {
	s.mu.Lock()
	fail := s.fail
	s.mu.Unlock()
	if fail {
		return errors.New("secret store delete failed")
	}
	return s.MemoryDataProfileSecrets.Delete(ctx, ref)
}

func (s *failingSecretDelete) setFail(fail bool) {
	s.mu.Lock()
	s.fail = fail
	s.mu.Unlock()
}

// TestDataProfileDeleteAndPurgeKeepRecordsOnSecretFailure proves both removal
// paths fail closed: a secret that cannot be deleted keeps its profile record,
// so a retry still has the reference instead of orphaning the value.
func TestDataProfileDeleteAndPurgeKeepRecordsOnSecretFailure(t *testing.T) {
	ctx := context.Background()
	clock := func() time.Time {
		return time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)
	}
	profiles := NewMemoryDataProfileStore()
	secrets := &failingSecretDelete{MemoryDataProfileSecrets: NewMemoryDataProfileSecrets()}
	next := 0
	host := NewDataProviderHost(DataHostOptions{
		Now: clock, Profiles: profiles, Secrets: secrets,
		NewProfileID: func() string {
			next++
			return "profile-" + strconv.Itoa(next)
		},
	})
	t.Cleanup(host.Close)
	owner := PluginRef{ID: profileServiceOwner, Version: "1.0.0", Source: domainplugin.SourceLocalFile}
	if _, err := host.Register(profileServiceFiber, owner,
		profileServiceContribution(), domainplugin.DataModeFull, profileServiceInvoker{}); err != nil {
		t.Fatalf("register provider: %v", err)
	}
	profile, err := host.SaveProfile(ctx, "", profileServiceDraft())
	if err != nil {
		t.Fatalf("save profile: %v", err)
	}

	secrets.setFail(true)
	if err := host.DeleteProfile(ctx, profile.ID); err == nil {
		t.Fatal("delete reported success while a secret removal failed")
	}
	if _, err := profiles.Get(ctx, profile.ID); err != nil {
		t.Fatalf("delete removed the record after a secret failure: %v", err)
	}
	if purged, err := host.PurgeProviderProfiles(ctx, profileServiceOwner); err == nil || purged != 0 {
		t.Fatalf("purge with a failing secret store = %d, %v; want 0, error", purged, err)
	}
	if _, err := profiles.Get(ctx, profile.ID); err != nil {
		t.Fatalf("purge removed the record after a secret failure: %v", err)
	}

	secrets.setFail(false)
	purged, err := host.PurgeProviderProfiles(ctx, profileServiceOwner)
	if err != nil || purged != 1 {
		t.Fatalf("retried purge = %d, %v; want 1, nil", purged, err)
	}
	if _, err := profiles.Get(ctx, profile.ID); !errors.Is(err, ErrDataProfileNotFound) {
		t.Fatalf("profile after purge = %v, want not found", err)
	}
	for _, ref := range profile.SecretRefs {
		if _, err := secrets.Get(ctx, ref); !errors.Is(err, ErrDataSecretNotFound) {
			t.Fatalf("secret %q after purge = %v, want not found", ref, err)
		}
	}
}
