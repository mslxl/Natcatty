package store

import (
	"context"
	"fmt"

	appbackup "github.com/mslxl/natcatty/application/vaultbackup"
	domainbackup "github.com/mslxl/natcatty/domain/vaultbackup"
	"gorm.io/gorm"
)

var _ appbackup.Snapshotter = (*Store)(nil)

// vaultColumns is the fixed column whitelist for every Vault table a backup
// carries. A restore writes only these names, so a tampered snapshot cannot
// reach a column this build does not know about.
var vaultColumns = map[string][]string{
	domainbackup.TableHosts: {
		"id", "label", "hostname", "port", "username", "protocol",
		"group_id", "pinned", "order_key", "created_at", "updated_at", "data",
	},
	domainbackup.TableGroups: {
		"id", "parent_id", "name", "notes", "order_key", "created_at", "updated_at", "data",
	},
	domainbackup.TableKeys: {
		"id", "label", "type", "source", "order_key", "created_at", "updated_at", "data",
	},
	domainbackup.TableIdentities: {
		"id", "label", "username", "auth_method", "key_id", "order_key",
		"created_at", "updated_at", "data",
	},
	domainbackup.TableProxyProfiles: {
		"id", "label", "type", "host", "port", "order_key", "created_at", "updated_at", "data",
	},
	domainbackup.TableNetworkProfiles: {
		"id", "label", "kind", "order_key", "created_at", "updated_at", "data",
	},
	domainbackup.TableKnownHosts: {
		"id", "hostname", "port", "key_type", "fingerprint", "public_key",
		"discovered_at", "last_seen", "converted_to_host_id", "order_key", "data",
	},
	domainbackup.TableForwardingRules: {
		"id", "label", "type", "host_id", "bind_address", "local_port",
		"order_key", "created_at", "updated_at", "data",
	},
	domainbackup.TableSnippets: {
		"id", "label", "package_path", "order_key", "created_at", "updated_at", "data",
	},
	domainbackup.TableSnippetPackages: {
		"path", "order_key", "created_at", "updated_at", "data",
	},
	domainbackup.TableDataProfiles: {
		"id", "provider", "label", "mode", "updated_at", "data",
	},
	domainbackup.TableSecrets: {
		"entity_type", "entity_id", "field", "alg", "key_version",
		"nonce", "ciphertext", "updated_at",
	},
	domainbackup.TableCryptoKeys: {
		"version", "purpose", "created_at", "retired_at", "wrapped_key",
		"wrap_nonce", "wrap_kdf", "wrap_salt", "wrap_time", "wrap_memory",
		"wrap_parallelism",
	},
}

// Snapshot reads every Vault table as one point-in-time image. GORM's query
// builder loads the whitelisted physical columns while the platform gate keeps
// the sequence consistent across tables.
func (s *Store) Snapshot(ctx context.Context) (domainbackup.Snapshot, error) {
	var snapshot domainbackup.Snapshot
	err := s.db.ORMConsistent(ctx, func(tx *gorm.DB) error {
		snapshot = domainbackup.Snapshot{
			SchemaVersion: schemaVersion,
			Tables:        make([]domainbackup.Table, 0, len(domainbackup.Tables)),
		}
		for _, table := range domainbackup.Tables {
			columns := vaultColumns[table]
			var rows []map[string]any
			if err := tx.Table(table).Select(columns).Order("rowid").Find(&rows).Error; err != nil {
				return fmt.Errorf("store: snapshot %s: %w", table, err)
			}
			if len(rows) == 0 && domainbackup.OptionalTable(table) {
				// Keep a snapshot of an unaffected Vault readable by a build
				// that predates the optional family. Absence means empty.
				continue
			}
			tableRows := make([]domainbackup.Row, 0, len(rows))
			for _, values := range rows {
				row := make(domainbackup.Row, len(columns))
				for _, column := range columns {
					converted, err := snapshotValue(values[column])
					if err != nil {
						return fmt.Errorf("store: snapshot %s.%s: %w", table, column, err)
					}
					row[column] = converted
				}
				tableRows = append(tableRows, row)
			}
			snapshot.Tables = append(snapshot.Tables, domainbackup.Table{Name: table, Rows: tableRows})
		}
		return nil
	})
	if err != nil {
		return domainbackup.Snapshot{}, err
	}
	return snapshot, nil
}

func snapshotValue(value any) (domainbackup.Value, error) {
	switch typed := value.(type) {
	case nil:
		return domainbackup.Null(), nil
	case int64:
		return domainbackup.Int(typed), nil
	case float64:
		return domainbackup.Float(typed), nil
	case string:
		return domainbackup.Text(typed), nil
	case []byte:
		blob := make([]byte, len(typed))
		copy(blob, typed)
		return domainbackup.Blob(blob), nil
	default:
		return domainbackup.Value{}, fmt.Errorf("unsupported value type %T", value)
	}
}

// Validate rejects a snapshot this build cannot restore. It requires every
// Vault table whose absence would otherwise survive a restore; an optional
// family may be missing because snapshots written before it existed omit it.
func (s *Store) Validate(ctx context.Context, snapshot domainbackup.Snapshot) error {
	_, err := s.prepareSnapshot(ctx, snapshot)
	return err
}

// prepareSnapshot validates a backup and returns the schema-version-3 image
// this build will restore. Legacy Note rows are refused before any destination
// row is touched; empty Note tables are stripped when upgrading v1/v2.
func (s *Store) prepareSnapshot(ctx context.Context, snapshot domainbackup.Snapshot) (domainbackup.Snapshot, error) {
	version, err := s.SchemaVersion(ctx)
	if err != nil {
		return domainbackup.Snapshot{}, err
	}
	if err := domainbackup.Validate(snapshot); err != nil {
		return domainbackup.Snapshot{}, err
	}
	switch snapshot.SchemaVersion {
	case version:
		for _, table := range snapshot.Tables {
			if domainbackup.IsLegacyNoteTable(table.Name) {
				return domainbackup.Snapshot{}, fmt.Errorf("store: snapshot schema %d must not contain legacy Note table %s", snapshot.SchemaVersion, table.Name)
			}
		}
		if err := validateSnapshotTables(snapshot); err != nil {
			return domainbackup.Snapshot{}, err
		}
		return snapshot, nil
	case 1, 2:
		if snapshot.LegacyNoteRows() > 0 {
			return domainbackup.Snapshot{}, fmt.Errorf("store: snapshot contains legacy Notes; restore or export them with the pre-plugin build first")
		}
		upgraded := domainbackup.StripLegacyNoteTables(snapshot)
		if snapshot.SchemaVersion == 1 {
			upgraded, err = upgradeSnapshotV1(upgraded)
			if err != nil {
				return domainbackup.Snapshot{}, fmt.Errorf("store: upgrade snapshot schema 1: %w", err)
			}
		} else {
			upgraded.SchemaVersion = version
		}
		if err := validateSnapshotTables(upgraded); err != nil {
			return domainbackup.Snapshot{}, err
		}
		return upgraded, nil
	default:
		return domainbackup.Snapshot{}, fmt.Errorf("store: snapshot schema %d, database schema %d", snapshot.SchemaVersion, version)
	}
}

func validateSnapshotTables(snapshot domainbackup.Snapshot) error {
	seen := make(map[string]bool, len(snapshot.Tables))
	for _, table := range snapshot.Tables {
		if domainbackup.IsLegacyNoteTable(table.Name) {
			return fmt.Errorf("store: snapshot contains legacy Note table %s", table.Name)
		}
		seen[table.Name] = true
		columns := vaultColumns[table.Name]
		if len(columns) == 0 {
			return fmt.Errorf("store: snapshot has unknown table %s", table.Name)
		}
		allowed := make(map[string]bool, len(columns))
		for _, column := range columns {
			allowed[column] = true
		}
		for _, row := range table.Rows {
			if len(row) != len(columns) {
				return fmt.Errorf("store: snapshot %s row has %d columns, want %d", table.Name, len(row), len(columns))
			}
			for column := range row {
				if !allowed[column] {
					return fmt.Errorf("store: snapshot %s has unknown column %q", table.Name, column)
				}
			}
		}
	}
	for _, table := range domainbackup.Tables {
		if !seen[table] && !domainbackup.OptionalTable(table) {
			return fmt.Errorf("store: snapshot is missing table %s", table)
		}
	}
	return nil
}

// Restore replaces every Vault table in one ORM transaction. A constraint or
// encoding failure rolls the whole transaction back.
func (s *Store) Restore(ctx context.Context, snapshot domainbackup.Snapshot) error {
	prepared, err := s.prepareSnapshot(ctx, snapshot)
	if err != nil {
		return fmt.Errorf("%w: %v", appbackup.ErrIncompatibleSnapshot, err)
	}
	snapshot = prepared
	// Validate pluginData structurally before any Vault row is touched. An
	// invalid namespace is quarantined individually, and a valid remainder above
	// the record limit is quarantined deterministically largest-first rather
	// than failing the restore. No plugin code runs at any point.
	sanitized, quarantines, err := sanitizeSnapshotRecords(snapshot)
	if err != nil {
		return fmt.Errorf("%w: %v", appbackup.ErrIncompatibleSnapshot, err)
	}
	tables := make(map[string]domainbackup.Table, len(sanitized.Tables))
	for _, table := range sanitized.Tables {
		tables[table.Name] = table
	}
	if err := s.db.ORMTransaction(ctx, func(tx *gorm.DB) error {
		for _, table := range domainbackup.Tables {
			if err := deleteAll(tx, backupTableModel(table)); err != nil {
				return err
			}
		}
		for _, table := range domainbackup.Tables {
			columns := vaultColumns[table]
			for _, row := range tables[table].Rows {
				values := make(map[string]any, len(columns))
				for _, column := range columns {
					values[column] = row[column].Any()
				}
				if err := tx.Table(table).Create(values).Error; err != nil {
					return fmt.Errorf("restore %s: %w", table, err)
				}
			}
		}
		return recordQuarantines(tx, quarantines)
	}); err != nil {
		return fmt.Errorf("store: restore snapshot: %w", err)
	}
	return nil
}

func backupTableModel(table string) any {
	switch table {
	case domainbackup.TableHosts:
		return &hostSchema{}
	case domainbackup.TableGroups:
		return &hostGroupSchema{}
	case domainbackup.TableKeys:
		return &sshKeySchema{}
	case domainbackup.TableIdentities:
		return &identitySchema{}
	case domainbackup.TableProxyProfiles:
		return &proxyProfileSchema{}
	case domainbackup.TableNetworkProfiles:
		return &networkProfileSchema{}
	case domainbackup.TableKnownHosts:
		return &knownHostSchema{}
	case domainbackup.TableForwardingRules:
		return &forwardingRuleSchema{}
	case domainbackup.TableSnippets:
		return &snippetSchema{}
	case domainbackup.TableSnippetPackages:
		return &snippetPackageSchema{}
	case domainbackup.TableDataProfiles:
		return &dataProfileSchema{}
	case domainbackup.TableSecrets:
		return &secretValueSchema{}
	case domainbackup.TableCryptoKeys:
		return &cryptoKeySchema{}
	default:
		panic("store: unknown backup table " + table)
	}
}
