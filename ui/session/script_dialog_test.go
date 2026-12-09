package sessionui

import (
	"context"
	"testing"
	"time"

	"github.com/mslxl/natcatty/internal/nct/dialog"
)

// settleDialog queues request, waits for the view's current request, applies
// respond, and returns the answer ShowDialog produced. It never opens a window.
func settleDialog(t *testing.T, request dialog.Request,
	respond func(*ScriptDialogHost, *scriptDialogRequest)) dialog.Answer {
	t.Helper()
	host := NewScriptDialogHost()
	answers := make(chan dialog.Answer, 1)
	go func() {
		answer, err := host.ShowDialog(context.Background(), request)
		if err != nil {
			t.Errorf("ShowDialog: %v", err)
		}
		answers <- answer
	}()
	eventually(t, func() bool { return host.current() != nil })
	respond(host, host.current())
	select {
	case answer := <-answers:
		return answer
	case <-time.After(2 * time.Second):
		t.Fatal("dialog did not settle")
		return dialog.Answer{}
	}
}

// TestConfirmFooterCancelResolvesFalseAndDismissCancels pins upstream's two
// confirm rejection paths: the footer Cancel button answers false, while
// dismissing the dialog (X, Escape, or backdrop) cancels the request. Other
// dialog kinds treat the footer Cancel as a dismissal.
func TestConfirmFooterCancelResolvesFalseAndDismissCancels(t *testing.T) {
	confirm, err := dialog.Decode("dialog.confirm", `{"message":"sure?"}`)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}

	footer := settleDialog(t, confirm, (*ScriptDialogHost).cancelFooter)
	if footer.Canceled || footer.Confirmed {
		t.Fatalf("footer cancel answer = %+v, want a non-canceled false answer", footer)
	}
	value, err := dialog.Resolve(confirm, footer)
	if err != nil || value != false {
		t.Fatalf("Resolve(footer cancel) = %#v, %v; want false", value, err)
	}

	dismissed := settleDialog(t, confirm, (*ScriptDialogHost).dismiss)
	if !dismissed.Canceled {
		t.Fatalf("dismiss answer = %+v, want a canceled answer", dismissed)
	}
	if _, err := dialog.Resolve(confirm, dismissed); err == nil ||
		err.Error() != dialog.CancelledMessage {
		t.Fatalf("Resolve(dismiss) error = %v, want %q", err, dialog.CancelledMessage)
	}

	prompt, err := dialog.Decode("dialog.prompt", `{"message":"name?"}`)
	if err != nil {
		t.Fatalf("Decode prompt: %v", err)
	}
	if answer := settleDialog(t, prompt, (*ScriptDialogHost).cancelFooter); !answer.Canceled {
		t.Fatalf("prompt footer cancel = %+v, want a canceled answer", answer)
	}
}
