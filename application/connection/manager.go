// Package connection owns authenticated SSH connections and the leases that
// Sessions and later features borrow from them. It declares the dial,
// credential, Known Host, and trust-prompt ports it consumes, so the SSH
// adapter and SQLite store implement them without this package knowing about
// x/crypto/ssh or storage.
//
// A Connection is one authenticated transport. A Lease is a counted claim on
// it. Ticket 06 dials one Connection per Session; the refcount and the
// Manager seam are the extension points for the shared pool and jump chains
// that later tickets add.
package connection

import (
	"container/list"
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	domainconn "github.com/mslxl/natcatty/domain/connection"
	"github.com/mslxl/natcatty/domain/model"
)

// Request describes an endpoint to connect to. Credentials are deliberately
// absent from persisted state: the Manager reads the saved password through
// PasswordSource. Password is the one exception, a one-shot credential for a
// target with no saved Host (Quick Connect); it stays in memory and takes
// precedence over the saved credential sources.
//
// Jumps, when present, are full endpoints reached before the target, ordered
// first = closest to the client. Proxy applies to the first endpoint only.
type Request struct {
	HostID   model.HostID
	Hostname string
	Port     int
	Username string
	// Password is a one-shot plaintext credential for a target that has no
	// saved Host record. Empty resolves credentials through AuthSource or
	// PasswordSource. It is never persisted, logged, or cached.
	Password string
	Jumps    []Hop
	Proxy    *Proxy
	// Network selects the Network Profile used for the first endpoint. Nil
	// keeps today's direct behavior. When non-nil, every failure fails closed
	// through the Provider; the Manager never retries or falls back to a
	// direct dial.
	Network    *NetworkRoute
	Algorithms AlgorithmPolicy
	// ConfigFingerprint is an opaque, non-secret digest of the effective
	// credential selection and connection policy. The Manager only compares
	// it: two requests with different values never share a Connection. The
	// application computes it, so credential references can scope reuse
	// without exposing secret material to the pool.
	ConfigFingerprint string
	// LeaseKind selects the reuse rule. The zero value is LeaseShell.
	LeaseKind LeaseKind
	// AgentForwarding records whether the transport exposes the local agent to
	// the remote Host. A shell requires an exact match; a channel may reuse a
	// forwarding transport but not the reverse.
	AgentForwarding bool
	// ForwardingAgentFingerprint identifies the forwarded agent socket
	// without storing its path in a pool key.
	ForwardingAgentFingerprint string
	// SingleChannel marks a bastion that accepts one session channel. Such a
	// transport is never reused and never serves another lease.
	SingleChannel bool
	// Dedicated asks for a fresh transport that the pool never lends to
	// another lease and never parks for reuse. The host-routed browser uses it
	// so closing a browser cannot disturb a Session and two browsers on one
	// Host never share network state.
	Dedicated bool
	// AcceptedHostKeys are host keys the caller already accepted on another
	// transport for this route. A companion dial pins them as pre-trusted so
	// the same hosts are not prompted a second time. They are matched by
	// hostname, port, key type, and fingerprint, so a different key still
	// fails or prompts.
	AcceptedHostKeys []domainconn.Key
	// HostKeyUnattended rejects an untrusted or changed host key instead of
	// asking. A background companion dial must never open a prompt the user
	// did not start; it fails with KindHostKey so the owner can ask for a
	// reconnect instead.
	HostKeyUnattended bool
	// X11Forwarding requests X11 forwarding on the connection's shell. X11
	// transports never enter the general reuse pool.
	X11Forwarding bool
	// X11Display overrides the local display target. Empty uses DISPLAY or the
	// platform default.
	X11Display string
	// OnX11Notice, when non-nil, receives non-fatal X11 forwarding problems.
	// It runs on the channel goroutine and must not block.
	OnX11Notice func(X11Notice)
	// Keepalive overrides the keepalive schedule. Nil keeps the original
	// 10 s / 3 fallback; a negative Interval disables it.
	Keepalive *KeepalivePolicy
	// OnProgress, when non-nil, receives chain progress. It runs on the dial
	// goroutine and must not block.
	OnProgress func(ChainProgress)
}

// Test connects, authenticates, and verifies the Host key, then releases the
// lease it took. It is the application use case behind the Vault's Test
// connection action.
func (m *Manager) Test(ctx context.Context, req Request) error {
	lease, err := m.Acquire(ctx, req)
	if err != nil {
		return err
	}
	return lease.Release()
}

// DialRequest is what the SSH adapter needs to dial one endpoint. VerifyHostKey
// runs during the handshake, before authentication; returning an error aborts
// the connection. Its context is cancelled when the handshake deadline
// expires, so a queued trust prompt cannot outlive the connection attempt.
//
// Auth carries the ordered attempts, including credential plaintext. It is
// memory-only and must never be persisted or logged. OnAuth, when non-nil, is
// called once with the candidate ID that completed authentication; the value
// is safe to cache because it is a method ID, not a credential.
type DialRequest struct {
	// Label names the target in progress and hop errors. The Manager fills it
	// with the Host label or its address so adapter and Manager annotations
	// agree.
	Label         string
	Hostname      string
	Port          int
	Username      string
	Password      string
	Auth          AuthPlan
	Prompter      AuthPrompter
	OnAuth        func(candidateID string)
	VerifyHostKey func(ctx context.Context, key domainconn.Key) error
	// Jumps are the endpoints reached before the target, ordered first =
	// closest to the client. Each carries its own authentication plan, trust
	// callback, and algorithm policy.
	Jumps []DialHop
	// Algorithms is the target endpoint's negotiation policy.
	Algorithms AlgorithmPolicy
	// Proxy applies to the first endpoint only: the first jump when present,
	// otherwise the target.
	Proxy *Proxy
	// Network is the non-secret Network Profile selection for the first
	// endpoint. It is runtime-only metadata; the adapter uses it to reject a
	// ProxyCommand combination and never reads key material from it.
	Network *NetworkRoute
	// Provider, when non-nil, is the already-opened dial port for Network. The
	// adapter routes the first endpoint and the HTTP/SOCKS proxy server
	// address through it. It is nil when the route has no Network Profile and
	// must never be substituted with a direct dial.
	Provider NetworkProvider
	// X11, when non-nil, enables X11 forwarding for the shell opened on this
	// transport. It is never set on a reused or pooled transport.
	X11 *X11Options
	// OnProgress, when non-nil, receives chain progress on the dial goroutine.
	OnProgress func(ChainProgress)
}

// X11Options configures X11 forwarding for one Connection. Display is the
// optional local display override; an empty value uses DISPLAY or the platform
// default. OnNotice receives non-fatal failures.
type X11Options struct {
	Display  string
	OnNotice func(X11Notice)
}

// DialHop is one jump endpoint as the transport needs it. Password and Auth
// carry credential plaintext in memory only.
type DialHop struct {
	Label         string
	Hostname      string
	Port          int
	Username      string
	Password      string
	Auth          AuthPlan
	Prompter      AuthPrompter
	OnAuth        func(candidateID string)
	VerifyHostKey func(ctx context.Context, key domainconn.Key) error
	Algorithms    AlgorithmPolicy
}

// TerminalSpec is one interactive terminal channel's initial state. Command
// optionally selects a remote command instead of a login shell.
type TerminalSpec struct {
	Cols int
	Rows int
	Term string
	// Command, when non-empty, runs under the allocated PTY instead of the
	// login shell. The channel still behaves as a terminal, so input, output,
	// resize, and exit status use the same path as a shell.
	Command string
}

// Terminal is an interactive terminal channel. Read is output, Write is
// input, Resize changes the remote PTY size, and Close hangs up the channel.
type Terminal interface {
	io.ReadWriteCloser
	Resize(cols, rows int) error
}

// Client is an authenticated SSH transport. The adapter owns the concrete
// client; the application only opens channels and closes it.
type Client interface {
	OpenTerminal(ctx context.Context, spec TerminalSpec) (Terminal, error)
	Close() error
}

// Dialer opens an authenticated transport. Tests provide a fake; the app
// wires adapters/ssh.
type Dialer interface {
	Dial(ctx context.Context, req DialRequest) (Client, error)
}

// PasswordSource reads a Host's saved password. The app bridges the Vault
// secret service; tests provide a fake. The Manager never writes the value
// anywhere.
type PasswordSource interface {
	Password(ctx context.Context, hostID model.HostID) (string, error)
}

// KnownHostRepository persists Known Hosts. The app wires adapters/store;
// tests provide a fake.
type KnownHostRepository interface {
	ListKnownHosts(ctx context.Context) ([]domainconn.KnownHost, error)
	UpsertKnownHost(ctx context.Context, known domainconn.KnownHost) error
}

// PromptDecision is the user's answer to a host-key prompt.
type PromptDecision struct {
	// Trust accepts the key for this connection. False rejects it.
	Trust bool
	// Persist records the key as a Known Host. It is ignored when Trust is
	// false.
	Persist bool
}

// Prompter asks the user to trust an unknown or changed host key. The UI
// implements it; a test provides a fake. A Manager without a Prompter rejects
// untrusted keys, because the trust boundary fails closed.
type Prompter interface {
	Confirm(ctx context.Context, key domainconn.Key) (PromptDecision, error)
}

// Manager opens Connections and reads their credentials, Known Hosts, and
// trust decisions through its ports.
type Manager struct {
	dialer        Dialer
	passwords     PasswordSource
	authSource    AuthSource
	authPrompter  AuthPrompter
	authCache     *AuthMethodCache
	known         KnownHostRepository
	prompter      Prompter
	knownChanged  func()
	newID         func() string
	now           func() time.Time
	idleTTL       time.Duration
	maxIdle       int
	livenessProbe time.Duration
	schedule      timerScheduler
	pool          *pool
	// providers lazily opens one Network Provider per profile. A nil registry
	// means selecting a Network Profile fails closed with KindProvider; it
	// never means "dial directly".
	providers *NetworkProviderRegistry
}

// Option customizes a Manager.
type Option func(*Manager)

// WithPrompter sets the trust prompt. A nil prompter rejects every untrusted
// key.
func WithPrompter(prompter Prompter) Option {
	return func(m *Manager) { m.prompter = prompter }
}

// WithKnownHostsChanged sets the function called after a trust decision has
// been persisted as a Known Host. The Vault uses it to refresh its Known Host
// list without a restart. It runs on the dial goroutine and must not block.
func WithKnownHostsChanged(fn func()) Option {
	return func(m *Manager) { m.knownChanged = fn }
}

// WithAuthSource gives the Manager the Vault-backed authentication resolver.
// Without it, a Manager falls back to the saved password and offers password
// and keyboard-interactive only, which preserves ticket 06 behavior.
func WithAuthSource(source AuthSource) Option {
	return func(m *Manager) { m.authSource = source }
}

// WithAuthPrompter sets the passphrase and keyboard-interactive prompter.
func WithAuthPrompter(prompter AuthPrompter) Option {
	return func(m *Manager) { m.authPrompter = prompter }
}

// WithAuthMethodCache replaces the successful-method cache. A nil value keeps
// the Manager's 512-entry default.
func WithAuthMethodCache(cache *AuthMethodCache) Option {
	return func(m *Manager) {
		if cache != nil {
			m.authCache = cache
		}
	}
}

// WithIDGenerator sets how the Manager names Known Hosts.
func WithIDGenerator(fn func() string) Option {
	return func(m *Manager) {
		if fn != nil {
			m.newID = fn
		}
	}
}

// WithClock sets the Manager's source of time.
func WithClock(fn func() time.Time) Option {
	return func(m *Manager) {
		if fn != nil {
			m.now = fn
		}
	}
}

// WithIdleTTL sets how long a zero-lease Connection parks before it closes.
// Zero means until the Manager closes, matching the original "Until app quit".
func WithIdleTTL(ttl time.Duration) Option {
	return func(m *Manager) { m.idleTTL = ttl }
}

// WithMaxIdleConnections bounds parked Connections. Active Connections are
// never evicted.
func WithMaxIdleConnections(limit int) Option {
	return func(m *Manager) {
		if limit > 0 {
			m.maxIdle = limit
		}
	}
}

// WithLivenessProbe sets how long a shell opened on a reused parked transport
// must survive before it is accepted. Zero disables the probe.
func WithLivenessProbe(duration time.Duration) Option {
	return func(m *Manager) {
		if duration >= 0 {
			m.livenessProbe = duration
		}
	}
}

// WithTimerScheduler replaces wall-clock idle timers. Tests use it to fire a
// parked Connection's deadline deterministically.
func WithTimerScheduler(fn func(time.Duration, func()) (stop func())) Option {
	return func(m *Manager) {
		if fn != nil {
			m.schedule = fn
		}
	}
}

// WithNetworkProviders gives the Manager the Network Provider registry. Without
// it, any Request carrying a Network Route fails closed with KindProvider.
// Provider closure invalidates that profile's idle pooled Connections through
// the registry's close hook.
func WithNetworkProviders(registry *NetworkProviderRegistry) Option {
	return func(m *Manager) {
		m.providers = registry
		if registry != nil {
			registry.SetCloseHook(m.InvalidateNetworkProfile)
		}
	}
}

// NewManager returns a Manager over its ports.
func NewManager(dialer Dialer, passwords PasswordSource, known KnownHostRepository, opts ...Option) *Manager {
	manager := &Manager{
		dialer:        dialer,
		passwords:     passwords,
		authCache:     NewAuthMethodCache(MaxAuthMethodCacheEntries),
		known:         known,
		newID:         newKnownHostID,
		now:           time.Now,
		idleTTL:       DefaultIdleTTL,
		maxIdle:       MaxIdleConnections,
		livenessProbe: DefaultLivenessProbe,
	}
	for _, opt := range opts {
		opt(manager)
	}
	if manager.schedule == nil {
		manager.schedule = func(duration time.Duration, fn func()) func() {
			timer := time.AfterFunc(duration, fn)
			return func() { timer.Stop() }
		}
	}
	manager.pool = newPool(manager.idleTTL, manager.maxIdle, manager.now, manager.schedule)
	return manager
}

// CloseAll closes every pooled Connection, shuts down every Network Provider,
// and stops accepting new ones. The app calls it on quit after closing
// Sessions. Provider shutdown rides on this call; there is no separate app
// lifecycle for the registry.
func (m *Manager) CloseAll() {
	if m == nil {
		return
	}
	if m.pool != nil {
		closeConnections(m.pool.closeAll())
	}
	if m.providers != nil {
		_ = m.providers.CloseAll()
	}
}

// InvalidateNetworkProfile closes idle pooled Connections opened through one
// Network Profile. A profile edit, deletion, or Provider shutdown calls it
// through the registry close hook. Active leases keep their transport so the
// owner sees the failure on its next I/O; that transport is never replaced by a
// direct connection.
func (m *Manager) InvalidateNetworkProfile(profileID string) {
	if m == nil || m.pool == nil || profileID == "" {
		return
	}
	m.pool.invalidateNetworkProfile(profileID)
}

// ActiveNetworkProfileLeases reports how many live leases and in-flight dials
// currently use one Network Profile. The Vault uses it to warn before a delete
// closes the Provider under a live Session. It is advisory runtime state and
// carries no credential material; zero also covers Sessions that do not borrow
// a pooled transport, such as Telnet.
func (m *Manager) ActiveNetworkProfileLeases(profileID string) int {
	if m == nil || m.pool == nil {
		return 0
	}
	return m.pool.activeNetworkProfileLeases(profileID)
}

// Acquire opens a new Connection and returns its first Lease. The caller's
// context bounds dialing, the trust prompt, and authentication; after Acquire
// returns, the Connection owns its transport.
//
// Every jump is resolved independently: its own auth plan, auth-method cache
// entry, and host-key verification run against the same Known Host snapshot.
// A failure is tagged with the endpoint that produced it.
func (m *Manager) Acquire(ctx context.Context, req Request) (*Lease, error) {
	if m.dialer == nil {
		return nil, internalError(ErrNoDialer)
	}

	// A selected Network Profile must have a live Provider before a pooled
	// transport is handed out or a dial starts. Doing it here, ahead of the
	// pool, is what makes reuse fail closed too: a stopped Provider can never
	// leave a parked transport to be silently used again.
	reportChainStatus(req.OnProgress, ChainProviderStarting, networkLabel(req.Network), networkKind(req.Network))
	provider, err := m.acquireProvider(ctx, req.Network)
	if err != nil {
		return nil, err
	}
	reportChainStatus(req.OnProgress, ChainProviderReady, networkLabel(req.Network), networkKind(req.Network))

	endpoint := endpointFor(req)
	kind := req.LeaseKind.orShell()
	reuse, wait, lead := m.pool.begin(endpoint, kind)
	if reuse != nil {
		lease := m.readyLease(reuse)
		lease.reused = true
		return lease, nil
	}
	if wait != nil {
		select {
		case <-wait.done:
			if wait.err != nil {
				var typed *Error
				if errors.As(wait.err, &typed) {
					return nil, wait.err
				}
				return nil, internalError(wait.err)
			}
			lease := m.pool.borrow(wait.conn, endpoint, kind)
			if lease == nil {
				return nil, internalError(ErrClosed)
			}
			lease = m.readyLease(lease)
			lease.reused = true
			return lease, nil
		case <-ctx.Done():
			return nil, classifyDialError(ctx.Err())
		}
	}
	if lead.err != nil {
		return nil, internalError(lead.err)
	}

	conn, err := m.dial(ctx, req, endpoint, provider)
	if completeErr := m.pool.complete(lead, conn, err); completeErr != nil {
		if err != nil {
			return nil, err
		}
		return nil, internalError(completeErr)
	}
	lease := m.pool.borrow(conn, endpoint, kind)
	if lease == nil {
		return nil, internalError(ErrClosed)
	}
	return m.readyLease(lease), nil
}

// reportChainStatus reports a route-level stage. A nil reporter costs nothing;
// a route with no Network Profile has no provider stage to report.
func reportChainStatus(report func(ChainProgress), status ChainStatus, label, detail string) {
	if report == nil || (label == "" && detail == "") {
		return
	}
	report(ChainProgress{Status: status, Label: label, Detail: detail})
}

func networkLabel(route *NetworkRoute) string {
	if route == nil {
		return ""
	}
	return route.Label
}

func networkKind(route *NetworkRoute) string {
	if route == nil {
		return ""
	}
	return route.Kind
}

// acquireProvider opens the live Network Provider for a route's first
// endpoint. Acquire and DialStream call it ahead of any dial so a stopped
// Provider can never leave a parked transport to be silently reused or be
// replaced by a direct connection.
func (m *Manager) acquireProvider(ctx context.Context, network *NetworkRoute) (NetworkProvider, error) {
	if network == nil {
		return nil, nil
	}
	if m.providers == nil {
		return nil, providerRouteError(*network, ProviderPhaseStopped,
			fmt.Errorf("%w: no registry", ErrNetworkProvider))
	}
	opened, err := m.providers.Acquire(ctx, *network)
	if err != nil {
		return nil, err
	}
	if opened == nil {
		return nil, providerRouteError(*network, ProviderPhaseStopped,
			fmt.Errorf("%w: registry returned no provider", ErrNetworkProvider))
	}
	// The registry reuses a live Provider while its profile fingerprint is
	// unchanged, so its phase can have moved since the open. Refuse to reuse
	// a parked transport or start a dial unless the Provider is actually
	// running; a login prompt, a restart, or a dead node must surface as a
	// typed provider failure, never as a direct connection.
	if phase := providerPhase(opened); phase != "" && phase != ProviderPhaseRunning {
		return nil, providerRouteError(*network, phase,
			fmt.Errorf("%w: phase %s", ErrNetworkProviderNotRunning, phase))
	}
	return opened, nil
}

// StreamDialer is a Dialer that can open the raw TCP stream to a target
// without authenticating the final endpoint. The SSH adapter implements it;
// tests provide a fake. A dialer that does not implement it cannot serve a
// routed non-SSH protocol.
type StreamDialer interface {
	DialStream(ctx context.Context, req DialRequest) (net.Conn, error)
}

// DialStream resolves and opens a routed raw stream for a protocol whose
// target speaks something other than SSH (Telnet). Jumps are authenticated
// and host-key verified exactly as for a shell; the target is not, because it
// has no SSH server. The returned stream owns the transport: closing it
// closes the target stream and every jump opened for it. It is not pooled and
// carries no keepalive schedule; the caller's Session owns its lifetime.
func (m *Manager) DialStream(ctx context.Context, req Request) (net.Conn, error) {
	if m.dialer == nil {
		return nil, internalError(ErrNoDialer)
	}
	streamer, ok := m.dialer.(StreamDialer)
	if !ok {
		return nil, &Error{
			Kind:  KindUnsupported,
			Cause: errors.New("connection: the dialer cannot open a routed raw stream"),
		}
	}
	reportChainStatus(req.OnProgress, ChainProviderStarting, networkLabel(req.Network), networkKind(req.Network))
	provider, err := m.acquireProvider(ctx, req.Network)
	if err != nil {
		return nil, err
	}
	reportChainStatus(req.OnProgress, ChainProviderReady, networkLabel(req.Network), networkKind(req.Network))
	known, err := m.knownHosts(ctx)
	if err != nil {
		return nil, err
	}

	total := len(req.Jumps) + 1
	succeeded := make([]string, len(req.Jumps))
	verify := func(verifyCtx context.Context, key domainconn.Key) error {
		return m.verifyHostKey(verifyCtx, key, known, req.HostKeyUnattended)
	}
	username := func(plan AuthPlan, fallback string) string {
		if plan.Username != "" {
			return plan.Username
		}
		return fallback
	}
	dialRequest := DialRequest{
		Proxy:      req.Proxy,
		Network:    req.Network,
		Provider:   provider,
		Algorithms: req.Algorithms,
		OnProgress: req.OnProgress,
		Label:      targetHop(req).LabelOrAddress(),
		Hostname:   req.Hostname,
		Port:       req.Port,
		Username:   req.Username,
	}
	for i, hop := range req.Jumps {
		plan, err := m.authPlan(ctx, requestForHop(hop))
		if err != nil {
			return nil, TagHop(err, i+1, total, hop.LabelOrAddress())
		}
		cacheKey := authCacheKey(hop.Username, hop.Hostname, hop.Port)
		if cached, ok := m.authCache.Get(cacheKey); ok {
			PromoteCachedCandidate(&plan, cached, plan.Mode)
		}
		index := i
		// Legacy mode is inherited additively from the target, exactly as a
		// jump inherits it in dial. The target's own algorithm policy applies
		// to the SSH hops, because the target itself has no handshake.
		algorithms := hop.Algorithms
		algorithms.Legacy = algorithms.Legacy || req.Algorithms.Legacy
		dialRequest.Jumps = append(dialRequest.Jumps, DialHop{
			Label:         hop.LabelOrAddress(),
			Hostname:      hop.Hostname,
			Port:          hop.Port,
			Username:      username(plan, hop.Username),
			Password:      plan.Password,
			Auth:          plan,
			Prompter:      m.authPrompter,
			OnAuth:        func(candidateID string) { succeeded[index] = candidateID },
			VerifyHostKey: verify,
			Algorithms:    algorithms,
		})
	}

	stream, err := streamer.DialStream(ctx, dialRequest)
	if err != nil {
		if req.Network != nil {
			phase := ProviderPhaseRunning
			if provider != nil {
				if reported := providerPhase(provider); reported != "" {
					phase = reported
				}
			}
			err = TagProvider(err, providerInfo(*req.Network, phase))
		}
		if isAuthenticationFailure(err) {
			// A revoked credential must not stay cached for the next attempt.
			index := len(req.Jumps) - 1
			var typed *Error
			if errors.As(err, &typed) && typed.Hop != nil &&
				typed.Hop.Index >= 1 && typed.Hop.Index <= len(req.Jumps) {
				index = typed.Hop.Index - 1
			}
			if index >= 0 && index < len(req.Jumps) {
				hop := req.Jumps[index]
				m.authCache.Delete(authCacheKey(hop.Username, hop.Hostname, hop.Port))
			}
		}
		return nil, err
	}
	for i, hop := range req.Jumps {
		if succeeded[i] != "" {
			m.authCache.Put(authCacheKey(hop.Username, hop.Hostname, hop.Port), succeeded[i])
		}
	}
	return stream, nil
}

// readyLease arms the reused-shell liveness probe. Only a shell opened on a
// transport that was parked needs it; a live transport already proved itself.
func (m *Manager) readyLease(lease *Lease) *Lease {
	if lease != nil && lease.kind == LeaseShell && lease.fromIdle &&
		m.livenessProbe > 0 && lease.conn.needsLivenessCheck() {
		lease.probeDuration = m.livenessProbe
	}
	return lease
}

// dial opens a physical transport and returns its first Connection. provider is
// the live dial port for req.Network, or nil when the route selects no Network
// Profile.
func (m *Manager) dial(ctx context.Context, req Request, endpoint endpointConfig, provider NetworkProvider) (*Connection, error) {
	known, err := m.knownHosts(ctx)
	if err != nil {
		return nil, err
	}
	// A companion dial inherits the host identities its owner already accepted
	// on another transport. They are pinned by hostname, port, key type, and
	// fingerprint, so they trust exactly the keys that were seen, not the whole
	// endpoint.
	known = append(known, acceptedKnownHosts(req.AcceptedHostKeys)...)

	total := len(req.Jumps) + 1
	type endpointPlan struct {
		hop      Hop
		plan     AuthPlan
		cacheKey string
	}
	endpoints := make([]endpointPlan, 0, total)
	for i, hop := range req.Jumps {
		plan, err := m.authPlan(ctx, requestForHop(hop))
		if err != nil {
			return nil, TagHop(err, i+1, total, hop.LabelOrAddress())
		}
		endpoints = append(endpoints, endpointPlan{
			hop:      hop,
			plan:     plan,
			cacheKey: authCacheKey(hop.Username, hop.Hostname, hop.Port),
		})
	}
	plan, err := m.authPlan(ctx, req)
	if err != nil {
		target := targetHop(req)
		return nil, TagHop(err, total, total, target.LabelOrAddress())
	}
	endpoints = append(endpoints, endpointPlan{
		hop:      targetHop(req),
		plan:     plan,
		cacheKey: authCacheKey(req.Username, req.Hostname, req.Port),
	})

	// Promote a cached successful method per endpoint. The cache stores method
	// IDs, never credentials.
	for i := range endpoints {
		if cached, ok := m.authCache.Get(endpoints[i].cacheKey); ok {
			PromoteCachedCandidate(&endpoints[i].plan, cached, endpoints[i].plan.Mode)
		}
	}

	succeeded := make([]string, total)
	accepted := &hostKeyAcceptance{}
	// acceptedKeys collects every key the handshake trusted, in hop order. A
	// later companion dial replays it instead of prompting for the same hosts.
	acceptedKeys := make([]domainconn.Key, 0, total)
	var acceptedKeysMu sync.Mutex
	verify := func(verifyCtx context.Context, key domainconn.Key) error {
		// x/crypto/ssh runs the verifier again on every key exchange. The Known
		// Host snapshot above is fixed for this dial, so a key trusted earlier in
		// this Connection is remembered here and a rekey presenting it answers
		// without prompting again. A different key is not remembered and still
		// verifies (and can fail closed).
		if accepted.has(key) {
			return nil
		}
		if err := m.verifyHostKey(verifyCtx, key, known, req.HostKeyUnattended); err != nil {
			return err
		}
		accepted.add(key)
		acceptedKeysMu.Lock()
		acceptedKeys = append(acceptedKeys, key)
		acceptedKeysMu.Unlock()
		return nil
	}
	username := func(plan AuthPlan, fallback string) string {
		if plan.Username != "" {
			return plan.Username
		}
		return fallback
	}

	dialRequest := DialRequest{
		Proxy:      req.Proxy,
		Network:    req.Network,
		Provider:   provider,
		Algorithms: req.Algorithms,
		OnProgress: req.OnProgress,
	}
	if req.X11Forwarding {
		dialRequest.X11 = &X11Options{
			Display:  req.X11Display,
			OnNotice: req.OnX11Notice,
		}
	}
	for i := range endpoints {
		endpoint := &endpoints[i]
		index := i
		onAuth := func(candidateID string) { succeeded[index] = candidateID }

		if i < len(req.Jumps) {
			// Legacy mode is inherited additively from the target; ECDSA-skip
			// and explicit overrides stay strictly per-hop.
			algorithms := endpoint.hop.Algorithms
			algorithms.Legacy = algorithms.Legacy || req.Algorithms.Legacy
			dialRequest.Jumps = append(dialRequest.Jumps, DialHop{
				Label:         endpoint.hop.LabelOrAddress(),
				Hostname:      endpoint.hop.Hostname,
				Port:          endpoint.hop.Port,
				Username:      username(endpoint.plan, endpoint.hop.Username),
				Password:      endpoint.plan.Password,
				Auth:          endpoint.plan,
				Prompter:      m.authPrompter,
				OnAuth:        onAuth,
				VerifyHostKey: verify,
				Algorithms:    algorithms,
			})
			continue
		}

		dialRequest.Label = endpoint.hop.LabelOrAddress()
		dialRequest.Hostname = endpoint.hop.Hostname
		dialRequest.Port = endpoint.hop.Port
		dialRequest.Username = username(endpoint.plan, endpoint.hop.Username)
		dialRequest.Password = endpoint.plan.Password
		dialRequest.Auth = endpoint.plan
		dialRequest.Prompter = m.authPrompter
		dialRequest.OnAuth = onAuth
		dialRequest.VerifyHostKey = verify
	}

	client, err := m.dialer.Dial(ctx, dialRequest)
	if err != nil {
		classified := classifyDialError(err)
		if req.Network != nil {
			// Keep the transport's Kind: an unreachable target stays
			// KindNetwork and an expired deadline stays KindTimeout. Only the
			// provider context is added, with the Provider's live phase when it
			// reports one, and the failure is never retried through a direct
			// dial.
			phase := ProviderPhaseRunning
			if provider != nil {
				if reported := providerPhase(provider); reported != "" {
					phase = reported
				}
			}
			classified = TagProvider(classified, providerInfo(*req.Network, phase))
		}
		if isAuthenticationFailure(classified) {
			// A failed login means the cached method may have been revoked or
			// the server's policy changed; try every method next time. Clear
			// only the endpoint that failed.
			index := total - 1
			var typed *Error
			if errors.As(classified, &typed) && typed.Hop != nil &&
				typed.Hop.Index >= 1 && typed.Hop.Index <= total {
				index = typed.Hop.Index - 1
			}
			m.authCache.Delete(endpoints[index].cacheKey)
		}
		return nil, classified
	}
	for i := range endpoints {
		if succeeded[i] != "" {
			m.authCache.Put(endpoints[i].cacheKey, succeeded[i])
		}
	}
	conn := newPooledConnection(client, endpoint, m)
	conn.acceptedHostKeys = acceptedKeys
	conn.startKeepalive(endpoint.keepalive, func() { m.pool.discard(conn, "keepalive") })
	return conn, nil
}

// acceptedKnownHosts turns keys accepted on another transport into Known Host
// records for classification. They are not persisted: the caller's trust was
// for that live route, and the dedicated dial only needs to avoid asking the
// same question twice. An empty ID keeps them from being mistaken for stored
// records.
func acceptedKnownHosts(keys []domainconn.Key) []domainconn.KnownHost {
	if len(keys) == 0 {
		return nil
	}
	records := make([]domainconn.KnownHost, 0, len(keys))
	for _, key := range keys {
		records = append(records, domainconn.KnownHost{
			Hostname:    key.Hostname,
			Port:        key.Port,
			KeyType:     key.KeyType,
			PublicKey:   key.PublicKey,
			Fingerprint: key.Fingerprint,
		})
	}
	return records
}

// requestForHop turns a jump Hop into the Request an AuthSource consumes. A
// one-shot password belongs to a jump with no saved Host, so it travels into
// the request: authPlan offers it directly, and no credential source is
// consulted for such a jump.
func requestForHop(hop Hop) Request {
	return Request{
		HostID:   hop.HostID,
		Hostname: hop.Hostname,
		Port:     hop.Port,
		Username: hop.Username,
		Password: hop.Password,
	}
}

// targetHop is the target endpoint as a Hop, for labels and error context.
func targetHop(req Request) Hop {
	return Hop{
		HostID:   req.HostID,
		Hostname: req.Hostname,
		Port:     req.Port,
		Username: req.Username,
	}
}

// authPlan resolves the Host's authentication material. Without a Vault-backed
// AuthSource, it preserves the ticket 06 behavior of using the saved password
// and offering password plus keyboard-interactive.
func (m *Manager) authPlan(ctx context.Context, req Request) (AuthPlan, error) {
	// A one-shot credential belongs to a target that has no saved Host, so no
	// AuthSource can resolve it. It is offered as password authentication.
	if req.Password != "" {
		return BuildAuthPlan(AuthSpec{
			Username: req.Username,
			Mode:     AuthModePassword,
			Password: req.Password,
		}), nil
	}
	if m.authSource != nil {
		plan, err := m.authSource.AuthPlan(ctx, req)
		if err != nil {
			var typed *Error
			if errors.As(err, &typed) {
				return AuthPlan{}, err
			}
			if errors.Is(err, context.Canceled) {
				return AuthPlan{}, cancelledError(err)
			}
			if errors.Is(err, context.DeadlineExceeded) {
				return AuthPlan{}, timeoutError(err)
			}
			return AuthPlan{}, internalError(err)
		}
		if plan.Mode == "" {
			plan.Mode = AuthModeAuto
		}
		plan.HostID = req.HostID
		return plan, nil
	}

	password, err := m.password(ctx, req.HostID)
	if err != nil {
		return AuthPlan{}, err
	}
	plan := BuildAuthPlan(AuthSpec{
		Username: req.Username,
		Mode:     AuthModePassword,
		Password: password,
	})
	plan.HostID = req.HostID
	return plan, nil
}

func authCacheKey(username, hostname string, port int) string {
	if port == 0 {
		port = 22
	}
	return fmt.Sprintf("%s@%s:%d", username, hostname, port)
}

// isAuthenticationFailure reports whether a classified failure was a refused
// login. It is the only class that invalidates the method cache.
func isAuthenticationFailure(err error) bool {
	var typed *Error
	return errors.As(err, &typed) && typed.Kind == KindAuth
}

// password reads the saved credential. A missing credential is an auth error,
// not a storage error: the user can fix it by editing the Host.
func (m *Manager) password(ctx context.Context, hostID model.HostID) (string, error) {
	if m.passwords == nil {
		return "", authError(ErrNoCredentials)
	}
	value, err := m.passwords.Password(ctx, hostID)
	if err != nil {
		var typed *Error
		if errors.As(err, &typed) {
			return "", err
		}
		if errors.Is(err, context.Canceled) {
			return "", cancelledError(err)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return "", timeoutError(err)
		}
		return "", authError(err)
	}
	return value, nil
}

func (m *Manager) knownHosts(ctx context.Context) ([]domainconn.KnownHost, error) {
	if m.known == nil {
		return nil, internalError(errors.New("connection: no Known Host store"))
	}
	known, err := m.known.ListKnownHosts(ctx)
	if err != nil {
		var typed *Error
		if errors.As(err, &typed) {
			return nil, err
		}
		if errors.Is(err, context.Canceled) {
			return nil, cancelledError(err)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, timeoutError(err)
		}
		return nil, internalError(err)
	}
	return known, nil
}

// hostKeyAcceptance remembers the keys trusted for the lifetime of one
// Connection. The Known Host snapshot is read once per dial, so without this a
// key the user trusted on the first key exchange would prompt again on rekey.
// It is scoped by hostname, port, and fingerprint so a different endpoint (or a
// changed key) is always verified.
type hostKeyAcceptance struct {
	mu   sync.Mutex
	seen map[string]struct{}
}

func hostKeyAcceptanceKey(key domainconn.Key) string {
	fingerprint := key.Fingerprint
	// An OpenSSH host certificate is identified by its stable trust anchor so a
	// renewal inside one Connection does not look like a changed key.
	if key.IsHostCertificate {
		if key.CertificateCAFingerprint != "" {
			fingerprint = key.CertificateCAFingerprint
		} else if key.CertificateKeyFingerprint != "" {
			fingerprint = key.CertificateKeyFingerprint
		}
	}
	return fmt.Sprintf("%s\x00%d\x00%s", key.Hostname, key.Port, fingerprint)
}

func (a *hostKeyAcceptance) has(key domainconn.Key) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, ok := a.seen[hostKeyAcceptanceKey(key)]
	return ok
}

func (a *hostKeyAcceptance) add(key domainconn.Key) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.seen == nil {
		a.seen = make(map[string]struct{})
	}
	a.seen[hostKeyAcceptanceKey(key)] = struct{}{}
}

// verifyHostKey classifies the live key and asks the user when the key is not
// already trusted. A host certificate matches a Known Host under its embedded
// key or signing CA, so renewal does not prompt; an unknown CA or key still
// does. Trust upserts the Known Host before authentication starts. An
// unattended dial never prompts: an untrusted or changed key fails closed with
// ErrHostKeyUnverified so its owner can tell the user to reconnect.
func (m *Manager) verifyHostKey(ctx context.Context, key domainconn.Key, known []domainconn.KnownHost, unattended bool) error {
	classified := domainconn.ClassifyKey(known, key)
	if classified.PublicKey == "" {
		classified.PublicKey = key.PublicKey
	}
	if classified.Status == domainconn.StatusTrusted {
		return nil
	}
	if unattended {
		return hostKeyError(fmt.Errorf("%w: %s:%d %s", ErrHostKeyUnverified,
			key.Hostname, key.Port, key.KeyType))
	}
	if m.prompter == nil {
		return hostKeyError(ErrHostKeyRejected)
	}

	decision, err := m.prompter.Confirm(ctx, classified)
	if err != nil {
		var typed *Error
		if errors.As(err, &typed) {
			return err
		}
		if errors.Is(err, context.Canceled) {
			return cancelledError(err)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return timeoutError(err)
		}
		return hostKeyError(err)
	}
	if !decision.Trust {
		return hostKeyError(ErrHostKeyRejected)
	}
	if !decision.Persist {
		return nil
	}

	record := domainconn.NewKnownHost(m.newID(), classified, m.now())
	if classified.KnownHostID != "" {
		record.ID = classified.KnownHostID
	}
	if err := m.known.UpsertKnownHost(ctx, record); err != nil {
		return internalError(err)
	}
	// A trust decision is durable now: tell the Vault so the Known Hosts view
	// shows it at once instead of waiting for the next reload.
	if m.knownChanged != nil {
		m.knownChanged()
	}
	return nil
}

// classifyDialError maps an adapter failure to a typed connection error. An
// adapter that already returns *Error keeps its classification.
func classifyDialError(err error) error {
	if err == nil {
		return nil
	}
	var typed *Error
	if errors.As(err, &typed) {
		return err
	}
	if errors.Is(err, context.Canceled) {
		return cancelledError(err)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return timeoutError(err)
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		if netErr.Timeout() {
			return timeoutError(err)
		}
		return networkError(err)
	}
	return networkError(err)
}

// KeepaliveClient is implemented by transports that can send an
// openssh-style keepalive request. A failed request counts toward the
// configured unanswered-probe limit.
type KeepaliveClient interface {
	Keepalive() error
}

// VersionedClient is implemented by transports that know the server's SSH
// identification banner. The pool uses it to skip the reused-shell liveness
// probe for OpenSSH and Dropbear, which multiplex cleanly.
type VersionedClient interface {
	RemoteVersion() string
}

// LivenessClient is implemented by transports that can report, without a
// network round trip, whether the physical peer is still connected. The pool
// consults it before handing a shared or parked transport to another lease,
// and again before parking one: a transport whose peer vanished while no
// operation was in flight would otherwise be reused and fail the next
// channel open instead of dialing.
type LivenessClient interface {
	Alive() bool
}

// Connection is one authenticated transport with a lease count. It is the
// application's owner of the adapter's Client; the UI and domain never see it.
type Connection struct {
	mu     sync.Mutex
	client Client
	refs   int
	closed bool
	// done closes when the physical transport is closed or discarded, so a
	// forwarding rule can stop reporting active after its transport dies.
	done chan struct{}
	// idle is true while the Connection is parked with no leases.
	idle      bool
	idleSince time.Time
	endpoint  endpointConfig
	// acceptedHostKeys records the keys this transport trusted during its
	// handshake, pinned to the hop they arrived on. A companion dial replays
	// them so the same hosts are not prompted again.
	acceptedHostKeys []domainconn.Key
	// allowIdlePark is false for single-channel, X11, and vendor bastions
	// that cannot host a later shell.
	allowIdlePark bool
	lruElement    *list.Element
	stopTimer     func()
	keepaliveStop chan struct{}
	onZero        func(*Connection)
	onDiscard     func(*Connection, string)
}

func newConnection(client Client) *Connection {
	return &Connection{client: client, done: make(chan struct{})}
}

func newPooledConnection(client Client, endpoint endpointConfig, manager *Manager) *Connection {
	return &Connection{
		client:        client,
		done:          make(chan struct{}),
		endpoint:      endpoint,
		allowIdlePark: !endpoint.noReuse && RemoteAllowsIdleParkedShellReuse(remoteVersion(client)),
		onZero:        manager.pool.park,
		onDiscard:     manager.pool.discard,
	}
}

// acquire takes a reference and returns a Lease. It returns nil when the
// connection is closed, mirroring a pool that has discarded it.
func (c *Connection) acquire() *Lease {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.refs++
	return &Lease{conn: c, kind: LeaseShell}
}

// release drops a reference. The last release either returns the Connection
// to idle parking or closes it when it has no pool owner.
func (c *Connection) release() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.refs--
	zero := c.refs <= 0
	onZero := c.onZero
	var client Client
	if zero && onZero == nil {
		c.closed = true
		c.closeDoneLocked()
		client = c.client
		c.client = nil
	}
	c.mu.Unlock()
	if !zero {
		return nil
	}
	if onZero != nil {
		onZero(c)
		return nil
	}
	if client != nil {
		return client.Close()
	}
	return nil
}

// discard removes a Connection that can no longer be reused and closes it.
func (c *Connection) discard(reason string) {
	if c.onDiscard != nil {
		c.onDiscard(c, reason)
		return
	}
	_ = c.closeTransport(reason)
}

// closeTransport closes the physical transport exactly once.
func (c *Connection) closeTransport(reason string) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.closeDoneLocked()
	c.idle = false
	client := c.client
	c.client = nil
	stop := c.keepaliveStop
	c.keepaliveStop = nil
	c.mu.Unlock()
	if stop != nil {
		close(stop)
	}
	if client != nil {
		return client.Close()
	}
	return nil
}

func (c *Connection) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

// closeDoneLocked signals transport death exactly once. The caller owns the
// lock that guards closed.
func (c *Connection) closeDoneLocked() {
	if c.done == nil {
		c.done = make(chan struct{})
		close(c.done)
		return
	}
	select {
	case <-c.done:
	default:
		close(c.done)
	}
}

func remoteVersion(client Client) string {
	if versioned, ok := client.(VersionedClient); ok {
		return versioned.RemoteVersion()
	}
	return ""
}

// needsLivenessCheck reports whether a shell opened on this parked transport
// must survive the settle probe.
func (c *Connection) needsLivenessCheck() bool {
	c.mu.Lock()
	client := c.client
	c.mu.Unlock()
	return RemoteNeedsReusedShellLivenessCheck(remoteVersion(client))
}

// startKeepalive sends keepalive requests until the transport closes or the
// configured number of consecutive requests go unanswered.
func (c *Connection) startKeepalive(policy KeepalivePolicy, onFailure func()) {
	policy = policy.resolved()
	client, ok := c.client.(KeepaliveClient)
	if !ok || policy.Interval <= 0 || policy.CountMax <= 0 {
		return
	}
	stop := make(chan struct{})
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.keepaliveStop = stop
	c.mu.Unlock()

	go func() {
		ticker := time.NewTicker(policy.Interval)
		defer ticker.Stop()
		failures := 0
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				c.mu.Lock()
				closed := c.closed
				c.mu.Unlock()
				if closed {
					return
				}
				if err := client.Keepalive(); err != nil {
					failures++
					if failures >= policy.CountMax {
						onFailure()
						return
					}
					continue
				}
				failures = 0
			}
		}
	}()
}

// ForwardingClient is the forwarding capability of an authenticated
// transport. DialContext opens a channel through the SSH Host; ListenTCP asks
// the SSH Host to listen for remote forwarding.
type ForwardingClient interface {
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
	ListenTCP(address string) (net.Listener, error)
}

// ErrForwardingUnavailable reports a transport that cannot forward, such as a
// test fake or a vendor client without direct-tcpip support.
var ErrForwardingUnavailable = errors.New("connection: forwarding unavailable")

// Subsystem is an open SSH subsystem channel. Its bytes are the subsystem's
// protocol; the caller owns the framing. Closing it closes the channel.
type Subsystem interface {
	io.ReadWriteCloser
}

// SubsystemClient is the named-subsystem capability of an authenticated
// transport. The SFTP adapter opens "sftp" and hands the stream to its
// protocol library; the connection layer never parses it.
type SubsystemClient interface {
	OpenSubsystem(ctx context.Context, name string) (Subsystem, error)
}

// ErrSubsystemUnavailable reports a transport that cannot open a named
// subsystem, such as a test fake or a server with subsystem requests disabled.
var ErrSubsystemUnavailable = errors.New("connection: subsystem unavailable")

// ErrBindConflict reports a forwarding listener the SSH Host refused to bind.
// It is permanent: retrying the same address cannot succeed.
var ErrBindConflict = errors.New("connection: forwarding bind conflict")

// Lease is a counted claim on a Connection. It is safe to release more than
// once.
type Lease struct {
	conn *Connection
	kind LeaseKind
	// fromIdle records that the lease woke a parked transport. A shell opened
	// on one needs the 350 ms liveness probe.
	fromIdle      bool
	probeDuration time.Duration
	// reused records that the transport already existed when this lease was
	// taken, so a protocol that must not add a channel to a live peer (SFTP
	// over a single-channel bastion) can refuse.
	reused bool
	mu     sync.Mutex
	// released reports that Release or Discard already ran.
	released bool
}

// ReusedFromIdle reports whether this lease woke a parked Connection.
func (l *Lease) ReusedFromIdle() bool { return l != nil && l.fromIdle }

// Alive reports whether the leased transport can still serve a channel: the
// lease is not released, the Connection is not closed or discarded, its Done
// signal is open, and a transport with a cheap liveness capability reports
// its peer connected. It never performs a network round trip.
func (l *Lease) Alive() bool {
	if l == nil || l.conn == nil {
		return false
	}
	l.mu.Lock()
	released := l.released
	l.mu.Unlock()
	if released {
		return false
	}
	return l.conn.alive()
}

// alive is the Connection-level liveness check behind Lease.Alive and the
// pool's candidate validation.
func (c *Connection) alive() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.aliveLocked()
}

// aliveLocked is alive with c.mu held. The optional transport probe runs
// under that lock; it takes only the adapter's own lock and never calls back
// into the Connection.
func (c *Connection) aliveLocked() bool {
	if c.closed || c.client == nil {
		return false
	}
	if c.done != nil {
		select {
		case <-c.done:
			return false
		default:
		}
	}
	if probe, ok := c.client.(LivenessClient); ok {
		return probe.Alive()
	}
	return true
}

// Done closes when the leased Connection's transport is closed or discarded.
// A forwarding rule uses it to leave the active state when the transport dies.
func (l *Lease) Done() <-chan struct{} {
	if l == nil || l.conn == nil {
		done := make(chan struct{})
		close(done)
		return done
	}
	return l.conn.done
}

// Forwarding returns the leased Connection's forwarding capability. A released
// lease, a closed Connection, and a transport that cannot forward all fail
// closed.
func (l *Lease) Forwarding() (ForwardingClient, error) {
	if l == nil {
		return nil, ErrClosed
	}
	l.mu.Lock()
	released := l.released
	l.mu.Unlock()
	if released || l.conn == nil {
		return nil, ErrClosed
	}
	l.conn.mu.Lock()
	client := l.conn.client
	closed := l.conn.closed
	l.conn.mu.Unlock()
	if closed || client == nil {
		return nil, ErrClosed
	}
	forwarding, ok := client.(ForwardingClient)
	if !ok {
		return nil, unsupportedError(ErrForwardingUnavailable)
	}
	return forwarding, nil
}

// Subsystem opens a named subsystem channel on the leased Connection. A
// released lease, a closed Connection, and a transport without subsystem
// support fail closed. The caller closes the returned channel; the lease
// keeps the underlying transport alive until then.
func (l *Lease) Subsystem(ctx context.Context, name string) (Subsystem, error) {
	if l == nil {
		return nil, ErrClosed
	}
	l.mu.Lock()
	released := l.released
	l.mu.Unlock()
	if released || l.conn == nil {
		return nil, ErrClosed
	}
	l.conn.mu.Lock()
	client := l.conn.client
	closed := l.conn.closed
	l.conn.mu.Unlock()
	if closed || client == nil {
		return nil, ErrClosed
	}
	subsystem, ok := client.(SubsystemClient)
	if !ok {
		return nil, unsupportedError(ErrSubsystemUnavailable)
	}
	stream, err := subsystem.OpenSubsystem(ctx, name)
	if err != nil {
		return nil, classifyDialError(err)
	}
	return stream, nil
}

// OpenTerminal opens an interactive terminal channel on the leased Connection.
// It runs a login shell unless the spec selects a command. When the lease woke
// a parked transport whose server banner is unknown, the channel must survive
// the liveness window first; a transport that dies immediately is discarded and
// reported as a stale-transport failure.
func (l *Lease) OpenTerminal(ctx context.Context, spec TerminalSpec) (Terminal, error) {
	l.mu.Lock()
	released := l.released
	l.mu.Unlock()
	if released || l.conn == nil {
		return nil, ErrClosed
	}

	l.conn.mu.Lock()
	client := l.conn.client
	closed := l.conn.closed
	l.conn.mu.Unlock()
	if closed || client == nil {
		return nil, ErrClosed
	}

	terminal, err := client.OpenTerminal(ctx, spec)
	if err != nil {
		return nil, classifyDialError(err)
	}
	if l.kind == LeaseShell && l.probeDuration > 0 {
		probed, alive := probeReusedTerminal(terminal, l.probeDuration)
		if !alive {
			l.conn.discard("reused-shell-liveness")
			return nil, staleTransportError()
		}
		terminal = probed
	}
	return terminal, nil
}

// Discard abandons the Connection after the transport proved unusable. The
// lease is released and the physical transport is closed instead of parked.
func (l *Lease) Discard() error {
	l.mu.Lock()
	if l.released {
		l.mu.Unlock()
		return nil
	}
	l.released = true
	l.mu.Unlock()
	if l.conn != nil {
		l.conn.discard("discarded")
	}
	return nil
}

// Release drops the lease. The last lease parks the Connection for reuse, or
// closes it when it has no pool owner.
func (l *Lease) Release() error {
	l.mu.Lock()
	if l.released {
		l.mu.Unlock()
		return nil
	}
	l.released = true
	l.mu.Unlock()
	if l.conn == nil {
		return nil
	}
	return l.conn.release()
}

// knownHostIDEncoding is Crockford's base32, the alphabet ULIDs use.
var knownHostIDEncoding = base32.NewEncoding("0123456789ABCDEFGHJKMNPQRSTVWXYZ").WithPadding(base32.NoPadding)

// newKnownHostID returns a ULID for a Known Host.
func newKnownHostID() string {
	var id [16]byte
	milliseconds := uint64(time.Now().UnixMilli())
	id[0] = byte(milliseconds >> 40)
	id[1] = byte(milliseconds >> 32)
	id[2] = byte(milliseconds >> 24)
	id[3] = byte(milliseconds >> 16)
	id[4] = byte(milliseconds >> 8)
	id[5] = byte(milliseconds)
	if _, err := rand.Read(id[6:]); err != nil {
		binary.BigEndian.PutUint64(id[8:], uint64(time.Now().UnixNano()))
	}
	return knownHostIDEncoding.EncodeToString(id[:])
}
