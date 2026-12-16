package sync

// Convergent sync v2 at the application layer.
//
// The domain CRDT (domain/sync/convergent.go) owns dots, registers, clocks,
// merge laws, canonical state, manifests, entity hashes, and divergence
// classification. This file owns migration, provider I/O, the three
// verification rounds, local persistence, and the UI state machine.
//
// Exact verification semantics implemented here (recorded in ticket 55):
//
//   Round 1 "manifest": the provider's global and per-entity version vectors
//   must dominate the expected manifest.
//   Round 2 "entities": round 1 plus every expected entity's canonical hash
//   must equal the provider's hash for that entity.
//   Round 3 "state": the provider's canonical full-state hash must equal the
//   expected full-state hash.
//
// Every round first downloads and joins any state that appeared, uploads the
// expected state only when the provider does not already satisfy the round,
// reads back, and joins a verified remote superset before trying the next,
// stronger round. Three rounds are attempted at most; exhaustion is a typed
// divergence and never an overwrite.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"sort"
	"strings"

	domainsync "github.com/mslxl/natcatty/domain/sync"
)

const (
	// ConvergentVerifyRounds is the protocol's fixed verification budget.
	ConvergentVerifyRounds = 3
	// ConvergentRoundManifest, ConvergentRoundEntities, and
	// ConvergentRoundState name the progressively stronger comparisons.
	ConvergentRoundManifest = "manifest"
	ConvergentRoundEntities = "entities"
	ConvergentRoundState    = "state"
)

// ConvergentConfig is the non-secret profile's encrypted v2 records. Every
// blob is sealed with the master password; no CRDT state or Vault data is
// stored in plaintext.
type ConvergentConfig struct {
	// SchemaVersion is the explicit v2 migration marker. It is absent before
	// migration and must be 2 (legacy, upgraded on sync) or the current schema
	// once set; any other value fails closed.
	SchemaVersion int `json:"schemaVersion,omitempty"`
	// Enabled is device-local. Disabling pauses v2 without deleting the
	// replica or the provider's metadata, and never falls back to v1.
	Enabled bool `json:"enabled,omitempty"`
	// Replica is the encrypted canonical ConvergentEnvelope.
	Replica          string `json:"replica,omitempty"`
	ReplicaSignature string `json:"replicaSignature,omitempty"`
	// VerifiedPayload is the encrypted materialized payload last verified on
	// the provider. It is the trusted legacy baseline and the safe restore
	// point; values are never shown in the migration/divergence UI.
	VerifiedPayload   string `json:"verifiedPayload,omitempty"`
	VerifiedSignature string `json:"verifiedSignature,omitempty"`
	LastVerifiedAt    int64  `json:"lastVerifiedAt,omitempty"`
	// EntityCount and ConflictCount describe the last verified state. They are
	// persisted so a restarted profile reports the real numbers instead of
	// zeros and a fabricated round.
	EntityCount   int `json:"entityCount,omitempty"`
	ConflictCount int `json:"conflictCount,omitempty"`
	// PendingApply records that the provider was verified but the local Vault
	// apply did not finish. The next sync reapplies the materialization before
	// treating the stale Vault as local edits.
	PendingApply bool `json:"pendingApply,omitempty"`
}

// ConvergentBlockedReason is a typed, localizable migration refusal. Detail
// carries only provider/entity names and counts, never payload values.
type ConvergentBlockedReason struct {
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`
}

// ConvergentConflictSide names the side of a contested field that wins when
// the user resolves a migration conflict.
type ConvergentConflictSide string

const (
	// ConvergentConflictKeepLocal keeps this device's Vault value.
	ConvergentConflictKeepLocal ConvergentConflictSide = "local"
	// ConvergentConflictKeepRemote keeps the provider's materialized value.
	ConvergentConflictKeepRemote ConvergentConflictSide = "remote"
)

// ConvergentConflictResolution is one per-field choice. Register is the
// stable register identity carried by ConvergentMigrationConflict, and
// Fingerprint is that conflict's value identity as it was rendered. The choice
// applies only while the freshly planned conflict still carries the same
// fingerprint; a value change on either side retires it instead of silently
// resolving a conflict the user never saw.
type ConvergentConflictResolution struct {
	Register    string                 `json:"register"`
	Fingerprint string                 `json:"fingerprint"`
	Side        ConvergentConflictSide `json:"side"`
}

// ConvergentConflictExpectation is the identity of one conflict the user saw.
// Bulk actions carry one per rendered row so the service can verify the whole
// set before recording any choice: if any row changed, the action applies
// none rather than resolving a conflict with a value nobody approved.
type ConvergentConflictExpectation struct {
	Register    string `json:"register"`
	Fingerprint string `json:"fingerprint"`
}

// ConvergentMigrationConflict is one contested register listed in a blocked
// migration. LocalValue and RemoteValue are the values the two sides would
// keep; they are withheld for secret-bearing registers (Secret is true) so a
// credential never reaches the settings surface.
type ConvergentMigrationConflict struct {
	Family   string `json:"family"`
	EntityID string `json:"entityId"`
	Field    string `json:"field"`
	Register string `json:"register"`
	// Fingerprint identifies this conflict's local and remote values and
	// presence. It is stable across unrelated preview changes and invalidates
	// when either side changes, so a resolution can be bound to exactly the
	// conflict the user saw. Secret values contribute only through the
	// process-salted hash and are never exposed.
	Fingerprint   string          `json:"fingerprint"`
	LocalPresent  bool            `json:"localPresent"`
	RemotePresent bool            `json:"remotePresent"`
	LocalValue    json.RawMessage `json:"localValue,omitempty"`
	RemoteValue   json.RawMessage `json:"remoteValue,omitempty"`
	Secret        bool            `json:"secret,omitempty"`
}

// ConvergentMigrationPreview is what the UI shows before enabling v2 and when
// enablement is refused. The cloud bytes are untouched when CanInitialize is
// false. Conflicts lists every contested register so the user can resolve them
// field by field; the migration stays blocked until none remain.
type ConvergentMigrationPreview struct {
	SchemaVersion         int                           `json:"schemaVersion"`
	CanInitialize         bool                          `json:"canInitialize"`
	AlreadyInitialized    bool                          `json:"alreadyInitialized,omitempty"`
	ProviderSchemaVersion int                           `json:"providerSchemaVersion"`
	LocalSchemaVersion    int                           `json:"localSchemaVersion"`
	EntityCount           int                           `json:"entityCount"`
	ConflictCount         int                           `json:"conflictCount"`
	Conflicts             []ConvergentMigrationConflict `json:"conflicts,omitempty"`
	BlockedReasons        []ConvergentBlockedReason     `json:"blockedReasons,omitempty"`
	// attempt fingerprints the contested registers this plan found before any
	// recorded choice was applied. A choice is only valid while a later plan
	// meets the same fingerprint; a changed side value makes it stale.
	attempt string
}

// ConvergentDivergenceInfo is the actionable divergence report. Values are
// never included; only register addresses, hashes, vectors, and a stable kind.
type ConvergentDivergenceInfo struct {
	Kind         string            `json:"kind"`
	Family       string            `json:"family,omitempty"`
	EntityID     string            `json:"entityId,omitempty"`
	Dot          string            `json:"dot,omitempty"`
	Detail       string            `json:"detail,omitempty"`
	LocalHash    string            `json:"localHash,omitempty"`
	RemoteHash   string            `json:"remoteHash,omitempty"`
	LocalVector  map[string]uint64 `json:"localVector,omitempty"`
	RemoteVector map[string]uint64 `json:"remoteVector,omitempty"`
	Actions      []string          `json:"actions"`
}

// ConvergentRoundInfo is one round's observable progress/outcome.
type ConvergentRoundInfo struct {
	Round   int    `json:"round"`
	Kind    string `json:"kind"`
	Outcome string `json:"outcome"`
}

// ConvergentInfo is the UI's convergent-sync state.
type ConvergentInfo struct {
	SchemaVersion  int                         `json:"schemaVersion"`
	Enabled        bool                        `json:"enabled"`
	Phase          string                      `json:"phase"` // disabled|idle|paused|migrating|verifying|converged|diverged|blocked|failed
	Round          int                         `json:"round"`
	TotalRounds    int                         `json:"totalRounds"`
	RoundKind      string                      `json:"roundKind,omitempty"`
	Outcome        string                      `json:"outcome,omitempty"`
	Writes         int                         `json:"writes"`
	ConflictCount  int                         `json:"conflictCount"`
	EntityCount    int                         `json:"entityCount"`
	LastVerifiedAt int64                       `json:"lastVerifiedAt,omitempty"`
	Rounds         []ConvergentRoundInfo       `json:"rounds,omitempty"`
	Divergence     *ConvergentDivergenceInfo   `json:"divergence,omitempty"`
	Migration      *ConvergentMigrationPreview `json:"migration,omitempty"`
}

func convergentInfoFor(config Config) ConvergentInfo {
	info := ConvergentInfo{
		SchemaVersion:  config.Convergent.SchemaVersion,
		Enabled:        config.Convergent.Enabled,
		EntityCount:    config.Convergent.EntityCount,
		ConflictCount:  config.Convergent.ConflictCount,
		LastVerifiedAt: config.Convergent.LastVerifiedAt,
	}
	switch {
	case config.Convergent.SchemaVersion == 0:
		info.Phase = "disabled"
	case config.Convergent.SchemaVersion != domainsync.ConvergentSchemaVersion &&
		config.Convergent.SchemaVersion != 2:
		info.Phase = "blocked"
		info.Migration = &ConvergentMigrationPreview{
			SchemaVersion: domainsync.ConvergentSchemaVersion,
			BlockedReasons: []ConvergentBlockedReason{{
				Code:   "invalid-schema",
				Detail: fmt.Sprintf("local marker %d", config.Convergent.SchemaVersion),
			}},
		}
	case !config.Convergent.Enabled:
		info.Phase = "paused"
	default:
		info.Phase = "idle"
	}
	return info
}

// ---------------------------------------------------------------------------
// Payload <-> snapshot conversion
// ---------------------------------------------------------------------------

// convergentFamilies are the payload arrays covered by v2. Host Groups use a
// stable-ID movable tree; the flat settings object is an object-shaped family
// so portable preferences and local documents share the same causal state
// without changing the wire envelope. SyncMeta is derived from entity
// tombstones.
func convergentFamilies() []domainsync.ConvergentFamily {
	families := domainsync.DefaultConvergentFamilies()
	for index := range families {
		switch families[index].Name {
		case "groups":
			families[index] = groupFamily()
		case "hosts":
			// A Host Group path is derived from the group tree and the Host's
			// stable GroupID. Keeping it out of the register set lets the
			// materialized payload follow a group move without turning the
			// derived rewrite into an apparent remote edit. Legacy records are
			// converted in the same pass, so their path does not survive as a
			// register either.
			families[index].Normalize = normalizeHostRecord
		case "snippets":
			families[index].Normalize = normalizeSnippetRecord
		}
	}
	return append(families, settingsFamily())
}

func payloadSnapshot(payload Payload) (domainsync.ConvergentSnapshot, error) {
	data, err := domainsync.MarshalJSON(payload)
	if err != nil {
		return domainsync.ConvergentSnapshot{}, err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return domainsync.ConvergentSnapshot{}, err
	}
	if err := synthesizeLegacyGroupAncestors(raw); err != nil {
		return domainsync.ConvergentSnapshot{}, err
	}
	return domainsync.ParseConvergentSnapshot(raw, convergentFamilies())
}

// vaultSnapshotsEqual compares only the Vault families. Migration uses it to
// decide whether the local Vault and the provider already agree: portable
// settings are new to the v2 state and every device has its own current
// documents, so counting them would make two identical Vaults look divergent
// on the first device that enables sync.
func vaultSnapshotsEqual(left, right domainsync.ConvergentSnapshot) bool {
	return snapshotsEqual(
		domainsync.ConvergentSnapshot{Families: withoutSettingsFamily(left.Families)},
		domainsync.ConvergentSnapshot{Families: withoutSettingsFamily(right.Families)},
	)
}

func withoutSettingsFamily(families map[string][]domainsync.ConvergentRecord) map[string][]domainsync.ConvergentRecord {
	out := make(map[string][]domainsync.ConvergentRecord, len(families))
	for family, records := range families {
		if family == "settings" {
			continue
		}
		out[family] = records
	}
	return out
}

// snapshotForLocalComparison drops the settings documents this client cannot
// apply. They are present in the replica (written by the client that owns
// them) but never in this device's local snapshot, so comparing them would
// make every sync look like a remote change.
func (s *Service) snapshotForLocalComparison(snapshot domainsync.ConvergentSnapshot) domainsync.ConvergentSnapshot {
	if len(s.unmanagedSettings) == 0 {
		return snapshot
	}
	families := maps.Clone(snapshot.Families)
	if families == nil {
		families = map[string][]domainsync.ConvergentRecord{}
	}
	settings := make([]domainsync.ConvergentRecord, 0, len(families["settings"]))
	for _, record := range families["settings"] {
		if !s.unmanagedSettings[record.ID] {
			settings = append(settings, record)
		}
	}
	families["settings"] = settings
	return domainsync.ConvergentSnapshot{Families: families}
}

func snapshotsEqual(left, right domainsync.ConvergentSnapshot) bool {
	families := map[string]bool{}
	for family := range left.Families {
		families[family] = true
	}
	for family := range right.Families {
		families[family] = true
	}
	for family := range families {
		leftRecords := left.Families[family]
		rightRecords := right.Families[family]
		if len(leftRecords) != len(rightRecords) {
			return false
		}
		byID := make(map[string]json.RawMessage, len(leftRecords))
		for _, record := range leftRecords {
			byID[record.ID] = record.Value
		}
		for _, record := range rightRecords {
			value, exists := byID[record.ID]
			if !exists || string(value) != string(record.Value) {
				return false
			}
		}
	}
	return true
}

// snapshotHasVaultData reports whether any Vault entity family has a record.
// The settings family is excluded: every device always has portable settings
// documents, and counting them would make a fresh install look like a populated
// Vault in the bootstrap and empty-vault decisions.
func snapshotHasVaultData(snapshot domainsync.ConvergentSnapshot) bool {
	for family, records := range snapshot.Families {
		if family == "settings" {
			continue
		}
		if len(records) > 0 {
			return true
		}
	}
	return false
}

// snapshotHasAnyData includes portable settings. It distinguishes a genuinely
// empty local state from a Vault that has no records yet but does have settings
// to publish.
func snapshotHasAnyData(snapshot domainsync.ConvergentSnapshot) bool {
	for _, records := range snapshot.Families {
		if len(records) > 0 {
			return true
		}
	}
	return false
}

func snapshotEntityCount(snapshot domainsync.ConvergentSnapshot) int {
	count := 0
	for _, records := range snapshot.Families {
		count += len(records)
	}
	return count
}

// payloadFromState builds the complete v1 materialized payload plus the inline
// envelope. Every family, including settings, is materialized from the state;
// the settings argument is historical and deliberately ignored, because
// injecting a document the state does not contain would make the inline
// payload disagree with the envelope. syncMeta is rebuilt from tombstones so an
// older client sees the same deletions.
func payloadFromState(state domainsync.ConvergentState, settings map[string]json.RawMessage, now int64, deviceID string) (Payload, error) {
	snapshot, err := domainsync.MaterializeConvergentSnapshot(state)
	if err != nil {
		return Payload{}, err
	}
	// A v2 state written by another client (or persisted before this build's
	// namespace validation) can carry one malformed pluginData namespace. The
	// typed payload decode below fails the whole family on it. Quarantine each
	// such namespace instead so the valid namespaces and every sibling record
	// still materialize, and carry the diagnostics on the payload so an Apply
	// persists them.
	sanitized, rejected, err := sanitizeConvergentSnapshotPluginData(snapshot)
	if err != nil {
		return Payload{}, err
	}
	families := convergentFamilies()
	raw, err := domainsync.RawSnapshotFor(sanitized, families)
	if err != nil {
		return Payload{}, err
	}
	for _, family := range families {
		if _, exists := raw[family.Name]; exists {
			continue
		}
		if family.Object {
			raw[family.Name] = json.RawMessage("{}")
		} else {
			raw[family.Name] = json.RawMessage("[]")
		}
	}
	if err := decorateGroupPayload(raw, sanitized); err != nil {
		return Payload{}, err
	}
	// Settings are materialized from the state. The historical settings
	// argument is intentionally not injected: adding a document the state does
	// not contain would make the inline payload disagree with the envelope.
	tombstones, err := domainsync.ConvergentTombstones(state)
	if err != nil {
		return Payload{}, err
	}
	meta := SyncMeta{SchemaVersion: 1, GeneratedAt: now, DeviceID: deviceID}
	for _, tombstone := range tombstones {
		meta.Deletions = append(meta.Deletions, SyncDeletion{
			EntityType: tombstone.Family,
			ID:         tombstone.ID,
			DeletedAt:  tombstone.DeletedAt,
			DeviceID:   tombstone.Node,
		})
	}
	metaData, err := json.Marshal(meta)
	if err != nil {
		return Payload{}, err
	}
	raw["syncMeta"] = metaData
	raw["syncedAt"], _ = json.Marshal(now)
	envelope, err := domainsync.WrapConvergentEnvelope(state)
	if err != nil {
		return Payload{}, err
	}
	envelopeData, err := json.Marshal(envelope)
	if err != nil {
		return Payload{}, err
	}
	raw["convergentSync"] = envelopeData
	data, err := json.Marshal(raw)
	if err != nil {
		return Payload{}, err
	}
	var payload Payload
	if err := json.Unmarshal(data, &payload); err != nil {
		return Payload{}, err
	}
	if err := normalizeMaterializedPluginData(&payload); err != nil {
		return Payload{}, err
	}
	payload.PluginDataQuarantines = rejected
	payload.SyncedAt = now
	return payload, nil
}

// legacyConvergentDeletions converts v1 syncMeta tombstones into the v2
// import shape. Unknown families cannot be addressed by the CRDT family list,
// and a tombstone for an ID that is still present in the materialized winners
// is stale (a later v1 writer recreated the record), so both are skipped.
func legacyConvergentDeletions(payload Payload, snapshot domainsync.ConvergentSnapshot) []domainsync.ConvergentDeletion {
	if payload.SyncMeta == nil || len(payload.SyncMeta.Deletions) == 0 {
		return nil
	}
	known := map[string]bool{}
	for _, family := range convergentFamilies() {
		known[family.Name] = true
	}
	present := map[string]bool{}
	for family, records := range snapshot.Families {
		for _, record := range records {
			present[family+"\x00"+record.ID] = true
		}
	}
	groupPaths, _ := groupRecordPathMap(snapshot)
	deletions := make([]domainsync.ConvergentDeletion, 0, len(payload.SyncMeta.Deletions))
	for _, deletion := range payload.SyncMeta.Deletions {
		if !known[deletion.EntityType] || deletion.ID == "" {
			continue
		}
		id := deletion.ID
		if deletion.EntityType == "groups" {
			id = legacyGroupDeletionID(id, groupPaths)
		}
		if present[deletion.EntityType+"\x00"+id] {
			continue
		}
		deletions = append(deletions, domainsync.ConvergentDeletion{
			Family:    deletion.EntityType,
			ID:        id,
			DeletedAt: deletion.DeletedAt,
			Node:      deletion.DeviceID,
		})
	}
	return deletions
}

func chooseSettings(remote *Payload, verified *Payload, local Payload) map[string]json.RawMessage {
	if remote != nil && remote.Settings != nil {
		return remote.Settings
	}
	if verified != nil && verified.Settings != nil {
		return verified.Settings
	}
	return local.Settings
}

// ---------------------------------------------------------------------------
// Local sealing and strict loading
// ---------------------------------------------------------------------------

func (s *Service) sealConvergentState(state domainsync.ConvergentState) (string, string, error) {
	password := s.passwordValue()
	if password == "" {
		return "", "", ErrPasswordRequired
	}
	envelope, err := domainsync.WrapConvergentEnvelope(state)
	if err != nil {
		return "", "", err
	}
	file, err := domainsync.EncryptPayload(envelope, password, s.encryptOptions(s.currentConfig(), 1))
	if err != nil {
		return "", "", err
	}
	content, err := domainsync.MarshalFile(file)
	if err != nil {
		return "", "", err
	}
	signature, err := domainsync.ConvergentStateHash(state)
	if err != nil {
		return "", "", err
	}
	return string(content), signature, nil
}

func (s *Service) openSealedConvergent(blob, signature, password string, kind string) ([]byte, error) {
	if blob == "" || signature == "" {
		return nil, fmt.Errorf("%w: incomplete sealed %s", ErrConvergentCorrupt, kind)
	}
	file, err := domainsync.UnmarshalFile([]byte(blob))
	if err != nil {
		return nil, fmt.Errorf("%w: %s envelope: %v", ErrConvergentCorrupt, kind, err)
	}
	plaintext, err := domainsync.DecryptPayload(file, password)
	if err != nil {
		switch {
		case errors.Is(err, domainsync.ErrPasswordRequired):
			return nil, ErrPasswordRequired
		case errors.Is(err, domainsync.ErrWrongPassword):
			return nil, ErrWrongPassword
		default:
			return nil, fmt.Errorf("%w: %s ciphertext: %v", ErrConvergentCorrupt, kind, err)
		}
	}
	return plaintext, nil
}

// loadConvergentStateStrict never falls back to an empty state: a marker with
// missing, corrupt, or unsupported data is a partial migration and fails.
func (s *Service) loadConvergentStateStrict(config Config) (domainsync.ConvergentState, error) {
	if config.Convergent.SchemaVersion != domainsync.ConvergentSchemaVersion &&
		config.Convergent.SchemaVersion != 2 {
		return domainsync.ConvergentState{}, fmt.Errorf("%w: local marker %d", ErrConvergentCorrupt, config.Convergent.SchemaVersion)
	}
	plaintext, err := s.openSealedConvergent(config.Convergent.Replica, config.Convergent.ReplicaSignature, s.passwordValue(), "convergent replica")
	if err != nil {
		return domainsync.ConvergentState{}, err
	}
	envelope, err := domainsync.ParseConvergentEnvelope(plaintext)
	if err != nil {
		return domainsync.ConvergentState{}, fmt.Errorf("%w: %v", ErrConvergentCorrupt, err)
	}
	if envelope.SchemaVersion != config.Convergent.SchemaVersion {
		return domainsync.ConvergentState{}, fmt.Errorf("%w: local replica schema %d disagrees with marker %d",
			ErrConvergentCorrupt, envelope.SchemaVersion, config.Convergent.SchemaVersion)
	}
	hash, err := domainsync.ConvergentStateHash(envelope.State)
	if err != nil {
		return domainsync.ConvergentState{}, fmt.Errorf("%w: %v", ErrConvergentCorrupt, err)
	}
	if hash != config.Convergent.ReplicaSignature {
		return domainsync.ConvergentState{}, fmt.Errorf("%w: replica signature mismatch", ErrConvergentCorrupt)
	}
	state, _, err := domainsync.UpgradeConvergentState(envelope.State)
	if err != nil {
		if errors.Is(err, domainsync.ErrConvergentLegacyNotes) {
			return domainsync.ConvergentState{}, fmt.Errorf("%w: local replica contains legacy Note data", ErrUnsupportedVersion)
		}
		return domainsync.ConvergentState{}, fmt.Errorf("%w: %v", ErrConvergentCorrupt, err)
	}
	state, _, err = migrateGroupFamily(state)
	if err != nil {
		return domainsync.ConvergentState{}, fmt.Errorf("%w: %v", ErrConvergentCorrupt, err)
	}
	return state, nil
}

func (s *Service) sealVerifiedPayload(payload Payload) (string, string, error) {
	password := s.passwordValue()
	if password == "" {
		return "", "", ErrPasswordRequired
	}
	file, err := domainsync.EncryptPayload(payload, password, s.encryptOptions(s.currentConfig(), 1))
	if err != nil {
		return "", "", err
	}
	content, err := domainsync.MarshalFile(file)
	if err != nil {
		return "", "", err
	}
	signature, err := payload.Signature()
	if err != nil {
		return "", "", err
	}
	return string(content), signature, nil
}

// loadVerifiedPayloadStrict returns nil only when no verified baseline exists.
// A half-written record or corrupt ciphertext fails closed because it is the
// trusted legacy baseline and the safe restore point.
func (s *Service) loadVerifiedPayloadStrict(config Config) (*Payload, error) {
	blob := config.Convergent.VerifiedPayload
	signature := config.Convergent.VerifiedSignature
	if blob == "" && signature == "" {
		return nil, nil
	}
	plaintext, err := s.openSealedConvergent(blob, signature, s.passwordValue(), "verified payload")
	if err != nil {
		return nil, err
	}
	payload, err := decodePayloadBytes(plaintext)
	if err != nil {
		if errors.Is(err, ErrUnsupportedVersion) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: verified payload: %v", ErrConvergentCorrupt, err)
	}
	actual, err := payload.Signature()
	if err != nil {
		return nil, fmt.Errorf("%w: verified payload: %v", ErrConvergentCorrupt, err)
	}
	if actual != signature {
		return nil, fmt.Errorf("%w: verified payload signature mismatch", ErrConvergentCorrupt)
	}
	return &payload, nil
}

func (s *Service) saveConvergentConfig(config Config) error {
	s.mu.Lock()
	s.config = config
	s.mu.Unlock()
	if err := s.configs.Save(context.Background(), config); err != nil {
		return fmt.Errorf("sync: save the convergent profile: %w", err)
	}
	s.changed()
	return nil
}

func (s *Service) setConvergentInfo(info ConvergentInfo) {
	s.mu.Lock()
	s.convergent = info
	s.mu.Unlock()
	s.changed()
}

func (s *Service) mergeConvergentInfo(mutate func(*ConvergentInfo)) {
	s.mu.Lock()
	mutate(&s.convergent)
	s.mu.Unlock()
	s.changed()
}

// ---------------------------------------------------------------------------
// Remote reading
// ---------------------------------------------------------------------------

type convergentRemoteKind string

const (
	convergentRemoteMissing      convergentRemoteKind = "missing"
	convergentRemoteV1           convergentRemoteKind = "v1"
	convergentRemoteV2           convergentRemoteKind = "v2"
	convergentRemoteIncompatible convergentRemoteKind = "incompatible"
	convergentRemoteFuture       convergentRemoteKind = "future"
	convergentRemoteInvalid      convergentRemoteKind = "invalid"
)

type convergentRemote struct {
	Kind          convergentRemoteKind
	File          RemoteFile
	Payload       Payload
	State         *domainsync.ConvergentState
	Materialized  domainsync.ConvergentSnapshot
	UpdatedAt     int64
	SchemaVersion int
	Code          string
	Detail        string
	// PayloadMismatch reports that the inline payload does not agree with the
	// sanitized CRDT state even though the two describe the same records once
	// every pluginData spelling is stripped. The state wins, but the provider
	// must be rewritten once with the canonical materialization.
	PayloadMismatch bool
	// NeedsUpgrade reports that the provider still uses the legacy schema and
	// must be rewritten with the current one.
	NeedsUpgrade bool
}

func (r convergentRemote) exists() bool { return r.Kind != convergentRemoteMissing }

func (r convergentRemote) structuralError() error {
	switch r.Kind {
	case convergentRemoteFuture, convergentRemoteIncompatible:
		return fmt.Errorf("%w: provider schema %d", ErrUnsupportedVersion, r.SchemaVersion)
	case convergentRemoteInvalid:
		return fmt.Errorf("%w: %s", ErrConvergentCorrupt, r.Detail)
	}
	return nil
}

func (s *Service) readConvergentRemote(ctx context.Context, token domainsync.Token) (convergentRemote, domainsync.Token, error) {
	remote := s.activeRemote()
	file, exists, nextToken, err := s.readRemote(ctx, remote, token)
	if err != nil {
		return convergentRemote{}, nextToken, err
	}
	if !exists {
		return convergentRemote{Kind: convergentRemoteMissing}, nextToken, nil
	}
	envelope, err := domainsync.UnmarshalFile(file.Content)
	if err != nil {
		return convergentRemote{
			Kind:   convergentRemoteInvalid,
			File:   file,
			Code:   "corrupt-envelope",
			Detail: err.Error(),
		}, nextToken, nil
	}
	updatedAt := envelope.Meta.UpdatedAt
	if file.UpdatedAt != 0 {
		updatedAt = file.UpdatedAt
	}
	base := convergentRemote{
		File:          file,
		UpdatedAt:     updatedAt,
		SchemaVersion: envelope.Meta.SyncSchemaVersion,
	}
	switch {
	case envelope.Meta.SyncSchemaVersion == 0 || envelope.Meta.SyncSchemaVersion == 1:
		base.Kind = convergentRemoteV1
	case envelope.Meta.SyncSchemaVersion == 2 ||
		envelope.Meta.SyncSchemaVersion == domainsync.ConvergentSchemaVersion:
		base.Kind = convergentRemoteV2
		base.NeedsUpgrade = envelope.Meta.SyncSchemaVersion < domainsync.ConvergentSchemaVersion
	case envelope.Meta.SyncSchemaVersion > domainsync.ConvergentSchemaVersion:
		base.Kind = convergentRemoteFuture
		base.Code = "unsupported-newer-schema"
		base.Detail = fmt.Sprintf("provider schema version %d", envelope.Meta.SyncSchemaVersion)
		return base, nextToken, nil
	default:
		base.Kind = convergentRemoteInvalid
		base.Code = "invalid-schema"
		base.Detail = fmt.Sprintf("provider schema version %d", envelope.Meta.SyncSchemaVersion)
		return base, nextToken, nil
	}
	plaintext, err := domainsync.DecryptPayload(envelope, s.passwordValue())
	if err != nil {
		switch {
		case errors.Is(err, domainsync.ErrPasswordRequired):
			return convergentRemote{}, nextToken, ErrPasswordRequired
		case errors.Is(err, domainsync.ErrWrongPassword):
			return convergentRemote{}, nextToken, ErrWrongPassword
		default:
			base.Kind = convergentRemoteInvalid
			base.Code = "corrupt-envelope"
			base.Detail = err.Error()
			return base, nextToken, nil
		}
	}
	payload, err := decodePayloadBytes(plaintext)
	if err != nil {
		if errors.Is(err, ErrUnsupportedVersion) {
			base.Kind = convergentRemoteIncompatible
			base.Code = "legacy-notes"
			base.Detail = err.Error()
			return base, nextToken, nil
		}
		base.Kind = convergentRemoteInvalid
		base.Code = "corrupt-envelope"
		base.Detail = err.Error()
		return base, nextToken, nil
	}
	base.Payload = payload
	if base.Kind == convergentRemoteV1 {
		if len(payload.ConvergentSync) > 0 && !isJSONNull(payload.ConvergentSync) {
			base.Kind = convergentRemoteInvalid
			base.Code = "envelope-metadata-mismatch"
			base.Detail = "v1 metadata carries a convergent envelope"
		}
		return base, nextToken, nil
	}
	// v2: the envelope is mandatory, must parse strictly, and its materialized
	// winners must match the inline v1 snapshot exactly.
	if len(payload.ConvergentSync) == 0 {
		base.Kind = convergentRemoteInvalid
		base.Code = "missing-envelope"
		base.Detail = "v2 payload has no convergent envelope"
		return base, nextToken, nil
	}
	parsed, err := domainsync.ParseConvergentEnvelope(payload.ConvergentSync)
	if err != nil {
		base.Kind = convergentRemoteInvalid
		base.Code = "damaged-envelope"
		base.Detail = err.Error()
		return base, nextToken, nil
	}
	if parsed.SchemaVersion != base.SchemaVersion {
		base.Kind = convergentRemoteInvalid
		base.Code = "envelope-metadata-mismatch"
		base.Detail = "provider metadata and envelope schema versions disagree"
		return base, nextToken, nil
	}
	upgraded, upgradedState, err := domainsync.UpgradeConvergentState(parsed.State)
	if err != nil {
		if errors.Is(err, domainsync.ErrConvergentLegacyNotes) {
			base.Kind = convergentRemoteIncompatible
			base.Code = "legacy-notes"
			base.Detail = "provider state contains legacy Note data"
			return base, nextToken, nil
		}
		base.Kind = convergentRemoteInvalid
		base.Code = "damaged-envelope"
		base.Detail = err.Error()
		return base, nextToken, nil
	}
	if upgradedState {
		parsed.SchemaVersion = domainsync.ConvergentSchemaVersion
		base.NeedsUpgrade = true
	}
	parsed.State = upgraded
	// A replica written before Host Groups had stable IDs is migrated before
	// it is compared with the inline snapshot. The migration is derived from
	// the old state, so every device that joins the same replica performs the
	// same rewrite.
	migrated, migratedGroups, err := migrateGroupFamily(parsed.State)
	if err != nil {
		base.Kind = convergentRemoteInvalid
		base.Code = "damaged-envelope"
		base.Detail = err.Error()
		return base, nextToken, nil
	}
	if migratedGroups {
		base.NeedsUpgrade = true
	}
	parsed.State = migrated
	materialized, err := payloadSnapshot(payload)
	if err != nil {
		base.Kind = convergentRemoteInvalid
		base.Code = "damaged-materialized-payload"
		base.Detail = err.Error()
		return base, nextToken, nil
	}
	// Compare the envelope with the materialized payload after applying the
	// same per-namespace quarantine rule to the state side. The payload decode
	// already removed malformed namespaces individually; leaving them in the
	// envelope view would make every sync of an otherwise valid replica fail
	// with a permanent envelope mismatch and drop the valid siblings.
	stateSnapshot, stateRejected, err := sanitizedStateSnapshot(parsed.State)
	if err != nil {
		base.Kind = convergentRemoteInvalid
		base.Code = "damaged-envelope"
		base.Detail = err.Error()
		return base, nextToken, nil
	}
	if err := domainsync.EnvelopeMatchesSnapshot(parsed.State, materialized); err != nil {
		// The sanitized state can still materialize exactly like the inline
		// payload. Failing that, the two views may differ only in which
		// duplicate pluginData spelling wins: the inline decode is
		// document-ordered and the CRDT materializer is key-sorted. ADR 0011
		// makes the sanitized CRDT state authoritative, and the repair below
		// publishes a canonical replica, but any other difference still fails
		// closed.
		if !snapshotsEqual(stateSnapshot, materialized) {
			if !snapshotsEqualIgnoringPluginData(stateSnapshot, materialized) {
				base.Kind = convergentRemoteInvalid
				base.Code = "envelope-materialized-mismatch"
				base.Detail = err.Error()
				return base, nextToken, nil
			}
			// The views agree on every Vault-owned field but not on the opaque
			// pluginData property. Accept the sanitized state, and force one
			// rewrite so the provider's inline copy becomes canonical too.
			base.PayloadMismatch = true
		}
	}
	// The inline payload decode and the envelope normalization can both reject
	// a namespace. Keep both reports so an inline-payload-only quarantine is
	// persisted and surfaced instead of being silently dropped.
	base.Payload.PluginDataQuarantines = mergeRejectedPluginData(
		base.Payload.PluginDataQuarantines, stateRejected)
	base.State = &parsed.State
	base.Materialized = stateSnapshot
	return base, nextToken, nil
}

func isJSONNull(raw json.RawMessage) bool {
	return strings.TrimSpace(string(raw)) == "null"
}

// ---------------------------------------------------------------------------
// Migration planning
// ---------------------------------------------------------------------------

type convergentMigrationInput struct {
	DeviceID       string
	Now            int64
	Strategy       domainsync.Strategy
	Local          Payload
	LocalSnapshot  domainsync.ConvergentSnapshot
	LegacyBaseline *Payload
	Remote         convergentRemote
	// Resolutions records the user's per-field keep-local/keep-remote choices,
	// each tagged with the conflict set it was made against. They are applied
	// inside planning, before the conflict gate, so the chosen values travel
	// through the ordinary migration materialization. A choice from an earlier
	// attempt is ignored.
	Resolutions map[string]convergentMigrationResolution
}

// convergentMigrationResolution is one in-flight per-field choice. Attempt
// identifies the conflict set the user saw; a changed value on either side
// changes the attempt and retires the choice.
type convergentMigrationResolution struct {
	Side    ConvergentConflictSide
	Attempt string
}

type convergentPlan struct {
	Preview      ConvergentMigrationPreview
	State        *domainsync.ConvergentState
	Materialized *Payload
	Settings     map[string]json.RawMessage
}

func (p *convergentPlan) block(code, detail string) {
	p.Preview.BlockedReasons = append(p.Preview.BlockedReasons, ConvergentBlockedReason{Code: code, Detail: detail})
	p.Preview.CanInitialize = false
	p.State = nil
	p.Materialized = nil
}

func planConvergentMigration(input convergentMigrationInput) convergentPlan {
	plan := convergentPlan{Preview: ConvergentMigrationPreview{
		SchemaVersion:         domainsync.ConvergentSchemaVersion,
		ProviderSchemaVersion: input.Remote.SchemaVersion,
		LocalSchemaVersion:    0,
	}}
	remote := input.Remote
	if remote.Kind == convergentRemoteFuture {
		plan.block("unsupported-newer-schema", fmt.Sprintf("provider schema %d", remote.SchemaVersion))
		return plan
	}
	if remote.Kind == convergentRemoteIncompatible {
		plan.block(remote.Code, remote.Detail)
		return plan
	}
	if remote.Kind == convergentRemoteInvalid {
		plan.block(remote.Code, remote.Detail)
		return plan
	}
	localSnapshot := input.LocalSnapshot
	// Remote values shown in the conflict list come from the provider's
	// materialized winner. A v1 provider has no envelope, so its payload is
	// converted the same way the merge converted it.
	remoteSnapshot := input.Remote.Materialized
	if input.Remote.Kind == convergentRemoteV1 {
		if snapshot, err := payloadSnapshot(input.Remote.Payload); err == nil {
			remoteSnapshot = snapshot
		}
	}
	options := MergeOptions{PreserveDeletions: domainsync.IsPreserveDeletionsStrategy(input.Strategy)}

	var state domainsync.ConvergentState
	var materialized Payload
	var settings map[string]json.RawMessage
	legacyBootstrap := false

	switch remote.Kind {
	case convergentRemoteV2:
		if remote.State == nil {
			plan.block("damaged-envelope", "provider state is missing")
			return plan
		}
		state = *remote.State
		settings = chooseSettings(&remote.Payload, nil, input.Local)
		switch {
		case vaultSnapshotsEqual(localSnapshot, remote.Materialized):
			materialized = remote.Payload
		case input.LegacyBaseline != nil:
			merged, err := MergePayloads(input.LegacyBaseline, input.Local, remote.Payload, options)
			if err != nil {
				plan.block("legacy-merge-failed", err.Error())
				return plan
			}
			if len(merged.Conflicts) > 0 {
				plan.block("legacy-conflict", fmt.Sprintf("%d unresolved legacy changes", len(merged.Conflicts)))
				return plan
			}
			mergedSnapshot, err := payloadSnapshot(merged.Payload)
			if err != nil {
				plan.block("legacy-merge-failed", err.Error())
				return plan
			}
			next, _, err := domainsync.ApplyConvergentSnapshot(state, mergedSnapshot, input.DeviceID, input.Now, false)
			if err != nil {
				plan.block("damaged-envelope", err.Error())
				return plan
			}
			state = next
			materialized = merged.Payload
			settings = chooseSettings(&merged.Payload, input.LegacyBaseline, input.Local)
		case !snapshotHasVaultData(localSnapshot):
			// Fresh install: adopt the v2 cloud copy rather than turning
			// first-launch defaults into edits.
			materialized = remote.Payload
		default:
			plan.block("no-trusted-baseline", "local and provider data differ and no trusted baseline exists")
			return plan
		}
	case convergentRemoteV1:
		// A v1 lineage is the only source of pre-CRDT tombstones; they must
		// enter the v2 state below or a stale replica can resurrect them.
		legacyBootstrap = true
		remoteSnapshot, err := payloadSnapshot(remote.Payload)
		if err != nil {
			plan.block("damaged-materialized-payload", err.Error())
			return plan
		}
		settings = chooseSettings(&remote.Payload, input.LegacyBaseline, input.Local)
		switch {
		case input.LegacyBaseline != nil:
			merged, err := MergePayloads(input.LegacyBaseline, input.Local, remote.Payload, options)
			if err != nil {
				plan.block("legacy-merge-failed", err.Error())
				return plan
			}
			if len(merged.Conflicts) > 0 {
				plan.block("legacy-conflict", fmt.Sprintf("%d unresolved legacy changes", len(merged.Conflicts)))
				return plan
			}
			mergedSnapshot, err := payloadSnapshot(merged.Payload)
			if err != nil {
				plan.block("legacy-merge-failed", err.Error())
				return plan
			}
			state, err = domainsync.CreateConvergentStateFromSnapshot(mergedSnapshot, input.DeviceID, input.Now)
			if err != nil {
				plan.block("legacy-merge-failed", err.Error())
				return plan
			}
			materialized = merged.Payload
			settings = chooseSettings(&merged.Payload, input.LegacyBaseline, input.Local)
		case !snapshotHasVaultData(remoteSnapshot):
			if !snapshotHasVaultData(localSnapshot) {
				plan.block("empty-vault", "both the local Vault and the provider are empty")
				return plan
			}
			state, err = domainsync.CreateConvergentStateFromSnapshot(localSnapshot, input.DeviceID, input.Now)
			if err != nil {
				plan.block("damaged-materialized-payload", err.Error())
				return plan
			}
			materialized = input.Local
		case !snapshotHasVaultData(localSnapshot) || vaultSnapshotsEqual(localSnapshot, remoteSnapshot):
			state, err = domainsync.CreateConvergentStateFromSnapshot(remoteSnapshot, input.DeviceID, input.Now)
			if err != nil {
				plan.block("damaged-materialized-payload", err.Error())
				return plan
			}
			materialized = remote.Payload
		default:
			plan.block("no-trusted-baseline", "local and provider data differ and no trusted baseline exists")
			return plan
		}
	case convergentRemoteMissing:
		// The local v1 payload still carries tombstones for records deleted on
		// this device; preserve them when bootstrapping v2 locally.
		legacyBootstrap = true
		if !snapshotHasAnyData(localSnapshot) {
			plan.block("empty-vault", "the local Vault has no syncable records")
			return plan
		}
		var err error
		state, err = domainsync.CreateConvergentStateFromSnapshot(localSnapshot, input.DeviceID, input.Now)
		if err != nil {
			plan.block("damaged-materialized-payload", err.Error())
			return plan
		}
		materialized = input.Local
		settings = chooseSettings(nil, nil, input.Local)
	default:
		plan.block("invalid-schema", "provider schema is not readable")
		return plan
	}

	materializedSnapshot, err := payloadSnapshot(materialized)
	if err != nil {
		plan.block("damaged-materialized-payload", err.Error())
		return plan
	}
	// Settings are part of the v2 state now, so the document set chosen for the
	// migration must enter the state explicitly. A v1 remote often has no
	// settings at all; without this step the first published v2 envelope would
	// silently drop the portable settings this device already has.
	if len(settings) > 0 {
		settingsSnapshot, err := portableSettingsSnapshot(settings)
		if err != nil {
			plan.block("damaged-materialized-payload", err.Error())
			return plan
		}
		next, _, err := domainsync.ApplyConvergentSnapshot(state, settingsSnapshot, input.DeviceID, input.Now, false)
		if err != nil {
			plan.block("damaged-envelope", err.Error())
			return plan
		}
		state = next
	}
	if legacyBootstrap {
		deletions := legacyConvergentDeletions(materialized, materializedSnapshot)
		imported, _, err := domainsync.ImportConvergentDeletions(state, deletions, input.DeviceID, input.Now)
		if err != nil {
			plan.block("damaged-materialized-payload", err.Error())
			return plan
		}
		state = imported
	}
	if err := domainsync.ValidateConvergentState(state); err != nil {
		plan.block("damaged-envelope", err.Error())
		return plan
	}
	conflicts, err := domainsync.ConvergentConflicts(state)
	if err != nil {
		plan.block("damaged-envelope", err.Error())
		return plan
	}
	// Every choice is tied to the exact contested values it was made against.
	// A plan that finds a different value set starts a new attempt, so a choice
	// for a field the user has not seen again is ignored instead of silently
	// dominating the new remote value.
	attempt := convergentConflictAttempt(conflicts, localSnapshot, remoteSnapshot)
	plan.Preview.attempt = attempt
	resolutions := liveConvergentResolutions(input.Resolutions, attempt)
	if len(conflicts) > 0 && len(resolutions) > 0 {
		// A resolution is a real causal write, not a UI override: the chosen
		// side dominates every retained candidate inside the merged state.
		state, err = resolveConvergentMigrationConflicts(state, conflicts, resolutions, localSnapshot, remoteSnapshot, input.DeviceID, input.Now)
		if err != nil {
			plan.block("conflict-resolution-failed", err.Error())
			return plan
		}
		if conflicts, err = domainsync.ConvergentConflicts(state); err != nil {
			plan.block("damaged-envelope", err.Error())
			return plan
		}
		if len(conflicts) == 0 {
			// The chosen values must reach the materialized Vault and the
			// provider copy, not just the CRDT state.
			materialized, err = payloadFromState(state, settings, input.Now, input.DeviceID)
			if err != nil {
				plan.block("damaged-materialized-payload", err.Error())
				return plan
			}
			if materializedSnapshot, err = payloadSnapshot(materialized); err != nil {
				plan.block("damaged-materialized-payload", err.Error())
				return plan
			}
		}
	}
	plan.Preview.ConflictCount = len(conflicts)
	plan.Preview.Conflicts = convergentMigrationConflictList(conflicts, localSnapshot, remoteSnapshot)
	if len(conflicts) > 0 {
		plan.block("conflicts-unresolved", fmt.Sprintf("%d contested registers", len(conflicts)))
		return plan
	}
	plan.Preview.EntityCount = snapshotEntityCount(materializedSnapshot)
	var remotePtr *Payload
	if remote.exists() {
		remotePtr = &remote.Payload
	}
	if finding := DetectDestructiveSync(materialized, input.LegacyBaseline, remotePtr); finding.Suspicious() {
		plan.block("shrunk-vault", string(finding.Kind))
		return plan
	}
	full, err := payloadFromState(state, settings, input.Now, input.DeviceID)
	if err != nil {
		plan.block("damaged-materialized-payload", err.Error())
		return plan
	}
	// Some of the provider's rejected namespaces never entered the CRDT state:
	// the payload decoder removes them before the state is read, and the
	// envelope itself may be clean. payloadFromState can only report what the
	// state materializes, so carry the provider decoder's diagnostics forward.
	// Otherwise enabling v2 against such a replica would silently drop them.
	if remote.exists() {
		full.PluginDataQuarantines = mergeRejectedPluginData(
			full.PluginDataQuarantines, remote.Payload.PluginDataQuarantines)
	}
	plan.Preview.CanInitialize = true
	plan.State = &state
	plan.Materialized = &full
	plan.Settings = settings
	return plan
}

// convergentFingerprintSalt keeps the value fingerprints from becoming an
// offline verifier for concealed secret values. It is process-local, which is
// sufficient because migration resolutions are process-local too: a fingerprint
// only has to stay stable for as long as the preview it was rendered with.
var convergentFingerprintSalt = func() []byte {
	salt := make([]byte, 32)
	if _, err := rand.Read(salt); err != nil {
		// A deterministic fallback would make hidden credential values
		// guessable from the rendered fingerprint; fail closed instead.
		panic("sync: cannot read entropy for conflict fingerprints: " + err.Error())
	}
	return salt
}()

// convergentConflictFingerprint identifies one conflict by its address and the
// exact local and remote values and presence the user is shown. Unrelated
// preview changes leave it untouched; a change on either side invalidates it.
func convergentConflictFingerprint(
	conflict domainsync.ConvergentConflict,
	local, remote domainsync.ConvergentSnapshot,
) string {
	hash := sha256.New()
	hash.Write(convergentFingerprintSalt)
	for _, part := range []string{conflict.Family, conflict.EntityID, conflict.Field, conflict.Register} {
		fmt.Fprintf(hash, "%d:%s", len(part), part)
	}
	localValue, localPresent := snapshotRegisterValue(local, conflict.Family, conflict.EntityID, conflict.Field)
	remoteValue, remotePresent := snapshotRegisterValue(remote, conflict.Family, conflict.EntityID, conflict.Field)
	for _, value := range []json.RawMessage{localValue, remoteValue} {
		fmt.Fprintf(hash, "|%d:", len(value))
		hash.Write(value)
	}
	fmt.Fprintf(hash, "|%t%t", localPresent, remotePresent)
	return hex.EncodeToString(hash.Sum(nil))
}

// convergentConflictAttempt fingerprints the contested values the user is
// shown. A resolution is scoped to this fingerprint: when either side's value
// or presence changes anywhere in the set, old choices no longer match and are
// dropped. Per-conflict fingerprints are sorted so a stable conflict set keeps
// the same attempt regardless of enumeration order.
func convergentConflictAttempt(
	conflicts []domainsync.ConvergentConflict,
	local, remote domainsync.ConvergentSnapshot,
) string {
	if len(conflicts) == 0 {
		return ""
	}
	fingerprints := make([]string, 0, len(conflicts))
	for _, conflict := range conflicts {
		fingerprints = append(fingerprints, convergentConflictFingerprint(conflict, local, remote))
	}
	sort.Strings(fingerprints)
	hash := sha256.New()
	hash.Write(convergentFingerprintSalt)
	for _, fingerprint := range fingerprints {
		fmt.Fprintf(hash, "%d:%s", len(fingerprint), fingerprint)
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// liveConvergentResolutions keeps only the choices recorded against the
// attempt currently on screen. Choices made for a different value set are
// dropped rather than applied to a field the user no longer sees.
func liveConvergentResolutions(
	recorded map[string]convergentMigrationResolution,
	attempt string,
) map[string]ConvergentConflictSide {
	if len(recorded) == 0 || attempt == "" {
		return nil
	}
	live := make(map[string]ConvergentConflictSide, len(recorded))
	for register, choice := range recorded {
		if choice.Attempt != attempt {
			continue
		}
		live[register] = choice.Side
	}
	return live
}

// resolveConvergentMigrationConflicts applies the user's per-field choices to
// contested registers. Only registers that are currently listed are touched,
// so a stale resolution left from an earlier attempt cannot silently change a
// field the user never saw.
func resolveConvergentMigrationConflicts(
	state domainsync.ConvergentState,
	conflicts []domainsync.ConvergentConflict,
	resolutions map[string]ConvergentConflictSide,
	localSnapshot, remoteSnapshot domainsync.ConvergentSnapshot,
	node string,
	now int64,
) (domainsync.ConvergentState, error) {
	for _, conflict := range conflicts {
		side, chosen := resolutions[conflict.Register]
		if !chosen {
			continue
		}
		snapshot := localSnapshot
		if side == ConvergentConflictKeepRemote {
			snapshot = remoteSnapshot
		}
		value, present := snapshotRegisterValue(snapshot, conflict.Family, conflict.EntityID, conflict.Field)
		if conflict.Field == domainsync.PresenceField {
			// Presence only records existence, so the chosen value is true even
			// when the chosen side is the deletion.
			value = convergentPresenceValue
		}
		next, err := domainsync.ResolveConvergentRegister(state, conflict.Family, conflict.EntityID, conflict.Field, value, !present, node, now)
		if err != nil {
			return domainsync.ConvergentState{}, err
		}
		state = next
	}
	return state, nil
}

// snapshotRegisterValue reads one register's materialized value out of a v1
// snapshot. A presence register reports true when the entity is visible.
func snapshotRegisterValue(snapshot domainsync.ConvergentSnapshot, family, id, field string) (json.RawMessage, bool) {
	for _, record := range snapshot.Families[family] {
		if record.ID != id {
			continue
		}
		if field == domainsync.PresenceField {
			return convergentPresenceValue, true
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(record.Value, &fields); err != nil {
			return nil, false
		}
		value, exists := fields[field]
		return value, exists
	}
	return nil, false
}

// convergentSecretMarkers mirror the MCP approval-summary redaction rule: a
// register whose field name or whose JSON keys look like a credential is never
// rendered in the migration surface. Only names are matched, never string
// values, so a Host labeled "tokenizer" stays visible.
var convergentSecretMarkers = []string{
	"password", "passphrase", "secret", "token", "privatekey", "private_key",
	"apikey", "api_key", "access_key", "accesskey", "credential", "content",
}

// convergentPresenceValue is the only value a presence register stores.
var convergentPresenceValue = json.RawMessage("true")

// convergentMigrationConflictList turns the CRDT conflict descriptors into the
// preview's per-field list, attaching the value each side would keep.
func convergentMigrationConflictList(
	conflicts []domainsync.ConvergentConflict,
	localSnapshot, remoteSnapshot domainsync.ConvergentSnapshot,
) []ConvergentMigrationConflict {
	if len(conflicts) == 0 {
		return nil
	}
	list := make([]ConvergentMigrationConflict, 0, len(conflicts))
	for _, conflict := range conflicts {
		localValue, localPresent := snapshotRegisterValue(localSnapshot, conflict.Family, conflict.EntityID, conflict.Field)
		remoteValue, remotePresent := snapshotRegisterValue(remoteSnapshot, conflict.Family, conflict.EntityID, conflict.Field)
		entry := ConvergentMigrationConflict{
			Family:        conflict.Family,
			EntityID:      convergentConflictDisplayID(conflict.EntityID),
			Field:         conflict.Field,
			Register:      conflict.Register,
			Fingerprint:   convergentConflictFingerprint(conflict, localSnapshot, remoteSnapshot),
			LocalPresent:  localPresent,
			RemotePresent: remotePresent,
		}
		if convergentConflictIsSecret(conflict.Family, conflict.Field, localValue, remoteValue) {
			entry.Secret = true
		} else {
			entry.LocalValue = localValue
			entry.RemoteValue = remoteValue
		}
		list = append(list, entry)
	}
	return list
}

// convergentConflictDisplayID makes a composite entity ID printable. The
// secrets family keys records on {entityType, entityId, field} joined by the
// unit separator, so the raw ID carries control bytes that must never reach the
// settings surface. The raw identity remains internal: Register is the
// resolution identity and is left untouched.
func convergentConflictDisplayID(entityID string) string {
	var builder strings.Builder
	builder.Grow(len(entityID))
	for _, character := range entityID {
		switch {
		case character == '\x1f':
			builder.WriteByte('/')
		case character < 0x20 || character == 0x7f:
			// Drop remaining control characters rather than render them.
		default:
			builder.WriteRune(character)
		}
	}
	return builder.String()
}

func convergentConflictIsSecret(family, field string, localValue, remoteValue json.RawMessage) bool {
	if family == "secrets" || convergentNameIsSecret(field) {
		return true
	}
	return convergentValueNamesSecret(localValue) || convergentValueNamesSecret(remoteValue)
}

func convergentNameIsSecret(name string) bool {
	lower := strings.ToLower(name)
	for _, marker := range convergentSecretMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// convergentValueNamesSecret walks a record's JSON structure looking for
// credential-like keys. String values are never scanned: a label that happens
// to say "tokenizer" is not a credential.
func convergentValueNamesSecret(value json.RawMessage) bool {
	var decoded any
	if err := json.Unmarshal(value, &decoded); err != nil {
		return false
	}
	return convergentJSONNamesSecret(decoded)
}

func convergentJSONNamesSecret(node any) bool {
	switch typed := node.(type) {
	case map[string]any:
		for key, child := range typed {
			if convergentNameIsSecret(key) || convergentJSONNamesSecret(child) {
				return true
			}
		}
	case []any:
		for _, child := range typed {
			if convergentJSONNamesSecret(child) {
				return true
			}
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Enable / pause / restore
// ---------------------------------------------------------------------------

// SetConvergentEnabled enables v2 (running the fail-closed migration when this
// is the first time) or pauses an initialized replica. It never downgrades.
// An explicit enable starts a fresh migration attempt, so choices made while
// resolving an earlier attempt are dropped rather than silently applied to a
// conflict the user is no longer looking at.
func (s *Service) SetConvergentEnabled(ctx context.Context, enabled bool) (ConvergentMigrationPreview, error) {
	if enabled {
		s.clearMigrationResolutions()
	}
	return s.setConvergentEnabled(ctx, enabled)
}

// setConvergentEnabled is the planning path shared with the resolution
// methods, which must keep the choices recorded so far.
func (s *Service) setConvergentEnabled(ctx context.Context, enabled bool) (ConvergentMigrationPreview, error) {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()

	config := s.currentConfig()
	if !config.Connected {
		return ConvergentMigrationPreview{}, ErrNotConfigured
	}
	if s.passwordValue() == "" {
		s.finishSync(ProblemPasswordRequired)
		return ConvergentMigrationPreview{}, ErrPasswordRequired
	}
	if enabled && config.PendingConflict != nil {
		// The pending conflict keeps the losing cloud envelope only in this
		// device's encrypted conflict record. Migrating now would clear that
		// record and publish v2 without retaining the only copy of those
		// bytes, so refuse before any provider or local write.
		preview := ConvergentMigrationPreview{
			SchemaVersion: domainsync.ConvergentSchemaVersion,
			BlockedReasons: []ConvergentBlockedReason{{
				Code:   "pending-conflict",
				Detail: fmt.Sprintf("%d unresolved conflict items", len(config.PendingConflict.Items)),
			}},
		}
		s.setConvergentInfo(ConvergentInfo{
			SchemaVersion: config.Convergent.SchemaVersion,
			Enabled:       config.Convergent.Enabled,
			Phase:         "blocked",
			Migration:     &preview,
			ConflictCount: len(config.PendingConflict.Items),
		})
		s.finishSync(ProblemConvergentMigration)
		return preview, fmt.Errorf("%w: pending-conflict", ErrConvergentMigration)
	}
	if !enabled {
		if config.Convergent.SchemaVersion == 0 {
			return ConvergentMigrationPreview{SchemaVersion: domainsync.ConvergentSchemaVersion, CanInitialize: true}, nil
		}
		if config.Convergent.SchemaVersion != domainsync.ConvergentSchemaVersion &&
			config.Convergent.SchemaVersion != 2 {
			s.finishSync(ProblemConvergentCorrupt)
			return ConvergentMigrationPreview{}, ErrConvergentCorrupt
		}
		config.Convergent.Enabled = false
		if err := s.saveConvergentConfig(config); err != nil {
			return ConvergentMigrationPreview{}, err
		}
		s.setConvergentInfo(func() ConvergentInfo {
			info := convergentInfoFor(config)
			info.Migration = &ConvergentMigrationPreview{
				SchemaVersion:      domainsync.ConvergentSchemaVersion,
				CanInitialize:      true,
				AlreadyInitialized: true,
			}
			return info
		}())
		s.mu.Lock()
		s.status = StatusSynced
		s.problem = ProblemConvergentPaused
		s.syncing = false
		s.mu.Unlock()
		s.changed()
		return ConvergentMigrationPreview{
			SchemaVersion:      domainsync.ConvergentSchemaVersion,
			CanInitialize:      true,
			AlreadyInitialized: true,
		}, nil
	}

	token, err := s.ensureFreshToken(ctx)
	if err != nil {
		s.fail(problemFor(err))
		return ConvergentMigrationPreview{}, err
	}
	if endpoint := insecureEndpointForToken(token); endpoint != "" {
		s.mu.Lock()
		confirmed := s.insecureConfirmedEndpoint == endpoint
		s.mu.Unlock()
		if !confirmed {
			s.fail(ProblemInsecureEndpoint)
			return ConvergentMigrationPreview{}, ErrInsecureEndpoint
		}
	}

	if config.Convergent.SchemaVersion == domainsync.ConvergentSchemaVersion ||
		config.Convergent.SchemaVersion == 2 {
		// Already initialized (possibly paused): resume without a second
		// migration and without touching provider bytes.
		config.Convergent.Enabled = true
		if err := s.saveConvergentConfig(config); err != nil {
			return ConvergentMigrationPreview{}, err
		}
		s.clearMigrationResolutions()
		s.setConvergentInfo(convergentInfoFor(config))
		return ConvergentMigrationPreview{
			SchemaVersion:      domainsync.ConvergentSchemaVersion,
			CanInitialize:      true,
			AlreadyInitialized: true,
			LocalSchemaVersion: domainsync.ConvergentSchemaVersion,
		}, nil
	}
	if config.Convergent.SchemaVersion != 0 {
		s.finishSync(ProblemConvergentCorrupt)
		return ConvergentMigrationPreview{}, ErrConvergentCorrupt
	}

	local, err := s.vault.Snapshot(ctx)
	if err != nil {
		s.finishSync(ProblemLocal)
		return ConvergentMigrationPreview{}, err
	}
	remote, _, err := s.readConvergentRemote(ctx, token)
	if err != nil {
		s.fail(problemFor(err))
		return ConvergentMigrationPreview{}, err
	}
	if remote.Kind == convergentRemoteIncompatible {
		preview := ConvergentMigrationPreview{
			SchemaVersion:         domainsync.ConvergentSchemaVersion,
			ProviderSchemaVersion: remote.SchemaVersion,
			BlockedReasons: []ConvergentBlockedReason{{
				Code:   remote.Code,
				Detail: remote.Detail,
			}},
		}
		info := convergentInfoFor(config)
		info.Phase = "blocked"
		info.Migration = &preview
		s.setConvergentInfo(info)
		s.finishSync(ProblemUnsupported)
		return preview, fmt.Errorf("%w: %s", ErrUnsupportedVersion, remote.Detail)
	}
	if remote.exists() {
		// The migration compares the local snapshot with the provider's
		// materialized state. Documents this phone does not manage exist only
		// on the provider (or in the trusted baseline), so adopt their current
		// values for the comparison instead of treating them as local deletions.
		local.Settings = s.carryUnmanagedSettings(local.Settings, remote.Payload.Settings)
	}
	localSnapshot, err := payloadSnapshot(local)
	if err != nil {
		s.finishSync(ProblemLocal)
		return ConvergentMigrationPreview{}, err
	}
	baseline, baselineProblem := s.strictLegacyBaseline(config)
	if baselineProblem != "" {
		preview := ConvergentMigrationPreview{
			SchemaVersion:         domainsync.ConvergentSchemaVersion,
			ProviderSchemaVersion: remote.SchemaVersion,
			BlockedReasons:        []ConvergentBlockedReason{{Code: "corrupt-local-baseline", Detail: baselineProblem}},
		}
		s.setConvergentInfo(ConvergentInfo{
			SchemaVersion: 0,
			Phase:         "blocked",
			Migration:     &preview,
		})
		s.finishSync(ProblemConvergentMigration)
		return preview, fmt.Errorf("%w: %s", ErrConvergentMigration, baselineProblem)
	}
	if baseline != nil && remote.exists() {
		// The legacy anchor records what both sides agreed on last time. For a
		// document this phone does not manage, the provider's current value is
		// the truthful baseline: the anchor may predate a desktop edit, and
		// using it would make the migration resurrect the old copy or read the
		// desktop's deletion as a local change.
		comparable := *baseline
		comparable.Settings = s.carryUnmanagedSettings(comparable.Settings, remote.Payload.Settings)
		baseline = &comparable
	}
	plan := planConvergentMigration(convergentMigrationInput{
		DeviceID:       config.DeviceID,
		Now:            s.now().UnixMilli(),
		Strategy:       domainsync.NormalizeStrategy(config.Strategy),
		Local:          local,
		LocalSnapshot:  localSnapshot,
		LegacyBaseline: baseline,
		Remote:         remote,
		Resolutions:    s.migrationResolutionChoices(),
	})
	if !plan.Preview.CanInitialize || plan.State == nil || plan.Materialized == nil {
		info := convergentInfoFor(config)
		info.Phase = "blocked"
		info.Migration = &plan.Preview
		info.ConflictCount = plan.Preview.ConflictCount
		info.EntityCount = plan.Preview.EntityCount
		s.setConvergentInfo(info)
		s.finishSync(ProblemConvergentMigration)
		detail := "migration is blocked"
		if len(plan.Preview.BlockedReasons) > 0 {
			detail = plan.Preview.BlockedReasons[0].Code
		}
		return plan.Preview, fmt.Errorf("%w: %s", ErrConvergentMigration, detail)
	}

	s.mu.Lock()
	s.status = StatusSyncing
	s.syncing = true
	s.problem = ProblemNone
	s.guard = GuardFinding{}
	s.mu.Unlock()
	info := convergentInfoFor(config)
	info.Phase = "migrating"
	info.Migration = &plan.Preview
	info.ConflictCount = plan.Preview.ConflictCount
	info.EntityCount = plan.Preview.EntityCount
	s.setConvergentInfo(info)

	// A protective backup is mandatory before the migration mutates local
	// data or the provider's bytes. There is no configuration in which
	// migration may proceed without a restore point.
	if err := s.requireProtectiveBackup(ctx); err != nil {
		s.finishSync(ProblemBackup)
		return plan.Preview, err
	}
	migratedSnapshot, err := payloadSnapshot(*plan.Materialized)
	if err != nil {
		s.finishSync(ProblemLocal)
		return plan.Preview, err
	}
	if !snapshotsEqual(localSnapshot, migratedSnapshot) ||
		len(plan.Materialized.PluginDataQuarantines) > 0 {
		if err := s.applyPayload(ctx, *plan.Materialized); err != nil {
			s.finishSync(ProblemLocal)
			return plan.Preview, err
		}
		s.notifySnapshotApplied()
	}
	applied, err := s.vault.Snapshot(ctx)
	if err != nil {
		s.finishSync(ProblemLocal)
		return plan.Preview, err
	}
	replicaBlob, replicaSignature, err := s.sealConvergentState(*plan.State)
	if err != nil {
		s.finishSync(ProblemLocal)
		return plan.Preview, err
	}
	config = s.currentConfig()
	config.Convergent = ConvergentConfig{
		SchemaVersion:    domainsync.ConvergentSchemaVersion,
		Enabled:          true,
		Replica:          replicaBlob,
		ReplicaSignature: replicaSignature,
	}
	if remote.exists() {
		verifiedBlob, verifiedSignature, err := s.sealVerifiedPayload(remote.Payload)
		if err != nil {
			s.finishSync(ProblemLocal)
			return plan.Preview, err
		}
		config.Convergent.VerifiedPayload = verifiedBlob
		config.Convergent.VerifiedSignature = verifiedSignature
		config.Convergent.LastVerifiedAt = remote.UpdatedAt
	}
	// Persist the explicit marker and the durable replica before the first
	// network write. A failure after this point is a resumable partial
	// publication, never a v1 fallback.
	if err := s.saveConvergentConfig(config); err != nil {
		s.finishSync(ProblemLocal)
		return plan.Preview, err
	}
	s.clearMigrationResolutions()
	info.Phase = "verifying"
	info.SchemaVersion = domainsync.ConvergentSchemaVersion
	info.Enabled = true
	s.setConvergentInfo(info)

	if _, syncErr := s.syncConvergent(ctx, TriggerManual, false, token, applied, s.currentConfig()); syncErr != nil {
		return plan.Preview, syncErr
	}
	plan.Preview.CanInitialize = true
	return plan.Preview, nil
}

// ResolveConvergentMigrationConflict records one per-field choice and retries
// the migration. The fresh plan must still list the same register with the
// same value fingerprint the user saw; otherwise the choice is not recorded,
// the migration does not complete, and the refreshed preview says the conflict
// changed so the user can review it again.
func (s *Service) ResolveConvergentMigrationConflict(ctx context.Context, resolution ConvergentConflictResolution) (ConvergentMigrationPreview, error) {
	if resolution.Register == "" || resolution.Fingerprint == "" ||
		(resolution.Side != ConvergentConflictKeepLocal && resolution.Side != ConvergentConflictKeepRemote) {
		return ConvergentMigrationPreview{}, fmt.Errorf("%w: invalid conflict resolution", ErrConvergentMigration)
	}
	preview, err := s.setConvergentEnabled(ctx, true)
	if err == nil {
		return preview, nil
	}
	if !errors.Is(err, ErrConvergentMigration) {
		return preview, err
	}
	conflict, listed := convergentPreviewConflict(preview, resolution.Register)
	if !listed || conflict.Fingerprint != resolution.Fingerprint {
		return s.reportMigrationConflictChanged(preview, resolution.Register)
	}
	s.recordMigrationResolution(resolution.Register, resolution.Side, preview.attempt)
	return s.setConvergentEnabled(ctx, true)
}

// ResolveConvergentMigrationConflicts is the bulk action for the remaining
// conflicts: it applies the same side to every register the user saw, then
// retries migration. The whole action is verified before any choice is
// recorded; if any expected fingerprint no longer matches the fresh plan,
// nothing is applied. Registers already resolved field by field stay as the
// user chose them and are not part of the rendered remaining list.
func (s *Service) ResolveConvergentMigrationConflicts(ctx context.Context, side ConvergentConflictSide, expected []ConvergentConflictExpectation) (ConvergentMigrationPreview, error) {
	if side != ConvergentConflictKeepLocal && side != ConvergentConflictKeepRemote {
		return ConvergentMigrationPreview{}, fmt.Errorf("%w: invalid conflict side", ErrConvergentMigration)
	}
	if len(expected) == 0 {
		return ConvergentMigrationPreview{}, fmt.Errorf("%w: no conflicts to resolve", ErrConvergentMigration)
	}
	for _, want := range expected {
		if want.Register == "" || want.Fingerprint == "" {
			return ConvergentMigrationPreview{}, fmt.Errorf("%w: invalid conflict expectation", ErrConvergentMigration)
		}
	}
	preview, err := s.setConvergentEnabled(ctx, true)
	if err == nil {
		return preview, nil
	}
	if !errors.Is(err, ErrConvergentMigration) {
		return preview, err
	}
	if len(preview.Conflicts) == 0 {
		return preview, err
	}
	// Verify every row before recording anything: a bulk action that saw a
	// changed row must apply none, never the subset that happens to still
	// match.
	for _, want := range expected {
		conflict, listed := convergentPreviewConflict(preview, want.Register)
		if !listed || conflict.Fingerprint != want.Fingerprint {
			return s.reportMigrationConflictChanged(preview, want.Register)
		}
	}
	for _, want := range expected {
		s.recordMigrationResolution(want.Register, side, preview.attempt)
	}
	return s.setConvergentEnabled(ctx, true)
}

// reportMigrationConflictChanged keeps the refusal visible: it refreshes the
// blocked preview with the new values, appends an explicit changed-conflict
// reason, and raises a typed problem. No choice is recorded and no provider or
// local write happens before the user reviews the new rows.
func (s *Service) reportMigrationConflictChanged(preview ConvergentMigrationPreview, register string) (ConvergentMigrationPreview, error) {
	reasons := append([]ConvergentBlockedReason(nil), preview.BlockedReasons...)
	changed := false
	for _, reason := range reasons {
		if reason.Code == "conflict-changed" {
			changed = true
			break
		}
	}
	if !changed {
		reasons = append(reasons, ConvergentBlockedReason{Code: "conflict-changed"})
	}
	preview.BlockedReasons = reasons
	preview.CanInitialize = false
	s.mergeConvergentInfo(func(info *ConvergentInfo) {
		info.Phase = "blocked"
		info.Migration = &preview
		info.ConflictCount = preview.ConflictCount
	})
	s.finishSync(ProblemConvergentConflictChanged)
	return preview, fmt.Errorf("%w: conflict %q changed since it was shown", ErrConvergentConflictChanged, register)
}

func convergentPreviewConflict(preview ConvergentMigrationPreview, register string) (ConvergentMigrationConflict, bool) {
	for _, conflict := range preview.Conflicts {
		if conflict.Register == register {
			return conflict, true
		}
	}
	return ConvergentMigrationConflict{}, false
}

func (s *Service) recordMigrationResolution(register string, side ConvergentConflictSide, attempt string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.migrationResolutions == nil {
		s.migrationResolutions = map[string]convergentMigrationResolution{}
	}
	s.migrationResolutions[register] = convergentMigrationResolution{Side: side, Attempt: attempt}
}

func (s *Service) migrationResolutionChoices() map[string]convergentMigrationResolution {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.migrationResolutions) == 0 {
		return nil
	}
	choices := make(map[string]convergentMigrationResolution, len(s.migrationResolutions))
	for register, choice := range s.migrationResolutions {
		choices[register] = choice
	}
	return choices
}

func (s *Service) clearMigrationResolutions() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.migrationResolutions = nil
}

// strictLegacyBaseline reads the v1 merge anchor without silently falling back
// when a stored anchor exists but cannot be decrypted. Migration needs a real
// baseline; a corrupt one blocks rather than guessing whether absent records
// were deleted.
func (s *Service) strictLegacyBaseline(config Config) (*Payload, string) {
	if config.AnchorVersion != AnchorVersion || config.SyncBase == "" {
		return nil, ""
	}
	file, err := domainsync.UnmarshalFile([]byte(config.SyncBase))
	if err != nil {
		return nil, "legacy anchor envelope is corrupt"
	}
	plaintext, err := domainsync.DecryptPayload(file, s.passwordValue())
	if err != nil {
		return nil, "legacy anchor cannot be decrypted"
	}
	payload, err := decodePayloadBytes(plaintext)
	if err != nil {
		return nil, "legacy anchor payload is corrupt"
	}
	signature, err := payload.Signature()
	if err != nil {
		return nil, "legacy anchor signature failed"
	}
	if config.BaseSignature != "" && signature != config.BaseSignature {
		return nil, "legacy anchor signature mismatch"
	}
	return &payload, ""
}

// RestoreLastVerified applies the last provider-verified materialized payload
// to the local Vault behind a protective backup. It never writes the provider
// and never mutates the replica, so it is always a safe divergence action.
func (s *Service) RestoreLastVerified(ctx context.Context) (Result, error) {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	config := s.currentConfig()
	if config.Convergent.SchemaVersion != domainsync.ConvergentSchemaVersion &&
		config.Convergent.SchemaVersion != 2 {
		return Result{Trigger: TriggerManual}, ErrConvergentCorrupt
	}
	if s.passwordValue() == "" {
		return Result{Trigger: TriggerManual}, ErrPasswordRequired
	}
	verified, err := s.loadVerifiedPayloadStrict(config)
	if err != nil {
		s.finishSync(ProblemConvergentCorrupt)
		return Result{Trigger: TriggerManual}, err
	}
	if verified == nil {
		return Result{Trigger: TriggerManual}, fmt.Errorf("%w: no verified payload is available", ErrConvergentCorrupt)
	}
	if err := s.ensureProtectiveBackup(ctx); err != nil {
		s.finishSync(ProblemBackup)
		return Result{Trigger: TriggerManual}, err
	}
	if err := s.applyPayload(ctx, *verified); err != nil {
		s.finishSync(ProblemLocal)
		return Result{Trigger: TriggerManual}, err
	}
	s.notifySnapshotApplied()
	applied, err := s.vault.Snapshot(ctx)
	if err != nil {
		s.finishSync(ProblemLocal)
		return Result{Trigger: TriggerManual}, err
	}
	signature, err := applied.Signature()
	if err != nil {
		s.finishSync(ProblemLocal)
		return Result{Trigger: TriggerManual}, err
	}
	config = s.currentConfig()
	config.LocalSignature = signature
	config.Convergent.PendingApply = false
	if err := s.saveConvergentConfig(config); err != nil {
		s.finishSync(ProblemLocal)
		return Result{Trigger: TriggerManual}, err
	}
	s.mergeConvergentInfo(func(info *ConvergentInfo) {
		info.Phase = "idle"
		info.Outcome = "restored"
	})
	s.completeSync(domainsync.ActionDownload)
	return Result{Trigger: TriggerManual, Action: domainsync.ActionDownload, Downloaded: true}, nil
}

// ---------------------------------------------------------------------------
// Convergent sync
// ---------------------------------------------------------------------------

func (s *Service) syncConvergent(
	ctx context.Context,
	trigger Trigger,
	force bool,
	token domainsync.Token,
	local Payload,
	config Config,
) (Result, error) {
	result := Result{Trigger: trigger}
	fail := func(problem Problem, phase string, err error) (Result, error) {
		s.mergeConvergentInfo(func(info *ConvergentInfo) {
			info.Phase = phase
			info.Outcome = "failed"
			info.Writes = result.Writes
			if errors.Is(err, ErrConvergentDivergence) {
				info.Phase = "diverged"
				info.Outcome = "diverged"
				info.Divergence = divergenceInfoFor(err)
			}
		})
		s.finishSync(problem)
		return result, err
	}

	state, err := s.loadConvergentStateStrict(config)
	if err != nil {
		return fail(convergentProblem(err), "blocked", err)
	}
	// A replica persisted by another writer may carry one malformed pluginData
	// namespace. Repair the CRDT state up front so every later materialization
	// in this run sees the quarantined view, and keep the rejected namespaces
	// for the local quarantine table and the sync report.
	state, _, quarantines, err := s.repairConvergentStatePluginData(state, config.DeviceID)
	if err != nil {
		return fail(convergentProblem(err), "blocked", err)
	}
	verified, err := s.loadVerifiedPayloadStrict(config)
	if err != nil {
		return fail(convergentProblem(err), "blocked", err)
	}

	info := convergentInfoFor(config)
	info.Phase = "verifying"
	info.SchemaVersion = domainsync.ConvergentSchemaVersion
	info.Enabled = true
	info.TotalRounds = ConvergentVerifyRounds
	info.LastVerifiedAt = config.Convergent.LastVerifiedAt
	for round := 1; round <= ConvergentVerifyRounds; round++ {
		info.Rounds = append(info.Rounds, ConvergentRoundInfo{Round: round, Kind: roundKind(round), Outcome: "pending"})
	}
	s.setConvergentInfo(info)

	// A previous run verified the provider but could not finish the local
	// apply. Reapply before interpreting the stale Vault as local edits.
	if config.Convergent.PendingApply {
		pendingSettings := chooseSettings(nil, verified, local)
		pendingPayload, err := payloadFromState(state, pendingSettings, s.now().UnixMilli(), config.DeviceID)
		if err != nil {
			return fail(ProblemLocal, "failed", err)
		}
		if err := s.ensureProtectiveBackup(ctx); err != nil {
			return fail(ProblemBackup, "failed", err)
		}
		if err := s.applyPayload(ctx, pendingPayload); err != nil {
			return fail(ProblemLocal, "failed", err)
		}
		s.notifySnapshotApplied()
		local, err = s.vault.Snapshot(ctx)
		if err != nil {
			return fail(ProblemLocal, "failed", err)
		}
		config.Convergent.PendingApply = false
		if err := s.saveConvergentConfig(config); err != nil {
			return fail(ProblemLocal, "failed", err)
		}
	}

	localSnapshot, err := payloadSnapshot(local)
	if err != nil {
		return fail(ProblemLocal, "failed", err)
	}
	strategy := domainsync.NormalizeStrategy(config.Strategy)
	materializedBefore := mustMaterializeSnapshot(state)
	stateChanged := false

	// smartMerge and smartMergePreserve turn local edits into causal writes.
	// preferLocal waits until the remote join so its writes dominate every
	// observed candidate; preferCloud adopts the remote join.
	if strategy == domainsync.StrategySmartMerge || strategy == domainsync.StrategySmartMergePreserve {
		applySnapshot := localSnapshot
		if strategy == domainsync.StrategySmartMergePreserve {
			applySnapshot = preserveUnion(materializedBefore, localSnapshot, verified)
		}
		state, stateChanged, err = domainsync.ApplyConvergentSnapshotWithUnmanagedSettings(state, applySnapshot, config.DeviceID, s.now().UnixMilli(), false, s.unmanagedSettings)
		if err != nil {
			return fail(ProblemLocal, "failed", err)
		}
	}

	remote, token, err := s.readConvergentRemote(ctx, token)
	if err != nil {
		return fail(problemFor(err), "failed", err)
	}
	if err := remote.structuralError(); err != nil {
		return fail(problemFor(err), "blocked", err)
	}
	quarantines = mergeRejectedPluginData(quarantines, remote.Payload.PluginDataQuarantines)
	settings := chooseSettings(localOrNil(remote), verified, local)
	state, remoteChanged, err := s.joinConvergentRemote(state, remote, verified, config, s.now().UnixMilli())
	if err != nil {
		info.Divergence = divergenceInfoFor(err)
		return fail(convergentProblem(err), "diverged", err)
	}
	// The join merges the provider's raw state, including any malformed
	// namespace it still carries. Repair the merged state before it is
	// materialized or published, so the provider is rewritten with the
	// quarantined view instead of the sync failing on an invalid payload.
	state, repaired, rejected, err := s.repairConvergentStatePluginData(state, config.DeviceID)
	if err != nil {
		return fail(convergentProblem(err), "blocked", err)
	}
	stateChanged = stateChanged || repaired
	quarantines = mergeRejectedPluginData(quarantines, rejected)

	if strategy == domainsync.StrategyPreferLocal {
		// Only write values that actually differ from the joined state. A
		// converged repeat must not allocate fresh dots: force-writing every
		// field would turn each repeat into a provider write.
		state, stateChanged, err = domainsync.ApplyConvergentSnapshotWithUnmanagedSettings(state, localSnapshot, config.DeviceID, s.now().UnixMilli(), false, s.unmanagedSettings)
		if err != nil {
			return fail(ProblemLocal, "failed", err)
		}
	}
	if strategy == domainsync.StrategySmartMergePreserve {
		union := preserveUnion(mustMaterializeSnapshot(state), localSnapshot, verified)
		next, changedUnion, applyErr := domainsync.ApplyConvergentSnapshotWithUnmanagedSettings(state, union, config.DeviceID, s.now().UnixMilli(), false, s.unmanagedSettings)
		if applyErr != nil {
			return fail(ProblemLocal, "failed", applyErr)
		}
		state = next
		stateChanged = stateChanged || changedUnion
	}

	outgoing, err := payloadFromState(state, settings, s.now().UnixMilli(), config.DeviceID)
	if err != nil {
		return fail(ProblemLocal, "failed", err)
	}
	outgoing.PluginDataQuarantines = mergeRejectedPluginData(
		outgoing.PluginDataQuarantines, quarantines)
	var baselinePtr, remotePtr *Payload
	if verified != nil {
		baselinePtr = verified
	}
	if remote.exists() {
		remotePtr = &remote.Payload
	}
	if blocked, blockedResult, guardErr := s.applyGuard(outgoing, baselinePtr, remotePtr, force, trigger); blocked {
		return blockedResult, guardErr
	}

	// Local dots are durable before any provider I/O.
	replicaBlob, replicaSignature, err := s.sealConvergentState(state)
	if err != nil {
		return fail(ProblemLocal, "failed", err)
	}
	config = s.currentConfig()
	config.Convergent.Replica = replicaBlob
	config.Convergent.ReplicaSignature = replicaSignature
	if err := s.saveConvergentConfig(config); err != nil {
		return fail(ProblemLocal, "failed", err)
	}

	expected := state
	writes := 0
	remoteAffecting := remoteChanged
	backupRetained := false
	verifiedRemote := convergentRemote{}
	var lastErr error
	success := false
	retriedFinal := false
	nextRound := func(round int) int {
		// A failed final round can be ordinary concurrency: another device
		// wrote between our write and read-back. Genuine divergence returns
		// from the body immediately, so a remaining failure is retried once,
		// still reported as round 3, before it is called unstable.
		if round == ConvergentVerifyRounds && !success && !retriedFinal {
			retriedFinal = true
			return ConvergentVerifyRounds
		}
		return round + 1
	}
	for round := 1; round <= ConvergentVerifyRounds; round = nextRound(round) {
		kind := roundKind(round)
		s.mergeConvergentInfo(func(info *ConvergentInfo) {
			info.Phase = "verifying"
			info.Round = round
			info.RoundKind = kind
			info.Outcome = "running"
			info.Writes = writes
		})

		fresh, nextToken, readErr := s.readConvergentRemote(ctx, token)
		token = nextToken
		if readErr != nil {
			return fail(problemFor(readErr), "failed", readErr)
		}
		if err := fresh.structuralError(); err != nil {
			return fail(problemFor(err), "blocked", err)
		}
		quarantines = mergeRejectedPluginData(quarantines, fresh.Payload.PluginDataQuarantines)
		if fresh.exists() {
			settings = chooseSettings(&fresh.Payload, verified, local)
			joined, _, joinErr := s.joinConvergentRemote(expected, fresh, verified, config, s.now().UnixMilli())
			if joinErr != nil {
				s.markRoundOutcome(round, "retry")
				return result, s.finishConvergentDivergence(joinErr, result)
			}
			if !statesEqual(expected, joined) {
				expected = joined
				remoteAffecting = true
			}
			repairedExpected, repaired, rejected, repairErr :=
				s.repairConvergentStatePluginData(expected, config.DeviceID)
			if repairErr != nil {
				return fail(convergentProblem(repairErr), "blocked", repairErr)
			}
			if repaired {
				expected = repairedExpected
				remoteAffecting = true
			}
			quarantines = mergeRejectedPluginData(quarantines, rejected)
		}

		needsUpload := true
		if fresh.Kind == convergentRemoteV2 && fresh.State != nil {
			// A v2 replica whose inline payload carries a quarantined namespace
			// is not satisfied even when its state matches: the provider must be
			// rewritten with the quarantined materialization once, so the
			// diagnostic is realized and a repeated sync is clean.
			if roundSatisfied(round, expected, *fresh.State) &&
				manifestsDominate(*fresh.State, expected) &&
				len(fresh.Payload.PluginDataQuarantines) == 0 &&
				!fresh.PayloadMismatch && !fresh.NeedsUpgrade {
				needsUpload = false
				verifiedRemote = fresh
			}
		}
		if needsUpload {
			if fresh.exists() && !backupRetained {
				if err := s.retainRemoteBackup(ctx, fresh.File, "convergent"); err != nil {
					return fail(ProblemBackup, "failed", err)
				}
				backupRetained = true
			}
			content, encodeErr := s.encodeConvergentCloudPayload(expected, settings, config)
			if encodeErr != nil {
				return fail(ProblemLocal, "failed", encodeErr)
			}
			written, nextToken, writeErr := s.writeRemote(ctx, s.activeRemote(), token, fresh.File, content)
			token = nextToken
			writes++
			result.Writes = writes
			if errors.Is(writeErr, ErrConflict) {
				// Another writer won the conditional write. Join it and retry
				// once in this round; a second conflict leaves the round
				// unverified for the next (stronger) round.
				retryRemote, retryToken, retryReadErr := s.readConvergentRemote(ctx, token)
				token = retryToken
				if retryReadErr != nil {
					return fail(problemFor(retryReadErr), "failed", retryReadErr)
				}
				if retryErr := retryRemote.structuralError(); retryErr != nil {
					return fail(problemFor(retryErr), "blocked", retryErr)
				}
				quarantines = mergeRejectedPluginData(quarantines, retryRemote.Payload.PluginDataQuarantines)
				if retryRemote.exists() {
					joined, _, joinErr := s.joinConvergentRemote(expected, retryRemote, verified, config, s.now().UnixMilli())
					if joinErr != nil {
						return result, s.finishConvergentDivergence(joinErr, result)
					}
					if !statesEqual(expected, joined) {
						expected = joined
						remoteAffecting = true
					}
					repairedRetry, repaired, rejected, repairErr :=
						s.repairConvergentStatePluginData(expected, config.DeviceID)
					if repairErr != nil {
						return fail(convergentProblem(repairErr), "blocked", repairErr)
					}
					if repaired {
						expected = repairedRetry
						remoteAffecting = true
					}
					quarantines = mergeRejectedPluginData(quarantines, rejected)
				}
				content, encodeErr = s.encodeConvergentCloudPayload(expected, settings, config)
				if encodeErr != nil {
					return fail(ProblemLocal, "failed", encodeErr)
				}
				written, token, writeErr = s.writeRemote(ctx, s.activeRemote(), token, retryRemote.File, content)
				writes++
				result.Writes = writes
			}
			if writeErr != nil {
				lastErr = writeErr
				s.markRoundOutcome(round, "retry")
				continue
			}
			if written.UpdatedAt == 0 {
				written.UpdatedAt = s.now().UnixMilli()
			}
			written.Content = content
			readBack, readBackToken, readBackErr := s.readConvergentRemote(ctx, token)
			token = readBackToken
			if readBackErr != nil {
				return fail(problemFor(readBackErr), "failed", readBackErr)
			}
			if readBackErr := readBack.structuralError(); readBackErr != nil {
				return fail(problemFor(readBackErr), "blocked", readBackErr)
			}
			quarantines = mergeRejectedPluginData(quarantines, readBack.Payload.PluginDataQuarantines)
			if readBack.Kind != convergentRemoteV2 || readBack.State == nil {
				lastErr = fmt.Errorf("%w: provider did not return a v2 payload after the write", ErrConvergentDivergence)
				s.markRoundOutcome(round, "retry")
				continue
			}
			if divergence := domainsync.DetectDivergence(expected, *readBack.State); divergence != nil {
				s.markRoundOutcome(round, "retry")
				return result, s.finishConvergentDivergence(newConvergentDivergence(divergence), result)
			}
			if !roundSatisfied(round, expected, *readBack.State) {
				lastErr = fmt.Errorf("%w: round %d verification failed", ErrConvergentDivergence, round)
				s.markRoundOutcome(round, "retry")
				continue
			}
			verifiedRemote = readBack
		}

		// Join any concurrent superset discovered by the verification read.
		if verifiedRemote.Kind == convergentRemoteV2 && verifiedRemote.State != nil {
			if divergence := domainsync.DetectDivergence(expected, *verifiedRemote.State); divergence != nil {
				s.markRoundOutcome(round, "retry")
				return result, s.finishConvergentDivergence(newConvergentDivergence(divergence), result)
			}
			joined, mergeErr := domainsync.MergeConvergentStates(expected, *verifiedRemote.State)
			if mergeErr != nil {
				return result, s.finishConvergentDivergence(mergeErr, result)
			}
			if !statesEqual(expected, joined) {
				expected = joined
				remoteAffecting = true
				repairedExpected, _, rejected, repairErr :=
					s.repairConvergentStatePluginData(expected, config.DeviceID)
				if repairErr != nil {
					return fail(convergentProblem(repairErr), "blocked", repairErr)
				}
				expected = repairedExpected
				quarantines = mergeRejectedPluginData(quarantines, rejected)
				lastErr = fmt.Errorf("%w: round %d discovered concurrent state", ErrConvergentDivergence, round)
				s.markRoundOutcome(round, "retry")
				continue
			}
		}
		s.markRoundOutcome(round, "verified")
		if round == ConvergentVerifyRounds {
			success = true
		}
	}
	if !success {
		if lastErr == nil {
			lastErr = fmt.Errorf("%w: replicas did not converge", ErrConvergentDivergence)
		}
		if !errors.Is(lastErr, ErrConvergentDivergence) {
			// A provider write failure or a malformed read-back is an I/O
			// outcome, not a disagreement between replica states.
			return fail(problemFor(lastErr), "failed", lastErr)
		}
		divergence := &domainsync.ConvergentDivergence{
			Kind:   "unstable-replicas",
			Detail: "the provider did not satisfy all three verification rounds: " + lastErr.Error(),
		}
		info = s.Snapshot().Convergent
		info.Divergence = divergenceInfoFromDomain(divergence)
		info.Phase = "diverged"
		info.Outcome = "diverged"
		info.Writes = writes
		s.setConvergentInfo(info)
		return result, s.finishConvergentDivergence(newConvergentDivergence(divergence), result)
	}

	// Final materialization is applied locally before the next sync may
	// interpret this Vault as edits.
	finalPayload, err := payloadFromState(expected, settings, s.now().UnixMilli(), config.DeviceID)
	if err != nil {
		return fail(ProblemLocal, "failed", err)
	}
	finalPayload.PluginDataQuarantines = mergeRejectedPluginData(
		finalPayload.PluginDataQuarantines, quarantines)
	finalSnapshot, err := payloadSnapshot(finalPayload)
	if err != nil {
		return fail(ProblemLocal, "failed", err)
	}
	downloadApplied := false
	// A quarantine must reach the host-local table even when the visible
	// Vault already matches the quarantined materialization. Applying the
	// identical payload persists the diagnostics and is idempotent.
	if !snapshotsEqual(s.snapshotForLocalComparison(localSnapshot), s.snapshotForLocalComparison(finalSnapshot)) ||
		len(finalPayload.PluginDataQuarantines) > 0 {
		if err := s.ensureProtectiveBackup(ctx); err != nil {
			return fail(ProblemBackup, "failed", err)
		}
		if err := s.applyPayload(ctx, finalPayload); err != nil {
			// Persist the verified state with PendingApply so a stale Vault is
			// never mistaken for local deletions on the next run.
			s.persistVerifiedConvergent(config, expected, finalPayload, verifiedRemote, writes, true)
			return fail(ProblemLocal, "failed", err)
		}
		s.notifySnapshotApplied()
		downloadApplied = true
	}

	if err := s.persistVerifiedConvergent(config, expected, finalPayload, verifiedRemote, writes, false); err != nil {
		return fail(ProblemLocal, "failed", err)
	}
	action := domainsync.ActionNone
	if writes > 0 {
		if remoteAffecting || downloadApplied {
			action = domainsync.ActionMerge
		} else {
			action = domainsync.ActionUpload
		}
	} else if remoteAffecting || downloadApplied {
		action = domainsync.ActionDownload
	}
	info = s.Snapshot().Convergent
	info.Phase = "converged"
	info.Outcome = "converged"
	info.Writes = writes
	info.Round = ConvergentVerifyRounds
	info.RoundKind = ConvergentRoundState
	info.ConflictCount = domainsync.ConvergentConflictCount(expected)
	snapshot, _ := domainsync.MaterializeConvergentSnapshot(expected)
	info.EntityCount = snapshotEntityCount(snapshot)
	info.LastVerifiedAt = s.now().UnixMilli()
	info.Divergence = nil
	s.setConvergentInfo(info)
	s.completeSync(action)
	return Result{
		Trigger:    trigger,
		Action:     action,
		Uploaded:   writes > 0,
		Downloaded: remoteChanged || downloadApplied,
		Writes:     writes,
	}, nil
}

func (s *Service) persistVerifiedConvergent(config Config, state domainsync.ConvergentState, payload Payload, remote convergentRemote, writes int, pendingApply bool) error {
	replicaBlob, replicaSignature, err := s.sealConvergentState(state)
	if err != nil {
		return err
	}
	verifiedBlob, verifiedSignature, err := s.sealVerifiedPayload(payload)
	if err != nil {
		return err
	}
	anchorBlob, anchorSignature, err := s.encodeAnchor(context.Background(), payload)
	if err != nil {
		return err
	}
	materialized, err := domainsync.MaterializeConvergentSnapshot(state)
	if err != nil {
		return err
	}
	config = s.currentConfig()
	config.Convergent.SchemaVersion = domainsync.ConvergentSchemaVersion
	config.Convergent.Enabled = true
	config.Convergent.Replica = replicaBlob
	config.Convergent.ReplicaSignature = replicaSignature
	config.Convergent.VerifiedPayload = verifiedBlob
	config.Convergent.VerifiedSignature = verifiedSignature
	config.Convergent.LastVerifiedAt = s.now().UnixMilli()
	config.Convergent.EntityCount = snapshotEntityCount(materialized)
	config.Convergent.ConflictCount = domainsync.ConvergentConflictCount(state)
	config.Convergent.PendingApply = pendingApply
	config.AnchorVersion = AnchorVersion
	config.SyncBase = anchorBlob
	config.BaseSignature = anchorSignature
	config.LastSyncedAt = s.now().UnixMilli()
	config.PendingConflict = nil
	if remote.exists() {
		config.RemoteID = remote.File.ID
		config.RemoteETag = remote.File.ETag
		config.RemoteUpdatedAt = remote.UpdatedAt
	}
	applied, err := s.vault.Snapshot(context.Background())
	if err == nil {
		if signature, sigErr := applied.Signature(); sigErr == nil && !pendingApply {
			config.LocalSignature = signature
		}
	}
	return s.saveConvergentConfig(config)
}

// joinConvergentRemote joins one provider view into state. v2 states are
// joined after divergence detection. A v1 payload written by an older client
// is converted through a three-way merge against the last verified payload and
// applied with a stable synthetic device, so two legacy writers stay
// concurrent instead of being ordered by provider iteration.
func (s *Service) joinConvergentRemote(state domainsync.ConvergentState, remote convergentRemote, verified *Payload, config Config, now int64) (domainsync.ConvergentState, bool, error) {
	switch remote.Kind {
	case convergentRemoteMissing:
		return state, false, nil
	case convergentRemoteV2:
		if remote.State == nil {
			return state, false, fmt.Errorf("%w: provider state is missing", ErrConvergentCorrupt)
		}
		if divergence := domainsync.DetectDivergence(state, *remote.State); divergence != nil {
			return state, false, newConvergentDivergence(divergence)
		}
		merged, err := domainsync.MergeConvergentStates(state, *remote.State)
		if err != nil {
			return state, false, fmt.Errorf("%w: %v", ErrConvergentDivergence, err)
		}
		return merged, !statesEqual(state, merged), nil
	case convergentRemoteV1:
		currentSnapshot := mustMaterializeSnapshot(state)
		if verified == nil {
			remoteSnapshot, err := payloadSnapshot(remote.Payload)
			if err != nil {
				return state, false, fmt.Errorf("%w: %v", ErrConvergentCorrupt, err)
			}
			if snapshotsEqual(currentSnapshot, remoteSnapshot) {
				return state, false, nil
			}
			return state, false, fmt.Errorf("%w: a legacy provider write has no trusted baseline", ErrConvergentDivergence)
		}
		verifiedSnapshot, err := payloadSnapshot(*verified)
		if err != nil {
			return state, false, fmt.Errorf("%w: %v", ErrConvergentCorrupt, err)
		}
		remoteSnapshot, err := payloadSnapshot(remote.Payload)
		if err != nil {
			return state, false, fmt.Errorf("%w: %v", ErrConvergentCorrupt, err)
		}
		if snapshotsEqual(verifiedSnapshot, remoteSnapshot) {
			return state, false, nil
		}
		currentPayload, err := payloadFromState(state, chooseSettings(&remote.Payload, verified, remote.Payload), now, config.DeviceID)
		if err != nil {
			return state, false, err
		}
		merged, err := MergePayloads(verified, currentPayload, remote.Payload, MergeOptions{
			PreserveDeletions: domainsync.IsPreserveDeletionsStrategy(config.Strategy),
		})
		if err != nil {
			return state, false, err
		}
		if len(merged.Conflicts) > 0 {
			return state, false, fmt.Errorf("%w: legacy provider write conflicts with local data (%d changes)", ErrConvergentDivergence, len(merged.Conflicts))
		}
		mergedSnapshot, err := payloadSnapshot(merged.Payload)
		if err != nil {
			return state, false, err
		}
		next, changed, err := domainsync.ApplyConvergentSnapshot(state, mergedSnapshot, legacyNodeID(config, verified), remote.UpdatedAt, false)
		if err != nil {
			return state, false, err
		}
		return next, changed, nil
	case convergentRemoteFuture:
		return state, false, fmt.Errorf("%w: provider schema %d", ErrUnsupportedVersion, remote.SchemaVersion)
	case convergentRemoteIncompatible:
		return state, false, fmt.Errorf("%w: %s", ErrUnsupportedVersion, remote.Detail)
	case convergentRemoteInvalid:
		if remote.Code == "envelope-metadata-mismatch" || remote.Code == "missing-envelope" || remote.Code == "damaged-envelope" {
			return state, false, fmt.Errorf("%w: %s", ErrConvergentCorrupt, remote.Detail)
		}
		return state, false, fmt.Errorf("%w: %s", ErrUnsupportedVersion, remote.Detail)
	default:
		return state, false, fmt.Errorf("%w: unknown provider schema", ErrConvergentCorrupt)
	}
}

func (s *Service) encodeConvergentCloudPayload(state domainsync.ConvergentState, settings map[string]json.RawMessage, config Config) ([]byte, error) {
	payload, err := payloadFromState(state, settings, s.now().UnixMilli(), config.DeviceID)
	if err != nil {
		return nil, err
	}
	password := s.passwordValue()
	if password == "" {
		return nil, ErrPasswordRequired
	}
	options := s.encryptOptions(config, 1)
	options.SyncSchemaVersion = domainsync.ConvergentSchemaVersion
	file, err := domainsync.EncryptPayload(payload, password, options)
	if err != nil {
		return nil, err
	}
	content, err := domainsync.MarshalFile(file)
	if err != nil {
		return nil, err
	}
	return content, nil
}

func (s *Service) finishConvergentDivergence(err error, result Result) error {
	info := s.Snapshot().Convergent
	info.Phase = "diverged"
	info.Outcome = "diverged"
	info.Divergence = divergenceInfoFor(err)
	info.Writes = result.Writes
	s.setConvergentInfo(info)
	s.finishSync(ProblemConvergentDivergence)
	return err
}

func (s *Service) markRoundOutcome(round int, outcome string) {
	s.mergeConvergentInfo(func(info *ConvergentInfo) {
		for index := range info.Rounds {
			if info.Rounds[index].Round == round {
				info.Rounds[index].Outcome = outcome
			}
		}
		info.Round = round
		info.RoundKind = roundKind(round)
		info.Outcome = outcome
	})
}

func roundKind(round int) string {
	switch round {
	case 1:
		return ConvergentRoundManifest
	case 2:
		return ConvergentRoundEntities
	default:
		return ConvergentRoundState
	}
}

// roundSatisfied is the specified comparison for each round.
func roundSatisfied(round int, expected, remote domainsync.ConvergentState) bool {
	expectedManifest := domainsync.BuildConvergentManifest(expected)
	remoteManifest := domainsync.BuildConvergentManifest(remote)
	switch round {
	case 1:
		return domainsync.ManifestDominates(remoteManifest, expectedManifest)
	case 2:
		if !domainsync.ManifestDominates(remoteManifest, expectedManifest) {
			return false
		}
		expectedHashes, err := domainsync.ConvergentEntityHashes(expected)
		if err != nil {
			return false
		}
		remoteHashes, err := domainsync.ConvergentEntityHashes(remote)
		if err != nil {
			return false
		}
		for key, hash := range expectedHashes {
			if remoteHashes[key] != hash {
				return false
			}
		}
		return true
	default:
		expectedHash, err := domainsync.ConvergentStateHash(expected)
		if err != nil {
			return false
		}
		remoteHash, err := domainsync.ConvergentStateHash(remote)
		if err != nil {
			return false
		}
		return expectedHash == remoteHash
	}
}

func manifestsDominate(remote, expected domainsync.ConvergentState) bool {
	return domainsync.ManifestDominates(
		domainsync.BuildConvergentManifest(remote),
		domainsync.BuildConvergentManifest(expected),
	)
}

func statesEqual(left, right domainsync.ConvergentState) bool {
	leftHash, err := domainsync.ConvergentStateHash(left)
	if err != nil {
		return false
	}
	rightHash, err := domainsync.ConvergentStateHash(right)
	return err == nil && leftHash == rightHash
}

func mustMaterializeSnapshot(state domainsync.ConvergentState) domainsync.ConvergentSnapshot {
	snapshot, err := domainsync.MaterializeConvergentSnapshot(state)
	if err != nil {
		return domainsync.ConvergentSnapshot{Families: map[string][]domainsync.ConvergentRecord{}}
	}
	return snapshot
}

// preserveUnion keeps every record either side still holds, so a one-sided
// deletion does not propagate under smartMergePreserve.
func preserveUnion(current, local domainsync.ConvergentSnapshot, verified *Payload) domainsync.ConvergentSnapshot {
	union := domainsync.ConvergentSnapshot{Families: map[string][]domainsync.ConvergentRecord{}}
	add := func(snapshot domainsync.ConvergentSnapshot) {
		for family, records := range snapshot.Families {
			existing := map[string]bool{}
			for _, record := range union.Families[family] {
				existing[record.ID] = true
			}
			for _, record := range records {
				if !existing[record.ID] {
					union.Families[family] = append(union.Families[family], record)
					existing[record.ID] = true
				}
			}
		}
	}
	add(current)
	add(local)
	if verified != nil {
		if snapshot, err := payloadSnapshot(*verified); err == nil {
			add(snapshot)
		}
	}
	return union
}

func legacyNodeID(config Config, baseline *Payload) string {
	signature := ""
	if baseline != nil {
		signature, _ = baseline.Signature()
	}
	sum := sha256.Sum256([]byte("legacy\x00" + config.Provider + "\x00" + signature))
	return "legacy-" + hex.EncodeToString(sum[:8])
}

func localOrNil(remote convergentRemote) *Payload {
	if remote.exists() {
		return &remote.Payload
	}
	return nil
}

// convergentDivergenceError keeps both the stable ErrConvergentDivergence
// sentinel (for errors.Is and the UI problem code) and the structured domain
// finding (for the actionable report).
type convergentDivergenceError struct {
	divergence *domainsync.ConvergentDivergence
}

func (e *convergentDivergenceError) Error() string {
	if e == nil || e.divergence == nil {
		return ErrConvergentDivergence.Error()
	}
	return fmt.Sprintf("%s: %s", ErrConvergentDivergence, e.divergence.Error())
}

func (e *convergentDivergenceError) Unwrap() []error {
	if e == nil || e.divergence == nil {
		return []error{ErrConvergentDivergence}
	}
	return []error{ErrConvergentDivergence, e.divergence}
}

func newConvergentDivergence(divergence *domainsync.ConvergentDivergence) error {
	return &convergentDivergenceError{divergence: divergence}
}

// insecureEndpointForToken mirrors syncLocked's plain-HTTP gate so enabling
// convergent sync cannot bypass the endpoint confirmation.
func insecureEndpointForToken(token domainsync.Token) string {
	switch {
	case token.WebDAV != nil && EndpointIsInsecure(token.WebDAV.Endpoint):
		return token.WebDAV.Endpoint
	case token.S3 != nil && EndpointIsInsecure(token.S3.Endpoint):
		return token.S3.Endpoint
	default:
		return ""
	}
}

func convergentProblem(err error) Problem {
	switch {
	case errors.Is(err, ErrWrongPassword):
		return ProblemWrongPassword
	case errors.Is(err, ErrPasswordRequired):
		return ProblemPasswordRequired
	case errors.Is(err, ErrConvergentDivergence):
		return ProblemConvergentDivergence
	case errors.Is(err, ErrUnsupportedVersion):
		return ProblemUnsupported
	case errors.Is(err, ErrConvergentCorrupt):
		return ProblemConvergentCorrupt
	default:
		return ProblemLocal
	}
}

func divergenceInfoFor(err error) *ConvergentDivergenceInfo {
	if err == nil {
		return nil
	}
	info := &ConvergentDivergenceInfo{
		Kind:    "unstable-replicas",
		Detail:  err.Error(),
		Actions: []string{"inspect", "restore", "resync"},
	}
	var divergence *domainsync.ConvergentDivergence
	if errors.As(err, &divergence) {
		return divergenceInfoFromDomain(divergence)
	}
	return info
}

func divergenceInfoFromDomain(divergence *domainsync.ConvergentDivergence) *ConvergentDivergenceInfo {
	if divergence == nil {
		return nil
	}
	info := &ConvergentDivergenceInfo{
		Kind:       divergence.Kind,
		Family:     divergence.Family,
		EntityID:   divergence.EntityID,
		Dot:        divergence.Dot,
		Detail:     divergence.Detail,
		LocalHash:  divergence.LocalHash,
		RemoteHash: divergence.RemoteHash,
		Actions:    []string{"inspect", "restore", "resync"},
	}
	if divergence.LocalVector != nil {
		info.LocalVector = map[string]uint64(divergence.LocalVector)
	}
	if divergence.RemoteVector != nil {
		info.RemoteVector = map[string]uint64(divergence.RemoteVector)
	}
	return info
}
