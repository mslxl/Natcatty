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
