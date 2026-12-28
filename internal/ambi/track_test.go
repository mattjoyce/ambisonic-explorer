package ambi

import (
	"context"
	"encoding/binary"
	"encoding/csv"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func loadTrackReference(t *testing.T) []TrackRow {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "fixture_track_reference.csv"))
	if err != nil {
		t.Fatalf("open track reference: %v", err)
	}
	defer func() { _ = f.Close() }()
	recs, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatalf("read track reference: %v", err)
	}
	if len(recs) < 2 {
		t.Fatalf("empty track reference")
	}
	rows := make([]TrackRow, 0, len(recs)-1)
	for i, rec := range recs[1:] {
		if len(rec) != 6 {
			t.Fatalf("row %d: got %d columns, want 6", i+1, len(rec))
		}
		parse := func(col int) float64 {
			v, err := strconv.ParseFloat(rec[col], 64)
			if err != nil {
				t.Fatalf("row %d col %d: %v", i+1, col, err)
			}
			return v
		}
		rows = append(rows, TrackRow{
			T:      parse(0),
			F0:     parse(1),
			Az:     parse(2),
			El:     parse(3),
			Score:  parse(4),
			Direct: parse(5),
		})
	}
	return rows
}

func angleDiffDeg(a, b float64) float64 {
	d := math.Mod(a-b+540, 360) - 180
	return math.Abs(d)
}

// TestTrackFixtureMatchesPython verifies that the Go port of track_tone.py
// matches examples/python/track_tone.py frame for frame across all 496 frames
// of the 25 s fixture and produces the same filtered detections at default
// parameters (threshold 3.4, directness 0.35).
func TestTrackFixtureMatchesPython(t *testing.T) {
	t.Parallel()
	r := mustOpen(t, fixtureWAV)
	layout, err := r.Info().Layout()
	if err != nil {
		t.Fatal(err)
	}
	p := DefaultTrackParams(r.Info().SampleRate)
	got, err := trackFrames(t.Context(), r, layout, p, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := loadTrackReference(t)
	if len(got) != len(want) {
		t.Fatalf("got %d frames, want %d", len(got), len(want))
	}
	var maxT, maxF0, maxAz, maxEl, maxScore, maxDirect float64
	for i := range want {
		g, w := got[i], want[i]
		maxT = max(maxT, math.Abs(g.T-w.T))
		maxF0 = max(maxF0, math.Abs(g.F0-w.F0))
		maxAz = max(maxAz, angleDiffDeg(g.Az, w.Az))
		maxEl = max(maxEl, math.Abs(g.El-w.El))
		maxScore = max(maxScore, math.Abs(g.Score-w.Score))
		maxDirect = max(maxDirect, math.Abs(g.Direct-w.Direct))
		if math.Abs(g.F0-w.F0) > 1e-4 {
			t.Errorf("frame %d (t=%.2f): f0=%.6f want %.6f", i, g.T, g.F0, w.F0)
		}
		if angleDiffDeg(g.Az, w.Az) > 1e-3 || math.Abs(g.El-w.El) > 1e-3 {
			t.Errorf("frame %d (t=%.2f): bearing=(%.4f, %.4f) want (%.4f, %.4f)", i, g.T, g.Az, g.El, w.Az, w.El)
		}
		if math.Abs(g.Score-w.Score) > 1e-4 || math.Abs(g.Direct-w.Direct) > 1e-4 {
			t.Errorf("frame %d (t=%.2f): score=%.6f direct=%.6f want %.6f %.6f",
				i, g.T, g.Score, g.Direct, w.Score, w.Direct)
		}
	}
	t.Logf("496 frames vs Python reference: max |dT|=%.2e |dF0|=%.2e |dAz|=%.2e deg |dEl|=%.2e deg |dScore|=%.2e |dDirect|=%.2e",
		maxT, maxF0, maxAz, maxEl, maxScore, maxDirect)

	filtered, err := Track(t.Context(), r, layout, p)
	if err != nil {
		t.Fatal(err)
	}
	var wantFiltered int
	for _, w := range want {
		if w.Score >= p.Threshold && w.Direct >= p.MinDirect {
			wantFiltered++
		}
	}
	if len(filtered) != wantFiltered {
		t.Fatalf("filtered rows = %d, want %d", len(filtered), wantFiltered)
	}
	for i, row := range filtered {
		if row.F0 <= 0 {
			t.Fatalf("row %d has F0=%v; F0 must be present in every row (GOTCHAS 20)", i, row.F0)
		}
	}
}

func TestTrackDeterministicAcrossWorkers(t *testing.T) {
	t.Parallel()
	r := mustOpen(t, fixtureWAV)
	layout, err := r.Info().Layout()
	if err != nil {
		t.Fatal(err)
	}
	p := DefaultTrackParams(r.Info().SampleRate)
	p.From, p.To = 5, 16
	ref, err := trackFrames(t.Context(), r, layout, p, 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []int{2, 4, 8} {
		got, err := trackFrames(t.Context(), r, layout, p, w)
		if err != nil {
			t.Fatalf("workers=%d: %v", w, err)
		}
		if !slices.Equal(got, ref) {
			t.Fatalf("workers=%d differed from workers=1", w)
		}
	}
}

func harmonicPlaneWave(t *testing.T, f0, az, el float64) string {
	t.Helper()
	const rate, frames = 48000, 48000
	data := make([]byte, 0, frames*4*2)
	for n := range frames {
		tm := float64(n) / rate
		s := 0.25*math.Sin(2*math.Pi*f0*tm) +
			0.20*math.Sin(2*math.Pi*2*f0*tm) +
			0.15*math.Sin(2*math.Pi*3*f0*tm)
		flu, frd, bld, bru := capsuleSignals(az, el, s)
		for _, v := range [4]float32{flu, frd, bld, bru} {
			data = binary.LittleEndian.AppendUint16(data, uint16(int16(v*32767)))
		}
	}
	return newWAV("RIFF").zoomBext("FLU", "FRD", "BLD", "BRU").fmtChunk(rate, 4).
		chunk("data", uint32(len(data)), data).write(t)
}

// TestTrackSyntheticHarmonicAndExclude checks bearing recovery on a synthetic
// 3-harmonic plane wave and confirms that excluding its fundamental blocks both
// the fundamental and its subharmonic (f0/2).
func TestTrackSyntheticHarmonicAndExclude(t *testing.T) {
	t.Parallel()
	const (
		sr     = 48000
		f0Hz   = 1880.0
		wantAz = -70.0
		wantEl = -15.0
	)
	r := mustOpen(t, harmonicPlaneWave(t, f0Hz, wantAz, wantEl))
	layout, err := r.Info().Layout()
	if err != nil {
		t.Fatal(err)
	}
	p := DefaultTrackParams(sr)
	rows, err := Track(t.Context(), r, layout, p)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) == 0 {
		t.Fatal("expected detections on synthetic harmonic plane wave, got 0")
	}
	binHz := float64(sr) / float64(p.N)
	for i, row := range rows {
		if math.Abs(row.F0-f0Hz) > binHz {
			t.Errorf("row %d: f0=%.2f want %.2f (±%.2f)", i, row.F0, f0Hz, binHz)
		}
		if angleDiffDeg(row.Az, wantAz) > 0.5 || math.Abs(row.El-wantEl) > 0.5 {
			t.Errorf("row %d: bearing=(%.2f, %.2f) want (%.2f, %.2f)", i, row.Az, row.El, wantAz, wantEl)
		}
		if row.Direct < 0.99 {
			t.Errorf("row %d: direct=%.4f want >= 0.99", i, row.Direct)
		}
	}

	// Excluding 1850-1910 Hz must suppress the steady tone AND not leak into
	// its 940 Hz subharmonic.
	p.Exclude = []FreqRange{{Lo: 1850, Hi: 1910}}
	after, err := Track(t.Context(), r, layout, p)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range after {
		if row.F0 >= 1850 && row.F0 <= 1910 {
			t.Fatalf("excluded fundamental leaked through: %+v", row)
		}
		if row.F0 >= 925 && row.F0 <= 955 {
			t.Fatalf("subharmonic of excluded tone leaked through: %+v", row)
		}
	}
}

func TestTrackValidationAndCancel(t *testing.T) {
	t.Parallel()
	r := mustOpen(t, fixtureWAV)
	layout, err := r.Info().Layout()
	if err != nil {
		t.Fatal(err)
	}
	base := DefaultTrackParams(r.Info().SampleRate)
	cases := []struct {
		name string
		mod  func(*TrackParams)
		want string
	}{
		{"bad_n", func(p *TrackParams) { p.N = 3000 }, "power of two"},
		{"bad_hop", func(p *TrackParams) { p.Hop = 0 }, "positive hop"},
		{"f0_above_nyquist_half", func(p *TrackParams) { p.F0Hi = 13000 }, "Nyquist"},
		{"neg_threshold", func(p *TrackParams) { p.Threshold = -1 }, "threshold"},
		{"zero_threshold", func(p *TrackParams) { p.Threshold = 0 }, "threshold"},
		{"bad_direct", func(p *TrackParams) { p.MinDirect = 1.5 }, "directness"},
		{"empty_time", func(p *TrackParams) { p.From, p.To = 10, 10 }, "empty"},
		{"from_past_end", func(p *TrackParams) { p.From = 99 }, "past the end"},
		{"huge_from_1e300", func(p *TrackParams) { p.From = 1e300 }, "past the end"},
		{"too_short_range", func(p *TrackParams) { p.From, p.To = 1, 1.05 }, "shorter than one"},
		{"bad_exclude", func(p *TrackParams) { p.Exclude = []FreqRange{{Lo: 2000, Hi: 1800}} }, "exclude range"},
		{"all_excluded", func(p *TrackParams) { p.Exclude = []FreqRange{{Lo: 600, Hi: 3000}} }, "excluded"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := base
			tc.mod(&p)
			_, err := Track(t.Context(), r, layout, p)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got err=%v, want containing %q", err, tc.want)
			}
		})
	}

	// A1: To=1e300 clamps cleanly to the end of the file without panicking on amd64.
	pHugeTo := base
	pHugeTo.From = 23
	pHugeTo.To = 1e300
	if _, err := Track(t.Context(), r, layout, pHugeTo); err != nil {
		t.Fatalf("To=1e300 failed: %v", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Track(ctx, r, layout, base); err == nil {
		t.Fatal("expected error on cancelled context")
	}
}
