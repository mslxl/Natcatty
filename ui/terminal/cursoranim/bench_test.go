package cursoranim

import (
	"testing"
	"time"
)

// BenchmarkUpdate is a reference measurement only; ticket 07 sets no pass/fail
// threshold on it.
func BenchmarkUpdate(b *testing.B) {
	opts := DefaultOptions()
	opts.Seed = 99
	opts.VfxModes = []Mode{ModeRailgun, ModeSonicboom}
	s := &State{}
	s.SetOptions(opts)

	now := time.Unix(0, 0)
	in := testInput(now, rectOf(0, 0))
	s.Update(in)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		now = now.Add(time.Second / 120)
		in.Now = now
		if i%16 == 0 {
			in.Target.X = float32((i/16)%2) * 50
		}
		s.Update(in)
	}
}
