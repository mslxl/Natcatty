package plugin

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestConfinedPluginDirRejectsSymlinkEscapes(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "inside.txt"), []byte("inside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "ui"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "ui", "page.html"), []byte("<html></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(root, "absolute.txt")); err != nil {
		t.Fatal(err)
	}
	relativeTarget, err := filepath.Rel(root, secret)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(relativeTarget, filepath.Join(root, "relative.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("ui", "page.html"),
		filepath.Join(root, "inside-link.html")); err != nil {
		t.Fatal(err)
	}

	files := confinedPluginDir(root)
	if data, err := fs.ReadFile(files, "inside.txt"); err != nil || string(data) != "inside" {
		t.Fatalf("read inside file = %q, %v", data, err)
	}
	// A symlink that stays inside the package is still usable.
	if data, err := fs.ReadFile(files, "inside-link.html"); err != nil ||
		string(data) != "<html></html>" {
		t.Fatalf("read inside symlink = %q, %v", data, err)
	}
	for _, name := range []string{"absolute.txt", "relative.txt"} {
		if data, err := fs.ReadFile(files, name); err == nil {
			t.Fatalf("symlink %q escaped the package and read %q", name, data)
		}
	}
	if _, err := fs.Stat(files, "ui"); err != nil {
		t.Fatalf("stat a real directory inside the package: %v", err)
	}
}
