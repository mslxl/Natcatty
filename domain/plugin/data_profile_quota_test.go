package plugin

import (
	"errors"
	"fmt"
	"testing"
)

// TestManifestDataProviderQuotaBoundary pins the raised generic quota: a
// manifest may declare sixteen data providers and the seventeenth is rejected.
func TestManifestDataProviderQuotaBoundary(t *testing.T) {
	if MaxDataProviders != 16 {
		t.Fatalf("MaxDataProviders = %d, want 16", MaxDataProviders)
	}
	build := func(count int) Manifest {
		manifest := validManifest()
		manifest.Permissions.Required = []string{string(PermissionProviderData)}
		manifest.Permissions.Scopes = map[string]Scope{
			string(PermissionProviderData): {
				Provider: manifest.ID, Access: string(DataModeFull),
			},
		}
		providers := make([]DataProvider, 0, count)
		for index := 0; index < count; index++ {
			providers = append(providers, DataProvider{
				ID:   fmt.Sprintf("provider%d", index),
				Name: "Provider",
				Capabilities: DataCapabilities{
					Family: DataFamilyTabular,
				},
			})
		}
		manifest.Contributions.DataProviders = providers
		return manifest
	}
	tests := []struct {
		name    string
		count   int
		wantErr bool
	}{
		{"fifteen providers", 15, false},
		{"sixteen providers", 16, false},
		{"seventeen providers", 17, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := build(test.count).Validate()
			if !test.wantErr {
				if err != nil {
					t.Fatalf("Validate: %v", err)
				}
				return
			}
			var validation *ValidationError
			if !errors.As(err, &validation) {
				t.Fatalf("error = %v, want a validation error", err)
			}
			if validation.Field != "contributions.data_providers" {
				t.Fatalf("field = %q, want contributions.data_providers", validation.Field)
			}
		})
	}
}

// TestDataProfileServiceVocabulary pins the generic permission boundary and the
// deleted event name the owner subscribes to.
func TestDataProfileServiceVocabulary(t *testing.T) {
	if kind, ok := ScopeKindFor(string(PermissionDataProfilesOwn)); !ok || kind != ScopeNone {
		t.Fatalf("data_profiles.own scope = %q, %v; want unscoped", kind, ok)
	}
	if !IsKnownPermission(string(PermissionDataProfilesOwn)) {
		t.Fatal("data_profiles.own is not a known permission")
	}
	if !IsKnownEventType(string(EventDataProfileDeleted)) {
		t.Fatal("data_profiles.deleted is not a known event")
	}
	if string(EventDataProfileDeleted) != "data_profiles.deleted" {
		t.Fatalf("deleted event = %q", EventDataProfileDeleted)
	}
}
