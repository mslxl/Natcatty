package session

import (
	"context"
	"testing"
	"time"
)

// A program that redraws a live region ends each frame on a row without a
// newline. Holding that row for the highlight idle flush delayed it by a whole
// refresh interval, so the region was painted in two halves and flickered.
func TestRepaintFrameIsNotHeldForTheHighlightIdleFlush(t *testing.T) {
	factory := &fakeFactory{transport: newFakeTransport()}
	service := newTestService(factory)
	session, err := service.Open(context.Background(), StartSpec{Kind: KindLocal})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })

	frame := "\r\x1b[2K\x1b[1A\x1b[2KINFO loading\r\ntranslate 34/100 0:00:02 0:00:05"
	factory.transport.send(frame)
	start := time.Now()
	if got := readOutput(t, session); got != frame {
		t.Fatalf("output = %q, want the whole frame %q", got, frame)
	}
	if took := time.Since(start); took >= highlightIdleFlush {
		t.Fatalf("frame took %v, want it returned before the %v idle flush", took, highlightIdleFlush)
	}
}

func TestRewritesInPlace(t *testing.T) {
	cases := []struct {
		data string
		want bool
	}{
		{"plain line\r\n", false},
		{"plain line", false},
		{"\r\x1b[2Kredraw", true},
		{"row\r\n\x1b[1Aup", true},
		{"value 34/100\r", true},
	}
	for _, test := range cases {
		if got := rewritesInPlace([]byte(test.data)); got != test.want {
			t.Errorf("rewritesInPlace(%q) = %v, want %v", test.data, got, test.want)
		}
	}
}
