package ambi

import (
	"encoding/binary"
	"math"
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
	h3vr, err := LayoutByID("h3vr-a-upright")
	if err != nil {
		t.Fatal(err)
	}
	with := func(f func(*Layout)) Layout { l := h3vr; f(&l); return l }
	bad := func(f func(*Params)) Params { p := good; f(&p); return p }
	cases := []struct {
		name, mention string
		channels      int
		frames        int
		l             Layout
		p             Params
	}{
		{"two channels", "4 capsule channels", 2, 48000, h3vr, good},
		{"no layout", "not one ambix can analyse", 4, 48000, Layout{}, good},
		{"B-format", "card R8", 4, 48000, with(func(l *Layout) { l.Format = FormatAmbiX }), good},
		{"mic upside down", "only Upright", 4, 48000, with(func(l *Layout) { l.Mic = "Upside Down" }), good},
		{"no FRD capsule", "no FRD", 4, 48000, with(func(l *Layout) { l.Tracks = []string{"FLU", "FLU", "BLD", "BRU"} }), good},
		{"too short", "at least", 4, 4800, h3vr, good},
		{"N not a power of two", "power of two", 4, 48000, h3vr, bad(func(p *Params) { p.N = 3763 })},
		{"zero hop", "hop", 4, 48000, h3vr, bad(func(p *Params) { p.Hop = 0 })},
		{"empty band", "band", 4, 48000, h3vr, bad(func(p *Params) { p.FLo, p.FHi = 2000, 1000 })},
		{"band past Nyquist", "band", 4, 48000, h3vr, bad(func(p *Params) { p.FHi = 30000 })},
		{"band under a bin", "narrower than one FFT bin", 4, 48000, h3vr, bad(func(p *Params) { p.FLo, p.FHi = 1000, 1005 })},
		{"negative median window", "median window", 4, 48000, h3vr, bad(func(p *Params) { p.MedianWindowS = -5 })},
		{"NaN median window", "median window", 4, 48000, h3vr, bad(func(p *Params) { p.MedianWindowS = math.NaN() })},
		{"infinite median window", "median window", 4, 48000, h3vr, bad(func(p *Params) { p.MedianWindowS = math.Inf(1) })},
		{"window under 3 frames", "fewer than 3 frames", 4, 48000, h3vr, bad(func(p *Params) { p.MedianWindowS = 0.1 })},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := mustOpen(t, newWAV("RIFF").fmtChunk(48000, c.channels).data(c.frames, c.channels).write(t))
			_, err := Analyse(t.Context(), r, c.l, c.p)
			if err == nil || !strings.Contains(err.Error(), c.mention) {
				t.Errorf("want an error mentioning %q, got %v", c.mention, err)
			}
		})
	}
}

// Points above SpatialAliasingHz (6 kHz) are lower confidence (GOTCHAS.md 21),
// and the flag survives a points.bin round trip because it comes from Freq.
func TestPointLowConfidence(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		freq float32
		want bool
	}{
		{600, false}, {5999, false}, {SpatialAliasingHz, false}, {SpatialAliasingHz + 0.1, true}, {12000, true},
	} {
		if got := (Point{Freq: c.freq}).LowConfidence(); got != c.want {
			t.Errorf("%.1f Hz: LowConfidence %v, want %v", c.freq, got, c.want)
		}
	}
	pts := mustFixturePoints(t)
	back, err := ReadPoints(writePoints(t, pts), PointLevelMinDB)
	if err != nil {
		t.Fatal(err)
	}
	var low int
	for i, p := range pts {
		if p.LowConfidence() {
			low++
		}
		if p.LowConfidence() != back[i].LowConfidence() {
			t.Errorf("point %d (%.1f Hz -> %.1f Hz): LowConfidence changed across points.bin", i, p.Freq, back[i].Freq)
		}
	}
	if low == 0 {
		t.Error("expected low-confidence points above 6 kHz on the fixture at default 12 kHz band")
	}
	t.Logf("fixture at default 12 kHz: %d points, %d above %d Hz (low confidence)", len(pts), low, SpatialAliasingHz)
}

// planeWave is a 16-bit A-format recording of a 1 kHz tone arriving from
// (az, el): 2 s of silence, then 1 s of tone. Its channels are written in
// the order written, and the file declares the order declared.
func planeWave(t *testing.T, az, el float64, written, declared []string) string {
	t.Helper()
	const rate, quiet, frames = 48000, 2 * 48000, 3 * 48000
	data := make([]byte, 0, frames*4*2)
	for n := range frames {
		var s float64
		if n >= quiet {
			s = 0.5 * math.Sin(2*math.Pi*1000*float64(n)/rate)
		}
		flu, frd, bld, bru := capsuleSignals(az, el, s)
		v := map[string]float32{"FLU": flu, "FRD": frd, "BLD": bld, "BRU": bru}
		for _, name := range written {
			data = binary.LittleEndian.AppendUint16(data, uint16(int16(v[name]*32767)))
		}
	}
	return newWAV("RIFF").zoomBext(declared...).fmtChunk(rate, 4).chunk("data", uint32(len(data)), data).write(t)
}

// The layout decides which channel is which capsule (Opus's R0 review,
// deferred to R1.3: the order was fixed in fillFrame). A file whose channels
// run FRD FLU BLD BRU, and says so, gives the true bearing; one that runs
// that way but declares FLU FRD BLD BRU does not, which shows the test can
// fail.
func TestLayoutDecidesTheCapsules(t *testing.T) {
	t.Parallel()
	usual := []string{"FLU", "FRD", "BLD", "BRU"}
	swapped := []string{"FRD", "FLU", "BLD", "BRU"}
	cases := []struct {
		name              string
		written, declared []string
		right             bool
	}{
		{"usual order", usual, usual, true},
		{"swapped and declared", swapped, swapped, true},
		{"swapped, declared usual", swapped, usual, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := mustOpen(t, planeWave(t, 60, 10, c.written, c.declared))
			l, err := r.Info().Layout()
			if err != nil {
				t.Fatal(err)
			}
			pts, err := Analyse(t.Context(), r, l, DefaultParams(48000))
			if err != nil {
				t.Fatal(err)
			}
			az, el, _, n := MeanBearing(pts, 0, 3, 900, 1100)
			t.Logf("az %+.2f el %+.2f from %d points", az, el, n)
			right := n > 0 && math.Abs(angDiff(az, 60)) < 1 && math.Abs(el-10) < 1
			if right != c.right {
				t.Errorf("az %+.1f el %+.1f from %d points; the source is at az +60 el +10", az, el, n)
			}
		})
	}
}
