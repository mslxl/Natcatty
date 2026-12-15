package plugin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestHostContractFixturesMatchTheClosedEnvelopes revalidates committed guest
// fixtures with the generic host's own envelope validators. The fixtures are
// produced by the plugin's real protocol drivers and are checked into the
// plugin package, so a driver that invents a value tag or metadata node kind
// fails here even when the Rust unit suite is not run. Both sides of the ABI
// boundary are exercised without naming any protocol in this package.
func TestHostContractFixturesMatchTheClosedEnvelopes(t *testing.T) {
	paths, err := filepath.Glob("../../plugins/*/testdata/host_contract/*.json")
	if err != nil {
		t.Fatalf("list plugin host-contract fixtures: %v", err)
	}
	if len(paths) == 0 {
		manifests, err := filepath.Glob("../../plugins/*/plugin.toml")
		if err != nil {
			t.Fatalf("list guest plugin manifests: %v", err)
		}
		if len(manifests) == 0 {
			t.Skip("no guest plugin packages in this checkout")
		}
		// Only data-provider packages emit the result and metadata envelopes
		// these fixtures cover; a package without a data provider (such as a
		// Markdown Notes plugin) has nothing to conform to.
		dataProvider := false
		for _, manifest := range manifests {
			data, err := os.ReadFile(manifest)
			if err != nil {
				t.Fatalf("read guest plugin manifest %s: %v", manifest, err)
			}
			if strings.Contains(string(data), "data_providers") {
				dataProvider = true
				break
			}
		}
		if !dataProvider {
			t.Skip("no guest data-provider plugins in this checkout")
		}
		t.Fatal("no plugin host-contract fixtures found")
	}
	var results, metadata int
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Errorf("%s: read: %v", path, err)
			continue
		}
		switch {
		case strings.HasSuffix(path, ".result.json"):
			results++
			var result DataResult
			if err := json.Unmarshal(data, &result); err != nil {
				t.Errorf("%s: decode result envelope: %v", path, err)
				continue
			}
			if err := result.Validate(); err != nil {
				t.Errorf("%s: host rejected the result envelope: %v", path, err)
			}
		case strings.HasSuffix(path, ".metadata.json"):
			metadata++
			var tree DataMetadata
			if err := json.Unmarshal(data, &tree); err != nil {
				t.Errorf("%s: decode metadata envelope: %v", path, err)
				continue
			}
			if err := tree.Validate(); err != nil {
				t.Errorf("%s: host rejected the metadata envelope: %v", path, err)
			}
		default:
			t.Errorf("%s: unknown host-contract fixture suffix", path)
		}
	}
	if results == 0 {
		t.Error("host-contract fixtures contain no result envelope")
	}
	if metadata == 0 {
		t.Error("host-contract fixtures contain no metadata envelope")
	}
}
