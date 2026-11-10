package store

// The store keeps aggregate JSON alongside indexed projections. These models
// describe the physical schema used by both AutoMigrate and repository ORM
// operations.

type metaSchema struct {
	Key   string `gorm:"column:key;type:text;primaryKey"`
	Value string `gorm:"column:value;type:text;not null"`
}

func (metaSchema) TableName() string { return "meta" }

type hostSchema struct {
	ID       string `gorm:"column:id;type:text;primaryKey"`
	Label    string `gorm:"column:label;type:text;not null"`
	Hostname string `gorm:"column:hostname;type:text;not null"`
	Port     int64  `gorm:"column:port;not null;default:0"`
	Username string `gorm:"column:username;type:text;not null;default:''"`
	Protocol string `gorm:"column:protocol;type:text;not null;default:'ssh'"`
	// GroupID is the Host's only stored membership: the Host Group's stable
	// identity. The display path is derived from the group tree on read.
	GroupID   string `gorm:"column:group_id;type:text;not null;default:'';index:hosts_group"`
	Pinned    int64  `gorm:"column:pinned;type:integer;not null;default:0;index:hosts_recent,priority:1,sort:desc"`
	OrderKey  int64  `gorm:"column:order_key;not null;default:0"`
	CreatedAt int64  `gorm:"column:created_at;not null"`
	UpdatedAt int64  `gorm:"column:updated_at;not null;index:hosts_recent,priority:2,sort:desc"`
	Data      string `gorm:"column:data;type:text;not null"`
}

func (hostSchema) TableName() string { return "hosts" }

type cryptoKeySchema struct {
	Version         int64  `gorm:"column:version;primaryKey"`
	Purpose         string `gorm:"column:purpose;type:text;not null"`
	CreatedAt       int64  `gorm:"column:created_at;not null"`
	RetiredAt       *int64 `gorm:"column:retired_at"`
	WrappedKey      []byte `gorm:"column:wrapped_key;type:blob"`
	WrapNonce       []byte `gorm:"column:wrap_nonce;type:blob"`
	WrapKDF         string `gorm:"column:wrap_kdf;type:text"`
	WrapSalt        []byte `gorm:"column:wrap_salt;type:blob"`
	WrapTime        *int64 `gorm:"column:wrap_time"`
	WrapMemory      *int64 `gorm:"column:wrap_memory"`
	WrapParallelism *int64 `gorm:"column:wrap_parallelism"`
}

func (cryptoKeySchema) TableName() string { return "crypto_keys" }

type secretValueSchema struct {
	EntityType string `gorm:"column:entity_type;type:text;not null;primaryKey"`
	EntityID   string `gorm:"column:entity_id;type:text;not null;primaryKey"`
	Field      string `gorm:"column:field;type:text;not null;primaryKey"`
	Alg        string `gorm:"column:alg;type:text;not null"`
	KeyVersion int64  `gorm:"column:key_version;not null;index:secret_values_key_version"`
	Nonce      []byte `gorm:"column:nonce;type:blob;not null"`
	Ciphertext []byte `gorm:"column:ciphertext;type:blob;not null"`
	UpdatedAt  int64  `gorm:"column:updated_at;not null"`
}

func (secretValueSchema) TableName() string { return "secret_values" }

type knownHostSchema struct {
	ID                string `gorm:"column:id;type:text;primaryKey"`
	Hostname          string `gorm:"column:hostname;type:text;not null;collate:nocase;uniqueIndex:known_hosts_selector,priority:1;index:known_hosts_endpoint,priority:1"`
	Port              int64  `gorm:"column:port;not null;default:22;uniqueIndex:known_hosts_selector,priority:2;index:known_hosts_endpoint,priority:2"`
	KeyType           string `gorm:"column:key_type;type:text;not null;uniqueIndex:known_hosts_selector,priority:3"`
	Fingerprint       string `gorm:"column:fingerprint;type:text;not null;default:''"`
	PublicKey         string `gorm:"column:public_key;type:text;not null;default:''"`
	DiscoveredAt      int64  `gorm:"column:discovered_at;not null"`
	LastSeen          int64  `gorm:"column:last_seen;not null"`
	ConvertedToHostID string `gorm:"column:converted_to_host_id;type:text;not null;default:''"`
	OrderKey          int64  `gorm:"column:order_key;not null;default:0"`
	Data              string `gorm:"column:data;type:text;not null"`
}

func (knownHostSchema) TableName() string { return "known_hosts" }

type sshKeySchema struct {
	ID        string `gorm:"column:id;type:text;primaryKey"`
	Label     string `gorm:"column:label;type:text;not null;index:ssh_keys_order,priority:2,collate:nocase"`
	Type      string `gorm:"column:type;type:text;not null;default:''"`
	Source    string `gorm:"column:source;type:text;not null;default:'imported'"`
	OrderKey  int64  `gorm:"column:order_key;not null;default:0;index:ssh_keys_order,priority:1"`
	CreatedAt int64  `gorm:"column:created_at;not null"`
	UpdatedAt int64  `gorm:"column:updated_at;not null"`
	Data      string `gorm:"column:data;type:text;not null"`
}

func (sshKeySchema) TableName() string { return "ssh_keys" }

type identitySchema struct {
	ID         string `gorm:"column:id;type:text;primaryKey"`
	Label      string `gorm:"column:label;type:text;not null;index:identities_order,priority:2,collate:nocase"`
	Username   string `gorm:"column:username;type:text;not null;default:''"`
	AuthMethod string `gorm:"column:auth_method;type:text;not null;default:'password'"`
	KeyID      string `gorm:"column:key_id;type:text;not null;default:''"`
	OrderKey   int64  `gorm:"column:order_key;not null;default:0;index:identities_order,priority:1"`
	CreatedAt  int64  `gorm:"column:created_at;not null"`
	UpdatedAt  int64  `gorm:"column:updated_at;not null"`
	Data       string `gorm:"column:data;type:text;not null"`
}

func (identitySchema) TableName() string { return "identities" }

type forwardingRuleSchema struct {
	ID          string `gorm:"column:id;type:text;primaryKey;index:forwarding_rules_order,priority:3"`
	Label       string `gorm:"column:label;type:text;not null;index:forwarding_rules_order,priority:2,collate:nocase"`
	Type        string `gorm:"column:type;type:text;not null"`
	HostID      string `gorm:"column:host_id;type:text;not null;default:''"`
	BindAddress string `gorm:"column:bind_address;type:text;not null;default:''"`
	LocalPort   int64  `gorm:"column:local_port;not null;default:0"`
	OrderKey    int64  `gorm:"column:order_key;not null;default:0;index:forwarding_rules_order,priority:1"`
	CreatedAt   int64  `gorm:"column:created_at;not null;default:0"`
	UpdatedAt   int64  `gorm:"column:updated_at;not null;default:0"`
	Data        string `gorm:"column:data;type:text;not null"`
}

func (forwardingRuleSchema) TableName() string { return "forwarding_rules" }

type workspaceLayoutSchema struct {
	ID        int64  `gorm:"column:id;primaryKey;check:id = 1"`
	Version   int64  `gorm:"column:version;not null"`
	Data      string `gorm:"column:data;type:text;not null"`
	UpdatedAt int64  `gorm:"column:updated_at;not null"`
}

func (workspaceLayoutSchema) TableName() string { return "workspace_layout" }

// hostGroupSchema is the Host Group tree. Identity is the stable ID and the
// structure is (parent_id, name); a group's path is derived from the tree on
// read, exactly as the sync payload materializes it. No column stores a path,
// so a rename or a move is one row update and never touches its members.
type hostGroupSchema struct {
	ID        string `gorm:"column:id;type:text;primaryKey"`
	ParentID  string `gorm:"column:parent_id;type:text;not null;default:'';index:host_groups_parent"`
	Name      string `gorm:"column:name;type:text;not null;default:'';index:host_groups_order,priority:2,collate:nocase"`
	Notes     string `gorm:"column:notes;type:text;not null;default:''"`
	OrderKey  int64  `gorm:"column:order_key;not null;default:0;index:host_groups_order,priority:1"`
	CreatedAt int64  `gorm:"column:created_at;not null"`
	UpdatedAt int64  `gorm:"column:updated_at;not null"`
	Data      string `gorm:"column:data;type:text;not null"`
}

func (hostGroupSchema) TableName() string { return "host_groups" }

type proxyProfileSchema struct {
	ID        string `gorm:"column:id;type:text;primaryKey;index:proxy_profiles_order,priority:3"`
	Label     string `gorm:"column:label;type:text;not null;index:proxy_profiles_order,priority:2,collate:nocase"`
	Type      string `gorm:"column:type;type:text;not null;default:''"`
	Host      string `gorm:"column:host;type:text;not null;default:''"`
	Port      int64  `gorm:"column:port;not null;default:0"`
	OrderKey  int64  `gorm:"column:order_key;not null;default:0;index:proxy_profiles_order,priority:1"`
	CreatedAt int64  `gorm:"column:created_at;not null"`
	UpdatedAt int64  `gorm:"column:updated_at;not null"`
	Data      string `gorm:"column:data;type:text;not null"`
}

func (proxyProfileSchema) TableName() string { return "proxy_profiles" }

type networkProfileSchema struct {
	ID        string `gorm:"column:id;type:text;primaryKey;index:network_profiles_order,priority:3"`
	Label     string `gorm:"column:label;type:text;not null;index:network_profiles_order,priority:2,collate:nocase"`
	Kind      string `gorm:"column:kind;type:text;not null;default:''"`
	OrderKey  int64  `gorm:"column:order_key;not null;default:0;index:network_profiles_order,priority:1"`
	CreatedAt int64  `gorm:"column:created_at;not null"`
	UpdatedAt int64  `gorm:"column:updated_at;not null"`
	Data      string `gorm:"column:data;type:text;not null"`
}

func (networkProfileSchema) TableName() string { return "network_profiles" }

// dataProfileSchema is one user-visible data profile. Secret fields are
// references inside Data; their plaintext lives in secret_values keyed by the
// data_profile entity type.
type dataProfileSchema struct {
	ID        string `gorm:"column:id;type:text;primaryKey;index:data_profiles_order,priority:3"`
	Provider  string `gorm:"column:provider;type:text;not null;default:''"`
	Label     string `gorm:"column:label;type:text;not null;index:data_profiles_order,priority:2,collate:nocase"`
	Mode      string `gorm:"column:mode;type:text;not null;default:'';index:data_profiles_order,priority:1"`
	UpdatedAt int64  `gorm:"column:updated_at;not null"`
	Data      string `gorm:"column:data;type:text;not null"`
}

func (dataProfileSchema) TableName() string { return "data_profiles" }

// pluginDataQuarantineSchema is the host-local, never-synced record of an
// imported namespace that failed the structural subset. The namespace is not
// written into the record; its bounded raw bytes stay here for diagnostics.
type pluginDataQuarantineSchema struct {
	RecordKind    string `gorm:"column:record_kind;type:text;not null;primaryKey"`
	RecordID      string `gorm:"column:record_id;type:text;not null;primaryKey"`
	PluginID      string `gorm:"column:plugin_id;type:text;not null;primaryKey"`
	SchemaVersion int64  `gorm:"column:schema_version;not null;default:0"`
	FieldCount    int64  `gorm:"column:field_count;not null;default:0"`
	SizeBytes     int64  `gorm:"column:size_bytes;not null;default:0"`
	Reason        string `gorm:"column:reason;type:text;not null;default:''"`
	Detail        string `gorm:"column:detail;type:text;not null;default:''"`
	Data          string `gorm:"column:data;type:text;not null;default:''"`
	CreatedAt     int64  `gorm:"column:created_at;not null"`
}

func (pluginDataQuarantineSchema) TableName() string { return "plugin_data_quarantine" }

type snippetSchema struct {
	ID          string `gorm:"column:id;type:text;primaryKey;index:snippets_order,priority:3"`
	Label       string `gorm:"column:label;type:text;not null;index:snippets_order,priority:2,collate:nocase"`
	PackagePath string `gorm:"column:package_path;type:text;not null;default:'';index:snippets_package,priority:1"`
	OrderKey    int64  `gorm:"column:order_key;not null;default:0;index:snippets_order,priority:1;index:snippets_package,priority:2"`
	CreatedAt   int64  `gorm:"column:created_at;not null"`
	UpdatedAt   int64  `gorm:"column:updated_at;not null"`
	Data        string `gorm:"column:data;type:text;not null"`
}

func (snippetSchema) TableName() string { return "snippets" }

type snippetPackageSchema struct {
	Path      string `gorm:"column:path;type:text;primaryKey;index:snippet_packages_order,priority:2,collate:nocase"`
	OrderKey  int64  `gorm:"column:order_key;not null;default:0;index:snippet_packages_order,priority:1"`
	CreatedAt int64  `gorm:"column:created_at;not null"`
	UpdatedAt int64  `gorm:"column:updated_at;not null"`
	Data      string `gorm:"column:data;type:text;not null"`
}

func (snippetPackageSchema) TableName() string { return "snippet_packages" }

type noteSchema struct {
	ID        string `gorm:"column:id;type:text;primaryKey;index:vault_notes_order,priority:3"`
	Title     string `gorm:"column:title;type:text;not null;index:vault_notes_order,priority:2,collate:nocase"`
	GroupPath string `gorm:"column:group_path;type:text;not null;default:'';index:vault_notes_group,priority:1"`
	OrderKey  int64  `gorm:"column:order_key;not null;default:0;index:vault_notes_order,priority:1;index:vault_notes_group,priority:2"`
	CreatedAt int64  `gorm:"column:created_at;not null"`
	UpdatedAt int64  `gorm:"column:updated_at;not null"`
	Data      string `gorm:"column:data;type:text;not null"`
}

func (noteSchema) TableName() string { return "vault_notes" }

type noteGroupSchema struct {
	Path      string `gorm:"column:path;type:text;primaryKey;index:note_groups_order,priority:2,collate:nocase"`
	OrderKey  int64  `gorm:"column:order_key;not null;default:0;index:note_groups_order,priority:1"`
	CreatedAt int64  `gorm:"column:created_at;not null"`
	UpdatedAt int64  `gorm:"column:updated_at;not null"`
	Data      string `gorm:"column:data;type:text;not null"`
}

func (noteGroupSchema) TableName() string { return "note_groups" }

type connectionLogSchema struct {
	ID        string `gorm:"column:id;type:text;primaryKey;index:connection_logs_started,priority:2,sort:desc"`
	SessionID string `gorm:"column:session_id;type:text;not null;default:''"`
	HostID    string `gorm:"column:host_id;type:text;not null;default:'';index:connection_logs_host,priority:1"`
	HostLabel string `gorm:"column:host_label;type:text;not null;default:''"`
	Hostname  string `gorm:"column:hostname;type:text;not null;default:''"`
	Username  string `gorm:"column:username;type:text;not null;default:''"`
	Kind      string `gorm:"column:kind;type:text;not null;default:''"`
	Status    string `gorm:"column:status;type:text;not null"`
	Error     string `gorm:"column:error;type:text;not null;default:''"`
	StartedAt int64  `gorm:"column:started_at;not null;index:connection_logs_started,priority:1,sort:desc;index:connection_logs_host,priority:2,sort:desc"`
	EndedAt   int64  `gorm:"column:ended_at;not null;default:0"`
	Data      string `gorm:"column:data;type:text;not null"`
}

func (connectionLogSchema) TableName() string { return "connection_logs" }

// historyEntrySchema is the History surface and sync query projection. The
// JSON data column stays canonical so a row recorded by an older build opens
// with zero values for every column added after it. Indexes cover the default
// recorded-time ordering, the Host and scope filters, and the Session,
// SessionUUID, origin, and deletion-state lookups sync needs.
type historyEntrySchema struct {
	ID          string `gorm:"column:id;type:text;primaryKey;index:history_entries_recorded,priority:2,sort:desc;index:history_entries_host,priority:3,sort:desc;index:history_entries_scope,priority:3,sort:desc"`
	SessionID   string `gorm:"column:session_id;type:text;not null;default:'';index:history_entries_session"`
	SessionUUID string `gorm:"column:session_uuid;type:text;not null;default:'';index:history_entries_session_uuid"`
	HostID      string `gorm:"column:host_id;type:text;not null;default:'';index:history_entries_host,priority:1"`
	HostLabel   string `gorm:"column:host_label;type:text;not null;default:''"`
	Scope       string `gorm:"column:scope;type:text;not null;default:'';index:history_entries_scope,priority:1"`
	Command     string `gorm:"column:command;type:text;not null"`
	CWD         string `gorm:"column:cwd;type:text;not null;default:''"`
	Shell       string `gorm:"column:shell;type:text;not null;default:''"`
	Source      string `gorm:"column:source;type:text;not null;default:''"`
	RecordedAt  int64  `gorm:"column:recorded_at;not null;index:history_entries_recorded,priority:1,sort:desc;index:history_entries_host,priority:2,sort:desc;index:history_entries_scope,priority:2,sort:desc"`
	FinishedAt  int64  `gorm:"column:finished_at;not null;default:0"`
	Duration    int64  `gorm:"column:duration;not null;default:0"`
	ExitCode    int64  `gorm:"column:exit_code;not null;default:0"`
	HasExitCode int64  `gorm:"column:has_exit_code;type:integer;not null;default:0"`
	Origin      string `gorm:"column:origin;type:text;not null;default:'';index:history_entries_origin"`
	Author      string `gorm:"column:author;type:text;not null;default:''"`
	AuthorKind  string `gorm:"column:author_kind;type:text;not null;default:''"`
	Intent      string `gorm:"column:intent;type:text;not null;default:''"`
	DeletedAt   int64  `gorm:"column:deleted_at;not null;default:0;index:history_entries_deleted"`
	CaptureTier int64  `gorm:"column:capture_tier;type:integer;not null;default:0"`
	Data        string `gorm:"column:data;type:text;not null"`
}

func (historyEntrySchema) TableName() string { return "history_entries" }

// historyRecordSchema is the append-only Atuin record log. A record's
// identity and payload are never rewritten; only UploadedAt tracks upload
// progress. The unique series key keeps each writer series continuous and
// makes a retried download idempotent. The table is deliberately outside the
// Vault backup table set, so the backup schema version does not change.
type historyRecordSchema struct {
	ID         string `gorm:"column:id;type:text;primaryKey"`
	SeriesHost string `gorm:"column:series_host;type:text;not null;uniqueIndex:history_records_series,priority:1"`
	Tag        string `gorm:"column:tag;type:text;not null;uniqueIndex:history_records_series,priority:2"`
	Index      int64  `gorm:"column:idx;not null;uniqueIndex:history_records_series,priority:3"`
	RecordedAt int64  `gorm:"column:recorded_at;not null"`
	Version    int64  `gorm:"column:version;not null;default:0"`
	Kind       string `gorm:"column:kind;type:text;not null"`
	HistoryID  string `gorm:"column:history_id;type:text;not null;index:history_records_history"`
	Payload    string `gorm:"column:payload;type:text;not null;default:''"`
	Direction  string `gorm:"column:direction;type:text;not null;default:'local';index:history_records_direction"`
	UploadedAt int64  `gorm:"column:uploaded_at;not null;default:0"`
}

func (historyRecordSchema) TableName() string { return "history_records" }

var schemaModels = []any{
	&metaSchema{},
	&hostSchema{},
	&cryptoKeySchema{},
	&secretValueSchema{},
	&knownHostSchema{},
	&sshKeySchema{},
	&identitySchema{},
	&forwardingRuleSchema{},
	&workspaceLayoutSchema{},
	&hostGroupSchema{},
	&proxyProfileSchema{},
	&networkProfileSchema{},
	&dataProfileSchema{},
	&pluginDataQuarantineSchema{},
	&snippetSchema{},
	&snippetPackageSchema{},
	&noteSchema{},
	&noteGroupSchema{},
	&connectionLogSchema{},
	&historyEntrySchema{},
	&historyRecordSchema{},
}
