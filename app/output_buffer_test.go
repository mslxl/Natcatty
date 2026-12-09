//go:build !ios && !android

package app

import (
	"testing"

	appsession "github.com/mslxl/natcatty/application/session"
	nctscreen "github.com/mslxl/natcatty/internal/nct/screen"
)

func TestSeedViewportKeepsOnlyVisibleRows(t *testing.T) {
	snapshot := appsession.ScreenTextSnapshot{
		Text: "one\r\ntwo\r\nthree\r\n", Rows: 2, Cols: 100,
	}
	text, state := seedViewport(snapshot, true)
	if text != "three\n" {
		t.Fatalf("seed text = %q, want only the last two rows", text)
	}
	if state.Rows != 2 || state.Cols != 100 || state.CurrentRow != 3 {
		t.Fatalf("state = %#v", state)
	}
}

func TestSeedViewportWithoutSnapshotUsesDefaults(t *testing.T) {
	text, state := seedViewport(appsession.ScreenTextSnapshot{}, false)
	if text != "" {
		t.Fatalf("seed text = %q, want empty", text)
	}
	if state.Rows != 24 || state.Cols != 80 || state.CurrentRow != 0 {
		t.Fatalf("state = %#v, want the 24x80 default", state)
	}
}

func TestSliceScreenLinesUsesInclusiveClampedRows(t *testing.T) {
	lines := []string{"0", "1", "2", "3", "4"}
	tests := []struct {
		start int
		end   int
		want  string
	}{
		{start: 0, end: 0, want: "0"},
		{start: 1, end: 3, want: "1\n2\n3"},
		{start: 3, end: -1, want: "3\n4"},
		{start: 2, end: 99, want: "2\n3\n4"},
		{start: -5, end: 1, want: "0\n1"},
		{start: 9, end: 9, want: ""},
		{start: 4, end: 1, want: ""},
		{start: 5, end: -1, want: ""},
	}
	for _, test := range tests {
		if got := sliceScreenLines(lines, test.start, test.end); got != test.want {
			t.Fatalf("slice(%d, %d) = %q, want %q", test.start, test.end, got, test.want)
		}
	}
}

func TestGetTextFallsBackToOutputBuffer(t *testing.T) {
	host := &scriptScreenHost{screens: nctscreen.NewManager(nil, nil)}
	host.screens.Append("session-a", []byte("buffer text\n"))
	text, err := host.GetText("session-a", 0, -1)
	if err != nil {
		t.Fatalf("GetText: %v", err)
	}
	if text.Text != "buffer text\n" || text.Rows != 24 || text.Cols != 80 {
		t.Fatalf("GetText = %#v, want the buffer fallback", text)
	}
}
