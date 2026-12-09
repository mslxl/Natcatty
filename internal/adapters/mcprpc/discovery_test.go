package mcprpc

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDiscoveryRoundTripsAndFillsDefaults(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "external-mcp", "discovery.json")
	written, err := WriteDiscovery(path, Discovery{
		AppVersion: "0.2.10",
		Port:       45678,
		Token:      "secret-token",
		PID:        1234,
	})
	if err != nil {
		t.Fatalf("write discovery: %v", err)
	}
	if written.Host != "127.0.0.1" || written.Version != 1 ||
		written.PermissionMode != "confirm" || written.ChatSessionID != ExternalScope {
		t.Fatalf("written defaults = %+v", written)
	}
	read, err := ReadDiscovery(path)
	if err != nil {
		t.Fatalf("read discovery: %v", err)
	}
	if read.Port != 45678 || read.Token != "secret-token" || read.PID != 1234 {
		t.Fatalf("read = %+v", read)
	}
	if read.Host != "127.0.0.1" || read.ChatSessionID != ExternalScope {
		t.Fatalf("read defaults = %+v", read)
	}
	// The release version and the file-format version stay separate.
	if read.AppVersion != "0.2.10" || read.Version != 1 {
		t.Fatalf("versions = app %q, file %d", read.AppVersion, read.Version)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("discovery mode = %o, want 600", info.Mode().Perm())
		}
	}
}

func TestDiscoveryRejectsMissingPortOrToken(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"no-token": `{"port": 1234}`,
		"no-port":  `{"token": "abc"}`,
		"bad-json": `{`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(dir, name+".json")
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := ReadDiscovery(path); err == nil {
				t.Fatal("invalid discovery was accepted")
			}
		})
	}
	if _, err := ReadDiscovery(filepath.Join(dir, "missing.json")); err == nil {
		t.Fatal("missing discovery was accepted")
	}
}

// An app built before appVersion existed writes no such field; the file must
// still load, with an empty version meaning "no version to compare".
func TestDiscoveryToleratesAMissingAppVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "discovery.json")
	body := `{"version": 1, "host": "127.0.0.1", "port": 4321, "token": "abc"}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	discovery, err := ReadDiscovery(path)
	if err != nil {
		t.Fatalf("read discovery: %v", err)
	}
	if discovery.AppVersion != "" {
		t.Fatalf("AppVersion = %q, want empty", discovery.AppVersion)
	}
	if discovery.Version != 1 {
		t.Fatalf("Version = %d, want the file-format version 1", discovery.Version)
	}
}

func TestDiscoveryPathHonorsTheEnvironmentOverride(t *testing.T) {
	t.Setenv(EnvDiscoveryFile, filepath.Join("somewhere", "custom.json"))
	path, err := ResolveDiscoveryPath()
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if path != filepath.Join("somewhere", "custom.json") {
		t.Fatalf("path = %q", path)
	}
}

func TestDefaultDiscoveryPathUsesTheAppDataDirectory(t *testing.T) {
	t.Setenv(EnvDiscoveryFile, "")
	path, err := DefaultDiscoveryPath()
	if err != nil {
		t.Fatalf("default path: %v", err)
	}
	if !strings.HasSuffix(filepath.ToSlash(path), "external-mcp/discovery.json") {
		t.Fatalf("path = %q, want an external-mcp/discovery.json suffix", path)
	}
	if !strings.Contains(path, "Natcatty") {
		t.Fatalf("path = %q, want the MyGo application directory name", path)
	}
}

func TestRemoveDiscoveryOnlyRemovesTheFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "discovery.json")
	if _, err := WriteDiscovery(path, Discovery{Port: 1, Token: "t"}); err != nil {
		t.Fatal(err)
	}
	if err := RemoveDiscovery(path); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("file still exists: %v", err)
	}
	// Removing an already-absent file is not an error.
	if err := RemoveDiscovery(path); err != nil {
		t.Fatalf("second remove: %v", err)
	}
}

func TestDefaultDiscoveryPathCoversEveryPlatform(t *testing.T) {
	home := filepath.FromSlash("/home/tester")
	env := func(values map[string]string) func(string) string {
		return func(key string) string { return values[key] }
	}
	cases := []struct {
		name   string
		goos   string
		getenv func(string) string
		want   string
	}{
		{
			name:   "macos",
			goos:   "darwin",
			getenv: env(nil),
			want: filepath.Join(home, "Library", "Application Support", "Natcatty",
				"external-mcp", "discovery.json"),
		},
		{
			name:   "windows-appdata",
			goos:   "windows",
			getenv: env(map[string]string{"APPDATA": filepath.FromSlash("C:/Users/tester/AppData/Roaming")}),
			want: filepath.Join(filepath.FromSlash("C:/Users/tester/AppData/Roaming"),
				"Natcatty", "external-mcp", "discovery.json"),
		},
		{
			name:   "windows-home-fallback",
			goos:   "windows",
			getenv: env(nil),
			want: filepath.Join(home, "AppData", "Roaming", "Natcatty",
				"external-mcp", "discovery.json"),
		},
		{
			name:   "linux-xdg",
			goos:   "linux",
			getenv: env(map[string]string{"XDG_CONFIG_HOME": filepath.FromSlash("/home/tester/.config-xdg")}),
			want: filepath.Join(filepath.FromSlash("/home/tester/.config-xdg"),
				"Natcatty", "external-mcp", "discovery.json"),
		},
		{
			name:   "linux-home-fallback",
			goos:   "linux",
			getenv: env(nil),
			want: filepath.Join(home, ".config", "Natcatty",
				"external-mcp", "discovery.json"),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := defaultDiscoveryPathFor(tc.goos, home, tc.getenv)
			if err != nil {
				t.Fatalf("resolve %s: %v", tc.goos, err)
			}
			if got != tc.want {
				t.Fatalf("path = %q, want %q", got, tc.want)
			}
		})
	}

	// Windows needs APPDATA or a home directory; with neither there is no
	// per-user location to invent.
	if _, err := defaultDiscoveryPathFor("windows", "", env(nil)); err == nil {
		t.Fatal("windows without APPDATA or a home directory resolved a path")
	}
}

func TestWriteDiscoveryValidatesPortAndToken(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "discovery.json")
	for name, discovery := range map[string]Discovery{
		"port-zero":   {Port: 0, Token: "t"},
		"port-high":   {Port: 70000, Token: "t"},
		"empty-token": {Port: 1234, Token: "  "},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := WriteDiscovery(path, discovery); err == nil {
				t.Fatal("invalid discovery was written")
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("invalid discovery created a file: %v", err)
			}
		})
	}
}

func TestWriteDiscoveryReportsIOFailures(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteDiscovery(filepath.Join(blocker, "nested", "discovery.json"),
		Discovery{Port: 1, Token: "t"}); err == nil {
		t.Fatal("writing beneath a regular file succeeded")
	}

	directory := filepath.Join(dir, "a-directory")
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteDiscovery(directory, Discovery{Port: 1, Token: "t"}); err == nil {
		t.Fatal("writing over a directory succeeded")
	}
}
