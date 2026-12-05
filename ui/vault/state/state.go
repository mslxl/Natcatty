// Package state owns the Vault surface's window-scoped state: the listed
// Hosts, the editor form, the delete confirmation, and the problem the view
// must localize. Lists are loaded on the UI thread. InvalidateLists is safe
// from any goroutine, like InvalidateKnownHosts: it only sets a guarded flag
// and requests a redraw, and FlushLists applies the reload on the UI thread.
package state

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"

	appconnection "github.com/mslxl/natcatty/application/connection"
	appvault "github.com/mslxl/natcatty/application/vault"
	domainconn "github.com/mslxl/natcatty/domain/connection"
	"github.com/mslxl/natcatty/domain/model"
	modelterminal "github.com/mslxl/natcatty/domain/model/terminal"
	domainvault "github.com/mslxl/natcatty/domain/vault"
	domainbackup "github.com/mslxl/natcatty/domain/vaultbackup"
	uiconnection "github.com/mslxl/natcatty/ui/connection"
)

// Hosts is the Vault use-case seam. The application Service implements it;
// tests provide a fake.
type Hosts interface {
	List(ctx context.Context) ([]domainvault.Host, error)
	Create(ctx context.Context, draft domainvault.Draft) (domainvault.Host, error)
	Update(ctx context.Context, id model.HostID, draft domainvault.Draft) (domainvault.Host, error)
	Delete(ctx context.Context, id model.HostID) error
}

// Keys is the SSH Key use-case seam. The application Service implements it;
// tests provide a fake.
type Keys interface {
	ListKeys(ctx context.Context) ([]domainvault.Key, error)
	CreateKey(ctx context.Context, draft domainvault.KeyDraft) (domainvault.Key, error)
	UpdateKey(ctx context.Context, id model.KeyID, draft domainvault.KeyDraft) (domainvault.Key, error)
	DeleteKey(ctx context.Context, id model.KeyID) error
}

// Identities is the Identity use-case seam. The application Service implements
// it; tests provide a fake.
type Identities interface {
	ListIdentities(ctx context.Context) ([]domainvault.Identity, error)
	CreateIdentity(ctx context.Context, draft domainvault.IdentityDraft) (domainvault.Identity, error)
	UpdateIdentity(ctx context.Context, id model.IdentityID, draft domainvault.IdentityDraft) (domainvault.Identity, error)
	DeleteIdentity(ctx context.Context, id model.IdentityID) error
}

// HostCredentials is the credential source the Copy Credentials action reads.
// The application Service implements it over the encrypted field-secret store.
type HostCredentials interface {
	HostCredentials(ctx context.Context, id model.HostID) (appvault.HostCredentials, error)
}

// Secrets is the field-secret mode seam. The application Service implements
// it; tests provide a fake.
type Secrets interface {
	SecretMode() appvault.SecretMode
	SetSecretsPassphrase(ctx context.Context, passphrase string) error
	UnlockSecrets(ctx context.Context, passphrase string) error
	UseSessionSecrets(ctx context.Context) error
}

// ConnectionTester opens, authenticates, and verifies a Host without opening
// a Session. The app wires the connection manager's one-shot test; tests wire
// a fake.
type ConnectionTester func(ctx context.Context, host domainvault.Host) error

// Problem identifies a failure the view must show in the user's language.
// State stores the identifier, never user-visible text.
type Problem string

const (
	ProblemNone                     Problem = ""
	ProblemHostnameRequired         Problem = "hostname_required"
	ProblemHostnameInvalid          Problem = "hostname_invalid"
	ProblemLabelRequired            Problem = "label_required"
	ProblemLabelInvalid             Problem = "label_invalid"
	ProblemPortInvalid              Problem = "port_invalid"
	ProblemPortRange                Problem = "port_range"
	ProblemProtocol                 Problem = "protocol"
	ProblemUsername                 Problem = "username"
	ProblemGroup                    Problem = "group"
	ProblemTags                     Problem = "tags"
	ProblemNotes                    Problem = "notes"
	ProblemDuplicate                Problem = "duplicate"
	ProblemNotFound                 Problem = "not_found"
	ProblemInternal                 Problem = "internal"
	ProblemSecretField              Problem = "secret_field"
	ProblemSecretsUnavailable       Problem = "secrets_unavailable"
	ProblemSecretsLocked            Problem = "secrets_locked"
	ProblemSecretWrongPassphrase    Problem = "secret_wrong_passphrase"
	ProblemSecretPassphraseRequired Problem = "secret_passphrase_required"
	ProblemSecretPassphraseMismatch Problem = "secret_passphrase_mismatch"
	ProblemSecretUnreadable         Problem = "secret_unreadable"
	ProblemSecretSetupFailed        Problem = "secret_setup_failed"
	ProblemKeyRequired              Problem = "key_required"
	ProblemKeyMaterial              Problem = "key_material"
	ProblemKeyPassphrase            Problem = "key_passphrase"
	ProblemKeyCertificate           Problem = "key_certificate"
	ProblemKeyUnsupported           Problem = "key_unsupported"
	ProblemIdentityKeyRequired      Problem = "identity_key_required"
	ProblemIdentityUsernameRequired Problem = "identity_username_required"
	ProblemAuthMethod               Problem = "auth_method"
	ProblemProxy                    Problem = "proxy"
	ProblemNetworkProfile           Problem = "network_profile"
	ProblemNetworkMTU               Problem = "network_mtu"
	ProblemNetworkKeepalive         Problem = "network_keepalive"
	ProblemNetworkListenPort        Problem = "network_listen_port"
	ProblemAlgorithms               Problem = "algorithms"
	ProblemX11                      Problem = "x11"
	ProblemX11Acknowledged          Problem = "x11_acknowledged"
	ProblemSnippet                  Problem = "snippet"
	ProblemSnippetPackage           Problem = "snippet_package"
	ProblemSnippetMissingVariables  Problem = "snippet_missing_variables"
	ProblemSnippetTargets           Problem = "snippet_targets"
	ProblemSnippetNoSession         Problem = "snippet_no_session"
	ProblemSnippetRunFailed         Problem = "snippet_run_failed"
	ProblemNoPassword               Problem = "no_password"
	ProblemNote                     Problem = "note"
	ProblemNoteContent              Problem = "note_content"
	ProblemNoteGroup                Problem = "note_group"
	ProblemNoteExport               Problem = "note_export"
	ProblemNoteExportEmpty          Problem = "note_export_empty"
	ProblemNoteExportWriter         Problem = "note_export_writer"
	ProblemImportFile               Problem = "import_file"
	ProblemImportParse              Problem = "import_parse"
	ProblemImportStore              Problem = "import_store"
	ProblemImportUnavailable        Problem = "import_unavailable"
	ProblemNetworkImportFile        Problem = "network_import_file"
	ProblemNetworkImportParse       Problem = "network_import_parse"
	ProblemNetworkImportTooLarge    Problem = "network_import_too_large"
	ProblemNetworkImportUnavailable Problem = "network_import_unavailable"
	ProblemExportUnavailable        Problem = "export_unavailable"
	ProblemExportWriter             Problem = "export_writer"
	ProblemExportFormat             Problem = "export_format"
	ProblemExportUnconfirmed        Problem = "export_unconfirmed"
	ProblemExportNoHost             Problem = "export_no_host"
	ProblemBackupList               Problem = "backup_list"
	ProblemBackupRetention          Problem = "backup_retention"
	ProblemBackupRetentionInvalid   Problem = "backup_retention_invalid"
	ProblemBackupRestore            Problem = "backup_restore"
	ProblemBackupProtective         Problem = "backup_protective"
	ProblemBackupCorrupt            Problem = "backup_corrupt"
	ProblemBackupKeyMismatch        Problem = "backup_key_mismatch"
	ProblemBackupUnavailable        Problem = "backup_unavailable"
	ProblemBackupClear              Problem = "backup_clear"
	ProblemFileProtocol             Problem = "file_protocol"
	ProblemSudoUnsupported          Problem = "sftp_sudo_unsupported"
	ProblemETPort                   Problem = "et_port"
	ProblemVNCDisplay               Problem = "vnc_display"
	ProblemVNCDisplayRange          Problem = "vnc_display_range"
	ProblemVNCWebSocketPath         Problem = "vnc_websocket_path"
	ProblemTOTP                     Problem = "totp"
	ProblemTOTPImage                Problem = "totp_image"
)

// Form is the editable text of one Host. Port stays a string so a malformed
// value can be rejected with a localized message instead of silently becoming
// zero.
type Form struct {
	ID       model.HostID
	Label    string
	Hostname string
	Port     string
	Username string
	Protocol string
	// Transport selects an SSH Host's Session transport: empty is plain SSH,
	// "mosh" and "et" are the SSH-based transports. It is empty for every
	// other protocol and is never offered on one.
	Transport string
	Group     string
	Tags      string
	Notes     string
	Pinned    bool
	// StartupCommand is typed once after the Session is ready and replayed
	// after every reconnect.
	StartupCommand string
	// Password is plaintext form input. It is submitted to the application
	// service, never rendered back and never stored on the Host record.
	Password string
	// HasPassword mirrors the Host's non-secret credential flag for the
	// editor hint.
	HasPassword bool
	// TOTP is plaintext form input: an otpauth://totp URI or a raw Base32
	// secret. Saving canonicalizes it into the Vault's secure field. Leaving it
	// blank keeps the stored authenticator unless ClearTOTP is set.
	TOTP string
	// HasTOTP mirrors the Host's non-secret authenticator flag for the editor
	// hint.
	HasTOTP bool
	// ClearTOTP removes the stored authenticator on Save. It wins over TOTP.
	ClearTOTP bool
	// IdentityID, KeyID, AuthMethod, UseSSHAgent, and RequiresMFA select how
	// the Host authenticates. They hold references, never credential material.
	IdentityID  string
	KeyID       string
	AuthMethod  string
	UseSSHAgent bool
	RequiresMFA bool
	// X11Forwarding enables X11 forwarding for this Host. It is off by default
	// and requires X11WarningAcknowledged before the Host validates.
	X11Forwarding          bool
	X11WarningAcknowledged bool
	// X11ForwardingSet records that the editor holds the Host's own X11
	// choice. While false the checkbox shows the Host Group's effective value
	// and saving does not turn that inherited value into an explicit choice.
	// X11Inherited marks that the shown value came from the group.
	X11ForwardingSet bool
	X11Inherited     bool
	// ProxyProfileID selects a saved Proxy Profile. A manually configured
	// Proxy still wins; an empty reference means no profile is selected.
	ProxyProfileID string
	// DirectProxy is an explicit direct connection for this Host. It wins over
	// the Host Group's proxy and the app-wide default.
	DirectProxy bool
	// NetworkProfileID selects a saved Network Profile for the route's first
	// endpoint. An empty value inherits the Host Group's default; the source
	// helpers tell the editor which of the two applies.
	NetworkProfileID string
	// FileProtocol is the remote-pane transfer protocol: automatic, SFTP, or
	// SCP. SFTPSudo elevates the SFTP subsystem through sudo.
	FileProtocol string
	SFTPSudo     bool
	// NetworkDevice selects raw execution for a vendor CLI over SSH.
	NetworkDevice bool
	// AutoAttachTmux keeps the SSH login shell in a deterministic tmux
	// session. It is offered only for SSH Hosts that run a normal shell.
	AutoAttachTmux bool
	// NewlineMode, BackspaceMode, and LineEditingMode select the local
	// Enter/Backspace translation for an SSH Host. An empty value is the
	// default and preserves today's bytes.
	NewlineMode     string
	BackspaceMode   string
	LineEditingMode string
	// MoshServerPath overrides the remote mosh-server binary for a Mosh Host.
	MoshServerPath string
	// ETPort is the EternalTerminal server port text for an ET Host. It stays a
	// string so a malformed value can be rejected.
	ETPort string
	// VNCInputMode selects display-number or raw-port input for a VNC Host.
	// VNCDisplay holds the display text while that mode is active; Port always
	// holds the resolved endpoint in port mode.
	VNCInputMode string
	VNCDisplay   string
	// VNCFitMode, VNCViewOnly, VNCShared, and VNCCursorMode are the persisted
	// viewer defaults. They are round-tripped for a VNC Host and cleared for
	// another protocol.
	VNCFitMode    string
	VNCViewOnly   bool
	VNCShared     bool
	VNCCursorMode string
	// VNCPlaintextAcknowledged carries the warning acceptance through an edit
	// without exposing a control for it.
	VNCPlaintextAcknowledged bool
	// VNCWebSocket carries the RFB stream inside a WebSocket, as a
	// noVNC/websockify page does. VNCWebSocketPath is the upgrade path and
	// VNCWebSocketSecure selects wss.
	VNCWebSocket       bool
	VNCWebSocketPath   string
	VNCWebSocketSecure bool
	// VNCPassword is plaintext form input for the dedicated VNC password slot.
	// HasVNCPassword mirrors the Host's non-secret marker.
	VNCPassword    string
	HasVNCPassword bool
}

// State is the Vault surface's state.
type State struct {
	hosts               Hosts
	keys                Keys
	identities          Identities
	groups              Groups
	proxies             ProxyProfiles
	networks            NetworkProfiles
	networkUsage        NetworkProfileRuntimeUsage
	knownHosts          KnownHosts
	secrets             Secrets
	snippets            Snippets
	snippetRunner       SnippetRunner
	notes               Notes
	noteWriter          NoteFileWriter
	items               []domainvault.Host
	keyItems            []domainvault.Key
	identityItems       []domainvault.Identity
	groupItems          []domainvault.Group
	proxyItems          []domainvault.ProxyProfile
	networkItems        []domainvault.NetworkProfile
	knownItems          []domainconn.KnownHost
	snippetItems        []domainvault.Snippet
	snippetPackageItems []domainvault.SnippetPackage
	noteItems           []domainvault.Note
	noteGroupItems      []domainvault.NoteGroup
	backups             Backups
	backupsOpen         bool
	backupItems         []domainbackup.Summary
	backupRetention     int
	backupInput         string
	backupPendingID     string
	backupPendingClear  bool
	backupNotice        BackupNotice
	backupProblem       Problem
	backupAfterRestore  func()
	selected            model.HostID
	// chosen is the marquee selection. It holds more than one Host while a
	// box drag sweeps the page; selected stays the lead for single-Host
	// actions such as Export Selected.
	chosen map[model.HostID]bool
	// marqueeActive is set from a box drag's start to its end, and
	// marqueeBase is the selection to put back if the drag is cancelled.
	marqueeActive       bool
	marqueeAdditive     bool
	marqueeBase         map[model.HostID]bool
	marqueeBaseSelected model.HostID
	editing             bool
	form                Form
	problem             Problem
	pendingDelete       model.HostID
	requestRedraw       func()
	// hostDeleted runs after a Host deletion succeeds, so the app can drop
	// that Host's memory-only state (the Wallpaper override).
	hostDeleted func(model.HostID)
	connect     func(domainvault.Host)
	tester      ConnectionTester
	credentials HostCredentials

	// Test results are keyed by Host. The maps are mutated only on the UI
	// thread; completed attempts arrive through the lock-protected queue.
	testing         map[model.HostID]bool
	testProblems    map[model.HostID]appconnection.Kind
	testProblemErrs map[model.HostID]error
	testPassed      map[model.HostID]bool
	testMu          sync.Mutex
	testOutcomes    []testOutcome

	// securityKeyProbe reports the system OpenSSH agent's hardware identities.
	// The probe runs once, off the UI thread; FlushSecurityKeys publishes it.
	securityKeyProbe   func(context.Context) appconnection.SecurityKeySummary
	securityKeyStarted bool
	securityKeyMu      sync.Mutex
	securityKeySummary appconnection.SecurityKeySummary
	securityKeyReady   bool

	// knownMu guards knownStale, which a trust decision made on the dial
	// goroutine sets. The list itself is still loaded only on the UI thread.
	knownMu    sync.Mutex
	knownStale bool

	// staleMu guards stale, which a Vault change made off the UI thread (a
	// sync-applied cloud copy) sets. Every list is still loaded only on the
	// UI thread through FlushLists.
	staleMu sync.Mutex
	stale   bool

	editingKey            bool
	keyForm               KeyForm
	pendingDeleteKey      model.KeyID
	editingIdentity       bool
	identityForm          IdentityForm
	pendingDeleteIdentity model.IdentityID
	editingGroup          bool
	groupForm             GroupForm
	pendingDeleteGroup    string
	editingProxy          bool
	proxyForm             ProxyForm
	pendingDeleteProxy    string
	editingNetwork        bool
	networkForm           NetworkProfileForm
	pendingDeleteNetwork  string
	networkImport         networkImportState
	providerActions       NetworkProviderActions

	// Network Provider statuses are produced off the UI thread by the dial
	// goroutine. PostNetworkProviderStatus queues them; the view publishes the
	// queue with FlushNetworkProviderStatus. The map is read only on the UI
	// thread and is guarded anyway so tests may observe it directly.
	networkStatusMu      sync.Mutex
	networkStatusPending []NetworkProviderStatus
	networkStatuses      map[string]NetworkProviderStatus
	pendingDeleteKnown   string

	editingSnippet              bool
	snippetForm                 SnippetForm
	pendingDeleteSnippet        string
	editingSnippetPackage       bool
	snippetPackageForm          SnippetPackageForm
	pendingDeleteSnippetPackage string
	snippetRun                  *SnippetRunForm
	snippetRunMissing           []string
	snippetRunProblem           Problem

	editingNote            bool
	noteForm               NoteForm
	pendingDeleteNote      string
	viewingNote            string
	noteSearch             string
	noteExportPath         string
	noteExportProblem      Problem
	editingNoteGroup       bool
	noteGroupForm          NoteGroupForm
	pendingDeleteNoteGroup string

	// hostChain, proxy, and algorithms are preserved across an edit. They are
	// not exposed in the Host editor yet, so the editor must round-trip them
	// unchanged instead of silently clearing a saved route or negotiation
	// policy.
	hostChain        *domainvault.HostChain
	proxy            *domainvault.ProxyConfig
	legacyAlgorithms bool
	skipEcdsaHostKey bool
	algorithms       *domainvault.AlgorithmOverrides

	secretPassphrase string
	secretConfirm    string
	secretProblem    Problem

	imports        Imports
	importPicker   ImportPicker
	totpPicker     TOTPQRPicker
	importActive   bool
	importPreview  *appvault.ImportPreview
	importName     string
	importData     string
	importFormat   string
	importMaster   string
	importSelected []bool
	importMerge    string
	importOffset   int
	importProblem  Problem
	importOutcome  *ImportOutcome

	exports         Exports
	exportWriter    ExportWriter
	exportActive    bool
	exportFormat    string
	exportScope     string
	exportSecrets   bool
	exportConfirmed bool
	exportProblem   Problem
	exportOutcome   *ExportOutcome
}

// Option customizes a State.
type Option func(*State)

// WithRedrawRequest sets the function called when the Vault surface changes.
func WithRedrawRequest(fn func()) Option {
	return func(s *State) { s.requestRedraw = fn }
}

// WithHostDeleted observes a successful Host deletion. The app uses it to
// release memory-only state keyed by Host, such as its Wallpaper override.
func WithHostDeleted(fn func(model.HostID)) Option {
	return func(s *State) { s.hostDeleted = fn }
}

// WithKeys gives the Vault surface SSH Key management.
func WithKeys(keys Keys) Option {
	return func(s *State) { s.keys = keys }
}

// WithIdentities gives the Vault surface Identity management.
func WithIdentities(identities Identities) Option {
	return func(s *State) { s.identities = identities }
}

// WithSecrets gives the Vault surface the field-secret mode and setup use
// cases. Without it, the surface assumes an OS credential store and hides the
// fallback setup.
func WithSecrets(secrets Secrets) Option {
	return func(s *State) { s.secrets = secrets }
}

// WithConnect gives the Vault surface the action that opens an SSH Session for
// a Host. The app wires the shell's OpenHost; tests wire a fake.
func WithConnect(fn func(domainvault.Host)) Option {
	return func(s *State) { s.connect = fn }
}

// WithConnectionTest gives the Vault surface the one-shot Test connection
// action. The app wires the connection manager; tests wire a fake.
func WithConnectionTest(fn ConnectionTester) Option {
	return func(s *State) { s.tester = fn }
}

// WithSecurityKeyProbe gives the Host editor a way to report the system
// OpenSSH agent's hardware security key state. The app wires the application's
// SecurityKeyService; the probe must not block the UI thread.
func WithSecurityKeyProbe(probe func(context.Context) appconnection.SecurityKeySummary) Option {
	return func(s *State) { s.securityKeyProbe = probe }
}

// testOutcome is the result of a Test connection attempt started off the UI
// thread. FlushTests applies it.
type testOutcome struct {
	id  model.HostID
	err error
}

// NewState returns an empty Vault state. Call Reload to read the Vault.
func NewState(hosts Hosts, opts ...Option) *State {
	state := &State{hosts: hosts}
	for _, opt := range opts {
		opt(state)
	}
	return state
}

// Reload reads every Host from the Vault. It reports storage failures and
// records ProblemInternal for the view.
func (s *State) Reload() error {
	err := s.load()
	s.redraw()
	return err
}

// Items returns the listed Hosts in the repository's order.
func (s *State) Items() []domainvault.Host {
	return s.items
}

// HostCount returns the number of listed Hosts.
func (s *State) HostCount() int { return len(s.items) }

// Selected returns the selected Host's id, or "".
func (s *State) Selected() model.HostID { return s.selected }

// Connect opens the SSH Session for one listed Host. It reports false and
// records a problem when the Host is gone or the shell has no connect action.
// The action receives the effective Host, so group defaults and a selected
// Proxy Profile reach the connection exactly as the list shows them.
func (s *State) Connect(id model.HostID) bool {
	host, ok := s.EffectiveHost(id)
	if !ok {
		s.problem = ProblemNotFound
		s.redraw()
		return false
	}
	if s.connect == nil {
		s.problem = ProblemInternal
		s.redraw()
		return false
	}
	s.problem = ProblemNone
	s.connect(host)
	return true
}

// WithHostCredentials gives the Vault the credential source the Copy
// Credentials action reads.
func WithHostCredentials(source HostCredentials) Option {
	return func(s *State) { s.credentials = source }
}

// CopyCredentials returns the text the Copy Credentials action places on the
// clipboard: the address, the effective username, and the stored password. It
// reports false and records a localized Problem when there is nothing to copy.
func (s *State) CopyCredentials(id model.HostID) (string, bool) {
	host, ok := s.EffectiveHost(id)
	if !ok {
		s.problem = ProblemNotFound
		s.redraw()
		return "", false
	}
	if s.credentials == nil {
		s.problem = ProblemInternal
		s.redraw()
		return "", false
	}
	credentials, err := s.credentials.HostCredentials(context.Background(), id)
	if err != nil {
		s.problem = problemFor(err)
		s.redraw()
		return "", false
	}
	username := credentials.Username
	if username == "" {
		// A Host or group default still names the login even when the
		// credential source only produces a password.
		username = host.Username
	}
	password := strings.TrimSpace(credentials.Password)
	if password == "" {
		s.problem = ProblemNoPassword
		s.redraw()
		return "", false
	}
	address := host.Hostname
	defaultPort := 22
	if host.Protocol == domainvault.ProtocolTelnet {
		defaultPort = 23
	}
	if host.Port != 0 && host.Port != defaultPort {
		address = net.JoinHostPort(host.Hostname, strconv.Itoa(host.Port))
	}
	s.problem = ProblemNone
	s.redraw()
	return fmt.Sprintf("host: %s\nusername: %s\npassword: %s", address, username, password), true
}

// Test starts a Test connection attempt for one listed Host. The dial runs on
// its own goroutine; FlushTests applies the outcome on the UI thread. It
// reports false and records a problem when the Host is gone, the action is not
// wired, or another attempt is already running. The attempt uses the effective
// Host, so it tests the same endpoint the list shows.
func (s *State) Test(id model.HostID) bool {
	host, ok := s.EffectiveHost(id)
	if !ok {
		s.problem = ProblemNotFound
		s.redraw()
		return false
	}
	if s.tester == nil {
		s.problem = ProblemInternal
		s.redraw()
		return false
	}
	if s.testing[id] {
		return false
	}
	if s.testing == nil {
		s.testing = make(map[model.HostID]bool)
		s.testProblems = make(map[model.HostID]appconnection.Kind)
		s.testProblemErrs = make(map[model.HostID]error)
		s.testPassed = make(map[model.HostID]bool)
	}
	s.testing[id] = true
	delete(s.testProblems, id)
	delete(s.testProblemErrs, id)
	delete(s.testPassed, id)
	s.problem = ProblemNone
	s.redraw()

	tester := s.tester
	go func() {
		err := tester(context.Background(), host)
		s.testMu.Lock()
		s.testOutcomes = append(s.testOutcomes, testOutcome{id: id, err: err})
		s.testMu.Unlock()
		s.redraw()
	}()
	return true
}

// FlushTests applies completed Test connection attempts. The view calls it on
// the UI thread before rendering.
func (s *State) FlushTests() {
	s.testMu.Lock()
	outcomes := s.testOutcomes
	s.testOutcomes = nil
	s.testMu.Unlock()

	for _, outcome := range outcomes {
		delete(s.testing, outcome.id)
		if outcome.err != nil {
			s.testProblems[outcome.id] = uiconnection.Kind(outcome.err)
			if s.testProblemErrs == nil {
				s.testProblemErrs = make(map[model.HostID]error)
			}
			s.testProblemErrs[outcome.id] = outcome.err
			continue
		}
		delete(s.testProblemErrs, outcome.id)
		s.testPassed[outcome.id] = true
	}
}

// FlushSecurityKeys starts the one-time OpenSSH agent probe and publishes its
// result. It runs on the UI thread; the probe runs off it and requests a
// redraw when it completes.
func (s *State) FlushSecurityKeys() {
	if s.securityKeyProbe != nil && !s.securityKeyStarted {
		s.securityKeyStarted = true
		probe := s.securityKeyProbe
		go func() {
			summary := probe(context.Background())
			s.securityKeyMu.Lock()
			s.securityKeySummary = summary
			s.securityKeyReady = true
			s.securityKeyMu.Unlock()
			s.redraw()
		}()
	}
}

// SecurityKeyStatus reports the OpenSSH agent's hardware identity state. ok is
// false until the first probe completes, so the editor does not flash a
// failure before the agent has answered.
func (s *State) SecurityKeyStatus() (appconnection.SecurityKeySummary, bool) {
	s.securityKeyMu.Lock()
	defer s.securityKeyMu.Unlock()
	return s.securityKeySummary, s.securityKeyReady
}

// Testing reports whether a Test connection attempt is running for a Host.
func (s *State) Testing(id model.HostID) bool { return s.testing[id] }

// TestSucceeded reports whether the last Test connection attempt reached and
// authenticated the Host.
func (s *State) TestSucceeded(id model.HostID) bool { return s.testPassed[id] }

// TestProblem returns the typed failure of the last Test connection attempt,
// or "" when it succeeded or none has run.
func (s *State) TestProblem(id model.HostID) appconnection.Kind {
	return s.testProblems[id]
}

// TestProblemError returns the last Test connection failure's cause, or nil.
func (s *State) TestProblemError(id model.HostID) error {
	return s.testProblemErrs[id]
}

// Select marks one listed Host as selected. An unknown id clears the
// selection.
func (s *State) Select(id model.HostID) {
	if _, ok := s.find(id); ok {
		s.selected = id
		s.chosen = map[model.HostID]bool{id: true}
	} else {
		s.selected = ""
		s.chosen = nil
	}
	s.redraw()
}

// Editing reports whether the Host editor is open.
func (s *State) Editing() bool { return s.editing }

// Form returns the editor's form for binding. It is valid while Editing.
func (s *State) Form() *Form { return &s.form }

// Problem returns the current failure, if any.
func (s *State) Problem() Problem { return s.problem }

// SecretMode reports how credentials are protected. A surface without a
// secret seam reports OS mode so it does not show fallback setup.
func (s *State) SecretMode() appvault.SecretMode {
	if s.secrets == nil {
		return appvault.SecretModeOS
	}
	return s.secrets.SecretMode()
}

// SecretPassphrase returns the passphrase input for the active setup mode.
func (s *State) SecretPassphrase() *string { return &s.secretPassphrase }

// SecretConfirmation returns the confirmation input for passphrase setup.
func (s *State) SecretConfirmation() *string { return &s.secretConfirm }

// SecretProblem returns the current credential-mode failure.
func (s *State) SecretProblem() Problem { return s.secretProblem }

// SetSecretPassphrase chooses passphrase mode. It reports whether the mode
// was set; the view redraws either way.
func (s *State) SetSecretPassphrase() bool {
	if s.secrets == nil {
		s.secretProblem = ProblemSecretsUnavailable
		s.redraw()
		return false
	}
	if s.secretPassphrase == "" {
		s.secretProblem = ProblemSecretPassphraseRequired
		s.redraw()
		return false
	}
	if s.secretPassphrase != s.secretConfirm {
		s.secretProblem = ProblemSecretPassphraseMismatch
		s.redraw()
		return false
	}
	if err := s.secrets.SetSecretsPassphrase(context.Background(), s.secretPassphrase); err != nil {
		s.secretProblem = secretProblemFor(err)
		s.redraw()
		return false
	}
	s.secretPassphrase = ""
	s.secretConfirm = ""
	s.secretProblem = ProblemNone
	s.redraw()
	return true
}

// UnlockSecrets unwraps a passphrase-mode field key.
func (s *State) UnlockSecrets() bool {
	if s.secrets == nil {
		s.secretProblem = ProblemSecretsUnavailable
		s.redraw()
		return false
	}
	if s.secretPassphrase == "" {
		s.secretProblem = ProblemSecretPassphraseRequired
		s.redraw()
		return false
	}
	if err := s.secrets.UnlockSecrets(context.Background(), s.secretPassphrase); err != nil {
		s.secretProblem = secretProblemFor(err)
		s.redraw()
		return false
	}
	s.secretPassphrase = ""
	s.secretConfirm = ""
	s.secretProblem = ProblemNone
	s.redraw()
	return true
}

// UseSessionSecrets chooses session-only mode when the OS store is
// unavailable.
func (s *State) UseSessionSecrets() bool {
	if s.secrets == nil {
		s.secretProblem = ProblemSecretsUnavailable
		s.redraw()
		return false
	}
	if err := s.secrets.UseSessionSecrets(context.Background()); err != nil {
		s.secretProblem = secretProblemFor(err)
		s.redraw()
		return false
	}
	s.secretPassphrase = ""
	s.secretConfirm = ""
	s.secretProblem = ProblemNone
	s.redraw()
	return true
}

// PendingDelete returns the Host awaiting delete confirmation, or "".
func (s *State) PendingDelete() model.HostID { return s.pendingDelete }

// BeginCreate opens the editor with a new Host.
func (s *State) BeginCreate() {
	s.closeEntityEditors()
	s.editing = true
	s.form = Form{
		Protocol:     string(domainvault.ProtocolSSH),
		AuthMethod:   string(domainvault.HostAuthAuto),
		FileProtocol: string(domainvault.FileProtocolAuto),
	}
	s.applyVNCDefaults()
	s.problem = ProblemNone
	s.pendingDelete = ""
	s.hostChain = nil
	s.proxy = nil
	s.legacyAlgorithms = false
	s.skipEcdsaHostKey = false
	s.algorithms = nil
	s.redraw()
}

// BeginEdit opens the editor with a listed Host's values. It reports false
// when the Host is not listed.
func (s *State) BeginEdit(id model.HostID) bool {
	host, ok := s.find(id)
	if !ok {
		return false
	}
	// A blank protocol has always meant SSH and the transport input spelling
	// "ssh" means plain SSH. The editor shows the effective pair so a
	// hand-edited or older record does not hide the SSH-only controls.
	host = domainvault.NormalizeHost(host)
	s.closeEntityEditors()
	s.editing = true
	s.selected = host.ID
	s.problem = ProblemNone
	s.pendingDelete = ""
	s.form = Form{
		ID:       host.ID,
		Label:    host.Label,
		Hostname: host.Hostname,
		Port:     hostPortText(host),
		Username: host.Username,
		Protocol: string(host.Protocol),
		// The raw stored transport, not a display label: an unknown value must
		// reach Save and be rejected instead of being rewritten as plain SSH.
		Transport:      string(host.Transport),
		Group:          host.Group,
		Tags:           strings.Join(host.Tags, ", "),
		Notes:          host.Notes,
		Pinned:         host.Pinned,
		StartupCommand: host.StartupCommand,
		// The stored password and authenticator are never loaded into the
		// form. Leaving the fields blank keeps the existing encrypted values.
		HasPassword:            host.HasPassword,
		HasTOTP:                host.HasTOTP,
		IdentityID:             string(host.IdentityID),
		KeyID:                  string(host.KeyID),
		AuthMethod:             string(host.AuthMethod),
		UseSSHAgent:            host.UseSSHAgent,
		RequiresMFA:            host.RequiresMFA,
		ProxyProfileID:         host.ProxyProfileID,
		DirectProxy:            host.DirectProxy,
		NetworkProfileID:       host.NetworkProfileID,
		X11Forwarding:          host.X11Forwarding,
		X11WarningAcknowledged: host.X11WarningAcknowledged,
		// A stored true is an explicit preference even on records written
		// before the marker existed; a stored false alone means "unset".
		X11ForwardingSet: host.X11ForwardingSet || host.X11Forwarding,
		FileProtocol:     string(domainvault.NormalizeFileProtocol(host.SFTPFileProtocol)),
		SFTPSudo:         host.SFTPSudo,
		NetworkDevice:    host.IsNetworkDevice(),
		AutoAttachTmux:   host.AutoAttachTmux,
		NewlineMode:      string(host.NewlineMode),
		BackspaceMode:    string(host.BackspaceMode),
		LineEditingMode:  string(host.LineEditingMode),
		MoshServerPath:   host.MoshServerPath,
		ETPort:           etPortText(host),
		HasVNCPassword:   host.HasVNCPassword,
	}
	s.applyVNCForm(host)
	s.hostChain = domainvault.CloneHostChain(host.HostChain)
	s.proxy = domainvault.CloneProxy(host.Proxy)
	s.legacyAlgorithms = host.LegacyAlgorithms
	s.skipEcdsaHostKey = host.SkipEcdsaHostKey
	s.algorithms = domainvault.CloneAlgorithms(host.Algorithms)
	if s.form.AuthMethod == "" {
		s.form.AuthMethod = string(domainvault.HostAuthAuto)
	}
	s.inheritHostX11(host)
	s.redraw()
	return true
}

// inheritHostX11 fills the editor with the Host Group's X11 default when the
// Host has no explicit choice of its own. The form shows the effective value
// so the checkbox matches what a Session would do, while X11ForwardingSet
// stays false: saving an untouched form must not turn the inheritance into an
// explicit choice.
func (s *State) inheritHostX11(host domainvault.Host) {
	if s.form.X11ForwardingSet {
		return
	}
	defaults := domainvault.ResolveGroupDefaults(s.groupItems, host.Group)
	protocol := host.Protocol
	if protocol == "" {
		protocol = defaults.Protocol
	}
	if protocol == "" {
		protocol = domainvault.ProtocolSSH
	}
	// X11 needs a plain SSH connection; Mosh and ET bring their own session
	// layer and cannot carry it.
	if protocol != domainvault.ProtocolSSH ||
		host.Transport != domainvault.TransportPlain || !defaults.X11Enabled() {
		return
	}
	s.form.X11Forwarding = true
	s.form.X11WarningAcknowledged = true
	s.form.X11Inherited = true
}

// HostProxy returns a copy of the editor's inline Proxy transport, or nil when
// the Host has none. The copy keeps an editor from changing the stored value
// before Save, and the shared draft round-trips it verbatim when the user edits
// another field.
func (s *State) HostProxy() *domainvault.ProxyConfig {
	return domainvault.CloneProxy(s.proxy)
}

// SetHostProxy replaces the editor's inline Proxy transport. A nil value
// clears it; the explicit Profile reference and Direct choice are separate
// form fields.
func (s *State) SetHostProxy(proxy *domainvault.ProxyConfig) {
	s.proxy = domainvault.CloneProxy(proxy)
}

// BeginDuplicate opens the Host editor with a copy of a listed Host. Identity,
// the pinned flag, and every stored credential are dropped so Save creates a
// second Host instead of overwriting the first; the label carries the
// original's copy suffix until the user renames it.
func (s *State) BeginDuplicate(id model.HostID, suffix string) bool {
	if !s.BeginEdit(id) {
		return false
	}
	s.form.ID = ""
	s.form.Pinned = false
	// A copy has no credential of its own: the source's encrypted values are
	// keyed by its ID and are never inherited.
	s.form.HasPassword = false
	s.form.VNCPassword = ""
	s.form.HasVNCPassword = false
	s.form.TOTP = ""
	s.form.HasTOTP = false
	s.form.ClearTOTP = false
	if s.proxy != nil {
		s.proxy = domainvault.CloneProxy(s.proxy)
		s.proxy.Password = ""
		s.proxy.HasPassword = false
	}
	if suffix = strings.TrimSpace(suffix); suffix != "" {
		s.form.Label = strings.TrimSpace(s.form.Label + " (" + suffix + ")")
	}
	s.redraw()
	return true
}

// SetX11Forwarding updates the editor's X11 preference. Any call records an
// explicit Host choice, including an explicit off, so it wins over a Host
// Group default instead of inheriting it. Turning X11 off clears the security
// acknowledgement, so re-enabling it requires the user to acknowledge the
// warning again.
func (s *State) SetX11Forwarding(enabled bool) {
	s.form.X11Forwarding = enabled
	s.form.X11ForwardingSet = true
	s.form.X11Inherited = false
	if !enabled {
		s.form.X11WarningAcknowledged = false
	}
}

// applyVNCDefaults resets the editor's VNC fields to the values a new VNC
// Host starts from. It never touches the SSH credential fields.
func (s *State) applyVNCDefaults() {
	defaults := domainvault.DefaultVNCConfig()
	s.form.VNCInputMode = string(defaults.DisplayMode)
	s.form.VNCDisplay = ""
	s.form.VNCFitMode = string(defaults.FitMode)
	s.form.VNCViewOnly = defaults.ViewOnly
	s.form.VNCShared = defaults.Shared
	s.form.VNCCursorMode = string(defaults.CursorMode)
	s.form.VNCPlaintextAcknowledged = defaults.PlaintextWarningAcknowledged
	s.form.VNCWebSocket = defaults.WebSocket
	s.form.VNCWebSocketPath = defaults.WebSocketPath
	s.form.VNCWebSocketSecure = defaults.WebSocketSecure
}

// applyVNCForm fills the editor from a saved VNC configuration. A VNC Host
// presents its stored TCP port as a display number when the saved input mode
// asks for one; another protocol clears the whole section.
func (s *State) applyVNCForm(host domainvault.Host) {
	if host.Protocol != domainvault.ProtocolVNC {
		s.applyVNCDefaults()
		s.form.VNCPassword = ""
		s.form.HasVNCPassword = false
		return
	}
	config := domainvault.NormalizeVNCConfig(host.VNC)
	s.form.VNCInputMode = string(config.DisplayMode)
	s.form.VNCFitMode = string(config.FitMode)
	s.form.VNCViewOnly = config.ViewOnly
	s.form.VNCShared = config.Shared
	s.form.VNCCursorMode = string(config.CursorMode)
	s.form.VNCPlaintextAcknowledged = config.PlaintextWarningAcknowledged
	s.form.VNCWebSocket = config.WebSocket
	s.form.VNCWebSocketPath = config.WebSocketPath
	s.form.VNCWebSocketSecure = config.WebSocketSecure
	s.form.VNCDisplay = ""
	if display, ok := domainvault.VNCDisplayForPort(host.Port); ok {
		s.form.VNCDisplay = strconv.Itoa(display)
	}
}

// SetVNCInputMode switches the display-number and raw-port controls while
// carrying the current endpoint across, so the same server stays selected.
func (s *State) SetVNCInputMode(mode string) {
	next := string(domainvault.NormalizeDisplayMode(domainvault.VNCDisplayMode(mode)))
	if next == s.form.VNCInputMode {
		return
	}
	switch domainvault.VNCDisplayMode(next) {
	case domainvault.VNCPort:
		if strings.TrimSpace(s.form.VNCDisplay) == "" {
			s.form.Port = ""
			break
		}
		display, ok := parseVNCDisplayNumber(s.form.VNCDisplay)
		if !ok {
			// A malformed display must not become a raw port. Keep the
			// display-mode text so Save still reports and rejects it.
			s.problem = ProblemVNCDisplay
			return
		}
		port, ok := domainvault.VNCPortForDisplay(display)
		if !ok {
			// An out-of-range display (including a negative one) must not be
			// laundered into a port outside the VNC display range. Keep the
			// current endpoint and the invalid text so Save still rejects it.
			s.problem = ProblemVNCDisplayRange
			return
		}
		s.form.Port = strconv.Itoa(port)
	case domainvault.VNCDisplayNumber:
		if port, err := strconv.Atoi(strings.TrimSpace(s.form.Port)); err == nil && port != 0 {
			s.form.VNCDisplay = strconv.Itoa(port - domainvault.VNCDisplayBasePort)
		} else {
			s.form.VNCDisplay = ""
		}
	}
	s.form.VNCInputMode = next
}

// SetVNCWebSocket switches the Host between raw RFB and a noVNC/websockify
// endpoint. A WebSocket endpoint is an HTTP port, so enabling it moves the
// editor to port input and seeds websockify's 6080 while the endpoint is still
// in the VNC display range. Disabling it restores display 0 when the port is
// still that WebSocket default.
func (s *State) SetVNCWebSocket(enabled bool) {
	s.form.VNCWebSocket = enabled
	if !enabled {
		s.form.VNCWebSocketPath = ""
		s.form.VNCWebSocketSecure = false
		if strings.TrimSpace(s.form.Port) == strconv.Itoa(domainvault.VNCDefaultWebSocketPort) {
			s.form.Port = strconv.Itoa(domainvault.VNCDisplayBasePort)
			s.form.VNCInputMode = string(domainvault.VNCDisplayNumber)
			s.form.VNCDisplay = "0"
		}
		return
	}
	port := strings.TrimSpace(s.form.Port)
	if domainvault.NormalizeDisplayMode(domainvault.VNCDisplayMode(s.form.VNCInputMode)) ==
		domainvault.VNCDisplayNumber {
		// The visible endpoint is the display field, so a Port left over from
		// another protocol is not the endpoint. A blank display means the
		// default display, and a malformed one cannot become an HTTP port.
		port = ""
		if display, ok := parseVNCDisplayNumber(s.form.VNCDisplay); ok {
			if resolved, ok := domainvault.VNCPortForDisplay(display); ok {
				port = strconv.Itoa(resolved)
			}
		}
	}
	parsed, err := strconv.Atoi(port)
	if err != nil || parsed == 0 ||
		(parsed >= domainvault.VNCDisplayBasePort &&
			parsed <= domainvault.VNCDisplayBasePort+domainvault.VNCDisplayMax) {
		s.form.Port = strconv.Itoa(domainvault.VNCDefaultWebSocketPort)
	}
	s.form.VNCInputMode = string(domainvault.VNCPort)
	s.form.VNCDisplay = ""
}

// parseVNCDisplayNumber reads a display number typed as "1" or ":1".
func parseVNCDisplayNumber(text string) (int, bool) {
	text = strings.TrimSpace(text)
	text = strings.TrimPrefix(text, ":")
	if text == "" {
		return 0, false
	}
	display, err := strconv.Atoi(text)
	if err != nil {
		return 0, false
	}
	return display, true
}

// SetHostProtocol records the Host editor's protocol and clears settings that
// belong to the previous protocol. A hidden control must never leave a value
// behind that Save would persist: file-transfer settings, X11, and SSH-only
// credentials all follow the protocol. Route fields survive a switch to Telnet
// or VNC because SSH jumps and a proxy can still carry the stream.
func (s *State) SetHostProtocol(protocol string) {
	previous := domainvault.Protocol(s.form.Protocol)
	s.form.Protocol = protocol
	if protocol != string(domainvault.ProtocolSSH) {
		// A transport belongs to SSH; another protocol has no control for it.
		s.form.Transport = ""
	}
	if protocol == string(domainvault.ProtocolVNC) && previous != domainvault.ProtocolVNC {
		// Entering VNC starts from the viewer defaults. A typed VNC password
		// from an earlier VNC edit is not carried over a protocol switch.
		s.applyVNCDefaults()
		s.form.VNCPassword = ""
	}
	if protocol != string(domainvault.ProtocolVNC) && previous == domainvault.ProtocolVNC {
		// Leaving VNC hides every VNC control. Configuration is cleared and
		// the SSH credential fields are left exactly as they were.
		s.applyVNCDefaults()
		s.form.VNCPassword = ""
		s.form.HasVNCPassword = false
	}
	s.clearHostTransportScopedValues()
}

// SetHostTransport records the SSH transport and clears values the newly
// hidden controls would otherwise save. A protocol other than SSH keeps no
// transport.
func (s *State) SetHostTransport(transport string) {
	if s.form.Protocol != string(domainvault.ProtocolSSH) {
		transport = ""
	}
	s.form.Transport = transport
	s.clearHostTransportScopedValues()
}

// hostFormDraft is the protocol/transport pair the editor currently shows. Its
// capability methods make the visibility rules agree with the domain.
func (s *State) hostFormDraft() domainvault.Draft {
	return domainvault.Draft{
		Protocol:  domainvault.Protocol(s.form.Protocol),
		Transport: domainvault.Transport(s.form.Transport),
	}
}

// HostFormCapabilities resolves the editor's current protocol and transport.
// The view reads it instead of comparing protocol names.
func (s *State) HostFormCapabilities() domainvault.HostCapabilities {
	return s.hostFormDraft().Capabilities()
}

// HostFormPlainSSH reports whether the editor is on plain SSH. Controls that
// only a plain SSH login shell can use are hidden for Mosh and ET.
func (s *State) HostFormPlainSSH() bool {
	return domainvault.Protocol(s.form.Protocol) == domainvault.ProtocolSSH &&
		domainvault.Transport(s.form.Transport) == domainvault.TransportPlain
}

// clearHostTransportScopedValues drops every value whose control the current
// protocol and transport hide. A switch must never leave a setting on the
// record that its Session never reads.
func (s *State) clearHostTransportScopedValues() {
	draft := s.hostFormDraft()
	capabilities := draft.Capabilities()
	plainSSH := draft.Protocol == domainvault.ProtocolSSH &&
		draft.Transport == domainvault.TransportPlain
	if !capabilities.X11 {
		// X11 has no control on this transport, so neither a shown value nor
		// an inherited one may survive Save. Ownership is dropped too: the
		// preference was never a choice the user could see.
		s.form.X11Forwarding = false
		s.form.X11WarningAcknowledged = false
		s.form.X11ForwardingSet = false
		s.form.X11Inherited = false
	}
	if !capabilities.FileTransfer {
		s.form.FileProtocol = string(domainvault.FileProtocolAuto)
		s.form.SFTPSudo = false
	}
	if !capabilities.Proxy {
		s.form.ProxyProfileID = ""
		s.form.NetworkProfileID = ""
	}
	if !plainSSH {
		s.form.NetworkDevice = false
		s.form.AutoAttachTmux = false
	}
	if draft.Transport != domainvault.TransportMosh {
		s.form.MoshServerPath = ""
	}
	if draft.Transport != domainvault.TransportET {
		s.form.ETPort = ""
	}
	if plainSSH {
		// X11 becomes visible again with plain SSH. Re-resolve the Host
		// Group's default so the checkbox shows the value a Session would use
		// instead of staying at the off the hidden control left behind.
		s.inheritHostX11(domainvault.Host{
			Group:    s.form.Group,
			Protocol: domainvault.ProtocolSSH,
		})
	}
	if !capabilities.SSHAuth {
		s.form.IdentityID = ""
		s.form.KeyID = ""
		s.form.AuthMethod = string(domainvault.HostAuthAuto)
		s.form.UseSSHAgent = false
		s.form.RequiresMFA = false
	}
}

// SetGroupProtocol records the Host Group editor's protocol. Telnet groups do
// not authenticate over SSH, so their SSH-only defaults are cleared instead of
// being inherited silently by member Hosts.
func (s *State) SetGroupProtocol(protocol string) {
	s.groupForm.Protocol = protocol
	if !domainvault.Protocol(protocol).UsesSSHAuth() {
		s.groupForm.IdentityID = ""
		s.groupForm.KeyID = ""
		s.groupForm.AuthMethod = ""
		s.groupForm.UseSSHAgent = false
		s.groupForm.RequiresMFA = false
		// X11 runs over SSH, and its controls are hidden for another protocol.
		s.groupForm.X11Forwarding = false
		s.groupForm.X11WarningAcknowledged = false
		// A jump chain carries an SSH session, so a hidden chain control must
		// not keep hops Save would persist.
		s.groupForm.HostChain = nil
	}
}

// CancelEdit closes the editor without saving.
func (s *State) CancelEdit() {
	s.editing = false
	s.form = Form{}
	s.hostChain = nil
	s.proxy = nil
	s.legacyAlgorithms = false
	s.skipEcdsaHostKey = false
	s.algorithms = nil
	s.problem = ProblemNone
	s.redraw()
}

// SaveOutcome reports what one Save did. Saved is true once the Host record
// was written; RefreshErr is the list refresh that follows a successful
// write. Validation and write failures leave Saved false and the editor open
// with its Problem, exactly as Save does on the desktop.
type SaveOutcome struct {
	Host       domainvault.Host
	Saved      bool
	RefreshErr error
}

// Save validates the form through the application service and persists the
// Host. Validation, conflict, and storage failures are reported through
// Problem; the editor stays open so the user can correct the input.
func (s *State) Save() error {
	_ = s.SaveWithOutcome()
	return nil
}

// SaveWithOutcome is Save with the write and the list refresh separated. The
// desktop closes only after both succeed. A surface that must close on a
// successful write even when the refresh fails — the phone editor, which then
// re-reads its own list and never connects — uses the flags instead of
// guessing from Problem.
func (s *State) SaveWithOutcome() SaveOutcome {
	draft, problem := s.draft()
	if problem != ProblemNone {
		s.problem = problem
		s.redraw()
		return SaveOutcome{}
	}

	var host domainvault.Host
	var err error
	if s.form.ID == "" {
		host, err = s.hosts.Create(context.Background(), draft)
	} else {
		host, err = s.hosts.Update(context.Background(), s.form.ID, draft)
	}
	if err != nil {
		s.problem = problemFor(err)
		s.redraw()
		return SaveOutcome{}
	}

	if err := s.load(); err != nil {
		s.redraw()
		return SaveOutcome{Host: host, Saved: true, RefreshErr: err}
	}
	s.editing = false
	s.form = Form{}
	s.hostChain = nil
	s.proxy = nil
	s.legacyAlgorithms = false
	s.skipEcdsaHostKey = false
	s.algorithms = nil
	s.problem = ProblemNone
	s.redraw()
	return SaveOutcome{Host: host, Saved: true}
}

// RequestDelete opens the confirmation for one Host.
func (s *State) RequestDelete(id model.HostID) {
	s.pendingDelete = id
	s.problem = ProblemNone
	s.redraw()
}

// CancelDelete closes the delete confirmation.
func (s *State) CancelDelete() {
	s.pendingDelete = ""
	s.redraw()
}

// ConfirmDelete deletes the Host awaiting confirmation. Deletion never
// cascades to another Vault record.
func (s *State) ConfirmDelete() error {
	if s.pendingDelete == "" {
		return nil
	}
	id := s.pendingDelete
	s.pendingDelete = ""
	if err := s.hosts.Delete(context.Background(), id); err != nil {
		if errors.Is(err, appvault.ErrNotFound) {
			// The Host is already gone. A write outside this surface, such as
			// an MCP client or a sync apply, removed it after the card was
			// drawn. Reload so the stale card and its Recently Connected
			// shortcut disappear instead of keeping a record that can never
			// be deleted again.
			if loadErr := s.load(); loadErr == nil {
				s.problem = ProblemNone
			}
		} else {
			s.problem = problemFor(err)
		}
		s.redraw()
		return nil
	}
	if s.hostDeleted != nil {
		s.hostDeleted(id)
	}
	if s.selected == id {
		s.selected = ""
	}
	if err := s.load(); err != nil {
		s.redraw()
		return nil
	}
	s.problem = ProblemNone
	s.redraw()
	return nil
}

// TogglePinned flips a Host's Pinned preference through an update, so the
// preference survives restart with the Host.
func (s *State) TogglePinned(id model.HostID) error {
	host, ok := s.find(id)
	if !ok {
		s.problem = ProblemNotFound
		s.redraw()
		return nil
	}
	if _, err := s.hosts.Update(context.Background(), id, draftFromHost(host, !host.Pinned)); err != nil {
		s.problem = problemFor(err)
		s.redraw()
		return nil
	}
	if err := s.load(); err != nil {
		s.redraw()
		return nil
	}
	s.problem = ProblemNone
	s.redraw()
	return nil
}

// load refreshes the Host list without requesting a redraw.
func (s *State) load() error {
	hosts, err := s.hosts.List(context.Background())
	if err != nil {
		s.problem = ProblemInternal
		return err
	}
	s.items = hosts
	if s.selected != "" {
		if _, ok := s.find(s.selected); !ok {
			s.selected = ""
		}
	}
	for id := range s.chosen {
		if _, ok := s.find(id); !ok {
			delete(s.chosen, id)
		}
	}
	if s.keys != nil {
		keys, err := s.keys.ListKeys(context.Background())
		if err != nil {
			s.problem = ProblemInternal
			return err
		}
		s.keyItems = keys
	}
	if s.identities != nil {
		identities, err := s.identities.ListIdentities(context.Background())
		if err != nil {
			s.problem = ProblemInternal
			return err
		}
		s.identityItems = identities
	}
	if s.groups != nil {
		groups, err := s.groups.ListGroups(context.Background())
		if err != nil {
			s.problem = ProblemInternal
			return err
		}
		s.groupItems = groups
	}
	if s.proxies != nil {
		proxies, err := s.proxies.ListProxyProfiles(context.Background())
		if err != nil {
			s.problem = ProblemInternal
			return err
		}
		s.proxyItems = proxies
	}
	if s.networks != nil {
		networks, err := s.networks.ListNetworkProfiles(context.Background())
		if err != nil {
			s.problem = ProblemInternal
			return err
		}
		s.networkItems = networks
	}
	if s.snippets != nil {
		snippets, err := s.snippets.ListSnippets(context.Background())
		if err != nil {
			s.problem = ProblemInternal
			return err
		}
		s.snippetItems = snippets
		packages, err := s.snippets.ListSnippetPackages(context.Background())
		if err != nil {
			s.problem = ProblemInternal
			return err
		}
		s.snippetPackageItems = packages
	}
	if s.notes != nil {
		notes, err := s.notes.ListNotes(context.Background())
		if err != nil {
			s.problem = ProblemInternal
			return err
		}
		s.noteItems = notes
		groups, err := s.notes.ListNoteGroups(context.Background())
		if err != nil {
			s.problem = ProblemInternal
			return err
		}
		s.noteGroupItems = groups
		if s.viewingNote != "" {
			if _, ok := s.NoteByID(s.viewingNote); !ok {
				s.viewingNote = ""
			}
		}
		if s.pendingDeleteNote != "" {
			if _, ok := s.NoteByID(s.pendingDeleteNote); !ok {
				s.pendingDeleteNote = ""
			}
		}
	}
	if err := s.loadKnownHosts(); err != nil {
		return err
	}
	return nil
}

// find returns the listed Host with id.
func (s *State) find(id model.HostID) (domainvault.Host, bool) {
	for _, host := range s.items {
		if host.ID == id {
			return host, true
		}
	}
	return domainvault.Host{}, false
}

// hostPortText returns the editor's Port text. A zero Port means the Host
// inherits its Host Group's port, so it stays blank rather than showing a
// default that would silently become the Host's own value.
func hostPortText(host domainvault.Host) string {
	if host.Port == 0 {
		return ""
	}
	return strconv.Itoa(host.Port)
}

// etPortText returns the editor's ET port text. Zero means the 2022 default,
// so it stays blank rather than showing a value the Host does not store.
func etPortText(host domainvault.Host) string {
	if host.ETPort == 0 {
		return ""
	}
	return strconv.Itoa(host.ETPort)
}

// HostPortPlaceholder is the Port field's hint: the effective default for the
// protocol and Host Group currently selected in the editor. A blank field
// still means "inherit", so the stored value stays empty; the hint shows what
// a connection would use (a group port when one is set, otherwise 22 for SSH,
// 23 for Telnet, and 5900 for VNC).
func (s *State) HostPortPlaceholder() string {
	defaults := domainvault.ResolveGroupDefaults(s.groupItems, s.form.Group)
	protocol := domainvault.Protocol(s.form.Protocol)
	if protocol == "" {
		protocol = domainvault.ProtocolSSH
	}
	if protocol == domainvault.ProtocolVNC && s.form.VNCWebSocket {
		// A WebSocket endpoint is an HTTP port; a group's RFB port default
		// cannot apply.
		return strconv.Itoa(domainvault.VNCDefaultWebSocketPort)
	}
	return portPlaceholder(protocol, defaults.Port)
}

// GroupPortPlaceholder is the Host Group editor's Port hint. A group inherits
// from its parent groups, so the parent chain supplies the port and protocol
// before the protocol default applies.
func (s *State) GroupPortPlaceholder() string {
	defaults := domainvault.ResolveGroupDefaults(s.groupItems,
		domainvault.ParentGroupPath(s.groupForm.Path))
	protocol := domainvault.Protocol(s.groupForm.Protocol)
	if protocol == "" {
		protocol = defaults.Protocol
	}
	if protocol == "" {
		protocol = domainvault.ProtocolSSH
	}
	return portPlaceholder(protocol, defaults.Port)
}

// portPlaceholder renders the effective default port a blank field inherits.
// A protocol with no TCP port shows no hint.
func portPlaceholder(protocol domainvault.Protocol, inherited int) string {
	if port := domainvault.EffectivePort(protocol, inherited); port > 0 {
		return strconv.Itoa(port)
	}
	return ""
}

// draftFromHost turns a Host into the draft an edit would submit, optionally
// changing its Pinned preference.
func draftFromHost(host domainvault.Host, pinned bool) domainvault.Draft {
	return domainvault.Draft{
		Label:                  host.Label,
		Hostname:               host.Hostname,
		Port:                   host.Port,
		Username:               host.Username,
		Protocol:               host.Protocol,
		Transport:              host.Transport,
		Group:                  host.Group,
		Tags:                   host.Tags,
		Notes:                  host.Notes,
		Pinned:                 pinned,
		StartupCommand:         host.StartupCommand,
		IdentityID:             host.IdentityID,
		KeyID:                  host.KeyID,
		AuthMethod:             host.AuthMethod,
		UseSSHAgent:            host.UseSSHAgent,
		RequiresMFA:            host.RequiresMFA,
		X11Forwarding:          host.X11Forwarding,
		X11WarningAcknowledged: host.X11WarningAcknowledged,
		X11ForwardingSet:       host.X11ForwardingSet || host.X11Forwarding,
		HostChain:              domainvault.CloneHostChain(host.HostChain),
		Proxy:                  domainvault.CloneProxy(host.Proxy),
		ProxyProfileID:         host.ProxyProfileID,
		DirectProxy:            host.DirectProxy,
		NetworkProfileID:       host.NetworkProfileID,
		LegacyAlgorithms:       host.LegacyAlgorithms,
		SkipEcdsaHostKey:       host.SkipEcdsaHostKey,
		Algorithms:             domainvault.CloneAlgorithms(host.Algorithms),
		SFTPFileProtocol:       domainvault.NormalizeFileProtocol(host.SFTPFileProtocol),
		SFTPSudo:               host.SFTPSudo,
		DeviceType:             host.DeviceType,
		AutoAttachTmux:         host.AutoAttachTmux,
		NewlineMode:            host.NewlineMode,
		BackspaceMode:          host.BackspaceMode,
		LineEditingMode:        host.LineEditingMode,
		MoshServerPath:         host.MoshServerPath,
		ETPort:                 host.ETPort,
		VNC:                    domainvault.CloneVNCConfig(host.VNC),
	}
}

// draft turns the form into a domain draft, decoding the fields that the
// editor keeps as text.
func (s *State) draft() (domainvault.Draft, Problem) {
	protocol := domainvault.Protocol(s.form.Protocol)
	port := 0
	var vncConfig *domainvault.VNCConfig
	if protocol == domainvault.ProtocolVNC {
		displayMode := domainvault.VNCDisplayMode(s.form.VNCInputMode)
		if s.form.VNCWebSocket {
			// A WebSocket endpoint is an HTTP port; a display number cannot
			// describe it, so the editor persists port input.
			displayMode = domainvault.VNCPort
		}
		config := domainvault.NormalizeVNCConfig(&domainvault.VNCConfig{
			DisplayMode:                  displayMode,
			FitMode:                      domainvault.VNCFitMode(s.form.VNCFitMode),
			ViewOnly:                     s.form.VNCViewOnly,
			Shared:                       s.form.VNCShared,
			CursorMode:                   domainvault.VNCCursorMode(s.form.VNCCursorMode),
			PlaintextWarningAcknowledged: s.form.VNCPlaintextAcknowledged,
			WebSocket:                    s.form.VNCWebSocket,
			WebSocketPath:                s.form.VNCWebSocketPath,
			WebSocketSecure:              s.form.VNCWebSocketSecure,
		})
		if config.WebSocket && !domainvault.ValidVNCWebSocketPath(config.WebSocketPath) {
			return domainvault.Draft{}, ProblemVNCWebSocketPath
		}
		vncConfig = config
		if config.DisplayMode == domainvault.VNCDisplayNumber {
			text := strings.TrimSpace(s.form.VNCDisplay)
			text = strings.TrimPrefix(text, ":")
			if text != "" {
				display, err := strconv.Atoi(text)
				if err != nil || display < 0 {
					return domainvault.Draft{}, ProblemVNCDisplay
				}
				if display > domainvault.VNCDisplayMax {
					return domainvault.Draft{}, ProblemVNCDisplayRange
				}
				port = domainvault.VNCDisplayBasePort + display
			}
		} else {
			trimmed := strings.TrimSpace(s.form.Port)
			if trimmed != "" {
				parsed, err := strconv.Atoi(trimmed)
				if err != nil {
					return domainvault.Draft{}, ProblemPortInvalid
				}
				port = parsed
			}
		}
		if s.form.VNCWebSocket && port == 0 {
			// A blank WebSocket port inherits websockify's default, not the
			// RFB display port a group or the protocol would supply.
			port = domainvault.VNCDefaultWebSocketPort
		}
	} else if trimmed := strings.TrimSpace(s.form.Port); trimmed != "" {
		parsed, err := strconv.Atoi(trimmed)
		if err != nil {
			return domainvault.Draft{}, ProblemPortInvalid
		}
		port = parsed
	}

	etPort := 0
	if domainvault.Transport(s.form.Transport) == domainvault.TransportET {
		if trimmed := strings.TrimSpace(s.form.ETPort); trimmed != "" {
			parsed, err := strconv.Atoi(trimmed)
			if err != nil {
				return domainvault.Draft{}, ProblemETPort
			}
			etPort = parsed
		}
	}

	var tags []string
	if strings.TrimSpace(s.form.Tags) != "" {
		for _, tag := range strings.Split(s.form.Tags, ",") {
			tags = append(tags, tag)
		}
	}

	// An enabled X11 value is an explicit Host choice even when a form was
	// filled without the ownership flag; only an explicit off needs the
	// marker to avoid being read as "inherit the group default". A value the
	// editor only displayed from the group is not saved at all, so the Host
	// keeps following the group.
	inheritedX11 := s.form.X11Inherited && !s.form.X11ForwardingSet
	// A VNC Host never submits the SSH password, even if a value typed before
	// a protocol switch is still in the hidden field.
	password := s.form.Password
	vncPassword := s.form.VNCPassword
	if protocol == domainvault.ProtocolVNC {
		password = ""
	} else {
		vncPassword = ""
	}
	return domainvault.Draft{
		Label:                  s.form.Label,
		Hostname:               s.form.Hostname,
		Port:                   port,
		Username:               s.form.Username,
		Protocol:               protocol,
		Transport:              domainvault.Transport(s.form.Transport),
		Group:                  s.form.Group,
		Tags:                   tags,
		Notes:                  s.form.Notes,
		Pinned:                 s.form.Pinned,
		StartupCommand:         s.form.StartupCommand,
		Password:               password,
		VNCPassword:            vncPassword,
		TOTP:                   s.form.TOTP,
		ClearTOTP:              s.form.ClearTOTP,
		IdentityID:             model.IdentityID(s.form.IdentityID),
		KeyID:                  model.KeyID(s.form.KeyID),
		AuthMethod:             domainvault.HostAuthMethod(s.form.AuthMethod),
		UseSSHAgent:            s.form.UseSSHAgent,
		RequiresMFA:            s.form.RequiresMFA,
		X11Forwarding:          s.form.X11Forwarding && !inheritedX11,
		X11WarningAcknowledged: s.form.X11WarningAcknowledged && s.form.X11Forwarding && !inheritedX11,
		X11ForwardingSet:       s.form.X11ForwardingSet || (s.form.X11Forwarding && !inheritedX11),
		// The editor does not expose routing yet. Round-trip the saved chain
		// and proxy so editing another field cannot erase them.
		HostChain:        domainvault.CloneHostChain(s.hostChain),
		Proxy:            domainvault.CloneProxy(s.proxy),
		ProxyProfileID:   s.form.ProxyProfileID,
		DirectProxy:      s.form.DirectProxy,
		NetworkProfileID: s.form.NetworkProfileID,
		LegacyAlgorithms: s.legacyAlgorithms,
		SkipEcdsaHostKey: s.skipEcdsaHostKey,
		Algorithms:       domainvault.CloneAlgorithms(s.algorithms),
		SFTPFileProtocol: domainvault.FileProtocol(s.form.FileProtocol),
		SFTPSudo:         s.form.SFTPSudo,
		DeviceType:       formDeviceType(s.form.NetworkDevice, s.form.Protocol, s.form.Transport),
		AutoAttachTmux:   formAutoAttachTmux(s.form.AutoAttachTmux, s.form.NetworkDevice, s.form.Protocol, s.form.Transport),
		NewlineMode:      modelterminal.NewlineMode(s.form.NewlineMode),
		BackspaceMode:    modelterminal.BackspaceMode(s.form.BackspaceMode),
		LineEditingMode:  modelterminal.LineEditingMode(s.form.LineEditingMode),
		MoshServerPath:   s.form.MoshServerPath,
		ETPort:           etPort,
		VNC:              vncConfig,
	}, ProblemNone
}

// formDeviceType maps the editor's checkbox onto the Host record. The mode is
// offered only for SSH, so a hidden checkbox can never save it for another
// protocol.
func formDeviceType(enabled bool, protocol, transport string) domainvault.DeviceType {
	if enabled && domainvault.Protocol(protocol) == domainvault.ProtocolSSH &&
		domainvault.Transport(transport) == domainvault.TransportPlain {
		return domainvault.DeviceTypeNetwork
	}
	return domainvault.DeviceTypeDefault
}

// formAutoAttachTmux maps the editor's checkbox onto the Host record. tmux
// wraps an interactive POSIX login shell, so neither another protocol, an SSH
// transport, nor network-device mode may save it.
func formAutoAttachTmux(enabled, networkDevice bool, protocol, transport string) bool {
	return enabled && !networkDevice &&
		domainvault.Protocol(protocol) == domainvault.ProtocolSSH &&
		domainvault.Transport(transport) == domainvault.TransportPlain
}

// problemFor maps a typed application error to the view's problem id.
func problemFor(err error) Problem {
	if errors.Is(err, appvault.ErrSecretUnreadable) {
		return ProblemSecretUnreadable
	}
	// A caller that hands back the sentinel directly, as a credential read can,
	// still gets the actionable message instead of the generic one.
	if errors.Is(err, appvault.ErrSecretsLocked) {
		return ProblemSecretsLocked
	}
	if errors.Is(err, appvault.ErrSecretsUnavailable) {
		return ProblemSecretsUnavailable
	}
	var typed *appvault.Error
	if !errors.As(err, &typed) {
		return ProblemInternal
	}
	switch typed.Kind {
	case appvault.KindConflict:
		return ProblemDuplicate
	case appvault.KindNotFound:
		return ProblemNotFound
	case appvault.KindValidation:
		var validation *domainvault.ValidationError
		if !errors.As(err, &validation) {
			return ProblemSecretField
		}
		return problemForValidation(validation)
	case appvault.KindPermission:
		return ProblemSecretsLocked
	case appvault.KindUnsupported:
		return ProblemSecretsUnavailable
	case appvault.KindInternal:
		return ProblemInternal
	default:
		return ProblemInternal
	}
}

// secretProblemFor maps a credential-mode failure to the view's problem id.
func secretProblemFor(err error) Problem {
	var typed *appvault.Error
	if !errors.As(err, &typed) {
		return ProblemSecretSetupFailed
	}
	switch typed.Kind {
	case appvault.KindPermission:
		return ProblemSecretWrongPassphrase
	case appvault.KindUnsupported:
		return ProblemSecretsUnavailable
	default:
		return ProblemSecretSetupFailed
	}
}

func problemForValidation(invalid *domainvault.ValidationError) Problem {
	switch invalid.Field {
	case domainvault.FieldHostname:
		if invalid.Rule == domainvault.RuleRequired {
			return ProblemHostnameRequired
		}
		return ProblemHostnameInvalid
	case domainvault.FieldLabel:
		if invalid.Rule == domainvault.RuleRequired {
			return ProblemLabelRequired
		}
		return ProblemLabelInvalid
	case domainvault.FieldPort:
		if invalid.Rule == domainvault.RuleOutOfRange {
			return ProblemPortRange
		}
		return ProblemPortInvalid
	case domainvault.FieldProtocol, domainvault.FieldTransport:
		return ProblemProtocol
	case domainvault.FieldUsername:
		return ProblemUsername
	case domainvault.FieldGroup:
		return ProblemGroup
	case domainvault.FieldTags:
		return ProblemTags
	case domainvault.FieldNotes:
		return ProblemNotes
	case domainvault.FieldChain, domainvault.FieldProxy:
		return ProblemProxy
	case domainvault.FieldNetworkProfile:
		return ProblemNetworkProfile
	case domainvault.FieldAlgorithms:
		return ProblemAlgorithms
	case domainvault.FieldX11:
		if invalid.Rule == domainvault.RuleAcknowledgementRequired {
			return ProblemX11Acknowledged
		}
		return ProblemX11
	case domainvault.FieldFileProtocol:
		return ProblemFileProtocol
	case domainvault.FieldETPort:
		return ProblemETPort
	case domainvault.FieldVNCWebSocketPath:
		return ProblemVNCWebSocketPath
	case domainvault.FieldSFTPSudo:
		return ProblemSudoUnsupported
	case domainvault.FieldTOTP:
		return ProblemTOTP
	case domainvault.FieldSnippet, domainvault.FieldSnippetCommand:
		return ProblemSnippet
	case domainvault.FieldSnippetPackage:
		return ProblemSnippetPackage
	case domainvault.FieldNote:
		return ProblemNote
	case domainvault.FieldNoteContent:
		return ProblemNoteContent
	case domainvault.FieldNoteGroup:
		return ProblemNoteGroup
	default:
		return ProblemInternal
	}
}

func (s *State) redraw() {
	if s.requestRedraw != nil {
		s.requestRedraw()
	}
}
