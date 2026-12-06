package ambi

import (
	"strings"
	"testing"
)

func TestDefaultFFTLengthIsAPowerOfTwo(t *testing.T) {
	t.Parallel()
	for rate, want := range map[int]int{48000: 4096, 44100: 4096, 96000: 8192, 32000: 2048} {
		if got := DefaultParams(rate).N; got != want {
			t.Errorf("%d Hz: N %d, want %d", rate, got, want)
		}
	}
}

// Analyse states what it needs and refuses the rest with a sentence, instead
// of crashing or returning points from the wrong data (Opus's review, A1,
// A2, H1, H5).
func TestAnalyseRefusesWhatItCannotUse(t *testing.T) {
	t.Parallel()
	good := DefaultParams(48000)
	bad := func(f func(*Params)) Params { p := good; f(&p); return p }
	cases := []struct {
		name, mention string
		channels      int
		frames        int
		p             Params
	}{
		{"two channels", "4 capsule channels", 2, 48000, good},
		{"too short", "at least", 4, 4800, good},
		{"N not a power of two", "power of two", 4, 48000, bad(func(p *Params) { p.N = 3763 })},
		{"zero hop", "hop", 4, 48000, bad(func(p *Params) { p.Hop = 0 })},
		{"empty band", "band", 4, 48000, bad(func(p *Params) { p.FLo, p.FHi = 2000, 1000 })},
		{"band past Nyquist", "band", 4, 48000, bad(func(p *Params) { p.FHi = 30000 })},
		{"band under a bin", "narrower than one FFT bin", 4, 48000, bad(func(p *Params) { p.FLo, p.FHi = 1000, 1005 })},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := mustOpen(t, newWAV("RIFF").fmtChunk(48000, c.channels).data(c.frames, c.channels).write(t))
			_, err := Analyse(r, c.p)
			if err == nil || !strings.Contains(err.Error(), c.mention) {
				t.Errorf("want an error mentioning %q, got %v", c.mention, err)
			}
		})
	}
}
