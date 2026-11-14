package plugin_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	appplugin "github.com/mslxl/natcatty/application/plugin"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
	domainpluginabi "github.com/mslxl/natcatty/domain/plugin/abi"
)

const processTestAsset = "bin/worker"

var processTestBytes = []byte("#!/bin/sh\necho worker\n")

func processTestDigest() string {
	sum := sha256.Sum256(processTestBytes)
	return hex.EncodeToString(sum[:])
}

func zeroDigest() string { return strings.Repeat("0", 64) }

// chunkQueue is an unbounded in-memory stdout/stderr source. A test pushes
// whole chunks; the host pump reads them.
type chunkQueue struct {
	mu     sync.Mutex
	chunks [][]byte
	closed bool
	notify chan struct{}
}

func newChunkQueue() *chunkQueue {
	return &chunkQueue{notify: make(chan struct{}, 1)}
}

func (q *chunkQueue) push(data []byte) {
	q.mu.Lock()
	if !q.closed {
		q.chunks = append(q.chunks, append([]byte(nil), data...))
	}
	q.mu.Unlock()
	q.signal()
}

func (q *chunkQueue) close() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	q.signal()
}

func (q *chunkQueue) signal() {
	select {
	case q.notify <- struct{}{}:
	default:
	}
}

func (q *chunkQueue) Read(buffer []byte) (int, error) {
	for {
		q.mu.Lock()
		if len(q.chunks) > 0 {
			n := copy(buffer, q.chunks[0])
			if n == len(q.chunks[0]) {
				q.chunks = q.chunks[1:]
			} else {
				q.chunks[0] = q.chunks[0][n:]
			}
			q.mu.Unlock()
			return n, nil
		}
		if q.closed {
			q.mu.Unlock()
			return 0, io.EOF
		}
		q.mu.Unlock()
		<-q.notify
	}
}

// fakeRemoteStream models one host-side remote process: the test controls
// stdout and stderr, observes stdin, and decides when and how the process
// exits.
type fakeRemoteStream struct {
	stdout *chunkQueue
	stderr *chunkQueue

	mu          sync.Mutex
	stdin       bytes.Buffer
	stdinClosed bool
	closed      bool
	exitCode    int
	hasExit     bool
	doneOnce    sync.Once
	done        chan struct{}
}

func newFakeRemoteStream() *fakeRemoteStream {
	return &fakeRemoteStream{
		stdout: newChunkQueue(), stderr: newChunkQueue(), done: make(chan struct{}),
	}
}

func (s *fakeRemoteStream) Read(buffer []byte) (int, error) { return s.stdout.Read(buffer) }

func (s *fakeRemoteStream) Write(buffer []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.stdinClosed {
		return 0, io.ErrClosedPipe
	}
	return s.stdin.Write(buffer)
}

func (s *fakeRemoteStream) Stderr() io.Reader { return s.stderr }

func (s *fakeRemoteStream) CloseWrite() error {
	s.mu.Lock()
	s.stdinClosed = true
	s.mu.Unlock()
	return nil
}

func (s *fakeRemoteStream) Close() error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.stdout.close()
	s.stderr.close()
	s.doneOnce.Do(func() { close(s.done) })
	return nil
}

func (s *fakeRemoteStream) ExitCode() (int, bool) {
	<-s.done
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exitCode, s.hasExit
}

func (s *fakeRemoteStream) emitStdout(text string) { s.stdout.push([]byte(text)) }
func (s *fakeRemoteStream) emitStderr(text string) { s.stderr.push([]byte(text)) }

// finish ends the process with a real exit status.
func (s *fakeRemoteStream) finish(code int) {
	s.mu.Lock()
	s.exitCode = code
	s.hasExit = true
	s.mu.Unlock()
	s.stdout.close()
	s.stderr.close()
	s.doneOnce.Do(func() { close(s.done) })
}

func (s *fakeRemoteStream) stdinText() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stdin.String()
}

func (s *fakeRemoteStream) state() (stdinClosed, closed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stdinClosed, s.closed
}

type processUpload struct {
	host    string
	digest  string
	path    string
	content []byte
}

// fakeProcessPort is the exact-Host execution port. It never spawns anything;
// it records uploads and opens test-controlled streams.
type processRemoval struct {
	host string
	path string
}

type fakeProcessPort struct {
	mu        sync.Mutex
	uploads   []processUpload
	specs     []appplugin.RemoteProcessSpec
	streams   []*fakeRemoteStream
	removals  []processRemoval
	removeErr error
	// finishOnOpen makes every opened process exit immediately so a stress
	// loop exercises the fast-exit quota release path.
	finishOnOpen bool
}

func (p *fakeProcessPort) Upload(_ context.Context, host string,
	content io.Reader, size int64, digest string) (appplugin.RemoteArtifact, error) {
	data, err := io.ReadAll(content)
	if err != nil {
		return appplugin.RemoteArtifact{}, err
	}
	if int64(len(data)) != size {
		return appplugin.RemoteArtifact{}, fmt.Errorf("upload size %d, want %d", len(data), size)
	}
	p.mu.Lock()
	path := fmt.Sprintf("/remote/natcatty-plugin-%d", len(p.uploads)+1)
	p.uploads = append(p.uploads, processUpload{
		host: host, digest: digest, path: path, content: data,
	})
	p.mu.Unlock()
	return appplugin.RemoteArtifact{Path: path}, nil
}

func (p *fakeProcessPort) Open(_ context.Context,
	spec appplugin.RemoteProcessSpec) (appplugin.RemoteProcessStream, error) {
	stream := newFakeRemoteStream()
	p.mu.Lock()
	finish := p.finishOnOpen
	p.specs = append(p.specs, spec)
	p.streams = append(p.streams, stream)
	p.mu.Unlock()
	if finish {
		stream.finish(0)
	}
	return stream, nil
}

func (p *fakeProcessPort) Remove(_ context.Context, host string,
	artifact appplugin.RemoteArtifact) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.removals = append(p.removals, processRemoval{host: host, path: artifact.Path})
	return p.removeErr
}

func (p *fakeProcessPort) removalList() []processRemoval {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]processRemoval(nil), p.removals...)
}

func (p *fakeProcessPort) setRemoveErr(err error) {
	p.mu.Lock()
	p.removeErr = err
	p.mu.Unlock()
}

func (p *fakeProcessPort) uploadList() []processUpload {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]processUpload(nil), p.uploads...)
}

func (p *fakeProcessPort) specList() []appplugin.RemoteProcessSpec {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]appplugin.RemoteProcessSpec(nil), p.specs...)
}

func (p *fakeProcessPort) stream(index int) *fakeRemoteStream {
	p.mu.Lock()
	defer p.mu.Unlock()
	if index >= len(p.streams) {
		return nil
	}
	return p.streams[index]
}

// blockingOpenPort deliberately ignores the Open context and waits for the
// test to release it. It proves the process service returns a typed revocation
// promptly even when the transport itself is slow, then closes the late stream
// without issuing a handle.
type blockingOpenPort struct {
	*fakeProcessPort
	entered chan struct{}
	release chan struct{}

	mu      sync.Mutex
	streams []*fakeRemoteStream
}

func newBlockingOpenPort() *blockingOpenPort {
	return &blockingOpenPort{
		fakeProcessPort: &fakeProcessPort{},
		entered:         make(chan struct{}, 1),
		release:         make(chan struct{}),
	}
}

func (p *blockingOpenPort) Open(_ context.Context,
	spec appplugin.RemoteProcessSpec) (appplugin.RemoteProcessStream, error) {
	select {
	case p.entered <- struct{}{}:
	default:
	}
	<-p.release
	stream := newFakeRemoteStream()
	p.fakeProcessPort.mu.Lock()
	p.fakeProcessPort.specs = append(p.fakeProcessPort.specs, spec)
	p.fakeProcessPort.mu.Unlock()
	p.mu.Lock()
	p.streams = append(p.streams, stream)
	p.mu.Unlock()
	return stream, nil
}

func (p *blockingOpenPort) lastStream() *fakeRemoteStream {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.streams) == 0 {
		return nil
	}
	return p.streams[len(p.streams)-1]
}

// gatedCloseStream blocks Close until the test releases it. It models a
// transport that is slow to reap so a revocation sweep resets the counters
// before the old process's quota release runs.
type gatedCloseStream struct {
	*fakeRemoteStream
	entered     chan struct{}
	release     chan struct{}
	enteredOnce sync.Once
}

func (s *gatedCloseStream) Close() error {
	s.enteredOnce.Do(func() { close(s.entered) })
	<-s.release
	return s.fakeRemoteStream.Close()
}

// gatedClosePort arms one Open to return a stream whose Close blocks. It lets
// tests interleave a re-granted launch with the late quota release of the
// process that a revocation sweep captured.
type gatedClosePort struct {
	*fakeProcessPort

	mu      sync.Mutex
	armed   bool
	entered chan struct{}
	release chan struct{}
}

func newGatedClosePort() *gatedClosePort {
	return &gatedClosePort{fakeProcessPort: &fakeProcessPort{}}
}

func (p *gatedClosePort) arm() {
	p.mu.Lock()
	p.armed = true
	p.entered = make(chan struct{})
	p.release = make(chan struct{})
	p.mu.Unlock()
}

func (p *gatedClosePort) gate() (entered, release chan struct{}) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.entered, p.release
}

func (p *gatedClosePort) Open(_ context.Context,
	spec appplugin.RemoteProcessSpec) (appplugin.RemoteProcessStream, error) {
	p.mu.Lock()
	armed := p.armed
	p.armed = false
	entered, release := p.entered, p.release
	p.mu.Unlock()
	stream := newFakeRemoteStream()
	p.fakeProcessPort.mu.Lock()
	p.fakeProcessPort.specs = append(p.fakeProcessPort.specs, spec)
	p.fakeProcessPort.streams = append(p.fakeProcessPort.streams, stream)
	p.fakeProcessPort.mu.Unlock()
	if armed {
		return &gatedCloseStream{fakeRemoteStream: stream, entered: entered, release: release}, nil
	}
	return stream, nil
}

func (p *gatedClosePort) liveStreams() int {
	p.fakeProcessPort.mu.Lock()
	streams := append([]*fakeRemoteStream(nil), p.fakeProcessPort.streams...)
	p.fakeProcessPort.mu.Unlock()
	live := 0
	for _, stream := range streams {
		if _, closed := stream.state(); !closed {
			live++
		}
	}
	return live
}

type remoteProcessFixture struct {
	*serviceFixture
	port *fakeProcessPort
}

func newRemoteProcessFixture(t *testing.T, limits appplugin.ServiceLimits,
	files fstest.MapFS) *remoteProcessFixture {
	t.Helper()
	if files == nil {
		files = fstest.MapFS{processTestAsset: {Data: processTestBytes}}
	}
	port := &fakeProcessPort{}
	base := newServiceFixture(t, limits, func(deps *appplugin.ServiceDeps) {
		deps.RemoteProcess = port
	})
	base.session.AttachPackage(files)
	return &remoteProcessFixture{serviceFixture: base, port: port}
}

func (f *remoteProcessFixture) grantProcess(host, program, digest, policy string,
	arguments ...string) domainplugin.PermissionGrant {
	return f.authority.AddGrant(appplugin.SubjectForRef(f.ref), domainplugin.PermissionGrant{
		Permission: domainplugin.PermissionHostsProcess,
		Scope: domainplugin.Scope{
			Kind: domainplugin.ScopeProcess, Host: host, Program: program,
			Digest: digest, ArgPolicy: policy, Arguments: arguments,
		},
		Persistence: domainplugin.GrantPersistenceSession,
		Origin:      domainplugin.GrantOriginConsent,
		GrantedAt:   *f.now,
	})
}

func (f *remoteProcessFixture) upload(t *testing.T, host, asset, digest string) map[string]any {
	t.Helper()
	uploaded, err := f.session.HostsProcessUpload(context.Background(), host, asset, digest)
	if err != nil {
		t.Fatalf("HostsProcessUpload(%s, %s): %v", host, asset, err)
	}
	return uploaded
}

func (f *remoteProcessFixture) launch(t *testing.T,
	spec appplugin.ProcessLaunchSpec) appplugin.Handle {
	t.Helper()
	handle, err := f.session.HostsProcessLaunch(context.Background(), spec)
	if err != nil {
		t.Fatalf("HostsProcessLaunch: %v", err)
	}
	return handle
}

func waitForProcessCondition(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		if condition() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		<-ticker.C
	}
}

func TestRemoteProcessUploadVerifiesPackageAssetAndDigest(t *testing.T) {
	fixture := newRemoteProcessFixture(t, defaultServiceLimits(), nil)
	digest := processTestDigest()
	fixture.grantProcess("host-a", processTestAsset, digest, domainplugin.ArgPolicyAny)
	// The mismatch and missing-asset paths still require a covering grant for
	// the declared program and digest; they fail after the grant check.
	fixture.grantProcess("host-a", processTestAsset, zeroDigest(), domainplugin.ArgPolicyAny)
	fixture.grantProcess("host-a", "bin/missing", zeroDigest(), domainplugin.ArgPolicyAny)

	uploaded := fixture.upload(t, "host-a", processTestAsset, "sha256:"+digest)
	token, _ := uploaded["artifact"].(string)
	if token == "" {
		t.Fatalf("upload response has no artifact token: %v", uploaded)
	}
	if uploaded["host"] != "host-a" || uploaded["program"] != processTestAsset ||
		uploaded["digest"] != digest {
		t.Fatalf("upload response = %v", uploaded)
	}
	if size, _ := uploaded["size"].(int64); size != int64(len(processTestBytes)) {
		t.Fatalf("upload size = %#v", uploaded["size"])
	}
	uploads := fixture.port.uploadList()
	if len(uploads) != 1 {
		t.Fatalf("port uploads = %d, want 1", len(uploads))
	}
	if uploads[0].host != "host-a" || uploads[0].digest != digest ||
		!bytes.Equal(uploads[0].content, processTestBytes) {
		t.Fatalf("port upload = %+v", uploads[0])
	}

	// A repeat upload reuses the cached verified artifact instead of streaming
	// the same bytes twice.
	repeated := fixture.upload(t, "host-a", processTestAsset, digest)
	if repeated["artifact"] != token {
		t.Fatalf("repeat upload token = %v, want %s", repeated["artifact"], token)
	}
	if got := len(fixture.port.uploadList()); got != 1 {
		t.Fatalf("repeat upload streamed again: %d uploads", got)
	}

	// A digest mismatch never reaches the Host.
	_, err := fixture.session.HostsProcessUpload(context.Background(),
		"host-a", processTestAsset, zeroDigest())
	if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeInvalid {
		t.Fatalf("digest mismatch code = %q, want invalid", code)
	}
	if got := len(fixture.port.uploadList()); got != 1 {
		t.Fatalf("digest mismatch streamed bytes: %d uploads", got)
	}

	// A missing asset is a typed not-found, not a port failure.
	_, err = fixture.session.HostsProcessUpload(context.Background(),
		"host-a", "bin/missing", zeroDigest())
	if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeNotFound {
		t.Fatalf("missing asset code = %q, want not-found", code)
	}

	// An asset id may not escape the calling plugin's own package.
	for _, asset := range []string{"../other/worker", "/bin/sh", "bin\\worker"} {
		_, err = fixture.session.HostsProcessUpload(context.Background(),
			"host-a", asset, digest)
		if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeInvalid {
			t.Fatalf("asset %q code = %q, want invalid", asset, code)
		}
	}

	if fixture.audit.count(domainplugin.AuditProcess) == 0 {
		t.Fatal("process upload was not audited")
	}
}

// TestRemoteProcessAuthorizeConsentShowsTheExactDescriptor proves the
// host-rendered consent surface receives the Host, asset program, structured
// arguments, digest, and requested lifetime, with no shell command line.
func TestRemoteProcessAuthorizeConsentShowsTheExactDescriptor(t *testing.T) {
	consent := &consentStub{decision: domainplugin.ConsentDecision{Allow: true, Persist: true}}
	fixture := newServiceFixture(t, defaultServiceLimits(), func(deps *appplugin.ServiceDeps) {
		deps.Consent = consent
	})
	digest := processTestDigest()
	arguments := []string{"--once", "--token", "s3cr3t"}
	grant, err := fixture.session.HostsProcessAuthorize(context.Background(),
		appplugin.ProcessAuthorizeSpec{
			Host: "host-a", Program: processTestAsset,
			Digest:    "sha256:" + strings.ToUpper(digest),
			ArgPolicy: domainplugin.ArgPolicyExact, Arguments: arguments,
		})
	if err != nil {
		t.Fatalf("HostsProcessAuthorize: %v", err)
	}
	requests := consent.snapshot()
	if len(requests) != 1 {
		t.Fatalf("consent requests = %d, want 1", len(requests))
	}
	request := requests[0]
	if request.PluginID != fixture.ref.ID || request.PluginName != fixture.ref.Name {
		t.Fatalf("consent identity = %+v", request)
	}
	if request.Permission != domainplugin.PermissionHostsProcess ||
		request.Risk != domainplugin.ConsentRiskRemoteCommand {
		t.Fatalf("consent permission/risk = %+v", request)
	}
	if request.Persistence != domainplugin.GrantPersistenceSession {
		t.Fatalf("consent lifetime = %q, want a session-scoped request", request.Persistence)
	}
	scope := request.Scope
	if scope.Host != "host-a" || scope.Program != processTestAsset ||
		scope.Digest != digest || scope.ArgPolicy != domainplugin.ArgPolicyExact ||
		len(scope.Arguments) != 3 || scope.Arguments[2] != "s3cr3t" {
		t.Fatalf("consent scope = %+v", scope)
	}
	if grant.Persistence != domainplugin.GrantPersistencePersistent {
		t.Fatalf("grant persistence = %q, want persistent", grant.Persistence)
	}
	// The request carries structured fields only; there is no shell string.
	if strings.Contains(scope.Program, " -c ") || strings.Contains(scope.Program, "&&") {
		t.Fatalf("consent program looks like a shell command: %q", scope.Program)
	}
}

func TestRemoteProcessCrossPluginAssetAndTokenDenied(t *testing.T) {
	fixture := newRemoteProcessFixture(t, defaultServiceLimits(), nil)
	digest := processTestDigest()
	fixture.grantProcess("host-a", processTestAsset, digest, domainplugin.ArgPolicyAny)
	uploaded := fixture.upload(t, "host-a", processTestAsset, digest)
	token, _ := uploaded["artifact"].(string)

	otherRef := appplugin.PluginRef{
		ID: "acme.other", Name: "Other", Version: "1.0.0",
		Source: domainplugin.SourceLocalFile,
	}
	other := fixture.host.Open(otherRef,
		domainplugin.NewFiberID("installed", otherRef.ID, 2), nil)
	if other == nil {
		t.Fatal("opening the second plugin session failed")
	}
	other.BindHandles(appplugin.NewHandleTable(appplugin.MaxHandles))
	// The second plugin has its own package and its own covering grant, so any
	// denial below is about the asset or token crossing plugins, not permission.
	other.AttachPackage(fstest.MapFS{"bin/other": {Data: []byte("other")}})
	fixture.authority.AddGrant(appplugin.SubjectForRef(otherRef), domainplugin.PermissionGrant{
		Permission: domainplugin.PermissionHostsProcess,
		Scope: domainplugin.Scope{
			Kind: domainplugin.ScopeProcess, Host: "host-a",
			Program: processTestAsset, Digest: digest,
			ArgPolicy: domainplugin.ArgPolicyAny,
		},
		Persistence: domainplugin.GrantPersistenceSession,
		Origin:      domainplugin.GrantOriginConsent,
		GrantedAt:   *fixture.now,
	})

	// The declared asset id is resolved in the caller's own package only.
	_, err := other.HostsProcessUpload(context.Background(),
		"host-a", processTestAsset, digest)
	if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeNotFound {
		t.Fatalf("cross-plugin asset upload code = %q, want not-found", code)
	}
	// The first plugin's token is not resolvable by the second.
	_, err = other.HostsProcessLaunch(context.Background(),
		appplugin.ProcessLaunchSpec{Artifact: token})
	if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeNotFound {
		t.Fatalf("cross-plugin token launch code = %q, want not-found", code)
	}
	if got := len(fixture.port.uploadList()); got != 1 {
		t.Fatalf("cross-plugin requests uploaded %d artifacts, want 1", got)
	}
	if got := len(fixture.port.specList()); got != 0 {
		t.Fatalf("cross-plugin requests opened %d processes, want 0", got)
	}
}

func TestRemoteProcessLaunchStreamsStdioAndReportsExit(t *testing.T) {
	fixture := newRemoteProcessFixture(t, defaultServiceLimits(), nil)
	digest := processTestDigest()
	fixture.grantProcess("host-a", processTestAsset, digest,
		domainplugin.ArgPolicyExact, "--once")
	uploaded := fixture.upload(t, "host-a", processTestAsset, digest)
	token, _ := uploaded["artifact"].(string)

	handle := fixture.launch(t, appplugin.ProcessLaunchSpec{
		Host: "host-a", Artifact: token,
		Arguments:        []string{"--once"},
		Environment:      map[string]string{"PATH": "/usr/bin"},
		WorkingDirectory: "/tmp",
	})
	specs := fixture.port.specList()
	if len(specs) != 1 {
		t.Fatalf("opened specs = %d, want 1", len(specs))
	}
	spec := specs[0]
	if spec.Host != "host-a" || spec.Program != processTestAsset ||
		spec.Path != fixture.port.uploadList()[0].path ||
		len(spec.Arguments) != 1 || spec.Arguments[0] != "--once" ||
		spec.Environment["PATH"] != "/usr/bin" || spec.WorkingDirectory != "/tmp" {
		t.Fatalf("launch spec = %+v", spec)
	}
	stream := fixture.port.stream(0)

	if written, err := fixture.session.HostsProcessWrite(handle, []byte("ping")); err != nil || written != 4 {
		t.Fatalf("HostsProcessWrite = %d, %v", written, err)
	}
	if got := stream.stdinText(); got != "ping" {
		t.Fatalf("remote stdin = %q, want ping", got)
	}
	stream.emitStdout("standard output")
	stream.emitStderr("standard error")
	stdout, eof, err := fixture.session.HostsProcessRead(context.Background(), handle, "stdout", 0)
	if err != nil || eof || string(stdout) != "standard output" {
		t.Fatalf("stdout = %q, %v, %v", stdout, eof, err)
	}
	stderr, eof, err := fixture.session.HostsProcessRead(context.Background(), handle, "stderr", 0)
	if err != nil || eof || string(stderr) != "standard error" {
		t.Fatalf("stderr = %q, %v, %v", stderr, eof, err)
	}

	if err := fixture.session.HostsProcessCloseStdin(handle); err != nil {
		t.Fatalf("HostsProcessCloseStdin: %v", err)
	}
	if stdinClosed, _ := stream.state(); !stdinClosed {
		t.Fatal("close_stdin did not reach the remote stream")
	}
	if _, err := fixture.session.HostsProcessWrite(handle, []byte("late")); err == nil {
		t.Fatal("write after close_stdin succeeded")
	}

	// Two seconds of wall-clock lifetime, measured on the host clock.
	*fixture.now = fixture.now.Add(2 * time.Second)
	stream.finish(7)
	var status appplugin.RemoteProcessStatus
	waitForProcessCondition(t, "the remote exit status", func() bool {
		current, err := fixture.session.HostsProcessStatus(handle)
		if err != nil {
			return false
		}
		status = current
		return current.Exited
	})
	if status.Running || !status.HasExitCode || status.ExitCode != 7 || status.StdinClosed != true {
		t.Fatalf("final status = %+v", status)
	}
	// The exit waiter and the output pump race: the status may report the exit
	// before the pump has marked stdout EOF, so wait for the readable EOF.
	waitForProcessCondition(t, "stdout EOF after exit", func() bool {
		_, eof, err := fixture.session.HostsProcessRead(context.Background(), handle, "stdout", 0)
		return err == nil && eof
	})

	if err := fixture.session.HostsProcessClose(handle); err != nil {
		t.Fatalf("HostsProcessClose: %v", err)
	}
	if _, err := fixture.session.HostsProcessStatus(handle); err == nil {
		t.Fatal("closed process handle stayed usable")
	}

	// waitExit publishes the status before it appends the exit audit row.
	waitForProcessCondition(t, "the exit audit row", func() bool {
		fixture.audit.mu.Lock()
		defer fixture.audit.mu.Unlock()
		for _, event := range fixture.audit.events {
			if event.Event == domainplugin.AuditProcess &&
				event.Reason == "hosts_process.exit:exit:7" {
				return true
			}
		}
		return false
	})
	fixture.audit.mu.Lock()
	defer fixture.audit.mu.Unlock()
	exitFound := false
	for _, event := range fixture.audit.events {
		if event.Scope != nil && len(event.Scope.Arguments) != 0 {
			t.Fatalf("process audit leaked arguments: %+v", event.Scope)
		}
		if event.Event == domainplugin.AuditProcess &&
			event.Reason == "hosts_process.exit:exit:7" {
			exitFound = true
			if event.DurationMS != 2000 {
				t.Fatalf("exit audit duration = %dms, want 2000ms", event.DurationMS)
			}
		}
	}
	if !exitFound {
		t.Fatal("exit audit row disappeared")
	}
}

func TestRemoteProcessCancelAndCloseReleaseTheProcess(t *testing.T) {
	limits := defaultServiceLimits()
	limits.ProcessConcurrency = 1
	fixture := newRemoteProcessFixture(t, limits, nil)
	digest := processTestDigest()
	fixture.grantProcess("host-a", processTestAsset, digest, domainplugin.ArgPolicyAny)

	handle := fixture.launch(t, appplugin.ProcessLaunchSpec{
		Host: "host-a", Asset: processTestAsset, Digest: digest,
	})
	stream := fixture.port.stream(0)
	stream.emitStdout("before cancel")
	data, eof, err := fixture.session.HostsProcessRead(context.Background(), handle, "stdout", 0)
	if err != nil || eof || string(data) != "before cancel" {
		t.Fatalf("stdout before cancel = %q, %v, %v", data, eof, err)
	}

	if err := fixture.session.HostsProcessCancel(handle); err != nil {
		t.Fatalf("HostsProcessCancel: %v", err)
	}
	status, err := fixture.session.HostsProcessStatus(handle)
	if err != nil || !status.Cancelled || status.Running {
		t.Fatalf("status after cancel = %+v, %v", status, err)
	}
	if _, closed := stream.state(); !closed {
		t.Fatal("cancel did not close the remote stream")
	}

	// Concurrency quota is released, so a new launch succeeds while the
	// cancelled handle is still pollable.
	second := fixture.launch(t, appplugin.ProcessLaunchSpec{
		Host: "host-a", Asset: processTestAsset, Digest: digest,
	})
	if second == handle {
		t.Fatal("launch reused a handle")
	}

	if err := fixture.session.HostsProcessClose(handle); err != nil {
		t.Fatalf("HostsProcessClose: %v", err)
	}
	if _, err := fixture.session.HostsProcessStatus(handle); err == nil {
		t.Fatal("cancelled then closed handle stayed usable")
	}
}

func TestRemoteProcessTimeoutAndIdleTimeoutTerminate(t *testing.T) {
	t.Run("hard timeout", func(t *testing.T) {
		limits := defaultServiceLimits()
		limits.ProcessTimeout = 5 * time.Second
		fixture := newRemoteProcessFixture(t, limits, nil)
		digest := processTestDigest()
		fixture.grantProcess("host-a", processTestAsset, digest, domainplugin.ArgPolicyAny)
		handle := fixture.launch(t, appplugin.ProcessLaunchSpec{
			Host: "host-a", Asset: processTestAsset, Digest: digest,
			Timeout: 30 * time.Millisecond,
		})
		stream := fixture.port.stream(0)
		waitForProcessCondition(t, "the hard timeout", func() bool {
			status, err := fixture.session.HostsProcessStatus(handle)
			_, closed := stream.state()
			return err == nil && status.TimedOut && closed
		})
	})

	t.Run("idle timeout", func(t *testing.T) {
		limits := defaultServiceLimits()
		limits.ProcessTimeout = 5 * time.Second
		fixture := newRemoteProcessFixture(t, limits, nil)
		digest := processTestDigest()
		fixture.grantProcess("host-a", processTestAsset, digest, domainplugin.ArgPolicyAny)
		handle := fixture.launch(t, appplugin.ProcessLaunchSpec{
			Host: "host-a", Asset: processTestAsset, Digest: digest,
			IdleTimeout: 30 * time.Millisecond,
		})
		waitForProcessCondition(t, "the idle timeout", func() bool {
			status, err := fixture.session.HostsProcessStatus(handle)
			return err == nil && status.IdleExpired
		})
	})
}

func TestRemoteProcessPerPluginAndPerHostQuotas(t *testing.T) {
	t.Run("per Host concurrency across two grants", func(t *testing.T) {
		limits := defaultServiceLimits()
		limits.ProcessConcurrency = 2
		limits.ProcessHostConcurrency = 1
		fixture := newRemoteProcessFixture(t, limits, nil)
		digest := processTestDigest()
		fixture.grantProcess("host-a", processTestAsset, digest, domainplugin.ArgPolicyAny)
		fixture.grantProcess("host-b", processTestAsset, digest, domainplugin.ArgPolicyAny)

		first := fixture.launch(t, appplugin.ProcessLaunchSpec{
			Host: "host-a", Asset: processTestAsset, Digest: digest,
		})
		second := fixture.launch(t, appplugin.ProcessLaunchSpec{
			Host: "host-b", Asset: processTestAsset, Digest: digest,
		})
		_, err := fixture.session.HostsProcessLaunch(context.Background(),
			appplugin.ProcessLaunchSpec{
				Host: "host-a", Asset: processTestAsset, Digest: digest,
			})
		if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeLimit {
			t.Fatalf("second Host-a launch code = %q, want limit", code)
		}
		fixture.session.HostsProcessClose(first)
		third := fixture.launch(t, appplugin.ProcessLaunchSpec{
			Host: "host-a", Asset: processTestAsset, Digest: digest,
		})
		fixture.session.HostsProcessClose(second)
		fixture.session.HostsProcessClose(third)
	})

	t.Run("upload and cache quotas", func(t *testing.T) {
		limits := defaultServiceLimits()
		limits.ProcessUploadBytes = int64(len(processTestBytes)) + 8
		limits.ProcessCacheBytes = int64(len(processTestBytes))*2 - 1
		secondAsset := "bin/second"
		secondBytes := []byte(string(processTestBytes) + "#2\n")
		fixture := newRemoteProcessFixture(t, limits, fstest.MapFS{
			processTestAsset: {Data: processTestBytes},
			secondAsset:      {Data: secondBytes},
		})
		firstDigest := processTestDigest()
		secondSum := sha256.Sum256(secondBytes)
		secondDigest := hex.EncodeToString(secondSum[:])
		fixture.grantProcess("host-a", processTestAsset, firstDigest, domainplugin.ArgPolicyAny)
		fixture.grantProcess("host-a", secondAsset, secondDigest, domainplugin.ArgPolicyAny)

		fixture.upload(t, "host-a", processTestAsset, firstDigest)
		_, err := fixture.session.HostsProcessUpload(context.Background(),
			"host-a", secondAsset, secondDigest)
		if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeLimit {
			t.Fatalf("cache quota code = %q, want limit", code)
		}

		small := defaultServiceLimits()
		small.ProcessUploadBytes = 4
		tooLarge := newRemoteProcessFixture(t, small, nil)
		tooLarge.grantProcess("host-a", processTestAsset, processTestDigest(),
			domainplugin.ArgPolicyAny)
		_, err = tooLarge.session.HostsProcessUpload(context.Background(),
			"host-a", processTestAsset, processTestDigest())
		if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeLimit {
			t.Fatalf("upload quota code = %q, want limit", code)
		}
	})

	t.Run("bounded output", func(t *testing.T) {
		limits := defaultServiceLimits()
		limits.ProcessOutputBytes = 8
		fixture := newRemoteProcessFixture(t, limits, nil)
		digest := processTestDigest()
		fixture.grantProcess("host-a", processTestAsset, digest, domainplugin.ArgPolicyAny)
		handle := fixture.launch(t, appplugin.ProcessLaunchSpec{
			Host: "host-a", Asset: processTestAsset, Digest: digest,
		})
		fixture.port.stream(0).emitStdout(strings.Repeat("x", 32))
		waitForProcessCondition(t, "the output limit", func() bool {
			status, err := fixture.session.HostsProcessStatus(handle)
			return err == nil && status.OutputExceeded
		})
	})

	t.Run("environment allowlist working directory and chunk", func(t *testing.T) {
		fixture := newRemoteProcessFixture(t, defaultServiceLimits(), nil)
		digest := processTestDigest()
		fixture.grantProcess("host-a", processTestAsset, digest, domainplugin.ArgPolicyAny)

		_, err := fixture.session.HostsProcessLaunch(context.Background(),
			appplugin.ProcessLaunchSpec{
				Host: "host-a", Asset: processTestAsset, Digest: digest,
				Environment: map[string]string{"SECRET_TOKEN": "not-allowed"},
			})
		if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeInvalid {
			t.Fatalf("disallowed environment code = %q, want invalid", code)
		}
		_, err = fixture.session.HostsProcessLaunch(context.Background(),
			appplugin.ProcessLaunchSpec{
				Host: "host-a", Asset: processTestAsset, Digest: digest,
				WorkingDirectory: "relative/path",
			})
		if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeInvalid {
			t.Fatalf("relative working directory code = %q, want invalid", code)
		}
		_, err = fixture.session.HostsProcessLaunch(context.Background(),
			appplugin.ProcessLaunchSpec{
				Host: "host-a", Asset: processTestAsset, Digest: digest,
				WorkingDirectory: "/tmp/../etc",
			})
		if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeInvalid {
			t.Fatalf("escaping working directory code = %q, want invalid", code)
		}
		handle := fixture.launch(t, appplugin.ProcessLaunchSpec{
			Host: "host-a", Asset: processTestAsset, Digest: digest,
		})
		limits := fixture.host.Limits()
		_, err = fixture.session.HostsProcessWrite(handle,
			bytes.Repeat([]byte("x"), limits.ProcessChunkBytes+1))
		if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeLimit {
			t.Fatalf("oversized stdin chunk code = %q, want limit", code)
		}
	})
}

// TestRemoteProcessTwoHostGrantsAndPerGrantRevocation proves two exact-Host
// grants run concurrently, an artifact token is bound to its Host, revoking one
// grant terminates only that Host's process, and audit rows never carry the
// secret arguments or stdin.
func TestRemoteProcessTwoHostGrantsAndPerGrantRevocation(t *testing.T) {
	fixture := newRemoteProcessFixture(t, defaultServiceLimits(), nil)
	digest := processTestDigest()
	const secret = "s3cr3t-argument-value"
	grantA := fixture.grantProcess("host-a", processTestAsset, digest,
		domainplugin.ArgPolicyExact, "--token", secret)
	grantB := fixture.grantProcess("host-b", processTestAsset, digest,
		domainplugin.ArgPolicyExact, "--token", secret)

	tokenA, _ := fixture.upload(t, "host-a", processTestAsset, digest)["artifact"].(string)
	tokenB, _ := fixture.upload(t, "host-b", processTestAsset, digest)["artifact"].(string)
	first := fixture.launch(t, appplugin.ProcessLaunchSpec{
		Host: "host-a", Artifact: tokenA,
		Arguments: []string{"--token", secret},
	})
	second := fixture.launch(t, appplugin.ProcessLaunchSpec{
		Host: "host-b", Artifact: tokenB,
		Arguments: []string{"--token", secret},
	})

	// The token names one Host; another Host cannot use it.
	_, err := fixture.session.HostsProcessLaunch(context.Background(),
		appplugin.ProcessLaunchSpec{
			Host: "host-b", Artifact: tokenA,
			Arguments: []string{"--token", secret},
		})
	if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeInvalid {
		t.Fatalf("cross-Host artifact code = %q, want invalid", code)
	}

	if _, ok := fixture.authority.RevokeGrant(appplugin.SubjectForRef(fixture.ref), grantA.ID); !ok {
		t.Fatal("grant A was not revoked")
	}
	if _, err := fixture.session.HostsProcessStatus(first); err == nil {
		t.Fatal("the revoked Host's process stayed reachable")
	}
	status, err := fixture.session.HostsProcessStatus(second)
	if err != nil || !status.Running {
		t.Fatalf("the surviving Host's process = %+v, %v", status, err)
	}

	fixture.audit.mu.Lock()
	defer fixture.audit.mu.Unlock()
	for _, event := range fixture.audit.events {
		raw, err := json.Marshal(event)
		if err != nil {
			t.Fatalf("marshal audit event: %v", err)
		}
		if strings.Contains(string(raw), secret) {
			t.Fatalf("audit event leaked a process argument: %s", raw)
		}
		if event.Event != domainplugin.AuditProcess || event.Scope == nil {
			continue
		}
		if len(event.Scope.Arguments) != 0 {
			t.Fatalf("process audit scope kept arguments: %+v", event.Scope)
		}
		// A rejected handle has no resource to name; every row that does name
		// one keeps the Host, program, and digest.
		if event.Scope.Host == "" {
			continue
		}
		if event.Scope.Program == "" || event.Scope.Digest == "" {
			t.Fatalf("process audit scope lost the non-secret fields: %+v", event.Scope)
		}
	}
	if grantB.ID == grantA.ID {
		t.Fatal("two Host grants shared one stable id")
	}
}

// TestRemoteProcessRefusesLocalAndArbitraryExecution proves the service has no
// local process path and no shell command line: without the exact-Host port it
// returns a typed fault, absolute or escaping programs are invalid, and an
// unknown artifact token is not resolved.
// TestRemoteProcessRevocationDuringOpenIsPromptAndLeaksNothing is the TOCTOU
// regression: the grant check that gated launch happened before Open, and the
// in-flight process was not yet in s.processes, so a revocation sweep could
// miss it. Revocation must cancel the pending open, return a typed revoked
// failure, close the late stream, and release the concurrency slot.
func TestRemoteProcessRevocationDuringOpenIsPromptAndLeaksNothing(t *testing.T) {
	limits := defaultServiceLimits()
	limits.ProcessConcurrency = 1
	limits.ProcessHostConcurrency = 1
	port := newBlockingOpenPort()
	fixture := newServiceFixture(t, limits, func(deps *appplugin.ServiceDeps) {
		deps.RemoteProcess = port
	})
	fixture.session.AttachPackage(fstest.MapFS{processTestAsset: {Data: processTestBytes}})
	digest := processTestDigest()
	grant := fixture.authority.AddGrant(appplugin.SubjectForRef(fixture.ref),
		domainplugin.PermissionGrant{
			Permission: domainplugin.PermissionHostsProcess,
			Scope: domainplugin.Scope{
				Kind: domainplugin.ScopeProcess, Host: "host-a",
				Program: processTestAsset, Digest: digest,
				ArgPolicy: domainplugin.ArgPolicyAny,
			},
			Persistence: domainplugin.GrantPersistenceSession,
			GrantedAt:   *fixture.now,
		})

	launched := make(chan error, 1)
	go func() {
		_, err := fixture.session.HostsProcessLaunch(context.Background(),
			appplugin.ProcessLaunchSpec{
				Host: "host-a", Asset: processTestAsset, Digest: digest,
			})
		launched <- err
	}()
	select {
	case <-port.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("launch never reached remote Open")
	}
	if _, ok := fixture.authority.RevokeGrant(appplugin.SubjectForRef(fixture.ref),
		grant.ID); !ok {
		t.Fatal("the exact grant was not revoked")
	}
	select {
	case err := <-launched:
		if err == nil {
			t.Fatal("a revoked launch returned a handle")
		}
		if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeInvalid {
			t.Fatalf("revoked launch code = %q, want invalid", code)
		}
		var revoked *appplugin.CapabilityRevokedError
		if !errors.As(err, &revoked) {
			t.Fatalf("revoked launch error = %v, want CapabilityRevokedError", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("revocation did not return promptly while Open was blocked")
	}

	// Open is deliberately uncooperative and still returns a stream. It must be
	// closed by the drain path without a handle ever being issued.
	close(port.release)
	var late *fakeRemoteStream
	waitForProcessCondition(t, "the late stream to be closed", func() bool {
		late = port.lastStream()
		if late == nil {
			return false
		}
		_, closed := late.state()
		return closed
	})

	// The pending slot was released: with a plugin limit of one, a fresh grant
	// and launch can run immediately (the port no longer blocks).
	fixture.authority.AddGrant(appplugin.SubjectForRef(fixture.ref),
		domainplugin.PermissionGrant{
			Permission: domainplugin.PermissionHostsProcess,
			Scope: domainplugin.Scope{
				Kind: domainplugin.ScopeProcess, Host: "host-a",
				Program: processTestAsset, Digest: digest,
				ArgPolicy: domainplugin.ArgPolicyAny,
			},
			Persistence: domainplugin.GrantPersistenceSession,
			GrantedAt:   *fixture.now,
		})
	handle, err := fixture.session.HostsProcessLaunch(context.Background(),
		appplugin.ProcessLaunchSpec{
			Host: "host-a", Asset: processTestAsset, Digest: digest,
		})
	if err != nil {
		t.Fatalf("launch after revoked open: %v", err)
	}
	if err := fixture.session.HostsProcessClose(handle); err != nil {
		t.Fatalf("close after revoked open: %v", err)
	}
}

// TestRemoteProcessCloseDuringOpenCancelsInFlightLaunch covers unload/close
// racing the remote port: closing the HostServices session must promptly fail
// the launch as revoked and close a late stream.
func TestRemoteProcessCloseDuringOpenCancelsInFlightLaunch(t *testing.T) {
	limits := defaultServiceLimits()
	port := newBlockingOpenPort()
	fixture := newServiceFixture(t, limits, func(deps *appplugin.ServiceDeps) {
		deps.RemoteProcess = port
	})
	fixture.session.AttachPackage(fstest.MapFS{processTestAsset: {Data: processTestBytes}})
	digest := processTestDigest()
	fixture.authority.AddGrant(appplugin.SubjectForRef(fixture.ref),
		domainplugin.PermissionGrant{
			Permission: domainplugin.PermissionHostsProcess,
			Scope: domainplugin.Scope{
				Kind: domainplugin.ScopeProcess, Host: "host-a",
				Program: processTestAsset, Digest: digest,
				ArgPolicy: domainplugin.ArgPolicyAny,
			},
			Persistence: domainplugin.GrantPersistenceSession,
			GrantedAt:   *fixture.now,
		})

	launched := make(chan error, 1)
	go func() {
		_, err := fixture.session.HostsProcessLaunch(context.Background(),
			appplugin.ProcessLaunchSpec{
				Host: "host-a", Asset: processTestAsset, Digest: digest,
			})
		launched <- err
	}()
	select {
	case <-port.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("launch never reached remote Open")
	}
	fixture.host.Close(fixture.fiber)
	select {
	case err := <-launched:
		if err == nil {
			t.Fatal("a launch unloaded during Open returned a handle")
		}
		var revoked *appplugin.CapabilityRevokedError
		if !errors.As(err, &revoked) {
			t.Fatalf("unload during Open error = %v, want CapabilityRevokedError", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("unload did not return promptly while Open was blocked")
	}
	close(port.release)
	waitForProcessCondition(t, "the late stream to be closed", func() bool {
		late := port.lastStream()
		if late == nil {
			return false
		}
		_, closed := late.state()
		return closed
	})
}

// TestRemoteProcessRevocationRacingAdmissionLeavesNoHandleOrSlot races the
// grant revalidation at admission against a concurrent revocation. Open is
// released in the same scheduling window as Revoke: a launch that wins
// admission must still lose its handle to the sweep, and a launch that loses
// must fail typed without leaking the single process slot.
func TestRemoteProcessRevocationRacingAdmissionLeavesNoHandleOrSlot(t *testing.T) {
	const iterations = 40
	limits := defaultServiceLimits()
	limits.ProcessConcurrency = 1
	limits.ProcessHostConcurrency = 1
	digest := processTestDigest()
	for iteration := 0; iteration < iterations; iteration++ {
		port := newBlockingOpenPort()
		fixture := newServiceFixture(t, limits, func(deps *appplugin.ServiceDeps) {
			deps.RemoteProcess = port
		})
		fixture.session.AttachPackage(fstest.MapFS{
			processTestAsset: {Data: processTestBytes},
		})
		subject := appplugin.SubjectForRef(fixture.ref)
		grant := func() {
			fixture.authority.AddGrant(subject, domainplugin.PermissionGrant{
				Permission: domainplugin.PermissionHostsProcess,
				Scope: domainplugin.Scope{
					Kind: domainplugin.ScopeProcess, Host: "host-a",
					Program: processTestAsset, Digest: digest,
					ArgPolicy: domainplugin.ArgPolicyAny,
				},
				Persistence: domainplugin.GrantPersistenceSession,
				GrantedAt:   *fixture.now,
			})
		}
		grant()
		type launchResult struct {
			handle appplugin.Handle
			err    error
		}
		launched := make(chan launchResult, 1)
		go func() {
			handle, err := fixture.session.HostsProcessLaunch(context.Background(),
				appplugin.ProcessLaunchSpec{
					Host: "host-a", Asset: processTestAsset, Digest: digest,
				})
			launched <- launchResult{handle: handle, err: err}
		}()
		select {
		case <-port.entered:
		case <-time.After(3 * time.Second):
			t.Fatalf("iteration %d: launch never reached remote Open", iteration)
		}
		revoked := make(chan struct{})
		go func() {
			defer close(revoked)
			fixture.authority.Revoke(subject, domainplugin.PermissionHostsProcess)
		}()
		close(port.release)
		result := <-launched
		<-revoked

		if result.err == nil {
			// Admission won the race, but the revocation sweep runs under the
			// same session lock and must have invalidated the issued handle.
			if _, err := fixture.session.HostsProcessStatus(result.handle); err == nil {
				t.Fatalf("iteration %d: handle admitted across revocation survived the sweep",
					iteration)
			}
		} else {
			var capability *appplugin.CapabilityRevokedError
			if !errors.As(result.err, &capability) {
				if code := serviceErrorCode(t, result.err); code != appplugin.ServiceCodeDenied {
					t.Fatalf("iteration %d: racing launch failed with %v, want typed revocation or denial",
						iteration, result.err)
				}
			}
		}
		waitForProcessCondition(t,
			fmt.Sprintf("iteration %d late stream close", iteration), func() bool {
				late := port.lastStream()
				if late == nil {
					return false
				}
				_, closed := late.state()
				return closed
			})

		// The one slot is free: a fresh grant launches immediately. A bounded
		// retry absorbs the window between a late stream closing and its
		// reservation being released; a real leak still fails.
		fixture.session.AttachPackage(fstest.MapFS{
			processTestAsset: {Data: processTestBytes},
		})
		grant()
		deadline := time.Now().Add(200 * time.Millisecond)
		var handle appplugin.Handle
		var err error
		for {
			handle, err = fixture.session.HostsProcessLaunch(context.Background(),
				appplugin.ProcessLaunchSpec{
					Host: "host-a", Asset: processTestAsset, Digest: digest,
				})
			if err == nil {
				break
			}
			var service *appplugin.ServiceError
			if errors.As(err, &service) && service.Code == appplugin.ServiceCodeLimit &&
				time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
				continue
			}
			t.Fatalf("iteration %d: launch after racing revocation: %v", iteration, err)
		}
		if err := fixture.session.HostsProcessClose(handle); err != nil {
			t.Fatalf("iteration %d: close after racing revocation: %v", iteration, err)
		}
	}
}

// TestRemoteProcessFastExitReleasesQuotaAcrossRepeatedLaunches stresses the
// fast-exit path: every remote process exits before the caller observes it,
// with one plugin slot and one per-Host slot. A missed release surfaces as a
// typed limit failure inside the loop.
func TestRemoteProcessFastExitReleasesQuotaAcrossRepeatedLaunches(t *testing.T) {
	limits := defaultServiceLimits()
	limits.ProcessConcurrency = 1
	limits.ProcessHostConcurrency = 1
	fixture := newRemoteProcessFixture(t, limits, nil)
	fixture.port.finishOnOpen = true
	digest := processTestDigest()
	fixture.grantProcess("host-a", processTestAsset, digest, domainplugin.ArgPolicyAny)
	const launches = 150
	for iteration := 0; iteration < launches; iteration++ {
		handle, err := fixture.session.HostsProcessLaunch(context.Background(),
			appplugin.ProcessLaunchSpec{
				Host: "host-a", Asset: processTestAsset, Digest: digest,
			})
		if err != nil {
			t.Fatalf("launch %d of %d after a fast exit: %v", iteration+1, launches, err)
		}
		waitForProcessCondition(t, fmt.Sprintf("launch %d exit", iteration+1), func() bool {
			status, err := fixture.session.HostsProcessStatus(handle)
			return err == nil && status.Exited
		})
		if err := fixture.session.HostsProcessClose(handle); err != nil {
			t.Fatalf("close launch %d: %v", iteration+1, err)
		}
	}
}

// TestRemoteProcessRepeatedCancelAndTimeoutReleaseEverything repeats explicit
// cancellation and hard-timeout termination with one plugin and per-Host slot.
// Every stream must close, every handle and slot must be reusable, and the
// pump/exit/watch goroutines must drain rather than accumulate.
func TestRemoteProcessRepeatedCancelAndTimeoutReleaseEverything(t *testing.T) {
	limits := defaultServiceLimits()
	limits.ProcessConcurrency = 1
	limits.ProcessHostConcurrency = 1
	fixture := newRemoteProcessFixture(t, limits, nil)
	digest := processTestDigest()
	fixture.grantProcess("host-a", processTestAsset, digest, domainplugin.ArgPolicyAny)
	baseline := runtime.NumGoroutine()
	const rounds = 60
	for iteration := 0; iteration < rounds; iteration++ {
		spec := appplugin.ProcessLaunchSpec{
			Host: "host-a", Asset: processTestAsset, Digest: digest,
		}
		timeout := iteration%2 == 1
		if timeout {
			spec.Timeout = 20 * time.Millisecond
		}
		handle := fixture.launch(t, spec)
		if timeout {
			waitForProcessCondition(t, fmt.Sprintf("timeout %d", iteration), func() bool {
				status, err := fixture.session.HostsProcessStatus(handle)
				return err == nil && status.TimedOut && !status.Running
			})
		} else {
			if err := fixture.session.HostsProcessCancel(handle); err != nil {
				t.Fatalf("cancel %d: %v", iteration, err)
			}
			status, err := fixture.session.HostsProcessStatus(handle)
			if err != nil || !status.Cancelled || status.Running {
				t.Fatalf("cancel %d status = %+v, %v", iteration, status, err)
			}
		}
		if err := fixture.session.HostsProcessClose(handle); err != nil {
			t.Fatalf("close %d: %v", iteration, err)
		}
		// The single slot is reusable only after termination released it.
		next := fixture.launch(t, appplugin.ProcessLaunchSpec{
			Host: "host-a", Asset: processTestAsset, Digest: digest,
		})
		if err := fixture.session.HostsProcessClose(next); err != nil {
			t.Fatalf("close probe %d: %v", iteration, err)
		}
	}
	for index := 0; index < rounds*2; index++ {
		stream := fixture.port.stream(index)
		if stream == nil {
			t.Fatalf("stream %d was never opened", index)
		}
		if _, closed := stream.state(); !closed {
			t.Fatalf("stream %d remained open after cancel/timeout/close", index)
		}
	}
	waitForProcessCondition(t, "the process goroutines to drain", func() bool {
		return runtime.NumGoroutine() <= baseline+4
	})
}

// TestManagerReleaseRemoteArtifactsOnDisableRevokeUninstall drives the three
// manager lifecycle paths that are not an unload or a per-grant service
// revocation. Each path must remove the exact uploaded path from its exact
// Host while the grant still exists, audit the removal, and leave the local
// token cache consistent so an old token is never launchable.
func TestManagerReleaseRemoteArtifactsOnDisableRevokeUninstall(t *testing.T) {
	digest := processTestDigest()
	processScope := domainplugin.Scope{
		Kind: domainplugin.ScopeProcess, Host: "host-a",
		Program: processTestAsset, Digest: digest,
		ArgPolicy: domainplugin.ArgPolicyAny,
	}
	manifest := managerManifest("acme.processcleanup",
		[]string{"commands", "hosts.process"}, nil,
		map[string]domainplugin.Scope{"hosts.process": processScope})
	port := &fakeProcessPort{}
	audit := &recordingAudit{}
	manager, _, validator, _ := managerFixture(t, manifest,
		map[string][]byte{processTestAsset: processTestBytes}, nil, audit,
		appplugin.WithRemoteProcess(port))
	record := installForManager(t, manager, validator)
	ctx := context.Background()
	decisions := []domainplugin.PermissionDecision{
		{Permission: domainplugin.PermissionCommands, Allow: true},
		{Permission: domainplugin.PermissionHostsProcess, Allow: true},
	}
	enable := func() {
		t.Helper()
		if err := manager.Enable(ctx, record.ID, decisions); err != nil {
			t.Fatalf("Enable: %v", err)
		}
	}
	session := func() *appplugin.ServiceSession {
		t.Helper()
		fibers := manager.Container().Fibers()
		if len(fibers) != 1 {
			t.Fatalf("fibers = %d, want 1", len(fibers))
		}
		active, ok := manager.Services().Session(fibers[0].ID())
		if !ok {
			t.Fatal("active plugin has no host-service session")
		}
		return active
	}
	upload := func() (string, string) {
		t.Helper()
		uploaded, err := session().HostsProcessUpload(ctx, "host-a",
			processTestAsset, digest)
		if err != nil {
			t.Fatalf("HostsProcessUpload: %v", err)
		}
		uploads := port.uploadList()
		if len(uploads) == 0 {
			t.Fatal("upload did not reach the Host")
		}
		return uploaded["artifact"].(string), uploads[len(uploads)-1].path
	}
	removalPaths := func() []string {
		t.Helper()
		var paths []string
		for _, removal := range port.removalList() {
			if removal.host != "host-a" {
				t.Fatalf("removal host = %q, want host-a", removal.host)
			}
			paths = append(paths, removal.path)
		}
		return paths
	}

	enable()
	firstToken, firstPath := upload()
	if err := manager.Disable(ctx, record.ID); err != nil {
		t.Fatalf("Disable: %v", err)
	}
	if paths := removalPaths(); len(paths) != 1 || paths[0] != firstPath {
		t.Fatalf("disable removals = %+v, want %s", paths, firstPath)
	}

	// Re-enabling cannot launch the old token: the local cache was dropped.
	enable()
	if _, err := session().HostsProcessLaunch(ctx, appplugin.ProcessLaunchSpec{
		Host: "host-a", Artifact: firstToken,
	}); err == nil {
		t.Fatal("a token cached before disable remained launchable")
	}
	_, secondPath := upload()
	if err := manager.Revoke(ctx, record.ID,
		domainplugin.PermissionHostsProcess); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if paths := removalPaths(); len(paths) != 2 || paths[1] != secondPath {
		t.Fatalf("revoke removals = %+v, want second path %s", paths, secondPath)
	}

	enable()
	_, thirdPath := upload()
	if err := manager.Uninstall(ctx, record.ID, false); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if paths := removalPaths(); len(paths) != 3 || paths[2] != thirdPath {
		t.Fatalf("uninstall removals = %+v, want third path %s", paths, thirdPath)
	}

	audit.mu.Lock()
	okRemovals := 0
	for _, event := range audit.events {
		if event.Event == domainplugin.AuditProcess &&
			event.Reason == "hosts_process.remove:ok" {
			okRemovals++
		}
	}
	audit.mu.Unlock()
	if okRemovals != 3 {
		t.Fatalf("successful artifact removal audits = %d, want 3", okRemovals)
	}
}

func TestRemoteProcessRefusesLocalAndArbitraryExecution(t *testing.T) {
	noPort := newServiceFixture(t, defaultServiceLimits())
	noPort.session.AttachPackage(fstest.MapFS{processTestAsset: {Data: processTestBytes}})
	digest := processTestDigest()
	noPort.grant(domainplugin.PermissionHostsProcess, domainplugin.Scope{
		Kind: domainplugin.ScopeProcess, Host: "host-a", Program: processTestAsset,
		Digest: digest, ArgPolicy: domainplugin.ArgPolicyAny,
	})
	if _, err := noPort.session.HostsProcessUpload(context.Background(),
		"host-a", processTestAsset, digest); err == nil {
		t.Fatal("upload succeeded without a remote process port")
	} else if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeFault {
		t.Fatalf("upload without a port code = %q, want fault", code)
	}
	if _, err := noPort.session.HostsProcessLaunch(context.Background(),
		appplugin.ProcessLaunchSpec{
			Host: "host-a", Asset: processTestAsset, Digest: digest,
		}); err == nil {
		t.Fatal("launch succeeded without a remote process port")
	} else if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeFault {
		t.Fatalf("launch without a port code = %q, want fault", code)
	}

	fixture := newRemoteProcessFixture(t, defaultServiceLimits(), nil)
	fixture.grantProcess("host-a", processTestAsset, digest, domainplugin.ArgPolicyAny)
	for _, asset := range []string{"/bin/sh", "/bin/sh -c id", "bin/../../sh"} {
		_, err := fixture.session.HostsProcessLaunch(context.Background(),
			appplugin.ProcessLaunchSpec{
				Host: "host-a", Asset: asset, Digest: digest,
				Arguments: []string{"-c", "echo $(id)"},
			})
		if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeInvalid {
			t.Fatalf("program %q code = %q, want invalid", asset, code)
		}
	}
	// A shell named by a relative id is still confined to the plugin package:
	// even with a covering grant, an asset the package does not contain is
	// never resolved against the Host filesystem.
	fixture.grantProcess("host-a", "sh", zeroDigest(), domainplugin.ArgPolicyAny)
	_, err := fixture.session.HostsProcessLaunch(context.Background(),
		appplugin.ProcessLaunchSpec{
			Host: "host-a", Asset: "sh", Digest: zeroDigest(),
			Arguments: []string{"-c", "echo $(id)"},
		})
	if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeNotFound {
		t.Fatalf("shell asset code = %q, want not-found", code)
	}
	_, err = fixture.session.HostsProcessLaunch(context.Background(),
		appplugin.ProcessLaunchSpec{Host: "host-a", Artifact: "artifact-unknown"})
	if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeNotFound {
		t.Fatalf("unknown artifact code = %q, want not-found", code)
	}
	if got := len(fixture.port.uploadList()); got != 0 {
		t.Fatalf("refused launches streamed %d uploads", got)
	}
}

// TestRemoteProcessUnloadTerminatesAndReapsOrphans proves a fiber unload
// terminates its live processes, drops its cached uploads, and does not let a
// later session reuse the old artifact token.
func TestRemoteProcessUnloadTerminatesAndReapsOrphans(t *testing.T) {
	fixture := newRemoteProcessFixture(t, defaultServiceLimits(), nil)
	digest := processTestDigest()
	fixture.grantProcess("host-a", processTestAsset, digest, domainplugin.ArgPolicyAny)
	token, _ := fixture.upload(t, "host-a", processTestAsset, digest)["artifact"].(string)
	handle := fixture.launch(t, appplugin.ProcessLaunchSpec{
		Host: "host-a", Artifact: token,
	})

	fixture.host.Close(fixture.fiber)
	stream := fixture.port.stream(0)
	if _, closed := stream.state(); !closed {
		t.Fatal("unload left the remote process running")
	}
	if _, err := fixture.session.HostsProcessStatus(handle); err == nil {
		t.Fatal("unloaded session still serves the process handle")
	}

	restarted := fixture.host.Open(fixture.ref, fixture.fiber, nil)
	if restarted == nil {
		t.Fatal("reopening the unloaded fiber failed")
	}
	restarted.BindHandles(appplugin.NewHandleTable(appplugin.MaxHandles))
	restarted.AttachPackage(fstest.MapFS{processTestAsset: {Data: processTestBytes}})
	_, err := restarted.HostsProcessLaunch(context.Background(),
		appplugin.ProcessLaunchSpec{Host: "host-a", Artifact: token})
	if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeNotFound {
		t.Fatalf("artifact token survived unload with code %q, want not-found", code)
	}

	fixture.audit.mu.Lock()
	defer fixture.audit.mu.Unlock()
	foundRevoked := false
	for _, event := range fixture.audit.events {
		if event.Event == domainplugin.AuditProcess && strings.Contains(event.Reason, "revoked") {
			foundRevoked = true
		}
	}
	if !foundRevoked {
		t.Fatal("unload did not audit the terminated process")
	}
}

// TestRemoteProcessServiceWire exercises the dispatcher envelope for upload,
// launch, read, write, status, cancel, and close.
func TestRemoteProcessServiceWire(t *testing.T) {
	fixture := newRemoteProcessFixture(t, defaultServiceLimits(), nil)
	digest := processTestDigest()
	fixture.grantProcess("host-a", processTestAsset, digest, domainplugin.ArgPolicyAny)

	upload := dispatchService(t, fixture.session, appplugin.ServiceHostsProcess,
		domainpluginabi.HostsProcessMethodUpload, fmt.Sprintf(
			`{"host":"host-a","asset":%q,"digest":%q}`, processTestAsset, digest))
	if upload.Code != appplugin.ServiceCodeOK {
		t.Fatalf("upload envelope = %+v", upload)
	}
	var uploaded map[string]any
	if err := json.Unmarshal(upload.Data, &uploaded); err != nil {
		t.Fatalf("decode upload data: %v", err)
	}
	token, _ := uploaded["artifact"].(string)
	if token == "" {
		t.Fatalf("upload data = %v", uploaded)
	}

	launch := dispatchService(t, fixture.session, appplugin.ServiceHostsProcess,
		domainpluginabi.HostsProcessMethodLaunch, fmt.Sprintf(
			`{"host":"host-a","artifact":%q,"timeout_ms":1000}`, token))
	if launch.Code != appplugin.ServiceCodeOK {
		t.Fatalf("launch envelope = %+v", launch)
	}
	var launched map[string]string
	if err := json.Unmarshal(launch.Data, &launched); err != nil {
		t.Fatalf("decode launch data: %v", err)
	}
	if launched["handle"] == "" {
		t.Fatalf("launch data = %v", launched)
	}
	stream := fixture.port.stream(0)
	stream.emitStdout("wire output")

	read := dispatchService(t, fixture.session, appplugin.ServiceHostsProcess,
		domainpluginabi.HostsProcessMethodRead, fmt.Sprintf(
			`{"handle":%q,"stream":"stdout"}`, launched["handle"]))
	if read.Code != appplugin.ServiceCodeOK {
		t.Fatalf("read envelope = %+v", read)
	}
	var readData struct {
		Data string `json:"data"`
		EOF  bool   `json:"eof"`
	}
	if err := json.Unmarshal(read.Data, &readData); err != nil {
		t.Fatalf("decode read data: %v", err)
	}
	if decoded, err := base64.StdEncoding.DecodeString(readData.Data); err != nil ||
		string(decoded) != "wire output" {
		t.Fatalf("read data = %q, %v", readData.Data, err)
	}

	write := dispatchService(t, fixture.session, appplugin.ServiceHostsProcess,
		domainpluginabi.HostsProcessMethodWrite, fmt.Sprintf(
			`{"handle":%q,"data":%q}`, launched["handle"],
			base64.StdEncoding.EncodeToString([]byte("in"))))
	if write.Code != appplugin.ServiceCodeOK {
		t.Fatalf("write envelope = %+v", write)
	}
	if got := stream.stdinText(); got != "in" {
		t.Fatalf("remote stdin = %q, want in", got)
	}

	cancel := dispatchService(t, fixture.session, appplugin.ServiceHostsProcess,
		domainpluginabi.HostsProcessMethodCancel, fmt.Sprintf(
			`{"handle":%q}`, launched["handle"]))
	if cancel.Code != appplugin.ServiceCodeOK {
		t.Fatalf("cancel envelope = %+v", cancel)
	}
	status := dispatchService(t, fixture.session, appplugin.ServiceHostsProcess,
		domainpluginabi.HostsProcessMethodStatus, fmt.Sprintf(
			`{"handle":%q}`, launched["handle"]))
	if status.Code != appplugin.ServiceCodeOK {
		t.Fatalf("status envelope = %+v", status)
	}
	var statusData appplugin.RemoteProcessStatus
	if err := json.Unmarshal(status.Data, &statusData); err != nil {
		t.Fatalf("decode status data: %v", err)
	}
	if !statusData.Cancelled || statusData.Running {
		t.Fatalf("status data = %+v", statusData)
	}

	closeEnvelope := dispatchService(t, fixture.session, appplugin.ServiceHostsProcess,
		domainpluginabi.HostsProcessMethodClose, fmt.Sprintf(
			`{"handle":%q}`, launched["handle"]))
	if closeEnvelope.Code != appplugin.ServiceCodeOK {
		t.Fatalf("close envelope = %+v", closeEnvelope)
	}
	late := dispatchService(t, fixture.session, appplugin.ServiceHostsProcess,
		domainpluginabi.HostsProcessMethodStatus, fmt.Sprintf(
			`{"handle":%q}`, launched["handle"]))
	if late.Code != appplugin.ServiceCodeInvalid {
		t.Fatalf("status after close = %+v", late)
	}
}

func TestRemoteProcessErrorsAreTypedNotPanics(t *testing.T) {
	fixture := newRemoteProcessFixture(t, defaultServiceLimits(), nil)
	if _, _, err := fixture.session.HostsProcessRead(context.Background(), 999, "stdout", 0); err == nil {
		t.Fatal("read of an unknown process handle succeeded")
	} else {
		var service *appplugin.ServiceError
		if !errors.As(err, &service) || service.Code != appplugin.ServiceCodeInvalid {
			t.Fatalf("unknown handle error = %v", err)
		}
	}
	if _, err := fixture.session.HostsProcessUpload(context.Background(),
		"", processTestAsset, processTestDigest()); err == nil {
		t.Fatal("upload without a Host succeeded")
	}
}

func TestRemoteProcessArtifactsCleanupUsesExactHostAndRetriesOrphans(t *testing.T) {
	fixture := newRemoteProcessFixture(t, defaultServiceLimits(), nil)
	fixture.grantProcess("host-a", processTestAsset, processTestDigest(),
		domainplugin.ArgPolicyAny)
	firstUpload := fixture.upload(t, "host-a", processTestAsset, processTestDigest())
	uploads := fixture.port.uploadList()
	if len(uploads) != 1 {
		t.Fatalf("uploads = %d, want 1", len(uploads))
	}
	remotePath := uploads[0].path

	// Revoking the exact Host grant removes the remote artifact immediately
	// and drops the local cache entry.
	fixture.authority.Revoke(appplugin.SubjectForRef(fixture.ref),
		domainplugin.PermissionHostsProcess)
	removals := fixture.port.removalList()
	if len(removals) != 1 {
		t.Fatalf("removals after revoke = %d, want 1", len(removals))
	}
	if removals[0].host != "host-a" || removals[0].path != remotePath {
		t.Fatalf("removal = %+v, want host-a %s", removals[0], remotePath)
	}
	if _, err := fixture.session.HostsProcessLaunch(context.Background(),
		appplugin.ProcessLaunchSpec{Host: "host-a", Artifact: firstUpload["artifact"].(string)}); err == nil {
		t.Fatal("a cached artifact remained launchable after revoke cleanup")
	}
	fixture.audit.mu.Lock()
	foundCleanup := false
	for _, event := range fixture.audit.events {
		if event.Event == domainplugin.AuditProcess &&
			event.Reason == "hosts_process.remove:ok" {
			foundCleanup = true
		}
	}
	fixture.audit.mu.Unlock()
	if !foundCleanup {
		t.Fatal("remote artifact cleanup was not audited")
	}

	// A dead Host leaves the local cache consistent and queues the artifact
	// as an orphan; the next lifecycle call retries it.
	orphan := newRemoteProcessFixture(t, defaultServiceLimits(), nil)
	orphan.grantProcess("host-a", processTestAsset, processTestDigest(),
		domainplugin.ArgPolicyAny)
	orphan.upload(t, "host-a", processTestAsset, processTestDigest())
	orphanUploads := orphan.port.uploadList()
	if len(orphanUploads) != 1 {
		t.Fatalf("orphan uploads = %d, want 1", len(orphanUploads))
	}
	orphanPath := orphanUploads[0].path
	orphan.port.setRemoveErr(errors.New("host unreachable"))
	orphan.host.Close(orphan.fiber)
	removals = orphan.port.removalList()
	if len(removals) != 1 || removals[0].path != orphanPath {
		t.Fatalf("removals after failed unload = %+v", removals)
	}
	orphan.audit.mu.Lock()
	foundFault := false
	for _, event := range orphan.audit.events {
		if event.Event == domainplugin.AuditProcess &&
			event.Reason == "hosts_process.remove:fault" {
			foundFault = true
		}
	}
	orphan.audit.mu.Unlock()
	if !foundFault {
		t.Fatal("a failed remote removal was not audited")
	}

	orphan.port.setRemoveErr(nil)
	if orphan.host.Open(orphan.ref, orphan.fiber, nil) == nil {
		t.Fatal("reopening the plugin session failed")
	}
	orphan.host.ReleaseRemoteArtifacts(context.Background(), orphan.fiber, "retry")
	removals = orphan.port.removalList()
	if len(removals) != 2 || removals[1].host != "host-a" || removals[1].path != orphanPath {
		t.Fatalf("orphan retry removals = %+v", removals)
	}
	// A successful retry clears the orphan; a further release does nothing.
	orphan.host.ReleaseRemoteArtifacts(context.Background(), orphan.fiber, "retry")
	if got := len(orphan.port.removalList()); got != 2 {
		t.Fatalf("removals after cleared orphan = %d, want 2", got)
	}
}

// TestRemoteProcessPerGrantRevocationKeepsOtherHostsArtifacts proves cleanup
// is scoped to the artifacts whose recorded grants no longer cover them. A
// still-valid grant for another Host keeps that artifact cached and its token
// launchable, and several grants covering one upload keep it until the last
// covering grant is revoked.
func TestRemoteProcessPerGrantRevocationKeepsOtherHostsArtifacts(t *testing.T) {
	fixture := newRemoteProcessFixture(t, defaultServiceLimits(), nil)
	subject := appplugin.SubjectForRef(fixture.ref)
	grantA := fixture.grantProcess("host-a", processTestAsset, processTestDigest(),
		domainplugin.ArgPolicyAny)
	grantB := fixture.grantProcess("host-b", processTestAsset, processTestDigest(),
		domainplugin.ArgPolicyAny)
	uploadA := fixture.upload(t, "host-a", processTestAsset, processTestDigest())
	uploadB := fixture.upload(t, "host-b", processTestAsset, processTestDigest())
	uploads := fixture.port.uploadList()
	if len(uploads) != 2 {
		t.Fatalf("uploads = %d, want 2", len(uploads))
	}
	pathA, pathB := uploads[0].path, uploads[1].path

	fixture.authority.RevokeGrant(subject, grantA.ID)
	removals := fixture.port.removalList()
	if len(removals) != 1 || removals[0].host != "host-a" || removals[0].path != pathA {
		t.Fatalf("removals after revoking host-a grant = %+v, want only host-a %s", removals, pathA)
	}

	// host-b's token still launches because its own grant is still active.
	handle := fixture.launch(t, appplugin.ProcessLaunchSpec{
		Host: "host-b", Artifact: uploadB["artifact"].(string),
	})
	if err := fixture.session.HostsProcessClose(handle); err != nil {
		t.Fatalf("close host-b process: %v", err)
	}
	if _, err := fixture.session.HostsProcessLaunch(context.Background(),
		appplugin.ProcessLaunchSpec{Host: "host-a", Artifact: uploadA["artifact"].(string)}); err == nil {
		t.Fatal("the revoked host-a token remained launchable")
	}

	// Revoking host-b's grant releases its artifact and invalidates its token.
	fixture.authority.RevokeGrant(subject, grantB.ID)
	removals = fixture.port.removalList()
	if len(removals) != 2 {
		t.Fatalf("removals after revoking host-b grant = %+v, want 2", removals)
	}
	if removals[1].host != "host-b" || removals[1].path != pathB {
		t.Fatalf("host-b removal = %+v, want host-b %s", removals[1], pathB)
	}
	if _, err := fixture.session.HostsProcessLaunch(context.Background(),
		appplugin.ProcessLaunchSpec{Host: "host-b", Artifact: uploadB["artifact"].(string)}); err == nil {
		t.Fatal("the revoked host-b token remained launchable")
	}

	// Two grants cover one upload: revoking either one alone keeps the
	// artifact; the last covering grant releases it.
	shared := newRemoteProcessFixture(t, defaultServiceLimits(), nil)
	sharedSubject := appplugin.SubjectForRef(shared.ref)
	// Distinct instances keep the stable ids distinct while both scopes cover
	// the same Host, program, and digest.
	sharedGrant := func(instance string) domainplugin.PermissionGrant {
		return shared.authority.AddGrant(sharedSubject, domainplugin.PermissionGrant{
			Permission: domainplugin.PermissionHostsProcess,
			Scope: domainplugin.Scope{
				Kind: domainplugin.ScopeProcess, Host: "host-a",
				Program: processTestAsset, Digest: processTestDigest(),
				ArgPolicy: domainplugin.ArgPolicyAny,
			},
			Instance:    instance,
			Persistence: domainplugin.GrantPersistenceSession,
			Origin:      domainplugin.GrantOriginConsent,
			GrantedAt:   *shared.now,
		})
	}
	first := sharedGrant("first-runtime")
	second := sharedGrant("second-runtime")
	sharedUpload := shared.upload(t, "host-a", processTestAsset, processTestDigest())
	sharedPath := shared.port.uploadList()[0].path

	shared.authority.RevokeGrant(sharedSubject, first.ID)
	if removals := shared.port.removalList(); len(removals) != 0 {
		t.Fatalf("one of two covering grants released the artifact: %+v", removals)
	}
	handle = shared.launch(t, appplugin.ProcessLaunchSpec{
		Host: "host-a", Artifact: sharedUpload["artifact"].(string),
	})
	if err := shared.session.HostsProcessClose(handle); err != nil {
		t.Fatalf("close shared process: %v", err)
	}

	shared.authority.RevokeGrant(sharedSubject, second.ID)
	removals = shared.port.removalList()
	if len(removals) != 1 || removals[0].host != "host-a" || removals[0].path != sharedPath {
		t.Fatalf("last covering grant removal = %+v, want host-a %s", removals, sharedPath)
	}
	if _, err := shared.session.HostsProcessLaunch(context.Background(),
		appplugin.ProcessLaunchSpec{Host: "host-a", Artifact: sharedUpload["artifact"].(string)}); err == nil {
		t.Fatal("artifact remained launchable after its last covering grant was revoked")
	}
}

// TestRemoteProcessRevocationQuotaResetCannotBeStolen reproduces the late
// release race: a revocation sweep resets the counters, a re-granted process
// takes the only slot, and the old process's terminate then runs. The old
// release must not free the new process's slot. The loop runs 120 iterations so
// the interleaving is exercised repeatedly under -race.
func TestRemoteProcessRevocationQuotaResetCannotBeStolen(t *testing.T) {
	limits := defaultServiceLimits()
	limits.ProcessConcurrency = 1
	limits.ProcessHostConcurrency = 1
	port := newGatedClosePort()
	base := newServiceFixture(t, limits, func(deps *appplugin.ServiceDeps) {
		deps.RemoteProcess = port
	})
	base.session.AttachPackage(fstest.MapFS{processTestAsset: {Data: processTestBytes}})
	subject := appplugin.SubjectForRef(base.ref)
	grant := func() domainplugin.PermissionGrant {
		return base.authority.AddGrant(subject, domainplugin.PermissionGrant{
			Permission: domainplugin.PermissionHostsProcess,
			Scope: domainplugin.Scope{
				Kind: domainplugin.ScopeProcess, Host: "host-a",
				Program: processTestAsset, Digest: processTestDigest(),
				ArgPolicy: domainplugin.ArgPolicyAny,
			},
			Persistence: domainplugin.GrantPersistenceSession,
			Origin:      domainplugin.GrantOriginConsent,
			GrantedAt:   *base.now,
		})
	}
	ctx := context.Background()
	spec := appplugin.ProcessLaunchSpec{
		Host: "host-a", Asset: processTestAsset, Digest: processTestDigest(),
	}

	const iterations = 120
	for iteration := 0; iteration < iterations; iteration++ {
		grant()
		port.arm()
		if _, err := base.session.HostsProcessLaunch(ctx, spec); err != nil {
			t.Fatalf("iteration %d: first launch: %v", iteration, err)
		}
		entered, release := port.gate()
		revokeDone := make(chan struct{})
		go func() {
			base.authority.Revoke(subject, domainplugin.PermissionHostsProcess)
			close(revokeDone)
		}()
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			close(release)
			t.Fatalf("iteration %d: the revocation sweep never terminated the old process", iteration)
		}

		// The sweep has reset the counters and is blocked reaping the old
		// process. Re-grant and take the only slot.
		grant()
		second, err := base.session.HostsProcessLaunch(ctx, spec)
		if err != nil {
			close(release)
			t.Fatalf("iteration %d: re-granted launch: %v", iteration, err)
		}
		close(release)
		<-revokeDone
		// A permission-wide revocation drops the session's package filesystem;
		// reattach it so this launch reaches the quota reservation.
		base.session.AttachPackage(fstest.MapFS{processTestAsset: {Data: processTestBytes}})

		// The old terminate has now run. With an unguarded release it would
		// have freed the live process's slot and this launch would succeed.
		if _, err := base.session.HostsProcessLaunch(ctx, spec); err == nil {
			t.Fatalf("iteration %d: a late old release freed the live process's quota slot", iteration)
		} else if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeLimit {
			t.Fatalf("iteration %d: third launch code = %q (%v), want limit", iteration, code, err)
		}
		if live := port.liveStreams(); live != 1 {
			t.Fatalf("iteration %d: live remote streams = %d, want 1", iteration, live)
		}
		if err := base.session.HostsProcessClose(second); err != nil {
			t.Fatalf("iteration %d: close second process: %v", iteration, err)
		}
	}
}

// TestRemoteProcessArtifactReleaseUsesCurrentCoveringGrants proves release
// evaluates today's grants rather than the grant ids recorded at upload time.
// A grant added after a cache hit keeps the artifact and token alive; only
// revoking the last exact Host/program/digest grant releases it.
func TestRemoteProcessArtifactReleaseUsesCurrentCoveringGrants(t *testing.T) {
	digest := processTestDigest()
	tokenOf := func(t *testing.T, uploaded map[string]any) string {
		t.Helper()
		token, _ := uploaded["artifact"].(string)
		if token == "" {
			t.Fatalf("upload response has no artifact token: %v", uploaded)
		}
		return token
	}
	launchToken := func(t *testing.T, fixture *remoteProcessFixture, token string,
		arguments ...string) appplugin.Handle {
		t.Helper()
		return fixture.launch(t, appplugin.ProcessLaunchSpec{
			Host: "host-a", Artifact: token, Arguments: arguments,
		})
	}
	launchFails := func(t *testing.T, fixture *remoteProcessFixture, token string,
		arguments ...string) {
		t.Helper()
		if _, err := fixture.session.HostsProcessLaunch(context.Background(),
			appplugin.ProcessLaunchSpec{
				Host: "host-a", Artifact: token, Arguments: arguments,
			}); err == nil {
			t.Fatalf("token %q remained launchable", token)
		}
	}

	// The upload grant narrows launch arguments. A second covering grant is
	// added after the upload, the repeated upload is a cache hit, and that hit
	// historically did not record the new grant. Test both add orders and both
	// revoke orders: the artifact must survive until the last covering grant is
	// gone, and a token must remain launchable under the surviving grant.
	for _, addOrder := range []string{"upload-grant-added-first", "covering-grant-added-first"} {
		for _, revokeOrder := range []string{"revoke-upload-grant-first", "revoke-covering-grant-first"} {
			t.Run(addOrder+"-"+revokeOrder, func(t *testing.T) {
				fixture := newRemoteProcessFixture(t, defaultServiceLimits(), nil)
				byArguments := func() domainplugin.PermissionGrant {
					return fixture.grantProcess("host-a", processTestAsset, digest,
						domainplugin.ArgPolicyExact, "--one")
				}
				byNoArguments := func() domainplugin.PermissionGrant {
					return fixture.grantProcess("host-a", processTestAsset, digest,
						domainplugin.ArgPolicyAny)
				}
				var uploadGrant, coveringGrant domainplugin.PermissionGrant
				var token string
				if addOrder == "upload-grant-added-first" {
					uploadGrant = byArguments()
					token = tokenOf(t, fixture.upload(t, "host-a", processTestAsset, digest))
					coveringGrant = byNoArguments()
				} else {
					coveringGrant = byNoArguments()
					token = tokenOf(t, fixture.upload(t, "host-a", processTestAsset, digest))
					uploadGrant = byArguments()
				}
				// Cache hit under the newly added grant: same token, no second
				// remote upload.
				if again := tokenOf(t, fixture.upload(t, "host-a", processTestAsset, digest)); again != token {
					t.Fatalf("cache hit token = %q, want %q", again, token)
				}
				if uploads := len(fixture.port.uploadList()); uploads != 1 {
					t.Fatalf("uploads before revocation = %d, want 1", uploads)
				}

				first, second := uploadGrant, coveringGrant
				launchArguments := []string{"--one"}
				if revokeOrder == "revoke-covering-grant-first" {
					first, second = coveringGrant, uploadGrant
					launchArguments = []string{"--one"}
				} else {
					// The no-argument covering grant survives the first revoke.
					launchArguments = nil
				}
				fixture.authority.RevokeGrant(appplugin.SubjectForRef(fixture.ref), first.ID)
				if removals := fixture.port.removalList(); len(removals) != 0 {
					t.Fatalf("revoking one of two covering grants removed %+v", removals)
				}
				handle := launchToken(t, fixture, token, launchArguments...)
				if err := fixture.session.HostsProcessClose(handle); err != nil {
					t.Fatalf("close process after first revocation: %v", err)
				}

				fixture.authority.RevokeGrant(appplugin.SubjectForRef(fixture.ref), second.ID)
				removals := fixture.port.removalList()
				if len(removals) != 1 || removals[0].host != "host-a" {
					t.Fatalf("last covering grant removals = %+v, want one host-a removal", removals)
				}
				launchFails(t, fixture, token, launchArguments...)
			})
		}
	}

	t.Run("three covering grants", func(t *testing.T) {
		fixture := newRemoteProcessFixture(t, defaultServiceLimits(), nil)
		subject := appplugin.SubjectForRef(fixture.ref)
		first := fixture.grantProcess("host-a", processTestAsset, digest,
			domainplugin.ArgPolicyExact, "--one")
		token := tokenOf(t, fixture.upload(t, "host-a", processTestAsset, digest))
		second := fixture.grantProcess("host-a", processTestAsset, digest,
			domainplugin.ArgPolicyAny)
		third := fixture.grantProcess("host-a", processTestAsset, digest,
			domainplugin.ArgPolicyExact, "--other")
		if again := tokenOf(t, fixture.upload(t, "host-a", processTestAsset, digest)); again != token {
			t.Fatalf("cache hit after two extra grants = %q, want %q", again, token)
		}

		fixture.authority.RevokeGrant(subject, first.ID)
		if removals := fixture.port.removalList(); len(removals) != 0 {
			t.Fatalf("one of three grants removed the artifact: %+v", removals)
		}
		handle := launchToken(t, fixture, token)
		if err := fixture.session.HostsProcessClose(handle); err != nil {
			t.Fatalf("close after first of three revocations: %v", err)
		}

		fixture.authority.RevokeGrant(subject, second.ID)
		if removals := fixture.port.removalList(); len(removals) != 0 {
			t.Fatalf("two of three grants removed the artifact: %+v", removals)
		}
		handle = launchToken(t, fixture, token, "--other")
		if err := fixture.session.HostsProcessClose(handle); err != nil {
			t.Fatalf("close after second of three revocations: %v", err)
		}

		fixture.authority.RevokeGrant(subject, third.ID)
		if removals := fixture.port.removalList(); len(removals) != 1 {
			t.Fatalf("last of three grants removals = %+v, want 1", removals)
		}
		launchFails(t, fixture, token, "--other")
	})

	t.Run("shared digest across hosts", func(t *testing.T) {
		fixture := newRemoteProcessFixture(t, defaultServiceLimits(), nil)
		subject := appplugin.SubjectForRef(fixture.ref)
		hostA := fixture.grantProcess("host-a", processTestAsset, digest,
			domainplugin.ArgPolicyAny)
		hostB := fixture.grantProcess("host-b", processTestAsset, digest,
			domainplugin.ArgPolicyAny)
		tokenA := tokenOf(t, fixture.upload(t, "host-a", processTestAsset, digest))
		tokenB := tokenOf(t, fixture.upload(t, "host-b", processTestAsset, digest))
		if tokenA == tokenB {
			t.Fatal("different Host uploads shared one token")
		}

		fixture.authority.RevokeGrant(subject, hostA.ID)
		removals := fixture.port.removalList()
		if len(removals) != 1 || removals[0].host != "host-a" {
			t.Fatalf("host-a revocation removals = %+v, want only host-a", removals)
		}
		handle, err := fixture.session.HostsProcessLaunch(context.Background(),
			appplugin.ProcessLaunchSpec{Host: "host-b", Artifact: tokenB})
		if err != nil {
			t.Fatalf("host-b token was unusable while its grant lived: %v", err)
		}
		if err := fixture.session.HostsProcessClose(handle); err != nil {
			t.Fatalf("close host-b process: %v", err)
		}

		fixture.authority.RevokeGrant(subject, hostB.ID)
		removals = fixture.port.removalList()
		if len(removals) != 2 || removals[1].host != "host-b" {
			t.Fatalf("host-b revocation removals = %+v, want host-b second", removals)
		}
		if _, err := fixture.session.HostsProcessLaunch(context.Background(),
			appplugin.ProcessLaunchSpec{Host: "host-b", Artifact: tokenB}); err == nil {
			t.Fatal("host-b token remained launchable after its last grant")
		}
	})

	t.Run("regrant after release", func(t *testing.T) {
		fixture := newRemoteProcessFixture(t, defaultServiceLimits(), nil)
		subject := appplugin.SubjectForRef(fixture.ref)
		first := fixture.grantProcess("host-a", processTestAsset, digest,
			domainplugin.ArgPolicyAny)
		oldToken := tokenOf(t, fixture.upload(t, "host-a", processTestAsset, digest))
		fixture.authority.RevokeGrant(subject, first.ID)
		if removals := fixture.port.removalList(); len(removals) != 1 {
			t.Fatalf("release removals = %+v, want 1", removals)
		}
		launchFails(t, fixture, oldToken)

		regranted := fixture.grantProcess("host-a", processTestAsset, digest,
			domainplugin.ArgPolicyAny)
		newToken := tokenOf(t, fixture.upload(t, "host-a", processTestAsset, digest))
		if newToken == oldToken {
			t.Fatal("a released token was resurrected by the re-granted upload")
		}
		if uploads := len(fixture.port.uploadList()); uploads != 2 {
			t.Fatalf("uploads after re-grant = %d, want a fresh upload", uploads)
		}
		launchFails(t, fixture, oldToken)
		handle := launchToken(t, fixture, newToken)
		if err := fixture.session.HostsProcessClose(handle); err != nil {
			t.Fatalf("close re-granted process: %v", err)
		}
		fixture.authority.RevokeGrant(subject, regranted.ID)
		if removals := fixture.port.removalList(); len(removals) != 2 {
			t.Fatalf("final removals = %+v, want the re-granted artifact released", removals)
		}
		launchFails(t, fixture, newToken)
	})

	t.Run("launch-arg grant after release stays fresh", func(t *testing.T) {
		fixture := newRemoteProcessFixture(t, defaultServiceLimits(), nil)
		subject := appplugin.SubjectForRef(fixture.ref)
		first := fixture.grantProcess("host-a", processTestAsset, digest,
			domainplugin.ArgPolicyExact, "--one")
		oldToken := tokenOf(t, fixture.upload(t, "host-a", processTestAsset, digest))
		fixture.authority.RevokeGrant(subject, first.ID)
		if removals := fixture.port.removalList(); len(removals) != 1 {
			t.Fatalf("release removals = %+v, want 1", removals)
		}
		launchFails(t, fixture, oldToken, "--one")

		regranted := fixture.grantProcess("host-a", processTestAsset, digest,
			domainplugin.ArgPolicyExact, "--one")
		newToken := tokenOf(t, fixture.upload(t, "host-a", processTestAsset, digest))
		if newToken == oldToken {
			t.Fatal("a cache hit resurrected the released token")
		}
		if uploads := len(fixture.port.uploadList()); uploads != 2 {
			t.Fatalf("uploads after launch-arg grant = %d, want a fresh upload", uploads)
		}
		launchFails(t, fixture, oldToken, "--one")
		handle := launchToken(t, fixture, newToken, "--one")
		if err := fixture.session.HostsProcessClose(handle); err != nil {
			t.Fatalf("close launch-arg process: %v", err)
		}
		fixture.authority.RevokeGrant(subject, regranted.ID)
		if removals := fixture.port.removalList(); len(removals) != 2 {
			t.Fatalf("final removals = %+v, want the launch-arg artifact released", removals)
		}
		launchFails(t, fixture, newToken, "--one")
	})
}
