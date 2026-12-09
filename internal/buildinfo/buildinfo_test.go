package buildinfo

import "testing"

// An ordinary test build passes no -X, so it must report the source-build
// default rather than an empty string; an empty version would make the
// helper's mismatch check compare against nothing.
func TestVersionDefaultsToDev(t *testing.T) {
	if Version != "dev" {
		t.Fatalf("Version = %q, want the source-build default %q", Version, "dev")
	}
}
