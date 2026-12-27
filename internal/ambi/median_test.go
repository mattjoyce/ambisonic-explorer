package ambi

import (
	"bytes"
	"testing"
	"time"
)

// slidingHist must return the exact same median power as a fresh histogram
// over every window position, across ties, extremes and odd/even window sizes.
func TestSlidingHistMatchesHistogram(t *testing.T) {
	t.Parallel()
	vals := []float32{
		0, 1e-20, 1e-10, 1e-6, 1e-6, 1e-4, 1e-2, 1, 100, 1e12,
		1e-3, 1e-3, 1e-3, 1e-5, 1e-1, 10, 1e-8, 0, 1e2, 5,
	}
	powers := newHistPowers()
	for _, win := range []int{3, 4, 5, 8, len(vals)} {
		var sh slidingHist
		a0, a1 := 0, win
		for i := a0; i < a1; i++ {
			sh.add(histBucket(vals[i]))
		}
		for f := 0; f < len(vals); f++ {
			n0, n1 := windowBounds(f, win, len(vals))
			for r := a0; r < n0; r++ {
				sh.remove(histBucket(vals[r]))
			}
			for r := a1; r < n1; r++ {
				sh.add(histBucket(vals[r]))
			}
			a0, a1 = n0, n1
			ref := newHistogram(1)
			for i := a0; i < a1; i++ {
				ref.add(0, vals[i])
			}
			if got, want := sh.median(powers), ref.medians()[0]; got != want {
				t.Fatalf("win %d frame %d [%d,%d): got %g, want %g", win, f, a0, a1, got, want)
			}
		}
	}
}

// windowBounds keeps width min(winF, nfr) inside [0, nfr) and moves
// monotonically by at most 1 frame per step.
func TestWindowBounds(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ winF, nfr int }{{3, 10}, {4, 10}, {50, 249}, {249, 249}, {600, 249}} {
		wantW := min(c.winF, c.nfr)
		prevLo, prevHi := 0, 0
		for f := range c.nfr {
			lo, hi := windowBounds(f, c.winF, c.nfr)
			if lo < 0 || hi > c.nfr || hi-lo != wantW {
				t.Fatalf("win %d nfr %d f %d: [%d,%d), want width %d in [0,%d]",
					c.winF, c.nfr, f, lo, hi, wantW, c.nfr)
			}
			if f > 0 && (lo < prevLo || lo > prevLo+1 || hi < prevHi || hi > prevHi+1) {
				t.Fatalf("win %d nfr %d f %d: jumped [%d,%d) -> [%d,%d)",
					c.winF, c.nfr, f, prevLo, prevHi, lo, hi)
			}
			prevLo, prevHi = lo, hi
		}
	}
}

// A sliding window must give byte-identical points across chunk sizes (both
// narrower and wider than the window) and across worker counts.
func TestWindowMedianMatchesChunkSizesAndWorkers(t *testing.T) {
	t.Parallel()
	p := DefaultParams(48000)
	p.MedianWindowS = 0.5 // 5 frames: wider than chunks 1, 2 and narrower than 7, 100
	want := encode(t, fixtureRun(t, nil, p, 0, 1))
	for _, chunk := range []int{1, 2, 7, 100} {
		got := encode(t, fixtureRun(t, nil, p, chunk, 0))
		if !bytes.Equal(got, want) {
			t.Errorf("chunk %d: %d bytes differ from whole-fixture chunk's %d", chunk, len(got), len(want))
		}
	}
	for _, w := range []int{2, 8} {
		got := encode(t, fixtureRun(t, nil, p, 7, w))
		if !bytes.Equal(got, want) {
			t.Errorf("%d workers: %d bytes differ from 1 worker's %d", w, len(got), len(want))
		}
	}
}

// When the window covers the whole file, window mode matches file mode (at
// stride 1) byte for byte, because both use the same power histogram.
func TestWindowCoveringWholeFileMatchesFileMode(t *testing.T) {
	t.Parallel()
	fileP := DefaultParams(48000)
	fileP.MedianStride = 1
	want := encode(t, fixtureRun(t, nil, fileP, 0, 1))
	for _, winS := range []float64{25, 60} {
		winP := DefaultParams(48000)
		winP.MedianWindowS = winS
		got := encode(t, fixtureRun(t, nil, winP, 7, 2))
		if !bytes.Equal(got, want) {
			t.Errorf("window %.0f s: %d bytes differ from file mode's %d", winS, len(got), len(want))
		}
	}
}

// On the 25 s fixture the quad circles continuously from 5 to 21 s and moves
// away after 21 s. A short sliding window (5 s, 10 s) tracks the quad during
// the circling — raising the local median and keeping fewer points there — and
// excludes the circling after 21 s — lowering the local median and keeping
// more quiet-tail points (card R2.4, GOTCHAS.md 18).
func TestWindowMedianOnFixture(t *testing.T) {
	t.Parallel()
	count := func(pts []Point) (total, early, mid, late, lowConf int) {
		for _, p := range pts {
			total++
			if p.LowConfidence() {
				lowConf++
			}
			switch {
			case p.T < 5:
				early++
			case p.T < 21:
				mid++
			default:
				late++
			}
		}
		return
	}
	fileTot, fileEarly, fileMid, fileLate, fileLow := count(mustFixturePoints(t))
	t.Logf("file median (25 s): total %d (>6 kHz: %d) [0..5s %d, 5..21s %d, 21..25s %d]",
		fileTot, fileLow, fileEarly, fileMid, fileLate)
	for _, winS := range []float64{5, 10} {
		p := DefaultParams(48000)
		p.MedianWindowS = winS
		tot, early, mid, late, low := count(fixtureRun(t, nil, p, 0, 0))
		t.Logf("window %2.0f s:        total %d (>6 kHz: %d) [0..5s %d, 5..21s %d, 21..25s %d]",
			winS, tot, low, early, mid, late)
		if mid >= fileMid || tot >= fileTot {
			t.Errorf("window %.0f s: expected fewer circling/total points than file median (%d/%d vs %d/%d)",
				winS, mid, tot, fileMid, fileTot)
		}
		if late <= fileLate {
			t.Errorf("window %.0f s: expected more quiet-tail (21..25 s) points than file median (%d vs %d)",
				winS, late, fileLate)
		}
	}
}

// With -analyse-recording: compare file mode against sliding windows on the
// full recording (counts, low-confidence share, known events, time and heap).
func TestWindowMedianOnTheRecording(t *testing.T) { //nolint:paralleltest // measures whole-process heap and time
	if !*analyseRecording {
		t.Skip("needs -analyse-recording")
	}
	r := mustOpen(t, *recording)
	l, err := r.Info().Layout()
	if err != nil {
		t.Fatal(err)
	}
	for _, winS := range []float64{0, 10, 30, 60, 120} {
		p := DefaultParams(r.Info().SampleRate)
		p.MedianWindowS = winS
		var total, lowConf, circle, tone int
		start := time.Now()
		var runErr error
		peak := peakHeap(func() {
			runErr = Stream(t.Context(), r, l, p, 0, func(c []Point) error {
				for _, q := range c {
					total++
					if q.LowConfidence() {
						lowConf++
					}
					if q.T >= 802 && q.T <= 818 && q.Freq >= 900 && q.Freq <= 2200 {
						circle++
					}
					if q.T >= 1826 && q.T <= 1996 && q.Freq >= 1840 && q.Freq <= 1920 {
						tone++
					}
				}
				return nil
			})
		})
		if runErr != nil {
			t.Fatal(runErr)
		}
		label := "file"
		if winS > 0 {
			label = "window"
		}
		t.Logf("%s (%.0f s): %d points (>6 kHz: %d, %.1f%%), pack2-circle %d, 1.88kHz-tone %d, %.1f s, peak heap %.1f MB",
			label, winS, total, lowConf, 100*float64(lowConf)/float64(max(total, 1)),
			circle, tone, time.Since(start).Seconds(), float64(peak)/1e6)
	}
}
