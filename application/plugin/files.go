package plugin

import (
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

// Local file access modes accepted by files.open.
const (
	FileModeRead      = "read"
	FileModeWrite     = "write"
	FileModeReadWrite = "read-write"
)

// FilePreopen is one directory the host has granted to the plugin. Path is
// the canonical absolute directory; Read and Write report the granted access
// classes. A plugin can reach nothing outside the union of its preopens.
type FilePreopen struct {
	Path  string `json:"path"`
	Read  bool   `json:"read"`
	Write bool   `json:"write"`
}

// FileEntry describes one local directory entry or file.
type FileEntry struct {
	Name     string    `json:"name"`
	Path     string    `json:"path"`
	Dir      bool      `json:"dir"`
	Size     int64     `json:"size"`
	Mode     uint32    `json:"mode"`
	Modified time.Time `json:"modified"`
	// Change is the metadata-change indicator (ctime on Unix). A caller can
	// compare it with a previously observed value without learning any host
	// path or implementation detail.
	Change time.Time `json:"change"`
}

// filePreopen keeps the exact grant scopes beside the canonical root. The
// canonical path is used for filesystem containment; the original scope is
// used for the default-deny authority check, because a grant is compared
// against the scope the user consented to.
type filePreopen struct {
	FilePreopen
	readScope  domainplugin.Scope
	writeScope domainplugin.Scope
}

// fileGrant is one active local file grant resolved to the host filesystem.
// path is the canonical granted file or directory. matchPath spells the same
// resource under the grant's own path so the authority compares exact
// descriptors even when a symlink changes the canonical spelling.
type fileGrant struct {
	permission domainplugin.Permission
	grantID    string
	scope      domainplugin.Scope
	path       string
	matchPath  string
	dir        bool
	read       bool
	write      bool
}

// fileTarget is the resolved resource of one data-path call. The scopes name
// the exact path for the authority check; they are not the grant descriptors.
type fileTarget struct {
	path       string
	readScope  domainplugin.Scope
	writeScope domainplugin.Scope
}

func (t fileTarget) scopeFor(read bool) domainplugin.Scope {
	if read && !t.readScope.IsZero() {
		return t.readScope
	}
	if !read && !t.writeScope.IsZero() {
		return t.writeScope
	}
	if !t.readScope.IsZero() {
		return t.readScope
	}
	return t.writeScope
}

// localFileHandle is one open local file issued to a guest. The stored path is
// already canonical and contained by the granting roots. The grant ids tag the
// live handle so per-grant revocation can close exactly the matching handles.
type localFileHandle struct {
	host         *HostServices
	file         LocalFile
	path         string
	root         string
	read         bool
	write        bool
	scope        domainplugin.Scope
	readScope    domainplugin.Scope
	writeScope   domainplugin.Scope
	readGrantID  string
	writeGrantID string
}

// fileLockRegistry is the host-wide advisory lock table. Locks are keyed by
// canonical path, so two handles reached through different preopens or through
// a symlinked spelling still contend on the same file.
type fileLockRegistry struct {
	mu    sync.Mutex
	paths map[string]*pathLock
}

// fileLockRange is one advisory byte-range lock. Length zero means "to the end
// of the file", like a POSIX length-zero lock.
type fileLockRange struct {
	handle    *localFileHandle
	offset    int64
	length    int64
	exclusive bool
}

type pathLock struct {
	ranges []fileLockRange
}

func newFileLockRegistry() *fileLockRegistry {
	return &fileLockRegistry{paths: make(map[string]*pathLock)}
}

// lock acquires a whole-file shared or exclusive advisory lock for f.
func (r *fileLockRegistry) lock(f *localFileHandle, exclusive bool) error {
	return r.lockRange(f, exclusive, 0, 0)
}

// lockRange acquires one advisory range. Locks are host-wide and keyed by
// canonical path, so handles reached through different preopens still contend.
// Re-locking the same range by the same handle is idempotent and may upgrade a
// shared lock to exclusive; an incompatible holder yields a typed conflict.
func (r *fileLockRegistry) lockRange(f *localFileHandle, exclusive bool,
	offset, length int64) error {
	if offset < 0 || length < 0 {
		return workspaceInvalid("lock offset and length must not be negative")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	entry := r.paths[f.path]
	if entry == nil {
		entry = &pathLock{}
		r.paths[f.path] = entry
	}
	requested := fileLockRange{handle: f, offset: offset, length: length, exclusive: exclusive}
	for _, held := range entry.ranges {
		if held.handle == f || !fileLockRangesOverlap(held, requested) {
			continue
		}
		if exclusive || held.exclusive {
			return workspaceConflict("file %s already has an incompatible lock in that range", f.path)
		}
	}
	for index, held := range entry.ranges {
		if held.handle == f && held.offset == offset && held.length == length {
			entry.ranges[index].exclusive = exclusive
			return nil
		}
	}
	entry.ranges = append(entry.ranges, requested)
	return nil
}

// unlockRange releases the part of every lock f holds that overlaps one range.
// A released range in the middle of a held lock splits it into the parts
// before and after the unlock; both remainders keep the original holder and
// its shared or exclusive mode. A zero length means to the end of the file.
func (r *fileLockRegistry) unlockRange(f *localFileHandle, offset, length int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry := r.paths[f.path]
	if entry == nil {
		return
	}
	requested := fileLockRange{handle: f, offset: offset, length: length}
	requestStart := requested.offset
	requestEnd := fileLockRangeEnd(requested)
	// A split appends up to two ranges for one held range, so the result must
	// not be built in place: it could overwrite a later holder the loop has
	// not read yet.
	kept := make([]fileLockRange, 0, len(entry.ranges)+1)
	for _, held := range entry.ranges {
		if held.handle != f || !fileLockRangesOverlap(held, requested) {
			kept = append(kept, held)
			continue
		}
		heldEnd := fileLockRangeEnd(held)
		// Keep the non-overlapping head. A zero-length held lock already runs
		// to EOF, so cutting its head makes the remainder finite.
		if held.offset < requestStart {
			head := held
			head.length = requestStart - held.offset
			kept = append(kept, head)
		}
		// Keep the non-overlapping tail. A zero-length held lock stays
		// open-ended after the cut.
		if requestEnd < heldEnd {
			tail := held
			tail.offset = requestEnd
			if held.length == 0 {
				tail.length = 0
			} else {
				tail.length = heldEnd - requestEnd
			}
			kept = append(kept, tail)
		}
	}
	entry.ranges = kept
	if len(entry.ranges) == 0 {
		delete(r.paths, f.path)
	}
}

// fileLockRangesOverlap reports whether two ranges intersect. A zero length is
// open-ended to EOF, and an overflowing end saturates at the largest offset so
// a hostile range cannot wrap around and miss a conflict.
func fileLockRangesOverlap(left, right fileLockRange) bool {
	return left.offset < fileLockRangeEnd(right) && right.offset < fileLockRangeEnd(left)
}

func fileLockRangeEnd(lock fileLockRange) int64 {
	if lock.length == 0 {
		return math.MaxInt64
	}
	end := lock.offset + lock.length
	if end < lock.offset {
		return math.MaxInt64
	}
	return end
}

// unlock releases every lock f holds on its path.
func (r *fileLockRegistry) unlock(f *localFileHandle) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.releaseLocked(f)
}

// release drops every lock held by f across every path. It runs when the
// handle closes or its capability epoch is revoked.
func (r *fileLockRegistry) release(f *localFileHandle) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.releaseLocked(f)
}

func (r *fileLockRegistry) releaseLocked(f *localFileHandle) {
	entry := r.paths[f.path]
	if entry == nil {
		return
	}
	kept := entry.ranges[:0]
	for _, held := range entry.ranges {
		if held.handle != f {
			kept = append(kept, held)
		}
	}
	entry.ranges = kept
	if len(entry.ranges) == 0 {
		delete(r.paths, f.path)
	}
}

// close closes the file, releases its locks, and is idempotent.
func (f *localFileHandle) close() {
	if f == nil {
		return
	}
	if f.file != nil {
		_ = f.file.Close()
	}
	if f.host != nil && f.host.fileLocks != nil {
		f.host.fileLocks.release(f)
	}
}

// FilePreopens lists the canonical directories this session may reach in
// deterministic order. It never discloses an ungranted path.
func (s *ServiceSession) FilePreopens() ([]FilePreopen, error) {
	preopens := s.effectivePreopens()
	out := make([]FilePreopen, 0, len(preopens))
	for _, preopen := range preopens {
		out = append(out, preopen.FilePreopen)
	}
	s.recordSuccess(ServiceFiles, "preopens", "", domainplugin.Scope{})
	return out, nil
}

// effectivePreopens merges all files.read and files.write directory grants
// into canonical roots. Two grants that spell the same directory through
// different symlinks merge into one root with both access classes. Exact file
// grants are usable by path but are never advertised as directories.
func (s *ServiceSession) effectivePreopens() []filePreopen {
	merged := make(map[string]*filePreopen)
	for _, grant := range s.fileGrants() {
		if !grant.dir {
			continue
		}
		entry := merged[grant.path]
		if entry == nil {
			entry = &filePreopen{FilePreopen: FilePreopen{Path: grant.path}}
			merged[grant.path] = entry
		}
		if grant.read {
			entry.Read = true
			entry.readScope = grant.scope
		}
		if grant.write {
			entry.Write = true
			entry.writeScope = grant.scope
		}
	}
	out := make([]filePreopen, 0, len(merged))
	for _, entry := range merged {
		out = append(out, *entry)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// fileGrants resolves every active local file grant into the filesystem terms
// used for containment and matching. A grant whose target disappeared or is
// reserved by the host is not usable and is skipped.
func (s *ServiceSession) fileGrants() []fileGrant {
	if s == nil || s.host == nil || s.host.authority == nil {
		return nil
	}
	var out []fileGrant
	for _, grant := range s.host.authority.Grants(s.subject) {
		if grant.Pending {
			continue
		}
		if grant.Permission != domainplugin.PermissionFilesRead &&
			grant.Permission != domainplugin.PermissionFilesWrite {
			continue
		}
		if grant.Scope.Kind != domainplugin.ScopeFiles || strings.TrimSpace(grant.Scope.Path) == "" {
			continue
		}
		resolved, err := resolveFileSymlinks(grant.Scope.Path)
		if err != nil {
			continue
		}
		resolved = filepath.Clean(resolved)
		if s.host.reservedPath(resolved) {
			continue
		}
		info, statErr := os.Stat(resolved)
		isDir := statErr == nil && info.IsDir()
		exact := grant.Scope.Exact || (statErr == nil && !isDir)
		if !isDir && !exact {
			// A directory grant whose root does not exist cannot contain a
			// meaningful path; it must not expose its parent.
			continue
		}
		readable, writable := fileGrantAccess(grant.Permission, grant.Scope.Access)
		if !readable && !writable {
			continue
		}
		out = append(out, fileGrant{
			permission: grant.Permission,
			grantID:    grant.StableID(),
			scope:      grant.Scope,
			path:       resolved,
			matchPath:  filepath.Clean(grant.Scope.Path),
			dir:        isDir,
			read:       readable,
			write:      writable,
		})
	}
	return out
}

// coveringDirectoryGrant returns one active directory grant of permission that
// covers required. A write open uses it to prove the surrounding namespace,
// not only the named file, was consented to. The grant is resolved through the
// filesystem first: a non-Exact grant that actually names a file is a file
// grant, not a directory grant, and must not stand in for the parent.
func (s *ServiceSession) coveringDirectoryGrant(permission domainplugin.Permission,
	required domainplugin.Scope) (domainplugin.PermissionGrant, bool) {
	if s == nil || s.host == nil || s.host.authority == nil {
		return domainplugin.PermissionGrant{}, false
	}
	for _, grant := range s.fileGrants() {
		if grant.permission != permission || !grant.dir || !grant.write {
			continue
		}
		if !grant.scope.Covers(required) {
			continue
		}
		return s.host.authority.GrantByID(s.subject, grant.grantID)
	}
	return domainplugin.PermissionGrant{}, false
}

// fileGrantAccess intersects the grant's permission with its access class. An
// empty access class is the legacy form and follows the permission name.
func fileGrantAccess(permission domainplugin.Permission,
	access string) (read, write bool) {
	allowedRead, allowedWrite := false, false
	switch access {
	case "":
		allowedRead = true
		allowedWrite = true
	case domainplugin.FileAccessRead:
		allowedRead = true
	case domainplugin.FileAccessWrite:
		allowedWrite = true
	case domainplugin.FileAccessReadWrite:
		allowedRead = true
		allowedWrite = true
	}
	return permission == domainplugin.PermissionFilesRead && allowedRead,
		permission == domainplugin.PermissionFilesWrite && allowedWrite
}

// resolveFileTarget validates the requested path, selects a covering grant,
// and returns canonical paths plus the exact scopes the authority must match.
// When no grant covers the resource it still returns the resolved absolute
// path so the caller's requireScope reports consent-required or denied with a
// precise descriptor; it does not prompt here.
func (s *ServiceSession) resolveFileTarget(requested string, needRead, needWrite bool) (fileTarget, error) {
	if err := validateFileRequestPath(requested); err != nil {
		return fileTarget{}, err
	}
	// A drive-less rooted Windows path must never be rebased into a preopen.
	if !filepath.IsAbs(requested) && os.IsPathSeparator(requested[0]) {
		return fileTarget{}, workspaceDenied("rooted path has no volume")
	}
	grants := s.fileGrants()
	accessOK := func(grant fileGrant) bool {
		return (!needRead || grant.read) && (!needWrite || grant.write)
	}
	setScopes := func(target fileTarget, path string) fileTarget {
		target.path = path
		if needRead {
			target.readScope = domainplugin.Scope{
				Kind: domainplugin.ScopeFiles, Path: path,
				Access: domainplugin.FileAccessRead, Exact: true,
			}
		}
		if needWrite {
			target.writeScope = domainplugin.Scope{
				Kind: domainplugin.ScopeFiles, Path: path,
				Access: domainplugin.FileAccessWrite, Exact: true,
			}
		}
		return target
	}
	scopesFor := func(grant fileGrant, resolved string) fileTarget {
		matchPath := grant.matchPath
		if grant.dir {
			if rel, err := filepath.Rel(grant.path, resolved); err == nil {
				matchPath = filepath.Join(grant.scope.Path, rel)
			}
		}
		target := setScopes(fileTarget{}, filepath.Clean(matchPath))
		// The authority matches the grant's spelling; filesystem operations use
		// the canonical path that was contained above.
		target.path = resolved
		return target
	}
	if filepath.IsAbs(requested) {
		cleaned := filepath.Clean(requested)
		resolved, err := resolveFileSymlinks(cleaned)
		if err != nil {
			return fileTarget{}, err
		}
		resolved = filepath.Clean(resolved)
		if s.host.reservedPath(resolved) {
			return fileTarget{path: resolved}, workspaceDenied("path is reserved by the host")
		}
		// A directory grant is preferred over an exact file grant. A write
		// handle needs one anyway so sibling files stay consented, and the
		// choice keeps the descriptor spelling consistent with it.
		var exactCandidate *fileGrant
		for index := range grants {
			grant := grants[index]
			if !accessOK(grant) {
				continue
			}
			covered := resolved == grant.path
			if !covered && grant.dir {
				covered = pathWithin(grant.path, resolved)
			}
			if !covered {
				continue
			}
			if grant.dir {
				return scopesFor(grant, resolved), nil
			}
			if exactCandidate == nil {
				candidate := grant
				exactCandidate = &candidate
			}
		}
		if exactCandidate != nil {
			return scopesFor(*exactCandidate, resolved), nil
		}
		return setScopes(fileTarget{}, resolved), nil
	}
	var fallback *fileTarget
	for index := range grants {
		grant := grants[index]
		if !grant.dir {
			continue
		}
		resolved, err := resolveFileSymlinks(filepath.Join(grant.path, requested))
		if err != nil {
			return fileTarget{path: grant.path}, err
		}
		resolved = filepath.Clean(resolved)
		if !pathWithin(grant.path, resolved) {
			return fileTarget{path: resolved}, workspaceDenied("path escapes the granted preopen")
		}
		if s.host.reservedPath(resolved) {
			return fileTarget{path: resolved}, workspaceDenied("path is reserved by the host")
		}
		if !accessOK(grant) {
			if fallback == nil {
				target := scopesFor(grant, resolved)
				fallback = &target
			}
			continue
		}
		return scopesFor(grant, resolved), nil
	}
	if fallback != nil {
		return *fallback, nil
	}
	return fileTarget{}, workspaceDenied("no files preopen grants the requested access")
}

// validateFileRequestPath rejects path syntax the file service never accepts.
func validateFileRequestPath(requested string) error {
	if strings.TrimSpace(requested) == "" {
		return workspaceInvalid("path must not be empty")
	}
	if strings.ContainsRune(requested, 0) {
		return workspaceInvalid("path contains a NUL byte")
	}
	if fileGlobPattern.MatchString(requested) {
		return workspaceInvalid("path contains a glob")
	}
	for _, segment := range strings.Split(strings.ReplaceAll(requested, "\\", "/"), "/") {
		if segment == ".." {
			return workspaceInvalid("path may not contain %q", "..")
		}
	}
	return nil
}

// FileOpen resolves a path through the granted preopens and returns a handle
// for range reads and writes. A relative path resolves against each preopen in
// deterministic order; an absolute path must already lie inside one.
func (s *ServiceSession) FileOpen(path, mode string) (Handle, error) {
	return s.fileOpen(path, mode, false)
}

// FileOpenExclusive is FileOpen with exclusive create. The open fails with a
// typed conflict when the path already exists.
func (s *ServiceSession) FileOpenExclusive(path, mode string) (Handle, error) {
	return s.fileOpen(path, mode, true)
}

func (s *ServiceSession) fileOpen(path, mode string, exclusive bool) (Handle, error) {
	needRead, needWrite, err := fileMode(mode)
	if err != nil {
		s.record(ServiceFiles, "open", "", domainplugin.Scope{}, ServiceCodeInvalid)
		return 0, serviceError(ServiceFiles, "open", "", domainplugin.Scope{}, err)
	}
	if exclusive && !needWrite {
		s.record(ServiceFiles, "open", "", domainplugin.Scope{}, ServiceCodeInvalid)
		return 0, serviceError(ServiceFiles, "open", "", domainplugin.Scope{},
			workspaceInvalid("exclusive create requires write access"))
	}
	// Read and write authority are resolved against their own grants: a
	// read-only file grant may sit beside a write directory grant, and each
	// scope keeps the spelling of the grant that covers it.
	var target fileTarget
	if needRead {
		readTarget, err := s.resolveFileTarget(path, true, false)
		if err != nil {
			return 0, s.recordFailure(ServiceFiles, "open", filePermission(needRead, needWrite),
				readTarget.scopeFor(true), err)
		}
		target.path = readTarget.path
		target.readScope = readTarget.readScope
	}
	if needWrite {
		writeTarget, err := s.resolveFileTarget(path, false, true)
		if err != nil {
			return 0, s.recordFailure(ServiceFiles, "open", filePermission(needRead, needWrite),
				writeTarget.scopeFor(false), err)
		}
		target.path = writeTarget.path
		target.writeScope = writeTarget.writeScope
	}
	permission := filePermission(needRead, needWrite)
	scope := target.writeScope
	if !needWrite {
		scope = target.readScope
	}
	var readGrantID, writeGrantID string
	if needRead {
		grant, grantErr := s.requireScope(ServiceFiles, "open",
			domainplugin.PermissionFilesRead, target.readScope)
		if grantErr != nil {
			return 0, grantErr
		}
		readGrantID = grant.StableID()
	}
	if needWrite {
		// The data path never prompts; an uncovered file still reports
		// consent-required with the exact descriptor so the guest can ask for
		// the directory grant that policy requires.
		if _, grantErr := s.requireScope(ServiceFiles, "open",
			domainplugin.PermissionFilesWrite, target.writeScope); grantErr != nil {
			return 0, grantErr
		}
		// A write handle may create temporary and auxiliary files beside the
		// named file. Only a directory grant proves the user consented to that
		// surrounding namespace; an exact file grant does not, so it is a
		// typed denial rather than a consent request.
		dirGrant, ok := s.coveringDirectoryGrant(domainplugin.PermissionFilesWrite, target.writeScope)
		if !ok {
			return 0, s.recordFailure(ServiceFiles, "open", permission, scope,
				workspaceDenied("write access requires a directory grant covering the file and its siblings"))
		}
		s.touchGrant(dirGrant)
		writeGrantID = dirGrant.StableID()
	}
	flags := os.O_RDONLY
	switch {
	case needRead && needWrite:
		flags = os.O_RDWR | os.O_CREATE
	case needWrite:
		flags = os.O_WRONLY | os.O_CREATE
	}
	if exclusive {
		flags |= os.O_EXCL
	}
	file, err := s.host.localFiles.OpenFile(target.path, flags, 0o600)
	if err != nil {
		return 0, s.recordFailure(ServiceFiles, "open", permission, scope, mapFileError(target.path, err))
	}
	s.mu.Lock()
	if s.files == nil {
		s.files = make(map[Handle]*localFileHandle)
	}
	if len(s.files) >= s.host.limits.FileHandles {
		s.mu.Unlock()
		_ = file.Close()
		return 0, s.recordFailure(ServiceFiles, "open", permission, scope,
			workspaceLimit("at most %d open files per plugin instance", s.host.limits.FileHandles))
	}
	if s.handles == nil {
		s.mu.Unlock()
		_ = file.Close()
		return 0, s.recordFailure(ServiceFiles, "open", permission, scope,
			fmt.Errorf("%w: handle table is not bound", ErrServiceUnavailable))
	}
	entry := &localFileHandle{
		host: s.host, file: file, path: target.path, root: filepath.Dir(target.path),
		read: needRead, write: needWrite, scope: scope,
		readScope: target.readScope, writeScope: target.writeScope,
		readGrantID: readGrantID, writeGrantID: writeGrantID,
	}
	handle, err := s.handles.Issue(entry)
	if err != nil {
		s.mu.Unlock()
		_ = file.Close()
		return 0, s.recordFailure(ServiceFiles, "open", permission, scope, err)
	}
	s.files[handle] = entry
	s.mu.Unlock()
	s.recordSuccess(ServiceFiles, "open", permission, scope)
	return handle, nil
}

// FileRead returns at most length bytes at offset. eof reports whether the
// returned range reached the end of the file. length is capped by
// ServiceLimits.FileChunkBytes so one call cannot copy an unbounded buffer.
func (s *ServiceSession) FileRead(handle Handle, offset int64, length int) ([]byte, bool, error) {
	entry, err := s.openFile(handle, true)
	if err != nil {
		return nil, false, s.recordFailure(ServiceFiles, "read",
			domainplugin.PermissionFilesRead, domainplugin.Scope{}, err)
	}
	if offset < 0 {
		return nil, false, s.recordFailure(ServiceFiles, "read",
			domainplugin.PermissionFilesRead, entry.scope, workspaceInvalid("read offset must not be negative"))
	}
	if length < 0 || length > s.host.limits.FileChunkBytes {
		return nil, false, s.recordFailure(ServiceFiles, "read",
			domainplugin.PermissionFilesRead, entry.scope,
			workspaceLimit("read length must be between 0 and %d bytes", s.host.limits.FileChunkBytes))
	}
	if _, err := s.requireScope(ServiceFiles, "read",
		domainplugin.PermissionFilesRead, entry.readScope); err != nil {
		return nil, false, err
	}
	buffer := make([]byte, length)
	n, readErr := entry.file.ReadAt(buffer, offset)
	eof := errors.Is(readErr, io.EOF)
	if readErr != nil && !eof {
		return nil, false, s.recordFailure(ServiceFiles, "read",
			domainplugin.PermissionFilesRead, entry.scope, mapFileError(entry.path, readErr))
	}
	s.recordSuccess(ServiceFiles, "read", domainplugin.PermissionFilesRead, entry.scope)
	return buffer[:n], eof, nil
}

// FileWrite writes data at offset and returns the bytes written. One call is
// capped by ServiceLimits.FileChunkBytes.
func (s *ServiceSession) FileWrite(handle Handle, offset int64, data []byte) (int, error) {
	entry, err := s.openFile(handle, false)
	if err != nil {
		return 0, s.recordFailure(ServiceFiles, "write",
			domainplugin.PermissionFilesWrite, domainplugin.Scope{}, err)
	}
	if offset < 0 {
		return 0, s.recordFailure(ServiceFiles, "write",
			domainplugin.PermissionFilesWrite, entry.scope, workspaceInvalid("write offset must not be negative"))
	}
	if len(data) > s.host.limits.FileChunkBytes {
		return 0, s.recordFailure(ServiceFiles, "write",
			domainplugin.PermissionFilesWrite, entry.scope,
			workspaceLimit("write length must not exceed %d bytes", s.host.limits.FileChunkBytes))
	}
	if _, err := s.requireScope(ServiceFiles, "write",
		domainplugin.PermissionFilesWrite, entry.writeScope); err != nil {
		return 0, err
	}
	n, writeErr := entry.file.WriteAt(data, offset)
	if writeErr != nil {
		return n, s.recordFailure(ServiceFiles, "write",
			domainplugin.PermissionFilesWrite, entry.scope, mapFileError(entry.path, writeErr))
	}
	s.recordSuccess(ServiceFiles, "write", domainplugin.PermissionFilesWrite, entry.scope)
	return n, nil
}

// FileTruncate sets the open file's length. It requires files.write.
func (s *ServiceSession) FileTruncate(handle Handle, size int64) error {
	entry, err := s.openFile(handle, false)
	if err != nil {
		return s.recordFailure(ServiceFiles, "truncate",
			domainplugin.PermissionFilesWrite, domainplugin.Scope{}, err)
	}
	if size < 0 {
		return s.recordFailure(ServiceFiles, "truncate",
			domainplugin.PermissionFilesWrite, entry.scope, workspaceInvalid("size must not be negative"))
	}
	if _, err := s.requireScope(ServiceFiles, "truncate",
		domainplugin.PermissionFilesWrite, entry.writeScope); err != nil {
		return err
	}
	if err := entry.file.Truncate(size); err != nil {
		return s.recordFailure(ServiceFiles, "truncate",
			domainplugin.PermissionFilesWrite, entry.scope, mapFileError(entry.path, err))
	}
	s.recordSuccess(ServiceFiles, "truncate", domainplugin.PermissionFilesWrite, entry.scope)
	return nil
}

// FileSync flushes the open file to stable storage. It requires files.write.
func (s *ServiceSession) FileSync(handle Handle) error {
	entry, err := s.openFile(handle, false)
	if err != nil {
		return s.recordFailure(ServiceFiles, "sync",
			domainplugin.PermissionFilesWrite, domainplugin.Scope{}, err)
	}
	if _, err := s.requireScope(ServiceFiles, "sync",
		domainplugin.PermissionFilesWrite, entry.writeScope); err != nil {
		return err
	}
	if err := entry.file.Sync(); err != nil {
		return s.recordFailure(ServiceFiles, "sync",
			domainplugin.PermissionFilesWrite, entry.scope, mapFileError(entry.path, err))
	}
	s.recordSuccess(ServiceFiles, "sync", domainplugin.PermissionFilesWrite, entry.scope)
	return nil
}

// FileStat reports one path's metadata. It requires files.read and stays
// inside the granted preopens.
func (s *ServiceSession) FileStat(path string) (FileEntry, error) {
	target, err := s.resolveFileTarget(path, true, false)
	if err != nil {
		return FileEntry{}, s.recordFailure(ServiceFiles, "stat",
			domainplugin.PermissionFilesRead, target.scopeFor(true), err)
	}
	scope := target.readScope
	if _, err := s.requireScope(ServiceFiles, "stat",
		domainplugin.PermissionFilesRead, scope); err != nil {
		return FileEntry{}, err
	}
	entry, err := s.statFileEntry(target.path)
	if err != nil {
		return FileEntry{}, s.recordFailure(ServiceFiles, "stat",
			domainplugin.PermissionFilesRead, scope, err)
	}
	s.recordSuccess(ServiceFiles, "stat", domainplugin.PermissionFilesRead, scope)
	return entry, nil
}

// FileList returns the entries of one directory. It requires files.read and
// is capped by ServiceLimits.DirectoryEntries.
func (s *ServiceSession) FileList(path string) ([]FileEntry, error) {
	target, err := s.resolveFileTarget(path, true, false)
	if err != nil {
		return nil, s.recordFailure(ServiceFiles, "list",
			domainplugin.PermissionFilesRead, target.scopeFor(true), err)
	}
	scope := target.readScope
	if _, err := s.requireScope(ServiceFiles, "list",
		domainplugin.PermissionFilesRead, scope); err != nil {
		return nil, err
	}
	entries, err := s.host.localFiles.ReadDir(target.path)
	if err != nil {
		return nil, s.recordFailure(ServiceFiles, "list",
			domainplugin.PermissionFilesRead, scope, mapFileError(target.path, err))
	}
	if len(entries) > s.host.limits.DirectoryEntries {
		return nil, s.recordFailure(ServiceFiles, "list",
			domainplugin.PermissionFilesRead, scope,
			workspaceLimit("directory has more than %d entries", s.host.limits.DirectoryEntries))
	}
	out := make([]FileEntry, 0, len(entries))
	for _, dirEntry := range entries {
		entryPath := filepath.Join(target.path, dirEntry.Name())
		if s.host.reservedPath(entryPath) {
			continue
		}
		info, infoErr := dirEntry.Info()
		if infoErr != nil {
			return nil, s.recordFailure(ServiceFiles, "list",
				domainplugin.PermissionFilesRead, scope, mapFileError(target.path, infoErr))
		}
		out = append(out, fileEntryFromInfo(entryPath, info))
	}
	s.recordSuccess(ServiceFiles, "list", domainplugin.PermissionFilesRead, scope)
	return out, nil
}

// FileRename moves a file or directory inside the granted preopens. Both
// paths must resolve under write-granted roots.
func (s *ServiceSession) FileRename(from, to string) error {
	return s.fileRename(from, to, false)
}

// FileRenameDurable is FileRename followed by a flush of both affected parent
// directories. When it returns nil the rename survives a crash as far as the
// host filesystem can guarantee it.
func (s *ServiceSession) FileRenameDurable(from, to string) error {
	return s.fileRename(from, to, true)
}

func (s *ServiceSession) fileRename(from, to string, durable bool) error {
	fromTarget, err := s.resolveFileTarget(from, false, true)
	if err != nil {
		return s.recordFailure(ServiceFiles, "rename",
			domainplugin.PermissionFilesWrite, fromTarget.scopeFor(false), err)
	}
	toTarget, err := s.resolveFileTarget(to, false, true)
	if err != nil {
		return s.recordFailure(ServiceFiles, "rename",
			domainplugin.PermissionFilesWrite, toTarget.scopeFor(false), err)
	}
	if s.host.containsReserved(fromTarget.path) || s.host.containsReserved(toTarget.path) {
		return s.recordFailure(ServiceFiles, "rename",
			domainplugin.PermissionFilesWrite, fromTarget.scopeFor(false),
			workspaceDenied("path contains a host-reserved directory"))
	}
	if _, err := s.requireScope(ServiceFiles, "rename",
		domainplugin.PermissionFilesWrite, fromTarget.writeScope); err != nil {
		return err
	}
	if !fromTarget.writeScope.Equal(toTarget.writeScope) {
		if _, err := s.requireScope(ServiceFiles, "rename",
			domainplugin.PermissionFilesWrite, toTarget.writeScope); err != nil {
			return err
		}
	}
	scope := fromTarget.writeScope
	var dirTargets []fileTarget
	if durable {
		dirTargets, err = s.fileDirectoryTargets("rename", fromTarget.path, toTarget.path)
		if err != nil {
			return err
		}
	}
	if err := s.host.localFiles.Rename(fromTarget.path, toTarget.path); err != nil {
		return s.recordFailure(ServiceFiles, "rename",
			domainplugin.PermissionFilesWrite, scope, mapFileError(fromTarget.path, err))
	}
	if durable {
		if err := s.syncDirectoryTargets("rename", dirTargets); err != nil {
			return err
		}
	}
	s.recordSuccess(ServiceFiles, "rename", domainplugin.PermissionFilesWrite, scope)
	return nil
}

// FileUnlink removes one file. It requires files.write and refuses
// directories; removing a tree is not part of the file service.
func (s *ServiceSession) FileUnlink(path string) error {
	return s.fileUnlink(path, false)
}

// FileUnlinkDurable is FileUnlink followed by a flush of the parent directory.
// When it returns nil the removal survives a crash as far as the host
// filesystem can guarantee it.
func (s *ServiceSession) FileUnlinkDurable(path string) error {
	return s.fileUnlink(path, true)
}

func (s *ServiceSession) fileUnlink(path string, durable bool) error {
	target, err := s.resolveFileTarget(path, false, true)
	if err != nil {
		return s.recordFailure(ServiceFiles, "unlink",
			domainplugin.PermissionFilesWrite, target.scopeFor(false), err)
	}
	scope := target.writeScope
	if _, err := s.requireScope(ServiceFiles, "unlink",
		domainplugin.PermissionFilesWrite, scope); err != nil {
		return err
	}
	var dirTargets []fileTarget
	if durable {
		dirTargets, err = s.fileDirectoryTargets("unlink", target.path)
		if err != nil {
			return err
		}
	}
	info, err := s.host.localFiles.Stat(target.path)
	if err != nil {
		return s.recordFailure(ServiceFiles, "unlink",
			domainplugin.PermissionFilesWrite, scope, mapFileError(target.path, err))
	}
	if info.IsDir() {
		return s.recordFailure(ServiceFiles, "unlink",
			domainplugin.PermissionFilesWrite, scope, workspaceInvalid("unlink requires a file"))
	}
	if err := s.host.localFiles.Remove(target.path); err != nil {
		return s.recordFailure(ServiceFiles, "unlink",
			domainplugin.PermissionFilesWrite, scope, mapFileError(target.path, err))
	}
	if durable {
		if err := s.syncDirectoryTargets("unlink", dirTargets); err != nil {
			return err
		}
	}
	s.recordSuccess(ServiceFiles, "unlink", domainplugin.PermissionFilesWrite, scope)
	return nil
}

// FileSyncDir flushes one granted directory's entries to stable storage. It
// requires files.write because a directory flush exists to make a namespace
// mutation durable.
func (s *ServiceSession) FileSyncDir(path string) error {
	target, err := s.resolveFileTarget(path, false, true)
	if err != nil {
		return s.recordFailure(ServiceFiles, "sync_dir",
			domainplugin.PermissionFilesWrite, target.scopeFor(false), err)
	}
	scope := target.writeScope
	if _, err := s.requireScope(ServiceFiles, "sync_dir",
		domainplugin.PermissionFilesWrite, scope); err != nil {
		return err
	}
	if err := s.syncDirectoryTargets("sync_dir", []fileTarget{target}); err != nil {
		return err
	}
	s.recordSuccess(ServiceFiles, "sync_dir", domainplugin.PermissionFilesWrite, scope)
	return nil
}

// fileDirectoryTargets resolves and authorizes the parent directories of a
// durable mutation before the mutation happens. An uncovered directory fails
// the call without changing the namespace.
func (s *ServiceSession) fileDirectoryTargets(method string, paths ...string) ([]fileTarget, error) {
	seen := make(map[string]struct{}, len(paths))
	out := make([]fileTarget, 0, len(paths))
	for _, path := range paths {
		directory := filepath.Dir(path)
		if _, ok := seen[directory]; ok {
			continue
		}
		seen[directory] = struct{}{}
		target, err := s.resolveFileTarget(directory, false, true)
		if err != nil {
			return nil, s.recordFailure(ServiceFiles, method,
				domainplugin.PermissionFilesWrite, target.scopeFor(false), err)
		}
		if _, err := s.requireScope(ServiceFiles, method,
			domainplugin.PermissionFilesWrite, target.writeScope); err != nil {
			return nil, err
		}
		out = append(out, target)
	}
	return out, nil
}

// syncDirectoryTargets flushes already-authorized directories in order.
func (s *ServiceSession) syncDirectoryTargets(method string, targets []fileTarget) error {
	for _, target := range targets {
		if err := s.host.localFiles.SyncDir(target.path); err != nil {
			return s.recordFailure(ServiceFiles, method, domainplugin.PermissionFilesWrite,
				target.writeScope, mapFileError(target.path, err))
		}
	}
	return nil
}

// FileClose releases one open handle and every advisory lock it holds.
func (s *ServiceSession) FileClose(handle Handle) error {
	if s == nil {
		return serviceError(ServiceFiles, "close", "", domainplugin.Scope{},
			fmt.Errorf("%w: service session is nil", ErrServiceUnavailable))
	}
	s.mu.Lock()
	entry, ok := s.files[handle]
	var handles *HandleTable
	if ok {
		delete(s.files, handle)
		handles = s.handles
	}
	s.mu.Unlock()
	if !ok {
		return s.recordFailure(ServiceFiles, "close", "", domainplugin.Scope{},
			workspaceInvalid("handle is not an open file"))
	}
	if handles != nil {
		_ = handles.Release(handle)
	}
	entry.close()
	s.recordSuccess(ServiceFiles, "close", "", domainplugin.Scope{})
	return nil
}

// FileLock acquires a whole-file advisory lock on an open file. A shared lock
// needs files.read; an exclusive lock needs files.write.
func (s *ServiceSession) FileLock(handle Handle, exclusive bool) error {
	return s.FileLockRange(handle, exclusive, 0, 0)
}

// FileLockRange acquires one advisory byte-range lock on an open file. A
// shared lock needs files.read; an exclusive lock needs files.write. Length
// zero means to the end of the file. Re-locking the same range by the same
// handle is idempotent and may upgrade shared to exclusive; an incompatible
// holder yields a typed conflict.
func (s *ServiceSession) FileLockRange(handle Handle, exclusive bool,
	offset, length int64) error {
	entry, err := s.openFile(handle, !exclusive)
	if err != nil {
		return s.recordFailure(ServiceFiles, "lock",
			lockPermission(exclusive), domainplugin.Scope{}, err)
	}
	permission := lockPermission(exclusive)
	scope := entry.writeScope
	if !exclusive {
		scope = entry.readScope
	}
	if _, err := s.requireScope(ServiceFiles, "lock", permission, scope); err != nil {
		return err
	}
	if err := s.host.fileLocks.lockRange(entry, exclusive, offset, length); err != nil {
		return s.recordFailure(ServiceFiles, "lock", permission, scope, err)
	}
	s.recordSuccess(ServiceFiles, "lock", permission, scope)
	return nil
}

// FileUnlock releases every advisory lock held by the handle.
func (s *ServiceSession) FileUnlock(handle Handle) error {
	entry, err := s.fileHandle(handle)
	if err != nil {
		return s.recordFailure(ServiceFiles, "unlock", "", domainplugin.Scope{}, err)
	}
	s.host.fileLocks.unlock(entry)
	s.recordSuccess(ServiceFiles, "unlock", "", entry.scope)
	return nil
}

// FileUnlockRange releases every lock the handle holds on one byte range.
// Unlocking needs only a live handle: dropping a lock never widens access.
func (s *ServiceSession) FileUnlockRange(handle Handle, offset, length int64) error {
	entry, err := s.fileHandle(handle)
	if err != nil {
		return s.recordFailure(ServiceFiles, "unlock_range", "", domainplugin.Scope{}, err)
	}
	if offset < 0 || length < 0 {
		return s.recordFailure(ServiceFiles, "unlock_range", "", entry.scope,
			workspaceInvalid("lock offset and length must not be negative"))
	}
	s.host.fileLocks.unlockRange(entry, offset, length)
	s.recordSuccess(ServiceFiles, "unlock_range", "", entry.scope)
	return nil
}

// fileHandle resolves an issued handle without checking its access class.
func (s *ServiceSession) fileHandle(handle Handle) (*localFileHandle, error) {
	if s == nil {
		return nil, workspaceInvalid("service session is closed")
	}
	s.mu.Lock()
	entry, ok := s.files[handle]
	s.mu.Unlock()
	if !ok {
		return nil, workspaceInvalid("handle is not an open file")
	}
	return entry, nil
}

// openFile resolves an issued handle and checks the handle's access class.
func (s *ServiceSession) openFile(handle Handle, read bool) (*localFileHandle, error) {
	entry, err := s.fileHandle(handle)
	if err != nil {
		return nil, err
	}
	if read && !entry.read {
		return nil, workspaceDenied("the file handle is not open for reading")
	}
	if !read && !entry.write {
		return nil, workspaceDenied("the file handle is not open for writing")
	}
	return entry, nil
}

func fileMode(mode string) (read, write bool, err error) {
	switch mode {
	case FileModeRead:
		return true, false, nil
	case FileModeWrite:
		return false, true, nil
	case FileModeReadWrite:
		return true, true, nil
	default:
		return false, false, workspaceInvalid("file mode must be read, write, or read-write")
	}
}

func filePermission(read, write bool) domainplugin.Permission {
	if write {
		return domainplugin.PermissionFilesWrite
	}
	if read {
		return domainplugin.PermissionFilesRead
	}
	return ""
}

func lockPermission(exclusive bool) domainplugin.Permission {
	if exclusive {
		return domainplugin.PermissionFilesWrite
	}
	return domainplugin.PermissionFilesRead
}

var fileGlobPattern = regexp.MustCompile(`[*?\[\]{}]`)

// resolveFileSymlinks canonicalizes the longest existing ancestor and appends
// the missing components. A dangling symlink is refused: opening through it
// would follow a target outside the preopen once the target appears.
func resolveFileSymlinks(path string) (string, error) {
	clean := filepath.Clean(path)
	current := clean
	var missing []string
	for {
		resolved, err := filepath.EvalSymlinks(current)
		if err == nil {
			for i := len(missing) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, missing[i])
			}
			return filepath.Clean(resolved), nil
		}
		info, lstatErr := os.Lstat(current)
		if lstatErr == nil && info.Mode()&os.ModeSymlink != 0 {
			return "", workspaceDenied("path contains an unresolved symlink")
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", workspaceInvalid("path cannot be resolved")
		}
		missing = append(missing, filepath.Base(current))
		current = parent
	}
}

// pathWithin reports whether path is root or a descendant of root. Both
// arguments are absolute and cleaned.
// canonicalReservedPaths resolves the host-reserved directories once at
// construction. A missing directory is still reserved: the host creates the
// audit directory lazily, and a plugin must not win that race.
func canonicalReservedPaths(paths []string) []string {
	seen := make(map[string]struct{}, len(paths))
	out := make([]string, 0, len(paths))
	for _, raw := range paths {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		absolute, err := filepath.Abs(raw)
		if err != nil {
			continue
		}
		resolved, err := resolveFileSymlinks(absolute)
		if err != nil {
			resolved = filepath.Clean(absolute)
		}
		if _, ok := seen[resolved]; ok {
			continue
		}
		seen[resolved] = struct{}{}
		out = append(out, resolved)
	}
	sort.Strings(out)
	return out
}

// reservedPath reports whether target is the host-reserved directory or lies
// inside it. No file operation may reach such a path, even through a grant.
func (h *HostServices) reservedPath(target string) bool {
	if h == nil {
		return false
	}
	for _, root := range h.reserved {
		if pathWithin(root, target) {
			return true
		}
	}
	return false
}

// containsReserved reports whether target is the host-reserved directory or
// one of its ancestors. Renaming an ancestor would move the reserved subtree,
// so that operation is denied even though the target itself is reachable.
func (h *HostServices) containsReserved(target string) bool {
	if h == nil {
		return false
	}
	for _, root := range h.reserved {
		if pathWithin(target, root) {
			return true
		}
	}
	return false
}

func pathWithin(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (s *ServiceSession) statFileEntry(path string) (FileEntry, error) {
	info, err := s.host.localFiles.Stat(path)
	if err != nil {
		return FileEntry{}, mapFileError(path, err)
	}
	return fileEntryFromInfo(path, info), nil
}

func fileEntryFromInfo(path string, info os.FileInfo) FileEntry {
	return FileEntry{
		Name:     info.Name(),
		Path:     path,
		Dir:      info.IsDir(),
		Size:     info.Size(),
		Mode:     uint32(info.Mode().Perm()),
		Modified: info.ModTime().UTC(),
		Change:   fileChangeTime(info),
	}
}

// mapFileError maps a filesystem failure to the closed service codes without
// disclosing host paths in the message.
func mapFileError(path string, err error) error {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return workspaceNotFound("path does not exist")
	case errors.Is(err, os.ErrExist):
		return workspaceConflict("path already exists")
	case errors.Is(err, os.ErrPermission):
		return workspaceDenied("host denied access to the path")
	default:
		return &workspaceFailure{Code: ServiceCodeFault,
			Problem: "filesystem operation failed", Cause: err}
	}
}
