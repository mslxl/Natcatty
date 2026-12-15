package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	adapterplugininstall "github.com/mslxl/natcatty/adapters/plugininstall"
	adapterpluginmanifest "github.com/mslxl/natcatty/adapters/pluginmanifest"
	adapterpluginpackage "github.com/mslxl/natcatty/adapters/pluginpackage"
	adapterwasm "github.com/mslxl/natcatty/adapters/wasm"
	"github.com/mslxl/natcatty/application/command"
	appplugin "github.com/mslxl/natcatty/application/plugin"
	appview "github.com/mslxl/natcatty/application/view"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
	"github.com/mslxl/natcatty/internal/testutil"
)

const notesProfileFixtureID = "natcatty.notes"

func notesProfileManifest(wasmSHA string) string {
	return `manifest_version = 1
id = "natcatty.notes"
name = "Notes Profile Fixture"
version = "1.0.0"
plugin_api = "^0.1"
abi = 1
default_locale = "en"
description = "Host-owned CSP profile fixture."
author = "Natcatty contributors"
license = "GPL-3.0-only"

[wasm]
path = "plugin.wasm"
sha256 = "` + wasmSHA + `"
memory_max_mib = 64
toolchain = "c"

[permissions]
required = ["views", "ui.webview"]

[[contributions.views]]
id = "notes"
title = "Notes"
placements = ["pane"]
instances = "singleton"
surface = "webview"
entry = "ui/index.html"

[[contributions.views]]
id = "other"
title = "Other"
placements = ["pane"]
instances = "singleton"
surface = "webview"
entry = "ui/embed.html"
profile = "rich-markdown"

[[contributions.views]]
id = "notes-sidebar"
title = "Notes"
placements = ["aside"]
instances = "singleton"
context = "global"
surface = "webview"
entry = "ui/index.html"
`
}

func writeNotesProfileFixture(t *testing.T) string {
	t.Helper()
	source := filepath.Join(testutil.ModuleRoot(t), "sdk", "samples", "webview-view")
	directory := t.TempDir()
	write := func(relative string, data []byte) {
		t.Helper()
		target := filepath.Join(directory, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatalf("create %s: %v", relative, err)
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			t.Fatalf("write %s: %v", relative, err)
		}
	}
	copyFile := func(relative string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(source, filepath.FromSlash(relative)))
		if err != nil {
			t.Fatalf("read fixture %s: %v", relative, err)
		}
		write(relative, data)
	}
	copyFile("plugin.wasm")
	copyFile("i18n/en.toml")
	for _, name := range []string{"app.js", "embed.html", "embed.js", "index.html", "style.css"} {
		copyFile("ui/" + name)
	}
	wasm, err := os.ReadFile(filepath.Join(directory, "plugin.wasm"))
	if err != nil {
		t.Fatalf("read fixture wasm: %v", err)
	}
	sum := sha256.Sum256(wasm)
	write("plugin.toml", []byte(notesProfileManifest(hex.EncodeToString(sum[:]))))
	return directory
}

func startNotesProfileFixture(t *testing.T) *sampleRun {
	t.Helper()
	views := appview.NewRegistry()
	t.Cleanup(views.Close)
	surface := newPluginSurface(command.NewRegistry())
	surface.SetViewRegistry(views)
	port := &sampleWebviewPort{}
	manager := appplugin.NewManager(
		adapterwasm.NewRuntime(),
		adapterpluginmanifest.Source{},
		surface,
		adapterpluginpackage.New(adapterwasm.Validator{}),
		adapterplugininstall.Open(t.TempDir()),
		appplugin.WithLocale("en"),
		appplugin.WithWebviewPort(port),
	)
	t.Cleanup(func() { _ = manager.Close(context.Background()) })
	if _, err := manager.LoadDevelopment(context.Background(), writeNotesProfileFixture(t)); err != nil {
		t.Fatalf("LoadDevelopment: %v", err)
	}
	return &sampleRun{
		manager: manager, port: port, views: views, feedback: &sampleFeedback{},
	}
}

func TestNoteWebviewProfileIsSelectedByHostViewIdentity(t *testing.T) {
	run := startNotesProfileFixture(t)
	openWebviewSampleShell(t, run,
		"plugin.natcatty.notes.notes",
		"plugin.natcatty.notes.other",
	)

	notesPage := run.port.pageFor(t, "ui/index.html", false)
	if notesPage.request.Profile != domainplugin.WebviewCSPProfileRichMarkdown {
		t.Fatalf("Note View profile = %q, want %q",
			notesPage.request.Profile, domainplugin.WebviewCSPProfileRichMarkdown)
	}
	otherPage := run.port.pageFor(t, "ui/embed.html", false)
	if otherPage.request.Profile != domainplugin.WebviewCSPProfileStrict {
		t.Fatalf("sibling View profile = %q, want strict", otherPage.request.Profile)
	}

	const origin = "natcatty-plugin://natcatty.notes"
	noteAsset, err := run.manager.Container().ServeWebview(notesProfileFixtureID, origin, "/ui/index.html")
	if err != nil {
		t.Fatalf("ServeWebview(Note entry): %v", err)
	}
	if got := noteAsset.Headers["Content-Security-Policy"]; got != appplugin.WebviewRichMarkdownCSP {
		t.Fatalf("Note entry CSP = %q", got)
	}
	for _, path := range []string{"/ui/embed.html", "/ui/app.js"} {
		asset, err := run.manager.Container().ServeWebview(notesProfileFixtureID, origin, path)
		if err != nil {
			t.Fatalf("ServeWebview(%s): %v", path, err)
		}
		if got := asset.Headers["Content-Security-Policy"]; got != appplugin.WebviewCSP {
			t.Fatalf("%s CSP = %q, want strict", path, got)
		}
	}
}

func TestNoteSidebarWebviewUsesTheReviewedRichMarkdownProfile(t *testing.T) {
	run := startNotesProfileFixture(t)
	openWebviewSampleShellAt(t, run, domainplugin.PlacementAside,
		"plugin.natcatty.notes.notes-sidebar")

	asidePage := run.port.pageFor(t, "ui/index.html", false)
	if asidePage.request.Profile != domainplugin.WebviewCSPProfileRichMarkdown {
		t.Fatalf("Note sidebar View profile = %q, want %q",
			asidePage.request.Profile, domainplugin.WebviewCSPProfileRichMarkdown)
	}
}
