package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mslxl/natcatty/adapters/store"
	appmcp "github.com/mslxl/natcatty/application/mcp"
	apppreferences "github.com/mslxl/natcatty/application/preferences"
	appsession "github.com/mslxl/natcatty/application/session"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	"github.com/mslxl/natcatty/internal/adapters/mcprpc"
	settingsui "github.com/mslxl/natcatty/ui/settings"
)

// settingsRig is the composition the app itself builds for the external MCP
// Settings surface: a real Session service, the live-Session provider, the
// discovery-backed mode, the preferences service, and the policy clock. Only
// the clock and redraw sink are test seams; the Settings adapter, policy, and
// live scope are the production types.
type settingsRig struct {
	sessions  *appsession.Service
	sessionID string
	live      *mcpLiveSessions
	mode      *mcpModeState
	prefs     *apppreferences.Service
	prefsPath string
	clock     *policyClock
	discovery string
	redraws   *atomic.Int64
	redraw    func()
	signals   chan struct{}
}

func newSettingsRig(t *testing.T) *settingsRig {
	t.Helper()
	ctx := context.Background()
	userData := t.TempDir()

	sessions := appsession.NewService(writeTestFactory{newSSH: newWriteTestTransport})
	t.Cleanup(sessions.CloseAll)
	session, err := sessions.Open(ctx, appsession.StartSpec{
		Kind: appsession.KindSSH, Label: "adapter shell", HostID: "host-1",
		Hostname: "adapter.example", Port: 22, Username: "ops", Cols: 80, Rows: 24,
	})
	if err != nil {
		t.Fatalf("open the Session: %v", err)
	}

	discoveryPath := filepath.Join(userData, "discovery.json")
	if _, err := mcprpc.WriteDiscovery(discoveryPath, mcprpc.Discovery{
		Version: 1, Host: "127.0.0.1", Port: 47123, Token: "settings-token", PID: 42,
		PermissionMode: string(appmcp.ModeConfirm),
	}); err != nil {
		t.Fatalf("write discovery: %v", err)
	}

	redraws := &atomic.Int64{}
	signals := make(chan struct{}, 64)
	redraw := func() {
		redraws.Add(1)
		select {
		case signals <- struct{}{}:
		default:
		}
	}
	live := newMCPLiveSessions(sessions, userData, redraw)

	prefsPath := filepath.Join(userData, "preferences.json")
	prefs := apppreferences.NewService(store.OpenPreferences(prefsPath))
	if err := prefs.Load(ctx); err != nil {
		t.Fatalf("load preferences: %v", err)
	}

	return &settingsRig{
		sessions:  sessions,
		sessionID: string(session.ID()),
		live:      live,
		mode:      newMCPModeState(discoveryPath),
		prefs:     prefs,
		prefsPath: prefsPath,
		clock:     newPolicyClock(),
		discovery: discoveryPath,
		redraws:   redraws,
		redraw:    redraw,
		signals:   signals,
	}
}

// wire builds the policy, adapter, and Settings state exactly as the app does,
// with the supplied launch-time allowlist.
func (r *settingsRig) wire(allowlist []string, allowlistSet bool) (*appmcp.Service, *mcpSettingsController, *settingsui.MCPState) {
	policy := appmcp.NewService(appmcp.Config{
		ForcedChatSessionID: mcprpc.ExternalScope,
		Allowlist:           allowlist,
		AllowlistSet:        allowlistSet,
		Sessions:            r.live,
		Mode:                r.mode.Get,
		Now:                 r.clock.Now,
		Schedule:            func(time.Duration, func()) func() { return func() {} },
		Redraw:              r.redraw,
	})
	controller := &mcpSettingsController{
		policy: policy, mode: r.mode, sessions: r.live, preferences: r.prefs,
	}
	return policy, controller, settingsui.NewMCPState(controller)
}

type settingsAuthorizeResult struct {
	decision appmcp.Decision
	err      error
}

func startSettingsAuthorize(service *appmcp.Service, ctx context.Context, request appmcp.Request) <-chan settingsAuthorizeResult {
	done := make(chan settingsAuthorizeResult, 1)
	go func() {
		decision, err := service.Authorize(ctx, request)
		done <- settingsAuthorizeResult{decision: decision, err: err}
	}()
	return done
}

func awaitSettingsResult(t *testing.T, done <-chan settingsAuthorizeResult) settingsAuthorizeResult {
	t.Helper()
	select {
	case result := <-done:
		return result
	case <-time.After(10 * time.Second):
		t.Fatal("authorize did not return")
		return settingsAuthorizeResult{}
	}
}

func awaitSettingsPrompt(t *testing.T, service *appmcp.Service, signals <-chan struct{}) appmcp.ApprovalView {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		if pending := service.Snapshot().Pending; len(pending) > 0 {
			return pending[0]
		}
		select {
		case <-signals:
		case <-timeout:
			t.Fatal("approval prompt did not appear")
			return appmcp.ApprovalView{}
		}
	}
}

func requireSettingsCode(t *testing.T, err error, code appmcp.ErrorCode) *appmcp.Error {
	t.Helper()
	if err == nil {
		t.Fatalf("expected %s, got nil", code)
	}
	var typed *appmcp.Error
	if !errors.As(err, &typed) {
		t.Fatalf("expected typed policy error, got %T: %v", err, err)
	}
	if typed.Code != code {
		t.Fatalf("expected code %s, got %s (%v)", code, typed.Code, err)
	}
	return typed
}

// TestMCPPolicySettingsAdapterDrivesTheRealWiring exercises every method of the
// Settings adapter against the real policy, live-Session provider, discovery
// mode file, and preferences service, rather than the UI fake.
func TestMCPPolicySettingsAdapterDrivesTheRealWiring(t *testing.T) {
	rig := newSettingsRig(t)
	policy, controller, state := rig.wire(nil, false)

	snapshot := state.Snapshot()
	if snapshot.Mode != appmcp.ModeConfirm || snapshot.ForcedScope != mcprpc.ExternalScope {
		t.Fatalf("snapshot header = %#v", snapshot)
	}
	if !snapshot.LiveScope || !snapshot.SharingEnabled {
		t.Fatalf("snapshot must report the shared live scope: %#v", snapshot)
	}
	if len(snapshot.Allowlist) != 1 || snapshot.Allowlist[0] != rig.sessionID ||
		len(snapshot.ExposedSessions) != 1 || snapshot.ExposedSessions[0].ID != rig.sessionID {
		t.Fatalf("snapshot scope = %#v", snapshot)
	}

	// SetMode persists through the discovery file the stdio helper reads.
	state.SetMode(appmcp.ModeObserver)
	if mode := rig.mode.Get(); mode != appmcp.ModeObserver {
		t.Fatalf("mode after SetMode = %q, want observer", mode)
	}
	discovery, err := mcprpc.ReadDiscovery(rig.discovery)
	if err != nil {
		t.Fatalf("read discovery: %v", err)
	}
	if discovery.PermissionMode != string(appmcp.ModeObserver) {
		t.Fatalf("persisted mode = %q, want observer", discovery.PermissionMode)
	}
	if err := controller.SetMode(appmcp.Mode("bogus")); err == nil {
		t.Fatal("an unknown mode must be rejected")
	}
	state.SetMode(appmcp.ModeConfirm)

	// RefreshScope repaints through the policy notification seam.
	before := rig.redraws.Load()
	state.RefreshScope()
	if rig.redraws.Load() <= before {
		t.Fatal("RefreshScope did not repaint the Settings surface")
	}

	// The sharing switch gates the live scope, and flipping it back restores it.
	state.SetSharing(false)
	if rig.live.SharingEnabled() {
		t.Fatal("SetSharing(false) did not persist the switch")
	}
	if effective, err := policy.EffectiveSessions(appmcp.RequestedScope{}); err != nil || len(effective) != 0 {
		t.Fatalf("sharing off effective sessions = %v (err %v)", effective, err)
	}
	if snapshot := state.Snapshot(); snapshot.SharingEnabled {
		t.Fatalf("snapshot after sharing off = %#v", snapshot)
	}
	state.SetSharing(true)
	if effective, _ := policy.EffectiveSessions(appmcp.RequestedScope{}); len(effective) != 1 ||
		effective[0] != rig.sessionID {
		t.Fatalf("sharing on effective sessions = %v", effective)
	}

	// Endpoint reads and writes the device-local preferences document.
	if endpoint := state.Endpoint(); endpoint != domainpreferences.Defaults().ExternalMCP {
		t.Fatalf("default endpoint = %#v", endpoint)
	}
	state.SetEndpointEnabled(true)
	state.SetHTTPEnabled(true)
	state.SetHTTPPort(47123)
	if endpoint := state.Endpoint(); !endpoint.Enabled || !endpoint.HTTPEnabled || endpoint.HTTPPort != 47123 {
		t.Fatalf("updated endpoint = %#v", endpoint)
	}
	reloaded := apppreferences.NewService(store.OpenPreferences(rig.prefsPath))
	if err := reloaded.Load(context.Background()); err != nil {
		t.Fatalf("reload preferences: %v", err)
	}
	if endpoint := reloaded.Settings().ExternalMCP; !endpoint.Enabled || !endpoint.HTTPEnabled {
		t.Fatalf("endpoint was not persisted: %#v", endpoint)
	}

	// The nil seams are honest errors, not panics, and RefreshScope stays quiet.
	_, bareController, _ := rig.wire(nil, false)
	bare := &mcpSettingsController{policy: bareController.policy}
	if err := bare.SetSharing(false); err == nil {
		t.Fatal("SetSharing without a live scope must fail")
	}
	if endpoint := bare.Endpoint(); endpoint != domainpreferences.Defaults().ExternalMCP {
		t.Fatalf("endpoint without preferences = %#v", endpoint)
	}
	if err := bare.UpdateEndpoint(func(*domainpreferences.ExternalMCP) {}); err == nil {
		t.Fatal("UpdateEndpoint without preferences must fail")
	}
	before = rig.redraws.Load()
	bare.RefreshScope()
	if rig.redraws.Load() != before {
		t.Fatal("RefreshScope without a live scope must not notify")
	}
}

// TestMCPPolicySettingsAdapterApprovalsUseTheFakeClock drives the Settings
// adapter's approval methods through the exact 110 s boundary, expiry, replay,
// denial, and cancellation.
func TestMCPPolicySettingsAdapterApprovalsUseTheFakeClock(t *testing.T) {
	rig := newSettingsRig(t)
	policy, controller, state := rig.wire(nil, false)
	request := func() appmcp.Request {
		return appmcp.Request{
			Tool:   appmcp.Tool{Name: "terminal_execute", Write: true},
			Client: "claude-desktop/0.9",
			Target: appmcp.Target{SessionID: rig.sessionID, Display: rig.sessionID},
			Arguments: map[string]any{
				"sessionId": rig.sessionID,
				"command":   "true",
			},
		}
	}

	// 109.9 s: still pending and approvable; the approval is single-use.
	done := startSettingsAuthorize(policy, context.Background(), request())
	prompt := awaitSettingsPrompt(t, policy, rig.signals)
	rig.clock.Advance(109*time.Second + 900*time.Millisecond)
	state.Approve(prompt.ID)
	result := awaitSettingsResult(t, done)
	if result.err != nil || !result.decision.Approved {
		t.Fatalf("approval at 109.9 s failed: %#v", result)
	}
	requireSettingsCode(t, controller.Approve(prompt.ID), appmcp.CodeApprovalInvalid)

	// Exactly 110.0 s: expired, and neither approve nor deny can replay it.
	done = startSettingsAuthorize(policy, context.Background(), request())
	prompt = awaitSettingsPrompt(t, policy, rig.signals)
	rig.clock.Advance(appmcp.DefaultApprovalTimeout)
	state.Snapshot() // the Settings read model reconciles the absolute deadline
	result = awaitSettingsResult(t, done)
	requireSettingsCode(t, result.err, appmcp.CodeApprovalExpired)
	requireSettingsCode(t, controller.Approve(prompt.ID), appmcp.CodeApprovalExpired)
	requireSettingsCode(t, controller.Deny(prompt.ID), appmcp.CodeApprovalInvalid)
	if recent := state.Snapshot().Recent; len(recent) != 1 || recent[0].ID != prompt.ID ||
		recent[0].Status != appmcp.ApprovalExpired || !recent[0].Expired {
		t.Fatalf("expired prompt read model = %#v", recent)
	}
	state.Dismiss(prompt.ID)
	if recent := state.Snapshot().Recent; len(recent) != 0 {
		t.Fatalf("dismiss left expired prompts: %#v", recent)
	}

	// Deny resolves the blocked call as denied.
	done = startSettingsAuthorize(policy, context.Background(), request())
	prompt = awaitSettingsPrompt(t, policy, rig.signals)
	state.Deny(prompt.ID)
	result = awaitSettingsResult(t, done)
	typed := requireSettingsCode(t, result.err, appmcp.CodeApprovalDenied)
	if typed.Tool != "terminal_execute" {
		t.Fatalf("deny error names %q", typed.Tool)
	}

	// Cancellation releases the call and consumes the prompt.
	ctx, cancel := context.WithCancel(context.Background())
	done = startSettingsAuthorize(policy, ctx, request())
	prompt = awaitSettingsPrompt(t, policy, rig.signals)
	cancel()
	result = awaitSettingsResult(t, done)
	requireSettingsCode(t, result.err, appmcp.CodeApprovalDenied)
	requireSettingsCode(t, controller.Approve(prompt.ID), appmcp.CodeApprovalInvalid)
}

// TestMCPPolicySessionAllowlistThroughTheAppWiring covers mcpSessionAllowlist
// at the composition boundary: presence semantics, parsing, intersection with
// the live Sessions, and the handler's rejection of a Session outside the
// resulting scope.
func TestMCPPolicySessionAllowlistThroughTheAppWiring(t *testing.T) {
	rig := newSettingsRig(t)

	previous, hadPrevious := os.LookupEnv(envMCPSessionIDs)
	t.Cleanup(func() {
		if hadPrevious {
			_ = os.Setenv(envMCPSessionIDs, previous)
			return
		}
		_ = os.Unsetenv(envMCPSessionIDs)
	})

	// Absent: no static restriction at all.
	if err := os.Unsetenv(envMCPSessionIDs); err != nil {
		t.Fatalf("unset %s: %v", envMCPSessionIDs, err)
	}
	if ids, set := mcpSessionAllowlist(); set || len(ids) != 0 {
		t.Fatalf("absent allowlist = %v/%v, want nil/false", ids, set)
	}

	// Present but empty: intentional no access, never a wildcard.
	if err := os.Setenv(envMCPSessionIDs, ""); err != nil {
		t.Fatalf("set %s: %v", envMCPSessionIDs, err)
	}
	ids, set := mcpSessionAllowlist()
	if !set || len(ids) != 0 {
		t.Fatalf("empty allowlist = %v/%v, want empty/true", ids, set)
	}
	policy, _, _ := rig.wire(ids, set)
	if effective, err := policy.EffectiveSessions(appmcp.RequestedScope{}); err != nil || len(effective) != 0 {
		t.Fatalf("empty allowlist effective sessions = %v (err %v)", effective, err)
	}

	// Present with the live Session id, duplicated and padded: parsed once and
	// narrowed to exactly that Session while a second live Session stays out.
	ctx := context.Background()
	second, err := rig.sessions.Open(ctx, appsession.StartSpec{
		Kind: appsession.KindSSH, Label: "outside shell", HostID: "host-2",
		Hostname: "outside.example", Port: 22, Username: "ops", Cols: 80, Rows: 24,
	})
	if err != nil {
		t.Fatalf("open the second Session: %v", err)
	}
	value := " " + rig.sessionID + " , " + rig.sessionID + " "
	if err := os.Setenv(envMCPSessionIDs, value); err != nil {
		t.Fatalf("set %s: %v", envMCPSessionIDs, err)
	}
	ids, set = mcpSessionAllowlist()
	if !set || len(ids) != 1 || ids[0] != rig.sessionID {
		t.Fatalf("parsed allowlist = %v/%v, want [%s]/true", ids, set, rig.sessionID)
	}
	policy, _, _ = rig.wire(ids, set)
	effective, err := policy.EffectiveSessions(appmcp.RequestedScope{})
	if err != nil || len(effective) != 1 || effective[0] != rig.sessionID {
		t.Fatalf("allowlisted effective sessions = %v (err %v)", effective, err)
	}

	// Auto mode keeps this probe about scope, not approval; a confirm-mode
	// write would block on a prompt no user resolves here.
	if err := rig.mode.Set(appmcp.ModeAuto); err != nil {
		t.Fatalf("set auto mode: %v", err)
	}
	handler := newMCPPolicyHandler(nil, policy, rig.sessions, rig.sessions, nil)
	outside := callHandler(t, handler, "netcatty/exec", map[string]any{"sessionId": string(second.ID())})
	if outside["code"] != string(appmcp.CodeSessionOutOfScope) {
		t.Fatalf("outside Session call = %v, want out of scope", outside)
	}
	inside := callHandler(t, handler, "netcatty/exec", map[string]any{
		"sessionId": rig.sessionID, "command": "true",
	})
	if inside["code"] == string(appmcp.CodeSessionOutOfScope) {
		t.Fatalf("allowlisted Session was rejected: %v", inside)
	}
}

// callHandler invokes the policy handler directly with JSON params.
func callHandler(t *testing.T, handler *mcpPolicyHandler, method string, params map[string]any) map[string]any {
	t.Helper()
	value, err := handler.Handle(context.Background(), method, mustJSON(t, params))
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	result, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("%s returned %#v", method, value)
	}
	return result
}
