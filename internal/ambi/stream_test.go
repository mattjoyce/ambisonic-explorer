package ambi

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"flag"
	"math"
	"os"
	"runtime"
	"runtime/metrics"
	"slices"
	"sort"
	"strings"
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

// exactPoints analyses the fixture as examples/go did: exact medians over
// every frame, at the reference's 600 to 5600 Hz band. chunk is the pass-2
// chunk in frames (0: the default).
func exactPoints(t *testing.T, chunk int) []Point {
	t.Helper()
	p := DefaultParams(48000)
	p.FHi = 5600
	p.MedianStride = 1
	return fixtureRun(t, &exactMedian{}, p, chunk, 0)
}

// fixtureRun analyses the fixture with params p and medians from m (nil: the
// histogram when pass 1 runs), in chunks of chunk frames (0: the default), on
// workers goroutines (0: one per CPU).
func fixtureRun(t *testing.T, m medianer, p Params, chunk, workers int) []Point {
	t.Helper()
	r := mustOpen(t, fixtureWAV)
	l, err := r.Info().Layout()
	if err != nil {
		t.Fatal(err)
	}
	a, err := newAnalysis(r, l, p, workers)
	if err != nil {
		t.Fatal(err)
	}
	if chunk > 0 {
		a.chunk = chunk
	}
	var pts []Point
	emit := func(c []Point) error { pts = append(pts, c...); return nil }
	if m != nil {
		err = a.runFile(t.Context(), m, emit)
	} else {
		err = a.run(t.Context(), emit)
	}
	if err != nil {
		t.Fatal(err)
	}
	return pts
}

type pointKey struct {
	t float64
	f float32
}

func byKey(pts []Point) map[pointKey]Point {
	m := make(map[pointKey]Point, len(pts))
	for _, p := range pts {
		m[pointKey{p.T, p.Freq}] = p
	}
	return m
}

// onlyIn returns the points of a that b does not have, by time and frequency.
func onlyIn(a, b []Point) []Point {
	in := byKey(b)
	var out []Point
	for _, p := range a {
		if _, ok := in[pointKey{p.T, p.Freq}]; !ok {
			out = append(out, p)
		}
	}
	return out
}

// The histogram median moves each bin's background by at most 0.025 dB, so
// over the same frames it can only change which points are kept in a frame
// that has a point that close to the SNR threshold (docs/decisions.md, "R2.1
// · Each bin's median level comes from a histogram"). Every difference is
// logged.
func TestHistogramMedianMovesOnlyThresholdPoints(t *testing.T) {
	t.Parallel()
	p := DefaultParams(48000)
	p.MedianStride = 1
	exact, hist := fixtureRun(t, &exactMedian{}, p, 0, 0), fixtureRun(t, nil, p, 0, 0)
	threshold := DefaultParams(48000).SNRdB
	nearThreshold := map[float64]bool{} // frames with a point within 0.05 dB of the threshold
	for _, p := range slices.Concat(exact, hist) {
		if math.Abs(float64(p.SNRdB)-threshold) < 0.05 {
			nearThreshold[p.T] = true
		}
	}
	gone, added := onlyIn(exact, hist), onlyIn(hist, exact)
	for from, pts := range map[string][]Point{"exact-only": gone, "histogram-only": added} {
		for _, p := range pts {
			t.Logf("%s: %.3f s, %.1f Hz, SNR %.4f dB, direct %.3f", from, p.T, p.Freq, p.SNRdB, p.Direct)
			if !nearThreshold[p.T] {
				t.Errorf("%s point at %.3f s, %.1f Hz is in a frame with nothing near the threshold", from, p.T, p.Freq)
			}
		}
	}
	var worst float64
	h := byKey(hist)
	for _, p := range exact {
		q, ok := h[pointKey{p.T, p.Freq}]
		if !ok {
			continue
		}
		worst = max(worst, math.Abs(float64(p.SNRdB-q.SNRdB)))
		p.SNRdB, q.SNRdB = 0, 0
		if p != q {
			t.Errorf("point at %.3f s, %.1f Hz differs in more than SNR:\n%+v\n%+v", p.T, p.Freq, p, q)
		}
	}
	if worst > 0.026 {
		t.Errorf("SNR moved by up to %.4f dB, want at most half a step (0.025 dB)", worst)
	}
	t.Logf("exact %d points, histogram %d: %d only in exact, %d only in histogram; SNR moved by up to %.4f dB",
		len(exact), len(hist), len(gone), len(added), worst)
}

// Pass 1 steps by MedianStride only when that still samples
// minMedianSamples frames: the 25 s fixture (249 frames) is read in full,
// a 37 minute file (22,296 frames) every 5th frame. On the fixture, every
// 5th frame moved 219 of 1,791 points (docs/decisions.md, "R2.1 · Pass 1
// reads every 5th frame").
func TestMedianStrideKeepsEnoughSamples(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ nfr, stride, want int }{
		{249, 5, 1}, {3999, 5, 1}, {4000, 5, 2}, {9999, 5, 4}, {10000, 5, 5}, {22296, 5, 5}, {22296, 1, 1}, {22296, 3, 3},
	} {
		plan, err := resolvePlan(Params{MedianStride: c.stride}, 48000, c.nfr, 1, 600)
		if err != nil {
			t.Fatalf("%d frames, stride %d: %v", c.nfr, c.stride, err)
		}
		if plan.MedianStride != c.want {
			t.Errorf("%d frames, stride %d: step %d, want %d", c.nfr, c.stride, plan.MedianStride, c.want)
		}
	}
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
	if err := Stream(ctx, r, l, p, 0, func([]Point) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: got %v, want context.Canceled", err)
	}
	stop := errors.New("full")
	calls := 0
	if err := Stream(t.Context(), r, l, p, 0, func([]Point) error { calls++; return stop }); !errors.Is(err, stop) || calls != 1 {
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
			runErr = Stream(t.Context(), r, l, DefaultParams(r.Info().SampleRate), 0, func(c []Point) error { n += len(c); return nil })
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

// With -analyse-recording: every frame against every 5th for the medians, on
// the full recording, where pass 1 sees about 4,500 frames rather than the
// fixture's 50.
func TestMedianStrideOnTheRecording(t *testing.T) {
	t.Parallel()
	if !*analyseRecording {
		t.Skip("needs -analyse-recording")
	}
	run := func(stride int) []Point {
		r := mustOpen(t, *recording)
		l, err := r.Info().Layout()
		if err != nil {
			t.Fatal(err)
		}
		p := DefaultParams(r.Info().SampleRate)
		p.MedianStride = stride
		start := time.Now()
		pts, err := Analyse(t.Context(), r, l, p)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("stride %d: %d points, %.1f s", stride, len(pts), time.Since(start).Seconds())
		return pts
	}
	all, fifth := run(1), run(5)
	gone, added := onlyIn(all, fifth), onlyIn(fifth, all)
	var shifts []float64
	f := byKey(fifth)
	for _, p := range all {
		if q, ok := f[pointKey{p.T, p.Freq}]; ok {
			shifts = append(shifts, math.Abs(float64(p.SNRdB-q.SNRdB)))
		}
	}
	slices.Sort(shifts)
	t.Logf("recording: %d only in every-frame, %d only in every-5th (%.2f%% of %d); SNR shift median %.3f dB, 95th %.3f dB, max %.3f dB",
		len(gone), len(added), 100*float64(len(gone)+len(added))/float64(len(all)), len(all),
		shifts[len(shifts)/2], shifts[len(shifts)*95/100], shifts[len(shifts)-1])
}

// encode is the points' bytes, little-endian, field by field.
func encode(t *testing.T, pts []Point) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := binary.Write(&b, binary.LittleEndian, pts); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// The output is byte-identical for 1, 2 and 8 workers (card R2.2), with
// small chunks so the fixture's 249 frames make many of them, for the
// histogram, the exact medians and the sliding-window median.
func TestOutputDoesNotDependOnWorkers(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		exact bool
		winS  float64
		chunk int
	}{
		{"histogram, chunk 7", false, 0, 7},
		{"histogram, chunk 1", false, 0, 1},
		{"exact, chunk 7", true, 0, 7},
		{"window 5s, chunk 7", false, 5, 7},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			p := DefaultParams(48000)
			p.MedianStride = 1
			p.MedianWindowS = c.winS
			var want []byte
			for _, w := range []int{1, 2, 8} {
				var m medianer
				if c.exact {
					m = &exactMedian{}
				}
				got := encode(t, fixtureRun(t, m, p, c.chunk, w))
				if want == nil {
					want = got
					continue
				}
				if !bytes.Equal(got, want) {
					t.Errorf("%d workers: %d bytes differ from 1 worker's %d", w, len(got), len(want))
				}
			}
		})
	}
}

// A job that panics, or fails, stops the run and comes back as the error,
// and every worker has stopped by the time fanOut returns.
func TestFanOutSupervisesItsJobs(t *testing.T) {
	t.Parallel()
	var running atomic.Int64
	run := func(fail func(i int) error) error {
		return fanOut(t.Context(), 4, 100, func(ctx context.Context, _, i int) error {
			running.Add(1)
			defer running.Add(-1)
			return fail(i)
		})
	}
	err := run(func(i int) error {
		if i == 17 {
			panic("test panic")
		}
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "job 17 stopped on a bug") {
		t.Errorf("panic: got %v", err)
	}
	broken := errors.New("disk gone")
	if err := run(func(i int) error {
		if i == 3 {
			return broken
		}
		return nil
	}); !errors.Is(err, broken) {
		t.Errorf("error: got %v, want %v", err, broken)
	}
	if n := running.Load(); n != 0 {
		t.Errorf("%d jobs still running after fanOut returned", n)
	}
	if err := run(func(int) error { return nil }); err != nil {
		t.Errorf("no failures: got %v", err)
	}
}

// A bug inside a pass-2 worker (here, medians that do not cover the band)
// comes back from the analysis as an error, not a crash.
func TestAWorkerPanicIsAnError(t *testing.T) {
	t.Parallel()
	r := mustOpen(t, fixtureWAV)
	l, err := r.Info().Layout()
	if err != nil {
		t.Fatal(err)
	}
	a, err := newAnalysis(r, l, DefaultParams(48000), 2)
	if err != nil {
		t.Fatal(err)
	}
	a.chunk = 7
	err = a.points(t.Context(), nil, func([]Point) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "bug in ambix") {
		t.Errorf("got %v, want the panic as an error", err)
	}
}

// A recording that shrinks after Open (truncated on disk or short network
// read) must fail the analysis rather than silently producing a partial
// points.bin (Fable R2.6 review, A1).
func TestShrinkingFileFailsAnalysis(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(fixtureWAV)
	if err != nil {
		t.Fatal(err)
	}
	path := t.TempDir() + "/copy.wav"
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	r := mustOpen(t, path)
	l, err := r.Info().Layout()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, int64(len(raw)/3)); err != nil {
		t.Fatal(err)
	}
	_, err = Analyse(t.Context(), r, l, DefaultParams(48000))
	if err == nil || !strings.Contains(err.Error(), "file shrank") {
		t.Fatalf("truncated file gave err=%v, want 'file shrank'", err)
	}
}

// Once ctx is cancelled, pass 2 stops calling emit rather than racing ready
// chunks against cancellation; and an emit error after all workers have
// finished returns cleanly without deadlocking (Fable R2.6 review, A7).
func TestCancellationAndEmitErrorStopPromptly(t *testing.T) {
	t.Parallel()
	r := mustOpen(t, fixtureWAV)
	l, err := r.Info().Layout()
	if err != nil {
		t.Fatal(err)
	}
	p := DefaultParams(48000)

	// Cancel ctx inside the first emit: no second emit may occur.
	a, err := newAnalysis(r, l, p, 4)
	if err != nil {
		t.Fatal(err)
	}
	a.chunk = 5
	ctx, cancel := context.WithCancel(t.Context())
	var calls int
	err = a.run(ctx, func([]Point) error {
		calls++
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled run: err=%v, want context.Canceled", err)
	}
	if calls != 1 {
		t.Errorf("emit called %d times after cancel, want 1", calls)
	}

	// Emit fails on the last chunk (after workers have likely finished).
	a2, err := newAnalysis(r, l, p, 2)
	if err != nil {
		t.Fatal(err)
	}
	a2.chunk = 50
	wantErr := errors.New("disk full")
	nChunks := (a2.nfr + a2.chunk - 1) / a2.chunk
	seen := 0
	err = a2.run(t.Context(), func([]Point) error {
		seen++
		if seen == nChunks {
			return wantErr
		}
		return nil
	})
	if !errors.Is(err, wantErr) {
		t.Errorf("late emit failure: err=%v, want %v", err, wantErr)
	}
}

// Real pass-1 stride > 1 (as on the full recording) must also be byte-identical
// across worker counts.
func TestStride5DeterministicAcrossWorkers(t *testing.T) {
	t.Parallel()
	r := mustOpen(t, fixtureWAV)
	l, err := r.Info().Layout()
	if err != nil {
		t.Fatal(err)
	}
	p := DefaultParams(48000)
	var want []byte
	for _, w := range []int{1, 2, 8} {
		a, err := newAnalysis(r, l, p, w)
		if err != nil {
			t.Fatal(err)
		}
		a.plan.MedianStride = 5
		a.chunk = 7
		var pts []Point
		if err := a.run(t.Context(), func(c []Point) error { pts = append(pts, c...); return nil }); err != nil {
			t.Fatal(err)
		}
		got := encode(t, pts)
		if want == nil {
			want = got
			continue
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%d workers at stride 5: %d bytes differ from 1 worker's %d", w, len(got), len(want))
		}
	}
}

// Non-finite powers (from damaged 32-bit float WAVs) map deterministically
// to histogram bounds without platform-dependent int(NaN) casts (Fable A6).
func TestHistBucketNonFinite(t *testing.T) {
	t.Parallel()
	if got := histBucket(float32(math.NaN())); got != 0 {
		t.Errorf("NaN bucket = %d, want 0", got)
	}
	if got := histBucket(float32(math.Inf(-1))); got != 0 {
		t.Errorf("-Inf bucket = %d, want 0", got)
	}
	if got := histBucket(float32(math.Inf(1))); got != histSteps-1 {
		t.Errorf("+Inf bucket = %d, want %d", got, histSteps-1)
	}
}

// With -analyse-recording: time and peak heap for 1, 2, 4 and 8 workers on
// the full recording (card R2.2's speed-up).
func TestWorkersSpeedUpOnTheRecording(t *testing.T) { //nolint:paralleltest // times the whole process
	if !*analyseRecording {
		t.Skip("needs -analyse-recording")
	}
	r := mustOpen(t, *recording)
	l, err := r.Info().Layout()
	if err != nil {
		t.Fatal(err)
	}
	var one float64
	for _, w := range []int{1, 2, 4, 8} {
		n, start := 0, time.Now()
		var runErr error
		peak := peakHeap(func() {
			runErr = Stream(t.Context(), r, l, DefaultParams(48000), w, func(c []Point) error { n += len(c); return nil })
		})
		if runErr != nil {
			t.Fatal(runErr)
		}
		secs := time.Since(start).Seconds()
		if w == 1 {
			one = secs
		}
		t.Logf("%d workers: %d points, %.1f s (x%.2f), peak heap %.1f MB", w, n, secs, one/secs, float64(peak)/1e6)
	}
}
