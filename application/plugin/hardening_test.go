package plugin_test

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	appplugin "github.com/mslxl/natcatty/application/plugin"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

// faultLocalFiles wraps the production transport and injects the deterministic
// failures and ordering observations the file-service fault seam requires.
type faultLocalFiles struct {
	inner appplugin.LocalFileSystem

	mu         sync.Mutex
	events     []string
	shortRead  int
	shortWrite int
	syncErr    error
	renameErr  error
	removeErr  error
	last       *faultLocalFile
}

func newFaultLocalFiles() *faultLocalFiles {
	return &faultLocalFiles{inner: appplugin.OSLocalFileSystem()}
}

func (f *faultLocalFiles) record(event string) {
	f.mu.Lock()
	f.events = append(f.events, event)
	f.mu.Unlock()
}

func (f *faultLocalFiles) Events() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.events...)
}

func (f *faultLocalFiles) OpenFile(path string, flags int, perm os.FileMode) (appplugin.LocalFile, error) {
	file, err := f.inner.OpenFile(path, flags, perm)
	if err != nil {
		return nil, err
	}
	injected := &faultLocalFile{
		file: file, fs: f,
		shortRead: f.shortRead, shortWrite: f.shortWrite,
	}
	f.mu.Lock()
	f.last = injected
	f.mu.Unlock()
	return injected, nil
}

// LastFile returns the most recently opened fault file.
func (f *faultLocalFiles) LastFile() *faultLocalFile {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.last
}

func (f *faultLocalFiles) Stat(path string) (os.FileInfo, error) { return f.inner.Stat(path) }

func (f *faultLocalFiles) ReadDir(path string) ([]os.DirEntry, error) {
	return f.inner.ReadDir(path)
}

func (f *faultLocalFiles) Rename(oldPath, newPath string) error {
	f.record("rename")
	if f.renameErr != nil {
		return f.renameErr
	}
	return f.inner.Rename(oldPath, newPath)
}

func (f *faultLocalFiles) Remove(path string) error {
	f.record("remove")
	if f.removeErr != nil {
		return f.removeErr
	}
	return f.inner.Remove(path)
}

// ResetEvents clears the recorded mutation order.
func (f *faultLocalFiles) ResetEvents() {
	f.mu.Lock()
	f.events = nil
	f.mu.Unlock()
}

func (f *faultLocalFiles) SyncDir(path string) error {
	f.record("sync_dir:" + filepath.Base(path))
	if f.syncErr != nil {
		return f.syncErr
	}
	return f.inner.SyncDir(path)
}

// faultLocalFile injects short reads and writes, EIO, and fsync failure while
// recording the mutation order.
type faultLocalFile struct {
	file appplugin.LocalFile
	fs   *faultLocalFiles

	shortRead  int
	shortWrite int
	readErr    error
	writeErr   error
	syncErr    error
}

func (f *faultLocalFile) ReadAt(buffer []byte, offset int64) (int, error) {
	if f.readErr != nil {
		return 0, f.readErr
	}
	if f.shortRead > 0 && f.shortRead < len(buffer) {
		buffer = buffer[:f.shortRead]
	}
	f.fs.record("read")
	return f.file.ReadAt(buffer, offset)
}

func (f *faultLocalFile) WriteAt(buffer []byte, offset int64) (int, error) {
	if f.writeErr != nil {
		return 0, f.writeErr
	}
	if f.shortWrite > 0 && f.shortWrite < len(buffer) {
		buffer = buffer[:f.shortWrite]
	}
	f.fs.record("write")
	return f.file.WriteAt(buffer, offset)
}

func (f *faultLocalFile) Truncate(size int64) error { return f.file.Truncate(size) }

func (f *faultLocalFile) Sync() error {
	f.fs.record("file_sync")
	if f.syncErr != nil {
		return f.syncErr
	}
	return f.file.Sync()
}

func (f *faultLocalFile) Close() error { return f.file.Close() }

func fileWriteFixture(t *testing.T) (*workspaceFixture, *faultLocalFiles, string) {
	t.Helper()
	root := t.TempDir()
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("EvalSymlinks(root): %v", err)
	}
	files := newFaultLocalFiles()
	fixture := newWorkspaceFixture(t, defaultServiceLimits(),
		workspaceOptions{localFiles: files})
	fixture.grant(domainplugin.PermissionFilesRead, fileScope(root))
	fixture.grant(domainplugin.PermissionFilesWrite, fileScope(root))
	return fixture, files, canonicalRoot
}

func TestFileShortReadWriteSemantics(t *testing.T) {
	fixture, files, _ := fileWriteFixture(t)
	files.shortWrite = 3
	files.shortRead = 5
	handle, err := fixture.session.FileOpen("data.bin", appplugin.FileModeReadWrite)
	if err != nil {
		t.Fatalf("FileOpen: %v", err)
	}
	payload := []byte("abcdefgh")
	offset := 0
	var chunks []int
	for offset < len(payload) {
		written, err := fixture.session.FileWrite(handle, int64(offset), payload[offset:])
		if err != nil {
			t.Fatalf("short FileWrite at %d: %v", offset, err)
		}
		if written == 0 {
			t.Fatalf("FileWrite at %d made no progress", offset)
		}
		offset += written
		chunks = append(chunks, written)
	}
	if offset != len(payload) || len(chunks) != 3 ||
		chunks[0] != 3 || chunks[1] != 3 || chunks[2] != 2 {
		t.Fatalf("short write chunks = %v, want [3 3 2]", chunks)
	}
	data, eof, err := fixture.session.FileRead(handle, 0, 8)
	if err != nil || string(data) != "abcde" || eof {
		t.Fatalf("short FileRead = %q, eof %v, %v; want a 5-byte partial read", data, eof, err)
	}
	data, _, err = fixture.session.FileRead(handle, 5, 3)
	if err != nil || string(data) != "fgh" {
		t.Fatalf("remaining FileRead = %q, %v", data, err)
	}
}

func TestFileIOErrorsPropagateAsTypedFaults(t *testing.T) {
	fixture, files, _ := fileWriteFixture(t)
	handle, err := fixture.session.FileOpen("data.bin", appplugin.FileModeReadWrite)
	if err != nil {
		t.Fatalf("FileOpen: %v", err)
	}
	file := files.LastFile()
	file.writeErr = syscall.EIO
	if _, err := fixture.session.FileWrite(handle, 0, []byte("x")); err == nil {
		t.Fatal("an EIO write was reported as success")
	} else {
		if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeFault {
			t.Fatalf("EIO write code = %q, want fault", code)
		}
		if !errors.Is(err, syscall.EIO) {
			t.Fatalf("EIO write error = %v, want the transport cause", err)
		}
	}
	file.writeErr = nil
	file.readErr = syscall.EIO
	if _, _, err := fixture.session.FileRead(handle, 0, 1); err == nil {
		t.Fatal("an EIO read was reported as success")
	} else if !errors.Is(err, syscall.EIO) {
		t.Fatalf("EIO read error = %v, want the transport cause", err)
	}
}

func TestFileFsyncAndDirectorySyncFailuresAreTyped(t *testing.T) {
	fixture, files, root := fileWriteFixture(t)
	handle, err := fixture.session.FileOpen("data.bin", appplugin.FileModeReadWrite)
	if err != nil {
		t.Fatalf("FileOpen: %v", err)
	}
	file := files.LastFile()
	file.syncErr = syscall.EIO
	if err := fixture.session.FileSync(handle); err == nil {
		t.Fatal("an fsync failure was reported as success")
	} else if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeFault {
		t.Fatalf("file sync code = %q, want fault", code)
	}
	file.syncErr = nil
	files.syncErr = syscall.EIO
	if err := fixture.session.FileSyncDir(root); err == nil {
		t.Fatal("a directory sync failure was reported as success")
	} else if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeFault {
		t.Fatalf("directory sync code = %q, want fault", code)
	}
}

func TestDurableRenameOrdersWriteSyncRenameAndDirectorySync(t *testing.T) {
	fixture, files, root := fileWriteFixture(t)
	handle, err := fixture.session.FileOpen("data.bin", appplugin.FileModeReadWrite)
	if err != nil {
		t.Fatalf("FileOpen: %v", err)
	}
	if _, err := fixture.session.FileWrite(handle, 0, []byte("payload")); err != nil {
		t.Fatalf("FileWrite: %v", err)
	}
	if err := fixture.session.FileSync(handle); err != nil {
		t.Fatalf("FileSync: %v", err)
	}
	if err := fixture.session.FileClose(handle); err != nil {
		t.Fatalf("FileClose: %v", err)
	}
	files.ResetEvents()

	if err := fixture.session.FileRenameDurable("data.bin", "renamed.bin"); err != nil {
		t.Fatalf("FileRenameDurable: %v", err)
	}
	if err := fixture.session.FileUnlinkDurable("renamed.bin"); err != nil {
		t.Fatalf("FileUnlinkDurable: %v", err)
	}
	want := []string{"rename", "sync_dir:" + filepath.Base(root),
		"remove", "sync_dir:" + filepath.Base(root)}
	got := files.Events()
	if len(got) != len(want) {
		t.Fatalf("durable events = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("durable events = %v, want %v", got, want)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "renamed.bin")); !os.IsNotExist(err) {
		t.Fatalf("the unlinked file still exists: %v", err)
	}
}

// TestDurableMutationsStopAtAFailedRenameOrUnlink covers the crash window the
// service can guarantee: when the namespace mutation itself fails, no parent
// flush is attempted, the source remains, and the caller sees a typed fault
// instead of a durability claim.
func TestDurableMutationsStopAtAFailedRenameOrUnlink(t *testing.T) {
	fixture, files, root := fileWriteFixture(t)
	from := filepath.Join(root, "source.bin")
	to := filepath.Join(root, "target.bin")
	if err := os.WriteFile(from, []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}

	files.renameErr = syscall.EIO
	if err := fixture.session.FileRenameDurable(from, to); err == nil {
		t.Fatal("a rename failure was reported as durable")
	} else if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeFault {
		t.Fatalf("rename failure code = %q, want fault", code)
	}
	if got := files.Events(); len(got) != 1 || got[0] != "rename" {
		t.Fatalf("events after a failed rename = %v, want only rename", got)
	}
	if _, err := os.Stat(from); err != nil {
		t.Fatalf("the source disappeared after a failed rename: %v", err)
	}
	if _, err := os.Stat(to); !os.IsNotExist(err) {
		t.Fatalf("the destination exists after a failed rename: %v", err)
	}

	files.renameErr = nil
	if err := os.WriteFile(to, []byte("target"), 0o600); err != nil {
		t.Fatal(err)
	}
	files.ResetEvents()
	files.removeErr = syscall.EIO
	if err := fixture.session.FileUnlinkDurable(to); err == nil {
		t.Fatal("an unlink failure was reported as durable")
	} else if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeFault {
		t.Fatalf("unlink failure code = %q, want fault", code)
	}
	if got := files.Events(); len(got) != 1 || got[0] != "remove" {
		t.Fatalf("events after a failed unlink = %v, want only remove", got)
	}
	if _, err := os.Stat(to); err != nil {
		t.Fatalf("the file disappeared after a failed unlink: %v", err)
	}
}

func TestDurableRenameSyncsBothParentsAndReportsSyncFailure(t *testing.T) {
	fixture, files, firstRoot := fileWriteFixture(t)
	second := t.TempDir()
	secondRoot, err := filepath.EvalSymlinks(second)
	if err != nil {
		t.Fatalf("EvalSymlinks(second): %v", err)
	}
	fixture.grant(domainplugin.PermissionFilesWrite, fileScope(second))
	from := filepath.Join(firstRoot, "other.bin")
	if err := os.WriteFile(from, []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	to := filepath.Join(secondRoot, "moved.bin")
	if err := fixture.session.FileRenameDurable(from, to); err != nil {
		t.Fatalf("cross-directory FileRenameDurable: %v", err)
	}
	syncs := 0
	for _, event := range files.Events() {
		if strings.HasPrefix(event, "sync_dir:") {
			syncs++
		}
	}
	if syncs != 2 {
		t.Fatalf("directory syncs = %d, want both parents: %v", syncs, files.Events())
	}

	files.syncErr = syscall.EIO
	if err := os.WriteFile(from, []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fixture.session.FileRenameDurable(from, to); err == nil {
		t.Fatal("a rename with a failing directory sync was reported as durable")
	} else if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeFault {
		t.Fatalf("durable rename sync code = %q, want fault", code)
	}
	if _, err := os.Stat(to); err != nil {
		t.Fatalf("the rename did not happen before the sync failure: %v", err)
	}
}

func TestFileWriteRequiresADirectoryGrant(t *testing.T) {
	root := t.TempDir()
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("EvalSymlinks(root): %v", err)
	}
	filePath := filepath.Join(canonicalRoot, "data.bin")
	if err := os.WriteFile(filePath, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	fixture := newWorkspaceFixture(t, defaultServiceLimits(), workspaceOptions{})
	fixture.grant(domainplugin.PermissionFilesRead, domainplugin.Scope{
		Kind: domainplugin.ScopeFiles, Path: filePath, Access: domainplugin.FileAccessRead, Exact: true,
	})
	fixture.grant(domainplugin.PermissionFilesWrite, domainplugin.Scope{
		Kind: domainplugin.ScopeFiles, Path: filePath, Access: domainplugin.FileAccessWrite, Exact: true,
	})

	if _, err := fixture.session.FileOpen(filePath, appplugin.FileModeRead); err != nil {
		t.Fatalf("a read-only open may use the file grant: %v", err)
	}
	handle, err := fixture.session.FileOpen(filePath, appplugin.FileModeReadWrite)
	if err == nil {
		_ = fixture.session.FileClose(handle)
		t.Fatal("a read-write open succeeded with only a file grant")
	}
	if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeDenied {
		t.Fatalf("file-only write open code = %q, want denied", code)
	}
	if !strings.Contains(err.Error(), "directory grant") {
		t.Fatalf("file-only write open error = %v, want the directory-grant reason", err)
	}
	if !auditHasReason(fixture.audit, "files.open:denied") {
		t.Fatal("the file-only write denial was not audited")
	}

	// Omitting the Exact flag on a grant that names the file must not turn it
	// into directory consent: the resolved grant is still a file grant.
	fixture.grant(domainplugin.PermissionFilesWrite, domainplugin.Scope{
		Kind: domainplugin.ScopeFiles, Path: filePath, Access: domainplugin.FileAccessWrite,
	})
	handle, err = fixture.session.FileOpen(filePath, appplugin.FileModeReadWrite)
	if err == nil {
		_ = fixture.session.FileClose(handle)
		t.Fatal("a non-exact file grant authorized a read-write open")
	}
	if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeDenied {
		t.Fatalf("non-exact file grant code = %q, want denied", code)
	}
	if !strings.Contains(err.Error(), "directory grant") {
		t.Fatalf("non-exact file grant error = %v, want the directory-grant reason", err)
	}

	// The directory grant covers the file and its siblings.
	fixture.grant(domainplugin.PermissionFilesWrite, fileScope(root))
	handle, err = fixture.session.FileOpen(filePath, appplugin.FileModeReadWrite)
	if err != nil {
		t.Fatalf("a directory grant did not cover the read-write open: %v", err)
	}
	sibling := filepath.Join(canonicalRoot, "data.bin.aux")
	if _, err := fixture.session.FileOpen(sibling, appplugin.FileModeWrite); err != nil {
		t.Fatalf("the directory grant did not cover a sibling: %v", err)
	}
	outside := filepath.Join(t.TempDir(), "elsewhere.aux")
	if _, err := fixture.session.FileOpen(outside, appplugin.FileModeWrite); err == nil {
		t.Fatal("a sibling outside the directory grant was opened")
	} else if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeDenied {
		t.Fatalf("outside sibling code = %q, want denied", code)
	}
}

func TestFileExclusiveCreateAndTruncate(t *testing.T) {
	fixture, _, _ := fileWriteFixture(t)
	handle, err := fixture.session.FileOpenExclusive("new.bin", appplugin.FileModeReadWrite)
	if err != nil {
		t.Fatalf("FileOpenExclusive: %v", err)
	}
	if _, err := fixture.session.FileWrite(handle, 0, []byte("hello")); err != nil {
		t.Fatalf("FileWrite: %v", err)
	}
	if err := fixture.session.FileTruncate(handle, 2); err != nil {
		t.Fatalf("FileTruncate: %v", err)
	}
	if _, _, err := fixture.session.FileRead(handle, 0, 8); err != nil {
		t.Fatalf("FileRead after truncate: %v", err)
	}
	if _, err := fixture.session.FileOpenExclusive("new.bin", appplugin.FileModeReadWrite); err == nil {
		t.Fatal("exclusive create replaced an existing file")
	} else if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeConflict {
		t.Fatalf("exclusive existing code = %q, want conflict", code)
	}
	if _, err := fixture.session.FileOpenExclusive("new.bin", appplugin.FileModeRead); err == nil {
		t.Fatal("exclusive create without write access succeeded")
	} else if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeInvalid {
		t.Fatalf("exclusive read code = %q, want invalid", code)
	}
}

func TestFileByteRangeLockConflictAndUpgrade(t *testing.T) {
	fixture, _, _ := fileWriteFixture(t)
	first, err := fixture.session.FileOpen("data.bin", appplugin.FileModeReadWrite)
	if err != nil {
		t.Fatalf("FileOpen first: %v", err)
	}
	second, err := fixture.session.FileOpen("data.bin", appplugin.FileModeReadWrite)
	if err != nil {
		t.Fatalf("FileOpen second: %v", err)
	}
	if err := fixture.session.FileLockRange(first, false, 0, 10); err != nil {
		t.Fatalf("shared range lock: %v", err)
	}
	if err := fixture.session.FileLockRange(second, true, 0, 10); err == nil {
		t.Fatal("an overlapping exclusive lock succeeded beside a shared lock")
	} else if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeConflict {
		t.Fatalf("exclusive conflict code = %q, want conflict", code)
	}
	if err := fixture.session.FileLockRange(second, false, 0, 10); err != nil {
		t.Fatalf("second shared range lock: %v", err)
	}
	if err := fixture.session.FileLockRange(first, true, 0, 10); err == nil {
		t.Fatal("a shared-to-exclusive upgrade succeeded beside another shared holder")
	} else if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeConflict {
		t.Fatalf("upgrade conflict code = %q, want conflict", code)
	}
	if err := fixture.session.FileLockRange(second, true, 10, 5); err != nil {
		t.Fatalf("a disjoint exclusive range was refused: %v", err)
	}
	if err := fixture.session.FileUnlockRange(second, 0, 10); err != nil {
		t.Fatalf("FileUnlockRange: %v", err)
	}
	if err := fixture.session.FileLockRange(first, true, 0, 10); err != nil {
		t.Fatalf("upgrade after the conflicting range was released: %v", err)
	}
	if err := fixture.session.FileLockRange(first, true, 0, 10); err != nil {
		t.Fatalf("idempotent re-lock: %v", err)
	}
	if err := fixture.session.FileUnlockRange(first, -1, 1); err == nil {
		t.Fatal("a negative unlock range was accepted")
	} else if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeInvalid {
		t.Fatalf("negative range code = %q, want invalid", code)
	}
	// Closing the last holder releases the range for another handle.
	if err := fixture.session.FileClose(first); err != nil {
		t.Fatalf("FileClose first: %v", err)
	}
	if err := fixture.session.FileLockRange(second, true, 0, 10); err != nil {
		t.Fatalf("an exclusive lock after the holder closed: %v", err)
	}
}

func TestFileStatReportsTheChangeIndicator(t *testing.T) {
	fixture, _, root := fileWriteFixture(t)
	if err := os.WriteFile(filepath.Join(root, "data.bin"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	entry, err := fixture.session.FileStat("data.bin")
	if err != nil {
		t.Fatalf("FileStat: %v", err)
	}
	if entry.Size != 1 || entry.Modified.IsZero() || entry.Change.IsZero() {
		t.Fatalf("stat entry = %+v, want size, mtime, and change", entry)
	}
	entries, err := fixture.session.FileList(".")
	if err != nil {
		t.Fatalf("FileList: %v", err)
	}
	if len(entries) != 1 || entries[0].Change.IsZero() {
		t.Fatalf("list entries = %+v, want a change indicator", entries)
	}
}

func TestPluginPackageSourceHasNoEmbeddedEngineTerms(t *testing.T) {
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("Glob: %v", err)
	}
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", path, err)
		}
		lower := strings.ToLower(string(data))
		for _, term := range []string{"sqlite", "shared memory", "shared-memory"} {
			if strings.Contains(lower, term) {
				t.Fatalf("%s names the embedded-engine term %q", path, term)
			}
		}
	}
}

func TestNetworkTLSUpgradeAppliesEachGrantedPolicy(t *testing.T) {
	for _, policy := range []string{
		domainplugin.TLSPolicyVerify,
		domainplugin.TLSPolicySystem,
		domainplugin.TLSPolicyNone,
	} {
		t.Run(policy, func(t *testing.T) {
			fixture := newExternalFixture(t, nil)
			fixture.network.Addresses["db.internal"] = []netip.Addr{netip.MustParseAddr("10.0.0.7")}
			fixture.network.DialFunc = func(appplugin.NetworkDialTarget) (appplugin.ExternalSocket, error) {
				return newTestSocket(""), nil
			}
			fixture.grantNetwork("db.internal", 5432, domainplugin.NetworkProtocolStartTLS, policy)
			result, err := fixture.session.NetworkDial(context.Background(), appplugin.NetworkDialSpec{
				Host: "db.internal", Port: 5432,
				Protocol: domainplugin.NetworkProtocolStartTLS, TLS: policy,
			})
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			upgraded, err := fixture.session.NetworkTLSUpgrade(context.Background(),
				appplugin.NetworkTLSUpgradeSpec{Handle: result.Handle, Policy: policy})
			if err != nil {
				t.Fatalf("upgrade with policy %s: %v", policy, err)
			}
			if upgraded.Mode != policy || upgraded.ServerName != "db.internal" {
				t.Fatalf("upgrade result = %+v, want %s at db.internal", upgraded, policy)
			}
			policies := fixture.network.Upgrades()
			if len(policies) != 1 || policies[0].Mode != policy ||
				policies[0].ServerName != "db.internal" {
				t.Fatalf("upgrade policies = %+v, want the granted %s", policies, policy)
			}
		})
	}
}

// tlsReportingSocket reports negotiated TLS facts like a real TLS transport.
type tlsReportingSocket struct {
	*testSocket
	state appplugin.SocketTLSState
}

func (s *tlsReportingSocket) TLSState() appplugin.SocketTLSState { return s.state }

func TestNetworkTLSUpgradeExactServerNameAndALPN(t *testing.T) {
	fixture := newExternalFixture(t, nil)
	fixture.network.Addresses["db.internal"] = []netip.Addr{netip.MustParseAddr("10.0.0.7")}
	fixture.network.DialFunc = func(appplugin.NetworkDialTarget) (appplugin.ExternalSocket, error) {
		return newTestSocket(""), nil
	}
	fixture.network.UpgradeFunc = func(appplugin.ExternalSocket,
		appplugin.TLSClientPolicy) (appplugin.ExternalSocket, error) {
		return &tlsReportingSocket{
			testSocket: newTestSocket(""),
			state: appplugin.SocketTLSState{
				ProtocolVersion: "TLS 1.3", CipherSuite: "TLS_AES_128_GCM_SHA256",
				PeerSubject: "CN=cert.internal", ALPN: "h2",
			},
		}, nil
	}
	fixture.grant(domainplugin.PermissionNetworkDial, domainplugin.Scope{
		Kind: domainplugin.ScopeNetwork, Host: "db.internal", Ports: []int{5432},
		Protocol: domainplugin.NetworkProtocolStartTLS, TLS: domainplugin.TLSPolicyVerify,
		ServerName: "cert.internal", ALPN: []string{"h2", "http/1.1"},
	})
	result, err := fixture.session.NetworkDial(context.Background(), appplugin.NetworkDialSpec{
		Host: "db.internal", Port: 5432, Protocol: domainplugin.NetworkProtocolStartTLS,
		ServerName: "cert.internal", ALPN: []string{"h2"},
	})
	if err != nil {
		t.Fatalf("dial with an overridden server name: %v", err)
	}
	if result.ServerName != "cert.internal" {
		t.Fatalf("dial server name = %q, want the granted override", result.ServerName)
	}

	// A different server name is not covered by the exact grant.
	if _, err := fixture.session.NetworkTLSUpgrade(context.Background(),
		appplugin.NetworkTLSUpgradeSpec{
			Handle: result.Handle, ServerName: "other.internal", ALPN: []string{"h2"},
		}); err == nil {
		t.Fatal("a mismatched SNI was upgraded")
	} else if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeDenied {
		t.Fatalf("SNI mismatch code = %q, want denied", code)
	}
	// An ALPN value outside the grant is equally exact.
	if _, err := fixture.session.NetworkTLSUpgrade(context.Background(),
		appplugin.NetworkTLSUpgradeSpec{
			Handle: result.Handle, ServerName: "cert.internal", ALPN: []string{"h3"},
		}); err == nil {
		t.Fatal("an ungranted ALPN was offered")
	} else if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeDenied {
		t.Fatalf("ALPN mismatch code = %q, want denied", code)
	}
	if len(fixture.network.Upgrades()) != 0 {
		t.Fatal("a denied upgrade reached the transport")
	}

	// An empty server name means the connection's granted name, not the host.
	upgraded, err := fixture.session.NetworkTLSUpgrade(context.Background(),
		appplugin.NetworkTLSUpgradeSpec{Handle: result.Handle, ALPN: []string{"h2"}})
	if err != nil {
		t.Fatalf("upgrade with the granted SNI and ALPN: %v", err)
	}
	if upgraded.ServerName != "cert.internal" || upgraded.SelectedALPN != "h2" ||
		upgraded.ProtocolVersion != "TLS 1.3" ||
		upgraded.CipherSuite != "TLS_AES_128_GCM_SHA256" ||
		upgraded.PeerSubject != "CN=cert.internal" {
		t.Fatalf("upgrade result = %+v", upgraded)
	}
	policies := fixture.network.Upgrades()
	if len(policies) != 1 || policies[0].ServerName != "cert.internal" ||
		len(policies[0].ALPN) != 1 || policies[0].ALPN[0] != "h2" {
		t.Fatalf("upgrade policies = %+v", policies)
	}
}

func TestNetworkTLSUpgradePolicyMismatchIsDenied(t *testing.T) {
	fixture := newExternalFixture(t, nil)
	fixture.network.Addresses["db.internal"] = []netip.Addr{netip.MustParseAddr("10.0.0.7")}
	fixture.network.DialFunc = func(appplugin.NetworkDialTarget) (appplugin.ExternalSocket, error) {
		return newTestSocket(""), nil
	}
	fixture.grantNetwork("db.internal", 5432, domainplugin.NetworkProtocolStartTLS,
		domainplugin.TLSPolicyVerify)
	result, err := fixture.session.NetworkDial(context.Background(), appplugin.NetworkDialSpec{
		Host: "db.internal", Port: 5432, Protocol: domainplugin.NetworkProtocolStartTLS,
	})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	if _, err := fixture.session.NetworkTLSUpgrade(context.Background(),
		appplugin.NetworkTLSUpgradeSpec{
			Handle: result.Handle, Policy: domainplugin.TLSPolicyNone,
		}); err == nil {
		t.Fatal("an ungranted TLS policy was applied")
	} else if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeDenied {
		t.Fatalf("policy mismatch code = %q, want denied", code)
	}
	if len(fixture.network.Upgrades()) != 0 {
		t.Fatal("a denied policy reached the handshake")
	}
	if !fixture.hasReason("network.tls_upgrade:denied") {
		t.Fatalf("the policy denial was not audited: %v", fixture.reasons())
	}
}

func TestNetworkTLSUpgradeViaHostKeepsTheExactRoute(t *testing.T) {
	jump := appplugin.HostSummary{
		ID: "jump", Label: "Jump", Hostname: "jump.example", Port: 22,
		Protocol: "ssh", Username: "ops",
	}
	fixture := newExternalFixture(t, nil, jump)
	fixture.network.DialFunc = func(appplugin.NetworkDialTarget) (appplugin.ExternalSocket, error) {
		return newTestSocket(""), nil
	}
	fixture.grant(domainplugin.PermissionHostsRead, domainplugin.Scope{
		Kind: domainplugin.ScopeHost, Host: "jump",
	})
	fixture.grant(domainplugin.PermissionNetworkDial, domainplugin.Scope{
		Kind: domainplugin.ScopeNetwork, Host: "10.0.0.5", Ports: []int{5432},
		Protocol: domainplugin.NetworkProtocolStartTLS, TLS: domainplugin.TLSPolicyVerify,
		ViaHost: "jump",
	})
	result, err := fixture.session.NetworkDial(context.Background(), appplugin.NetworkDialSpec{
		Host: "10.0.0.5", Port: 5432, Protocol: domainplugin.NetworkProtocolStartTLS,
		ViaHost: "jump",
	})
	if err != nil {
		t.Fatalf("via-host starttls dial: %v", err)
	}
	if _, err := fixture.session.NetworkTLSUpgrade(context.Background(),
		appplugin.NetworkTLSUpgradeSpec{Handle: result.Handle}); err != nil {
		t.Fatalf("via-host starttls upgrade: %v", err)
	}
	if len(fixture.network.ViaDials()) != 1 || len(fixture.network.Dials()) != 0 {
		t.Fatalf("via dials = %d, direct dials = %d",
			len(fixture.network.ViaDials()), len(fixture.network.Dials()))
	}
	if mode := fixture.network.ViaDials()[0].TLS.Mode; mode != domainplugin.TLSPolicyVerify {
		t.Fatalf("via dial TLS policy = %q, want verify", mode)
	}
}

// closeUpgradeBroker blocks the handshake until its context ends and keeps the
// dialed socket so a test can observe that a close cancels and closes it.
type closeUpgradeBroker struct {
	socket  appplugin.ExternalSocket
	entered chan struct{}
}

func (b *closeUpgradeBroker) Resolve(context.Context, string,
	appplugin.DNSPolicy) ([]netip.Addr, error) {
	return []netip.Addr{netip.MustParseAddr("10.0.0.7")}, nil
}

func (b *closeUpgradeBroker) DialPinned(context.Context,
	appplugin.NetworkDialTarget) (appplugin.ExternalSocket, error) {
	return b.socket, nil
}

func (b *closeUpgradeBroker) DialViaHost(ctx context.Context,
	target appplugin.NetworkDialTarget) (appplugin.ExternalSocket, error) {
	return b.DialPinned(ctx, target)
}

func (b *closeUpgradeBroker) UpgradeTLS(ctx context.Context,
	_ appplugin.ExternalSocket, _ appplugin.TLSClientPolicy) (appplugin.ExternalSocket, error) {
	close(b.entered)
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestNetworkCloseDuringTLSUpgradeCancelsAndCloses(t *testing.T) {
	socket := newTestSocket("")
	broker := &closeUpgradeBroker{socket: socket, entered: make(chan struct{})}
	fixture := newExternalFixture(t, func(deps *appplugin.ServiceDeps) {
		deps.Network = broker
	})
	fixture.grantNetwork("10.0.0.7", 5432, domainplugin.NetworkProtocolStartTLS,
		domainplugin.TLSPolicyVerify)
	result, err := fixture.session.NetworkDial(context.Background(), appplugin.NetworkDialSpec{
		Host: "10.0.0.7", Port: 5432, Protocol: domainplugin.NetworkProtocolStartTLS,
	})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := fixture.session.NetworkTLSUpgrade(context.Background(),
			appplugin.NetworkTLSUpgradeSpec{Handle: result.Handle})
		done <- err
	}()
	select {
	case <-broker.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the handshake did not reach the transport")
	}
	if err := fixture.session.NetworkClose(result.Handle); err != nil {
		t.Fatalf("NetworkClose during handshake: %v", err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a closed connection committed its TLS upgrade")
		}
		if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeInvalid {
			t.Fatalf("closed upgrade code = %q, want invalid", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the close did not cancel the in-flight handshake")
	}
	if closed, _, _, _ := socket.state(); !closed {
		t.Fatal("the close during the handshake did not close the socket")
	}
	if _, err := fixture.session.NetworkRead(context.Background(), result.Handle, 1); err == nil {
		t.Fatal("a closed connection accepted a read after the canceled upgrade")
	}
	if got := fixture.handles.Len(); got != 0 {
		t.Fatalf("a canceled upgrade retained %d handle table entries", got)
	}
	if _, err := fixture.handles.Resolve(result.Handle); err == nil {
		t.Fatal("a canceled upgrade retained its handle")
	}
}

func TestNetworkConcurrentTLSUpgradeHandlesStayIndependent(t *testing.T) {
	fixture := newExternalFixture(t, nil)
	for _, host := range []string{"one.internal", "two.internal"} {
		fixture.network.Addresses[host] = []netip.Addr{netip.MustParseAddr("10.0.0.7")}
		fixture.grantNetwork(host, 5432, domainplugin.NetworkProtocolStartTLS,
			domainplugin.TLSPolicyVerify)
	}
	sockets := map[string]*testSocket{
		"one.internal": newTestSocket(""),
		"two.internal": newTestSocket(""),
	}
	var socketsMu sync.Mutex
	fixture.network.DialFunc = func(target appplugin.NetworkDialTarget) (appplugin.ExternalSocket, error) {
		socketsMu.Lock()
		defer socketsMu.Unlock()
		return sockets[target.Host], nil
	}
	handles := make(map[string]appplugin.Handle, 2)
	for _, host := range []string{"one.internal", "two.internal"} {
		result, err := fixture.session.NetworkDial(context.Background(), appplugin.NetworkDialSpec{
			Host: host, Port: 5432, Protocol: domainplugin.NetworkProtocolStartTLS,
		})
		if err != nil {
			t.Fatalf("dial %s: %v", host, err)
		}
		handles[host] = result.Handle
	}
	var wait sync.WaitGroup
	errs := make(chan error, 2)
	for _, host := range []string{"one.internal", "two.internal"} {
		wait.Add(1)
		go func(host string) {
			defer wait.Done()
			_, err := fixture.session.NetworkTLSUpgrade(context.Background(),
				appplugin.NetworkTLSUpgradeSpec{Handle: handles[host]})
			errs <- err
		}(host)
	}
	wait.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent upgrade: %v", err)
		}
	}
	if err := fixture.session.NetworkClose(handles["one.internal"]); err != nil {
		t.Fatalf("close one handle: %v", err)
	}
	if _, err := fixture.session.NetworkWrite(context.Background(),
		handles["two.internal"], []byte("still-live")); err != nil {
		t.Fatalf("the second handle died with the first: %v", err)
	}
	if closed, _, _, _ := sockets["two.internal"].state(); closed {
		t.Fatal("closing one handle closed the other socket")
	}
}

// startTLSScope builds the exact starttls endpoint scope the TLS upgrade
// regressions grant. A non-empty ALPN list makes the upgraded scope narrower
// than a plain dial grant.
func startTLSScope(alpn ...string) domainplugin.Scope {
	return domainplugin.Scope{
		Kind:       domainplugin.ScopeNetwork,
		Host:       "db.internal",
		Ports:      []int{5432},
		Protocol:   domainplugin.NetworkProtocolStartTLS,
		TLS:        domainplugin.TLSPolicyVerify,
		ServerName: "db.internal",
		ALPN:       append([]string(nil), alpn...),
	}
}

// addNetworkGrant adds one exact network grant and returns its stable id so a
// test can revoke exactly that grant.
func addNetworkGrant(t *testing.T, fixture *externalFixture,
	scope domainplugin.Scope) string {
	t.Helper()
	grant := fixture.authority.AddGrant(appplugin.SubjectForRef(fixture.ref),
		domainplugin.PermissionGrant{
			Permission: domainplugin.PermissionNetworkDial,
			Scope:      scope,
			GrantedAt:  *fixture.now,
		})
	if grant.ID == "" {
		t.Fatal("network grant was issued without a stable id")
	}
	return grant.ID
}

// dialStartTLS dials the fixture endpoint and returns the new handle.
func dialStartTLS(t *testing.T, fixture *externalFixture,
	socket appplugin.ExternalSocket) appplugin.NetworkDialResult {
	t.Helper()
	fixture.network.Addresses["db.internal"] = []netip.Addr{netip.MustParseAddr("10.0.0.7")}
	fixture.network.DialFunc = func(appplugin.NetworkDialTarget) (appplugin.ExternalSocket, error) {
		return socket, nil
	}
	result, err := fixture.session.NetworkDial(context.Background(), appplugin.NetworkDialSpec{
		Host: "db.internal", Port: 5432, Protocol: domainplugin.NetworkProtocolStartTLS,
	})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	return result
}

func upgradeWithALPN(t *testing.T, fixture *externalFixture,
	handle appplugin.Handle) {
	t.Helper()
	if _, err := fixture.session.NetworkTLSUpgrade(context.Background(),
		appplugin.NetworkTLSUpgradeSpec{Handle: handle, ALPN: []string{"h2"}}); err != nil {
		t.Fatalf("TLS upgrade: %v", err)
	}
}

func TestNetworkUpgradeGrantRevocationRechecksTheUpgradedScope(t *testing.T) {
	t.Run("revoking the upgrade grant closes the socket", func(t *testing.T) {
		fixture := newExternalFixture(t, nil)
		addNetworkGrant(t, fixture, startTLSScope())
		upgradeGrant := addNetworkGrant(t, fixture, startTLSScope("h2"))
		socket := newTestSocket("")
		result := dialStartTLS(t, fixture, socket)
		upgradeWithALPN(t, fixture, result.Handle)

		if _, ok := fixture.authority.RevokeGrant(
			appplugin.SubjectForRef(fixture.ref), upgradeGrant); !ok {
			t.Fatal("the upgrade grant was not revoked")
		}
		if closed, _, _, _ := socket.state(); !closed {
			t.Fatal("revoking the grant that covers the upgraded scope left the socket open")
		}
		if _, err := fixture.handles.Resolve(result.Handle); err == nil {
			t.Fatal("the closed connection retained its handle table entry")
		}
		if _, err := fixture.session.NetworkRead(context.Background(), result.Handle, 1); err == nil {
			t.Fatal("the revoked upgraded connection accepted a read")
		}
	})

	t.Run("a grant covering the upgraded scope keeps it open", func(t *testing.T) {
		fixture := newExternalFixture(t, nil)
		dialGrant := addNetworkGrant(t, fixture, startTLSScope())
		upgradeGrant := addNetworkGrant(t, fixture, startTLSScope("h2"))
		socket := newTestSocket("")
		result := dialStartTLS(t, fixture, socket)
		upgradeWithALPN(t, fixture, result.Handle)

		// The dial grant never covered ALPN h2, so revoking it must not affect
		// a connection the upgrade grant still authorizes.
		if _, ok := fixture.authority.RevokeGrant(
			appplugin.SubjectForRef(fixture.ref), dialGrant); !ok {
			t.Fatal("the dial grant was not revoked")
		}
		if closed, _, _, _ := socket.state(); closed {
			t.Fatal("revoking the obsolete dial grant closed a covered connection")
		}
		if _, err := fixture.handles.Resolve(result.Handle); err != nil {
			t.Fatalf("the covered upgraded handle was released: %v", err)
		}
		if _, err := fixture.session.NetworkRead(context.Background(), result.Handle, 1); err != nil {
			t.Fatalf("read after revoking the obsolete dial grant: %v", err)
		}

		if _, ok := fixture.authority.RevokeGrant(
			appplugin.SubjectForRef(fixture.ref), upgradeGrant); !ok {
			t.Fatal("the upgrade grant was not revoked")
		}
		if closed, _, _, _ := socket.state(); !closed {
			t.Fatal("revoking the last covering grant left the socket open")
		}
		if _, err := fixture.handles.Resolve(result.Handle); err == nil {
			t.Fatal("the last covering grant revocation retained the handle")
		}
	})
}

func TestFailedTLSUpgradeReleasesTheHandleTableSlot(t *testing.T) {
	fixture := newExternalFixture(t, nil)
	table := appplugin.NewHandleTable(2)
	fixture.handles = table
	fixture.session.BindHandles(table)
	fixture.network.Addresses["db.internal"] = []netip.Addr{netip.MustParseAddr("10.0.0.7")}
	fixture.grantNetwork("db.internal", 5432, domainplugin.NetworkProtocolStartTLS, "verify")

	sockets := []*testSocket{newTestSocket(""), newTestSocket("")}
	next := 0
	fixture.network.DialFunc = func(appplugin.NetworkDialTarget) (appplugin.ExternalSocket, error) {
		socket := sockets[next]
		next++
		return socket, nil
	}
	handles := make([]appplugin.Handle, 0, 2)
	for index := 0; index < 2; index++ {
		result, err := fixture.session.NetworkDial(context.Background(),
			appplugin.NetworkDialSpec{
				Host: "db.internal", Port: 5432,
				Protocol: domainplugin.NetworkProtocolStartTLS,
			})
		if err != nil {
			t.Fatalf("dial %d: %v", index, err)
		}
		handles = append(handles, result.Handle)
	}
	if got := table.Len(); got != 2 {
		t.Fatalf("live handles after two dials = %d, want 2", got)
	}

	fixture.network.UpgradeErr = appplugin.ErrExternalTrustRejected
	if _, err := fixture.session.NetworkTLSUpgrade(context.Background(),
		appplugin.NetworkTLSUpgradeSpec{Handle: handles[0]}); err == nil {
		t.Fatal("a trust-rejected upgrade was reported as success")
	} else if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeDenied {
		t.Fatalf("trust-rejected upgrade code = %q, want denied", code)
	}
	if got := table.Len(); got != 1 {
		t.Fatalf("live handles after a rejected upgrade = %d, want 1", got)
	}

	fixture.network.UpgradeErr = errors.New("handshake failed")
	if _, err := fixture.session.NetworkTLSUpgrade(context.Background(),
		appplugin.NetworkTLSUpgradeSpec{Handle: handles[1]}); err == nil {
		t.Fatal("a failed upgrade was reported as success")
	} else if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeFault {
		t.Fatalf("failed upgrade code = %q, want fault", code)
	}
	if got := table.Len(); got != 0 {
		t.Fatalf("live handles after two failed upgrades = %d, want 0", got)
	}
	for index, handle := range handles {
		if _, err := table.Resolve(handle); err == nil {
			t.Fatalf("failed upgrade %d retained its handle table entry", index)
		}
		if _, err := fixture.session.NetworkRead(context.Background(), handle, 1); err == nil {
			t.Fatalf("failed upgrade %d left a readable connection", index)
		}
		if closed, _, _, _ := sockets[index].state(); !closed {
			t.Fatalf("failed upgrade %d left its socket open", index)
		}
	}

	third := newTestSocket("")
	fixture.network.UpgradeErr = nil
	fixture.network.DialFunc = func(appplugin.NetworkDialTarget) (appplugin.ExternalSocket, error) {
		return third, nil
	}
	if _, err := fixture.session.NetworkDial(context.Background(),
		appplugin.NetworkDialSpec{
			Host: "db.internal", Port: 5432,
			Protocol: domainplugin.NetworkProtocolStartTLS,
		}); err != nil {
		t.Fatalf("a third dial after two failed upgrades: %v", err)
	}
	if got := table.Len(); got != 1 {
		t.Fatalf("live handles after the third dial = %d, want 1", got)
	}
}

// blockingUpgradeBroker blocks the TLS handshake until its context ends, like
// a transport that honors cancellation.
type blockingUpgradeBroker struct {
	socket  appplugin.ExternalSocket
	entered chan struct{}
}

func (b *blockingUpgradeBroker) Resolve(context.Context, string,
	appplugin.DNSPolicy) ([]netip.Addr, error) {
	return []netip.Addr{netip.MustParseAddr("10.0.0.7")}, nil
}

func (b *blockingUpgradeBroker) DialPinned(context.Context,
	appplugin.NetworkDialTarget) (appplugin.ExternalSocket, error) {
	return b.socket, nil
}

func (b *blockingUpgradeBroker) DialViaHost(ctx context.Context,
	target appplugin.NetworkDialTarget) (appplugin.ExternalSocket, error) {
	return b.DialPinned(ctx, target)
}

func (b *blockingUpgradeBroker) UpgradeTLS(ctx context.Context,
	_ appplugin.ExternalSocket, _ appplugin.TLSClientPolicy) (appplugin.ExternalSocket, error) {
	close(b.entered)
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestTLSUpgradeRevokingTheUpgradeGrantCancelsTheHandshake(t *testing.T) {
	socket := newTestSocket("")
	broker := &blockingUpgradeBroker{socket: socket, entered: make(chan struct{})}
	fixture := newExternalFixture(t, func(deps *appplugin.ServiceDeps) {
		deps.Network = broker
	})
	addNetworkGrant(t, fixture, startTLSScope())
	upgradeGrant := addNetworkGrant(t, fixture, startTLSScope("h2"))
	result, err := fixture.session.NetworkDial(context.Background(),
		appplugin.NetworkDialSpec{
			Host: "db.internal", Port: 5432,
			Protocol: domainplugin.NetworkProtocolStartTLS,
		})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		_, err := fixture.session.NetworkTLSUpgrade(context.Background(),
			appplugin.NetworkTLSUpgradeSpec{Handle: result.Handle, ALPN: []string{"h2"}})
		done <- err
	}()
	select {
	case <-broker.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the TLS handshake did not reach the host transport")
	}

	if _, ok := fixture.authority.RevokeGrant(
		appplugin.SubjectForRef(fixture.ref), upgradeGrant); !ok {
		t.Fatal("the upgrade grant was not revoked")
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a revoked upgrade handshake was reported as success")
		}
		if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeInvalid {
			t.Fatalf("revoked in-flight upgrade code = %q, want invalid", code)
		}
		var capability *appplugin.CapabilityRevokedError
		if !errors.As(err, &capability) {
			t.Fatalf("revoked in-flight upgrade error = %v, want CapabilityRevokedError", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("revoking the upgrade grant did not cancel the in-flight handshake")
	}
	if closed, _, _, _ := socket.state(); !closed {
		t.Fatal("a revoked in-flight upgrade left the socket open")
	}
	if _, err := fixture.handles.Resolve(result.Handle); err == nil {
		t.Fatal("a revoked in-flight upgrade retained its handle table entry")
	}
	if got := fixture.handles.Len(); got != 0 {
		t.Fatalf("live handles after a revoked in-flight upgrade = %d, want 0", got)
	}
}

func TestTLSUpgradeRevokingAnUnrelatedGrantDoesNotCancelTheHandshake(t *testing.T) {
	socket := newTestSocket("")
	broker := &blockingUpgradeBroker{socket: socket, entered: make(chan struct{})}
	fixture := newExternalFixture(t, func(deps *appplugin.ServiceDeps) {
		deps.Network = broker
	})
	addNetworkGrant(t, fixture, startTLSScope())
	addNetworkGrant(t, fixture, startTLSScope("h2"))
	unrelated := startTLSScope()
	unrelated.Host = "elsewhere.internal"
	unrelated.ServerName = "elsewhere.internal"
	unrelatedGrant := addNetworkGrant(t, fixture, unrelated)
	result, err := fixture.session.NetworkDial(context.Background(),
		appplugin.NetworkDialSpec{
			Host: "db.internal", Port: 5432,
			Protocol: domainplugin.NetworkProtocolStartTLS,
		})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		_, err := fixture.session.NetworkTLSUpgrade(context.Background(),
			appplugin.NetworkTLSUpgradeSpec{Handle: result.Handle, ALPN: []string{"h2"}})
		done <- err
	}()
	select {
	case <-broker.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the TLS handshake did not reach the host transport")
	}

	if _, ok := fixture.authority.RevokeGrant(
		appplugin.SubjectForRef(fixture.ref), unrelatedGrant); !ok {
		t.Fatal("the unrelated grant was not revoked")
	}
	select {
	case err := <-done:
		t.Fatalf("revoking an unrelated grant ended the handshake: %v", err)
	case <-time.After(250 * time.Millisecond):
	}

	// A close still cancels the handshake, which proves the broker was only
	// blocked and the unrelated revocation did not leak a running handshake.
	if err := fixture.session.NetworkClose(result.Handle); err != nil {
		t.Fatalf("NetworkClose: %v", err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a closed upgrade handshake was reported as success")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the close did not cancel the in-flight handshake")
	}
	if closed, _, _, _ := socket.state(); !closed {
		t.Fatal("the canceled handshake left its socket open")
	}
}

// successIgnoringCancelBroker blocks the handshake, reports that it started,
// and then returns a successful upgraded socket even when its context was
// canceled. It proves the commit path does not trust a broker that ignored a
// revocation.
type successIgnoringCancelBroker struct {
	dialed   appplugin.ExternalSocket
	upgraded appplugin.ExternalSocket
	entered  chan struct{}
	release  chan struct{}
}

func (b *successIgnoringCancelBroker) Resolve(context.Context, string,
	appplugin.DNSPolicy) ([]netip.Addr, error) {
	return []netip.Addr{netip.MustParseAddr("10.0.0.7")}, nil
}

func (b *successIgnoringCancelBroker) DialPinned(context.Context,
	appplugin.NetworkDialTarget) (appplugin.ExternalSocket, error) {
	return b.dialed, nil
}

func (b *successIgnoringCancelBroker) DialViaHost(ctx context.Context,
	target appplugin.NetworkDialTarget) (appplugin.ExternalSocket, error) {
	return b.DialPinned(ctx, target)
}

func (b *successIgnoringCancelBroker) UpgradeTLS(context.Context,
	appplugin.ExternalSocket, appplugin.TLSClientPolicy) (appplugin.ExternalSocket, error) {
	close(b.entered)
	<-b.release
	return b.upgraded, nil
}

func TestTLSUpgradeNeverCommitsAfterTheGrantWasRevoked(t *testing.T) {
	dialed := newTestSocket("")
	upgraded := newTestSocket("")
	broker := &successIgnoringCancelBroker{
		dialed: dialed, upgraded: upgraded,
		entered: make(chan struct{}), release: make(chan struct{}),
	}
	fixture := newExternalFixture(t, func(deps *appplugin.ServiceDeps) {
		deps.Network = broker
	})
	addNetworkGrant(t, fixture, startTLSScope())
	upgradeGrant := addNetworkGrant(t, fixture, startTLSScope("h2"))
	result, err := fixture.session.NetworkDial(context.Background(),
		appplugin.NetworkDialSpec{
			Host: "db.internal", Port: 5432,
			Protocol: domainplugin.NetworkProtocolStartTLS,
		})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}

	type outcome struct {
		result appplugin.NetworkTLSUpgradeResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		upgraded, err := fixture.session.NetworkTLSUpgrade(context.Background(),
			appplugin.NetworkTLSUpgradeSpec{Handle: result.Handle, ALPN: []string{"h2"}})
		done <- outcome{result: upgraded, err: err}
	}()
	select {
	case <-broker.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the TLS handshake did not reach the host transport")
	}
	if _, ok := fixture.authority.RevokeGrant(
		appplugin.SubjectForRef(fixture.ref), upgradeGrant); !ok {
		t.Fatal("the upgrade grant was not revoked")
	}
	close(broker.release)

	select {
	case got := <-done:
		if got.err == nil {
			t.Fatalf("a revoked upgrade committed: %+v", got.result)
		}
		if got.result.Mode != "" || got.result.ServerName != "" {
			t.Fatalf("a revoked upgrade returned a success result: %+v", got.result)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the revoked upgrade did not return")
	}
	if closed, _, _, _ := dialed.state(); !closed {
		t.Fatal("the revoked upgrade left the dialed socket open")
	}
	if closed, _, _, _ := upgraded.state(); !closed {
		t.Fatal("the revoked upgrade leaked the broker's upgraded socket")
	}
	if _, err := fixture.handles.Resolve(result.Handle); err == nil {
		t.Fatal("the revoked upgrade retained its handle table entry")
	}
}

// releasingUpgradeBroker holds the TLS handshake open until the test releases
// it and then returns a successful upgraded socket. It lets a test drive
// concurrent data-path calls while the upgrade is in flight and overlap them
// with the commit that replaces the connection's required scope.
type releasingUpgradeBroker struct {
	dialed   appplugin.ExternalSocket
	upgraded appplugin.ExternalSocket
	entered  chan struct{}
	release  chan struct{}
}

func (b *releasingUpgradeBroker) Resolve(context.Context, string,
	appplugin.DNSPolicy) ([]netip.Addr, error) {
	return []netip.Addr{netip.MustParseAddr("10.0.0.7")}, nil
}

func (b *releasingUpgradeBroker) DialPinned(context.Context,
	appplugin.NetworkDialTarget) (appplugin.ExternalSocket, error) {
	return b.dialed, nil
}

func (b *releasingUpgradeBroker) DialViaHost(ctx context.Context,
	target appplugin.NetworkDialTarget) (appplugin.ExternalSocket, error) {
	return b.DialPinned(ctx, target)
}

func (b *releasingUpgradeBroker) UpgradeTLS(context.Context,
	appplugin.ExternalSocket, appplugin.TLSClientPolicy) (appplugin.ExternalSocket, error) {
	close(b.entered)
	<-b.release
	return b.upgraded, nil
}

// TestNetworkConcurrentAccessDuringTLSUpgradeIsSynchronized hammers read,
// write, and upgrade on one handle while its TLS handshake is in flight and
// while the finish commits. The commit replaces the connection's required
// scope under conn.mu, so every data path must read that field through the same
// lock: under -race this test reports the race otherwise. Every operation that
// overlaps the handshake must fail with a typed conflict, and the committed
// connection must keep serving the same handle.
func TestNetworkConcurrentAccessDuringTLSUpgradeIsSynchronized(t *testing.T) {
	dialed := newTestSocket("")
	upgraded := newTestSocket("")
	broker := &releasingUpgradeBroker{
		dialed: dialed, upgraded: upgraded,
		entered: make(chan struct{}), release: make(chan struct{}),
	}
	var releaseOnce sync.Once
	releaseHandshake := func() { releaseOnce.Do(func() { close(broker.release) }) }
	t.Cleanup(releaseHandshake)
	fixture := newExternalFixture(t, func(deps *appplugin.ServiceDeps) {
		deps.Network = broker
	})
	addNetworkGrant(t, fixture, startTLSScope())
	addNetworkGrant(t, fixture, startTLSScope("h2"))
	result, err := fixture.session.NetworkDial(context.Background(), appplugin.NetworkDialSpec{
		Host: "db.internal", Port: 5432, Protocol: domainplugin.NetworkProtocolStartTLS,
	})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}

	upgradeDone := make(chan error, 1)
	go func() {
		_, err := fixture.session.NetworkTLSUpgrade(context.Background(),
			appplugin.NetworkTLSUpgradeSpec{Handle: result.Handle, ALPN: []string{"h2"}})
		upgradeDone <- err
	}()
	select {
	case <-broker.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the TLS handshake did not reach the host transport")
	}

	// typedRejection reports whether err is the conflict or invalid rejection
	// the service returns while another call owns the connection's handshake.
	typedRejection := func(err error) bool {
		var serviceErr *appplugin.ServiceError
		return errors.As(err, &serviceErr) &&
			(serviceErr.Code == appplugin.ServiceCodeConflict ||
				serviceErr.Code == appplugin.ServiceCodeInvalid)
	}

	// Every worker performs its first call while the handshake blocks the
	// connection, so that call must be a typed rejection. The workers keep
	// calling until stop, which overlaps them with the commit.
	stop := make(chan struct{})
	var stopOnce sync.Once
	var workers sync.WaitGroup
	stopWorkers := func() {
		stopOnce.Do(func() {
			close(stop)
			workers.Wait()
		})
	}
	t.Cleanup(stopWorkers)
	operations := []struct {
		name string
		call func() error
	}{
		{"read", func() error {
			_, err := fixture.session.NetworkRead(context.Background(), result.Handle, 1)
			return err
		}},
		{"write", func() error {
			_, err := fixture.session.NetworkWrite(context.Background(), result.Handle, []byte("x"))
			return err
		}},
		{"second upgrade", func() error {
			_, err := fixture.session.NetworkTLSUpgrade(context.Background(),
				appplugin.NetworkTLSUpgradeSpec{Handle: result.Handle, ALPN: []string{"h2"}})
			return err
		}},
	}
	ready := make(chan struct{}, 6)
	for index := 0; index < 6; index++ {
		workers.Add(1)
		go func(op struct {
			name string
			call func() error
		}) {
			defer workers.Done()
			if err := op.call(); !typedRejection(err) {
				t.Errorf("%s during the in-flight upgrade returned %v, want a typed conflict",
					op.name, err)
				ready <- struct{}{}
				return
			}
			ready <- struct{}{}
			for {
				select {
				case <-stop:
					return
				default:
				}
				if err := op.call(); err != nil && !typedRejection(err) {
					t.Errorf("%s overlapping the commit returned %v", op.name, err)
					return
				}
			}
		}(operations[index%len(operations)])
	}
	for range 6 {
		select {
		case <-ready:
		case <-time.After(5 * time.Second):
			t.Fatal("a concurrent data-path call did not finish while the handshake was in flight")
		}
	}
	releaseHandshake()
	select {
	case err := <-upgradeDone:
		if err != nil {
			t.Fatalf("concurrent data-path calls failed the TLS upgrade: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("concurrent data-path calls prevented the TLS upgrade from committing")
	}
	stopWorkers()
	if _, err := fixture.session.NetworkWrite(context.Background(), result.Handle,
		[]byte("after")); err != nil {
		t.Fatalf("the committed connection rejected a write: %v", err)
	}
	if closed, _, _, _ := upgraded.state(); closed {
		t.Fatal("the committed upgrade socket was closed")
	}
	if closed, _, _, _ := dialed.state(); closed {
		t.Fatal("the dialed socket survived the committed upgrade")
	}
}

func TestFileUnlockRangeSplitsAHeadTailOrMiddleRange(t *testing.T) {
	newHandles := func(t *testing.T) (*workspaceFixture,
		appplugin.Handle, appplugin.Handle) {
		t.Helper()
		fixture, _, _ := fileWriteFixture(t)
		first, err := fixture.session.FileOpen("data.bin", appplugin.FileModeReadWrite)
		if err != nil {
			t.Fatalf("FileOpen first: %v", err)
		}
		second, err := fixture.session.FileOpen("data.bin", appplugin.FileModeReadWrite)
		if err != nil {
			t.Fatalf("FileOpen second: %v", err)
		}
		return fixture, first, second
	}
	expectLock := func(t *testing.T, fixture *workspaceFixture, handle appplugin.Handle,
		exclusive bool, offset, length int64) {
		t.Helper()
		if err := fixture.session.FileLockRange(handle, exclusive, offset, length); err != nil {
			t.Fatalf("lock [%d,%d) exclusive=%v: %v", offset, offset+length, exclusive, err)
		}
	}
	expectConflict := func(t *testing.T, fixture *workspaceFixture,
		handle appplugin.Handle, exclusive bool, offset, length int64) {
		t.Helper()
		err := fixture.session.FileLockRange(handle, exclusive, offset, length)
		if err == nil {
			t.Fatalf("lock [%d,%d) exclusive=%v succeeded over a remaining lock",
				offset, offset+length, exclusive)
		}
		if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeConflict {
			t.Fatalf("lock [%d,%d) code = %q, want conflict", offset, offset+length, code)
		}
	}

	t.Run("head", func(t *testing.T) {
		fixture, first, second := newHandles(t)
		expectLock(t, fixture, first, true, 0, 30)
		if err := fixture.session.FileUnlockRange(first, 0, 10); err != nil {
			t.Fatalf("FileUnlockRange: %v", err)
		}
		// The remainder of [0,30) runs from 10 to 30.
		expectLock(t, fixture, second, true, 0, 10)
		expectConflict(t, fixture, second, true, 10, 10)
		expectConflict(t, fixture, second, false, 10, 10)
		expectConflict(t, fixture, second, true, 29, 1)
		expectLock(t, fixture, second, true, 30, 10)
		if err := fixture.session.FileUnlockRange(first, 10, 20); err != nil {
			t.Fatalf("final FileUnlockRange: %v", err)
		}
		expectLock(t, fixture, second, true, 10, 10)
	})

	t.Run("tail", func(t *testing.T) {
		fixture, first, second := newHandles(t)
		expectLock(t, fixture, first, true, 0, 30)
		if err := fixture.session.FileUnlockRange(first, 20, 10); err != nil {
			t.Fatalf("FileUnlockRange: %v", err)
		}
		// The remainder of [0,30) runs from 0 to 20.
		expectLock(t, fixture, second, true, 20, 10)
		expectConflict(t, fixture, second, true, 10, 10)
		expectConflict(t, fixture, second, false, 10, 10)
		expectConflict(t, fixture, second, true, 0, 20)
		if err := fixture.session.FileUnlockRange(first, 0, 0); err != nil {
			t.Fatalf("final FileUnlockRange: %v", err)
		}
		expectLock(t, fixture, second, true, 0, 10)
	})

	t.Run("middle", func(t *testing.T) {
		fixture, first, second := newHandles(t)
		third, err := fixture.session.FileOpen("data.bin", appplugin.FileModeReadWrite)
		if err != nil {
			t.Fatalf("FileOpen third: %v", err)
		}
		// The split range is registered before the later holder on purpose: an
		// in-place re-slice of the range list would overwrite that holder while
		// the split loop still has to read it.
		expectLock(t, fixture, first, true, 0, 30)
		expectLock(t, fixture, second, true, 40, 10)
		if err := fixture.session.FileUnlockRange(first, 10, 10); err != nil {
			t.Fatalf("FileUnlockRange: %v", err)
		}
		// Splitting the first handle's range must not disturb a later holder's
		// disjoint range.
		expectConflict(t, fixture, third, true, 40, 10)
		expectLock(t, fixture, second, true, 10, 10)
		expectConflict(t, fixture, second, true, 0, 10)
		expectConflict(t, fixture, second, true, 20, 10)
		expectConflict(t, fixture, second, false, 20, 10)
		if err := fixture.session.FileUnlockRange(first, 0, 10); err != nil {
			t.Fatalf("FileUnlockRange head remainder: %v", err)
		}
		expectLock(t, fixture, second, true, 0, 10)
		if err := fixture.session.FileUnlockRange(first, 20, 10); err != nil {
			t.Fatalf("FileUnlockRange tail remainder: %v", err)
		}
		expectLock(t, fixture, second, true, 20, 10)
	})

	t.Run("full", func(t *testing.T) {
		fixture, first, second := newHandles(t)
		expectLock(t, fixture, first, true, 0, 30)
		if err := fixture.session.FileUnlockRange(first, 0, 30); err != nil {
			t.Fatalf("FileUnlockRange: %v", err)
		}
		expectLock(t, fixture, second, true, 0, 30)
	})

	t.Run("shared remainders keep shared mode", func(t *testing.T) {
		fixture, first, second := newHandles(t)
		expectLock(t, fixture, first, false, 0, 30)
		if err := fixture.session.FileUnlockRange(first, 10, 10); err != nil {
			t.Fatalf("FileUnlockRange: %v", err)
		}
		// The two remainders are still shared, so another shared holder is
		// compatible while an exclusive holder still conflicts.
		expectLock(t, fixture, second, false, 0, 10)
		expectLock(t, fixture, second, false, 20, 10)
		expectConflict(t, fixture, second, true, 0, 10)
		expectConflict(t, fixture, second, true, 20, 10)
	})

	t.Run("zero length split keeps the open end", func(t *testing.T) {
		fixture, first, second := newHandles(t)
		expectLock(t, fixture, first, true, 10, 0)
		if err := fixture.session.FileUnlockRange(first, 15, 0); err != nil {
			t.Fatalf("FileUnlockRange: %v", err)
		}
		expectLock(t, fixture, second, true, 15, 0)
		expectConflict(t, fixture, second, true, 10, 5)
	})
}
