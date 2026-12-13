// Package vault owns the Vault use cases: creating, editing, deleting, and
// listing Hosts. It declares the HostRepository port it consumes, so the
// SQLite adapter can implement it without this package knowing about storage.
package vault

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/mslxl/natcatty/domain/model"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
	domainvault "github.com/mslxl/natcatty/domain/vault"
)

// OrderStep matches the original Vault's ordering steps.
const orderStep = 1000

// HostRepository is the persistence port the Vault consumes. Implementations
// store whole Host aggregates and keep List ordered for display.
type HostRepository interface {
	List(ctx context.Context) ([]domainvault.Host, error)
	Get(ctx context.Context, id model.HostID) (domainvault.Host, error)
	Save(ctx context.Context, host domainvault.Host) error
	Delete(ctx context.Context, id model.HostID) error
}

// HostBatchSaver is the optional transactional extension of HostRepository.
// A repository that implements it writes a whole drop in one transaction, so a
// multi-Host group assignment cannot half-apply.
type HostBatchSaver interface {
	SaveHosts(ctx context.Context, hosts []domainvault.Host) error
}

// Service implements the Vault use cases.
type Service struct {
	// A connection updates the same Host aggregate an editor saves.
	hostWrites          sync.Mutex
	repo                HostRepository
	keys                KeyRepository
	identities          IdentityRepository
	groups              GroupRepository
	proxies             ProxyProfileRepository
	networks            NetworkProfileRepository
	networkState        NetworkProfileStateCleaner
	knownHosts          KnownHostRepository
	snippets            SnippetRepository
	notes               NoteRepository
	inspector           KeyInspector
	secrets             FieldSecrets
	newID               func() model.HostID
	newKeyID            func() model.KeyID
	newIdentityID       func() model.IdentityID
	newProxyProfileID   func() string
	newNetworkProfileID func() string
	newNetworkPeerID    func() string
	newSnippetID        func() string
	newNoteID           func() string
	newGroupID          func() string
	now                 func() time.Time
	importStore         ImportStore
	importFiles         ImportFileReader
	applyBarrier        func(ctx context.Context) error
	history             HistoryReader
	themeSource         func() string
	dataProfiles        DataProfileReader
	// networkProfileChanged runs after a profile edit or deletion has been
	// persisted. The composition root uses it to close that profile's runtime
	// Provider and invalidate pooled Connections; the Vault itself owns no
	// runtime state.
	networkProfileChanged func(profileID string)
}

// DataProfileReader supplies provider-owned DataProfile records to an export.
// It is read-only; an export never loads a provider or resolves a secret.
type DataProfileReader interface {
	ListProfiles(ctx context.Context) ([]domainplugin.DataProfile, error)
}

// WithDataProfiles gives the Service the records a JSON export carries
// verbatim, including each record's pluginData map.
func WithDataProfiles(reader DataProfileReader) Option {
	return func(s *Service) { s.dataProfiles = reader }
}

// Option customizes a Service.
type Option func(*Service)

// WithIDGenerator sets how the Service names Hosts. Tests use it to make IDs
// deterministic; the app uses the ULID default.
func WithIDGenerator(fn func() model.HostID) Option {
	return func(s *Service) {
		if fn != nil {
			s.newID = fn
		}
	}
}

// WithClock sets the Service's source of time. Tests use it to make
// timestamps deterministic.
func WithClock(fn func() time.Time) Option {
	return func(s *Service) {
		if fn != nil {
			s.now = fn
		}
	}
}

// WithSecrets gives the Service the field-secret store that encrypts Host
// credentials and SSH Key material. Without it, a draft that carries a
// credential is refused rather than written in plaintext.
func WithSecrets(secrets FieldSecrets) Option {
	return func(s *Service) { s.secrets = secrets }
}

// WithKeys gives the Service SSH Key persistence.
func WithKeys(repo KeyRepository) Option {
	return func(s *Service) { s.keys = repo }
}

// WithIdentities gives the Service Identity persistence.
func WithIdentities(repo IdentityRepository) Option {
	return func(s *Service) { s.identities = repo }
}

// WithKeyInspector gives the Service the key-format parser that validates
// imported material and reports its public key. Without it, key creation is
// refused: the Service never pretends unvalidated material is usable.
func WithKeyInspector(inspector KeyInspector) Option {
	return func(s *Service) { s.inspector = inspector }
}

// WithKeyIDGenerator sets how the Service names SSH Keys.
func WithKeyIDGenerator(fn func() model.KeyID) Option {
	return func(s *Service) {
		if fn != nil {
			s.newKeyID = fn
		}
	}
}

// WithIdentityIDGenerator sets how the Service names Identities.
func WithIdentityIDGenerator(fn func() model.IdentityID) Option {
	return func(s *Service) {
		if fn != nil {
			s.newIdentityID = fn
		}
	}
}

// WithProxyProfileIDGenerator sets how the Service names Proxy Profiles.
func WithProxyProfileIDGenerator(fn func() string) Option {
	return func(s *Service) {
		if fn != nil {
			s.newProxyProfileID = fn
		}
	}
}

// WithGroupIDGenerator sets how the Service names Host Groups. The ID is the
// stable identity a rename or move preserves.
func WithGroupIDGenerator(fn func() string) Option {
	return func(s *Service) {
		if fn != nil {
			s.newGroupID = fn
		}
	}
}

// NewService returns a Service that persists Hosts through repo.
func NewService(repo HostRepository, opts ...Option) *Service {
	service := &Service{
		repo:                repo,
		newID:               newHostID,
		newKeyID:            newSSHKeyID,
		newIdentityID:       newIdentityID,
		newProxyProfileID:   newProxyProfileID,
		newNetworkProfileID: newNetworkProfileID,
		newNetworkPeerID:    newNetworkPeerID,
		newSnippetID:        newSnippetID,
		newNoteID:           newNoteID,
		newGroupID:          newGroupID,
		now:                 time.Now,
	}
	for _, opt := range opts {
		opt(service)
	}
	return service
}

// List returns every Host in the order the repository reports, with the group
// path its stable GroupID derives.
func (s *Service) List(ctx context.Context) ([]domainvault.Host, error) {
	hosts, err := s.repo.List(ctx)
	if err != nil {
		return nil, internal(err)
	}
	return s.materializeHostPaths(ctx, hosts)
}

// materializeHostPaths fills each Host's derived group path from the tree. A
// repository normally does this on read; the service repeats it so a repository
// that stores only identity cannot leak an empty path to a caller.
func (s *Service) materializeHostPaths(ctx context.Context, hosts []domainvault.Host) ([]domainvault.Host, error) {
	if len(hosts) == 0 || s.groups == nil {
		return hosts, nil
	}
	groups, err := s.ListGroups(ctx)
	if err != nil {
		return nil, err
	}
	for index := range hosts {
		hosts[index] = domainvault.MaterializeHostGroup(hosts[index], groups)
	}
	return hosts, nil
}

// Get returns one Host with its Proxy Profile materialized. The connection
// layer uses it to resolve a jump chain and the Host's proxy configuration;
// the stored record itself is unchanged.
func (s *Service) Get(ctx context.Context, id model.HostID) (domainvault.Host, error) {
	host, err := s.EffectiveHost(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return domainvault.Host{}, ErrNotFound
	}
	if err != nil {
		return domainvault.Host{}, err
	}
	return host, nil
}

// Create validates a draft, assigns identity and timestamps, and persists it.
func (s *Service) Create(ctx context.Context, draft domainvault.Draft) (domainvault.Host, error) {
	normalized, err := domainvault.NormalizeDraft(draft)
	if err != nil {
		return domainvault.Host{}, invalid(err)
	}
	normalized = domainvault.DefaultUsername(normalized)
	hosts, err := s.repo.List(ctx)
	if err != nil {
		return domainvault.Host{}, internal(err)
	}

	if duplicate(hosts, normalized, "") {
		return domainvault.Host{}, conflict(nil)
	}

	groupID, err := s.resolveHostGroup(ctx, normalized.Group)
	if err != nil {
		return domainvault.Host{}, err
	}

	now := s.now()
	host := applyDraft(domainvault.Host{
		ID:        s.newID(),
		OrderKey:  nextOrder(hosts),
		CreatedAt: now,
		UpdatedAt: now,
	}, normalized, groupID)
	passwordStored := normalized.Password != ""
	proxyPasswordStored := normalized.Proxy != nil && normalized.Proxy.Password != ""
	totpStored := normalized.TOTP != ""
	vncPasswordStored := normalized.VNCPassword != ""
	if err := s.persistPassword(ctx, host.ID, normalized.Password); err != nil {
		return domainvault.Host{}, err
	}
	if err := s.persistProxyPassword(ctx, host.ID, normalized.Proxy); err != nil {
		// The Host record is never written, so the password written above must
		// not outlive the failed Create.
		if passwordStored {
			_ = s.secrets.Delete(ctx, HostSecretRef(host.ID, FieldPassword))
		}
		return domainvault.Host{}, err
	}
	if err := s.persistTOTP(ctx, host.ID, normalized.TOTP); err != nil {
		if passwordStored {
			_ = s.secrets.Delete(ctx, HostSecretRef(host.ID, FieldPassword))
		}
		if proxyPasswordStored {
			_ = s.secrets.Delete(ctx, HostSecretRef(host.ID, FieldProxyPassword))
		}
		return domainvault.Host{}, err
	}
	if err := s.persistVNCPassword(ctx, host.ID, normalized.VNCPassword); err != nil {
		if passwordStored {
			_ = s.secrets.Delete(ctx, HostSecretRef(host.ID, FieldPassword))
		}
		if proxyPasswordStored {
			_ = s.secrets.Delete(ctx, HostSecretRef(host.ID, FieldProxyPassword))
		}
		if totpStored {
			_ = s.secrets.Delete(ctx, HostSecretRef(host.ID, FieldTOTP))
		}
		return domainvault.Host{}, err
	}
	// Session-only credentials are deliberately forgotten on restart, so the
	// Host record must not claim a persisted password.
	host.HasPassword = passwordStored && s.SecretMode() != SecretModeSession
	host.HasVNCPassword = vncPasswordStored && s.SecretMode() != SecretModeSession
	host.HasTOTP = totpStored && s.SecretMode() != SecretModeSession
	if host.Proxy != nil {
		host.Proxy.HasPassword = proxyPasswordStored && s.SecretMode() != SecretModeSession
	}
	if err := s.repo.Save(ctx, host); err != nil {
		// Delete by what was written, not by what the Host advertises: a
		// session-only credential is stored but deliberately not advertised.
		if passwordStored {
			_ = s.secrets.Delete(ctx, HostSecretRef(host.ID, FieldPassword))
		}
		if proxyPasswordStored {
			_ = s.secrets.Delete(ctx, HostSecretRef(host.ID, FieldProxyPassword))
		}
		if totpStored {
			_ = s.secrets.Delete(ctx, HostSecretRef(host.ID, FieldTOTP))
		}
		if vncPasswordStored {
			_ = s.secrets.Delete(ctx, HostSecretRef(host.ID, FieldVNCPassword))
		}
		return domainvault.Host{}, internal(err)
	}
	return host, nil
}

// Update validates a draft and replaces an existing Host's editable fields.
// Identity, creation time, and order are preserved.
func (s *Service) Update(ctx context.Context, id model.HostID, draft domainvault.Draft) (domainvault.Host, error) {
	s.hostWrites.Lock()
	defer s.hostWrites.Unlock()

	existing, err := s.repo.Get(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return domainvault.Host{}, ErrNotFound
	}
	if err != nil {
		return domainvault.Host{}, internal(err)
	}

	normalized, err := domainvault.NormalizeDraft(draft)
	if err != nil {
		return domainvault.Host{}, invalid(err)
	}
	normalized = domainvault.DefaultUsername(normalized)
	hosts, err := s.repo.List(ctx)
	if err != nil {
		return domainvault.Host{}, internal(err)
	}

	if duplicate(hosts, normalized, id) {
		return domainvault.Host{}, conflict(nil)
	}

	groupID, err := s.resolveHostGroup(ctx, normalized.Group)
	if err != nil {
		return domainvault.Host{}, err
	}
	updated := applyDraft(existing, normalized, groupID)
	// Creation provenance is host-owned and survives an edit.
	updated.CreatedBy = existing.CreatedBy
	updated.UpdatedAt = s.now()

	// Read every credential that a write will replace before writing any of
	// them, so an unreadable value aborts before the store is modified.
	passwordChanged := normalized.Password != ""
	previousPassword, err := s.readSecret(ctx, existing.ID, FieldPassword, passwordChanged)
	if err != nil {
		return domainvault.Host{}, err
	}
	// A removal or a new password both replace the stored proxy credential.
	proxyReplaced := normalized.Proxy == nil || normalized.Proxy.Password != ""
	previousProxy, err := s.readSecret(ctx, existing.ID, FieldProxyPassword, proxyReplaced)
	if err != nil {
		return domainvault.Host{}, err
	}
	// A new authenticator, an explicit clear, or a protocol that no longer
	// authenticates over SSH replaces the stored one.
	totpReplaced := normalized.TOTP != "" || normalized.ClearTOTP || !normalized.UsesSSHAuth()
	previousTOTP, err := s.readSecret(ctx, existing.ID, FieldTOTP, totpReplaced)
	if err != nil {
		return domainvault.Host{}, err
	}
	// A new VNC password, or a protocol that no longer speaks VNC, replaces
	// the stored VNC secret. The SSH password slot is never part of this.
	vncReplaced := normalized.VNCPassword != "" || normalized.Protocol != domainvault.ProtocolVNC
	previousVNC, err := s.readSecret(ctx, existing.ID, FieldVNCPassword, vncReplaced)
	if err != nil {
		return domainvault.Host{}, err
	}

	var passwordWritten, proxyWritten, totpWritten, vncWritten bool
	rollback := func() {
		if passwordWritten {
			rollbackSecret(ctx, s.secrets, HostSecretRef(updated.ID, FieldPassword), previousPassword)
		}
		if proxyWritten {
			rollbackSecret(ctx, s.secrets, HostSecretRef(updated.ID, FieldProxyPassword), previousProxy)
		}
		if totpWritten {
			rollbackSecret(ctx, s.secrets, HostSecretRef(updated.ID, FieldTOTP), previousTOTP)
		}
		if vncWritten {
			rollbackSecret(ctx, s.secrets, HostSecretRef(updated.ID, FieldVNCPassword), previousVNC)
		}
	}

	if passwordChanged {
		if err := s.persistPassword(ctx, updated.ID, normalized.Password); err != nil {
			return domainvault.Host{}, err
		}
		passwordWritten = true
		if s.SecretMode() != SecretModeSession {
			updated.HasPassword = true
		}
	} else {
		updated.HasPassword = existing.HasPassword
	}

	if normalized.Proxy != nil {
		if err := s.persistProxyPassword(ctx, updated.ID, normalized.Proxy); err != nil {
			rollback()
			return domainvault.Host{}, err
		}
		switch {
		case normalized.Proxy.Password != "":
			proxyWritten = true
			updated.Proxy.HasPassword = s.SecretMode() != SecretModeSession
		case existing.Proxy != nil:
			updated.Proxy.HasPassword = existing.Proxy.HasPassword
		}
	} else if s.secrets != nil {
		if err := s.secrets.Delete(ctx, HostSecretRef(updated.ID, FieldProxyPassword)); err != nil &&
			!errors.Is(err, ErrSecretNotFound) {
			rollback()
			return domainvault.Host{}, secretError(err)
		}
		proxyWritten = true
	}

	switch {
	case normalized.TOTP != "":
		if err := s.persistTOTP(ctx, updated.ID, normalized.TOTP); err != nil {
			rollback()
			return domainvault.Host{}, err
		}
		totpWritten = true
		if s.SecretMode() != SecretModeSession {
			updated.HasTOTP = true
		}
	case normalized.ClearTOTP || !normalized.UsesSSHAuth():
		// A non-SSH protocol never reads an authenticator. NormalizeDraft drops
		// the input, so remove any secret the Host stored under SSH as well.
		if s.secrets != nil {
			if err := s.secrets.Delete(ctx, HostSecretRef(updated.ID, FieldTOTP)); err != nil &&
				!errors.Is(err, ErrSecretNotFound) {
				rollback()
				return domainvault.Host{}, secretError(err)
			}
			totpWritten = true
		}
		updated.HasTOTP = false
	default:
		updated.HasTOTP = existing.HasTOTP
	}

	switch {
	case normalized.VNCPassword != "":
		if err := s.persistVNCPassword(ctx, updated.ID, normalized.VNCPassword); err != nil {
			rollback()
			return domainvault.Host{}, err
		}
		vncWritten = true
		if s.SecretMode() != SecretModeSession {
			updated.HasVNCPassword = true
		}
	case normalized.Protocol != domainvault.ProtocolVNC:
		// A Host that left VNC must not keep a credential its hidden control
		// can no longer clear. The SSH password slot is untouched.
		if s.secrets != nil {
			if err := s.secrets.Delete(ctx, HostSecretRef(updated.ID, FieldVNCPassword)); err != nil &&
				!errors.Is(err, ErrSecretNotFound) {
				rollback()
				return domainvault.Host{}, secretError(err)
			}
			vncWritten = true
		}
		updated.HasVNCPassword = false
	default:
		updated.HasVNCPassword = existing.HasVNCPassword
	}

	if err := s.repo.Save(ctx, updated); err != nil {
		rollback()
		return domainvault.Host{}, internal(err)
	}
	return updated, nil
}

// priorSecret is the value a write replaces. err is ErrSecretNotFound when no
// value existed, which tells rollback to delete the new value.
type priorSecret struct {
	value string
	err   error
}

// readSecret reads a previous value only when a write is about to replace it.
func (s *Service) readSecret(ctx context.Context, id model.HostID, field string, needed bool) (priorSecret, error) {
	if !needed {
		return priorSecret{err: ErrSecretNotFound}, nil
	}
	return s.readSecretValue(ctx, HostSecretRef(id, field))
}

// readSecretValue reads the value a write is about to replace. A missing value
// is not an error; unreadable ciphertext is, and aborts before any write.
func (s *Service) readSecretValue(ctx context.Context, ref SecretRef) (priorSecret, error) {
	if s.secrets == nil {
		return priorSecret{err: ErrSecretNotFound}, nil
	}
	value, err := s.secrets.Get(ctx, ref)
	if err == nil {
		return priorSecret{value: value}, nil
	}
	if errors.Is(err, ErrSecretNotFound) {
		return priorSecret{err: ErrSecretNotFound}, nil
	}
	// Never overwrite ciphertext that cannot be read.
	return priorSecret{}, secretError(err)
}

// rollbackSecret restores a replaced secret or removes a newly written one.
func rollbackSecret(ctx context.Context, secrets FieldSecrets, ref SecretRef, previous priorSecret) {
	if secrets == nil {
		return
	}
	if previous.err == nil {
		_ = secrets.Set(ctx, ref, previous.value)
		return
	}
	_ = secrets.Delete(ctx, ref)
}

// Delete removes one Host. It never touches another Vault record.
func (s *Service) Delete(ctx context.Context, id model.HostID) error {
	s.hostWrites.Lock()
	defer s.hostWrites.Unlock()

	err := s.repo.Delete(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return internal(err)
	}
	// Remove the Host's credentials best-effort. A locked or unavailable
	// secret store leaves an orphan ciphertext, never plaintext, and must
	// not block deleting the Host.
	if s.secrets != nil {
		for _, field := range []string{
			FieldPassword, FieldPassphrase, FieldVNCPassword, FieldProxyPassword, FieldTOTP,
		} {
			_ = s.secrets.Delete(ctx, HostSecretRef(id, field))
		}
	}
	return nil
}

// persistPassword encrypts a draft's password into the field-secret store.
// An empty password means "leave the stored credential as it is".
func (s *Service) persistPassword(ctx context.Context, id model.HostID, password string) error {
	if password == "" {
		return nil
	}
	if s.secrets == nil {
		return unsupported(ErrSecretsUnavailable)
	}
	if err := s.secrets.Set(ctx, HostSecretRef(id, FieldPassword), password); err != nil {
		return secretError(err)
	}
	return nil
}

// persistProxyPassword encrypts a proxy password. An empty value keeps any
// stored password, matching the Host password's update semantics.
func (s *Service) persistProxyPassword(ctx context.Context, id model.HostID, proxy *domainvault.ProxyConfig) error {
	if proxy == nil || proxy.Password == "" {
		return nil
	}
	if s.secrets == nil {
		return unsupported(ErrSecretsUnavailable)
	}
	if err := s.secrets.Set(ctx, HostSecretRef(id, FieldProxyPassword), proxy.Password); err != nil {
		return secretError(err)
	}
	return nil
}

// persistVNCPassword encrypts a draft's VNC password into its dedicated
// field-secret slot. An empty value means "leave the stored credential as it
// is"; a protocol switch removes it instead.
func (s *Service) persistVNCPassword(ctx context.Context, id model.HostID, password string) error {
	if password == "" {
		return nil
	}
	if s.secrets == nil {
		return unsupported(ErrSecretsUnavailable)
	}
	if err := s.secrets.Set(ctx, HostSecretRef(id, FieldVNCPassword), password); err != nil {
		return secretError(err)
	}
	return nil
}

// persistTOTP encrypts a draft's canonical otpauth URI into the field-secret
// store. An empty value means "leave the stored authenticator as it is";
// removal is expressed by Draft.ClearTOTP instead.
func (s *Service) persistTOTP(ctx context.Context, id model.HostID, uri string) error {
	if uri == "" {
		return nil
	}
	if s.secrets == nil {
		return unsupported(ErrSecretsUnavailable)
	}
	if err := s.secrets.Set(ctx, HostSecretRef(id, FieldTOTP), uri); err != nil {
		return secretError(err)
	}
	return nil
}

// applyDraft copies a normalized draft's editable fields onto host, leaving
// identity, ordering, and timestamps to the caller. Membership travels as the
// stable group ID resolved at the edge; the path on the returned value is the
// derived one storage will materialize again on read.
func applyDraft(host domainvault.Host, draft domainvault.Draft, groupID string) domainvault.Host {
	edited := hostFromDraft(draft)
	edited.ID = host.ID
	edited.OrderKey = host.OrderKey
	edited.CreatedAt = host.CreatedAt
	edited.UpdatedAt = host.UpdatedAt
	edited.GroupID = groupID
	// Connection telemetry and the onConnect script queue are not editable
	// through the Host form and must survive every save.
	edited.LastConnectedAt = host.LastConnectedAt
	// Distro is the detected value, not the editor's cosmetic selection. An
	// empty draft keeps a detection that arrived while the editor was open.
	if draft.Distro != "" {
		edited.Distro = draft.Distro
	} else {
		edited.Distro = host.Distro
	}
	edited.ConnectScriptIDs = append([]string(nil), host.ConnectScriptIDs...)
	// Plugin-defined fields are not part of the editable Draft. An ordinary
	// Host edit must never delete or rewrite data owned by a plugin.
	edited.PluginData = host.PluginData
	if groupID == "" {
		edited.Group = ""
	}
	return edited
}

// MarkConnected records that the user opened a Session to a Host. The
// timestamp is device-local and deliberately does not move UpdatedAt: a
// connection is not an edit, so it must not win a sync conflict or reorder a
// list that sorts by modification time.
func (s *Service) MarkConnected(ctx context.Context, id model.HostID) error {
	s.hostWrites.Lock()
	defer s.hostWrites.Unlock()

	host, err := s.repo.Get(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return internal(err)
	}
	host.LastConnectedAt = s.now().UnixMilli()
	if err := s.repo.Save(ctx, host); err != nil {
		return internal(err)
	}
	return nil
}

// SetHostDistro records the first OS logo detected on connect. A manual
// appearance is stored separately in the Host's editor fields.
func (s *Service) SetHostDistro(ctx context.Context, id model.HostID, distro string) error {
	distro = domainvault.NormalizeDistro(distro)
	if distro == "" {
		return nil
	}
	s.hostWrites.Lock()
	defer s.hostWrites.Unlock()
	host, err := s.repo.Get(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return internal(err)
	}
	if host.Distro != "" {
		return nil
	}
	host.Distro = distro
	host.UpdatedAt = s.now()
	if err := s.repo.Save(ctx, host); err != nil {
		return internal(err)
	}
	return nil
}

// PlaintextWarningAcknowledged reports whether a VNC Host's unencrypted
// transport warning was accepted. A Host without a VNC configuration has
// nothing to acknowledge.
func (s *Service) PlaintextWarningAcknowledged(ctx context.Context, id model.HostID) (bool, error) {
	host, err := s.repo.Get(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, internal(err)
	}
	if host.VNC == nil {
		return false, nil
	}
	return host.VNC.PlaintextWarningAcknowledged, nil
}

// AcknowledgePlaintextWarning records the acceptance for a VNC Host. Like
// MarkConnected, accepting the warning is a runtime observation rather than a
// user edit, so it deliberately leaves UpdatedAt alone and does not reorder the
// Vault or win a sync conflict.
func (s *Service) AcknowledgePlaintextWarning(ctx context.Context, id model.HostID) error {
	host, err := s.repo.Get(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return internal(err)
	}
	if host.Protocol != domainvault.ProtocolVNC {
		return nil
	}
	config := domainvault.DefaultVNCConfig()
	if host.VNC != nil {
		config = *host.VNC
	}
	config.PlaintextWarningAcknowledged = true
	host.VNC = &config
	if err := s.repo.Save(ctx, host); err != nil {
		return internal(err)
	}
	return nil
}

// duplicate reports whether any Host other than except has the same merge key
// as draft. An empty except matches every existing Host.
func duplicate(hosts []domainvault.Host, draft domainvault.Draft, except model.HostID) bool {
	candidate := domainvault.Host{
		Label:    draft.Label,
		Hostname: draft.Hostname,
		Port:     draft.Port,
		Username: draft.Username,
		Protocol: draft.Protocol,
		Group:    draft.Group,
	}
	for _, host := range hosts {
		if host.ID != except && host.MergeKey() == candidate.MergeKey() {
			return true
		}
	}
	return false
}

func nextOrder(hosts []domainvault.Host) int64 {
	var max int64
	for _, host := range hosts {
		if host.OrderKey > max {
			max = host.OrderKey
		}
	}
	return max + orderStep
}
