//go:build !ios && !android

package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"sync"

	appconnection "github.com/mslxl/natcatty/application/connection"
	appplugin "github.com/mslxl/natcatty/application/plugin"
	apptransfer "github.com/mslxl/natcatty/application/transfer"
	"github.com/mslxl/natcatty/domain/model"
)

// pluginRemoteProcess adapts the transfer and connection application services
// to the exact-Host remote process port. Upload writes the verified artifact
// to a host-chosen temporary path; launch acquires a dedicated connection
// channel and composes one fixed remote command. The guest never supplies a
// shell command line, a remote path, or a local path.
type pluginRemoteProcess struct {
	vault       forwardingVault
	routes      routeSource
	transfer    *apptransfer.Service
	connections *appconnection.Manager
}

var _ appplugin.RemoteProcess = (*pluginRemoteProcess)(nil)
var _ appplugin.RemoteProcessRemover = (*pluginRemoteProcess)(nil)

// remoteArtifactPathPattern is the exact shape Upload assigns. Cleanup only
// deletes a path in that namespace, so a corrupt cache can never target an
// arbitrary file.
var remoteArtifactPathPattern = regexp.MustCompile(`^/tmp/natcatty-plugin-[0-9a-f]{16}$`)

// remoteEnvKeyPattern accepts only a plain shellvariable name. The application
// already restricts the set to its allowlist; this rejects anything that could
// be parsed as shell syntax before compose.
var remoteEnvKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func newPluginRemoteProcess(vault forwardingVault, routes routeSource,
	transfer *apptransfer.Service, connections *appconnection.Manager) *pluginRemoteProcess {
	return &pluginRemoteProcess{
		vault: vault, routes: routes, transfer: transfer, connections: connections,
	}
}

// Upload streams one verified artifact. The remote name contains only a random
// token, so two plugins never collide and no guest-supplied text reaches the
// remote path.
func (p *pluginRemoteProcess) Upload(ctx context.Context, host string,
	content io.Reader, size int64, digest string) (appplugin.RemoteArtifact, error) {
	if p == nil || p.transfer == nil {
		return appplugin.RemoteArtifact{}, appplugin.ErrServiceUnavailable
	}
	files, err := p.transfer.OpenRemote(ctx, model.HostID(host), host)
	if err != nil {
		return appplugin.RemoteArtifact{}, mapTransferError(err)
	}
	defer files.Close()
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return appplugin.RemoteArtifact{}, err
	}
	remotePath := "/tmp/natcatty-plugin-" + hex.EncodeToString(suffix[:])
	writer, err := files.Create(ctx, remotePath)
	if err != nil {
		return appplugin.RemoteArtifact{}, mapTransferError(err)
	}
	written, copyErr := io.Copy(writer, content)
	closeErr := writer.Close()
	if copyErr != nil {
		_ = files.Remove(ctx, remotePath)
		return appplugin.RemoteArtifact{}, copyErr
	}
	if closeErr != nil {
		_ = files.Remove(ctx, remotePath)
		return appplugin.RemoteArtifact{}, mapTransferError(closeErr)
	}
	if written != size {
		_ = files.Remove(ctx, remotePath)
		return appplugin.RemoteArtifact{}, fmt.Errorf(
			"remote process: uploaded %d bytes, expected %d", written, size)
	}
	// The artifact is an executable. A remote filesystem that cannot set the
	// mode is refused rather than launching a non-executable file.
	if err := files.Chmod(ctx, remotePath, 0o700); err != nil {
		_ = files.Remove(ctx, remotePath)
		return appplugin.RemoteArtifact{}, mapTransferError(err)
	}
	return appplugin.RemoteArtifact{Path: remotePath}, nil
}

// Remove deletes one previously uploaded artifact from its exact Host. The
// path is the host-assigned name from Upload, never a guest-supplied value,
// and is re-checked against the upload namespace before deletion.
func (p *pluginRemoteProcess) Remove(ctx context.Context, host string,
	artifact appplugin.RemoteArtifact) error {
	if p == nil || p.transfer == nil {
		return appplugin.ErrServiceUnavailable
	}
	if host == "" || !remoteArtifactPathPattern.MatchString(artifact.Path) {
		return fmt.Errorf("remote process: artifact path is not a host-uploaded name")
	}
	files, err := p.transfer.OpenRemote(ctx, model.HostID(host), host)
	if err != nil {
		return mapTransferError(err)
	}
	defer files.Close()
	if err := files.Remove(ctx, artifact.Path); err != nil {
		return mapTransferError(err)
	}
	return nil
}

// Open starts one declared program over a dedicated channel lease. The command
// is composed here from structured fields with single-quote escaping, so an
// argument can never become a shell operator.
func (p *pluginRemoteProcess) Open(ctx context.Context,
	spec appplugin.RemoteProcessSpec) (appplugin.RemoteProcessStream, error) {
	if p == nil || p.vault == nil || p.connections == nil {
		return nil, appplugin.ErrServiceUnavailable
	}
	host, err := p.vault.Get(ctx, model.HostID(spec.Host))
	if err != nil {
		return nil, err
	}
	var route appconnection.Route
	if p.routes != nil {
		route, err = p.routes.Route(ctx, host.ID)
		if err != nil {
			return nil, err
		}
	}
	lease, err := p.connections.Acquire(ctx, appconnection.Request{
		HostID:            host.ID,
		Hostname:          host.Hostname,
		Port:              host.Port,
		Username:          host.Username,
		Jumps:             route.Jumps,
		Proxy:             route.Proxy,
		Algorithms:        route.Algorithms,
		ConfigFingerprint: route.ConfigFingerprint,
		LeaseKind:         appconnection.LeaseChannel,
		Dedicated:         true,
		Keepalive:         &appconnection.DefaultKeepalive,
	})
	if err != nil {
		return nil, pluginConnectionError(err)
	}
	stream, err := lease.OpenExec(ctx, remoteProcessCommand(spec))
	if err != nil {
		_ = lease.Discard()
		return nil, pluginConnectionError(err)
	}
	return &pluginRemoteProcessStream{stream: stream, lease: lease}, nil
}

// pluginRemoteProcessStream adapts one connection exec stream to the host
// process stream and releases its dedicated lease on close.
type pluginRemoteProcessStream struct {
	stream appconnection.ExecStream
	lease  *appconnection.Lease

	closeOnce sync.Once
}

var _ appplugin.RemoteProcessStream = (*pluginRemoteProcessStream)(nil)

func (s *pluginRemoteProcessStream) Read(buffer []byte) (int, error) {
	return s.stream.Read(buffer)
}

func (s *pluginRemoteProcessStream) Write(buffer []byte) (int, error) {
	return s.stream.Write(buffer)
}

func (s *pluginRemoteProcessStream) Stderr() io.Reader { return s.stream.Stderr() }

func (s *pluginRemoteProcessStream) CloseWrite() error {
	if closer, ok := s.stream.(appconnection.HalfCloser); ok {
		return closer.CloseWrite()
	}
	// A transport without half-close support aborts the command when the whole
	// channel closes; that is the documented fallback.
	return s.stream.Close()
}

func (s *pluginRemoteProcessStream) ExitCode() (int, bool) {
	code, err := s.stream.ExitCode()
	if err != nil {
		return 0, false
	}
	return code, true
}

func (s *pluginRemoteProcessStream) Close() error {
	err := s.stream.Close()
	s.closeStream()
	return err
}

func (s *pluginRemoteProcessStream) closeStream() {
	s.closeOnce.Do(func() {
		if s.lease != nil {
			_ = s.lease.Release()
		}
	})
}

// remoteProcessCommand composes the one remote command line. Every
// guest-influenced value is single-quoted; environment keys are revalidated
// here so the adapter never trusts the application's allowlist check alone.
func remoteProcessCommand(spec appplugin.RemoteProcessSpec) string {
	var builder strings.Builder
	// The working directory is a shell operator, so it must come before the
	// exec; "env -i ... cd" would ask env to run a program named cd.
	if spec.WorkingDirectory != "" {
		builder.WriteString("cd ")
		builder.WriteString(shellQuote(spec.WorkingDirectory))
		builder.WriteString(" && exec ")
	} else {
		builder.WriteString("exec ")
	}
	builder.WriteString("env -i")
	keys := make([]string, 0, len(spec.Environment))
	for key := range spec.Environment {
		if remoteEnvKeyPattern.MatchString(key) {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	for _, key := range keys {
		builder.WriteString(" ")
		builder.WriteString(key)
		builder.WriteString("=")
		builder.WriteString(shellQuote(spec.Environment[key]))
	}
	builder.WriteString(" ")
	builder.WriteString(shellQuote(spec.Path))
	for _, argument := range spec.Arguments {
		builder.WriteString(" ")
		builder.WriteString(shellQuote(argument))
	}
	return builder.String()
}

// shellQuote wraps one value in single quotes, the only POSIX shell quoting
// with no interpolation.
func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}
