package app

import (
	"errors"
	"testing"
)

func TestLegacyNoteActivationGuardOnlyBlocksNotesAfterMigrationFailure(t *testing.T) {
	migrationErr := errors.New("drop legacy tables failed")
	if err := legacyNoteActivationGuard(notesPluginID, migrationErr); !errors.Is(err, migrationErr) {
		t.Fatalf("Notes guard error = %v", err)
	}
	if err := legacyNoteActivationGuard("acme.other", migrationErr); err != nil {
		t.Fatalf("unrelated plugin guard error = %v", err)
	}
	if err := legacyNoteActivationGuard(notesPluginID, nil); err != nil {
		t.Fatalf("successful migration guard error = %v", err)
	}
}
