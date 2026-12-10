package ambi

import (
	"context"
	"errors"
	"flag"
	"math"
	"os"
	"runtime"
	"runtime/metrics"
	"slices"
	"sort"
	"sync/atomic"
	"testing"
	"time"
)

// analyseRecording runs the full-recording measurement. Off by default: it
// takes tens of seconds, far longer under -race.
var analyseRecording = flag.Bool("analyse-recording", false,
	"analyse the whole -recording and log its time, point count and peak heap")

// exactMedian is the reference's median: every frame's power kept and
// sorted. Its memory grows with the file; it is here to measure the
// histogram against.
type exactMedian struct{ cols [][]float32 }

func (e *exactMedian) add(b int, pw float32) {
	for len(e.cols) <= b {
		e.cols = append(e.cols, nil)
	}
	e.cols[b] = append(e.cols[b], pw)
}

func (e *exactMedian) medians() []float32 {
	med := make([]float32, len(e.cols))
	for b, col := range e.cols {
		sort.Slice(col, func(i, j int) bool { return col[i] < col[j] })
		med[b] = col[len(col)/2]
	}
	return med
}

// exactPoints analyses the fixture with exact medians and chunks of chunk
// frames (0: the default).
func exactPoints(t *testing.T, chunk int) []Point {
	t.Helper()
	r := mustOpen(t, fixtureWAV)
	l, err := r.Info().Layout()
	if err != nil {
		t.Fatal(err)
	}
	a, err := newAnalysis(r, l, DefaultParams(r.Info().SampleRate))
	if err != nil {
		t.Fatal(err)
	}
	if chunk > 0 {
		a.chunk = chunk
	}
	var pts []Point
	if err := a.run(t.Context(), &exactMedian{}, func(c []Point) error { pts = append(pts, c...); return nil }); err != nil {
		t.Fatal(err)
	}
	return pts
}

// The histogram median moves each bin's background by at most 0.025 dB, so
// it can only change which points are kept in a frame that has a point that
// close to the SNR threshold (docs/decisions.md, "R2.1 · Each bin's median
// level comes from a histogram"). Every difference is counted and logged.
func TestHistogramMedianMovesOnlyThresholdPoints(t *testing.T) {
	t.Parallel()
	exact, hist := exactPoints(t, 0), mustFixturePoints(t)
	threshold := DefaultParams(48000).SNRdB
	type key struct {
		t float64
		f float32
	}
	byKey := func(pts []Point) map[key]Point {
		m := make(map[key]Point, len(pts))
		for _, p := range pts {
			m[key{p.T, p.Freq}] = p
		}
		return m
	}
	e, h := byKey(exact), byKey(hist)
	nearThreshold := map[float64]bool{} // frames with a point within 0.05 dB of the threshold
	for _, p := range slices.Concat(exact, hist) {
		if math.Abs(float64(p.SNRdB)-threshold) < 0.05 {
			nearThreshold[p.T] = true
		}
	}
	var gone, added, maxShift int
	var worst float64
	check := func(p Point, from string) {
		t.Logf("%s: %.3f s, %.1f Hz, SNR %.4f dB, direct %.3f", from, p.T, p.Freq, p.SNRdB, p.Direct)
		if !nearThreshold[p.T] {
			t.Errorf("%s point at %.3f s, %.1f Hz (SNR %.3f dB) is in a frame with nothing near the threshold",
				from, p.T, p.Freq, p.SNRdB)
		}
	}
	for k, p := range e {
		q, ok := h[k]
		if !ok {
			gone++
			check(p, "exact-only")
			continue
		}
		if d := math.Abs(float64(p.SNRdB - q.SNRdB)); d > worst {
			worst = d
		}
		p.SNRdB, q.SNRdB = 0, 0
		if p != q {
			maxShift++
			t.Errorf("point at %.3f s, %.1f Hz differs in more than SNR:\n%+v\n%+v", k.t, k.f, p, q)
		}
	}
	for k, p := range h {
		if _, ok := e[k]; !ok {
			added++
			check(p, "histogram-only")
		}
	}
	if worst > 0.026 {
		t.Errorf("SNR moved by up to %.4f dB, want at most half a step (0.025 dB)", worst)
	}
	t.Logf("exact %d points, histogram %d: %d only in exact, %d only in histogram; SNR moved by up to %.4f dB",
		len(exact), len(hist), gone, added, worst)
}

// A cancelled context and an error from emit each stop the run and come
// back as the error; points arrive in time order, chunk by chunk.
func TestStreamStopsAndKeepsOrder(t *testing.T) {
	t.Parallel()
	r := mustOpen(t, fixtureWAV)
	l, err := r.Info().Layout()
	if err != nil {
		t.Fatal(err)
	}
	p := DefaultParams(48000)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Stream(ctx, r, l, p, func([]Point) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: got %v, want context.Canceled", err)
	}
	stop := errors.New("full")
	calls := 0
	if err := Stream(t.Context(), r, l, p, func([]Point) error { calls++; return stop }); !errors.Is(err, stop) || calls != 1 {
		t.Errorf("emit error: got %v after %d calls, want %v after 1", err, calls, stop)
	}
	pts := mustFixturePoints(t)
	if !slices.IsSortedFunc(pts, func(a, b Point) int { return cmpFloat(a.T, b.T) }) {
		t.Error("points are not in time order")
	}
}

func cmpFloat(a, b float64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// peakHeap runs f and returns the most live heap seen while it ran, sampled
// every 5 ms.
func peakHeap(f func()) uint64 {
	runtime.GC()
	sample := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	var peak atomic.Uint64
	done := make(chan struct{})
	go func() {
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		for {
			metrics.Read(sample)
			if v := sample[0].Value.Uint64(); v > peak.Load() {
				peak.Store(v)
			}
			select {
			case <-done:
				return
			case <-tick.C:
			}
		}
	}()
	f()
	close(done)
	return peak.Load()
}

// Peak heap during a run on the fixture (25 s) and, with -analyse-recording,
// the full recording (37 min). Points are counted and dropped, so what is
// left is the working memory, which must not grow with the file (card
// R2.1). Not parallel: it measures the process heap.
func TestPeakMemoryDoesNotGrowWithTheFile(t *testing.T) { //nolint:paralleltest // measures the whole process's heap
	files := []string{fixtureWAV}
	if *analyseRecording {
		if _, err := os.Stat(*recording); err != nil {
			t.Fatalf("-analyse-recording: %v", err)
		}
		files = append(files, *recording)
	}
	var peaks []uint64
	for _, path := range files {
		r := mustOpen(t, path)
		l, err := r.Info().Layout()
		if err != nil {
			t.Fatal(err)
		}
		n, start := 0, time.Now()
		var runErr error
		peak := peakHeap(func() {
			runErr = Stream(t.Context(), r, l, DefaultParams(r.Info().SampleRate), func(c []Point) error { n += len(c); return nil })
		})
		if runErr != nil {
			t.Fatal(runErr)
		}
		peaks = append(peaks, peak)
		t.Logf("%s: %.1f min, %d points, %.1f s, peak live heap %.1f MB", path,
			float64(r.Info().Frames)/float64(r.Info().SampleRate)/60, n, time.Since(start).Seconds(), float64(peak)/1e6)
	}
	if len(peaks) == 2 && float64(peaks[1]) > 1.5*float64(peaks[0])+16e6 {
		t.Errorf("peak heap %.1f MB on the recording against %.1f MB on the fixture: it grows with the file",
			float64(peaks[1])/1e6, float64(peaks[0])/1e6)
	}
}
