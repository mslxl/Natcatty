package plugin

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sync"
	"time"

	domainplugin "github.com/mslxl/natcatty/domain/plugin"
	domainpluginabi "github.com/mslxl/natcatty/domain/plugin/abi"
)

// Service names and stable method ids come from the generated IDL. The
// application aliases them so host-service call sites do not repeat strings.
const (
	ServiceStorage       = domainpluginabi.ServiceStorage
	ServiceClipboard     = domainpluginabi.ServiceClipboard
	ServiceNotifications = domainpluginabi.ServiceNotifications
	ServiceEvents        = domainpluginabi.ServiceEvents
	ServiceSettings      = domainpluginabi.ServiceSettings
	ServiceSystemPanel   = domainpluginabi.ServiceSystempanel
	ServiceUI            = domainpluginabi.ServiceUi
	ServiceFiles         = domainpluginabi.ServiceFiles
	ServiceHosts         = domainpluginabi.ServiceHosts
	ServiceHostsProcess  = domainpluginabi.ServiceHostsProcess
	ServiceSessions      = domainpluginabi.ServiceSessions
	ServiceTerminal      = domainpluginabi.ServiceTerminal
	// ServiceScheduler is the host-initiated timer-job surface. A job is one
	// declared plugin command plus opaque payload; the host assigns no meaning.
	ServiceScheduler = domainpluginabi.ServiceScheduler
	// ServiceServices is the cross-plugin broker host module.
	ServiceServices = domainpluginabi.ServiceServices
	// External access services. The host brokers every socket, authentication
	// flow, trust decision, and secret lease; the guest never owns transport.
	ServiceNetwork = domainpluginabi.ServiceNetwork
	ServiceAuth    = domainpluginabi.ServiceAuth
	ServiceTrust   = domainpluginabi.ServiceTrust
	ServiceVault   = domainpluginabi.ServiceVault
	// ServiceDataProfiles is the owner-scoped data-profile service. It stores
	// generic profile records and hands out secret leases; it has no query,
	// execution, metadata, or planning operation.
	ServiceDataProfiles = domainpluginabi.ServiceDataProfiles
)

// Usage: response codes. The closed service-level vocabulary from the
// host-service contract; fault reports an unexpected host-side failure that is
// neither a caller error nor a quota. consent-required reports a data-path call
// whose resource has no covering grant yet; the caller must use a
// pre-authorization method, and the data path never prompts.
const (
	ServiceCodeOK              = "ok"
	ServiceCodeDenied          = "denied"
	ServiceCodeNotFound        = "not-found"
	ServiceCodeConflict        = "conflict"
	ServiceCodeInvalid         = "invalid"
	ServiceCodeLimit           = "limit"
	ServiceCodeFault           = "fault"
	ServiceCodeConsentRequired = "consent-required"
)

// ServiceError is a typed host-service failure. Every denial is a
// ServiceError with Code denied, so a guest or a first-party caller can tell
// a permission decision from an empty result or a silent no-op.
type ServiceError struct {
	Service    string
	Method     string
	Code       string
	Permission domainplugin.Permission
	Scope      domainplugin.Scope
	Message    string
	Cause      error
}

func (e *ServiceError) Error() string {
	where := e.Service + "." + e.Method
	if e.Code != "" {
		where += ": " + e.Code
	}
	if e.Message != "" {
		where += ": " + e.Message
	}
	return "plugin service " + where
}

// Unwrap preserves the authority sentinels (ErrPermissionNotGranted,
// ErrScopeRequired, ErrScopeDenied) and quota errors.
func (e *ServiceError) Unwrap() error { return e.Cause }

// IsDenied reports whether err is a typed denial.
func IsDenied(err error) bool {
	var service *ServiceError
	return errors.As(err, &service) && service.Code == ServiceCodeDenied
}

// IsConsentRequired reports whether err is the typed data-path status for a
// resource that has no covering grant yet. The caller answers it by invoking
// the matching pre-authorization method, not by retrying the data path.
func IsConsentRequired(err error) bool {
	var service *ServiceError
	return errors.As(err, &service) && service.Code == ServiceCodeConsentRequired
}

// ServiceUnavailableError reports a service whose host port was not wired.
// It is a host configuration failure, not a permission decision.
var ErrServiceUnavailable = errors.New("plugin service: host port is not configured")

// ErrSettingsGeneration reports that the persisted settings generation could
// not be read or written. A corrupt generation is fail-closed: the host never
// lowers or overwrites the stored value and never emits a settings.changed
// event claiming a save that did not commit.
var ErrSettingsGeneration = errors.New("plugin settings generation is unavailable")

// ServiceLimits bounds one host-service surface. A non-positive field means
// the contract default.
type ServiceLimits struct {
	// EventQueueDepth is the bounded queue size per subscription and event
	// type. Overflow drops the oldest event of that type and emits a gap.
	EventQueueDepth int
	// NotificationRate is the number of notifications one plugin may post
	// per NotificationWindow.
	NotificationRate int
	// NotificationWindow is the fixed rate-limit and deduplication window.
	NotificationWindow time.Duration
	// StorageValueBytes is the per-value storage quota.
	StorageValueBytes int
	// StoragePluginBytes is the per-plugin storage quota.
	StoragePluginBytes int64
	// FileHandles is the number of local file handles one fiber may hold open.
	FileHandles int
	// FileChunkBytes is the maximum bytes returned by one local or remote
	// range read, and the maximum bytes accepted by one range write.
	FileChunkBytes int
	// DirectoryEntries is the maximum entries one list call returns.
	DirectoryEntries int
	// TerminalObservations is the number of live terminal taps one fiber may
	// hold.
	TerminalObservations int
	// TerminalQueueBytes is the bounded lossy buffer behind one terminal tap.
	// When it overflows the oldest output is dropped and counted.
	TerminalQueueBytes int

	// NetworkConnections is the number of live external connections one
	// fiber may hold.
	NetworkConnections int
	// NetworkChunkBytes is the largest payload one network read or write call
	// accepts or returns.
	NetworkChunkBytes int
	// NetworkCreditBytes is the per-direction credit window reported to the
	// guest.
	NetworkCreditBytes int
	// NetworkDialTimeout caps one external dial. A guest may request a
	// shorter timeout; it can never extend this value.
	NetworkDialTimeout time.Duration
	// NetworkIdleTimeout closes an external connection that has had no
	// traffic for this long. It is enforced lazily before the next operation.
	NetworkIdleTimeout time.Duration
	// AuthChallenges is the number of live host-owned authentication flows
	// one fiber may hold.
	AuthChallenges int
	// SecretLeases is the number of live vault leases one fiber may hold.
	SecretLeases int
	// SecretLeaseTTL is the default and maximum lifetime of one vault lease.
	SecretLeaseTTL time.Duration
	// SecretValueBytes is the largest guest-deliverable secret one lease may
	// return.
	SecretValueBytes int
	// TrustConfirmTimeout bounds one host trust-confirmation prompt. It is
	// separate from the guest compute deadline because the host user, not the
	// plugin, decides how long the review takes.
	TrustConfirmTimeout time.Duration
	// ConsentTimeout bounds one host-rendered grant consent or picker prompt. A
	// consent timeout is a denial; a picker timeout is a cancelled pick.
	ConsentTimeout time.Duration

	// ProcessConcurrency is the number of live remote processes one plugin may
	// hold at once.
	ProcessConcurrency int
	// ProcessHostConcurrency is the number of live remote processes one plugin
	// may hold on one exact Host.
	ProcessHostConcurrency int
	// ProcessUploadBytes is the largest plugin-package asset one upload may
	// stream to a Host.
	ProcessUploadBytes int64
	// ProcessCacheBytes is the per-plugin quota for uploaded artifacts that are
	// still cached for launch.
	ProcessCacheBytes int64
	// ProcessChunkBytes is the largest stdin write or stdout/stderr read one
	// call may carry.
	ProcessChunkBytes int
	// ProcessOutputBytes is the bounded retained stdout and stderr of one
	// process. Output past it terminates the process.
	ProcessOutputBytes int
	// ProcessTimeout is the hard lifetime bound of one remote process.
	ProcessTimeout time.Duration
	// ProcessIdleTimeout terminates a remote process that has had no stdin,
	// stdout, or stderr activity for this long.
	ProcessIdleTimeout time.Duration
	// ProcessEnvironmentAllowlist names the environment variables a launch may
	// set. A variable not named here is refused.
	ProcessEnvironmentAllowlist []string

	// SchedulerJobs is the number of persisted timer jobs one plugin may
	// register.
	SchedulerJobs int
	// SchedulerPayloadBytes is the largest opaque job payload one registration
	// may carry.
	SchedulerPayloadBytes int
	// SchedulerMinInterval is the shortest interval between scheduled runs.
	SchedulerMinInterval time.Duration
	// SchedulerCatchUpLimit bounds the catch-up dispatches one job may run for
	// missed occurrences.
	SchedulerCatchUpLimit int
}

// DefaultServiceLimits returns the contract defaults.
func DefaultServiceLimits() ServiceLimits {
	return ServiceLimits{
		EventQueueDepth:        MaxQueueDepth,
		NotificationRate:       5,
		NotificationWindow:     time.Minute,
		StorageValueBytes:      1 << 20,
		StoragePluginBytes:     32 << 20,
		FileHandles:            32,
		FileChunkBytes:         1 << 20,
		DirectoryEntries:       4096,
		TerminalObservations:   8,
		TerminalQueueBytes:     64 << 10,
		NetworkConnections:     DefaultNetworkConnections,
		NetworkChunkBytes:      StreamChunkSize,
		NetworkCreditBytes:     StreamInitialWindow,
		NetworkDialTimeout:     DefaultNetworkDialTimeout,
		NetworkIdleTimeout:     DefaultNetworkIdleTimeout,
		AuthChallenges:         DefaultAuthChallenges,
		SecretLeases:           DefaultSecretLeases,
		SecretLeaseTTL:         DefaultSecretLeaseTTL,
		SecretValueBytes:       DefaultSecretValueBytes,
		TrustConfirmTimeout:    DefaultTrustConfirmTimeout,
		ConsentTimeout:         DefaultConsentTimeout,
		ProcessConcurrency:     DefaultProcessConcurrency,
		ProcessHostConcurrency: DefaultProcessHostConcurrency,
		ProcessUploadBytes:     DefaultProcessUploadBytes,
		ProcessCacheBytes:      DefaultProcessCacheBytes,
		ProcessChunkBytes:      DefaultProcessChunkBytes,
		ProcessOutputBytes:     DefaultProcessOutputBytes,
		ProcessTimeout:         DefaultProcessTimeout,
		ProcessIdleTimeout:     DefaultProcessIdleTimeout,
		ProcessEnvironmentAllowlist: append([]string(nil),
			DefaultProcessEnvironmentAllowlist...),
		SchedulerJobs:         DefaultSchedulerJobs,
		SchedulerPayloadBytes: DefaultSchedulerPayloadBytes,
		SchedulerMinInterval:  DefaultSchedulerMinInterval,
		SchedulerCatchUpLimit: DefaultSchedulerCatchUpLimit,
	}
}

// normalize replaces non-positive fields with the contract defaults.
func (l ServiceLimits) normalize() ServiceLimits {
	defaults := DefaultServiceLimits()
	if l.EventQueueDepth <= 0 {
		l.EventQueueDepth = defaults.EventQueueDepth
	}
	if l.NotificationRate <= 0 {
		l.NotificationRate = defaults.NotificationRate
	}
	if l.NotificationWindow <= 0 {
		l.NotificationWindow = defaults.NotificationWindow
	}
	if l.StorageValueBytes <= 0 {
		l.StorageValueBytes = defaults.StorageValueBytes
	}
	if l.StoragePluginBytes <= 0 {
		l.StoragePluginBytes = defaults.StoragePluginBytes
	}
	if l.FileHandles <= 0 {
		l.FileHandles = defaults.FileHandles
	}
	if l.FileChunkBytes <= 0 {
		l.FileChunkBytes = defaults.FileChunkBytes
	}
	if l.DirectoryEntries <= 0 {
		l.DirectoryEntries = defaults.DirectoryEntries
	}
	if l.TerminalObservations <= 0 {
		l.TerminalObservations = defaults.TerminalObservations
	}
	if l.TerminalQueueBytes <= 0 {
		l.TerminalQueueBytes = defaults.TerminalQueueBytes
	}
	if l.NetworkConnections <= 0 {
		l.NetworkConnections = defaults.NetworkConnections
	}
	if l.NetworkChunkBytes <= 0 {
		l.NetworkChunkBytes = defaults.NetworkChunkBytes
	}
	if l.NetworkCreditBytes <= 0 {
		l.NetworkCreditBytes = defaults.NetworkCreditBytes
	}
	if l.NetworkDialTimeout <= 0 {
		l.NetworkDialTimeout = defaults.NetworkDialTimeout
	}
	if l.NetworkIdleTimeout <= 0 {
		l.NetworkIdleTimeout = defaults.NetworkIdleTimeout
	}
	if l.AuthChallenges <= 0 {
		l.AuthChallenges = defaults.AuthChallenges
	}
	if l.SecretLeases <= 0 {
		l.SecretLeases = defaults.SecretLeases
	}
	if l.SecretLeaseTTL <= 0 {
		l.SecretLeaseTTL = defaults.SecretLeaseTTL
	}
	if l.SecretValueBytes <= 0 {
		l.SecretValueBytes = defaults.SecretValueBytes
	}
	if l.TrustConfirmTimeout <= 0 {
		l.TrustConfirmTimeout = defaults.TrustConfirmTimeout
	}
	if l.ConsentTimeout <= 0 {
		l.ConsentTimeout = defaults.ConsentTimeout
	}
	if l.ProcessConcurrency <= 0 {
		l.ProcessConcurrency = defaults.ProcessConcurrency
	}
	if l.ProcessHostConcurrency <= 0 {
		l.ProcessHostConcurrency = defaults.ProcessHostConcurrency
	}
	if l.ProcessUploadBytes <= 0 {
		l.ProcessUploadBytes = defaults.ProcessUploadBytes
	}
	if l.ProcessCacheBytes <= 0 {
		l.ProcessCacheBytes = defaults.ProcessCacheBytes
	}
	if l.ProcessChunkBytes <= 0 {
		l.ProcessChunkBytes = defaults.ProcessChunkBytes
	}
	if l.ProcessOutputBytes <= 0 {
		l.ProcessOutputBytes = defaults.ProcessOutputBytes
	}
	if l.ProcessTimeout <= 0 {
		l.ProcessTimeout = defaults.ProcessTimeout
	}
	if l.ProcessIdleTimeout <= 0 {
		l.ProcessIdleTimeout = defaults.ProcessIdleTimeout
	}
	if len(l.ProcessEnvironmentAllowlist) == 0 {
		l.ProcessEnvironmentAllowlist = defaults.ProcessEnvironmentAllowlist
	}
	if l.SchedulerJobs <= 0 {
		l.SchedulerJobs = defaults.SchedulerJobs
	}
	if l.SchedulerPayloadBytes <= 0 {
		l.SchedulerPayloadBytes = defaults.SchedulerPayloadBytes
	}
	if l.SchedulerMinInterval <= 0 {
		l.SchedulerMinInterval = defaults.SchedulerMinInterval
	}
	if l.SchedulerCatchUpLimit <= 0 {
		l.SchedulerCatchUpLimit = defaults.SchedulerCatchUpLimit
	}
	return l
}

// ServiceDeps wires the consumer-owned host-service ports and the shared
// authority and audit surfaces. A nil clipboard, notification sink, host
// settings, workspace, or terminal port makes that service return a typed
// unavailable error; nil storage root keeps the KV in memory for tests.
type ServiceDeps struct {
	Authority     *Authority
	Audit         AuditSink
	Now           func() time.Time
	DataDir       func(pluginID string) string
	Clipboard     Clipboard
	Notifications NotificationSink
	HostSettings  HostSettings
	Panel         *SystemPanel
	Hosts         HostCatalog
	Sessions      SessionCatalog
	Terminal      TerminalCatalog
	RemoteFiles   RemoteFiles
	// RemoteProcess is the exact-Host remote execution port. A nil port makes
	// hosts_process upload and launch return a typed unavailable error.
	RemoteProcess RemoteProcess
	// Scheduler is the host-initiated job scheduler. A nil scheduler makes the
	// scheduler service unavailable.
	Scheduler *Scheduler
	// LocalFiles is the local filesystem transport for the files service. A
	// nil port uses the production OS implementation; tests substitute a
	// fault-injecting transport for short I/O, EIO, fsync failure, and
	// write/fsync/rename ordering.
	LocalFiles LocalFileSystem
	// External access ports. A nil Network, Auth, or Vault port makes the
	// corresponding service return a typed unavailable error. A nil TrustPins
	// keeps an in-memory, process-local pin store; a nil TrustConfirmer
	// leaves unknown material untrusted.
	Network        NetworkBroker
	TrustPins      TrustPinStore
	TrustConfirmer TrustConfirmer
	Auth           AuthBroker
	Vault          VaultFieldSource
	// DataProfiles is the owner-scoped data-profile port. A nil port makes
	// every data_profiles service call return a typed unavailable error.
	DataProfiles DataProfileService
	// Consent is the host-rendered grant consent surface. When it is nil,
	// data-path calls without a covering grant keep the legacy typed denial
	// instead of reporting consent-required, and pre-authorization methods
	// report that no consent surface is available.
	Consent domainplugin.ConsentPrompter
	// Picker is the host-rendered exact-resource picker. When it is nil, picker
	// methods return a typed unavailable error.
	Picker domainplugin.ResourcePicker
	// Grants persists allow-always runtime grants. A nil store keeps grants for
	// the life of the process only.
	Grants GrantStore
	// Generations persists each plugin's monotonic settings generation. A nil
	// store keeps the generation for the life of the process only.
	Generations SettingsGenerationStore
	Limits      ServiceLimits
	// ReservedPaths are host filesystem paths that remain inaccessible even
	// when a granted file root contains them. The composition root names the
	// append-only audit directory here.
	ReservedPaths []string
	// Webview is the platform page port. A nil port leaves every plugin
	// webview unavailable; the security boundary is still owned here.
	Webview WebviewPort
	// WebviewDevTools enables the page inspector. The app sets it only in
	// development mode; production always keeps it off.
	WebviewDevTools bool
	// Locale is the host locale at startup. The empty value means "en".
	Locale string
	// Theme is the host-owned appearance passed to sandboxed pages and their
	// native environment. SetTheme updates it without reloading a plugin.
	Theme WebviewTheme
	// LocaleFormatter writes numbers, dates, and relative times, selects CLDR
	// plural categories, and reports writing direction for plugin text. Nil
	// keeps the language-neutral defaults.
	LocaleFormatter LocaleFormatter
	// ViewHost is the shell port that opens and controls View Instances. A nil
	// port makes ui.open_view, ui.restore, ui.close, and ui.focus unavailable.
	ViewHost ViewHost
}

// HostServices owns the host-side implementation of the baseline services.
// It is safe for concurrent use. One ServiceSession is opened per fiber and
// closed when the fiber unloads, traps, or is recycled.
type HostServices struct {
	authority         *Authority
	audit             AuditSink
	now               func() time.Time
	storage           *PrivateStorage
	clipboard         Clipboard
	notifications     *NotificationService
	notificationsSink NotificationSink
	bus               *eventBus
	hostSettings      HostSettings
	panel             *SystemPanel
	hostCatalog       HostCatalog
	sessionCatalog    SessionCatalog
	terminalCatalog   TerminalCatalog
	remoteFiles       RemoteFiles
	remoteProcess     RemoteProcess
	scheduler         *Scheduler
	localFiles        LocalFileSystem
	fileLocks         *fileLockRegistry
	reserved          []string
	network           NetworkBroker
	trustPins         TrustPinStore
	trustConfirmer    TrustConfirmer
	auth              AuthBroker
	vault             VaultFieldSource
	dataProfiles      DataProfileService
	consent           domainplugin.ConsentPrompter
	picker            domainplugin.ResourcePicker
	grantStore        GrantStore
	generationStore   SettingsGenerationStore
	webview           WebviewPort
	webviewDevTools   bool
	viewHost          ViewHost
	limits            ServiceLimits

	localeMu          sync.RWMutex
	locale            string
	formatter         LocaleFormatter
	catalogGeneration uint64
	themeMu           sync.RWMutex
	theme             WebviewTheme

	missingMu sync.Mutex
	missing   map[domainplugin.FiberID]map[string]uint64

	// processMu guards the per-plugin upload cache and the settings generation
	// counters. Both outlive one service session but never the plugin.
	processMu        sync.Mutex
	artifacts        map[string][]*cachedArtifact
	orphanArtifacts  []*cachedArtifact
	generation       map[string]uint64
	generationLoaded map[string]bool

	mu       sync.Mutex
	sessions map[domainplugin.FiberID]*ServiceSession
	closed   bool
}

// NewHostServices returns the baseline services over the supplied ports.
func NewHostServices(deps ServiceDeps) *HostServices {
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	audit := deps.Audit
	if audit == nil {
		audit = NopAudit{}
	}
	limits := deps.Limits.normalize()
	pins := deps.TrustPins
	if pins == nil {
		// Trust stays fail-closed without persistence: every unknown material
		// asks the confirmer again, and a nil confirmer leaves it unknown.
		pins = &MemoryTrustPinStore{}
	}
	localFiles := deps.LocalFiles
	if localFiles == nil {
		localFiles = OSLocalFileSystem()
	}
	h := &HostServices{
		authority:         deps.Authority,
		audit:             audit,
		now:               now,
		storage:           NewPrivateStorage(deps.DataDir, limits.StorageValueBytes, limits.StoragePluginBytes),
		clipboard:         deps.Clipboard,
		notificationsSink: deps.Notifications,
		hostSettings:      deps.HostSettings,
		panel:             deps.Panel,
		hostCatalog:       deps.Hosts,
		sessionCatalog:    deps.Sessions,
		terminalCatalog:   deps.Terminal,
		remoteFiles:       deps.RemoteFiles,
		remoteProcess:     deps.RemoteProcess,
		scheduler:         deps.Scheduler,
		localFiles:        localFiles,
		fileLocks:         newFileLockRegistry(),
		reserved:          canonicalReservedPaths(deps.ReservedPaths),
		network:           deps.Network,
		trustPins:         pins,
		trustConfirmer:    deps.TrustConfirmer,
		auth:              deps.Auth,
		vault:             deps.Vault,
		dataProfiles:      deps.DataProfiles,
		consent:           deps.Consent,
		picker:            deps.Picker,
		grantStore:        deps.Grants,
		generationStore:   deps.Generations,
		webview:           deps.Webview,
		webviewDevTools:   deps.WebviewDevTools,
		viewHost:          deps.ViewHost,
		limits:            limits,
		locale:            normalizeLocale(deps.Locale),
		theme:             deps.Theme,
		formatter:         deps.LocaleFormatter,
		catalogGeneration: 1,
		missing:           make(map[domainplugin.FiberID]map[string]uint64),
		artifacts:         make(map[string][]*cachedArtifact),
		generation:        make(map[string]uint64),
		generationLoaded:  make(map[string]bool),
		sessions:          make(map[domainplugin.FiberID]*ServiceSession),
		bus:               newEventBus(limits.EventQueueDepth),
	}
	if h.formatter == nil {
		h.formatter = defaultLocaleFormatter{}
	}
	h.notifications = newNotificationService(h)
	// An authority epoch change revokes every stateful handle issued under
	// the old epoch. Event subscriptions keep queued events, so they must be
	// destroyed here rather than only failing the next permission check.
	if deps.Authority != nil {
		deps.Authority.SetEpochHook(h.invalidateSubject)
		deps.Authority.SetGrantRevokedHook(h.invalidateGrant)
	}
	return h
}

// invalidateSubject destroys every stateful handle owned by subject. It runs
// after the authority epoch advances, so a re-granted permission never revives
// an old subscription or delivers its pre-revocation queue.
func (h *HostServices) invalidateSubject(subject AuthoritySubject) {
	if h == nil {
		return
	}
	h.mu.Lock()
	sessions := make([]*ServiceSession, 0, len(h.sessions))
	for _, session := range h.sessions {
		if session.subject == subject {
			sessions = append(sessions, session)
		}
	}
	h.mu.Unlock()
	for _, session := range sessions {
		session.revokeHandles()
		// A revoked epoch also ends the plugin's remote artifacts through the
		// exact Host recorded at upload. The cleanup is bounded and queues a
		// failed removal for a later retry.
		cleanupCtx, cancel := context.WithTimeout(context.Background(),
			processArtifactCleanupTimeout)
		h.releaseArtifacts(cleanupCtx, session, "revoke")
		cancel()
	}
}

// invalidateGrant closes every live resource tagged with one revoked grant
// across the subject's sessions. The authority has already removed the grant;
// this sweep is what closes matching live connections and file handles rather
// than only failing the next permission check.
func (h *HostServices) invalidateGrant(subject AuthoritySubject, grant domainplugin.PermissionGrant) {
	if h == nil || grant.ID == "" {
		return
	}
	h.mu.Lock()
	sessions := make([]*ServiceSession, 0, len(h.sessions))
	for _, session := range h.sessions {
		if session.subject == subject {
			sessions = append(sessions, session)
		}
	}
	h.mu.Unlock()
	for _, session := range sessions {
		session.revokeGrant(grant.ID)
		if grant.Permission == domainplugin.PermissionHostsProcess {
			// Only artifacts whose recorded grants no longer cover their exact
			// Host are deleted. A still-valid grant for another Host keeps its
			// cached artifact and token usable, and several grants covering one
			// upload keep it until the last covering grant is revoked.
			cleanupCtx, cancel := context.WithTimeout(context.Background(),
				processArtifactCleanupTimeout)
			h.releaseArtifactsForGrant(cleanupCtx, session, grant, "revoke")
			cancel()
		}
	}
}

// revokeProfileLeases destroys every lease issued for one profile by any fiber
// of pluginID. Deleting a profile must not leave a readable handle in another
// fiber of the same plugin until its TTL expires.
func (h *HostServices) revokeProfileLeases(pluginID, profileID string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	var sessions []*ServiceSession
	for _, session := range h.sessions {
		if session.ref.ID == pluginID {
			sessions = append(sessions, session)
		}
	}
	h.mu.Unlock()
	for _, session := range sessions {
		session.revokeProfileLeases(profileID)
	}
}

// Limits returns the effective service limits.
func (h *HostServices) Limits() ServiceLimits { return h.limits }

// Authorize is the single capability check for host-side callers (UI, MCP, and
// cross-plugin services). It delegates to the same default-deny authority and
// structured scopes the guest host-service boundary uses.
func (h *HostServices) Authorize(caller Caller, permission domainplugin.Permission,
	scope domainplugin.Scope) error {
	if h == nil || h.authority == nil {
		return fmt.Errorf("%w: %s", ErrPermissionNotGranted, permission)
	}
	return h.authority.Authorize(caller, permission, scope)
}

// Open creates the service session for one fiber. It is called before the
// module is instantiated; BindHandles supplies the instance handle table once
// the runtime has created it. The optional catalogs are the package's
// i18n/<bcp47>.toml tables loaded at activation.
func (h *HostServices) Open(ref PluginRef, fiber domainplugin.FiberID,
	settings map[string]any, catalogs ...domainplugin.Catalogs) *ServiceSession {
	if h == nil {
		return nil
	}
	var declared domainplugin.Catalogs
	if len(catalogs) > 0 {
		declared = catalogs[0].Clone()
	}
	locale := h.Locale()
	direction := h.directionFor(locale)
	ui := newUISession(h.now)
	theme := h.Theme()
	ui.initEnvironment(UIEnvironment{
		Locale: locale, Direction: direction,
		Dark: theme.Dark, ReduceMotion: theme.ReduceMotion,
	})
	workCtx, cancelWork := context.WithCancel(context.Background())
	session := &ServiceSession{
		host:               h,
		ref:                ref,
		fiber:              fiber,
		subject:            SubjectForRef(ref),
		workCtx:            workCtx,
		cancelWork:         cancelWork,
		settings:           cloneSettings(settings),
		events:             make(map[Handle]*eventSubscription),
		ui:                 ui,
		views:              make(map[string]*UISession),
		viewContexts:       make(map[string]ViewContext),
		files:              make(map[Handle]*localFileHandle),
		terminals:          make(map[Handle]*terminalTap),
		network:            make(map[Handle]*networkConnection),
		leases:             make(map[Handle]*secretLease),
		challenges:         make(map[string]*authChallenge),
		processes:          make(map[Handle]*remoteProcess),
		processHostRunning: make(map[string]int),
		pendingProcessHost: make(map[string]int),
		pendingLaunches:    make(map[*processReservation]struct{}),
		createdSessions:    make(map[string]struct{}),
		locale:             locale,
		theme:              theme,
		catalogs:           declared,
		catalogGeneration:  h.CatalogGeneration(),
		createdAt:          h.now().UTC(),
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil
	}
	h.sessions[fiber] = session
	h.mu.Unlock()
	return session
}

// BindHandles attaches the instance's generation-tagged table to the session.
func (s *ServiceSession) BindHandles(handles *HandleTable) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.handles = handles
	s.mu.Unlock()
}

// Close releases the session and every event subscription it owns.
func (h *HostServices) Close(fiber domainplugin.FiberID) {
	if h == nil {
		return
	}
	h.mu.Lock()
	session := h.sessions[fiber]
	delete(h.sessions, fiber)
	h.mu.Unlock()
	if session != nil {
		// An unloaded plugin deletes its remote artifacts through the exact
		// Host grant that authorized each upload, then drops the local cache;
		// a later activation uploads again instead of reusing bytes the user
		// no longer trusts. The cleanup is bounded so a dead Host cannot stall
		// shutdown; failed removals stay queued as orphans for a retry.
		cleanupCtx, cancel := context.WithTimeout(context.Background(),
			processArtifactCleanupTimeout)
		h.releaseArtifacts(cleanupCtx, session, "unload")
		cancel()
		session.close()
	}
}

// Session returns the live session for one fiber.
func (h *HostServices) Session(fiber domainplugin.FiberID) (*ServiceSession, bool) {
	if h == nil {
		return nil, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	session, ok := h.sessions[fiber]
	return session, ok
}

// CloseAll releases every session. The manager calls it after the container
// has unloaded its fibers.
func (h *HostServices) CloseAll() {
	if h == nil {
		return
	}
	h.mu.Lock()
	sessions := make([]*ServiceSession, 0, len(h.sessions))
	for _, session := range h.sessions {
		sessions = append(sessions, session)
	}
	h.sessions = make(map[domainplugin.FiberID]*ServiceSession)
	h.closed = true
	h.mu.Unlock()
	cleanupCtx, cancel := context.WithTimeout(context.Background(),
		processArtifactCleanupTimeout)
	for _, session := range sessions {
		h.releaseArtifacts(cleanupCtx, session, "close")
		session.close()
	}
	// Artifacts whose plugin no longer has a session, including earlier
	// failed removals, are retried once with the same bounded context.
	h.processMu.Lock()
	orphans := h.orphanArtifacts
	h.orphanArtifacts = nil
	h.artifacts = make(map[string][]*cachedArtifact)
	h.processMu.Unlock()
	h.removeArtifacts(cleanupCtx, orphans, "close")
	cancel()
	// A failed final retry must not leave a stale orphan queue on a closed
	// host; the next process starts with no in-memory cache.
	h.processMu.Lock()
	h.orphanArtifacts = nil
	h.processMu.Unlock()
}

// SettingsChanged advances the settings generation for one plugin and
// publishes settings.changed to that plugin's subscriptions only. The event
// carries the new generation; settings content is never broadcast. A load or
// save failure returns the unchanged floor with a typed error and publishes
// nothing: the in-memory value advances only after the store committed it.
func (h *HostServices) SettingsChanged(ref PluginRef) (uint64, error) {
	if h == nil || ref.ID == "" {
		return 0, nil
	}
	if err := h.ensureGenerationLoaded(ref.ID); err != nil {
		return h.currentGeneration(ref.ID), err
	}
	h.processMu.Lock()
	current := h.generation[ref.ID]
	next := current + 1
	// Persist while holding the generation lock so two concurrent saves cannot
	// commit out of order and leave a lower generation behind at restart. The
	// store contract never lowers its value.
	if h.generationStore != nil {
		if err := h.generationStore.SaveGeneration(context.Background(), ref.ID, next); err != nil {
			h.processMu.Unlock()
			return current, settingsGenerationError(ref.ID, err)
		}
	}
	h.generation[ref.ID] = next
	h.processMu.Unlock()
	h.PublishTo(ref, domainplugin.EventSettingsChanged,
		map[string]uint64{"generation": next})
	return next, nil
}

// SettingsGeneration returns the current settings generation for one plugin.
// The first read restores the last persisted value, so a fresh HostServices
// continues above the generation a previous host emitted instead of resetting
// to zero. A corrupt store returns the last known floor with a typed error.
func (h *HostServices) SettingsGeneration(pluginID string) (uint64, error) {
	if h == nil {
		return 0, nil
	}
	if err := h.ensureGenerationLoaded(pluginID); err != nil {
		return h.currentGeneration(pluginID), err
	}
	return h.currentGeneration(pluginID), nil
}

// currentGeneration returns one plugin's in-memory generation. A corrupt
// generation file raises this value to the last known floor before the error
// is returned, so a fresh host never reports a value below it.
func (h *HostServices) currentGeneration(pluginID string) uint64 {
	h.processMu.Lock()
	defer h.processMu.Unlock()
	return h.generation[pluginID]
}

func settingsGenerationError(pluginID string, err error) error {
	return fmt.Errorf("%w: plugin %q: %w", ErrSettingsGeneration, pluginID, err)
}

// ensureGenerationLoaded restores one plugin's persisted generation exactly
// once. It reads outside processMu and merges under it, so a concurrent
// SettingsChanged never loses the persisted floor. An unreadable or corrupt
// file is fail-closed: the last known floor is retained, the error is returned,
// and the plugin stays unloaded so a later call can retry after repair.
func (h *HostServices) ensureGenerationLoaded(pluginID string) error {
	if h == nil || pluginID == "" {
		return nil
	}
	h.processMu.Lock()
	loaded := h.generationLoaded[pluginID]
	h.processMu.Unlock()
	if loaded {
		return nil
	}
	var stored uint64
	if h.generationStore != nil {
		loadedValue, err := h.generationStore.LoadGeneration(context.Background(), pluginID)
		if err != nil {
			h.processMu.Lock()
			var floored interface{ GenerationFloor() uint64 }
			if errors.As(err, &floored) {
				if floor := floored.GenerationFloor(); floor > h.generation[pluginID] {
					h.generation[pluginID] = floor
				}
			}
			h.processMu.Unlock()
			return settingsGenerationError(pluginID, err)
		}
		stored = loadedValue
	}
	h.processMu.Lock()
	if !h.generationLoaded[pluginID] {
		if stored > h.generation[pluginID] {
			h.generation[pluginID] = stored
		}
		h.generationLoaded[pluginID] = true
	}
	h.processMu.Unlock()
	return nil
}

// ServiceSession is the host-service view of one fiber. Every call checks the
// default-deny Authority at the boundary and appends one audit event.
type ServiceSession struct {
	host      *HostServices
	ref       PluginRef
	fiber     domainplugin.FiberID
	subject   AuthoritySubject
	createdAt time.Time

	mu       sync.Mutex
	handles  *HandleTable
	settings map[string]any
	events   map[Handle]*eventSubscription
	ui       *UISession
	// views holds one native UI session per live View Instance. The default
	// session serves plugins without Views and any call made before
	// ui.attach selects one.
	views map[string]*UISession
	// viewContexts holds the host-derived context the shell recorded for each
	// View Instance. The host records it when it opens or restores the View,
	// whether the guest or the host initiated the open, so ui.context can
	// answer for a View the guest never opened itself.
	viewContexts map[string]ViewContext
	// closedUI remembers handles whose View the shell closed. The entry is
	// gone from views, so attach stays stale, but a late guest close is a
	// no-op instead of an error: the user already closed the View.
	closedUI   map[string]struct{}
	attachedUI string
	webview    *WebviewSession
	// packageFS is the calling plugin's own package directory. Remote process
	// uploads may read only from it; an asset id can never escape it.
	packageFS  fs.FS
	files      map[Handle]*localFileHandle
	terminals  map[Handle]*terminalTap
	network    map[Handle]*networkConnection
	leases     map[Handle]*secretLease
	challenges map[string]*authChallenge
	// processes holds live and finished-but-unclosed remote processes. The
	// running counters implement the per-plugin and per-exact-Host quotas.
	processes          map[Handle]*remoteProcess
	processRunning     int
	processHostRunning map[string]int
	// pendingLaunches tracks reservations whose remote Open call has not
	// returned yet. Each carries the exact grant ids that authorized it, so a
	// revocation sweep can cancel the in-flight open and admission can
	// revalidate the grants in the same critical section that issues a handle.
	pendingLaunches    map[*processReservation]struct{}
	pendingNetwork     int
	pendingLeases      int
	pendingAuth        int
	pendingProcess     int
	pendingProcessHost map[string]int
	// handleEpoch advances whenever every stateful handle is revoked. A slow
	// dial or lease fetch captures it so a revoked handle is never inserted
	// after the sweep.
	handleEpoch       uint64
	createdSessions   map[string]struct{}
	broker            *ServiceBroker
	locale            string
	theme             WebviewTheme
	catalogs          domainplugin.Catalogs
	catalogGeneration uint64
	// workCtx is canceled on revocation and on close. Host work that outlives
	// one guest compute slice (trust confirmation, network dial, auth broker)
	// derives from it so an unload or revocation stops the work even when the
	// guest call itself is not canceled.
	workCtx    context.Context
	cancelWork context.CancelFunc
	closed     bool
}

// NativeUI returns the native UI session for this fiber: the session selected
// by ui.attach when one is attached, else the default session. It is non-nil
// even before a tree exists; calls fail with a typed status once the session
// closes.
func (s *ServiceSession) NativeUI() *UISession {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if session := s.views[s.attachedUI]; session != nil {
		return session
	}
	return s.ui
}

// NativeUIFor returns the native UI session of one View Instance, creating it
// lazily with the default session's environment. The shell uses it to render
// and poll an instance independently of whichever session the guest has
// attached. The first View of a plugin adopts the default session, so a
// single-View plugin that never calls ui.attach keeps the tree it applied at
// startup; every later View gets its own session.
func (s *ServiceSession) NativeUIFor(instanceID string) (*UISession, bool) {
	if s == nil || instanceID == "" {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// A View that reopens with an explicit restored id becomes live again, so
	// its earlier shell close no longer makes a guest close a no-op.
	delete(s.closedUI, instanceID)
	if session := s.views[instanceID]; session != nil {
		return session, true
	}
	session := s.ui
	if session == nil {
		return nil, false
	}
	if len(s.views) == 0 {
		s.views[instanceID] = session
		return session, true
	}
	created := newUISession(s.host.now)
	created.initEnvironment(session.Environment())
	s.views[instanceID] = created
	return created, true
}

// AttachUI selects the session subsequent apply, listen, unlisten, and poll
// calls use. An empty handle selects the default session; an unknown handle
// leaves the current selection unchanged and reports false.
func (s *ServiceSession) AttachUI(instanceID string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if instanceID == "" {
		s.attachedUI = ""
		return true
	}
	if s.views[instanceID] == nil {
		return false
	}
	s.attachedUI = instanceID
	return true
}

// AttachedUI reports the instance handle currently selected, or an empty
// string for the default session.
func (s *ServiceSession) AttachedUI() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.attachedUI
}

// SetUIViewContext records the host-derived context of one live View
// Instance's native UI session. The shell calls it when it opens, restores, or
// reattaches the View, so ui.context answers for Views the guest did not open
// itself. An unknown instance reports false; a later close forgets the entry.
func (s *ServiceSession) SetUIViewContext(instanceID string, context ViewContext) bool {
	if s == nil || instanceID == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.views[instanceID] == nil {
		return false
	}
	if s.viewContexts == nil {
		s.viewContexts = make(map[string]ViewContext)
	}
	s.viewContexts[instanceID] = context
	return true
}

// AttachedUIContext returns the context recorded for the currently attached
// View Instance. A session with no attached instance, or one whose context the
// host never recorded, reports a local context with empty Host fields.
func (s *ServiceSession) AttachedUIContext() ViewContext {
	if s == nil {
		return ViewContext{Kind: domainplugin.ViewContextGlobal}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	context := s.viewContexts[s.attachedUI]
	context.Handle = s.attachedUI
	return normalizeUIContext(context)
}

// normalizeUIContext fills the stable Host id from the context key and treats
// an undeclared or empty kind as the legacy app-wide context.
func normalizeUIContext(context ViewContext) ViewContext {
	context.Kind = context.Kind.Effective()
	if context.Kind != domainplugin.ViewContextHost {
		context.HostID = ""
		context.HostLabel = ""
		return context
	}
	if context.HostID == "" {
		context.HostID = context.ContextKey
	}
	return context
}

// OpenUIView creates or reuses the session of one View Instance and attaches
// it, so the guest can apply its tree immediately after open_view.
func (s *ServiceSession) OpenUIView(instanceID string) (*UISession, bool) {
	session, ok := s.NativeUIFor(instanceID)
	if !ok {
		return nil, false
	}
	s.AttachUI(instanceID)
	return session, true
}

// CloseUIView forgets one instance session and resets it. The session stays
// usable, so a later View reusing the adopted default starts from an empty
// tree; the attached handle falls back to the default session.
func (s *ServiceSession) CloseUIView(instanceID string) {
	if s == nil || instanceID == "" {
		return
	}
	s.mu.Lock()
	session := s.views[instanceID]
	delete(s.views, instanceID)
	delete(s.viewContexts, instanceID)
	if s.closedUI == nil {
		s.closedUI = make(map[string]struct{})
	}
	s.closedUI[instanceID] = struct{}{}
	if s.attachedUI == instanceID {
		s.attachedUI = ""
	}
	s.mu.Unlock()
	if session != nil {
		session.Reset()
	}
}

// UIViewClosed reports whether the shell already closed this View Instance's
// session. The handle stays stale for ui.attach, but ui.close is a no-op.
func (s *ServiceSession) UIViewClosed(instanceID string) bool {
	if s == nil || instanceID == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.closedUI[instanceID]
	return ok
}

// closeUIViews closes every per-instance session.
func (s *ServiceSession) closeUIViews() {
	if s == nil {
		return
	}
	s.mu.Lock()
	sessions := s.views
	s.views = make(map[string]*UISession)
	s.viewContexts = make(map[string]ViewContext)
	s.attachedUI = ""
	s.mu.Unlock()
	for _, session := range sessions {
		if session != nil {
			session.close()
		}
	}
}

// viewHost returns the shell View port of this session's host.
func (s *ServiceSession) viewHost() ViewHost {
	if s == nil || s.host == nil {
		return nil
	}
	return s.host.viewHost
}

// Webview returns the sandboxed-webview half of this fiber, or nil when the
// host has no webview port attached.
func (s *ServiceSession) Webview() *WebviewSession {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.webview
}

// AttachPackage binds the calling plugin's own package directory. Remote
// process uploads resolve declared asset ids against it, so a plugin can never
// read another plugin's package through the process service.
func (s *ServiceSession) AttachPackage(files fs.FS) {
	if s == nil || files == nil {
		return
	}
	s.mu.Lock()
	if !s.closed {
		s.packageFS = files
	}
	s.mu.Unlock()
}

// AttachWebview enables sandboxed pages for this fiber over the plugin's
// package directory. The container calls it after opening the service
// session; a nil filesystem leaves previews unavailable but keeps the typed
// error path.
func (s *ServiceSession) AttachWebview(files fs.FS) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.closed || s.webview != nil || s.host == nil || s.host.webview == nil {
		s.mu.Unlock()
		return
	}
	locale := s.locale
	theme := s.theme
	ui := s.ui
	s.mu.Unlock()
	direction := UIDirectionLTR
	if ui != nil {
		env := ui.Environment()
		direction = env.Direction
	}
	s.mu.Lock()
	if s.closed || s.webview != nil {
		s.mu.Unlock()
		return
	}
	s.webview = newWebviewSession(s, s.host.webview, files, s.host.webviewDevTools,
		locale, direction, theme)
	s.mu.Unlock()
}

// SetBroker attaches the cross-plugin broker to a session. The container
// calls it before the module is instantiated, so the services host module
// routes every call through the same broker.
func (s *ServiceSession) SetBroker(broker *ServiceBroker) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.broker = broker
	s.mu.Unlock()
}

// Broker returns the session's cross-plugin broker.
func (s *ServiceSession) Broker() *ServiceBroker {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.broker
}

// Ref returns the owning plugin identity.
func (s *ServiceSession) Ref() PluginRef { return s.ref }

// FiberID returns the owning fiber.
func (s *ServiceSession) FiberID() domainplugin.FiberID { return s.fiber }

// Config returns a copy of the effective settings handed to the guest.
func (s *ServiceSession) Config() map[string]any {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneSettings(s.settings)
}

// SettingsPlugin returns the caller's own effective settings and the current
// host settings generation. It is permission-free, reads only this session's
// configuration, and never exposes another plugin's values. A corrupt
// generation file is a typed error rather than a silent zero.
func (s *ServiceSession) SettingsPlugin() (map[string]any, uint64, error) {
	if s == nil {
		return map[string]any{}, 0, nil
	}
	s.mu.Lock()
	settings := cloneSettings(s.settings)
	s.mu.Unlock()
	generation, err := s.host.SettingsGeneration(s.ref.ID)
	if err != nil {
		return settings, generation, err
	}
	return settings, generation, nil
}

// UpdateConfig replaces the effective configuration for a live session.
func (s *ServiceSession) UpdateConfig(values map[string]any) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.settings = cloneSettings(values)
	s.mu.Unlock()
}

func (s *ServiceSession) close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.closed = true
	ui := s.ui
	webview := s.webview
	s.mu.Unlock()
	if ui != nil {
		ui.close()
	}
	s.closeUIViews()
	if webview != nil {
		webview.close()
	}
	s.revokeHandles()
}

// revokeHandles invalidates every stateful handle and discards its host-side
// state. It runs on revocation and on unload: a handle released here can never
// be reused, even after the permission is granted again. Local file handles
// are closed (releasing their advisory locks), terminal taps are destroyed,
// and fiber-created Session exemptions from sessions.connect are forgotten.
func (s *ServiceSession) revokeHandles() {
	if s == nil {
		return
	}
	s.mu.Lock()
	subs := s.events
	files := s.files
	terminals := s.terminals
	network := s.network
	leases := s.leases
	challenges := s.challenges
	processes := s.processes
	pendingLaunches := s.pendingLaunches
	handles := s.handles
	ui := s.ui
	views := s.views
	webview := s.webview
	s.views = make(map[string]*UISession)
	s.attachedUI = ""
	s.webview = nil
	s.packageFS = nil
	s.events = make(map[Handle]*eventSubscription)
	s.files = make(map[Handle]*localFileHandle)
	s.terminals = make(map[Handle]*terminalTap)
	s.network = make(map[Handle]*networkConnection)
	s.leases = make(map[Handle]*secretLease)
	s.challenges = make(map[string]*authChallenge)
	s.processes = make(map[Handle]*remoteProcess)
	// The counters are reset here, before the captured processes are
	// terminated outside this lock. Clear each process's quota claim under the
	// same lock so its later terminate cannot decrement a slot admitted under
	// the fresh epoch.
	for _, process := range processes {
		if process != nil {
			process.quotaHeld = false
		}
	}
	s.processRunning = 0
	s.processHostRunning = make(map[string]int)
	s.pendingLaunches = make(map[*processReservation]struct{})
	for reservation := range pendingLaunches {
		if reservation == nil {
			continue
		}
		// Mark the reservation consumed before a late old-epoch launch
		// goroutine can reach releaseReservation or admitProcess. Both callbacks
		// check this flag under the lock, so they become no-ops and cannot
		// decrement a pending count admitted under the fresh epoch.
		reservation.released = true
		reservation.revoke()
	}
	s.pendingNetwork = 0
	s.pendingLeases = 0
	s.pendingAuth = 0
	s.pendingProcess = 0
	s.pendingProcessHost = make(map[string]int)
	s.handleEpoch++
	s.createdSessions = make(map[string]struct{})
	// Cancel host work captured before this revocation and issue a fresh
	// lifecycle for calls that start after it.
	cancelWork := s.cancelWork
	s.workCtx, s.cancelWork = context.WithCancel(context.Background())
	s.mu.Unlock()
	if cancelWork != nil {
		cancelWork()
	}
	if ui != nil {
		ui.close()
	}
	for _, session := range views {
		if session != nil {
			session.close()
		}
	}
	if webview != nil {
		webview.close()
	}
	for handle, sub := range subs {
		if handles != nil {
			_ = handles.Release(handle)
		}
		sub.close()
	}
	for handle, file := range files {
		if handles != nil {
			_ = handles.Release(handle)
		}
		file.close()
	}
	for handle, tap := range terminals {
		if handles != nil {
			_ = handles.Release(handle)
		}
		tap.close()
	}
	// A revoked connection is closed before its leases are dropped, so a
	// connection-bound lease can never outlive the socket.
	for handle, conn := range network {
		if handles != nil {
			_ = handles.Release(handle)
		}
		conn.close()
	}
	for handle, lease := range leases {
		if handles != nil {
			_ = handles.Release(handle)
		}
		lease.clear()
	}
	for _, challenge := range challenges {
		challenge.cancel(s.host.auth)
	}
	// A revoked or unloaded fiber never leaves a remote process running: every
	// handle is terminated and its transport reaped.
	for handle, process := range processes {
		if handles != nil {
			_ = handles.Release(handle)
		}
		process.terminate("revoked")
	}
}

func (s *ServiceSession) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// check verifies one permission at the service boundary. A denial is audited
// and returned as a typed ServiceError; the authority sentinel remains in the
// chain for errors.Is.
func (s *ServiceSession) check(service, method string,
	permission domainplugin.Permission, scope domainplugin.Scope) error {
	return s.checkWith(service, method, permission, scope, func() error {
		return s.host.Authorize(Caller{Subject: s.subject, Kind: CallerGuest},
			permission, scope)
	})
}

// holds reports whether the guest currently has the permission, without
// auditing or constructing an error. Native UI dispatch uses it to choose
// between ui.native and ui.webview for the event pipeline both permissions
// can drive.
func (s *ServiceSession) holds(permission domainplugin.Permission,
	scope domainplugin.Scope) bool {
	if s == nil || s.host == nil {
		return false
	}
	return s.host.Authorize(Caller{Subject: s.subject, Kind: CallerGuest},
		permission, scope) == nil
}

// checkNetwork verifies one concrete endpoint against a network grant. Unlike
// the generic exact-scope check, a grant may name a port list, so a dial for
// one granted port succeeds without granting the whole Host.
func (s *ServiceSession) checkNetwork(service, method string,
	permission domainplugin.Permission, scope domainplugin.Scope) error {
	return s.checkWith(service, method, permission, scope, func() error {
		return s.host.authority.CheckNetwork(s.subject, permission, scope)
	})
}

func (s *ServiceSession) checkWith(service, method string,
	permission domainplugin.Permission, scope domainplugin.Scope,
	verify func() error) error {
	if s == nil {
		return &ServiceError{Service: service, Method: method, Code: ServiceCodeFault,
			Message: ErrServiceUnavailable.Error(), Cause: ErrServiceUnavailable}
	}
	if s.isClosed() {
		return &ServiceError{Service: service, Method: method, Code: ServiceCodeInvalid,
			Message: "the plugin instance is closed"}
	}
	if err := verify(); err != nil {
		s.record(service, method, permission, scope, ServiceCodeDenied)
		return &ServiceError{
			Service: service, Method: method, Code: ServiceCodeDenied,
			Permission: permission, Scope: scope, Message: err.Error(), Cause: err,
		}
	}
	return nil
}

// workContext joins a caller context with the session lifecycle. Host work
// such as a trust confirmation, a network dial, or an auth broker call may
// outlive one guest compute slice, so it must not inherit that slice's
// deadline. It still stops when the caller cancels, the fiber unloads, or the
// authority revokes. The returned cancel function releases both observers.
func (s *ServiceSession) workContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if s == nil {
		return context.WithCancel(ctx)
	}
	s.mu.Lock()
	lifecycle := s.workCtx
	s.mu.Unlock()
	if lifecycle == nil {
		return context.WithCancel(ctx)
	}
	joined, cancel := context.WithCancel(ctx)
	stopCaller := context.AfterFunc(ctx, cancel)
	stopLifecycle := context.AfterFunc(lifecycle, cancel)
	return joined, func() {
		stopCaller()
		stopLifecycle()
		cancel()
	}
}

// handleEpochSnapshot returns the current revocation generation. Host work
// that waits on a broker captures it first and rechecks it afterwards.
func (s *ServiceSession) handleEpochSnapshot() uint64 {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.handleEpoch
}

// capabilityRevoked reports an unload, close, or revocation observed after a
// slow host port call returned. It checks both the session generation and the
// exact grant, so a grant replaced without an epoch change is caught too.
func (s *ServiceSession) capabilityRevoked(epoch uint64,
	permission domainplugin.Permission, scope domainplugin.Scope) error {
	if s == nil {
		return &CapabilityRevokedError{Permission: permission}
	}
	s.mu.Lock()
	closed := s.closed
	current := s.handleEpoch == epoch
	s.mu.Unlock()
	if closed || !current {
		return &CapabilityRevokedError{Subject: s.subject, Permission: permission}
	}
	if s.host == nil || s.host.authority == nil {
		return &CapabilityRevokedError{Subject: s.subject, Permission: permission}
	}
	if err := s.host.authority.Check(s.subject, permission, scope); err != nil {
		return &CapabilityRevokedError{Subject: s.subject, Permission: permission}
	}
	return nil
}

// networkCapabilityRevoked is capabilityRevoked for the network.dial
// capability. A dial captures every grant that covered its endpoint, so the
// recheck only fails once none of them is still active and covering. Network
// authorization deliberately accepts a grant that lists several ports, so a
// covering grant can authorize the single dialed port without granting every
// other port.
func (s *ServiceSession) networkCapabilityRevoked(epoch uint64,
	grantIDs []string, scope domainplugin.Scope) error {
	permission := domainplugin.PermissionNetworkDial
	if s == nil {
		return &CapabilityRevokedError{Permission: permission}
	}
	s.mu.Lock()
	closed := s.closed
	current := s.handleEpoch == epoch
	s.mu.Unlock()
	if closed || !current {
		return &CapabilityRevokedError{Subject: s.subject, Permission: permission}
	}
	if s.host == nil || s.host.authority == nil {
		return &CapabilityRevokedError{Subject: s.subject, Permission: permission}
	}
	for _, grantID := range grantIDs {
		grant, ok := s.host.authority.GrantByID(s.subject, grantID)
		if !ok || grant.Pending || grant.Permission != permission ||
			!grant.Scope.Covers(scope) {
			continue
		}
		return nil
	}
	return &CapabilityRevokedError{Subject: s.subject, Permission: permission}
}

// revokedServiceError builds the capability-revoked status an in-flight call
// returns after its authority was revoked.
func revokedServiceError(service, method string, subject AuthoritySubject,
	permission domainplugin.Permission, scope domainplugin.Scope,
	problem string) *ServiceError {
	return &ServiceError{
		Service: service, Method: method, Code: ServiceCodeInvalid,
		Permission: permission, Scope: scope, Message: problem,
		Cause: &CapabilityRevokedError{Subject: subject, Permission: permission},
	}
}

// record appends one audit row for a service access. No payload content is
// ever recorded.
func (s *ServiceSession) record(service, method string,
	permission domainplugin.Permission, scope domainplugin.Scope, result string) {
	if s == nil || s.host.audit == nil {
		return
	}
	event := domainplugin.AuditEvent{
		Time:       s.host.now().UTC(),
		Event:      domainplugin.AuditService,
		PluginID:   s.ref.ID,
		Source:     s.ref.Source,
		Version:    s.ref.Version,
		Permission: permission,
		Reason:     domainplugin.ServiceAuditReason(service, method, result),
	}
	event.Scope = auditScopePointer(scope)
	s.host.audit.Record(event)
}

// fail records a failed access and returns the same error. It is used for
// limits, not-found, and host failures that are not permission decisions.
func (s *ServiceSession) fail(service, method string,
	permission domainplugin.Permission, scope domainplugin.Scope, result string,
	err error) error {
	s.record(service, method, permission, scope, result)
	return err
}

// serviceError converts a storage, port, or validation failure into a typed
// service error without losing the underlying cause.
func serviceError(service, method string, permission domainplugin.Permission,
	scope domainplugin.Scope, err error) *ServiceError {
	if err == nil {
		return nil
	}
	var existing *ServiceError
	if errors.As(err, &existing) {
		return existing
	}
	code := ServiceCodeFault
	var invalid *StorageKeyError
	var missing *StorageNotFoundError
	var limit *LimitError
	var failure *workspaceFailure
	var handle *InvalidHandleError
	switch {
	case errors.As(err, &failure):
		code = failure.Code
	case errors.As(err, &missing):
		code = ServiceCodeNotFound
	case errors.As(err, &invalid):
		code = ServiceCodeInvalid
	case errors.As(err, &handle):
		code = ServiceCodeInvalid
	case errors.Is(err, os.ErrNotExist):
		code = ServiceCodeNotFound
	case errors.Is(err, os.ErrPermission):
		code = ServiceCodeDenied
	case errors.Is(err, os.ErrExist):
		code = ServiceCodeConflict
	case errors.As(err, &limit):
		code = ServiceCodeLimit
	}
	return &ServiceError{
		Service: service, Method: method, Code: code,
		Permission: permission, Scope: scope, Message: err.Error(), Cause: err,
	}
}

func cloneSettings(values map[string]any) map[string]any {
	if values == nil {
		return map[string]any{}
	}
	out := make(map[string]any, len(values))
	for key, value := range values {
		out[key] = value
	}
	return out
}

// ServiceCall is one host-service invocation at the ABI boundary.
type ServiceCall struct {
	Service string
	Method  uint32
	Request []byte
}

// ServiceDispatcher executes one service call and returns the response
// payload. An error is encoded by the session as a service-level envelope;
// the dispatcher itself only reports host failures.
type ServiceDispatcher interface {
	Call(ctx context.Context, call ServiceCall) []byte
}

// Dispatcher returns the ABI-facing dispatcher for this session.
func (s *ServiceSession) Dispatcher() ServiceDispatcher { return serviceDispatcher{session: s} }

// Dispatcher returns a dispatcher for a service session; a nil session makes
// every call return a typed unavailable envelope.
func (h *HostServices) Dispatcher(session *ServiceSession) ServiceDispatcher {
	return serviceDispatcher{session: session}
}

// AbiServiceCall builds a ServiceCall value for tests and adapters.
func AbiServiceCall(service string, method uint32, request []byte) ServiceCall {
	return ServiceCall{Service: service, Method: method, Request: request}
}
