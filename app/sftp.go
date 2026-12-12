package app

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"

	adaptersftp "github.com/mslxl/natcatty/adapters/sftp"
	appconnection "github.com/mslxl/natcatty/application/connection"
	appsession "github.com/mslxl/natcatty/application/session"
	apptransfer "github.com/mslxl/natcatty/application/transfer"
	appvault "github.com/mslxl/natcatty/application/vault"
	domainconn "github.com/mslxl/natcatty/domain/connection"
	"github.com/mslxl/natcatty/domain/model"
	domainvault "github.com/mslxl/natcatty/domain/vault"
)

// vaultHostSource is the slice of the Vault the remote opener needs: the Host
// record and, for sudo mode, its stored password.
type vaultHostSource interface {
	Get(context.Context, model.HostID) (domainvault.Host, error)
	Secret(ctx context.Context, id model.HostID, field string) (string, error)
}

// sftpRemoteOpener opens a remote pane according to the Host's file-protocol
// setting. It reuses the same route resolution, host-key trust, and
// authentication as a terminal Session; only the file channel differs. The
// LeaseKindChannel reuse rule lets a parked transport serve a pane without
// requiring an agent-forwarding match.
type sftpRemoteOpener struct {
	manager *appconnection.Manager
	routes  routeSource
	vault   vaultHostSource
	// terminalSettings supplies the terminal-wide legacy-algorithm opt-in an
	// unsaved target uses, matching the route its terminal Session dialed.
	terminalSettings terminalSettingsSource
}

// remoteJumps converts the Session layer's ad-hoc jump chain into the
// transfer context's own jump type. The transfer context may not import the
// Session context, so the conversion lives here at the app boundary; every
// field is memory-only in both.
func remoteJumps(jumps []appsession.Jump) []apptransfer.RemoteJump {
	if len(jumps) == 0 {
		return nil
	}
	out := make([]apptransfer.RemoteJump, 0, len(jumps))
	for _, jump := range jumps {
		out = append(out, apptransfer.RemoteJump{
			HostID:   jump.HostID,
			Label:    jump.Label,
			Hostname: jump.Hostname,
			Port:     jump.Port,
			Username: jump.Username,
			Password: jump.Password,
		})
	}
	return out
}

var _ apptransfer.RemoteConnector = sftpRemoteConnector{}

// sftpRemoteConnector adapts the opener to the transfer context's selection
// port. target, when set, is an unsaved Quick Connect endpoint; the connector
// dials it instead of resolving a Vault Host.
type sftpRemoteConnector struct {
	opener *sftpRemoteOpener
	target *apptransfer.RemoteTarget
}

func (c sftpRemoteConnector) ConnectRemote(ctx context.Context, hostID model.HostID) (apptransfer.RemoteSession, error) {
	if c.target != nil {
		return c.opener.connectTarget(ctx, *c.target)
	}
	return c.opener.connect(ctx, hostID)
}

// OpenRemote authenticates the Host once and lets protocol selection pick
// SFTP, SCP, or sudo SFTP.
func (o *sftpRemoteOpener) OpenRemote(ctx context.Context, hostID model.HostID, _ string) (apptransfer.FileSystem, error) {
	if o.manager == nil {
		return nil, errors.New("app: no SSH connection manager")
	}
	if o.vault == nil {
		return nil, errors.New("app: no Vault for the SFTP Host")
	}
	host, err := o.vault.Get(ctx, hostID)
	if err != nil {
		return nil, err
	}
	if !host.SupportsFileTransfer() {
		return nil, fmt.Errorf("app: %s Hosts do not support file transfer", host.Protocol)
	}
	password := ""
	if host.SFTPSudo {
		stored, err := o.vault.Secret(ctx, hostID, appvault.FieldPassword)
		switch {
		case err == nil:
			password = stored
		case errors.Is(err, appvault.ErrSecretNotFound):
			// Passwordless sudo may still work; the handshake reports the
			// refusal if it does not.
		default:
			return nil, err
		}
	}
	files, _, err := apptransfer.SelectRemote(ctx, sftpRemoteConnector{opener: o},
		apptransfer.RemoteOptions{
			HostID:       hostID,
			Protocol:     apptransfer.NormalizeFileProtocol(string(host.SFTPFileProtocol)),
			Sudo:         host.SFTPSudo,
			SudoPassword: password,
		})
	return files, err
}

// OpenEndpoint opens an unsaved Quick Connect target. It reuses the same
// protocol selection and lease rules as a saved Host; the one-shot password
// the Session already holds is passed to the handshake and never stored.
func (o *sftpRemoteOpener) OpenEndpoint(ctx context.Context, target apptransfer.RemoteTarget) (apptransfer.FileSystem, error) {
	if target.Saved() {
		return o.OpenRemote(ctx, target.HostID, target.Label)
	}
	if o.manager == nil {
		return nil, errors.New("app: no SSH connection manager")
	}
	if target.Hostname == "" {
		return nil, errors.New("app: the unsaved target has no hostname")
	}
	files, _, err := apptransfer.SelectRemote(ctx,
		sftpRemoteConnector{opener: o, target: &target},
		apptransfer.RemoteOptions{Protocol: apptransfer.NormalizeFileProtocol("")})
	return files, err
}

// connectTarget authenticates an unsaved Quick Connect endpoint for protocol
// selection. It has no Vault record, so it dials the same pinned route its
// terminal Session used — including the ad-hoc jump chain the Session carries
// — and leaves the Host settings a saved record would supply at their
// defaults. The connection is dedicated: the manager never parks it or lends
// one unsaved target's transport to another.
func (o *sftpRemoteOpener) connectTarget(ctx context.Context, target apptransfer.RemoteTarget) (apptransfer.RemoteSession, error) {
	if o.manager == nil {
		return nil, errors.New("app: no SSH connection manager")
	}
	// An unsaved target has no Vault record, so it has no saved jump chain or
	// Network Profile; it resolves through the same route source as its Quick
	// Connect terminal, so the app-wide default proxy and the terminal-wide
	// legacy-algorithm opt-in reach the companion dial too. The ad-hoc chain
	// the target carries is merged exactly as the terminal Session merged it.
	var route appconnection.Route
	if o.routes != nil {
		resolved, err := o.routes.Route(ctx, "")
		if err != nil {
			return nil, err
		}
		route = resolved
	} else {
		route = unsavedAlgorithmRoute(o.terminalSettings)
	}
	specJumps := make([]appsession.Jump, 0, len(target.Jumps))
	for _, jump := range target.Jumps {
		specJumps = append(specJumps, appsession.Jump{
			HostID:   jump.HostID,
			Label:    jump.Label,
			Hostname: jump.Hostname,
			Port:     jump.Port,
			Username: jump.Username,
			Password: jump.Password,
		})
	}
	route, err := mergeSpecJumps(ctx, o.routes, appsession.StartSpec{Jumps: specJumps}, route)
	if err != nil {
		return nil, err
	}
	request := appconnection.Request{
		Hostname:          target.Hostname,
		Port:              target.Port,
		Username:          target.Username,
		Password:          target.Password,
		Jumps:             route.Jumps,
		Proxy:             route.Proxy,
		Network:           route.Network,
		Algorithms:        route.Algorithms,
		ConfigFingerprint: route.ConfigFingerprint,
		LeaseKind:         appconnection.LeaseChannel,
		Dedicated:         true,
		Keepalive:         &appconnection.DefaultKeepalive,
	}
	lease, err := o.manager.Acquire(ctx, request)
	if err != nil {
		return nil, err
	}
	return &sftpRemoteSession{
		opener:  o,
		request: request,
		lease:   lease,
		backing: "quick:" + target.Username + "@" + target.Hostname + ":" + strconv.Itoa(target.Port),
	}, nil
}

// connect authenticates the Host and returns the session protocol selection
// drives. The session owns the lease until a filesystem takes it over.
func (o *sftpRemoteOpener) connect(ctx context.Context, hostID model.HostID) (apptransfer.RemoteSession, error) {
	host, err := o.vault.Get(ctx, hostID)
	if err != nil {
		return nil, err
	}
	var route appconnection.Route
	if o.routes != nil {
		route, err = o.routes.Route(ctx, hostID)
		if err != nil {
			return nil, err
		}
	}
	request := appconnection.Request{
		HostID:            host.ID,
		Hostname:          host.Hostname,
		Port:              host.Port,
		Username:          host.Username,
		Jumps:             route.Jumps,
		Proxy:             route.Proxy,
		Network:           route.Network,
		Algorithms:        route.Algorithms,
		ConfigFingerprint: route.ConfigFingerprint,
		LeaseKind:         appconnection.LeaseChannel,
		Keepalive:         &appconnection.DefaultKeepalive,
	}
	lease, err := o.manager.Acquire(ctx, request)
	if err != nil {
		return nil, err
	}
	return &sftpRemoteSession{
		opener:  o,
		request: request,
		lease:   lease,
		backing: "remote:" + string(hostID),
	}, nil
}

// sftpRemoteSession turns one Connection lease into a filesystem. Successful
// opens transfer lease ownership to the filesystem; a failure leaves it with
// the session until the selector decides whether to fall back or discard.
type sftpRemoteSession struct {
	// opener and request let a single-channel peer open an independent
	// transport with the exact dial profile the terminal used.
	opener  *sftpRemoteOpener
	request appconnection.Request
	lease   *appconnection.Lease
	backing string

	mu     sync.Mutex
	handed bool
}

var _ apptransfer.DedicatedRemoteSession = (*sftpRemoteSession)(nil)

func (s *sftpRemoteSession) SingleChannel() bool { return s.lease.SingleChannel() }
func (s *sftpRemoteSession) Reused() bool        { return s.lease.Reused() }

// AcceptedHostIdentities returns the keys this transport trusted. The
// companion dial pins them so the user is not asked to trust the same hosts
// twice.
func (s *sftpRemoteSession) AcceptedHostIdentities() []domainconn.Key {
	return s.lease.AcceptedHostIdentities()
}

// DialDedicated opens a second Connection with the terminal's dial profile.
// Dedicated keeps it out of the shared pool, so no other lease can borrow the
// one channel the peer allows and closing the pane cannot disturb the
// terminal. The inherited host keys are replayed as pre-trusted and an
// untrusted key fails closed instead of prompting: the user did not start this
// dial, so the owning Transfer reports that the terminal must reconnect.
func (s *sftpRemoteSession) DialDedicated(ctx context.Context, accepted []domainconn.Key) (apptransfer.RemoteSession, error) {
	if s.opener == nil || s.opener.manager == nil {
		return nil, errors.New("app: no SSH connection manager")
	}
	request := s.request
	request.Dedicated = true
	request.AcceptedHostKeys = append([]domainconn.Key(nil), accepted...)
	request.HostKeyUnattended = true
	lease, err := s.opener.manager.Acquire(ctx, request)
	if err != nil {
		return nil, err
	}
	return &sftpRemoteSession{
		opener:  s.opener,
		request: request,
		lease:   lease,
		backing: s.backing,
	}, nil
}

// OpenSFTP opens the SFTP subsystem. A refused subsystem leaves the transport
// healthy so auto mode can still probe SCP on it.
func (s *sftpRemoteSession) OpenSFTP(ctx context.Context) (apptransfer.FileSystem, error) {
	stream, err := s.lease.Subsystem(ctx, "sftp")
	if err != nil {
		return nil, err
	}
	options := []adaptersftp.RemoteOption{adaptersftp.WithBacking(s.backing)}
	// Compressed folder upload runs tar on a second channel of the same
	// Connection. A single-channel Host cannot open one, so the capability is
	// left off and the engine copies file by file without a failed attempt.
	if !s.lease.SingleChannel() {
		if executor, err := s.lease.Executor(); err == nil {
			options = append(options, adaptersftp.WithExecutor(executor))
		}
	}
	remote, err := adaptersftp.NewRemote(stream, s.release, options...)
	if err != nil {
		// NewRemote already closed the stream and called release with the
		// failure, so there is nothing more to clean up here.
		return nil, err
	}
	return remote, nil
}

// OpenSCP probes for a working shell and scp binary, then wraps the same
// lease as an SCP filesystem. The caller bound ctx with the probe timeout.
func (s *sftpRemoteSession) OpenSCP(ctx context.Context) (apptransfer.FileSystem, error) {
	if err := adaptersftp.ProbeSCP(ctx, s.lease); err != nil {
		return nil, err
	}
	files, err := adaptersftp.NewSCP(s.lease, s.release,
		adaptersftp.WithSCPBacking(s.backing))
	if err != nil {
		_ = s.release(err)
		return nil, err
	}
	return files, nil
}

// OpenSudoSFTP runs the password-on-stdin handshake and hands the resulting
// subsystem stream to the SFTP client.
func (s *sftpRemoteSession) OpenSudoSFTP(ctx context.Context, password string) (apptransfer.FileSystem, error) {
	stream, err := adaptersftp.OpenSudoSFTP(ctx, s.lease, password)
	if err != nil {
		return nil, err
	}
	remote, err := adaptersftp.NewRemote(stream, s.release,
		adaptersftp.WithBacking(s.backing))
	if err != nil {
		return nil, err
	}
	return remote, nil
}

// Discard closes a transport protocol selection gave up on. A healthy
// transport returns to the pool; one whose peer already vanished is dropped.
// Done alone is not enough: a peer can die while the Connection's Done signal
// is still open because nothing watched the socket, and releasing that lease
// would park a dead transport for the next Acquire to reuse. The lease's
// transport-level liveness decides, and the pool re-checks before parking in
// any case.
func (s *sftpRemoteSession) Discard() {
	if !s.claim() {
		return
	}
	if s.lease.Alive() {
		_ = s.lease.Release()
		return
	}
	_ = s.lease.Discard()
}

// release hands the lease back when a filesystem closes, or discards a
// transport whose protocol failed after ownership moved.
func (s *sftpRemoteSession) release(cause error) error {
	if !s.claim() {
		return nil
	}
	if cause != nil {
		return s.lease.Discard()
	}
	return s.lease.Release()
}

// claim reports whether this session still owns the lease.
func (s *sftpRemoteSession) claim() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.handed {
		return false
	}
	s.handed = true
	return true
}

// sftpHostSource lists the saved Hosts for the remote pane's picker.
type sftpHostSource struct {
	vault *appvault.Service
}

func (s sftpHostSource) Hosts(ctx context.Context) ([]apptransfer.HostTarget, error) {
	if s.vault == nil {
		return nil, nil
	}
	hosts, err := s.vault.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]apptransfer.HostTarget, 0, len(hosts))
	for _, host := range hosts {
		out = append(out, apptransfer.HostTarget{
			ID:              host.ID,
			Label:           host.Label,
			Hostname:        host.Hostname,
			Username:        host.Username,
			Port:            host.Port,
			Distro:          host.Distro,
			DistroMode:      host.DistroMode,
			ManualDistro:    host.ManualDistro,
			IconMode:        host.IconMode,
			IconID:          host.IconID,
			IconColorMode:   host.IconColorMode,
			IconColor:       host.IconColor,
			IconColorCustom: host.IconColorCustom,
		})
	}
	return out, nil
}
