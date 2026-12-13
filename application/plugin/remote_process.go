package plugin

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

// Remote process service. The host reads one declared package asset, verifies
// its declared digest, streams it to one exact Host, and launches it there
// through a host-owned transport. The application never executes a local
// process for this service and the guest never supplies a shell command line:
// the program is an asset path, arguments are a structured list, and the host
// adapter composes the remote command.
//
// Quotas are per plugin and per exact Host grant: upload size, cached bytes,
// retained output, concurrency, hard timeout, and idle timeout.

const (
	// DeclaredProgramDigest is the integrity label used when a launch names an
	// existing executable on the Host by absolute path instead of an uploaded
	// plugin-package asset. The exact Host and absolute program path bind the
	// grant; there is no package digest for an executable the Host owns.
	DeclaredProgramDigest = "host-program"
	// maxProcessArguments bounds one launch argument vector.
	maxProcessArguments = 128
	// maxProcessArgumentBytes bounds one launch argument.
	maxProcessArgumentBytes = 4096
	// maxProcessEnvironment bounds the number of environment entries.
	maxProcessEnvironment = 64
	// maxProcessEnvironmentValueBytes bounds one environment value.
	maxProcessEnvironmentValueBytes = 4096
)

// RemoteProcess is the host-mediated exact-Host execution port. Upload streams
// verified artifact bytes; Open starts the declared program on the Host. The
// context bounds only opening: the caller owns the returned stream.
type RemoteProcess interface {
	Upload(ctx context.Context, host string, content io.Reader, size int64,
		digest string) (RemoteArtifact, error)
	Open(ctx context.Context, spec RemoteProcessSpec) (RemoteProcessStream, error)
}

// RemoteProcessRemover optionally deletes one uploaded artifact from its exact
// Host. A transport without removal support still drops the local cache entry,
// but the remote file remains until the Host cleans it up. The host never
// searches another Host: the artifact's recorded Host is the only target.
type RemoteProcessRemover interface {
	Remove(ctx context.Context, host string, artifact RemoteArtifact) error
}

// RemoteArtifact is the host-assigned location of one uploaded artifact.
type RemoteArtifact struct {
	// Path is opaque to the guest. It names the uploaded file on the exact
	// Host; the guest never sees or supplies it.
	Path string
}

// RemoteProcessSpec is one validated remote launch. The adapter composes the
// remote command from the structured fields and never accepts a shell string.
type RemoteProcessSpec struct {
	Host             string
	Path             string
	Program          string
	Arguments        []string
	Environment      map[string]string
	WorkingDirectory string
}

// RemoteProcessStream is one open remote process. Read and Write are stdout
// and stdin; Stderr is the remote stderr. ExitCode reports the remote status
// and blocks until the peer reports it.
type RemoteProcessStream interface {
	io.ReadWriteCloser
	Stderr() io.Reader
	// CloseWrite closes stdin while stdout and stderr stay readable. A
	// transport without half-close support closes the whole stream instead.
	CloseWrite() error
	// ExitCode waits for the process to finish and reports its status.
	ExitCode() (int, bool)
}

// cachedArtifact is one verified upload. The token is the only handle the
// guest receives; the host path and the owning plugin stay host-side.
type cachedArtifact struct {
	Token    string
	PluginID string
	Host     string
	Program  string
	Digest   string
	Path     string
	Size     int64
	// Scope is the exact upload descriptor recorded at upload time. Cleanup
	// reuses that descriptor and never widens it.
	Scope   domainplugin.Scope
	Source  domainplugin.Source
	Version string
}

func (h *HostServices) artifactByToken(pluginID, token string) (*cachedArtifact, bool) {
	h.processMu.Lock()
	defer h.processMu.Unlock()
	for _, artifact := range h.artifacts[pluginID] {
		if artifact.Token == token {
			copy := *artifact
			return &copy, true
		}
	}
	return nil, false
}

func (h *HostServices) cacheArtifact(artifact *cachedArtifact) (*cachedArtifact, error) {
	h.processMu.Lock()
	defer h.processMu.Unlock()
	var total int64
	var kept []*cachedArtifact
	for _, existing := range h.artifacts[artifact.PluginID] {
		if existing.Host == artifact.Host && existing.Program == artifact.Program &&
			existing.Digest == artifact.Digest {
			copy := *existing
			return &copy, nil
		}
		kept = append(kept, existing)
		total += existing.Size
	}
	if total+artifact.Size > h.limits.ProcessCacheBytes {
		return nil, &LimitError{Resource: "remote process artifact cache", Limit: int(h.limits.ProcessCacheBytes)}
	}
	kept = append(kept, artifact)
	h.artifacts[artifact.PluginID] = kept
	copy := *artifact
	return &copy, nil
}

func (h *HostServices) dropArtifacts(pluginID string) {
	h.processMu.Lock()
	delete(h.artifacts, pluginID)
	h.processMu.Unlock()
}

// processArtifactCleanupTimeout bounds one remote removal. A Host that cannot
// be reached leaves the artifact in the orphan queue; the next lifecycle
// event or host close retries it.
const processArtifactCleanupTimeout = 5 * time.Second

// ReleaseRemoteArtifacts deletes every remote artifact cached for one fiber's
// plugin and retries that plugin's orphans. The recorded Host and upload
// descriptor are the only target, so cleanup never widens the original exact
// Host grant. Local cache entries are dropped regardless of the remote result;
// a failed removal is retained as an orphan for a later retry.
func (h *HostServices) ReleaseRemoteArtifacts(ctx context.Context,
	fiber domainplugin.FiberID, reason string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	session := h.sessions[fiber]
	h.mu.Unlock()
	h.releaseArtifacts(ctx, session, reason)
}

func (h *HostServices) releaseArtifacts(ctx context.Context,
	session *ServiceSession, reason string) {
	if h == nil || session == nil {
		return
	}
	pluginID := session.ref.ID
	h.processMu.Lock()
	pending := h.artifacts[pluginID]
	delete(h.artifacts, pluginID)
	kept := h.orphanArtifacts[:0]
	for _, orphan := range h.orphanArtifacts {
		if orphan.PluginID == pluginID {
			pending = append(pending, orphan)
			continue
		}
		kept = append(kept, orphan)
	}
	h.orphanArtifacts = kept
	h.processMu.Unlock()
	h.removeArtifacts(ctx, pending, reason)
}

// releaseArtifactsForGrant removes only the cached artifacts that no current
// grant covers at their exact Host, program, and digest. Revoking one Host's
// grant must not delete an artifact that another current grant still
// authorizes. Authorization is evaluated against today's grants, not ids
// recorded at upload time, so a grant added after a cache hit keeps the
// artifact alive.
func (h *HostServices) releaseArtifactsForGrant(ctx context.Context,
	session *ServiceSession, revoked domainplugin.PermissionGrant, reason string) {
	if h == nil || session == nil ||
		revoked.Permission != domainplugin.PermissionHostsProcess {
		return
	}
	pluginID := session.ref.ID
	h.processMu.Lock()
	artifacts := h.artifacts[pluginID]
	var kept []*cachedArtifact
	var pending []*cachedArtifact
	for _, artifact := range artifacts {
		if artifact == nil {
			continue
		}
		if h.artifactHasCoveringGrantLocked(session, artifact) {
			kept = append(kept, artifact)
			continue
		}
		pending = append(pending, artifact)
	}
	if len(pending) == 0 {
		h.processMu.Unlock()
		return
	}
	if len(kept) == 0 {
		delete(h.artifacts, pluginID)
	} else {
		h.artifacts[pluginID] = kept
	}
	h.processMu.Unlock()
	h.removeArtifacts(ctx, pending, reason)
}

// artifactHasCoveringGrantLocked reports whether any current grant still
// authorizes the artifact's exact upload. Upload authorization ignores
// arguments, so this check matches the same Host, program, and normalized
// digest instead of requiring a full launch scope.
func (h *HostServices) artifactHasCoveringGrantLocked(session *ServiceSession,
	artifact *cachedArtifact) bool {
	if h == nil || session == nil || h.authority == nil {
		return false
	}
	for _, grant := range h.authority.GrantsFor(session.subject,
		domainplugin.PermissionHostsProcess) {
		if grant.Pending || grant.Permission != domainplugin.PermissionHostsProcess ||
			grant.Scope.Kind != domainplugin.ScopeProcess {
			continue
		}
		if grant.Scope.Host != artifact.Host || grant.Scope.Program != artifact.Program {
			continue
		}
		digest, ok := domainplugin.NormalizeArtifactDigest(grant.Scope.Digest)
		if !ok || digest != artifact.Digest {
			continue
		}
		return true
	}
	return false
}

// removeArtifacts attempts each exact-Host removal and queues a failure for a
// later retry. Audit carries the exact upload descriptor but never payload,
// arguments, environment, stdin, or output.
func (h *HostServices) removeArtifacts(ctx context.Context,
	artifacts []*cachedArtifact, reason string) {
	if h == nil || len(artifacts) == 0 {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	remover, ok := h.remoteProcess.(RemoteProcessRemover)
	for _, artifact := range artifacts {
		if artifact == nil {
			continue
		}
		if !ok {
			h.recordArtifactCleanup(artifact, reason, ServiceCodeFault)
			continue
		}
		callCtx, cancel := context.WithTimeout(ctx, processArtifactCleanupTimeout)
		err := remover.Remove(callCtx, artifact.Host, RemoteArtifact{Path: artifact.Path})
		cancel()
		if err != nil {
			h.processMu.Lock()
			h.orphanArtifacts = append(h.orphanArtifacts, artifact)
			h.processMu.Unlock()
			h.recordArtifactCleanup(artifact, reason, ServiceCodeFault)
			continue
		}
		h.recordArtifactCleanup(artifact, reason, ServiceCodeOK)
	}
}

func (h *HostServices) recordArtifactCleanup(artifact *cachedArtifact,
	reason, result string) {
	if h == nil || h.audit == nil || artifact == nil {
		return
	}
	h.audit.Record(domainplugin.AuditEvent{
		Time:       h.now().UTC(),
		Event:      domainplugin.AuditProcess,
		PluginID:   artifact.PluginID,
		Source:     artifact.Source,
		Version:    artifact.Version,
		Permission: domainplugin.PermissionHostsProcess,
		Reason:     domainplugin.ServiceAuditReason(ServiceHostsProcess, "remove", result),
		Scope:      auditScopePointer(artifact.Scope),
	})
}

// processScope builds the exact descriptor of one launch or upload. Arguments
// are part of the descriptor and only an exact grant covers them; an upload
// has an empty vector. auditScopePointer drops arguments before an audit row.
func processScope(host, program, digest string, arguments []string) domainplugin.Scope {
	return domainplugin.Scope{
		Kind:      domainplugin.ScopeProcess,
		Host:      strings.TrimSpace(host),
		Program:   strings.TrimSpace(program),
		Digest:    digest,
		ArgPolicy: domainplugin.ArgPolicyExact,
		Arguments: append([]string(nil), arguments...),
	}
}

// processGrantsFor returns every active grant bound to the same Host, program,
// and digest. Arguments are deliberately ignored: uploading bytes never runs
// them.
func (s *ServiceSession) processGrantsFor(host, program, digest string) []domainplugin.PermissionGrant {
	if s == nil || s.host == nil || s.host.authority == nil {
		return nil
	}
	var out []domainplugin.PermissionGrant
	for _, grant := range s.host.authority.GrantsFor(s.subject, domainplugin.PermissionHostsProcess) {
		if grant.Pending || grant.Scope.Kind != domainplugin.ScopeProcess {
			continue
		}
		if grant.Scope.Host != host || grant.Scope.Program != program {
			continue
		}
		granted, ok := domainplugin.NormalizeArtifactDigest(grant.Scope.Digest)
		if !ok || granted != digest {
			continue
		}
		out = append(out, grant)
	}
	return out
}

// processGrantIDsCoverLocked reports whether a remaining grant still covers
// one process launch. The caller holds s.mu.
func (s *ServiceSession) processGrantIDsCoverLocked(required domainplugin.Scope,
	grantIDs []string) bool {
	if s == nil || s.host == nil || s.host.authority == nil {
		return false
	}
	for _, grantID := range grantIDs {
		grant, ok := s.host.authority.GrantByID(s.subject, grantID)
		if !ok || grant.Pending || grant.Permission != domainplugin.PermissionHostsProcess {
			continue
		}
		if grant.Scope.Covers(required) {
			return true
		}
	}
	return false
}

// requireProcessGrants returns the grant ids that cover a launch descriptor.
// It never prompts: an uncovered data-path call reports consent-required when
// the host has a consent surface and denied otherwise.
func (s *ServiceSession) requireProcessGrants(method string, scope domainplugin.Scope,
	ignoreArguments bool) ([]string, error) {
	if s == nil || s.host == nil || s.host.authority == nil {
		return nil, s.processFailure(method, scope, ErrServiceUnavailable)
	}
	var grantIDs []string
	if ignoreArguments {
		for _, grant := range s.processGrantsFor(scope.Host, scope.Program, scope.Digest) {
			grantIDs = append(grantIDs, grant.ID)
		}
	} else {
		for _, grant := range s.host.authority.GrantsFor(s.subject, domainplugin.PermissionHostsProcess) {
			if grant.Pending || !grant.Scope.Covers(scope) {
				continue
			}
			grantIDs = append(grantIDs, grant.ID)
		}
	}
	if len(grantIDs) > 0 {
		return grantIDs, nil
	}
	code := ServiceCodeDenied
	if s.host.consent != nil {
		code = ServiceCodeConsentRequired
	}
	s.recordProcess(method, scope, code)
	message := "no hosts.process grant covers this exact Host, program, digest, and argument list"
	return nil, &ServiceError{
		Service: ServiceHostsProcess, Method: method, Code: code,
		Permission: domainplugin.PermissionHostsProcess, Scope: scope,
		Message: message, Cause: fmt.Errorf("%w: %s",
			ErrPermissionNotGranted, domainplugin.PermissionHostsProcess),
	}
}

// recordProcess appends one process audit row. The scope carries Host,
// program, and digest; auditScopePointer strips arguments, environment, stdin,
// and output.
func (s *ServiceSession) recordProcess(method string, scope domainplugin.Scope, result string) {
	s.recordProcessDuration(method, scope, result, 0)
}

// recordProcessDuration appends one process audit row and, when the caller
// measured one, the wall-clock duration of the process. The duration is
// metadata; no argument, environment value, stdin, or output content is
// recorded.
func (s *ServiceSession) recordProcessDuration(method string, scope domainplugin.Scope,
	result string, duration time.Duration) {
	if s == nil || s.host == nil || s.host.audit == nil {
		return
	}
	event := domainplugin.AuditEvent{
		Time:       s.host.now().UTC(),
		Event:      domainplugin.AuditProcess,
		PluginID:   s.ref.ID,
		Source:     s.ref.Source,
		Version:    s.ref.Version,
		Permission: domainplugin.PermissionHostsProcess,
		Reason:     domainplugin.ServiceAuditReason(ServiceHostsProcess, method, result),
	}
	if duration > 0 {
		event.DurationMS = duration.Milliseconds()
	}
	event.Scope = auditScopePointer(scope)
	s.host.audit.Record(event)
}

// processFailure converts a validation, quota, or port failure into a typed
// service error and appends one process audit row.
func (s *ServiceSession) processFailure(method string, scope domainplugin.Scope, err error) error {
	if err == nil {
		return nil
	}
	converted := serviceError(ServiceHostsProcess, method,
		domainplugin.PermissionHostsProcess, scope, err)
	s.recordProcess(method, scope, converted.Code)
	return converted
}

// validProcessAsset rejects an asset id that could name another file: it must
// be a relative, slash-separated path inside the plugin's own package.
func validProcessAsset(asset string) error {
	if asset == "" || asset == "." {
		return workspaceInvalid("asset id must name a file in the plugin package")
	}
	if strings.HasPrefix(asset, "/") {
		return workspaceInvalid("asset id must be relative to the plugin package")
	}
	if strings.ContainsAny(asset, "\\\x00") {
		return workspaceInvalid("asset id may not contain a backslash or NUL byte")
	}
	if !fs.ValidPath(asset) {
		return workspaceInvalid("asset id must be a clean relative slash-separated path")
	}
	return nil
}

// readPackageAsset reads one declared asset from the calling plugin's package
// and verifies its SHA-256 digest. A missing asset and a digest mismatch are
// distinct typed failures.
func readPackageAsset(packageFS fs.FS, asset string, maxBytes int64) ([]byte, string, error) {
	if packageFS == nil {
		return nil, "", workspaceNotFound("plugin package assets are unavailable")
	}
	file, err := packageFS.Open(asset)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrInvalid) {
			return nil, "", workspaceNotFound("asset %q does not exist in the plugin package", asset)
		}
		return nil, "", err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		return nil, "", err
	}
	if int64(len(data)) > maxBytes {
		return nil, "", workspaceLimit("asset %q exceeds %d bytes", asset, maxBytes)
	}
	sum := sha256.Sum256(data)
	return data, hex.EncodeToString(sum[:]), nil
}

func newArtifactToken() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return "artifact-" + hex.EncodeToString(raw[:]), nil
}

// HostsProcessUpload streams one declared package asset to one exact Host. The
// host verifies the declared digest before any byte leaves the application.
func (s *ServiceSession) HostsProcessUpload(ctx context.Context, host, asset,
	declaredDigest string) (map[string]any, error) {
	host = strings.TrimSpace(host)
	digest, ok := domainplugin.NormalizeArtifactDigest(declaredDigest)
	scope := processScope(host, strings.TrimSpace(asset), digest, nil)
	if !ok {
		return nil, s.processFailure("upload", scope,
			workspaceInvalid("artifact digest must be a SHA-256 hex digest"))
	}
	if host == "" {
		return nil, s.processFailure("upload", scope,
			workspaceInvalid("host must not be empty"))
	}
	if err := validProcessAsset(asset); err != nil {
		return nil, s.processFailure("upload", scope, err)
	}
	if _, err := s.requireProcessGrants("upload", scope, true); err != nil {
		return nil, err
	}
	if s.host.remoteProcess == nil {
		return nil, s.processFailure("upload", scope, unavailableRemoteProcess())
	}
	// A verified upload for the same exact Host, program, and digest is
	// reusable: the bytes cannot differ, so do not read or stream them again.
	if cached, ok := s.host.artifact(s.ref.ID, host, asset, digest); ok {
		s.recordProcess("upload", scope, ServiceCodeOK)
		return processUploadResponse(cached), nil
	}
	s.mu.Lock()
	packageFS := s.packageFS
	s.mu.Unlock()
	data, actualDigest, err := readPackageAsset(packageFS, asset, s.host.limits.ProcessUploadBytes)
	if err != nil {
		return nil, s.processFailure("upload", scope, err)
	}
	if actualDigest != digest {
		return nil, s.processFailure("upload", scope,
			workspaceInvalid("declared digest does not match the asset"))
	}
	artifact, err := s.host.remoteProcess.Upload(ctx, host,
		bytes.NewReader(data), int64(len(data)), digest)
	if err != nil {
		return nil, s.processFailure("upload", scope, err)
	}
	token, err := newArtifactToken()
	if err != nil {
		return nil, s.processFailure("upload", scope, err)
	}
	cached, err := s.host.cacheArtifact(&cachedArtifact{
		Token: token, PluginID: s.ref.ID, Host: host, Program: asset,
		Digest: digest, Path: artifact.Path, Size: int64(len(data)),
		Scope: scope, Source: s.ref.Source, Version: s.ref.Version,
	})
	if err != nil {
		return nil, s.processFailure("upload", scope, err)
	}
	s.recordProcess("upload", scope, ServiceCodeOK)
	return processUploadResponse(cached), nil
}

func processUploadResponse(artifact *cachedArtifact) map[string]any {
	return map[string]any{
		"artifact": artifact.Token,
		"host":     artifact.Host,
		"program":  artifact.Program,
		"digest":   artifact.Digest,
		"size":     artifact.Size,
	}
}

// ProcessLaunchSpec is one validated launch request. Either Artifact names a
// token returned by upload, Asset and Digest name a package asset that is
// uploaded on demand, or Program names an existing absolute executable path on
// the Host that the user consented to.
type ProcessLaunchSpec struct {
	Host             string
	Asset            string
	Digest           string
	Artifact         string
	Program          string
	Arguments        []string
	Environment      map[string]string
	WorkingDirectory string
	Timeout          time.Duration
	IdleTimeout      time.Duration
}

func (s *ServiceSession) validateProcessArguments(arguments []string) error {
	if len(arguments) > maxProcessArguments {
		return workspaceLimit("argument count must not exceed %d", maxProcessArguments)
	}
	for _, argument := range arguments {
		if strings.ContainsRune(argument, 0) {
			return workspaceInvalid("an argument contains a NUL byte")
		}
		if len(argument) > maxProcessArgumentBytes {
			return workspaceLimit("an argument exceeds %d bytes", maxProcessArgumentBytes)
		}
	}
	return nil
}

func (s *ServiceSession) validateProcessEnvironment(environment map[string]string) error {
	if len(environment) > maxProcessEnvironment {
		return workspaceLimit("environment entry count must not exceed %d", maxProcessEnvironment)
	}
	allowed := make(map[string]bool, len(s.host.limits.ProcessEnvironmentAllowlist))
	for _, key := range s.host.limits.ProcessEnvironmentAllowlist {
		allowed[key] = true
	}
	for key, value := range environment {
		if !allowed[key] {
			return workspaceInvalid("environment variable %q is not allowed", key)
		}
		if strings.ContainsRune(value, 0) {
			return workspaceInvalid("environment variable %q contains a NUL byte", key)
		}
		if len(value) > maxProcessEnvironmentValueBytes {
			return workspaceLimit("environment variable %q exceeds %d bytes", key,
				maxProcessEnvironmentValueBytes)
		}
	}
	return nil
}

// validDeclaredProgram rejects a declared executable path that is not a clean
// absolute path. The path is the exact consented resource and is never
// reinterpreted by a shell.
func validDeclaredProgram(program string) error {
	if program == "" {
		return workspaceInvalid("declared program must not be empty")
	}
	if strings.ContainsRune(program, 0) {
		return workspaceInvalid("declared program contains a NUL byte")
	}
	if fileGlobPattern.MatchString(program) {
		return workspaceInvalid("declared program contains a glob")
	}
	if !strings.HasPrefix(program, "/") {
		return workspaceInvalid("declared program must be an absolute path")
	}
	for _, segment := range strings.Split(program, "/") {
		if segment == ".." {
			return workspaceInvalid("declared program may not contain %q", "..")
		}
	}
	return nil
}

func validProcessWorkingDirectory(dir string) error {
	if dir == "" {
		return nil
	}
	if strings.ContainsRune(dir, 0) {
		return workspaceInvalid("working directory contains a NUL byte")
	}
	if fileGlobPattern.MatchString(dir) {
		return workspaceInvalid("working directory contains a glob")
	}
	if !strings.HasPrefix(dir, "/") {
		return workspaceInvalid("working directory must be absolute")
	}
	for _, segment := range strings.Split(dir, "/") {
		if segment == ".." {
			return workspaceInvalid("working directory may not contain %q", "..")
		}
	}
	return nil
}

// HostsProcessLaunch starts one declared program on one exact Host. It returns
// an opaque handle for stdout, stderr, stdin, status, cancellation, and close.
func (s *ServiceSession) HostsProcessLaunch(ctx context.Context,
	spec ProcessLaunchSpec) (Handle, error) {
	host := strings.TrimSpace(spec.Host)
	scope := processScope(host, strings.TrimSpace(spec.Asset), "", spec.Arguments)
	artifact := (*cachedArtifact)(nil)
	declaredProgram := ""
	if spec.Program != "" {
		// A declared program runs an executable the Host already owns. The
		// exact absolute path plus the exact Host bind the consent; no package
		// bytes move and no artifact can be uploaded or cached for it.
		if spec.Artifact != "" || spec.Asset != "" || spec.Digest != "" {
			return 0, s.processFailure("launch", scope,
				workspaceInvalid("a declared program cannot also name an artifact or asset"))
		}
		if host == "" {
			return 0, s.processFailure("launch", scope,
				workspaceInvalid("host must not be empty"))
		}
		declaredProgram = strings.TrimSpace(spec.Program)
		if err := validDeclaredProgram(declaredProgram); err != nil {
			return 0, s.processFailure("launch", scope, err)
		}
		scope = processScope(host, declaredProgram, DeclaredProgramDigest, spec.Arguments)
	} else if spec.Artifact != "" {
		cached, ok := s.host.artifactByToken(s.ref.ID, spec.Artifact)
		if !ok {
			return 0, s.processFailure("launch", scope,
				workspaceNotFound("artifact token is not known to this plugin"))
		}
		if host != "" && host != cached.Host {
			// The requested Host is the useful audit field, but the artifact's
			// program and digest are already known and belong in the row too.
			return 0, s.processFailure("launch",
				processScope(host, cached.Program, cached.Digest, spec.Arguments),
				workspaceInvalid("artifact token belongs to another Host"))
		}
		artifact = cached
		host = cached.Host
	} else {
		digest, ok := domainplugin.NormalizeArtifactDigest(spec.Digest)
		if !ok {
			return 0, s.processFailure("launch", scope,
				workspaceInvalid("artifact digest must be a SHA-256 hex digest"))
		}
		if host == "" {
			return 0, s.processFailure("launch", scope,
				workspaceInvalid("host must not be empty"))
		}
		if err := validProcessAsset(spec.Asset); err != nil {
			return 0, s.processFailure("launch", scope, err)
		}
		scope = processScope(host, spec.Asset, digest, spec.Arguments)
		if cached, ok := s.host.artifact(s.ref.ID, host, spec.Asset, digest); ok {
			artifact = cached
		}
	}
	if artifact != nil {
		host = artifact.Host
		scope = processScope(host, artifact.Program, artifact.Digest, spec.Arguments)
	} else if declaredProgram == "" {
		scope = processScope(host, scope.Program, scope.Digest, spec.Arguments)
	}
	if err := s.validateProcessArguments(spec.Arguments); err != nil {
		return 0, s.processFailure("launch", scope, err)
	}
	if err := s.validateProcessEnvironment(spec.Environment); err != nil {
		return 0, s.processFailure("launch", scope, err)
	}
	if err := validProcessWorkingDirectory(spec.WorkingDirectory); err != nil {
		return 0, s.processFailure("launch", scope, err)
	}
	grantIDs, err := s.requireProcessGrants("launch", scope, false)
	if err != nil {
		return 0, err
	}
	if s.host.remoteProcess == nil {
		return 0, s.processFailure("launch", scope, unavailableRemoteProcess())
	}
	if artifact == nil && declaredProgram == "" {
		uploaded, uploadErr := s.HostsProcessUpload(ctx, host, spec.Asset, scope.Digest)
		if uploadErr != nil {
			return 0, uploadErr
		}
		token, _ := uploaded["artifact"].(string)
		cached, ok := s.host.artifactByToken(s.ref.ID, token)
		if !ok {
			return 0, s.processFailure("launch", scope,
				workspaceNotFound("uploaded artifact is no longer available"))
		}
		artifact = cached
	}
	executablePath := declaredProgram
	programIdentity := declaredProgram
	if artifact != nil {
		executablePath = artifact.Path
		programIdentity = artifact.Program
	}
	timeout := spec.Timeout
	if timeout <= 0 || timeout > s.host.limits.ProcessTimeout {
		timeout = s.host.limits.ProcessTimeout
	}
	idle := spec.IdleTimeout
	if idle <= 0 || idle > s.host.limits.ProcessIdleTimeout {
		idle = s.host.limits.ProcessIdleTimeout
	}
	reservation, ok := s.reserveProcess(ctx, host, scope, grantIDs)
	if !ok {
		return 0, s.processFailure("launch", scope,
			workspaceLimit("remote process concurrency limit of %d (or %d per Host) reached",
				s.host.limits.ProcessConcurrency, s.host.limits.ProcessHostConcurrency))
	}
	opened := make(chan processOpenResult, 1)
	go func() {
		stream, err := s.host.remoteProcess.Open(reservation.ctx, RemoteProcessSpec{
			Host:             host,
			Path:             executablePath,
			Program:          programIdentity,
			Arguments:        append([]string(nil), spec.Arguments...),
			Environment:      cloneStringMap(spec.Environment),
			WorkingDirectory: spec.WorkingDirectory,
		})
		opened <- processOpenResult{stream: stream, err: err}
	}()
	select {
	case result := <-opened:
		if result.err != nil {
			s.releaseReservation(reservation)
			if reservation.revoked.Load() {
				return 0, s.processRevokedFailure("launch", scope)
			}
			return 0, s.processFailure("launch", scope, result.err)
		}
		process := newRemoteProcess(s, host, scope, grantIDs, result.stream, timeout, idle)
		handle, reason := s.admitProcess(process, reservation)
		if reason != "" {
			_ = result.stream.Close()
			if reason == "revoked" {
				return 0, s.processRevokedFailure("launch", scope)
			}
			return 0, s.processFailure("launch", scope,
				workspaceLimit("stateful handle quota of %d reached", MaxHandles))
		}
		s.recordProcess("launch", scope, ServiceCodeOK)
		return handle, nil
	case <-reservation.revokedCh:
		// Revocation wins even when the port has not returned yet. A late
		// stream is closed by the drain goroutine and never receives a handle.
		go s.finishLateProcessOpen(reservation, opened)
		return 0, s.processRevokedFailure("launch", scope)
	case <-reservation.ctx.Done():
		go s.finishLateProcessOpen(reservation, opened)
		if reservation.revoked.Load() {
			return 0, s.processRevokedFailure("launch", scope)
		}
		err := reservation.ctx.Err()
		if err == nil {
			err = context.Canceled
		}
		return 0, s.processFailure("launch", scope, err)
	}
}

// processOpenResult is one remote Open return, delivered by value so the
// launch goroutine never holds a partially initialized stream.
type processOpenResult struct {
	stream RemoteProcessStream
	err    error
}

// finishLateProcessOpen reaps an Open that returned after revocation won the
// race. The stream is closed before the pending slot is released, so a revoked
// launch leaves neither a live remote process nor a quota reservation.
func (s *ServiceSession) finishLateProcessOpen(reservation *processReservation,
	opened <-chan processOpenResult) {
	result := <-opened
	if result.stream != nil {
		_ = result.stream.Close()
	}
	s.releaseReservation(reservation)
}

// processRevokedFailure records a launch refused because the exact grant or
// the session epoch was revoked while the remote port was opening. It is a
// typed capability revocation, not a generic fault and not a fresh consent
// request.
func (s *ServiceSession) processRevokedFailure(method string,
	scope domainplugin.Scope) error {
	converted := revokedServiceError(ServiceHostsProcess, method, s.subject,
		domainplugin.PermissionHostsProcess, scope,
		"the plugin capability was revoked while opening the remote process")
	s.recordProcess(method, scope, converted.Code)
	return converted
}

// artifact returns one cached upload owned by pluginID for a Host, program,
// and digest. The cache is never searched across plugins.
func (h *HostServices) artifact(pluginID, host, program, digest string) (*cachedArtifact, bool) {
	h.processMu.Lock()
	defer h.processMu.Unlock()
	for _, entry := range h.artifacts[pluginID] {
		if entry.Host == host && entry.Program == program && entry.Digest == digest {
			copy := *entry
			return &copy, true
		}
	}
	return nil, false
}

// processReservation is one in-flight remote Open. It is registered under
// s.mu before the port call, carries the exact grant ids that authorized the
// launch, and is revalidated under the same lock that issues the handle.
// Revocation or session teardown marks it revoked and cancels its context; an
// Open that still returns a stream is closed without ever receiving a handle.
type processReservation struct {
	host     string
	scope    domainplugin.Scope
	grantIDs []string
	epoch    uint64
	ctx      context.Context
	cancel   context.CancelFunc

	revoked    atomic.Bool
	revokeOnce sync.Once
	revokedCh  chan struct{}
	released   bool // guarded by ServiceSession.mu
}

// revoke marks the reservation revoked and cancels its Open call. Closing the
// revoked channel wakes the launch goroutine even when the port honors only
// cancellation of the caller context.
func (r *processReservation) revoke() {
	if r == nil {
		return
	}
	r.revokeOnce.Do(func() {
		r.revoked.Store(true)
		close(r.revokedCh)
		r.cancel()
	})
}

// reserveProcess registers one in-flight Open. The pending counters guard the
// concurrency slot while the port call runs; a closed session or a full quota
// refuses the reservation before any bytes are opened.
func (s *ServiceSession) reserveProcess(ctx context.Context, host string,
	scope domainplugin.Scope, grantIDs []string) (*processReservation, bool) {
	if s == nil {
		return nil, false
	}
	workCtx, cancelWork := s.workContext(ctx)
	openCtx, cancelOpen := context.WithCancel(workCtx)
	cancel := func() {
		cancelOpen()
		cancelWork()
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		cancel()
		return nil, false
	}
	if s.processRunning+s.pendingProcess >= s.host.limits.ProcessConcurrency {
		s.mu.Unlock()
		cancel()
		return nil, false
	}
	if s.processHostRunning[host]+s.pendingProcessHost[host] >=
		s.host.limits.ProcessHostConcurrency {
		s.mu.Unlock()
		cancel()
		return nil, false
	}
	reservation := &processReservation{
		host:      host,
		scope:     scope,
		grantIDs:  append([]string(nil), grantIDs...),
		epoch:     s.handleEpoch,
		ctx:       openCtx,
		cancel:    cancel,
		revokedCh: make(chan struct{}),
	}
	s.pendingProcess++
	s.pendingProcessHost[host]++
	s.pendingLaunches[reservation] = struct{}{}
	s.mu.Unlock()
	return reservation, true
}

// releaseReservation consumes one pending slot. It is idempotent because the
// revocation sweep and the launch goroutine can both reach teardown.
func (s *ServiceSession) releaseReservation(reservation *processReservation) {
	if s == nil || reservation == nil {
		return
	}
	s.mu.Lock()
	if reservation.released || reservation.epoch != s.handleEpoch {
		// A reservation from an older epoch was already accounted for when the
		// epoch reset the counters. Mark it consumed and return before any
		// decrement, so a late callback cannot free a fresh-epoch slot.
		reservation.released = true
		s.mu.Unlock()
		return
	}
	reservation.released = true
	delete(s.pendingLaunches, reservation)
	if s.pendingProcess > 0 {
		s.pendingProcess--
	}
	if s.pendingProcessHost[reservation.host] > 0 {
		s.pendingProcessHost[reservation.host]--
	}
	s.mu.Unlock()
	reservation.cancel()
}

// processCoveringGrantIDsLocked returns the still-active grant ids that cover
// one launch. The caller holds s.mu, so a per-grant revocation cannot remove
// its grant between this check and handle issue.
func (s *ServiceSession) processCoveringGrantIDsLocked(required domainplugin.Scope,
	grantIDs []string) []string {
	if s == nil || s.host == nil || s.host.authority == nil {
		return nil
	}
	var covering []string
	for _, grantID := range grantIDs {
		grant, ok := s.host.authority.GrantByID(s.subject, grantID)
		if !ok || grant.Pending || grant.Permission != domainplugin.PermissionHostsProcess {
			continue
		}
		if grant.Scope.Covers(required) {
			covering = append(covering, grantID)
		}
	}
	return covering
}

// admitProcess inserts one opened process and returns its handle. It consumes
// the reservation and revalidates the authorizing grants inside the same
// critical section. A non-empty reason names why no handle was issued; the
// caller must close the opened stream and release the reservation.
func (s *ServiceSession) admitProcess(process *remoteProcess,
	reservation *processReservation) (Handle, string) {
	s.mu.Lock()
	if reservation.released || reservation.epoch != s.handleEpoch {
		// The epoch sweep already reset this reservation's pending slot (or a
		// per-grant sweep removed the reservation before the reset). Consume it
		// before touching any counter so a late admission cannot steal a
		// fresh-epoch slot.
		reservation.released = true
		s.mu.Unlock()
		return 0, "revoked"
	}
	reservation.released = true
	delete(s.pendingLaunches, reservation)
	if s.pendingProcess > 0 {
		s.pendingProcess--
	}
	if s.pendingProcessHost[process.host] > 0 {
		s.pendingProcessHost[process.host]--
	}
	if s.closed || reservation.revoked.Load() {
		s.mu.Unlock()
		return 0, "revoked"
	}
	covering := s.processCoveringGrantIDsLocked(reservation.scope, reservation.grantIDs)
	if len(covering) == 0 {
		s.mu.Unlock()
		return 0, "revoked"
	}
	if s.processRunning >= s.host.limits.ProcessConcurrency ||
		s.processHostRunning[process.host] >= s.host.limits.ProcessHostConcurrency {
		s.mu.Unlock()
		return 0, "limit"
	}
	handles := s.handles
	if handles == nil {
		s.mu.Unlock()
		return 0, "limit"
	}
	handle, err := handles.Issue(process)
	if err != nil {
		s.mu.Unlock()
		return 0, "limit"
	}
	process.grantIDs = covering
	s.processRunning++
	s.processHostRunning[process.host]++
	s.processes[handle] = process
	process.handle = handle
	process.quotaHeld = true
	process.start()
	s.mu.Unlock()
	reservation.cancel()
	return handle, ""
}

// releaseProcessQuota consumes the process's exactly-once quota claim. The
// claim is cleared under s.mu, so a revocation sweep that reset the counters
// and the late terminate of an old process cannot double-release a slot now
// owned by a process admitted under the new epoch.
func (s *ServiceSession) releaseProcessQuota(process *remoteProcess) {
	if s == nil || process == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !process.quotaHeld {
		return
	}
	process.quotaHeld = false
	if s.processRunning > 0 {
		s.processRunning--
	}
	if s.processHostRunning[process.host] > 0 {
		s.processHostRunning[process.host]--
	}
}

// process resolves one live process handle and rechecks the launch capability.
func (s *ServiceSession) processHandle(handle Handle, method string,
	scopeHint domainplugin.Scope) (*remoteProcess, error) {
	s.mu.Lock()
	process := s.processes[handle]
	closed := s.closed
	s.mu.Unlock()
	if closed || process == nil {
		return nil, s.processFailure(method, scopeHint,
			workspaceInvalid("process handle is not valid"))
	}
	if err := s.capabilityRevoked(process.epoch,
		domainplugin.PermissionHostsProcess, process.scope); err != nil {
		return nil, s.processFailure(method, process.scope, err)
	}
	return process, nil
}

// HostsProcessRead drains one selected stream. An empty result with eof false
// means no data is buffered yet; the guest polls again.
func (s *ServiceSession) HostsProcessRead(ctx context.Context, handle Handle,
	streamName string, limit int) ([]byte, bool, error) {
	process, err := s.processHandle(handle, "read", domainplugin.Scope{Kind: domainplugin.ScopeProcess})
	if err != nil {
		return nil, false, err
	}
	if limit <= 0 || limit > s.host.limits.ProcessChunkBytes {
		limit = s.host.limits.ProcessChunkBytes
	}
	buffer := process.stdout
	if streamName == "stderr" {
		buffer = process.stderr
	} else if streamName != "" && streamName != "stdout" {
		return nil, false, s.processFailure("read", process.scope,
			workspaceInvalid("stream must be stdout or stderr"))
	}
	data, eof := buffer.wait(ctx, limit, process.done)
	return data, eof, nil
}

// HostsProcessWrite writes one stdin chunk.
func (s *ServiceSession) HostsProcessWrite(handle Handle, data []byte) (int, error) {
	process, err := s.processHandle(handle, "write", domainplugin.Scope{Kind: domainplugin.ScopeProcess})
	if err != nil {
		return 0, err
	}
	if len(data) > s.host.limits.ProcessChunkBytes {
		return 0, s.processFailure("write", process.scope,
			workspaceLimit("stdin chunk must not exceed %d bytes", s.host.limits.ProcessChunkBytes))
	}
	written, err := process.writeStdin(data)
	if err != nil {
		return written, s.processFailure("write", process.scope, err)
	}
	return written, nil
}

// HostsProcessCloseStdin closes stdin while stdout and stderr stay readable.
func (s *ServiceSession) HostsProcessCloseStdin(handle Handle) error {
	process, err := s.processHandle(handle, "close_stdin", domainplugin.Scope{Kind: domainplugin.ScopeProcess})
	if err != nil {
		return err
	}
	if err := process.closeStdin(); err != nil {
		return s.processFailure("close_stdin", process.scope, err)
	}
	s.recordProcess("close_stdin", process.scope, ServiceCodeOK)
	return nil
}

// RemoteProcessStatus is one process status snapshot.
type RemoteProcessStatus struct {
	Running        bool  `json:"running"`
	Exited         bool  `json:"exited"`
	ExitCode       int   `json:"exit_code"`
	HasExitCode    bool  `json:"has_exit_code"`
	Cancelled      bool  `json:"cancelled"`
	TimedOut       bool  `json:"timed_out"`
	IdleExpired    bool  `json:"idle_expired"`
	OutputExceeded bool  `json:"output_exceeded"`
	OutputBytes    int64 `json:"output_bytes"`
	StdinClosed    bool  `json:"stdin_closed"`
}

// HostsProcessStatus reports the current process state.
func (s *ServiceSession) HostsProcessStatus(handle Handle) (RemoteProcessStatus, error) {
	process, err := s.processHandle(handle, "status", domainplugin.Scope{Kind: domainplugin.ScopeProcess})
	if err != nil {
		return RemoteProcessStatus{}, err
	}
	return process.status(), nil
}

// HostsProcessCancel terminates one process and keeps its handle so the guest
// can still read buffered output and the final status.
func (s *ServiceSession) HostsProcessCancel(handle Handle) error {
	process, err := s.processHandle(handle, "cancel", domainplugin.Scope{Kind: domainplugin.ScopeProcess})
	if err != nil {
		return err
	}
	process.terminate("cancelled")
	s.recordProcess("cancel", process.scope, ServiceCodeOK)
	return nil
}

// HostsProcessClose terminates one process, reaps its transport, and releases
// the handle and its quota.
func (s *ServiceSession) HostsProcessClose(handle Handle) error {
	s.mu.Lock()
	process := s.processes[handle]
	if process != nil {
		delete(s.processes, handle)
	}
	handles := s.handles
	s.mu.Unlock()
	if process == nil {
		return s.processFailure("close", domainplugin.Scope{Kind: domainplugin.ScopeProcess},
			workspaceInvalid("process handle is not valid"))
	}
	if handles != nil {
		_ = handles.Release(handle)
	}
	process.terminate("closed")
	s.recordProcess("close", process.scope, ServiceCodeOK)
	return nil
}

func unavailableRemoteProcess() error {
	return &workspaceFailure{Code: ServiceCodeFault,
		Problem: "remote process port is not configured", Cause: ErrServiceUnavailable}
}

func cloneStringMap(values map[string]string) map[string]string {
	if len(values) == 0 {
		return nil
	}
	copy := make(map[string]string, len(values))
	for key, value := range values {
		copy[key] = value
	}
	return copy
}

// processBuffer is one bounded, lossless output queue. A read drains bytes the
// pumps appended; a process that never reads stops growing at the output quota
// because the total is bounded by the process, not the buffer.
type processBuffer struct {
	mu     sync.Mutex
	data   []byte
	eof    bool
	notify chan struct{}
}

func newProcessBuffer() *processBuffer {
	return &processBuffer{notify: make(chan struct{}, 1)}
}

func (b *processBuffer) append(data []byte) {
	if len(data) == 0 {
		return
	}
	b.mu.Lock()
	b.data = append(b.data, data...)
	b.mu.Unlock()
	select {
	case b.notify <- struct{}{}:
	default:
	}
}

func (b *processBuffer) finish() {
	b.mu.Lock()
	b.eof = true
	b.mu.Unlock()
	select {
	case b.notify <- struct{}{}:
	default:
	}
}

func (b *processBuffer) drain(limit int) ([]byte, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if limit > len(b.data) {
		limit = len(b.data)
	}
	data := append([]byte(nil), b.data[:limit]...)
	b.data = b.data[limit:]
	return data, b.eof && len(b.data) == 0
}

// wait returns buffered data, waiting until data arrives, the stream ends, the
// process is closed, or the caller's deadline expires.
func (b *processBuffer) wait(ctx context.Context, limit int, done <-chan struct{}) ([]byte, bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		data, eof := b.drain(limit)
		if len(data) > 0 || eof {
			return data, eof
		}
		select {
		case <-b.notify:
		case <-done:
			data, eof = b.drain(limit)
			return data, eof
		case <-ctx.Done():
			return nil, false
		}
	}
}

// remoteProcess is one live remote execution and its bounded output.
type remoteProcess struct {
	session  *ServiceSession
	handle   Handle
	epoch    uint64
	host     string
	scope    domainplugin.Scope
	grantIDs []string
	stream   RemoteProcessStream
	started  time.Time
	hard     time.Duration
	idle     time.Duration

	stdout *processBuffer
	stderr *processBuffer

	activity chan struct{}
	done     chan struct{}
	stop     chan struct{}

	stopOnce      sync.Once
	finishOnce    sync.Once
	terminateOnce sync.Once
	// quotaHeld is guarded by ServiceSession.mu. It is the exactly-once claim
	// on one concurrency slot: a revocation sweep that resets the counters
	// clears it under the same lock, so a late terminate from the old epoch can
	// never decrement a slot admitted under a fresh epoch.
	quotaHeld   bool
	stdinMu     sync.Mutex
	mu          sync.Mutex
	exitCode    int
	hasExit     bool
	exited      bool
	cancelled   bool
	timedOut    bool
	idleExpired bool
	outputLimit bool
	outputBytes int64
	stdinClosed bool
	closed      bool
}

func newRemoteProcess(session *ServiceSession, host string,
	scope domainplugin.Scope, grantIDs []string, stream RemoteProcessStream,
	timeout, idle time.Duration) *remoteProcess {
	process := &remoteProcess{
		session:  session,
		epoch:    session.handleEpochSnapshot(),
		host:     host,
		scope:    scope,
		grantIDs: append([]string(nil), grantIDs...),
		stream:   stream,
		started:  session.host.now(),
		hard:     timeout,
		idle:     idle,
		stdout:   newProcessBuffer(),
		stderr:   newProcessBuffer(),
		activity: make(chan struct{}, 1),
		done:     make(chan struct{}),
		stop:     make(chan struct{}),
	}
	// The pumps, the exit waiter, and the timeout watchers start only after
	// admission commits the concurrency slot. A fast exit can then release the
	// slot it actually holds, and a refused admission never starts them.
	return process
}

func (p *remoteProcess) start() {
	go p.pump(p.stream, p.stdout)
	go p.pump(p.stream.Stderr(), p.stderr)
	go p.waitExit()
	go p.watch(p.hard, p.idle)
	p.touch()
}

func (p *remoteProcess) touch() {
	select {
	case p.activity <- struct{}{}:
	default:
	}
}

func (p *remoteProcess) pump(reader io.Reader, buffer *processBuffer) {
	if reader == nil {
		buffer.finish()
		return
	}
	chunk := make([]byte, 32<<10)
	for {
		n, err := reader.Read(chunk)
		if n > 0 {
			if !p.appendOutput(buffer, chunk[:n]) {
				return
			}
			p.touch()
		}
		if err != nil {
			buffer.finish()
			return
		}
	}
}

func (p *remoteProcess) appendOutput(buffer *processBuffer, data []byte) bool {
	p.mu.Lock()
	if p.outputBytes+int64(len(data)) > int64(p.session.host.limits.ProcessOutputBytes) {
		p.outputLimit = true
		p.mu.Unlock()
		buffer.finish()
		p.terminate("output-limit")
		return false
	}
	p.outputBytes += int64(len(data))
	p.mu.Unlock()
	buffer.append(data)
	return true
}

func (p *remoteProcess) waitExit() {
	code, ok := p.stream.ExitCode()
	p.mu.Lock()
	p.exited = true
	p.exitCode = code
	p.hasExit = ok
	limit := p.outputLimit
	p.mu.Unlock()
	p.finishOnce.Do(func() { close(p.done) })
	p.stopOnce.Do(func() { close(p.stop) })
	p.releaseQuota()
	result := "exit"
	if ok {
		result = fmt.Sprintf("exit:%d", code)
	}
	if limit {
		result = "exit:output-limit"
	}
	p.session.recordProcessDuration("exit", p.scope, result,
		p.session.host.now().Sub(p.started))
}

func (p *remoteProcess) watch(hard, idle time.Duration) {
	hardTimer := time.NewTimer(hard)
	defer hardTimer.Stop()
	idleTimer := time.NewTimer(idle)
	defer idleTimer.Stop()
	for {
		select {
		case <-p.stop:
			return
		case <-p.activity:
			if !idleTimer.Stop() {
				select {
				case <-idleTimer.C:
				default:
				}
			}
			idleTimer.Reset(idle)
		case <-hardTimer.C:
			p.terminate("timeout")
			return
		case <-idleTimer.C:
			p.terminate("idle")
			return
		}
	}
}

// A guest closing a timed-out process must wait for the watcher to release
// its slot before the guest can launch a replacement.
func (p *remoteProcess) terminate(reason string) {
	p.terminateOnce.Do(func() { p.closeStream(reason) })
}

func (p *remoteProcess) closeStream(reason string) {
	p.mu.Lock()
	p.closed = true
	switch reason {
	case "cancelled":
		p.cancelled = true
	case "timeout":
		p.timedOut = true
	case "idle":
		p.idleExpired = true
	case "output-limit":
		p.outputLimit = true
	}
	p.mu.Unlock()
	_ = p.stream.Close()
	p.stopOnce.Do(func() { close(p.stop) })
	p.releaseQuota()
	switch reason {
	case "cancelled", "timeout", "idle", "output-limit", "revoked":
		p.session.recordProcessDuration(reason, p.scope, ServiceCodeOK,
			p.session.host.now().Sub(p.started))
	}
}

func (p *remoteProcess) releaseQuota() {
	p.session.releaseProcessQuota(p)
}

func (p *remoteProcess) writeStdin(data []byte) (int, error) {
	p.mu.Lock()
	closed := p.closed
	stdinClosed := p.stdinClosed
	exited := p.exited
	p.mu.Unlock()
	if stdinClosed {
		return 0, workspaceInvalid("stdin is closed")
	}
	if closed || exited {
		return 0, workspaceInvalid("process has finished")
	}
	p.stdinMu.Lock()
	n, err := p.stream.Write(data)
	p.stdinMu.Unlock()
	if n > 0 {
		p.touch()
	}
	return n, err
}

func (p *remoteProcess) closeStdin() error {
	p.mu.Lock()
	if p.stdinClosed {
		p.mu.Unlock()
		return nil
	}
	p.stdinClosed = true
	p.mu.Unlock()
	if err := p.stream.CloseWrite(); err != nil {
		return err
	}
	p.touch()
	return nil
}

func (p *remoteProcess) status() RemoteProcessStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	return RemoteProcessStatus{
		Running:        !p.exited && !p.closed,
		Exited:         p.exited,
		ExitCode:       p.exitCode,
		HasExitCode:    p.hasExit,
		Cancelled:      p.cancelled,
		TimedOut:       p.timedOut,
		IdleExpired:    p.idleExpired,
		OutputExceeded: p.outputLimit,
		OutputBytes:    p.outputBytes,
		StdinClosed:    p.stdinClosed,
	}
}
