package pluginpackage

// Optional worker assets. A package may ship binaries it uploads to a remote
// host at run time. Those bytes are package data like any other file, but a
// release must prove the shipped asset is the one the package records: the
// package carries a digest record beside the assets, and an artifact check
// compares them without executing anything.
//
// The convention is generic: any package with a remote-worker/ directory must
// carry remote-worker/digests.txt with one "<arch>=<sha256>" line per asset.
// Each line maps to exactly one sibling file whose base name ends in "-<arch>".
// Documentation files are allowed and need no line.

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strings"
)

const (
	// WorkerDirectory is the optional package-relative directory of worker
	// assets uploaded at run time.
	WorkerDirectory = "remote-worker"
	// WorkerDigestsFile names the digest record inside WorkerDirectory.
	WorkerDigestsFile = "digests.txt"
)

// WorkerAsset is one verified worker asset of a package.
type WorkerAsset struct {
	Arch   string
	Path   string // package-relative, forward slashes
	SHA256 string
}

// ValidateWorkerAssets reads an unpacked package and verifies its optional
// worker assets. A package with no worker directory returns nothing and no
// error.
func ValidateWorkerAssets(directory string) ([]WorkerAsset, error) {
	files, _, err := readDirectory(directory)
	if err != nil {
		return nil, err
	}
	return ValidateWorkerFiles(files)
}

// ValidateWorkerFiles verifies the worker assets in an already-read package
// file set. Paths are package-relative and use forward slashes.
func ValidateWorkerFiles(files map[string][]byte) ([]WorkerAsset, error) {
	prefix := WorkerDirectory + "/"
	digestsKey := prefix + WorkerDigestsFile

	var assets []string
	for name := range files {
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		rest := strings.TrimPrefix(name, prefix)
		if rest == "" || strings.Contains(rest, "/") {
			return nil, invalidPackage(name,
				"worker assets must sit directly under %s/", WorkerDirectory)
		}
		if name == digestsKey {
			continue
		}
		// Documentation is not an uploadable asset and needs no digest line.
		if strings.HasSuffix(strings.ToLower(name), ".md") {
			continue
		}
		assets = append(assets, name)
	}
	if len(assets) == 0 {
		if _, ok := files[digestsKey]; ok {
			return nil, invalidPackage(digestsKey,
				"worker digest record has no matching assets")
		}
		return nil, nil
	}
	sort.Strings(assets)

	record, ok := files[digestsKey]
	if !ok {
		return nil, invalidPackage(digestsKey, "worker digest record is missing")
	}
	declared, err := parseWorkerDigests(digestsKey, record)
	if err != nil {
		return nil, err
	}

	claimed := make(map[string]bool, len(declared))
	workers := make([]WorkerAsset, 0, len(declared))
	for _, arch := range sortedKeys(declared) {
		want := declared[arch]
		var matches []string
		for _, asset := range assets {
			base := asset[len(prefix):]
			if base == arch || strings.HasSuffix(base, "-"+arch) {
				matches = append(matches, asset)
			}
		}
		if len(matches) == 0 {
			return nil, invalidPackage(prefix,
				"worker asset for %q is missing", arch)
		}
		if len(matches) > 1 {
			return nil, invalidPackage(prefix,
				"worker assets %v are ambiguous for %q", matches, arch)
		}
		asset := matches[0]
		sum := sha256.Sum256(files[asset])
		got := hex.EncodeToString(sum[:])
		if got != want {
			return nil, invalidPackage(asset,
				"sha256 is %s, recorded %s", got, want)
		}
		claimed[asset] = true
		workers = append(workers, WorkerAsset{Arch: arch, Path: asset, SHA256: got})
	}
	for _, asset := range assets {
		if !claimed[asset] {
			return nil, invalidPackage(asset,
				"worker asset is not recorded in %s", digestsKey)
		}
	}
	return workers, nil
}

// parseWorkerDigests decodes "<arch>=<sha256>" lines. Blank lines and lines
// starting with "#" are ignored.
func parseWorkerDigests(path string, data []byte) (map[string]string, error) {
	declared := make(map[string]string)
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		arch, digest, ok := strings.Cut(line, "=")
		if !ok {
			return nil, invalidPackage(path, "line %q is not <arch>=<sha256>", line)
		}
		arch = strings.TrimSpace(arch)
		digest = strings.ToLower(strings.TrimSpace(digest))
		if arch == "" {
			return nil, invalidPackage(path, "line %q has no architecture", line)
		}
		if strings.ContainsAny(arch, "/\\ ") {
			return nil, invalidPackage(path, "architecture %q is not a token", arch)
		}
		decoded, err := hex.DecodeString(digest)
		if err != nil || len(decoded) != sha256.Size {
			return nil, invalidPackage(path, "architecture %q has no valid sha256", arch)
		}
		if previous, duplicate := declared[arch]; duplicate {
			return nil, invalidPackage(path,
				"architecture %q is recorded twice (%s and %s)", arch, previous, digest)
		}
		declared[arch] = digest
	}
	if len(declared) == 0 {
		return nil, invalidPackage(path, "worker digest record lists no assets")
	}
	return declared, nil
}

func sortedKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
