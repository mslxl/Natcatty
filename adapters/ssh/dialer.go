// Package ssh is the x/crypto/ssh transport adapter. It dials one endpoint or a
// jump chain, verifies every hop's host key through the application's callback,
// authenticates each hop with its own plan, and opens interactive shell
// channels on the final endpoint. It owns no trust state and makes no trust
// decision: a callback runs before authentication and its error aborts the
// handshake.
package ssh

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	xssh "golang.org/x/crypto/ssh"

	appconnection "github.com/mslxl/natcatty/application/connection"
	domainconn "github.com/mslxl/natcatty/domain/connection"
)

// Defaults mirror the original transport's separate timers: 20 seconds to
// establish TCP and 120 seconds to become authenticated.
const (
	defaultDialTimeout = 20 * time.Second
	defaultAuthTimeout = 120 * time.Second
	defaultSSHPort     = 22
)

// DialFunc establishes the raw transport. Tests replace it to use an
// in-process SSH server.
type DialFunc func(ctx context.Context, network, address string) (net.Conn, error)

// Dialer opens authenticated SSH transports with x/crypto/ssh.
type Dialer struct {
	dial         DialFunc
	agentDial    AgentDialFunc
	processStart ProcessStartFunc
	// proxyCommandUnavailable closes the ProxyCommand transport on a platform
	// whose process support has not passed device acceptance. It is checked
	// before a command is substituted or a process is started.
	proxyCommandUnavailable bool
	dialTimeout             time.Duration
	authTimeout             time.Duration
	ciphers                 []string
	keyExchanges            []string
	macs                    []string
	hostKeyAlgos            []string
	x11Local                X11LocalFactory
	skAgent                 appconnection.SecurityKeyAgent
	skDeadline              time.Duration
}

// Option customizes a Dialer.
type Option func(*Dialer)

// WithDialFunc replaces the TCP dialer.
func WithDialFunc(fn DialFunc) Option {
	return func(d *Dialer) {
		if fn != nil {
			d.dial = fn
		}
	}
}

// WithAgentDial replaces the local SSH agent transport. Tests use an
// in-memory agent; production uses SSH_AUTH_SOCK on Unix and the OpenSSH named
// pipe on Windows.
func WithAgentDial(fn AgentDialFunc) Option {
	return func(d *Dialer) {
		if fn != nil {
			d.agentDial = fn
		}
	}
}

// WithSecurityKeyAgent replaces the hardware security key provider. Production
// uses the same agent transport as WithAgentDial; tests and the self-test
// inject an in-process fake agent.
func WithSecurityKeyAgent(agent appconnection.SecurityKeyAgent) Option {
	return func(d *Dialer) {
		if agent != nil {
			d.skAgent = agent
		}
	}
}

// WithSecurityKeyDeadline replaces the device deadline. Zero keeps the
// application default of 30 seconds; tests inject a short deadline.
func WithSecurityKeyDeadline(deadline time.Duration) Option {
	return func(d *Dialer) {
		if deadline > 0 {
			d.skDeadline = deadline
		}
	}
}

// WithProcessStart replaces ProxyCommand process spawning. Tests use an
// in-process helper; production uses the platform process seam.
func WithProcessStart(fn ProcessStartFunc) Option {
	return func(d *Dialer) {
		if fn != nil {
			d.processStart = fn
		}
	}
}

// WithProxyCommandUnavailable disables ProxyCommand for a platform whose
// process support has not passed device acceptance. The transport then fails
// with KindUnsupported before any process starts or any direct dial happens.
func WithProxyCommandUnavailable() Option {
	return func(d *Dialer) { d.proxyCommandUnavailable = true }
}

// WithX11Local replaces the local X11 display seam. Tests inject an in-process
// X server; production uses platform/xauth.
func WithX11Local(fn X11LocalFactory) Option {
	return func(d *Dialer) {
		if fn != nil {
			d.x11Local = fn
		}
	}
}

// WithTimeouts sets the TCP dial and authentication-ready deadlines. A zero
// duration keeps the default for that timer.
func WithTimeouts(dialTimeout, authTimeout time.Duration) Option {
	return func(d *Dialer) {
		if dialTimeout > 0 {
			d.dialTimeout = dialTimeout
		}
		if authTimeout > 0 {
			d.authTimeout = authTimeout
		}
	}
}

// WithAlgorithms replaces the transport's base offer. A nil or empty list
// keeps the default for that category. Each endpoint's Host policy is applied
// on top of this base, so a per-hop override still wins.
func WithAlgorithms(ciphers, keyExchanges, macs, hostKeys []string) Option {
	return func(d *Dialer) {
		if len(ciphers) > 0 {
			d.ciphers = copyStrings(ciphers)
		}
		if len(keyExchanges) > 0 {
			d.keyExchanges = copyStrings(keyExchanges)
		}
		if len(macs) > 0 {
			d.macs = copyStrings(macs)
		}
		if len(hostKeys) > 0 {
			d.hostKeyAlgos = copyStrings(hostKeys)
		}
	}
}

// NewDialer returns an SSH dialer over x/crypto/ssh.
func NewDialer(opts ...Option) *Dialer {
	dialer := &Dialer{
		dial:         (&net.Dialer{}).DialContext,
		agentDial:    defaultAgentDial,
		dialTimeout:  defaultDialTimeout,
		authTimeout:  defaultAuthTimeout,
		ciphers:      copyStrings(defaultCiphers),
		keyExchanges: copyStrings(defaultKeyExchanges),
		macs:         copyStrings(defaultMACs),
		hostKeyAlgos: copyStrings(defaultHostKeys),
		x11Local:     defaultX11Local,
	}
	for _, opt := range opts {
		opt(dialer)
	}
	return dialer
}

var _ appconnection.Dialer = (*Dialer)(nil)

// securityKeyService returns the application policy for hardware keys. When no
// provider was injected, an agent-backed provider reuses the dialer's agent
// transport, so an in-process agent in a test is enough for the whole path.
func (d *Dialer) securityKeyService() appconnection.SecurityKeyService {
	agent := d.skAgent
	if agent == nil {
		agent = NewSecurityKeyAgent(WithSecurityKeyAgentDial(d.agentDial))
	}
	return appconnection.SecurityKeyService{Agent: agent, Deadline: d.skDeadline}
}

// endpoint is one chain member: a jump, or the target when it is the last
// element. Each endpoint carries its own trust callback and auth plan.
type endpoint struct {
	label      string
	hostname   string
	port       int
	username   string
	password   string
	auth       appconnection.AuthPlan
	prompter   appconnection.AuthPrompter
	onAuth     func(candidateID string)
	verify     func(ctx context.Context, key domainconn.Key) error
	algorithms appconnection.AlgorithmPolicy
}

func (e endpoint) portOr22() int {
	if e.port == 0 {
		return defaultSSHPort
	}
	return e.port
}

func (e endpoint) address() string {
	return net.JoinHostPort(e.hostname, strconv.Itoa(e.portOr22()))
}

// keyExchangeGuard answers the host-key callback for one Connection. The first
// key it sees is checked through the application's verifier; a later key
// exchange (rekey) that presents that same key is answered synchronously with
// nil and never reaches the user again. A different key is not remembered, so
// a mid-session key change still verifies, prompts, and can fail closed.
type keyExchangeGuard struct {
	mu       sync.Mutex
	accepted []byte
}

// verifyKey reports whether blob is the key already accepted for this
// connection, and otherwise runs the application verifier before remembering
// it. It is safe to call from concurrent key exchanges.
func (g *keyExchangeGuard) verifyKey(ctx context.Context, blob []byte, verify func(context.Context, domainconn.Key) error, key domainconn.Key) error {
	g.mu.Lock()
	unchanged := len(g.accepted) > 0 && bytes.Equal(g.accepted, blob)
	g.mu.Unlock()
	if unchanged {
		return nil
	}
	if err := verify(ctx, key); err != nil {
		return err
	}
	g.mu.Lock()
	g.accepted = append(g.accepted[:0], blob...)
	g.mu.Unlock()
	return nil
}

// describeHostKey turns a live server key into the domain key the application
// verifies. An OpenSSH host certificate is validated here - host certificate
// type, principal, validity, and CA signature - because a forged or expired
// certificate must fail closed instead of prompting. A valid certificate also
// carries its embedded key and signing CA so the Vault can match either of them
// across a renewal that changes only the certificate blob.
func describeHostKey(hostname string, port int, key xssh.PublicKey) (domainconn.Key, error) {
	blob := key.Marshal()
	described := domainconn.Key{
		Hostname:    hostname,
		Port:        port,
		KeyType:     key.Type(),
		Fingerprint: domainconn.Fingerprint(blob),
		PublicKey:   domainconn.PublicKey(key.Type(), blob),
	}
	certificate, ok := key.(*xssh.Certificate)
	if !ok {
		return described, nil
	}
	if certificate.CertType != xssh.HostCert {
		return described, &appconnection.Error{
			Kind:  appconnection.KindHostKey,
			Cause: fmt.Errorf("%w: certificate type %d is not a host certificate", appconnection.ErrHostKeyRejected, certificate.CertType),
		}
	}
	checker := &xssh.CertChecker{}
	if err := checker.CheckCert(hostname, certificate); err != nil {
		return described, &appconnection.Error{
			Kind:  appconnection.KindHostKey,
			Cause: fmt.Errorf("%w: %v", appconnection.ErrHostKeyRejected, err),
		}
	}
	keyBlob := certificate.Key.Marshal()
	caBlob := certificate.SignatureKey.Marshal()
	described.IsHostCertificate = true
	described.CertificateKeyType = certificate.Key.Type()
	described.CertificateKeyFingerprint = domainconn.Fingerprint(keyBlob)
	described.CertificateKeyPublicKey = domainconn.PublicKey(certificate.Key.Type(), keyBlob)
	described.CertificateCAType = certificate.SignatureKey.Type()
	described.CertificateCAFingerprint = domainconn.Fingerprint(caBlob)
	described.CertificateCAPublicKey = domainconn.PublicKey(certificate.SignatureKey.Type(), caBlob)
	return described, nil
}

func endpointsFor(req appconnection.DialRequest) []endpoint {
	endpoints := make([]endpoint, 0, len(req.Jumps)+1)
	for _, hop := range req.Jumps {
		endpoints = append(endpoints, endpoint{
			label:      hop.Label,
			hostname:   hop.Hostname,
			port:       hop.Port,
			username:   hop.Username,
			password:   hop.Password,
			auth:       hop.Auth,
			prompter:   hop.Prompter,
			onAuth:     hop.OnAuth,
			verify:     hop.VerifyHostKey,
			algorithms: hop.Algorithms,
		})
	}
	targetLabel := req.Label
	if targetLabel == "" {
		targetLabel = req.Hostname
	}
	endpoints = append(endpoints, endpoint{
		label:      targetLabel,
		hostname:   req.Hostname,
		port:       req.Port,
		username:   req.Username,
		password:   req.Password,
		auth:       req.Auth,
		prompter:   req.Prompter,
		onAuth:     req.OnAuth,
		verify:     req.VerifyHostKey,
		algorithms: req.Algorithms,
	})
	return endpoints
}

// Dial establishes the first endpoint through the proxy, then reaches each
// later endpoint over a direct-tcpip channel on the previous hop. Every hop
// verifies its host key before offering a credential. A failure closes the
// hops already open and is tagged with the endpoint that produced it.
func (d *Dialer) Dial(ctx context.Context, req appconnection.DialRequest) (appconnection.Client, error) {
	// ProxyCommand runs an operating-system process, so it cannot be carried
	// by an in-process Network Provider. Reject the combination before any
	// process starts and never silently ignore either selection.
	if req.Network != nil && req.Proxy != nil && req.Proxy.Type == appconnection.ProxyCommand {
		return nil, appconnection.ProxyCommandNetworkConflict(*req.Network)
	}
	// A Network Route without its opened Provider must fail closed. The
	// Manager always supplies one today, but the adapter's contract is that a
	// selected Network Profile is never substituted with a direct dial, so a
	// future caller must not silently bypass it either. This runs after the
	// ProxyCommand conflict check, which still wins when both apply.
	if req.Network != nil && req.Provider == nil {
		return nil, appconnection.ProviderUnavailable(*req.Network)
	}
	endpoints := endpointsFor(req)
	total := len(endpoints)
	clients := make([]*xssh.Client, 0, total)
	versions := make([]string, 0, total)
	closeChain := func() {
		for i := len(clients) - 1; i >= 0; i-- {
			_ = clients[i].Close()
		}
	}

	// Host-key verification after the handshake runs on every key exchange, so
	// it cannot use the handshake-scoped context: that one is canceled as soon
	// as the initial handshake returns. This context lives as long as the
	// transport and is canceled when the client closes, which releases a trust
	// prompt queued by a rekey. It is deliberately not derived from the dial
	// context: the caller's attempt may end while the connection stays open.
	connCtx, cancelConn := context.WithCancel(context.Background())
	handedOff := false
	defer func() {
		if !handedOff {
			cancelConn()
		}
	}()

	for i, ep := range endpoints {
		label := ep.label
		if label == "" {
			label = ep.address()
		}
		reportChain(req, total, i+1, label, appconnection.ChainConnecting, nil)

		var (
			raw net.Conn
			err error
		)
		if i == 0 {
			if req.Proxy != nil {
				reportChainDetail(req, total, i+1, label, appconnection.ChainProxyConnecting, string(req.Proxy.Type), nil)
			}
			raw, err = d.openFirst(ctx, req.Proxy, req.Provider, ep)
			if err == nil && req.Proxy != nil {
				reportChainDetail(req, total, i+1, label, appconnection.ChainProxyConnected, string(req.Proxy.Type), nil)
			}
		} else {
			previous := endpoints[i-1]
			previousLabel := previous.label
			if previousLabel == "" {
				previousLabel = previous.address()
			}
			reportChain(req, total, i, previousLabel, appconnection.ChainForwarding, nil)
			raw, err = d.openForward(ctx, clients[i-1], ep)
		}
		if err != nil {
			closeChain()
			annotated := appconnection.TagHop(err, i+1, total, label)
			reportChain(req, total, i+1, label, appconnection.ChainError, annotated)
			return nil, annotated
		}
		disableNagle(raw)
		reportChain(req, total, i+1, label, appconnection.ChainTCPConnected, nil)

		versioned := &versionRecorder{Conn: raw}
		progress := func(status appconnection.ChainStatus, detail string) {
			reportChainDetail(req, total, i+1, label, status, detail, nil)
		}
		client, remoteVersion, err := d.handshake(ctx, connCtx, versioned, ep, progress)
		if err != nil {
			_ = raw.Close()
			closeChain()
			annotated := appconnection.TagHop(err, i+1, total, label)
			reportChain(req, total, i+1, label, appconnection.ChainError, annotated)
			return nil, annotated
		}
		clients = append(clients, client)
		versions = append(versions, remoteVersion)
		reportChain(req, total, i+1, label, appconnection.ChainConnected, nil)
	}

	final := clients[len(clients)-1]
	client := &sshClient{
		client:        final,
		ancestors:     clients[:len(clients)-1],
		remoteVersion: versions[len(versions)-1],
		cancel:        cancelConn,
	}
	if req.X11 != nil {
		bridge, err := newX11Bridge(final, req.X11, d.x11Local)
		if err != nil {
			_ = client.Close()
			return nil, err
		}
		client.x11 = bridge
	}
	// Record a peer-side disconnect as soon as the SSH client notices it, so
	// the connection pool's liveness check sees a transport that died while
	// no channel operation was in flight.
	go client.watchDeath()
	handedOff = true
	return client, nil
}

// noDelayConn is the latency hint a TCP transport exposes. Serial devices,
// named pipes, ProxyCommand processes, jump-host channels, and the in-process
// test pipe are not TCP and do not implement it.
type noDelayConn interface {
	SetNoDelay(bool) error
}

// disableNagle asks a TCP transport to send small SSH packets immediately. With
// Nagle on, a second SFTP request behind an unacknowledged one waits for the
// peer's delayed ACK, adding tens or hundreds of milliseconds to every
// round trip. The hint is best-effort: a non-TCP transport is skipped and a
// transport that rejects the option still carries the session, because latency
// is not worth refusing a working connection.
func disableNagle(conn net.Conn) {
	if setter, ok := conn.(noDelayConn); ok {
		_ = setter.SetNoDelay(true)
	}
}

var _ appconnection.StreamDialer = (*Dialer)(nil)

// DialStream establishes the same route as Dial but stops before the target's
// SSH handshake. Every jump is authenticated and host-key verified exactly as
// in Dial; the first endpoint still selects between the proxy, the Network
// Provider, and a direct dial. The returned stream is the final proxy or
// direct-tcpip connection, and closing it also closes every jump client opened
// for it. The target's Auth plan is deliberately unused.
func (d *Dialer) DialStream(ctx context.Context, req appconnection.DialRequest) (net.Conn, error) {
	// A ProxyCommand process cannot run inside an in-process Network Provider,
	// and a selected Provider must never be bypassed. These are the same
	// guards Dial applies before it starts any I/O.
	if req.Network != nil && req.Proxy != nil && req.Proxy.Type == appconnection.ProxyCommand {
		return nil, appconnection.ProxyCommandNetworkConflict(*req.Network)
	}
	if req.Network != nil && req.Provider == nil {
		return nil, appconnection.ProviderUnavailable(*req.Network)
	}

	endpoints := endpointsFor(req)
	total := len(endpoints)
	clients := make([]*xssh.Client, 0, total)
	closeChain := func() {
		for i := len(clients) - 1; i >= 0; i-- {
			_ = clients[i].Close()
		}
	}
	// A jump's rekey host-key check outlives the handshake, so it uses a
	// connection-scoped context, exactly as Dial does. It is not derived from
	// the dial context: the caller's attempt may end while the stream stays
	// open. streamConn closes it so a queued trust prompt cannot outlive the
	// routed stream.
	connCtx, cancelConn := context.WithCancel(context.Background())
	handedOff := false
	defer func() {
		if !handedOff {
			cancelConn()
		}
	}()

	for i, ep := range endpoints {
		label := ep.label
		if label == "" {
			label = ep.address()
		}
		reportChain(req, total, i+1, label, appconnection.ChainConnecting, nil)

		var (
			raw net.Conn
			err error
		)
		if i == 0 {
			if req.Proxy != nil {
				reportChainDetail(req, total, i+1, label, appconnection.ChainProxyConnecting, string(req.Proxy.Type), nil)
			}
			raw, err = d.openFirst(ctx, req.Proxy, req.Provider, ep)
			if err == nil && req.Proxy != nil {
				reportChainDetail(req, total, i+1, label, appconnection.ChainProxyConnected, string(req.Proxy.Type), nil)
			}
		} else {
			previous := endpoints[i-1]
			previousLabel := previous.label
			if previousLabel == "" {
				previousLabel = previous.address()
			}
			reportChain(req, total, i, previousLabel, appconnection.ChainForwarding, nil)
			raw, err = d.openForward(ctx, clients[i-1], ep)
		}
		if err != nil {
			closeChain()
			annotated := appconnection.TagHop(err, i+1, total, label)
			reportChain(req, total, i+1, label, appconnection.ChainError, annotated)
			return nil, annotated
		}
		reportChain(req, total, i+1, label, appconnection.ChainTCPConnected, nil)

		if i == total-1 {
			// The target speaks its own protocol. Hand the transport up; the
			// caller owns closing it and, through streamConn, the whole chain.
			handedOff = true
			return &streamConn{Conn: raw, ancestors: clients, cancel: cancelConn}, nil
		}

		versioned := &versionRecorder{Conn: raw}
		progress := func(status appconnection.ChainStatus, detail string) {
			reportChainDetail(req, total, i+1, label, status, detail, nil)
		}
		client, _, err := d.handshake(ctx, connCtx, versioned, ep, progress)
		if err != nil {
			_ = raw.Close()
			closeChain()
			annotated := appconnection.TagHop(err, i+1, total, label)
			reportChain(req, total, i+1, label, appconnection.ChainError, annotated)
			return nil, annotated
		}
		clients = append(clients, client)
		reportChain(req, total, i+1, label, appconnection.ChainConnected, nil)
	}

	// endpointsFor always appends the target, so the loop returns above.
	return nil, &appconnection.Error{
		Kind:  appconnection.KindInternal,
		Cause: errors.New("ssh: routed stream has no target endpoint"),
	}
}

// streamConn is a routed TCP stream that owns the jump clients carrying it.
// Closing the stream closes the final hop and then every ancestor, so a closed
// Session cannot leak an SSH connection.
type streamConn struct {
	net.Conn
	ancestors []*xssh.Client
	cancel    context.CancelFunc
	closeOnce sync.Once
}

// Close closes the target stream and the jump clients in reverse order.
func (s *streamConn) Close() error {
	err := s.Conn.Close()
	s.closeOnce.Do(func() {
		for i := len(s.ancestors) - 1; i >= 0; i-- {
			_ = s.ancestors[i].Close()
		}
		if s.cancel != nil {
			s.cancel()
		}
	})
	return err
}

func reportChain(req appconnection.DialRequest, total, index int, label string, status appconnection.ChainStatus, err error) {
	reportChainDetail(req, total, index, label, status, "", err)
}

func reportChainDetail(req appconnection.DialRequest, total, index int, label string, status appconnection.ChainStatus, detail string, err error) {
	if req.OnProgress == nil {
		return
	}
	req.OnProgress(appconnection.ChainProgress{
		Index: index, Total: total, Label: label, Status: status, Detail: detail, Err: err,
	})
}

// openFirst reaches the endpoint directly or through the proxy. The proxy
// applies only here: later hops travel inside the SSH chain. When a Network
// Provider is present, both the direct first-endpoint dial and the proxy
// server dial go through it, so the whole first hop sits inside the virtual
// network.
func (d *Dialer) openFirst(ctx context.Context, proxy *appconnection.Proxy, provider appconnection.NetworkProvider, ep endpoint) (net.Conn, error) {
	dialCtx, cancel := context.WithTimeout(ctx, d.dialTimeout)
	defer cancel()
	if proxy != nil {
		return d.dialProxy(dialCtx, proxy, provider, ep.hostname, ep.portOr22())
	}
	conn, err := d.dialEndpoint(dialCtx, provider, "tcp", ep.address())
	if err != nil {
		return nil, classifyDialFailure(ctx, dialCtx, err)
	}
	return conn, nil
}

// dialEndpoint is the one place the first endpoint chooses between the
// Provider and the original direct dialer. Dial rejects a Network Route
// without a Provider before reaching here, so a nil provider is only possible
// for a request that selected no Network Profile; that keeps the pre-Network
// behavior exactly.
func (d *Dialer) dialEndpoint(ctx context.Context, provider appconnection.NetworkProvider, network, address string) (net.Conn, error) {
	if provider != nil {
		return provider.DialContext(ctx, network, address)
	}
	return d.dial(ctx, network, address)
}

// openForward asks the previous hop for a direct-tcpip channel to the next
// endpoint. The dial timeout bounds channel establishment, not the SSH
// transport underneath it.
func (d *Dialer) openForward(ctx context.Context, previous *xssh.Client, ep endpoint) (net.Conn, error) {
	dialCtx, cancel := context.WithTimeout(ctx, d.dialTimeout)
	defer cancel()
	conn, err := previous.DialContext(dialCtx, "tcp", ep.address())
	if err != nil {
		return nil, classifyDialFailure(ctx, dialCtx, err)
	}
	return conn, nil
}

// handshake verifies the host key, authenticates, and returns the client. raw
// is closed by the caller on failure.
func (d *Dialer) handshake(ctx context.Context, connCtx context.Context, raw net.Conn, ep endpoint,
	progress func(appconnection.ChainStatus, string)) (*xssh.Client, string, error) {
	port := ep.portOr22()
	address := net.JoinHostPort(ep.hostname, strconv.Itoa(port))

	// The handshake has no context parameter, so cancellation reaches the
	// host-key and auth callbacks through this context. A prompt blocked on a
	// user decision is released when the authentication deadline expires.
	authCtx, cancelAuth := context.WithCancel(ctx)
	defer cancelAuth()

	// The first key exchange must be released by the handshake deadline, but a
	// later rekey outlives this call. The callback therefore reads the current
	// context: authCtx until the handshake succeeds, then the connection-scoped
	// connCtx. Without the switch a changed key on rekey would immediately see a
	// canceled context and report a cancellation instead of prompting.
	verifyMu := sync.RWMutex{}
	verifyCtx := context.Context(authCtx)
	currentVerifyCtx := func() context.Context {
		verifyMu.RLock()
		defer verifyMu.RUnlock()
		return verifyCtx
	}

	plan := ep.auth
	if plan.Password == "" {
		plan.Password = ep.password
	}
	if plan.Mode == "" && len(plan.Candidates) == 0 {
		// Compatibility for callers that predate AuthPlan: password plus
		// keyboard-interactive only.
		plan = appconnection.BuildAuthPlan(appconnection.AuthSpec{
			Username: ep.username,
			Mode:     appconnection.AuthModePassword,
			Password: plan.Password,
		})
	}
	machine := newAuthMachine(authCtx, plan, ep.prompter, ep.hostname, d.agentDial, d.securityKeyService(), progress)
	if err := machine.Prepare(); err != nil {
		return nil, "", err
	}
	defer machine.Close()

	offer, err := d.offerFor(ep.algorithms)
	if err != nil {
		return nil, "", err
	}
	guard := &keyExchangeGuard{}
	config := &xssh.ClientConfig{
		User:         ep.username,
		AuthCallback: machine.Next,
		HostKeyCallback: func(_ string, _ net.Addr, key xssh.PublicKey) error {
			if ep.verify == nil {
				return &appconnection.Error{Kind: appconnection.KindHostKey, Cause: appconnection.ErrHostKeyRejected}
			}
			blob := key.Marshal()
			described, err := describeHostKey(ep.hostname, port, key)
			if err != nil {
				return err
			}
			if progress != nil {
				progress(appconnection.ChainHostKeyVerifying, key.Type())
			}
			if err := guard.verifyKey(currentVerifyCtx(), blob, ep.verify, described); err != nil {
				return err
			}
			if progress != nil {
				progress(appconnection.ChainHostKeyVerified, key.Type())
			}
			return nil
		},
		HostKeyAlgorithms: offer.hostKeys,
		Config: xssh.Config{
			Ciphers:      offer.ciphers,
			KeyExchanges: offer.keyExchanges,
			MACs:         offer.macs,
		},
	}

	type handshake struct {
		conn  xssh.Conn
		chans <-chan xssh.NewChannel
		reqs  <-chan *xssh.Request
		err   error
	}
	done := make(chan handshake, 1)
	if progress != nil {
		progress(appconnection.ChainHandshake, "")
	}
	go func() {
		serverConn, channels, requests, err := xssh.NewClientConn(raw, address, config)
		done <- handshake{conn: serverConn, chans: channels, reqs: requests, err: err}
	}()

	timer := time.NewTimer(d.authTimeout)
	defer timer.Stop()

	// abort stops the handshake goroutine before the deferred machine.Close
	// runs. Closing raw unblocks the transport read; waiting for done keeps an
	// in-flight auth callback from touching the agent after it is released.
	abort := func(cause error) error {
		cancelAuth()
		_ = raw.Close()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
		return cause
	}

	select {
	case result := <-done:
		if result.err != nil {
			return nil, "", classifyHandshakeFailure(ctx, handshakeDetail(raw, result.err))
		}
		if ep.onAuth != nil {
			if candidate := machine.SuccessID(); candidate != "" {
				ep.onAuth(candidate)
			}
		}
		// From here on the transport owns further key exchanges. Verify them
		// against the connection lifetime instead of this handshake's context.
		verifyMu.Lock()
		verifyCtx = connCtx
		verifyMu.Unlock()
		return xssh.NewClient(result.conn, result.chans, result.reqs), versionOf(raw), nil
	case <-timer.C:
		return nil, "", abort(&appconnection.Error{
			Kind:  appconnection.KindTimeout,
			Cause: fmt.Errorf("%w: authentication did not become ready within %s", appconnection.ErrAuthTimeout, d.authTimeout),
		})
	case <-ctx.Done():
		return nil, "", abort(classifyDialFailure(ctx, ctx, ctx.Err()))
	}
}

// versionRecorder passively captures the server's SSH identification line as
// x/crypto reads from the transport. It never consumes bytes the handshake
// needs.
type versionRecorder struct {
	net.Conn
	mu      sync.Mutex
	buffer  []byte
	version string
	done    bool
}

func (v *versionRecorder) Read(p []byte) (int, error) {
	n, err := v.Conn.Read(p)
	if n > 0 {
		v.record(p[:n])
	}
	return n, err
}

func (v *versionRecorder) record(data []byte) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.done {
		return
	}
	v.buffer = append(v.buffer, data...)
	for {
		index := bytes.IndexByte(v.buffer, '\n')
		if index < 0 {
			break
		}
		line := strings.TrimSpace(string(v.buffer[:index]))
		v.buffer = v.buffer[index+1:]
		if strings.HasPrefix(line, "SSH-") {
			v.version = line
			v.done = true
			v.buffer = nil
			return
		}
	}
	// A malformed or absurd banner must not grow without bound; x/crypto will
	// reject the handshake itself.
	if len(v.buffer) > 4<<10 {
		v.buffer = nil
		v.done = true
	}
}

func (v *versionRecorder) Version() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.version
}

func versionOf(raw net.Conn) string {
	if recorder, ok := raw.(*versionRecorder); ok {
		return recorder.Version()
	}
	return ""
}

// handshakeDetail folds a process-backed transport's stderr into the
// handshake error. ProxyCommand failures are otherwise an opaque EOF.
func handshakeDetail(raw net.Conn, err error) error {
	diagnostic, ok := raw.(interface{ Stderr() string })
	if !ok {
		return err
	}
	detail := strings.TrimSpace(diagnostic.Stderr())
	if detail == "" {
		return err
	}
	return fmt.Errorf("%w: %s", err, detail)
}

// classifyDialFailure distinguishes the caller's cancellation from the dial
// deadline and everything else, which is a network failure. A typed error from
// the proxy transport keeps its classification.
func classifyDialFailure(parent, dialCtx context.Context, err error) error {
	var typed *appconnection.Error
	if errors.As(err, &typed) {
		return err
	}
	if errors.Is(err, context.Canceled) || (parent.Err() != nil && errors.Is(parent.Err(), context.Canceled)) {
		return &appconnection.Error{Kind: appconnection.KindCancelled, Cause: err}
	}
	if errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(dialCtx.Err(), context.DeadlineExceeded) ||
		errors.Is(parent.Err(), context.DeadlineExceeded) {
		return &appconnection.Error{
			Kind:  appconnection.KindTimeout,
			Cause: fmt.Errorf("%w: %v", appconnection.ErrDialTimeout, err),
		}
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return &appconnection.Error{
			Kind:  appconnection.KindTimeout,
			Cause: fmt.Errorf("%w: %v", appconnection.ErrDialTimeout, err),
		}
	}
	return &appconnection.Error{
		Kind:  appconnection.KindNetwork,
		Cause: fmt.Errorf("%w: %v", appconnection.ErrNetwork, err),
	}
}

// classifyHandshakeFailure maps x/crypto's wrapped handshake errors. A typed
// error from the host-key callback keeps its kind and cause so rejection is
// reported as a host-key failure, not a network one.
func classifyHandshakeFailure(ctx context.Context, err error) error {
	var typed *appconnection.Error
	if errors.As(err, &typed) {
		return err
	}
	if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
		return &appconnection.Error{Kind: appconnection.KindCancelled, Cause: err}
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return &appconnection.Error{Kind: appconnection.KindTimeout, Cause: err}
	}

	message := strings.ToLower(err.Error())
	if strings.Contains(message, "unable to authenticate") ||
		strings.Contains(message, "no supported methods remain") {
		return &appconnection.Error{
			Kind:  appconnection.KindAuth,
			Cause: fmt.Errorf("%w: %v", appconnection.ErrAuthentication, err),
		}
	}
	if isAlgorithmFailure(message) {
		return &appconnection.Error{
			Kind:  appconnection.KindUnsupported,
			Cause: fmt.Errorf("%w: %v", appconnection.ErrUnsupportedAlgorithm, err),
		}
	}
	return &appconnection.Error{
		Kind:  appconnection.KindNetwork,
		Cause: fmt.Errorf("%w: %v", appconnection.ErrNetwork, err),
	}
}

// isAlgorithmFailure recognizes x/crypto's negotiation failures without
// depending on one exact sentence per algorithm family. The auth phrases are
// checked before this, so "no supported methods remain" stays an auth error.
func isAlgorithmFailure(message string) bool {
	if strings.Contains(message, "no common") || strings.Contains(message, "negotiation failed") {
		return true
	}
	return strings.Contains(message, "algorithm") &&
		(strings.Contains(message, "no ") || strings.Contains(message, "unsupported") || strings.Contains(message, "not supported"))
}
