package plugin

import (
	"runtime"
	"testing"
)

func networkScope(host string, ports []int, viaHost string, alpn ...string) Scope {
	return Scope{
		Kind: ScopeNetwork, Host: host, Ports: ports,
		Protocol: NetworkProtocolTCP, ViaHost: viaHost, ALPN: alpn,
	}
}

func TestNetworkCoversRequiresAnExactViaHost(t *testing.T) {
	direct := networkScope("db.example", []int{5432}, "")
	viaJump := networkScope("db.example", []int{5432}, "jump")
	viaOther := networkScope("db.example", []int{5432}, "other")

	if !direct.Covers(direct) {
		t.Fatal("a direct grant did not cover a direct request")
	}
	if direct.Covers(viaJump) {
		t.Fatal("a direct grant was silently reused through another Host")
	}
	if viaJump.Covers(direct) {
		t.Fatal("a via-Host grant was silently reused for a direct request")
	}
	if !viaJump.Covers(viaJump) {
		t.Fatal("a via-Host grant did not cover its own exact route")
	}
	if viaJump.Covers(viaOther) {
		t.Fatal("a via-Host grant covered a different Host")
	}
}

func TestNetworkCoversTreatsAnEmptyALPNSetAsExact(t *testing.T) {
	noALPN := networkScope("svc.example", []int{443}, "")
	onlyH2 := networkScope("svc.example", []int{443}, "", "h2")
	both := networkScope("svc.example", []int{443}, "", "h2", "http/1.1")

	if !noALPN.Covers(noALPN) {
		t.Fatal("an unconstrained ALPN grant did not cover an empty ALPN request")
	}
	if noALPN.Covers(onlyH2) {
		t.Fatal("an empty granted ALPN set covered a request that offers h2")
	}
	if onlyH2.Covers(noALPN) {
		t.Fatal("a constrained ALPN grant covered a request with no ALPN")
	}
	if !onlyH2.Covers(onlyH2) {
		t.Fatal("a granted ALPN did not cover the same ALPN request")
	}
	if !both.Covers(onlyH2) {
		t.Fatal("a granted ALPN set did not cover a request offering a subset")
	}
	if onlyH2.Covers(both) {
		t.Fatal("a granted ALPN set covered a request offering an unlisted protocol")
	}
}

func TestNetworkCoversRequiresTheExactServerName(t *testing.T) {
	defaultName := Scope{
		Kind: ScopeNetwork, Host: "db.example", Ports: []int{5432},
		Protocol: NetworkProtocolStartTLS, TLS: TLSPolicyVerify,
	}
	override := defaultName
	override.ServerName = "db-alias.example"
	sameOverride := override
	otherName := override
	otherName.ServerName = "other.example"
	explicitDefault := defaultName
	explicitDefault.ServerName = "db.example"

	if !defaultName.Covers(defaultName) {
		t.Fatal("a grant without SNI did not cover its own endpoint")
	}
	if !defaultName.Covers(explicitDefault) {
		t.Fatal("an omitted SNI did not mean the endpoint Host")
	}
	if defaultName.Covers(override) {
		t.Fatal("a grant for the endpoint Host covered a different SNI")
	}
	if override.Covers(defaultName) {
		t.Fatal("an SNI override was reused for the endpoint Host")
	}
	if !override.Covers(sameOverride) {
		t.Fatal("an SNI grant did not cover its exact SNI")
	}
	if override.Covers(otherName) {
		t.Fatal("an SNI grant covered a different server name")
	}
}

func TestNetworkScopeRejectsTLSFieldsOnPlaintext(t *testing.T) {
	scope := Scope{
		Kind: ScopeNetwork, Host: "db.example", Ports: []int{5432},
		Protocol: NetworkProtocolTCP, ServerName: "db.example",
	}
	if err := scope.Validate(); err == nil {
		t.Fatal("a tcp scope declared a TLS server name")
	}
	scope.ServerName = ""
	scope.TLS = TLSPolicyVerify
	if err := scope.Validate(); err == nil {
		t.Fatal("a tcp scope declared a TLS policy")
	}
}

func TestFilePathCoversUsesPlatformSeparatorSemantics(t *testing.T) {
	directory := Scope{
		Kind: ScopeFiles, Path: "/tmp/a/b", Access: FileAccessRead,
	}
	backslashPath := Scope{
		Kind: ScopeFiles, Path: `/tmp/a\b`, Access: FileAccessRead,
	}
	child := Scope{
		Kind: ScopeFiles, Path: "/tmp/a/b/file.txt", Access: FileAccessRead,
	}

	if runtime.GOOS == "windows" {
		if !directory.Covers(backslashPath) {
			t.Fatal("Windows did not treat a backslash as a separator")
		}
		return
	}
	if directory.Covers(backslashPath) {
		t.Fatal("/tmp/a/b covered /tmp/a\\b on a platform where backslash is a filename character")
	}
	if backslashPath.Covers(directory) {
		t.Fatal("/tmp/a\\b covered /tmp/a/b on a platform where backslash is a filename character")
	}
	if !directory.Covers(child) {
		t.Fatal("a directory grant did not cover a child path")
	}
	exact := Scope{
		Kind: ScopeFiles, Path: "/tmp/a/b", Exact: true, Access: FileAccessRead,
	}
	if exact.Covers(child) {
		t.Fatal("an exact file grant covered a child path")
	}
}

func TestServiceScopeMatchesConcreteAndRangeVersions(t *testing.T) {
	service := "plugin.acme.db.query"
	grant := Scope{
		Kind: ScopeServices, Service: service, Access: ServiceAccessRead, Version: "^1.0",
	}
	cases := []struct {
		name     string
		required Scope
		want     bool
	}{
		{
			name: "concrete version in range",
			required: Scope{
				Kind: ScopeServices, Service: service, Access: ServiceAccessRead, Version: "1.2.0",
			},
			want: true,
		},
		{
			name: "concrete version outside range",
			required: Scope{
				Kind: ScopeServices, Service: service, Access: ServiceAccessRead, Version: "2.0.0",
			},
			want: false,
		},
		{
			name: "identical manifest range",
			required: Scope{
				Kind: ScopeServices, Service: service, Access: ServiceAccessRead, Version: "^1.0",
			},
			want: true,
		},
		{
			name: "manifest range is a subset",
			required: Scope{
				Kind: ScopeServices, Service: service, Access: ServiceAccessRead, Version: "~1.2",
			},
			want: true,
		},
		{
			name: "manifest range is wider",
			required: Scope{
				Kind: ScopeServices, Service: service, Access: ServiceAccessRead, Version: ">=1.0.0",
			},
			want: false,
		},
		{
			name: "read grant rejects write requirement",
			required: Scope{
				Kind: ScopeServices, Service: service, Access: ServiceAccessWrite, Version: "1.2.0",
			},
			want: false,
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if got := grant.Covers(test.required); got != test.want {
				t.Fatalf("Covers = %v, want %v", got, test.want)
			}
		})
	}

	writing := grant
	writing.Access = ServiceAccessWrite
	if !writing.Covers(Scope{
		Kind: ScopeServices, Service: service, Access: ServiceAccessRead, Version: "1.2.0",
	}) {
		t.Fatal("a write grant did not cover a read requirement")
	}
	if !(Scope{
		Kind: ScopeServices, Service: "plugin.acme.db.", Access: ServiceAccessRead, Version: "^1.0",
	}.Covers(Scope{
		Kind: ScopeServices, Service: service, Access: ServiceAccessRead, Version: "1.2.0",
	})) {
		t.Fatal("a namespace-prefix grant did not cover a service in its prefix")
	}
}
