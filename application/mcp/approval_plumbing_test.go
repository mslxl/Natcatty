package mcp

import (
	"testing"
	"time"
)

// TestNotifyViewChangedRepaintsAndIsNilSafe pins the notification seam the
// Settings surface drives after a live-Session or sharing change. It must ask
// the UI to redraw exactly once and must not panic on a nil service.
func TestNotifyViewChangedRepaintsAndIsNilSafe(t *testing.T) {
	fixture := newPolicyFixture(t, []string{testSessionA}, ModeAuto)
	fixture.service.NotifyViewChanged()
	select {
	case <-fixture.signals:
	case <-time.After(10 * time.Second):
		t.Fatal("NotifyViewChanged did not repaint the Settings surface")
	}

	var nilService *Service
	nilService.NotifyViewChanged()
}

// awaitPendingApprovals waits until the policy reports want prompts. It is the
// multi-prompt counterpart of awaitPending, used to pin the ordering and
// retention of concurrent prompts.
func awaitPendingApprovals(t *testing.T, fixture *policyFixture, want int) []ApprovalView {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		pending := fixture.service.Snapshot().Pending
		if len(pending) >= want {
			return pending
		}
		select {
		case <-fixture.signals:
		case <-timeout:
			t.Fatalf("got %d prompts, want %d", len(pending), want)
		}
	}
}

// TestPendingPromptsKeepCreationOrderAndRecentExpiredPromptsKeepNewestFirst
// pins the two orderings the Settings surface renders. Both were previously
// reached only through the coverage gaps in sortApprovalViews (the CreatedAt
// tie) and approvalNewer (the ID tie) plus expireLocked's retention cap.
func TestPendingPromptsKeepCreationOrderAndRecentExpiredPromptsKeepNewestFirst(t *testing.T) {
	fixture := newPolicyFixture(t, []string{testSessionA}, ModeConfirm)
	const total = 10
	dones := make([]<-chan authorizeResult, 0, total)
	for index := 0; index < total; index++ {
		dones = append(dones, startAuthorize(fixture.service,
			testRequest(testTool("terminal_execute"), testSessionA)))
	}

	// Every prompt shares the fake clock's CreatedAt, so the pending list must
	// fall back to ascending ID order.
	pending := awaitPendingApprovals(t, fixture, total)
	for index := 1; index < len(pending); index++ {
		previous, current := pending[index-1], pending[index]
		if current.CreatedAt.Before(previous.CreatedAt) {
			t.Fatalf("pending prompt %d is older than its predecessor: %#v", index, pending)
		}
		if current.CreatedAt.Equal(previous.CreatedAt) && current.ID < previous.ID {
			t.Fatalf("equal-created pending prompts are not in ascending ID order: %#v", pending)
		}
	}

	fixture.clock.Advance(DefaultApprovalTimeout)
	fixture.service.Sweep()
	for _, done := range dones {
		requireCode(t, awaitResult(t, done).err, CodeApprovalExpired)
	}

	recent := fixture.service.Snapshot().Recent
	if len(recent) != 8 {
		t.Fatalf("recent expired prompts = %d, want the 8-entry cap", len(recent))
	}
	for index := 1; index < len(recent); index++ {
		previous, current := recent[index-1], recent[index]
		if current.CreatedAt.After(previous.CreatedAt) {
			t.Fatalf("recent prompt %d is newer than its predecessor: %#v", index, recent)
		}
		if current.CreatedAt.Equal(previous.CreatedAt) && current.ID > previous.ID {
			t.Fatalf("equal-created recent prompts are not in descending ID order: %#v", recent)
		}
	}

	// Dismiss removes exactly the named prompt and leaves the rest.
	removed := recent[0].ID
	fixture.service.Dismiss(removed)
	remaining := fixture.service.Snapshot().Recent
	if len(remaining) != len(recent)-1 {
		t.Fatalf("recent after dismiss = %d, want %d", len(remaining), len(recent)-1)
	}
	for _, view := range remaining {
		if view.ID == removed {
			t.Fatalf("dismiss left %q in the recent list", removed)
		}
	}
}
