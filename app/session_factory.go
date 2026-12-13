package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	adaptersftp "github.com/mslxl/natcatty/adapters/sftp"
	"github.com/mslxl/natcatty/adapters/shellhook"
	appconnection "github.com/mslxl/natcatty/application/connection"
	appsession "github.com/mslxl/natcatty/application/session"
	appvault "github.com/mslxl/natcatty/application/vault"
	"github.com/mslxl/natcatty/domain/model"
	protocolmodel "github.com/mslxl/natcatty/domain/model/protocol"
	"github.com/mslxl/natcatty/domain/model/tmux"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	domainterminal "github.com/mslxl/natcatty/domain/terminal"
	domainvault "github.com/mslxl/natcatty/domain/vault"
)

// tmuxProbeTimeout bounds the non-interactive probe on an established
// Connection. A slow or wedged probe falls back to a plain login shell instead
// of holding the Session in "connecting" forever.
const tmuxProbeTimeout = 10 * time.Second

// captureHookProbeTimeout bounds the non-interactive probe that resolves a
// Windows OpenSSH peer's default shell. A failed or slow probe opens the plain
// login shell instead of holding the terminal channel or guessing a shell
// language the peer may not understand.
const captureHookProbeTimeout = 5 * time.Second

// hostDistroProbeTimeout bounds the first-connect OS probe. A slow or silent
// peer keeps the generic Host avatar instead of holding resources indefinitely.
const hostDistroProbeTimeout = 5 * time.Second

// remoteLoginShellProbeTimeout bounds the non-executing login-shell probe.
// When the account database cannot be read in time, the Session keeps its
// plain login shell and falls back to Tier 2/3 instead of risking a wrapper
// the login shell cannot parse.
const remoteLoginShellProbeTimeout = 5 * time.Second

// remoteLoginShellProbeDrainTimeout bounds how long the probe waits for its
// own goroutine to release the SFTP channel after the probe deadline. Closing
// the stream unblocks the SFTP version handshake immediately, so the wait is
// normally negligible; the bound only covers a transport whose Close blocks.
const remoteLoginShellProbeDrainTimeout = time.Second

// maxPasswdFileBytes bounds the account database read over SFTP.
const maxPasswdFileBytes = 1 << 20

// routeSource resolves the non-secret jump chain and proxy for a Host. The app
// backs it with the Vault; tests provide a fake.
type routeSource interface {
	Route(ctx context.Context, id model.HostID) (appconnection.Route, error)
}

// jumpResolver resolves one Session jump to a connection Hop: a saved jump
// through its Vault Host, a temporary jump from the endpoint the caller
// typed. vaultRoutes implements it; a route source that does not fails a
// Session carrying jumps closed instead of silently dropping the chain.
type jumpResolver interface {
	ResolveJump(ctx context.Context, jump appsession.Jump) (appconnection.Hop, error)
}

// mergeSpecJumps prepends the Session's ad-hoc jump chain to the route the
// Vault resolved, so the ad-hoc chain's first hop is closest to the client.
// One ad-hoc chain runs before one saved chain; there is no use for a saved
// Host record to jump through its own saved chain before the ad-hoc hops the
// caller chose. Temporary jumps carry their one-shot credentials through the
// resolver; without one, a chained Session fails closed.
func mergeSpecJumps(ctx context.Context, routes routeSource, spec appsession.StartSpec, route appconnection.Route) (appconnection.Route, error) {
	if len(spec.Jumps) == 0 {
		return route, nil
	}
	resolver, ok := routes.(jumpResolver)
	if !ok {
		return appconnection.Route{}, routeError(errors.New("app: this build cannot resolve ad-hoc jump Hosts"))
	}
	hops := make([]appconnection.Hop, 0, len(spec.Jumps)+len(route.Jumps))
	for _, jump := range spec.Jumps {
		hop, err := resolver.ResolveJump(ctx, jump)
		if err != nil {
			return appconnection.Route{}, err
		}
		hops = append(hops, hop)
	}
	route.Jumps = append(hops, route.Jumps...)
	return route, nil
}

// preferenceSource reads the persisted preferences. The preferences service
// implements it; the Mosh prediction display is the only setting the factory
// copies into a Session.
type preferenceSource interface {
	Settings() domainpreferences.Settings
}

// terminalSettingsSource reads the terminal behavior group. The factory reads
// only the Unsaved Host legacy-algorithm opt-in from it; a saved Host's own
// algorithm settings always win.
type terminalSettingsSource interface {
	Settings() domainterminal.Settings
}

// terminalSettingsFunc adapts a settings reader to the source seam. The phone
// runtime receives the reader as a function rather than a service.
type terminalSettingsFunc func() domainterminal.Settings

func (f terminalSettingsFunc) Settings() domainterminal.Settings { return f() }

// transportFactory routes a Session to the local PTY adapter, the serial
// adapter, the Telnet adapter, or an SSH Connection. The SSH path acquires a
// lease for the Session's lifetime and releases it when the transport closes,
// which is the seam ticket 09's pool extends.
type transportFactory struct {
	local  appsession.Factory
	serial appsession.Factory
	telnet appsession.Factory
	// vnc is the RFB display transport. It is optional so a test can build the
	// factory without it; a missing one fails closed instead of opening a local
	// shell for a VNC Host.
	vnc     appsession.Factory
	manager *appconnection.Manager
	routes  routeSource
	// moshInProcess and etInProcess are the application-owned clients. They
	// are optional so a test can build the factory without them; a missing one
	// fails closed instead of falling back to a host executable.
	moshInProcess appsession.Factory
	etInProcess   appsession.Factory
	// preferences supplies the Mosh prediction display. It is optional so a
	// test or MCP caller that supplies no global preferences keeps the
	// configuration as written.
	preferences preferenceSource
	// terminalSettings supplies the Unsaved Host legacy-algorithm opt-in. It
	// is optional so a test can build the factory without the settings
	// service; a missing source means the opt-in is off.
	terminalSettings terminalSettingsSource
	// providers resolves plugin-owned protocols before the built-in Kind
	// routing. The composition root shares one registry with the plugin
	// runtime, so a provider contribution is reachable as a transport.
	providers *appsession.ProviderRegistry
	// tmuxNotices deduplicates fallback notices per Host: a missing tmux is
	// announced once, not on every reconnect.
	tmuxNotices *tmux.NoticeState
	// captureNotices deduplicates the capture-hook fallback notice per Host.
	// A Windows peer whose shell cannot host the hook is announced once, not
	// on every reconnect.
	captureNotices *captureNoticeState
	// distroSink persists an OS logo discovered on a first connection. It is
	// optional so tests and callers without a Vault keep working.
	distroSink func(model.HostID, string)
}

// captureNoticeState remembers which Hosts already reported that the capture
// hook could not be installed. The app owns one state for its lifetime.
type captureNoticeState struct {
	mu        sync.Mutex
	announced map[string]bool
}

func (s *captureNoticeState) shouldAnnounce(hostID model.HostID, hostname string) bool {
	key := string(hostID)
	if key == "" {
		key = hostname
	}
	if key == "" {
		key = "local"
	}
	if s == nil {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.announced == nil {
		s.announced = make(map[string]bool)
	}
	if s.announced[key] {
		return false
	}
	s.announced[key] = true
	return true
}

// withVNC attaches the RFB display transport. A nil factory keeps VNC Hosts
// unavailable, so a missing adapter never falls back to a local shell.
func (f *transportFactory) withVNC(vnc appsession.Factory) *transportFactory {
	f.vnc = vnc
	return f
}

// withInProcess attaches the application-owned Mosh and EternalTerminal
// factories. A nil factory keeps that transport unavailable.
func (f *transportFactory) withInProcess(mosh, et appsession.Factory) *transportFactory {
	f.moshInProcess = mosh
	f.etInProcess = et
	return f
}

// withInProcessET attaches only the pure-Go EternalTerminal factory. It keeps
// tests that do not exercise Mosh concise.
func (f *transportFactory) withInProcessET(et appsession.Factory) *transportFactory {
	return f.withInProcess(f.moshInProcess, et)
}

// withPreferences attaches the persisted preferences read for Mosh.
func (f *transportFactory) withPreferences(preferences preferenceSource) *transportFactory {
	f.preferences = preferences
	return f
}

// withTerminalSettings supplies the Unsaved Host legacy-algorithm opt-in.
func (f *transportFactory) withTerminalSettings(settings terminalSettingsSource) *transportFactory {
	f.terminalSettings = settings
	return f
}

// withDistroSink attaches the Vault write that records a detected OS logo.
func (f *transportFactory) withDistroSink(sink func(model.HostID, string)) *transportFactory {
	f.distroSink = sink
	return f
}

// withProviders attaches the registry of plugin-owned protocol factories. The
// composition root may share it with the plugin runtime; a nil registry keeps
// an empty one, so provider protocols fail closed.
func (f *transportFactory) withProviders(providers *appsession.ProviderRegistry) *transportFactory {
	if providers != nil {
		f.providers = providers
	}
	return f
}

func newTransportFactory(local, serial, telnet appsession.Factory, manager *appconnection.Manager, routes routeSource) *transportFactory {
	return &transportFactory{
		local: local, serial: serial, telnet: telnet, manager: manager, routes: routes,
		providers:      appsession.NewProviderRegistry(),
		tmuxNotices:    tmux.NewNoticeState(),
		captureNotices: &captureNoticeState{},
	}
}

func (f *transportFactory) Open(ctx context.Context, spec appsession.StartSpec) (appsession.Transport, error) {
	if spec.OnConnectProgress != nil {
		spec.OnConnectProgress(appsession.ConnectProgress{Stage: appsession.ConnectStageStarting})
	}
	// A provider-owned protocol resolves before the built-in Kind routing, so
	// adding a provider needs no case below. A built-in protocol with no Kind
	// gets its Kind from the registry, keeping selection in one place.
	if spec.Protocol != "" {
		id := protocolmodel.ID(spec.Protocol)
		if providers := f.providers; providers != nil {
			if provider, ok := providers.Resolve(id); ok {
				return provider.Open(ctx, spec)
			}
		}
		descriptor, ok := protocolmodel.Lookup(id)
		if !ok {
			if protocolmodel.ValidProviderID(id) {
				// The provider is missing or disabled. Failing closed is the
				// contract: never fall back to local or another transport.
				return nil, fmt.Errorf("%w: %q", appsession.ErrProviderUnavailable, id)
			}
			return nil, fmt.Errorf("%w: %q", protocolmodel.ErrInvalidProtocol, id)
		}
		if spec.Kind == "" {
			spec.Kind = appsession.Kind(descriptor.Transport)
		}
	}

	switch spec.Kind {
	case appsession.KindSSH:
		// Handled below: an SSH transport owns a Connection lease.
	case appsession.KindSerial:
		if f.serial == nil {
			return nil, errors.New("app: no serial transport")
		}
		return f.serial.Open(ctx, spec)
	case appsession.KindTelnet:
		if f.telnet == nil {
			return nil, errors.New("app: no telnet transport")
		}
		return f.telnet.Open(ctx, spec)
	case appsession.KindMosh:
		if f.moshInProcess == nil {
			return nil, errors.New("app: no in-process Mosh client")
		}
		return f.moshInProcess.Open(ctx, f.withMoshPreferences(spec))
	case appsession.KindET:
		if f.etInProcess == nil {
			return nil, errors.New("app: no in-process EternalTerminal client")
		}
		return f.etInProcess.Open(ctx, spec)
	case appsession.KindVNC:
		if f.vnc == nil {
			return nil, errors.New("app: no VNC transport")
		}
		return f.vnc.Open(ctx, spec)
	case appsession.KindPlugin:
		// A plugin-backed Session reaches this point only when its protocol did
		// not resolve to a validated provider. Never fall back to a built-in
		// transport, even when the local factory is available.
		return nil, fmt.Errorf("%w: %q", appsession.ErrProviderUnavailable, spec.Protocol)
	default:
		if f.local == nil {
			// A phone root registers no local PTY: opening a Host that maps to a
			// local shell must fail closed rather than create a shell on the
			// device.
			return nil, errors.New("app: no local transport on this platform")
		}
		return f.local.Open(ctx, f.withLocalShell(spec))
	}
	if f.manager == nil {
		return nil, errors.New("app: no SSH connection manager")
	}
	reportConnectStage(spec.OnConnectProgress, appsession.ConnectStageResolving)

	var route appconnection.Route
	switch {
	case spec.HostID == "":
		// An Unsaved Host has no saved backing, so it has no saved jump chain
		// or Network Profile to resolve; an ad-hoc chain arrives on the
		// StartSpec itself. It still resolves through the route source, so the
		// app-wide default proxy applies exactly as it does for a saved Host;
		// the terminal-wide legacy opt-in is its only algorithm setting.
		resolved, err := f.unsavedHostRoute(ctx)
		if err != nil {
			return nil, err
		}
		route = resolved
	case f.routes != nil:
		resolved, err := f.routes.Route(ctx, spec.HostID)
		if err != nil {
			return nil, err
		}
		route = resolved
	}
	route, err := mergeSpecJumps(ctx, f.routes, spec, route)
	if err != nil {
		return nil, err
	}

	lease, terminal, notices, attached, hookExpected, hookWithdrawn, err := f.acquireTerminal(ctx, spec, route)
	if err != nil {
		return nil, err
	}
	transport := &leasedTransport{
		terminal: terminal, lease: lease, notices: notices,
		networkDevice: spec.NetworkDevice,
		tmuxAttached:  attached, captureHookExpected: hookExpected, hookWithdrawn: hookWithdrawn,
	}
	f.detectHostDistro(spec, transport)
	return transport, nil
}

// withLocalShell copies the configured custom shell into a local Session's
// start command. An explicit command wins, and an absent or unusable path
// leaves the command empty so the transport opens the OS login shell. This is
// the path every local open takes, including an MCP-created Session and the
// command line's --open-terminal-shell.
func (f *transportFactory) withLocalShell(spec appsession.StartSpec) appsession.StartSpec {
	if spec.Kind != appsession.KindLocal || len(spec.Command) > 0 || f.preferences == nil {
		return spec
	}
	command, _ := f.preferences.Settings().Appearance.LocalShell.Command(appsession.LocalShellExists)
	spec.Command = command
	return spec
}

// withMoshPreferences copies the persisted prediction choice into a Mosh
// Session's bootstrap configuration. The in-process client receives the mode
// through its prediction engine. A test or MCP caller that supplies no global
// preferences keeps the configuration as written.
func (f *transportFactory) withMoshPreferences(spec appsession.StartSpec) appsession.StartSpec {
	if spec.Mosh == nil || f.preferences == nil {
		return spec
	}
	settings := f.preferences.Settings()
	cfg := spec.Mosh.Normalized()
	cfg.PredictionDisplay = settings.Transport.MoshPredictionDisplay.Normalized()
	spec.Mosh = &cfg
	return spec
}

// connectProgressReporter adapts the connection layer's chain progress to the
// transport-neutral stages a Session caller sees. A nil callback costs no
// adapter: the manager skips reporting when the returned function is nil.
func connectProgressReporter(report func(appsession.ConnectProgress)) func(appconnection.ChainProgress) {
	if report == nil {
		return nil
	}
	return func(progress appconnection.ChainProgress) {
		stage := connectStage(progress.Status)
		if stage == "" {
			return
		}
		report(appsession.ConnectProgress{
			Stage: stage, Index: progress.Index, Total: progress.Total, Label: progress.Label,
			Detail: progress.Detail,
		})
	}
}

// connectStage maps a chain status onto a Session-facing stage. An error is
// not a stage: the failed open reports its typed error and the Pane shows it.
func connectStage(status appconnection.ChainStatus) appsession.ConnectStage {
	switch status {
	case appconnection.ChainResolving:
		return appsession.ConnectStageResolving
	case appconnection.ChainProviderStarting:
		return appsession.ConnectStageProviderStarting
	case appconnection.ChainProviderReady:
		return appsession.ConnectStageProviderReady
	case appconnection.ChainProxyConnecting:
		return appsession.ConnectStageProxyConnecting
	case appconnection.ChainProxyConnected:
		return appsession.ConnectStageProxyConnected
	case appconnection.ChainConnecting:
		return appsession.ConnectStageTCPConnecting
	case appconnection.ChainTCPConnected:
		return appsession.ConnectStageTCPConnected
	case appconnection.ChainHandshake:
		return appsession.ConnectStageHandshake
	case appconnection.ChainHostKeyVerifying:
		return appsession.ConnectStageHostKeyVerifying
	case appconnection.ChainHostKeyVerified:
		return appsession.ConnectStageHostKeyVerified
	case appconnection.ChainAuthenticating:
		return appsession.ConnectStageAuthenticating
	case appconnection.ChainAuthMethod:
		return appsession.ConnectStageAuthMethod
	case appconnection.ChainAuthPrompt:
		return appsession.ConnectStageAuthPrompt
	case appconnection.ChainAuthFactor:
		return appsession.ConnectStageAuthFactor
	case appconnection.ChainConnected:
		return appsession.ConnectStageConnected
	case appconnection.ChainForwarding:
		return appsession.ConnectStageForwarding
	default:
		return ""
	}
}

func reportConnectStage(report func(appsession.ConnectProgress), stage appsession.ConnectStage) {
	if report == nil {
		return
	}
	report(appsession.ConnectProgress{Stage: stage})
}

// acquireTerminal opens a shell on a Connection lease. A parked transport that
// dies during the liveness window is discarded by the pool; one retry opens a
// fresh transport instead of failing the Session. When the Session opts into
// tmux, the same Connection answers a non-interactive probe first, so a
// missing tmux falls back to the login shell without a second dial.
func (f *transportFactory) acquireTerminal(ctx context.Context, spec appsession.StartSpec, route appconnection.Route) (*appconnection.Lease, appconnection.Terminal, <-chan appsession.Notice, bool, bool, bool, error) {
	// hookExpected reports whether the terminal's startup actually installs
	// the planned capture hook. It stays false when the remote platform is
	// unknown or the peer's shell cannot host the wrapper.
	hookExpected := false
	var notices chan appsession.Notice
	var onX11Notice func(appconnection.X11Notice)
	if spec.X11Forwarding || spec.AutoAttachTmux || spec.CaptureHookRemote {
		// Room for the X11 notices, the at most two tmux notices this
		// connection can publish, and the capture-hook fallback notice.
		notices = make(chan appsession.Notice, 8)
	}
	if spec.X11Forwarding {
		onX11Notice = func(notice appconnection.X11Notice) {
			mapped, ok := mapX11Notice(notice)
			if !ok {
				return
			}
			select {
			case notices <- mapped:
			default:
			}
		}
	}
	request := appconnection.Request{
		HostID:            spec.HostID,
		Hostname:          spec.Hostname,
		Port:              spec.Port,
		Username:          spec.Username,
		Password:          spec.Password,
		Jumps:             route.Jumps,
		Proxy:             route.Proxy,
		Network:           route.Network,
		Algorithms:        route.Algorithms,
		ConfigFingerprint: route.ConfigFingerprint,
		LeaseKind:         appconnection.LeaseShell,
		// A target with no saved Host (Quick Connect) must not share or park a
		// transport: another unsaved target could carry different credentials.
		Dedicated:     spec.HostID == "",
		Keepalive:     &appconnection.DefaultKeepalive,
		X11Forwarding: spec.X11Forwarding,
		X11Display:    spec.X11Display,
		OnX11Notice:   onX11Notice,
		OnProgress:    connectProgressReporter(spec.OnConnectProgress),
	}
	for attempt := 0; ; attempt++ {
		lease, err := f.manager.Acquire(ctx, request)
		if err != nil {
			return nil, nil, nil, false, false, false, err
		}
		reportConnectStage(spec.OnConnectProgress, appsession.ConnectStageOpeningSession)
		specification := appconnection.TerminalSpec{
			Cols:    spec.Cols,
			Rows:    spec.Rows,
			Term:    "xterm-256color",
			Command: spec.RemoteCommand,
		}
		if spec.CaptureHookRemote {
			var hookPlanned bool
			specification.Command, hookPlanned = captureRemoteCommand(ctx, lease, spec.RemoteCommand)
			hookExpected = hookPlanned
			if !hookPlanned && f.captureNotices.shouldAnnounce(spec.HostID, spec.Hostname) {
				// The Session opens at Tier 2/3. Report it once per Host,
				// never as a connection failure.
				select {
				case notices <- appsession.Notice{Code: appsession.NoticeCaptureHookUnavailable}:
				default:
				}
			}
		}
		attached := false
		var pending []tmux.NoticeKind
		if spec.AutoAttachTmux && spec.Kind == appsession.KindSSH &&
			!spec.NetworkDevice && spec.RemoteCommand == "" {
			reportConnectStage(spec.OnConnectProgress, appsession.ConnectStageCheckingTmux)
			specification.Command, attached, pending = f.tmuxTerminal(ctx, lease, spec.HostID)
		}
		hookWithdrawn := false
		if spec.CaptureHookRemote && specification.Command != "" &&
			!shellhook.IsWindowsOpenSSH(lease.RemoteVersion()) {
			reportConnectStage(spec.OnConnectProgress, appsession.ConnectStageDetectingShell)
			// sshd runs the RemoteCommand through the login shell with -c.
			// Xonsh, csh, and tcsh reject the wrapper's quoting as a syntax
			// error, and nushell has no remote hook: it parses the outer
			// command but the wrapper only announces its skip and re-execs
			// the login shell. Establish the login shell without executing
			// it; only a shell that accepts and uses the wrapper keeps it.
			// Every other answer keeps the plain interactive login shell and
			// lets the Session use Tier 2/3.
			loginShell := probeRemoteLoginShell(ctx, lease, spec.Username)
			command := shellhook.RemoteCommandForLoginShell(specification.Command, loginShell)
			if command != specification.Command {
				specification.Command = command
				hookWithdrawn = true
			}
		}
		reportConnectStage(spec.OnConnectProgress, appsession.ConnectStageOpeningShell)
		terminal, err := lease.OpenTerminal(ctx, specification)
		if err == nil {
			f.publishTmuxNotices(notices, spec.HostID, pending)
			return lease, terminal, notices, attached, hookExpected, hookWithdrawn, nil
		}
		_ = lease.Discard()
		if attempt == 0 && errors.Is(err, appconnection.ErrStaleTransport) {
			continue
		}
		return nil, nil, nil, false, false, false, err
	}
}

// captureRemoteCommand chooses the capture-hook wrapper for a peer whose
// platform Netcatty learns only after connecting. Win32-OpenSSH runs the
// user's registered DefaultShell for an exec request, so the wrapper must be
// written in that shell: PowerShell receives the hook, cmd.exe receives a
// private skip marker and its own interactive shell, and a POSIX-like shell
// keeps the planner's wrapper. Anything that is not a Windows OpenSSH peer is
// untouched, so the POSIX path is unchanged.
//
// When the peer accepts only one session channel a probe would consume the
// terminal's channel, and when the probe fails the shell is unknown. In both
// cases a wrapper in the wrong language could close the Session, so the
// terminal opens the peer's plain login shell and capture falls back to
// Tier 2/3.
func captureRemoteCommand(ctx context.Context, lease *appconnection.Lease, fallback string) (string, bool) {
	if lease == nil || !shellhook.IsWindowsOpenSSH(lease.RemoteVersion()) {
		return fallback, true
	}
	if lease.SingleChannel() {
		return "", false
	}
	probeCtx, cancel := context.WithTimeout(ctx, captureHookProbeTimeout)
	result, err := lease.Exec(probeCtx, shellhook.WindowsDefaultShellProbeCommand())
	cancel()
	if err != nil {
		// The registered shell is unknown. Guessing cmd.exe would break a
		// PowerShell-default peer; the login shell is always understood.
		return "", false
	}
	if command, hookPlanned, ok := shellhook.WindowsRemoteCaptureCommand(
		shellhook.ParseWindowsDefaultShell(result.Stdout)); ok {
		return command, hookPlanned
	}
	// The registered shell cannot host a wrapper. The login shell is always
	// understood, so the Session opens and capture stays at Tier 2/3.
	return "", false
}

// probeRemoteLoginShell reads the SSH account's login shell from /etc/passwd
// over the SFTP subsystem. Opening a subsystem never executes the login
// shell, so even an xonsh or csh account cannot be disturbed. Any failure,
// ambiguity, or timeout returns "" and the caller keeps the plain login
// shell. A single-channel peer never probes: the SFTP channel would consume
// the channel the terminal needs.
func probeRemoteLoginShell(ctx context.Context, lease *appconnection.Lease, username string) string {
	if lease == nil || lease.SingleChannel() {
		return ""
	}
	probeCtx, cancel := context.WithTimeout(ctx, remoteLoginShellProbeTimeout)
	defer cancel()
	// The abort channel closes the SFTP stream if the probe outlives its
	// deadline, so a wedged subsystem cannot hold the Session open.
	abort := make(chan struct{})
	stop := sync.OnceFunc(func() { close(abort) })
	defer stop()
	done := make(chan string, 1)
	go func() {
		done <- readRemoteLoginShell(probeCtx, lease, username, abort)
	}()
	select {
	case shell := <-done:
		return shell
	case <-probeCtx.Done():
		// readRemoteLoginShell owns the subsystem channel until its SFTP
		// handshake returns. Close the abort channel, then wait for that
		// goroutine so Open never returns while a wedged probe still holds
		// the channel: a repeated open or reconnect must not accumulate
		// channels on the server. Closing the stream unblocks the handshake,
		// so this normally returns at once; the wait stays bounded in case a
		// transport's Close itself blocks.
		stop()
		select {
		case <-done:
		case <-time.After(remoteLoginShellProbeDrainTimeout):
		}
		return ""
	}
}

// synchronizedStream serializes Close against Write. The SFTP client writes
// its init packet before it blocks reading the server's version, and the SSH
// channel behind a subsystem is not safe to close while that write is in
// flight. The mutex makes the probe's deadline wait for the packet to finish
// before closing the stream.
type synchronizedStream struct {
	io.ReadWriteCloser
	writeMu sync.Mutex
}

func (s *synchronizedStream) Write(p []byte) (int, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.ReadWriteCloser.Write(p)
}

func (s *synchronizedStream) Close() error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.ReadWriteCloser.Close()
}

// readRemoteLoginShell performs the SFTP read. It is separate so the caller
// can bound the whole exchange, including protocol reads that do not take a
// context.
func readRemoteLoginShell(ctx context.Context, lease *appconnection.Lease, username string, abort <-chan struct{}) string {
	stream, err := lease.Subsystem(ctx, "sftp")
	if err != nil {
		return ""
	}
	guarded := &synchronizedStream{ReadWriteCloser: stream}
	// NewClientPipe first reads the server's protocol version, and that read
	// has no context. Watch the probe deadline from the moment the channel
	// exists, before the handshake can block: a peer that accepts the "sftp"
	// subsystem and then goes silent must release the channel and this
	// goroutine instead of holding them for the life of the SSH Connection.
	// Closing the stream also aborts every later SFTP request.
	closeStream := sync.OnceFunc(func() { _ = guarded.Close() })
	watchDone := make(chan struct{})
	defer close(watchDone)
	go func() {
		select {
		case <-abort:
			closeStream()
		case <-ctx.Done():
			closeStream()
		case <-watchDone:
		}
	}()
	remote, err := adaptersftp.NewRemote(guarded, nil)
	if err != nil {
		return ""
	}
	defer remote.Close()
	home := ""
	if strings.TrimSpace(username) == "" {
		// Without a configured user, match the SFTP home directory instead of
		// guessing the account name.
		home, err = remote.Root(ctx)
		if err != nil {
			return ""
		}
	}
	file, err := remote.Open(ctx, "/etc/passwd")
	if err != nil {
		return ""
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxPasswdFileBytes))
	if err != nil {
		return ""
	}
	shell, ok := passwdLoginShell(data, username, home)
	if !ok {
		return ""
	}
	return shell
}

// passwdLoginShell finds one account's shell in a passwd file. A username
// selects its own entry; otherwise the home directory from the SFTP root
// selects it. An absent or ambiguous match is unknown, never a guess.
func passwdLoginShell(data []byte, username, home string) (string, bool) {
	username = strings.TrimSpace(username)
	var matches []string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, ":")
		if len(fields) < 7 {
			continue
		}
		name := fields[0]
		if name == "" || strings.HasPrefix(name, "+") || strings.HasPrefix(name, "-") {
			continue
		}
		shell := strings.TrimSpace(fields[6])
		if shell == "" {
			continue
		}
		if username != "" {
			if name == username {
				matches = append(matches, shell)
			}
			continue
		}
		if home != "" && fields[5] == home {
			matches = append(matches, shell)
		}
	}
	if len(matches) != 1 {
		return "", false
	}
	return matches[0], true
}

// tmuxTerminal probes the remote and decides what the terminal channel should
// run. A create or attach gets the wrapper command; a nested or unavailable
// remote gets the plain login shell. The bool reports that the terminal runs
// the wrapper, so its detach exit status is meaningful.
func (f *transportFactory) tmuxTerminal(ctx context.Context, lease *appconnection.Lease, hostID model.HostID) (string, bool, []tmux.NoticeKind) {
	session := tmux.SessionName(hostID)
	if lease.SingleChannel() {
		// A software-token peer accepts one channel only, so probing would
		// consume the channel the terminal needs. The wrapper still refuses to
		// nest, falls back to a login shell on its own, and reports a detach
		// through its exit status; only the notices need the probe.
		return tmux.WrapperCommand(session), true, nil
	}
	probeCtx, cancel := context.WithTimeout(ctx, tmuxProbeTimeout)
	defer cancel()
	result, err := lease.Exec(probeCtx, tmux.ProbeCommand(session))
	decision, parsed := tmux.ParseProbe(result.Stdout)
	if err != nil || !parsed {
		decision = tmux.DecisionUnavailable
	}
	switch decision {
	case tmux.DecisionCreate:
		return tmux.WrapperCommand(session), true, nil
	case tmux.DecisionAttach:
		return tmux.WrapperCommand(session), true, []tmux.NoticeKind{tmux.NoticeRestored}
	case tmux.DecisionNested:
		return "", false, []tmux.NoticeKind{tmux.NoticeNested}
	default:
		return "", false, []tmux.NoticeKind{tmux.NoticeUnavailable}
	}
}

// publishTmuxNotices queues the capability notices for one successful
// terminal open. Fallback notices are deduplicated per Host; a restored
// notice is reported for every reattach.
func (f *transportFactory) publishTmuxNotices(notices chan appsession.Notice, hostID model.HostID, kinds []tmux.NoticeKind) {
	if notices == nil {
		return
	}
	for _, kind := range kinds {
		if !f.tmuxNotices.ShouldAnnounce(hostID, kind) {
			continue
		}
		select {
		case notices <- mapTmuxNotice(kind):
		default:
		}
	}
}

// mapTmuxNotice translates the capability's decision vocabulary onto the
// Session's UI-facing notice codes.
func mapTmuxNotice(kind tmux.NoticeKind) appsession.Notice {
	switch kind {
	case tmux.NoticeRestored:
		return appsession.Notice{Code: appsession.NoticeTmuxRestored}
	case tmux.NoticeNested:
		return appsession.Notice{Code: appsession.NoticeTmuxNested}
	default:
		return appsession.Notice{Code: appsession.NoticeTmuxUnavailable}
	}
}

// mapX11Notice translates the adapter's X11 notice onto the Session's
// UI-facing vocabulary. Unknown codes are dropped.
func mapX11Notice(notice appconnection.X11Notice) (appsession.Notice, bool) {
	switch notice.Code {
	case appconnection.X11NoticeLocalDisplay:
		return appsession.Notice{Code: appsession.NoticeX11LocalDisplay, Target: notice.Display}, true
	case appconnection.X11NoticeCookie:
		return appsession.Notice{Code: appsession.NoticeX11Cookie, Target: notice.Display}, true
	case appconnection.X11NoticeChannel:
		return appsession.Notice{Code: appsession.NoticeX11Channel, Target: notice.Display}, true
	default:
		return appsession.Notice{}, false
	}
}

// testConnection opens and releases a Connection for a Host without opening a
// shell. Success means TCP, every jump hop, host-key verification, and
// authentication all completed; a typed failure keeps its kind for the Vault
// to localize.
func testConnection(ctx context.Context, manager *appconnection.Manager, routes routeSource, host domainvault.Host) error {
	if !host.UsesSSHAuth() {
		return &appconnection.Error{
			Kind:  appconnection.KindUnsupported,
			Cause: fmt.Errorf("app: %s Hosts have no SSH connection to test", host.SessionTransport()),
		}
	}
	if manager == nil {
		return routeError(errors.New("app: no SSH connection manager"))
	}
	var route appconnection.Route
	if routes != nil {
		resolved, err := routes.Route(ctx, host.ID)
		if err != nil {
			return err
		}
		route = resolved
	}
	return manager.Test(ctx, appconnection.Request{
		HostID:            host.ID,
		Hostname:          host.Hostname,
		Port:              host.Port,
		Username:          host.Username,
		Jumps:             route.Jumps,
		Proxy:             route.Proxy,
		Network:           route.Network,
		Algorithms:        route.Algorithms,
		ConfigFingerprint: route.ConfigFingerprint,
		LeaseKind:         appconnection.LeaseShell,
		Keepalive:         &appconnection.DefaultKeepalive,
	})
}

// leasedTransport adapts an SSH terminal to the Session transport port and
// ties the Connection lease to the transport's lifetime. A transport that ends
// in an error is discarded; a deliberate shell exit or a user-initiated close
// of a live shell leaves the Connection parked for reuse.
type leasedTransport struct {
	terminal appconnection.Terminal
	lease    *appconnection.Lease
	notices  <-chan appsession.Notice
	// networkDevice suppresses the POSIX shell probe on a vendor CLI.
	networkDevice bool
	// tmuxAttached reports that the terminal runs the tmux wrapper, so a clean
	// exit is a detach rather than a shell exit.
	tmuxAttached bool
	// captureHookExpected reports whether the terminal's startup actually
	// installs the planned capture hook. It is false when the remote shell
	// cannot host the wrapper, so the Session starts at Tier 2/3 immediately.
	captureHookExpected bool
	// hookWithdrawn reports that the planned remote capture wrapper was
	// replaced by the plain login shell because the account's shell has no
	// remote hook Netcatty can use.
	hookWithdrawn bool

	mu     sync.Mutex
	closed bool
	ended  bool
	end    appsession.End
}

var (
	_ appsession.Notifier                    = (*leasedTransport)(nil)
	_ appsession.CaptureHookExpectedReporter = (*leasedTransport)(nil)
	_ appsession.CaptureHookWithdrawn        = (*leasedTransport)(nil)
)

// CaptureHookWithdrawn reports that the factory kept the plain login shell
// instead of the planned capture wrapper.
func (t *leasedTransport) CaptureHookWithdrawn() bool { return t.hookWithdrawn }

// Notices returns the Session-facing notices produced by the Connection. X11
// forwarding reports a dead local display here without ending the shell.
func (t *leasedTransport) Notices() <-chan appsession.Notice { return t.notices }

// CaptureHookExpected reports whether the opened terminal actually installs
// the planned capture hook. A plain login shell opened because the remote
// shell was unknown starts at Tier 2/3 from the first typed command.
func (t *leasedTransport) CaptureHookExpected() bool { return t.captureHookExpected }

// ProbeHostDistro reports the peer's OS logo. The SSH banner identifies
// Windows OpenSSH and network vendors without opening a second channel.
func (t *leasedTransport) ProbeHostDistro(ctx context.Context) (string, error) {
	if t == nil || t.lease == nil {
		return "", nil
	}
	if distro := domainvault.DistroFromSSHVersion(t.lease.RemoteVersion()); distro != "" {
		return distro, nil
	}
	if t.networkDevice || t.lease.SingleChannel() {
		return "", nil
	}
	result, err := t.lease.Exec(ctx, "cat /etc/os-release 2>/dev/null || uname -a")
	if err != nil || !result.HasExitCode || result.ExitCode != 0 {
		return "", err
	}
	return domainvault.DistroFromOSProbe(result.Stdout), nil
}

// detectHostDistro probes only a saved Host without a logo, so a first
// connection fills it in without delaying the terminal's open.
func (f *transportFactory) detectHostDistro(spec appsession.StartSpec, transport *leasedTransport) {
	if f.distroSink == nil || spec.HostID == "" || spec.Distro != "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hostDistroProbeTimeout)
		defer cancel()
		distro, err := transport.ProbeHostDistro(ctx)
		if err == nil && distro != "" {
			f.distroSink(spec.HostID, distro)
		}
	}()
}

func (t *leasedTransport) Read(p []byte) (int, error) {
	n, err := t.terminal.Read(p)
	if err != nil {
		// Classify now, while the channel still carries the remote exit status.
		// Close must not have to ask a channel it just hung up why it ended.
		t.End()
	}
	return n, err
}

func (t *leasedTransport) Write(p []byte) (int, error) {
	n, err := t.terminal.Write(p)
	if err != nil {
		t.remember(appsession.End{Reason: appsession.EndReasonError})
	}
	return n, err
}

func (t *leasedTransport) Resize(cols, rows int) error { return t.terminal.Resize(cols, rows) }

// End maps the adapter's exit vocabulary onto the Session's. A terminal that
// cannot classify its end is treated as a transport error so reconnect policy
// gives it a chance. The first classification is cached, because asking after
// Close loses the remote exit status.
func (t *leasedTransport) End() appsession.End {
	t.mu.Lock()
	ended, end := t.ended, t.end
	t.mu.Unlock()
	if ended {
		return end
	}

	ending, ok := t.terminal.(appconnection.EndingTerminal)
	if !ok {
		return t.remember(appsession.End{Reason: appsession.EndReasonError})
	}
	reported := ending.End()
	classified := appsession.End{
		Reason:      appsession.EndReason(reported.Reason),
		ExitCode:    reported.ExitCode,
		HasExitCode: reported.HasExitCode,
	}
	// The tmux wrapper reports a detach with a private status after confirming
	// the named session still exists. An ordinary shell exit inside tmux
	// destroys the session, so the wrapper exits with tmux's own status and the
	// Tab stays open with the exit.
	if t.tmuxAttached && classified.Reason == appsession.EndReasonExited &&
		classified.HasExitCode && classified.ExitCode == tmux.DetachedExitStatus {
		classified.Reason = appsession.EndReasonDetached
	}
	return t.remember(classified)
}

func (t *leasedTransport) remember(end appsession.End) appsession.End {
	t.mu.Lock()
	if !t.ended {
		t.ended = true
		t.end = end
	}
	t.mu.Unlock()
	return end
}

func (t *leasedTransport) Close() error {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil
	}
	t.closed = true
	ended, end := t.ended, t.end
	t.mu.Unlock()

	terminalErr := t.terminal.Close()
	// Only a transport that itself ended in an error or a bare close is
	// unusable. Closing a live shell (user close, app quit) frees the lease so
	// the Connection can be parked while other leases keep it open.
	if ended && (end.Reason == appsession.EndReasonError || end.Reason == appsession.EndReasonClosed) {
		_ = t.lease.Discard()
	} else {
		_ = t.lease.Release()
	}
	return terminalErr
}

// hostSecrets is the Vault read the password source needs.
type hostSecrets interface {
	Secret(ctx context.Context, id model.HostID, field string) (string, error)
}

// vaultPasswords reads a Host's saved password from the Vault. A Host with no
// saved password is an auth failure the user can fix by editing the Host, not
// an internal storage error.
type vaultPasswords struct {
	vault hostSecrets
}

func (p vaultPasswords) Password(ctx context.Context, id model.HostID) (string, error) {
	if p.vault == nil {
		return "", &appconnection.Error{Kind: appconnection.KindAuth, Cause: appconnection.ErrNoCredentials}
	}
	value, err := p.vault.Secret(ctx, id, appvault.FieldPassword)
	if err != nil {
		if errors.Is(err, appvault.ErrNotFound) {
			return "", &appconnection.Error{Kind: appconnection.KindAuth, Cause: appconnection.ErrNoCredentials}
		}
		// A locked, unavailable, or failing secret store is not a rejected
		// credential. Keep it internal so the UI does not tell the user their
		// password is wrong when the Vault could not read it.
		return "", &appconnection.Error{Kind: appconnection.KindInternal, Cause: err}
	}
	if value == "" {
		return "", &appconnection.Error{Kind: appconnection.KindAuth, Cause: appconnection.ErrNoCredentials}
	}
	return value, nil
}

// routeVault is the Vault read surface the route resolver needs.
type routeVault interface {
	Get(ctx context.Context, id model.HostID) (domainvault.Host, error)
	Secret(ctx context.Context, id model.HostID, field string) (string, error)
	// NetworkProfile reads the non-secret profile a Host references. The route
	// carries only its identity and Kind; key material stays in the Vault until
	// a Provider starts.
	NetworkProfile(ctx context.Context, id string) (domainvault.NetworkProfile, error)
}

// proxyProfileReader is the optional Vault surface the app-wide default proxy
// needs. Route fakes that do not resolve profiles keep working without it.
type proxyProfileReader interface {
	ProxyProfile(ctx context.Context, id string) (domainvault.ProxyProfile, error)
	ProxyProfileSecret(ctx context.Context, id string) (string, error)
}

// authMaterialResolver is implemented by the Vault service. Route fakes need
// not implement it; when present, its digest scopes pool reuse to the resolved
// credentials so rotating a password or Key never reuses a parked transport.
type authMaterialResolver interface {
	ResolveAuth(ctx context.Context, hostID model.HostID) (appvault.ResolvedAuth, error)
}

// vaultRoutes resolves a Host's ordered jump chain, its effective proxy, and
// the Network Profile selected for the first endpoint. The proxy belongs to the
// first endpoint, matching the original: the first jump's proxy wins, otherwise
// the target Host's proxy is used. The Network Profile follows the same
// first-endpoint rule: the first jump's effective profile wins, otherwise the
// target Host's. Later hops never use either because they travel inside the SSH
// chain.
type vaultRoutes struct {
	vault routeVault
	// preferences supplies the app-wide default proxy. It is optional so a
	// test or MCP caller without global preferences keeps the Host's route.
	preferences preferenceSource
	// terminalSettings supplies the terminal-wide legacy-algorithm opt-in a
	// target with no saved Host uses. A nil source leaves the opt-in off.
	terminalSettings terminalSettingsSource
}

func (r vaultRoutes) Route(ctx context.Context, id model.HostID) (appconnection.Route, error) {
	// An unsaved target (Quick Connect) has no Host record to read a chain or
	// Network Profile from. The app-wide default proxy still applies.
	if id == "" {
		return r.routeWithoutHost(ctx)
	}
	if r.vault == nil {
		return appconnection.Route{}, routeError(errors.New("app: no Vault for route resolution"))
	}
	target, err := r.vault.Get(ctx, id)
	if err != nil {
		return appconnection.Route{}, routeError(fmt.Errorf("Host %s: %w", id, err))
	}

	route := appconnection.Route{
		Algorithms:        algorithmPolicy(target),
		ConfigFingerprint: r.configFingerprint(ctx, target),
	}
	var first *domainvault.Host
	if target.HostChain != nil {
		for _, jumpID := range target.HostChain.HostIDs {
			jump, err := r.vault.Get(ctx, jumpID)
			if err != nil {
				return appconnection.Route{}, routeError(fmt.Errorf("jump Host %s: %w", jumpID, err))
			}
			if first == nil {
				first = &jump
			}
			route.Jumps = append(route.Jumps, appconnection.Hop{
				HostID:            jump.ID,
				Label:             jump.Label,
				Hostname:          jump.Hostname,
				Port:              jump.Port,
				Username:          jump.Username,
				Algorithms:        algorithmPolicy(jump),
				ConfigFingerprint: r.configFingerprint(ctx, jump),
			})
		}
	}

	proxyOwner := target
	if first != nil && firstSelectsProxy(*first) {
		proxyOwner = *first
	}
	proxy, err := r.resolveProxy(ctx, proxyOwner)
	if err != nil {
		return appconnection.Route{}, err
	}
	route.Proxy = proxy

	network, err := r.networkRoute(ctx, networkProfileOwner(target, first))
	if err != nil {
		return appconnection.Route{}, err
	}
	route.Network = network
	return route, nil
}

// ResolveJump maps one Session jump onto the connection hop its chain dials.
// A saved jump borrows the Vault Host's endpoint, credentials, and algorithm
// policy, exactly as a hop of that Host's saved chain would. A temporary jump
// is the endpoint the user typed for this Session alone: its one-shot password
// travels with the hop into memory-only authentication, and the terminal-wide
// legacy-algorithm opt-in is the only policy it can carry. Its fingerprint
// digests the endpoint and credential selection without the secret itself.
func (r vaultRoutes) ResolveJump(ctx context.Context, jump appsession.Jump) (appconnection.Hop, error) {
	if jump.HostID == "" {
		if jump.Hostname == "" {
			return appconnection.Hop{}, routeError(errors.New("app: a temporary jump Host has no hostname"))
		}
		host := domainvault.Host{
			Hostname: jump.Hostname,
			Port:     jump.Port,
			Username: jump.Username,
		}
		if r.terminalSettings != nil {
			host.LegacyAlgorithms = r.terminalSettings.Settings().LegacyAlgorithms
		}
		material := "one-shot"
		if jump.Password == "" {
			material = ""
		}
		return appconnection.Hop{
			Label:             jump.Label,
			Hostname:          jump.Hostname,
			Port:              jump.Port,
			Username:          jump.Username,
			Password:          jump.Password,
			Algorithms:        algorithmPolicy(host),
			ConfigFingerprint: configFingerprint(host, material),
		}, nil
	}
	if r.vault == nil {
		return appconnection.Hop{}, routeError(errors.New("app: no Vault for jump Host resolution"))
	}
	host, err := r.vault.Get(ctx, jump.HostID)
	if err != nil {
		return appconnection.Hop{}, routeError(fmt.Errorf("jump Host %s: %w", jump.HostID, err))
	}
	label := jump.Label
	if label == "" {
		label = host.Label
	}
	return appconnection.Hop{
		HostID:            host.ID,
		Label:             label,
		Hostname:          host.Hostname,
		Port:              host.Port,
		Username:          host.Username,
		Algorithms:        algorithmPolicy(host),
		ConfigFingerprint: r.configFingerprint(ctx, host),
	}, nil
}

// routeWithoutHost resolves the route of a target that has no saved Host. It
// goes through the same proxy resolution as a saved Host, so the app-wide
// default still applies; there is no chain, Host proxy, or Network Profile to
// read, and a default profile deleted since the preference was written
// restores a direct connection. The terminal-wide legacy-algorithm opt-in is
// the only algorithm policy such a target can carry.
func (r vaultRoutes) routeWithoutHost(ctx context.Context) (appconnection.Route, error) {
	// An empty Host selects no Host or Group proxy, so resolveProxy falls
	// through to the app-wide default.
	proxy, err := r.resolveProxy(ctx, domainvault.Host{})
	if err != nil {
		return appconnection.Route{}, err
	}
	route := unsavedAlgorithmRoute(r.terminalSettings)
	route.Proxy = proxy
	return route, nil
}

// NetworkProfileIDForHost resolves only the Network Profile a Session's first
// endpoint would use. It follows Route's first-jump priority but deliberately
// stops there: no credential, proxy, or profile configuration is read, so the
// Vault can ask on every delete-confirmation frame without touching secrets.
func (r vaultRoutes) NetworkProfileIDForHost(ctx context.Context, id model.HostID) (string, error) {
	if r.vault == nil {
		return "", routeError(errors.New("app: no Vault for route resolution"))
	}
	target, err := r.vault.Get(ctx, id)
	if err != nil {
		return "", routeError(fmt.Errorf("Host %s: %w", id, err))
	}
	var first *domainvault.Host
	if target.HostChain != nil && len(target.HostChain.HostIDs) > 0 {
		jump, err := r.vault.Get(ctx, target.HostChain.HostIDs[0])
		if err != nil {
			return "", routeError(fmt.Errorf("jump Host %s: %w", target.HostChain.HostIDs[0], err))
		}
		first = &jump
	}
	return networkProfileOwner(target, first).NetworkProfileID, nil
}

// networkProfileOwner applies the first-endpoint rule Route and the delete
// warning share: the first jump's effective Network Profile wins when it has
// one, otherwise the target Host's profile is selected. Later hops never
// select a profile because they travel inside the first connection.
func networkProfileOwner(target domainvault.Host, first *domainvault.Host) domainvault.Host {
	if first != nil && first.NetworkProfileID != "" {
		return *first
	}
	return target
}

// networkRoute resolves the selected profile's identity, Kind, display label,
// and non-secret configuration fingerprint. It never loads key material. A
// dangling reference stays selected so the runtime fails closed instead of
// silently connecting directly; the empty Kind is the resolver's way of saying
// the profile no longer exists.
func (r vaultRoutes) networkRoute(ctx context.Context, host domainvault.Host) (*appconnection.NetworkRoute, error) {
	if host.NetworkProfileID == "" {
		return nil, nil
	}
	network := &appconnection.NetworkRoute{ProfileID: host.NetworkProfileID}
	profile, err := r.vault.NetworkProfile(ctx, host.NetworkProfileID)
	switch {
	case err == nil:
		network.Kind = string(profile.Kind)
		network.Label = profile.Label
		network.Fingerprint = domainvault.NetworkProfileFingerprint(profile)
	case errors.Is(err, appvault.ErrNotFound):
		// The reference comes from another device or a hand-edited record.
		// Keeping it non-nil is what prevents a silent direct connection.
	default:
		return nil, routeError(fmt.Errorf(
			"Network Profile %s: %w", host.NetworkProfileID, err))
	}
	return network, nil
}

// firstSelectsProxy reports whether the first jump makes any proxy choice of
// its own. A jump that explicitly chooses direct still owns the decision,
// because it must stop the target Host's and app-wide inheritance.
func firstSelectsProxy(host domainvault.Host) bool {
	return host.Proxy != nil || host.ProxyProfileID != "" || host.DirectProxy
}

// proxySource maps an effective Host onto the resolver's Host level.
func proxySource(host domainvault.Host) appconnection.ProxySource {
	switch {
	case host.DirectProxy:
		return appconnection.ProxySource{Direct: true}
	case host.Proxy != nil && host.Proxy.ProfileID != "":
		return appconnection.ProxySource{ProfileID: host.Proxy.ProfileID}
	case host.Proxy != nil:
		return appconnection.ProxySource{Manual: proxyTransport(host.Proxy)}
	default:
		return appconnection.ProxySource{ProfileID: host.ProxyProfileID}
	}
}

func proxyTransport(config *domainvault.ProxyConfig) *appconnection.Proxy {
	if config == nil {
		return nil
	}
	return &appconnection.Proxy{
		Type:     appconnection.ProxyType(config.Type),
		Host:     config.Host,
		Port:     config.Port,
		Command:  config.Command,
		Username: config.Username,
		Password: config.Password,
	}
}

// resolveProxy applies the Host, app-wide default, direct precedence. The
// app-wide default is read here instead of in the UI so every connection path
// agrees.
func (r vaultRoutes) resolveProxy(ctx context.Context, host domainvault.Host) (*appconnection.Proxy, error) {
	global := ""
	if r.preferences != nil {
		global = r.preferences.Settings().DefaultProxyProfileID()
	}
	// A Host may still name a Profile that has since been deleted. The reference
	// then must not dead-end the route: resolution continues to the app-wide
	// default and finally direct.
	var lookupErr error
	profileExists := func(id string) bool {
		reader, ok := r.vault.(proxyProfileReader)
		if !ok {
			return false
		}
		_, err := reader.ProxyProfile(ctx, id)
		switch {
		case err == nil:
			return true
		case errors.Is(err, appvault.ErrNotFound):
			return false
		default:
			// Report the real failure instead of silently rerouting it.
			if lookupErr == nil {
				lookupErr = err
			}
			return true
		}
	}
	choice := appconnection.ResolveProxy(proxySource(host), global, profileExists)
	if lookupErr != nil {
		return nil, routeError(fmt.Errorf("Proxy Profile %s: %w", choice.ProfileID, lookupErr))
	}
	switch {
	case choice.Direct:
		return nil, nil
	case choice.Manual != nil:
		return r.proxy(ctx, host)
	case choice.ProfileID != "":
		if host.Proxy != nil && host.Proxy.ProfileID == choice.ProfileID {
			// The Vault already materialized this profile and loaded its
			// credential; re-reading the Host's field secret would look in the
			// wrong place.
			return proxyTransport(host.Proxy), nil
		}
		return r.profileProxy(ctx, choice.ProfileID)
	}
	return nil, nil
}

// profileProxy materializes an app-wide default profile. A profile deleted
// since the preference was written restores a direct connection, matching the
// Vault's non-cascading delete behavior.
func (r vaultRoutes) profileProxy(ctx context.Context, id string) (*appconnection.Proxy, error) {
	reader, ok := r.vault.(proxyProfileReader)
	if !ok {
		return nil, nil
	}
	profile, err := reader.ProxyProfile(ctx, id)
	switch {
	case errors.Is(err, appvault.ErrNotFound):
		return nil, nil
	case err != nil:
		return nil, routeError(fmt.Errorf("Proxy Profile %s: %w", id, err))
	}
	config := domainvault.CloneProxy(&profile.Config)
	config.ProfileID = profile.ID
	if profile.Config.HasPassword {
		password, err := reader.ProxyProfileSecret(ctx, id)
		if err != nil {
			return nil, routeError(fmt.Errorf("proxy password for Profile %s: %w", id, err))
		}
		config.Password = password
	}
	return proxyTransport(config), nil
}

func (r vaultRoutes) proxy(ctx context.Context, host domainvault.Host) (*appconnection.Proxy, error) {
	if host.Proxy == nil {
		return nil, nil
	}
	proxy := &appconnection.Proxy{
		Type:     appconnection.ProxyType(host.Proxy.Type),
		Host:     host.Proxy.Host,
		Port:     host.Proxy.Port,
		Command:  host.Proxy.Command,
		Username: host.Proxy.Username,
	}
	// Read the proxy credential regardless of HasPassword. Session-only
	// secrets live in memory and the record deliberately does not advertise
	// them, so gating on the flag would lose a configured password.
	password, err := r.vault.Secret(ctx, host.ID, appvault.FieldProxyPassword)
	switch {
	case err == nil:
		proxy.Password = password
	case errors.Is(err, appvault.ErrNotFound):
		if host.Proxy.HasPassword {
			// The record claims a password that the secret store no longer
			// holds. Connecting without it would silently change the user's
			// configured route, so treat the stale record as invalid.
			return nil, routeError(fmt.Errorf("%w: stored password for the proxy on Host %s is missing", appconnection.ErrInvalidProxy, host.ID))
		}
	default:
		return nil, routeError(fmt.Errorf("proxy password for Host %s: %w", host.ID, err))
	}
	return proxy, nil
}

// unsavedHostRoute resolves the route of a target with no saved Host through
// the same route source a saved Host uses. No jump chain or Network Profile
// exists without a Host record, but the app-wide default proxy applies. The
// fallback keeps a caller that supplies no route source working with the
// terminal-wide algorithm policy alone.
func (f *transportFactory) unsavedHostRoute(ctx context.Context) (appconnection.Route, error) {
	if f.routes != nil {
		return f.routes.Route(ctx, "")
	}
	return unsavedAlgorithmRoute(f.terminalSettings), nil
}

// unsavedAlgorithmRoute is the algorithm half of an Unsaved Host's route: it
// has no Vault record, so the terminal-wide opt-in is the only policy it can
// carry. The fingerprint includes that opt-in so changing it never reuses a
// transport built with the other policy.
func unsavedAlgorithmRoute(settings terminalSettingsSource) appconnection.Route {
	legacy := false
	if settings != nil {
		legacy = settings.Settings().LegacyAlgorithms
	}
	host := domainvault.Host{LegacyAlgorithms: legacy}
	return appconnection.Route{
		Algorithms:        algorithmPolicy(host),
		ConfigFingerprint: configFingerprint(host, "unsaved"),
	}
}

// algorithmPolicy maps a Host's advanced SSH settings onto the transport's
// per-endpoint policy.
func algorithmPolicy(host domainvault.Host) appconnection.AlgorithmPolicy {
	policy := appconnection.AlgorithmPolicy{
		Legacy:           host.LegacyAlgorithms,
		SkipECDSAHostKey: host.SkipEcdsaHostKey,
	}
	if overrides := host.Algorithms; overrides != nil {
		policy.Ciphers = append([]string(nil), overrides.Ciphers...)
		policy.KeyExchanges = append([]string(nil), overrides.KeyExchanges...)
		policy.MACs = append([]string(nil), overrides.MACs...)
		policy.HostKeys = append([]string(nil), overrides.HostKeys...)
	}
	return policy
}

// configFingerprint digests the connection configuration that scopes pool
// reuse. A changed credential selection, rotated credential, MFA requirement,
// or algorithm policy opens a fresh authenticated transport instead of reusing
// a parked one built from the old configuration.
func (r vaultRoutes) configFingerprint(ctx context.Context, host domainvault.Host) string {
	return configFingerprint(host, r.authMaterial(ctx, host.ID))
}

// authMaterial digests the credentials the Vault would offer this Host. The
// raw values are never retained: only the digest reaches the pool key. A Vault
// that cannot resolve them yields a stable placeholder, and the dial itself
// reports the typed failure.
func (r vaultRoutes) authMaterial(ctx context.Context, id model.HostID) string {
	resolver, ok := r.vault.(authMaterialResolver)
	if !ok {
		return ""
	}
	resolved, err := resolver.ResolveAuth(ctx, id)
	if err != nil {
		return "unresolved"
	}
	digest := sha256.New()
	fmt.Fprintf(digest, "password=%q\nmissing=%t\n", resolved.Password, resolved.MissingKey)
	if resolved.Key != nil {
		fmt.Fprintf(digest, "key=%q\npassphrase=%q\ncertificate=%q\n",
			resolved.Key.PrivateKey, resolved.Key.Passphrase, resolved.Key.Certificate)
	}
	return hex.EncodeToString(digest.Sum(nil))[:32]
}

func configFingerprint(host domainvault.Host, material string) string {
	digest := sha256.New()
	fmt.Fprintf(digest, "auth=%q\nidentity=%q\nkey=%q\nagent=%t\nmfa=%t\nlegacy=%t\necdsa=%t\nmaterial=%s\n",
		host.AuthMethod, host.IdentityID, host.KeyID, host.UseSSHAgent, host.RequiresMFA,
		host.LegacyAlgorithms, host.SkipEcdsaHostKey, material)
	if overrides := host.Algorithms; overrides != nil {
		fmt.Fprintf(digest, "ciphers=%q\nkex=%q\nmacs=%q\nhostkeys=%q\n",
			overrides.Ciphers, overrides.KeyExchanges, overrides.MACs, overrides.HostKeys)
	}
	return hex.EncodeToString(digest.Sum(nil))[:32]
}

func routeError(cause error) error {
	return &appconnection.Error{Kind: appconnection.KindInternal, Cause: cause}
}
