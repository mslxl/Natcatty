package plugin_test

import (
	"context"
	"errors"
	"testing"

	appplugin "github.com/mslxl/natcatty/application/plugin"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

// TestManagerPurgeRemovesOwnedDataProfilesOnlyOnConfirmedPurge proves that an
// ordinary uninstall leaves dormant profiles and their secrets untouched, and
// that the separate purge confirmation removes both.
func TestManagerPurgeRemovesOwnedDataProfilesOnlyOnConfirmedPurge(t *testing.T) {
	ctx := context.Background()
	env := newDataEnv(t, domainplugin.DataModeFull, appplugin.DataLimits{})
	profile := env.saveProfile(dataTestDraft())
	refs := make([]string, 0, len(profile.SecretRefs))
	for _, ref := range profile.SecretRefs {
		refs = append(refs, ref)
	}
	if len(refs) == 0 {
		t.Fatal("test profile saved no secret references")
	}

	audit := &recordingAudit{}
	manager, _, validator, _ := managerFixture(t,
		managerManifest("acme.data", nil, nil, nil), nil, nil, audit,
		appplugin.WithManagerDataProviders(env.host))

	record := installForManager(t, manager, validator)
	if err := manager.Uninstall(ctx, record.ID, false); err != nil {
		t.Fatalf("uninstall without purge: %v", err)
	}
	if _, err := env.profiles.Get(ctx, profile.ID); err != nil {
		t.Fatalf("profile did not survive uninstall without purge: %v", err)
	}
	for _, ref := range refs {
		if _, err := env.secrets.Get(ctx, ref); err != nil {
			t.Fatalf("secret %q did not survive uninstall without purge: %v", ref, err)
		}
	}

	record = installForManager(t, manager, validator)
	if err := manager.Uninstall(ctx, record.ID, true); err != nil {
		t.Fatalf("uninstall with purge: %v", err)
	}
	if _, err := env.profiles.Get(ctx, profile.ID); !errors.Is(err, appplugin.ErrDataProfileNotFound) {
		t.Fatalf("profile after confirmed purge = %v, want not found", err)
	}
	for _, ref := range refs {
		if _, err := env.secrets.Get(ctx, ref); !errors.Is(err, appplugin.ErrDataSecretNotFound) {
			t.Fatalf("secret %q after confirmed purge = %v, want not found", ref, err)
		}
	}
	if !env.audit.hasReason("data.profile.purge:ok") {
		t.Fatal("confirmed purge was not audited")
	}
}
