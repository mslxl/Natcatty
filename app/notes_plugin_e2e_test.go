//go:build !ios && !android

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	adapterplugindirectory "github.com/mslxl/natcatty/adapters/plugindirectory"
	adapterplugininstall "github.com/mslxl/natcatty/adapters/plugininstall"
	adapterpluginmanifest "github.com/mslxl/natcatty/adapters/pluginmanifest"
	adapterpluginpackage "github.com/mslxl/natcatty/adapters/pluginpackage"
	adapterstore "github.com/mslxl/natcatty/adapters/store"
	adapterwasm "github.com/mslxl/natcatty/adapters/wasm"
	"github.com/mslxl/natcatty/application/command"
	appplugin "github.com/mslxl/natcatty/application/plugin"
	appview "github.com/mslxl/natcatty/application/view"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
	"github.com/mslxl/natcatty/internal/pluginstage"
	"github.com/mslxl/natcatty/internal/testutil"
	platformsqlite "github.com/mslxl/natcatty/platform/sqlite"
	shellstate "github.com/mslxl/natcatty/ui/shell/state"
)

func notesPluginPackagesDirectory(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	expected := filepath.Join(root, "plugins.expected.json")
	for _, source := range []string{
		filepath.Join(testutil.ModuleRoot(t), "plugins", "notes"),
		filepath.Join(testutil.ModuleRoot(t), "app", "testdata", "notes-consumer"),
	} {
		if _, err := pluginstage.Stage(pluginstage.Options{
			Source: source, Root: root, Expected: expected,
		}); err != nil {
			t.Fatalf("stage Note package %s: %v", source, err)
		}
	}
	return filepath.Join(root, pluginstage.PluginsDir)
}

func seedLegacyNotes(t *testing.T, path string) {
	t.Helper()
	ctx := context.Background()
	database, err := platformsqlite.Open(ctx, path, platformsqlite.OpenOptions{})
	if err != nil {
		t.Fatalf("open legacy Note database: %v", err)
	}
	for _, statement := range []string{
		`CREATE TABLE vault_notes (
			id TEXT NOT NULL, title TEXT NOT NULL, group_path TEXT NOT NULL,
			order_key INTEGER NOT NULL, created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL, data TEXT NOT NULL)`,
		`CREATE TABLE note_groups (
			path TEXT NOT NULL, order_key INTEGER NOT NULL,
			created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL,
			data TEXT NOT NULL)`,
	} {
		if _, err := database.Execute(ctx, statement); err != nil {
			t.Fatalf("create legacy Note table: %v", err)
		}
	}
	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	millis := created.UnixMilli()
	groupData := fmt.Sprintf(
		`{"path":"ops","orderKey":100,"createdAt":"%s","updatedAt":"%s"}`,
		created.Format(time.RFC3339), created.Format(time.RFC3339))
	if _, err := database.Execute(ctx,
		`INSERT INTO note_groups(path, order_key, created_at, updated_at, data)
		 VALUES (?, ?, ?, ?, ?)`,
		"ops", 100, millis, millis, groupData); err != nil {
		t.Fatalf("seed legacy Note Group: %v", err)
	}
	noteData := fmt.Sprintf(
		`{"id":"legacy-note","title":"Migrated Note","content":"legacy body",`+
			`"group":"ops","orderKey":1000,"createdAt":"%s","updatedAt":"%s"}`,
		created.Format(time.RFC3339), created.Format(time.RFC3339))
	if _, err := database.Execute(ctx,
		`INSERT INTO vault_notes(id, title, group_path, order_key, created_at,
		 updated_at, data) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		"legacy-note", "Migrated Note", "ops", 1000, millis, millis,
		noteData); err != nil {
		t.Fatalf("seed legacy Note: %v", err)
	}
	if err := database.Close(); err != nil {
		t.Fatalf("close legacy Note database: %v", err)
	}
}

func callNoteBridge(t *testing.T, manager *appplugin.Manager,
	ref appplugin.PluginRef, surface *appplugin.WebviewSurface,
	page *sampleWebviewPage, method, payload string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	type result struct {
		payload string
		err     error
	}
	done := make(chan result, 1)
	go func() {
		answer, err := surface.Bridge(ctx, page.Identity(), surface.Origin(),
			method, payload)
		done <- result{payload: answer, err: err}
	}()
	session, ok := manager.Container().NativeUI(ref)
	if !ok {
		t.Fatal("the Note package has no live UI session")
	}
	deadline := time.Now().Add(2 * time.Second)
	for session.PendingEvents() == 0 {
		select {
		case answer := <-done:
			t.Fatalf("Note bridge %s returned before the poll: %v",
				method, answer.err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("the Note bridge request never reached the guest event queue")
		}
		time.Sleep(time.Millisecond)
	}
	if err := manager.Container().PollUI(ctx, ref); err != nil {
		t.Fatalf("poll Note UI: %v", err)
	}
	select {
	case answer := <-done:
		if answer.err != nil {
			t.Fatalf("Note bridge %s: %v", method, answer.err)
		}
		return answer.payload
	case <-ctx.Done():
		t.Fatal("the Note bridge did not answer")
		return ""
	}
}

func TestNotePackageMigratesServesConsumersAndRunsMCP(t *testing.T) {
	ctx := context.Background()
	userData := t.TempDir()
	databasePath := filepath.Join(userData, "natcatty.db")
	seedLegacyNotes(t, databasePath)
	database, err := adapterstore.Open(ctx, databasePath)
	if err != nil {
		t.Fatalf("open app database: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	installStore := adapterplugininstall.Open(userData)
	if err := migrateLegacyNotes(ctx, database, installStore); err != nil {
		t.Fatalf("migrate legacy Notes: %v", err)
	}
	present, err := database.LegacyNotesTablesPresent(ctx)
	if err != nil || present {
		t.Fatalf("legacy Note tables after migration = %v, %v", present, err)
	}

	source := adapterplugindirectory.New(notesPluginPackagesDirectory(t), adapterwasm.Validator{})
	state := appplugin.NewMemoryAppDirectoryStateStore()
	registry := command.NewRegistry()
	surface := newPluginSurface(registry)
	views := appview.NewRegistry()
	t.Cleanup(views.Close)
	surface.SetViewRegistry(views)
	port := &sampleWebviewPort{}
	feedback := &sampleFeedback{}
	var manager *appplugin.Manager
	tools := newMCPPluginTools(func() *appplugin.Manager { return manager })
	manager = appplugin.NewManager(
		adapterwasm.NewRuntime(),
		adapterpluginmanifest.Source{},
		surface,
		adapterpluginpackage.New(adapterwasm.Validator{}),
		installStore,
		appplugin.WithAppDirectory(source, state),
		appplugin.WithMCPToolRegistrar(tools),
		appplugin.WithWebviewPort(port),
		appplugin.WithManagerFeedback(feedback.add),
		appplugin.WithServiceDataDir(installStore.DataDir),
	)
	t.Cleanup(func() { _ = manager.Close(context.Background()) })
	if sections := surface.VaultSections(); len(sections) != 0 {
		t.Fatalf("Vault sections before enable = %+v", sections)
	}

	key := "app-directory/natcatty.notes"
	review, err := manager.Review(ctx, key)
	if err != nil {
		t.Fatalf("review Note plugin: %v", err)
	}
	decisions := make([]domainplugin.PermissionDecision, 0, len(review.Required)+len(review.Optional))
	for _, row := range review.Required {
		decisions = append(decisions, domainplugin.PermissionDecision{
			Permission: row.Permission, Scope: row.Scope, Allow: true,
		})
	}
	for _, row := range review.Optional {
		decisions = append(decisions, domainplugin.PermissionDecision{
			Permission: row.Permission, Scope: row.Scope, Allow: true,
		})
	}
	if err := manager.Enable(ctx, key, decisions); err != nil {
		t.Fatalf("enable Note plugin: %v (decisions=%+v, required=%+v)", err, decisions, review.Required)
	}
	noteRef := appplugin.PluginRef{
		ID: notesPluginID, Source: domainplugin.SourceAppDirectory,
	}
	var section domainplugin.VaultSectionEntry
	for _, candidate := range surface.VaultSections() {
		if candidate.ID == "plugin.natcatty.notes.notes" {
			section = candidate
			break
		}
	}
	if section.Status != domainplugin.VaultSectionActive ||
		section.ViewID != "plugin.natcatty.notes.notes" {
		t.Fatalf("active Note Vault section = %+v", section)
	}
	sidebar, ok := views.Contribution("plugin.natcatty.notes.notes-sidebar")
	if !ok || !sidebar.Allows(domainplugin.PlacementAside) ||
		sidebar.Context != domainplugin.ViewContextGlobal {
		t.Fatalf("Note Terminal sidebar View = %+v, present=%v", sidebar, ok)
	}

	shell := shellstate.NewState(shellstate.WithViews(views,
		func(instance *appview.Instance) (shellstate.Surface, error) {
			return newPluginViewSurface(instance, func() *appplugin.Manager {
				return manager
			}, pluginViewHost{
				Window: func() any { return sampleWebviewTarget{} },
				Poll: pluginViewPoll(func() *appplugin.Manager {
					return manager
				}, instance.ViewID()),
			}, func() {})
		}))
	const terminalTab = "note-terminal-sidebar"
	shell.ToggleFiles(terminalTab, "", "")
	foundSidebar := false
	for _, tool := range shell.SideTools(terminalTab) {
		if tool == shellstate.SideToolID("view:plugin.natcatty.notes.notes-sidebar") {
			foundSidebar = true
			break
		}
	}
	if !foundSidebar {
		t.Fatalf("Terminal side tools = %+v, want Note sidebar View",
			shell.SideTools(terminalTab))
	}
	if _, err := shell.OpenView(appview.OpenRequest{
		ViewID: section.ViewID, Placement: domainplugin.PlacementPage,
	}); err != nil {
		t.Fatalf("open Note Vault section View: %v", err)
	}
	webviews, ok := manager.Container().Webviews(noteRef)
	if !ok {
		t.Fatal("the Note package has no live WebView session")
	}
	var noteSurface *appplugin.WebviewSurface
	for _, candidate := range webviews.Surfaces() {
		if candidate.Entry() == "ui/index.html" {
			noteSurface = candidate
			break
		}
	}
	if noteSurface == nil {
		t.Fatal("the Note Vault section did not open ui/index.html")
	}
	page := port.pageFor(t, "ui/index.html", false)
	listed := callNoteBridge(t, manager, noteRef, noteSurface, page,
		"notes_list", `{"limit":20}`)
	if !strings.Contains(listed, `"ok":true`) ||
		!strings.Contains(listed, `"title":"Migrated Note"`) ||
		!strings.Contains(listed, `"groupPath":"ops"`) {
		t.Fatalf("migrated Note through WebView bridge = %s", listed)
	}

	const consumerID = "acme.notes-consumer"
	consumerKey := "app-directory/" + consumerID
	consumerReview, err := manager.Review(ctx, consumerKey)
	if err != nil {
		t.Fatalf("review Note consumer: %v", err)
	}
	consumerDecisions := make([]domainplugin.PermissionDecision, 0,
		len(consumerReview.Required)+len(consumerReview.Optional))
	for _, row := range consumerReview.Required {
		consumerDecisions = append(consumerDecisions, domainplugin.PermissionDecision{
			Permission: row.Permission, Scope: row.Scope, Allow: true,
		})
	}
	for _, row := range consumerReview.Optional {
		consumerDecisions = append(consumerDecisions, domainplugin.PermissionDecision{
			Permission: row.Permission, Scope: row.Scope, Allow: true,
		})
	}
	if err := manager.Enable(ctx, consumerKey, consumerDecisions); err != nil {
		diagnostics, _ := manager.PluginDiagnostics(consumerKey)
		t.Fatalf("enable Note consumer: %v; diagnostics=%+v", err, diagnostics)
	}
	if err := registry.Dispatch(ctx,
		command.ID("plugin.acme.notes-consumer.selftest")); err != nil {
		t.Fatalf("run Note consumer: %v", err)
	}
	consumerOutput := strings.Join(feedback.snapshot(), "")
	for _, part := range []string{
		"subscribe=", `"code":"ok"`, "create=", "poll=",
		`"event":"note_changed"`, "Consumer Note", "consumer.done",
	} {
		if !strings.Contains(consumerOutput, part) {
			t.Fatalf("Note consumer output does not contain %q:\n%s",
				part, consumerOutput)
		}
	}

	service := false
	for _, provider := range manager.Container().Services() {
		if provider.Service == "plugin.natcatty.notes.api" {
			service = true
			break
		}
	}
	if !service {
		t.Fatal("activated Note package did not publish its Plugin Service")
	}
	for _, name := range []string{"list", "get", "create", "update", "delete", "import"} {
		entry, apiErr := tools.Descriptor(ctx, "plugin.natcatty.notes."+name)
		if apiErr != nil || entry == nil {
			t.Fatalf("Note MCP tool %s is unavailable: %v", name, apiErr)
		}
	}
	entry, apiErr := tools.Descriptor(ctx, "plugin.natcatty.notes.create")
	if apiErr != nil {
		t.Fatalf("resolve Note create: %v", apiErr)
	}
	result, apiErr := tools.Invoke(ctx, entry, map[string]any{
		"title": "From MCP", "content": "body through real plugin", "group": "ops",
	}, nil)
	if apiErr != nil || result.IsError {
		t.Fatalf("Note create through MCP = %+v, %v", result, apiErr)
	}
	encoded := result.StructuredContent
	structured, ok := encoded.(map[string]any)
	if !ok || structured["ok"] != true {
		t.Fatalf("Note create structured result = %#v", encoded)
	}

	entry, apiErr = tools.Descriptor(ctx, "plugin.natcatty.notes.list")
	if apiErr != nil {
		t.Fatalf("resolve Note list: %v", apiErr)
	}
	result, apiErr = tools.Invoke(ctx, entry, map[string]any{
		"query": "real plugin", "group": "ops",
	}, nil)
	listedJSON, _ := json.Marshal(result.StructuredContent)
	if apiErr != nil || result.IsError || !strings.Contains(string(listedJSON), `"From MCP"`) {
		t.Fatalf("Note list through MCP = %+v, %v", result, apiErr)
	}
}
