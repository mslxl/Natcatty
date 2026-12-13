package pluginpackage_test

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/mslxl/natcatty/adapters/pluginpackage"
)

func workerDigest(data string) string {
	sum := sha256.Sum256([]byte(data))
	return hex.EncodeToString(sum[:])
}

func workerFiles(asset, digest string) map[string][]byte {
	return map[string][]byte{
		"plugin.toml":                      []byte("manifest"),
		"remote-worker/worker-linux-amd64": []byte(asset),
		"remote-worker/digests.txt":        []byte("amd64=" + digest + "\n"),
		"remote-worker/README.md":          []byte("docs"),
	}
}

func TestValidateWorkerFilesAcceptsARecordedAsset(t *testing.T) {
	digest := workerDigest("worker-bytes")
	files := workerFiles("worker-bytes", digest)
	workers, err := pluginpackage.ValidateWorkerFiles(files)
	if err != nil {
		t.Fatalf("ValidateWorkerFiles: %v", err)
	}
	if len(workers) != 1 {
		t.Fatalf("workers = %+v", workers)
	}
	if workers[0].Arch != "amd64" ||
		workers[0].Path != "remote-worker/worker-linux-amd64" ||
		workers[0].SHA256 != digest {
		t.Fatalf("worker = %+v", workers[0])
	}
}

func TestValidateWorkerFilesAcceptsNoWorkerDirectory(t *testing.T) {
	workers, err := pluginpackage.ValidateWorkerFiles(map[string][]byte{
		"plugin.toml": []byte("manifest"),
	})
	if err != nil || workers != nil {
		t.Fatalf("no worker directory = %+v, %v", workers, err)
	}
}

func TestValidateWorkerFilesFailsClosed(t *testing.T) {
	digest := workerDigest("worker-bytes")
	cases := map[string]func(map[string][]byte){
		"missing digest record": func(files map[string][]byte) {
			delete(files, "remote-worker/digests.txt")
		},
		"missing asset": func(files map[string][]byte) {
			delete(files, "remote-worker/worker-linux-amd64")
		},
		"altered asset": func(files map[string][]byte) {
			files["remote-worker/worker-linux-amd64"] = []byte("tampered")
		},
		"undeclared asset": func(files map[string][]byte) {
			files["remote-worker/worker-linux-arm64"] = []byte("arm")
		},
		"malformed line": func(files map[string][]byte) {
			files["remote-worker/digests.txt"] = []byte("amd64\n")
		},
		"invalid digest": func(files map[string][]byte) {
			files["remote-worker/digests.txt"] = []byte("amd64=not-hex\n")
		},
		"duplicate architecture": func(files map[string][]byte) {
			files["remote-worker/digests.txt"] = []byte("amd64=" + digest + "\namd64=" + digest + "\n")
		},
		"ambiguous asset": func(files map[string][]byte) {
			files["remote-worker/second-linux-amd64"] = []byte("worker-bytes")
		},
		"nested asset": func(files map[string][]byte) {
			files["remote-worker/nested/worker-linux-amd64"] = []byte("worker-bytes")
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			files := workerFiles("worker-bytes", digest)
			mutate(files)
			if _, err := pluginpackage.ValidateWorkerFiles(files); err == nil {
				t.Fatalf("%s passed validation", name)
			}
		})
	}
}

func TestValidateWorkerFilesRequiresTheDigestToMatchTheAssetName(t *testing.T) {
	digest := workerDigest("worker-bytes")
	files := workerFiles("worker-bytes", digest)
	files["remote-worker/digests.txt"] = []byte("arm64=" + digest + "\n")
	_, err := pluginpackage.ValidateWorkerFiles(files)
	if err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("architecture with no asset = %v", err)
	}
}
