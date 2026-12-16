package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"
)

// LegacyNoteRecord and LegacyGroupRecord are migration-only reads of the old
// host Note tables. No host Note repository, schema model, or write path
// remains; these records exist solely to copy the legacy rows into the Note
// plugin before the tables are dropped.
type LegacyNoteRecord struct {
	ID        string
	Title     string
	Content   string
	Group     string
	OrderKey  int64
	CreatedAt time.Time
	UpdatedAt time.Time
}

type LegacyGroupRecord struct {
	Path      string
	OrderKey  int64
	CreatedAt time.Time
	UpdatedAt time.Time
}

type LegacyNotesSnapshot struct {
	Notes  []LegacyNoteRecord
	Groups []LegacyGroupRecord
}

type legacyNoteRow struct {
	ID        string `gorm:"column:id"`
	Title     string `gorm:"column:title"`
	GroupPath string `gorm:"column:group_path"`
	OrderKey  int64  `gorm:"column:order_key"`
	CreatedAt int64  `gorm:"column:created_at"`
	UpdatedAt int64  `gorm:"column:updated_at"`
	Data      string `gorm:"column:data"`
}

func (legacyNoteRow) TableName() string { return "vault_notes" }

type legacyNoteGroupRow struct {
	Path      string `gorm:"column:path"`
	OrderKey  int64  `gorm:"column:order_key"`
	CreatedAt int64  `gorm:"column:created_at"`
	UpdatedAt int64  `gorm:"column:updated_at"`
	Data      string `gorm:"column:data"`
}

func (legacyNoteGroupRow) TableName() string { return "note_groups" }

type legacyNoteData struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Content   string    `json:"content"`
	Group     string    `json:"group,omitempty"`
	OrderKey  int64     `json:"orderKey"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type legacyNoteGroupData struct {
	Path      string    `json:"path"`
	OrderKey  int64     `json:"orderKey"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// LegacyNotesTablesPresent reports whether either legacy Note table still
// exists. A fresh install has neither table.
func (s *Store) LegacyNotesTablesPresent(ctx context.Context) (bool, error) {
	var present bool
	if err := s.db.ORM(ctx, func(tx *gorm.DB) error {
		migrator := tx.Migrator()
		present = migrator.HasTable(&legacyNoteRow{}) || migrator.HasTable(&legacyNoteGroupRow{})
		return nil
	}); err != nil {
		return false, fmt.Errorf("store: inspect legacy Note tables: %w", err)
	}
	return present, nil
}

// ReadLegacyNotesSnapshot reads both legacy Note tables in one consistent
// view. The data JSON is canonical and every indexed column is cross-checked
// against it; any disagreement or unreadable row aborts the migration.
func (s *Store) ReadLegacyNotesSnapshot(ctx context.Context) (LegacyNotesSnapshot, error) {
	var snapshot LegacyNotesSnapshot
	if err := s.db.ORMConsistent(ctx, func(tx *gorm.DB) error {
		migrator := tx.Migrator()
		if migrator.HasTable(&legacyNoteRow{}) {
			var rows []legacyNoteRow
			if err := tx.Raw(`SELECT id, title, group_path, order_key, created_at, updated_at, data
				FROM vault_notes
				ORDER BY order_key ASC, title COLLATE NOCASE ASC, id ASC`).Scan(&rows).Error; err != nil {
				return fmt.Errorf("read vault_notes: %w", err)
			}
			snapshot.Notes = make([]LegacyNoteRecord, 0, len(rows))
			for _, row := range rows {
				record, err := decodeLegacyNoteRow(row)
				if err != nil {
					return err
				}
				snapshot.Notes = append(snapshot.Notes, record)
			}
		}
		if migrator.HasTable(&legacyNoteGroupRow{}) {
			var rows []legacyNoteGroupRow
			if err := tx.Raw(`SELECT path, order_key, created_at, updated_at, data
				FROM note_groups
				ORDER BY order_key ASC, path COLLATE NOCASE ASC`).Scan(&rows).Error; err != nil {
				return fmt.Errorf("read note_groups: %w", err)
			}
			snapshot.Groups = make([]LegacyGroupRecord, 0, len(rows))
			for _, row := range rows {
				record, err := decodeLegacyNoteGroupRow(row)
				if err != nil {
					return err
				}
				snapshot.Groups = append(snapshot.Groups, record)
			}
		}
		return nil
	}); err != nil {
		return LegacyNotesSnapshot{}, fmt.Errorf("store: read legacy Notes: %w", err)
	}
	return snapshot, nil
}

func decodeLegacyNoteRow(row legacyNoteRow) (LegacyNoteRecord, error) {
	data, err := decodeLegacyJSON[legacyNoteData](row.Data, "legacy Note")
	if err != nil {
		return LegacyNoteRecord{}, err
	}
	if !utf8.ValidString(row.ID) || !utf8.ValidString(row.Title) ||
		!utf8.ValidString(row.GroupPath) || !utf8.ValidString(data.ID) ||
		!utf8.ValidString(data.Title) || !utf8.ValidString(data.Content) ||
		!utf8.ValidString(data.Group) {
		return LegacyNoteRecord{}, fmt.Errorf("legacy Note %q contains invalid UTF-8", row.ID)
	}
	if data.CreatedAt.IsZero() || data.UpdatedAt.IsZero() {
		return LegacyNoteRecord{}, fmt.Errorf("legacy Note %q has no created/updated timestamp", row.ID)
	}
	if row.ID != data.ID || row.Title != data.Title || row.GroupPath != data.Group ||
		row.OrderKey != data.OrderKey || row.CreatedAt != data.CreatedAt.UnixMilli() ||
		row.UpdatedAt != data.UpdatedAt.UnixMilli() {
		return LegacyNoteRecord{}, fmt.Errorf("legacy Note %q columns disagree with its data record", row.ID)
	}
	return LegacyNoteRecord{
		ID: data.ID, Title: data.Title, Content: data.Content, Group: data.Group,
		OrderKey:  data.OrderKey,
		CreatedAt: time.UnixMilli(row.CreatedAt).UTC(),
		UpdatedAt: time.UnixMilli(row.UpdatedAt).UTC(),
	}, nil
}

func decodeLegacyNoteGroupRow(row legacyNoteGroupRow) (LegacyGroupRecord, error) {
	data, err := decodeLegacyJSON[legacyNoteGroupData](row.Data, "legacy Note Group")
	if err != nil {
		return LegacyGroupRecord{}, err
	}
	if !utf8.ValidString(row.Path) || !utf8.ValidString(data.Path) {
		return LegacyGroupRecord{}, fmt.Errorf("legacy Note Group %q contains invalid UTF-8", row.Path)
	}
	if data.CreatedAt.IsZero() || data.UpdatedAt.IsZero() {
		return LegacyGroupRecord{}, fmt.Errorf("legacy Note Group %q has no created/updated timestamp", row.Path)
	}
	if row.Path != data.Path || row.OrderKey != data.OrderKey ||
		row.CreatedAt != data.CreatedAt.UnixMilli() ||
		row.UpdatedAt != data.UpdatedAt.UnixMilli() {
		return LegacyGroupRecord{}, fmt.Errorf("legacy Note Group %q columns disagree with its data record", row.Path)
	}
	return LegacyGroupRecord{
		Path: data.Path, OrderKey: data.OrderKey,
		CreatedAt: time.UnixMilli(row.CreatedAt).UTC(),
		UpdatedAt: time.UnixMilli(row.UpdatedAt).UTC(),
	}, nil
}

func decodeLegacyJSON[T any](raw, label string) (T, error) {
	var zero T
	if !utf8.ValidString(raw) {
		return zero, fmt.Errorf("%s data is not valid UTF-8", label)
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	var value T
	if err := decoder.Decode(&value); err != nil {
		return zero, fmt.Errorf("%s data is invalid JSON: %w", label, err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return zero, fmt.Errorf("%s data has trailing JSON", label)
	}
	return value, nil
}

// DropLegacyNotesTables is the final host-side migration step. The committed
// import marker is written before this runs, so repeating it after a crash is
// safe and any surviving legacy rows are already secondary copies.
func (s *Store) DropLegacyNotesTables(ctx context.Context) error {
	if err := s.db.ORMTransaction(ctx, func(tx *gorm.DB) error {
		if err := tx.Exec("DROP TABLE IF EXISTS vault_notes").Error; err != nil {
			return err
		}
		return tx.Exec("DROP TABLE IF EXISTS note_groups").Error
	}); err != nil {
		return fmt.Errorf("store: drop migrated legacy Note tables: %w", err)
	}
	s.vaultChanged()
	return nil
}
