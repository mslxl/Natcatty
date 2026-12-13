package pluginpackage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mslxl/natcatty/adapters/pluginmanifest"
	appplugin "github.com/mslxl/natcatty/application/plugin"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

// DigestFile is the unpacked package's tree digest file. Its content is the
// lowercase hex digest of every shipped file path and file hash, sorted by
// path. It is evidence of the bytes the host will load, not a signature.
const DigestFile = "package.sha256"

// DirectoryPackage is the structural result for one unpacked app-directory
// package. Digest is returned even when validation fails after the tree was
// read, so a changed package can still be compared with its approved digest.
type DirectoryPackage struct {
	Manifest domainplugin.Manifest
	Digest   string
}

// ValidateDirectory validates an unpacked package in place without writing to
// it or executing guest code. It checks the tree limits, symlinks, manifest,
// module hash, module structure, catalogs, optional worker assets, and the
// digest file. Worker assets are part of the same package contract the release
// checks: an altered or unrecorded worker fails discovery as well, so a package
// cannot be enabled on bytes its own digest record does not name.
func ValidateDirectory(ctx context.Context, directory string,
	module appplugin.ModuleValidator) (DirectoryPackage, error) {
	info, err := os.Stat(directory)
	if err != nil {
		return DirectoryPackage{}, fmt.Errorf("plugin package: %w", err)
	}
	if !info.IsDir() {
		return DirectoryPackage{}, invalidPackage("", "%q is not a directory", directory)
	}
	files, digest, err := readDirectory(directory)
	if err != nil {
		return DirectoryPackage{}, err
	}
	result := DirectoryPackage{Digest: digest}
	declared, ok := files[DigestFile]
	if !ok {
		return result, invalidPackage(DigestFile, "digest file is missing")
	}
	want := strings.ToLower(strings.TrimSpace(string(declared)))
	if len(want) != sha256.Size*2 {
		return result, invalidPackage(DigestFile, "digest file is not a sha256 hex digest")
	}
	if _, err := hex.DecodeString(want); err != nil {
		return result, invalidPackage(DigestFile, "digest file is not a sha256 hex digest")
	}
	if want != digest {
		return result, invalidPackage(DigestFile,
			"digest is %s, want %s", digest, want)
	}
	delete(files, DigestFile)

	manifestBytes, ok := files[pluginmanifest.ManifestFile]
	if !ok {
		return result, invalidPackage("", "plugin.toml is missing at the package root")
	}
	manifest, err := pluginmanifest.Decode(strings.NewReader(string(manifestBytes)))
	if err != nil {
		return result, invalidPackage(pluginmanifest.ManifestFile, "%v", err)
	}
	if err := manifest.Validate(); err != nil {
		return result, invalidPackage(pluginmanifest.ManifestFile, "%v", err)
	}
	result.Manifest = manifest
	modulePath := path.Clean(manifest.Wasm.Path)
	moduleBytes, ok := files[modulePath]
	if !ok {
		return result, invalidPackage(modulePath,
			"declared module is missing from the package directory")
	}
	sum := sha256.Sum256(moduleBytes)
	if got := hex.EncodeToString(sum[:]); !strings.EqualFold(got, manifest.Wasm.SHA256) {
		return result, invalidPackage(modulePath,
			"sha256 is %s, want %s", got, strings.ToLower(manifest.Wasm.SHA256))
	}
	if module != nil {
		if err := module.ValidateModule(ctx, moduleBytes,
			manifest.Wasm.EffectiveMemoryMaxBytes()); err != nil {
			return result, invalidPackage(modulePath, "%v", err)
		}
	}
	if err := validateCatalogs(files, manifest); err != nil {
		return result, err
	}
	// Validate the optional remote-worker assets against their digest record.
	// The files are already in memory, so this adds no I/O and keeps runtime
	// discovery and the release checks on one contract.
	if _, err := ValidateWorkerFiles(files); err != nil {
		return result, err
	}
	return result, nil
}

// DirectoryDigest returns the deterministic tree digest without validating or
// executing the package. Release checks use it to compare an artifact with its
// digest file.
func DirectoryDigest(directory string) (string, error) {
	_, digest, err := readDirectory(directory)
	return digest, err
}

// ReadFiles returns every shipped file of an unpacked package and its tree
// digest. Hidden entries are excluded, matching ValidateDirectory.
func ReadFiles(directory string) (map[string][]byte, string, error) {
	return readDirectory(directory)
}

// WriteDirectory writes a validated file set into an empty directory using the
// same path-safety rules as archive extraction, then returns the tree digest.
// Hidden entries are refused: the loader's digest excludes them, so accepting
// one would ship bytes the approval screen never covered. The caller writes
// the digest file after this returns.
func WriteDirectory(directory string, files map[string][]byte) (string, error) {
	names := make([]string, 0, len(files))
	for name := range files {
		if name == DigestFile {
			continue
		}
		if err := checkPathSafety(name); err != nil {
			return "", err
		}
		for _, segment := range strings.Split(name, "/") {
			if strings.HasPrefix(segment, ".") {
				return "", invalidPackage(name,
					"hidden entries are not allowed in a staged package")
			}
		}
		names = append(names, name)
	}
	sort.Strings(names)
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return "", fmt.Errorf("plugin package: create directory %s: %w", directory, err)
	}
	for _, name := range names {
		target := filepath.Join(directory, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return "", fmt.Errorf("plugin package: create directory for %s: %w", name, err)
		}
		if err := writeNewFile(target, files[name]); err != nil {
			return "", err
		}
	}
	return FilesDigest(files), nil
}

// FilesDigest computes the tree digest for a validated file set. The digest
// file itself is not covered, exactly as readDirectory excludes it.
func FilesDigest(files map[string][]byte) string {
	names := make([]string, 0, len(files))
	for name := range files {
		if name == DigestFile {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	hash := sha256.New()
	for _, name := range names {
		sum := sha256.Sum256(files[name])
		fmt.Fprintf(hash, "%s\x00%s\n", name, hex.EncodeToString(sum[:]))
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func writeNewFile(target string, data []byte) error {
	file, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("plugin package: refusing to overwrite %s", target)
	}
	if err != nil {
		return fmt.Errorf("plugin package: create %s: %w", target, err)
	}
	_, writeErr := file.Write(data)
	closeErr := file.Close()
	if writeErr != nil {
		return fmt.Errorf("plugin package: write %s: %w", target, writeErr)
	}
	if closeErr != nil {
		return fmt.Errorf("plugin package: close %s: %w", target, closeErr)
	}
	return nil
}

// readDirectory reads every shipped regular file under directory. Hidden
// entries and the digest file are excluded from the tree digest so an editor
// or packaging tool's metadata cannot change it. Limits match the archive
// validator.
func readDirectory(directory string) (map[string][]byte, string, error) {
	files := make(map[string][]byte)
	var entries []string
	var total int64
	err := filepath.WalkDir(directory, func(current string, entry fs.DirEntry,
		walkErr error) error {
		if walkErr != nil {
			return invalidPackage("", "read package directory: %v", walkErr)
		}
		if current == directory {
			return nil
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		relative, err := filepath.Rel(directory, current)
		if err != nil {
			return invalidPackage("", "resolve package path: %v", err)
		}
		slash := filepath.ToSlash(relative)
		if err := checkPathSafety(slash); err != nil {
			return err
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return invalidPackage(slash, "symbolic links are not allowed")
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return invalidPackage(slash, "stat file: %v", err)
		}
		if !info.Mode().IsRegular() {
			return invalidPackage(slash, "only regular files and directories are allowed")
		}
		if info.Mode().Perm()&0o111 != 0 {
			return invalidPackage(slash, "executable permission bits are not allowed")
		}
		if info.Size() > MaxFileBytes {
			return invalidPackage(slash,
				"file is %d bytes, above the %d byte limit", info.Size(), MaxFileBytes)
		}
		file, err := os.Open(current)
		if err != nil {
			return invalidPackage(slash, "open file: %v", err)
		}
		data, readErr := io.ReadAll(io.LimitReader(file, MaxFileBytes+1))
		closeErr := file.Close()
		if readErr != nil {
			return invalidPackage(slash, "read file: %v", readErr)
		}
		if closeErr != nil {
			return invalidPackage(slash, "close file: %v", closeErr)
		}
		if len(data) > MaxFileBytes {
			return invalidPackage(slash,
				"file exceeds the %d byte limit", MaxFileBytes)
		}
		total += int64(len(data))
		if total > MaxTotalBytes {
			return invalidPackage(slash,
				"uncompressed total exceeds the %d byte limit", MaxTotalBytes)
		}
		files[slash] = data
		entries = append(entries, slash)
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	if len(entries) > MaxEntries {
		return nil, "", invalidPackage("",
			"package has %d entries, above the %d entry limit", len(entries), MaxEntries)
	}
	sort.Strings(entries)
	hash := sha256.New()
	for _, name := range entries {
		if name == DigestFile {
			continue
		}
		sum := sha256.Sum256(files[name])
		fmt.Fprintf(hash, "%s\x00%s\n", name, hex.EncodeToString(sum[:]))
	}
	return files, hex.EncodeToString(hash.Sum(nil)), nil
}
