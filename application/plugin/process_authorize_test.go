package plugin_test

import (
	"context"
	"strings"
	"testing"

	appplugin "github.com/mslxl/natcatty/application/plugin"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

// TestDeclaredProgramAuthorizeBindsTheExactArgumentVector proves a declared
// program consent carries the exact absolute program and exact arguments, and
// that a launch with a different vector is not covered by it.
func TestDeclaredProgramAuthorizeBindsTheExactArgumentVector(t *testing.T) {
	consent := &consentStub{decision: domainplugin.ConsentDecision{Allow: true}}
	fixture := newServiceFixture(t, defaultServiceLimits(), func(deps *appplugin.ServiceDeps) {
		deps.Consent = consent
		deps.RemoteProcess = &fakeProcessPort{}
	})
	arguments := []string{"-safe", "-batch", "-noheader", "/srv/app.db"}
	grant, err := fixture.session.HostsProcessAuthorize(context.Background(),
		appplugin.ProcessAuthorizeSpec{
			Host: "host-a", Program: "/usr/bin/sqlite3", Arguments: arguments,
		})
	if err != nil {
		t.Fatalf("HostsProcessAuthorize: %v", err)
	}
	scope := grant.Scope
	if scope.Digest != appplugin.DeclaredProgramDigest ||
		scope.ArgPolicy != domainplugin.ArgPolicyExact ||
		len(scope.Arguments) != len(arguments) || scope.Program != "/usr/bin/sqlite3" {
		t.Fatalf("grant scope = %+v", scope)
	}
	requests := consent.snapshot()
	if len(requests) != 1 {
		t.Fatalf("consent requests = %d, want 1", len(requests))
	}
	details := map[string]string{}
	for _, detail := range requests[0].Details {
		details[detail.Name] = detail.Value
	}
	if details["program"] != "/usr/bin/sqlite3" ||
		details["arguments"] != "-safe -batch -noheader /srv/app.db" {
		t.Fatalf("consent details = %#v", details)
	}

	handle, err := fixture.session.HostsProcessLaunch(context.Background(),
		appplugin.ProcessLaunchSpec{Host: "host-a", Program: "/usr/bin/sqlite3", Arguments: arguments})
	if err != nil {
		t.Fatalf("launch with the consented vector: %v", err)
	}
	if err := fixture.session.HostsProcessClose(handle); err != nil {
		t.Fatalf("close: %v", err)
	}

	changed := append([]string(nil), arguments...)
	changed[len(changed)-1] = "/srv/other.db"
	_, err = fixture.session.HostsProcessLaunch(context.Background(),
		appplugin.ProcessLaunchSpec{Host: "host-a", Program: "/usr/bin/sqlite3", Arguments: changed})
	if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeConsentRequired {
		t.Fatalf("changed-argument launch code = %q, want consent-required", code)
	}
}

// TestDeclaredProgramAuthorizeRejectsMalformedDescriptors proves the authorize
// branch requires an absolute clean program and an exact argument policy.
func TestDeclaredProgramAuthorizeRejectsMalformedDescriptors(t *testing.T) {
	cases := []struct {
		name    string
		program string
		policy  string
	}{
		{name: "relative", program: "usr/bin/sqlite3"},
		{name: "parent", program: "/usr/../bin/sqlite3"},
		{name: "glob", program: "/usr/bin/sqlite*"},
		{name: "blanket any", program: "/usr/bin/sqlite3", policy: domainplugin.ArgPolicyAny},
		{name: "prefix", program: "/usr/bin/sqlite3", policy: domainplugin.ArgPolicyPrefix},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			consent := &consentStub{decision: domainplugin.ConsentDecision{Allow: true}}
			fixture := newServiceFixture(t, defaultServiceLimits(), func(deps *appplugin.ServiceDeps) {
				deps.Consent = consent
			})
			_, err := fixture.session.HostsProcessAuthorize(context.Background(),
				appplugin.ProcessAuthorizeSpec{
					Host: "host-a", Program: testCase.program, ArgPolicy: testCase.policy,
				})
			if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeInvalid {
				t.Fatalf("code = %q, want invalid", code)
			}
			if requests := consent.snapshot(); len(requests) != 0 {
				t.Fatalf("a malformed descriptor prompted consent: %+v", requests[0])
			}
		})
	}
}

// TestDigestBoundAssetAuthorizeRejectsAnyPolicy proves a package asset is also
// bound to its exact argument vector. A digest alone must not license a
// different launch argument list under the user's consent.
func TestDigestBoundAssetAuthorizeRejectsAnyPolicy(t *testing.T) {
	for _, policy := range []string{
		domainplugin.ArgPolicyAny,
		domainplugin.ArgPolicyPrefix,
	} {
		t.Run(policy, func(t *testing.T) {
			consent := &consentStub{decision: domainplugin.ConsentDecision{Allow: true}}
			fixture := newServiceFixture(t, defaultServiceLimits(), func(deps *appplugin.ServiceDeps) {
				deps.Consent = consent
			})
			_, err := fixture.session.HostsProcessAuthorize(context.Background(),
				appplugin.ProcessAuthorizeSpec{
					Host:      "host-a",
					Program:   processTestAsset,
					Digest:    strings.Repeat("a", 64),
					ArgPolicy: policy,
				})
			if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeInvalid {
				t.Fatalf("code = %q, want invalid", code)
			}
			if requests := consent.snapshot(); len(requests) != 0 {
				t.Fatalf("an any-argument asset prompted consent: %+v", requests[0])
			}
		})
	}
}

// TestProcessAuthorizeDenialAddsNoGrant proves a denied consent is a typed
// denial and stores no grant, so the data path cannot fall through.
func TestProcessAuthorizeDenialAddsNoGrant(t *testing.T) {
	consent := &consentStub{decision: domainplugin.ConsentDecision{Allow: false}}
	fixture := newServiceFixture(t, defaultServiceLimits(), func(deps *appplugin.ServiceDeps) {
		deps.Consent = consent
	})
	_, err := fixture.session.HostsProcessAuthorize(context.Background(),
		appplugin.ProcessAuthorizeSpec{
			Host: "host-a", Program: "/usr/bin/sqlite3", Arguments: []string{"-safe"},
		})
	if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeDenied {
		t.Fatalf("denied authorize code = %q, want denied", code)
	}
	if grants := fixture.authority.GrantsFor(appplugin.SubjectForRef(fixture.ref),
		domainplugin.PermissionHostsProcess); len(grants) != 0 {
		t.Fatalf("a denied consent stored %d grants", len(grants))
	}
}

// TestRemoteAuthorizeConsentShowsTheExactResource proves files.remote_authorize
// asks for one exact Host, path, and access pair and returns a covering grant.
func TestRemoteAuthorizeConsentShowsTheExactResource(t *testing.T) {
	consent := &consentStub{decision: domainplugin.ConsentDecision{Allow: true}}
	fixture := newServiceFixture(t, defaultServiceLimits(), func(deps *appplugin.ServiceDeps) {
		deps.Consent = consent
	})
	grant, err := fixture.session.RemoteAuthorize(context.Background(),
		domainplugin.PermissionFilesRemoteRead, "host-a", "/srv/app.db")
	if err != nil {
		t.Fatalf("RemoteAuthorize: %v", err)
	}
	if grant.Permission != domainplugin.PermissionFilesRemoteRead ||
		grant.Scope.Kind != domainplugin.ScopeRemoteFiles ||
		grant.Scope.Host != "host-a" || grant.Scope.Path != "/srv/app.db" ||
		grant.Scope.Access != domainplugin.FileAccessRead || !grant.Scope.Exact {
		t.Fatalf("grant = %+v", grant)
	}
	requests := consent.snapshot()
	if len(requests) != 1 || requests[0].Scope.Path != "/srv/app.db" {
		t.Fatalf("consent requests = %+v", requests)
	}
	if _, err := fixture.session.RemoteAuthorize(context.Background(),
		domainplugin.PermissionFilesRemoteRead, "", "/srv/app.db"); err == nil {
		t.Fatal("an empty Host was authorized")
	}
}
