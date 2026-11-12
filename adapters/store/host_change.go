package store

import (
	"bytes"
	"encoding/json"
	"sort"

	"github.com/mslxl/natcatty/domain/model"
)

// HostChange reports one committed Host record write. It carries only display
// data and the names of the fields the write touched, never a credential or a
// secret-bearing value.
type HostChange struct {
	ID model.HostID
	// Label is the Host's label after the write; on a delete it is the label
	// the removed record had.
	Label string
	// Created marks the write that first stored the Host.
	Created bool
	// Deleted marks a removal. Changed is empty for a delete.
	Deleted bool
	// Changed lists the JSON record fields whose stored value differs from the
	// prior value, sorted by name. A create has no prior record and lists none.
	Changed []string
}

// SetHostChangeHook installs the callback that runs after a Host create,
// update, or delete commits. It is advisory and runs after the store's change
// hook; like that hook it must not block. It is never called for a write that
// leaves the stored record unchanged.
func (s *Store) SetHostChangeHook(fn func(HostChange)) {
	s.changeMu.Lock()
	s.onHostChange = fn
	s.changeMu.Unlock()
}

func (s *Store) hostChangeHook() func(HostChange) {
	s.changeMu.Lock()
	defer s.changeMu.Unlock()
	return s.onHostChange
}

// changedHostFields compares two stored Host records and names the top-level
// JSON fields that differ. Both records use the same projection, so a compare
// of the raw field values is exact for every scalar, list, and nested object.
func changedHostFields(prior, next string) []string {
	var before, after map[string]json.RawMessage
	if json.Unmarshal([]byte(prior), &before) != nil ||
		json.Unmarshal([]byte(next), &after) != nil {
		return nil
	}
	changed := make([]string, 0, len(after))
	for field, value := range after {
		if field == "id" {
			continue
		}
		if priorValue, ok := before[field]; !ok || !bytes.Equal(priorValue, value) {
			changed = append(changed, field)
		}
	}
	for field := range before {
		if field == "id" {
			continue
		}
		if _, ok := after[field]; !ok {
			changed = append(changed, field)
		}
	}
	sort.Strings(changed)
	return changed
}

// hostLabel reads the display label out of a stored Host record. The label is
// also an indexed column, but the record is already loaded for a delete and
// the JSON keeps this helper usable from the transaction.
func hostLabel(data string) string {
	var record struct {
		Label string `json:"label"`
	}
	if json.Unmarshal([]byte(data), &record) != nil {
		return ""
	}
	return record.Label
}
