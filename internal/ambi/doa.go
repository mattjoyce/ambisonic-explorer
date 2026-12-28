package ambi

import (
	"context"
	"errors"
	"fmt"
	"math"
	"runtime"
	"sort"
	"sync"
)

// Params are the analysis settings. DefaultParams gives the ones that worked
// on the Bark Huts recording.
type Params struct {
	N           int     // FFT length. 4096 at 48 kHz = 11.7 Hz bins, 85 ms window.
	Hop         int     // samples between frames. 4800 at 48 kHz = 10 frames a second.
	FLo, FHi    float64 // band analysed, Hz
	SNRdB       float64 // a bin must stand this far above that bin's median level
	MinDirect   float64 // 0..1; 1 = one clean plane wave, 0 = fully diffuse
	TopPerFrame int     // keep at most this many bins per frame (the strongest)
	// MedianStride is the most frames pass 1 steps between samples for the
	// bin medians: 5 reads every 5th frame (SPEC.md 5.3), 1 reads them all.
	// A shorter file steps less, so pass 1 still sees minMedianSamples.
	MedianStride int
	// MedianWindowS is the sliding-window width in seconds for each bin's
	// background median (GOTCHAS.md 18). Zero uses the whole file (pass 1).
	MedianWindowS float64
}

// SpatialAliasingHz is the frequency above which first-order A-format
// directions are marked as lower confidence (SPEC.md 5.3, GOTCHAS.md 21).
// The H3-VR's capsules sit a centimetre or two apart, so the point-source
// assumption degrades as wavelength approaches that spacing; the exact
// limit for the H3-VR has not been measured.
const SpatialAliasingHz = 6000

// DefaultParams returns the settings from SPEC.md 5.3 and NOTES.md ("Numbers
// worth keeping"), scaled to the sample rate: up to 12 kHz, with points above
// SpatialAliasingHz marked as lower confidence.
// N is the power of two nearest to an 85 ms window, so 48 kHz gives 4096
// and 44.1 kHz gives 4096 too.
func DefaultParams(sampleRate int) Params {
	return Params{N: NearestPow2(4096 * sampleRate / 48000), Hop: sampleRate / 10, FLo: 600, FHi: 12000,
		SNRdB: 10, MinDirect: 0.7, TopPerFrame: 12, MedianStride: 5}
}

// NearestPow2 is the power of two nearest n, rounding up at the midpoint.
func NearestPow2(n int) int {
	p := 1
	for p*2 <= n {
		p *= 2
	}
	if n-p > 2*p-n {
		return 2 * p
	}
	return p
}

// check says what is wrong with p for a file at sampleRate, or nil.
func (p Params) check(sampleRate int) error {
	switch {
	case p.N <= 0 || p.N&(p.N-1) != 0:
		return fmt.Errorf("FFT length %d is not a power of two: set it to one, such as 4096", p.N)
	case p.MedianStride < 1:
		return fmt.Errorf("median stride %d: set 1 (every frame) or more (5 samples every 5th frame)", p.MedianStride)
	case p.MedianWindowS < 0 || math.IsNaN(p.MedianWindowS) || math.IsInf(p.MedianWindowS, 0):
		return fmt.Errorf("median window %v s: set 0 (whole file) or a positive number of seconds", p.MedianWindowS)
	case p.Hop <= 0:
		return fmt.Errorf("hop %d samples: set a positive hop (4800 at 48 kHz is 10 frames a second)", p.Hop)
	case !(p.FLo >= 0 && p.FHi > p.FLo && p.FHi <= float64(sampleRate)/2):
		return fmt.Errorf("band %.0f to %.0f Hz is empty or outside 0 to %d Hz: set a band inside it", p.FLo, p.FHi, sampleRate/2)
	case p.SNRdB < 0 || math.IsNaN(p.SNRdB) || math.IsInf(p.SNRdB, 0):
		return fmt.Errorf("SNR threshold %v dB: set 0 or more (10 worked)", p.SNRdB)
	case !(p.MinDirect > 0 && p.MinDirect <= 1):
		return fmt.Errorf("minimum directness %v: set a value in (0, 1] (0.7 worked)", p.MinDirect)
	case p.TopPerFrame < 1:
		return fmt.Errorf("top bins per frame %d: keep at least 1 bin a frame (12 worked)", p.TopPerFrame)
	}
	return nil
}

// Point is one time-frequency bin with a clear direction.
type Point struct {
	T       float64 // seconds from the start of the file (centre of the window)
	Freq    float32 // Hz
	X, Y, Z float32 // unit vector TOWARD the source. X front, Y left, Z up.
	LevelDB float32 // 10*log10(|W|^2), uncalibrated
	SNRdB   float32
	Direct  float32
}

// LowConfidence reports whether p lies above SpatialAliasingHz, where spatial
// aliasing degrades first-order directions (GOTCHAS.md 21). It rounds Freq to
// the nearest Hz, matching points.bin's uint16 freq_hz encoding, so the flag
// never disagrees between in-memory points and points read back from disk at
// any sample rate or FFT size.
func (p Point) LowConfidence() bool {
	return math.Round(float64(p.Freq)) > SpatialAliasingHz
}

// MedianMode is how an analysis actually computes each bin's background median
// after resolving Params against the file's length.
type MedianMode string

const (
	// MedianFile computes one background median per bin over the whole file (pass 1).
	MedianFile MedianMode = "file"
	// MedianWindow computes a sliding-window background median per bin inside pass 2.
	MedianWindow MedianMode = "window"
)

// Plan is the resolved analysis plan for one recording and set of Params.
// Callers (CLI output, R5's meta.json) print and store this rather than the
// raw request, so short-file stride caps and windows that cover the whole file
// are reported honestly.
type Plan struct {
	Frames            int        // analysis frames (nfr)
	Bins              int        // FFT bins in the analysed band
	ChunkFrames       int        // frames per pass-2 chunk
	Mode              MedianMode // effective median mode
	MedianStride      int        // effective pass-1 stride (0 in window mode)
	WindowFrames      int        // effective sliding window in frames (0 in file mode)
	WindowS           float64    // effective sliding window in seconds (0 in file mode)
	WindowCoveredFile bool       // true when a requested window covered the whole file and ran as MedianFile stride 1
}

// minMedianSamples is the fewest frames pass 1 samples per bin when the file
// has them. With 50 (the fixture at every 5th frame) points' SNR moved by a
// median 0.55 dB; with about 4,500 (the full recording) by 0.05 dB
// (docs/decisions.md, "R2.1 · Pass 1 reads every 5th frame").
const minMedianSamples = 2000

const (
	// chunkSeconds is about how much audio pass 2 holds at once (SPEC.md 5.3).
	chunkSeconds = 60
	// maxChunkFrames caps pass-2 chunk size in frames so high frame rates do
	// not blow up per-worker window-mode memory (60 s at 10 fps = 600 frames).
	maxChunkFrames = 600
	// maxWindowFrames caps sliding-window width in frames (5 min at 10 fps) to
	// avoid the per-chunk halo cost cliff on long files; wider backgrounds
	// belong in whole-file mode.
	maxWindowFrames = 3000
)

// analysis is one run of the passes: what they need, fixed before they start.
type analysis struct {
	r       *Reader
	p       Params
	plan    Plan
	caps    [4]int // caps[k] is the channel holding capsule k of FLU, FRD, BLD, BRU
	sr      float64
	k0      int       // the band's first FFT bin
	nb      int       // bins in the band
	nfr     int       // frames in the file
	chunk   int       // frames per pass-2 chunk
	workers int       // goroutines for each pass; the output does not depend on it
	histPow []float32 // power at the centre of each histogram step (window mode)
}

// PlanAnalysis resolves p against r and l without reading any audio samples.
// It returns the exact plan Stream and Analyse will run, or the same error
// they would return.
func PlanAnalysis(r *Reader, l Layout, p Params) (Plan, error) {
	a, err := newAnalysis(r, l, p, 1)
	if err != nil {
		return Plan{}, err
	}
	return a.plan, nil
}

// newAnalysis checks that the file, layout and settings can be analysed.
// workers below 1 means one per CPU.
func newAnalysis(r *Reader, l Layout, p Params, workers int) (*analysis, error) {
	if r.plan.channels != 4 {
		return nil, fmt.Errorf("the file has %d channels: direction finding needs the 4 capsule channels of an A-format recording", r.plan.channels)
	}
	caps, err := l.capsuleChannels()
	if err != nil {
		return nil, err
	}
	if err := p.check(r.info.SampleRate); err != nil {
		return nil, err
	}
	sr := float64(r.info.SampleRate)
	k0 := int(p.FLo * float64(p.N) / sr)
	nb := int(p.FHi*float64(p.N)/sr) - k0
	if nb < 1 {
		return nil, fmt.Errorf("band %.0f to %.0f Hz is narrower than one FFT bin: widen it", p.FLo, p.FHi)
	}
	nfr := int((r.plan.frames - int64(p.N)) / int64(p.Hop))
	if nfr < 3 {
		return nil, fmt.Errorf("the file is %d frames long; analysis needs at least %d (window plus 3 hops)",
			r.plan.frames, int64(p.N)+3*int64(p.Hop))
	}
	chunk := min(max(1, int(chunkSeconds*sr)/p.Hop), maxChunkFrames)
	plan, err := resolvePlan(p, sr, nfr, nb, chunk)
	if err != nil {
		return nil, err
	}
	if workers < 1 {
		workers = runtime.GOMAXPROCS(0)
	}
	a := &analysis{r: r, p: p, plan: plan, caps: caps, sr: sr, k0: k0, nb: nb, nfr: nfr, chunk: chunk, workers: workers}
	if plan.Mode == MedianWindow {
		a.histPow = newHistPowers()
	}
	return a, nil
}

func resolvePlan(p Params, sr float64, nfr, nb, chunk int) (Plan, error) {
	plan := Plan{Frames: nfr, Bins: nb, ChunkFrames: chunk, Mode: MedianFile}
	if p.MedianWindowS == 0 {
		plan.MedianStride = min(max(nfr/minMedianSamples, 1), p.MedianStride)
		return plan, nil
	}
	wf := math.Round(p.MedianWindowS * sr / float64(p.Hop))
	if wf < 3 {
		return Plan{}, fmt.Errorf("median window %.3g s is fewer than 3 frames: widen it, or set 0 for the whole file", p.MedianWindowS)
	}
	if wf >= float64(nfr) {
		plan.MedianStride = 1
		plan.WindowCoveredFile = true
		return plan, nil
	}
	if wf > maxWindowFrames {
		return Plan{}, fmt.Errorf("sliding median window %.3g s (%.0f frames) exceeds the %d-frame limit: "+
			"use a shorter window or whole-file mode (analysis.median=file)", p.MedianWindowS, wf, maxWindowFrames)
	}
	plan.Mode = MedianWindow
	plan.WindowFrames = int(wf)
	plan.WindowS = float64(plan.WindowFrames) * float64(p.Hop) / sr
	return plan, nil
}

// Analyse runs both passes on every CPU and returns every point, in time
// order. The points are the whole file's; the working memory is not (see
// Stream).
func Analyse(ctx context.Context, r *Reader, l Layout, p Params) ([]Point, error) {
	var pts []Point
	err := Stream(ctx, r, l, p, 0, func(c []Point) error {
		pts = append(pts, c...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return pts, nil
}

// Stream runs the analysis in two passes (SPEC.md 5.3) on workers goroutines
// (below 1: one per CPU) and hands each chunk's points to emit, in time
// order, as soon as that chunk and every one before it are done. emit runs on
// the caller's goroutine. The points are the same, byte for byte, for any
// number of workers. An error from emit, a cancelled ctx or a failed read
// stops the run and is returned.
//
// Pass 1 reads every MedianStride-th frame (fewer steps in a short file) and counts each bin's power in a
// histogram of 0.05 dB steps, which gives each bin's median level over the
// file (the "background", GOTCHAS.md 18) to within 0.025 dB of those frames'
// exact median, in fixed memory (docs/decisions.md, "R2.1 · Each bin's median
// level comes from a histogram" and "R2.1 · Pass 1 reads every 5th frame").
// Pass 2 works through the file about 60 s at a time.
//
// Method: STFT of the four capsules, A to B per bin, then the active
// intensity vector I = Re(conj(W) * [X, Y, Z]). With this code's scaling the
// vector points TOWARD the source. I and the energy E are averaged over three
// frames before the direction is taken: a single frame is too noisy
// (GOTCHAS.md 16).
//
// The layout says which channel holds which capsule; one without a checked
// conversion is refused, never guessed.
func Stream(ctx context.Context, r *Reader, l Layout, p Params, workers int, emit func([]Point) error) error {
	a, err := newAnalysis(r, l, p, workers)
	if err != nil {
		return err
	}
	return a.run(ctx, emit)
}

func (a *analysis) windowed() bool { return a.plan.Mode == MedianWindow }

// medianer collects each bin's power over pass 1 and gives each bin's median.
// Frames may arrive in any order; the medians must not depend on it. Calls
// are not concurrent.
type medianer interface {
	add(b int, pw float32)
	medians() []float32
}

func (a *analysis) run(ctx context.Context, emit func([]Point) error) error {
	if a.windowed() {
		return a.points(ctx, nil, emit)
	}
	return a.runFile(ctx, newHistogram(a.nb), emit)
}

func (a *analysis) runFile(ctx context.Context, m medianer, emit func([]Point) error) error {
	med, err := a.medians(ctx, m)
	if err != nil {
		return err
	}
	return a.points(ctx, med, emit)
}

// blockFrames is how many frames are read in one call where frames are
// read in a row: one read of about 5 s of audio, not 50 of 85 ms. Over a
// network share each read costs a round trip (docs/decisions.md, "R2.1 ·
// Pass 1 reads every 5th frame").
const blockFrames = 50

// medians is pass 1: the unsmoothed power of every plan.MedianStride-th frame,
// per bin, into m. Workers take blocks of blockFrames samples and add each
// block to m under a lock.
func (a *analysis) medians(ctx context.Context, m medianer) ([]float32, error) {
	step := a.plan.MedianStride
	n := (a.nfr + step - 1) / step // frames sampled
	specs, pws := make([]*spectra, a.workers), make([][]float32, a.workers)
	var mu sync.Mutex // guards m
	err := fanOut(ctx, a.workers, (n+blockFrames-1)/blockFrames, func(ctx context.Context, w, j int) error {
		if specs[w] == nil {
			specs[w], pws[w] = a.newSpectra(), make([]float32, blockFrames*a.nb)
		}
		s, pw := specs[w], pws[w]
		lo, hi := j*blockFrames, min((j+1)*blockFrames, n)
		if step == 1 {
			if err := s.load(lo, hi); err != nil {
				return err
			}
		}
		for i := lo; i < hi; i++ {
			c, err := s.frame(i * step)
			if err != nil {
				return err
			}
			for b := range a.nb {
				_, _, _, pw[(i-lo)*a.nb+b], _ = bformat(&c, a.k0+b)
			}
		}
		mu.Lock()
		defer mu.Unlock()
		for i := range hi - lo {
			for b := range a.nb {
				m.add(b, pw[i*a.nb+b])
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return m.medians(), nil
}

// chunker is one pass-2 worker's buffers.
type chunker struct {
	s       *spectra
	raw, sm grid
	buckets []uint16    // histogram step per (frame, bin) for window mode
	wmed    []float32   // per-frame medians for the chunk in window mode
	sh      slidingHist // reused across bins in window mode
}

func (a *analysis) newChunker() *chunker {
	rawRows := 3 // 3-frame ring for smoothing in file mode (about 58 KB at 12 kHz)
	if a.windowed() {
		rawRows = a.chunk + 2 // kept so windowMedians reuses raw.pw without re-FFTing
	}
	return &chunker{s: a.newSpectra(), raw: newGrid(rawRows, a.nb), sm: newGrid(1, a.nb)}
}

// points is pass 2. Workers make chunks in any order; they are emitted by
// index, so the output is the same for any number of workers. Each chunk
// is read with one frame either side, so the 3-frame smoothing at a join
// sees the same neighbours as a whole-file run: no frame is dropped or
// counted twice.
func (a *analysis) points(ctx context.Context, med []float32, emit func([]Point) error) error {
	n := (a.nfr + a.chunk - 1) / a.chunk
	out := make([]chan []Point, n)
	for i := range out {
		out[i] = make(chan []Point, 1) // each written once, so a worker never waits
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ws := make([]*chunker, a.workers)
	errc := make(chan error, 1)
	go func() {
		errc <- fanOut(ctx, a.workers, n, func(ctx context.Context, w, i int) error {
			if ws[w] == nil {
				ws[w] = a.newChunker()
			}
			pts, err := a.chunkPoints(ctx, ws[w], i, med)
			if err != nil {
				return err
			}
			out[i] <- pts
			return nil
		})
	}()
	for i := 0; i < n; {
		if err := ctx.Err(); err != nil {
			return drainWorkers(errc, err)
		}
		select {
		case <-ctx.Done():
			return drainWorkers(errc, ctx.Err())
		case pts := <-out[i]:
			if err := ctx.Err(); err != nil {
				return drainWorkers(errc, err)
			}
			if err := emit(pts); err != nil {
				cancel()
				return drainWorkers(errc, err)
			}
			i++
		case err := <-errc:
			if err != nil {
				return err
			}
			errc = nil // every chunk is done; read the rest
		}
	}
	if errc != nil {
		return <-errc
	}
	return nil
}

// drainWorkers waits for fanOut to finish if it is still running, keeping any
// non-cancellation worker error alongside primary.
func drainWorkers(errc chan error, primary error) error {
	if errc == nil {
		return primary
	}
	if werr := <-errc; werr != nil && !errors.Is(werr, context.Canceled) {
		if errors.Is(primary, context.Canceled) {
			return werr
		}
		return errors.Join(primary, werr)
	}
	return primary
}

// chunkPoints makes chunk i's points with k's buffers.
func (a *analysis) chunkPoints(ctx context.Context, k *chunker, i int, med []float32) ([]Point, error) {
	c0 := i * a.chunk
	c1 := min(c0+a.chunk, a.nfr)
	if a.windowed() {
		return a.windowChunkPoints(ctx, k, c0, c1)
	}
	return a.fileChunkPoints(ctx, k, c0, c1, med)
}

// fileChunkPoints streams frames [c0, c1) through k.raw's 3-frame ring and
// k.sm's single row against fixed medians med.
func (a *analysis) fileChunkPoints(ctx context.Context, k *chunker, c0, c1 int, med []float32) ([]Point, error) {
	rlo, rhi := max(c0-1, 0), min(c1+1, a.nfr)
	var pts []Point
	for b0 := rlo; b0 < rhi; b0 += blockFrames {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		b1 := min(b0+blockFrames, rhi)
		if err := k.s.load(b0, b1); err != nil {
			return nil, err
		}
		for f := b0; f < b1; f++ {
			if err := k.raw.fillFrame(k.s, f, f%3, a.k0); err != nil {
				return nil, err
			}
			if f > c0 {
				e := f - 1
				a.smoothFrame(&k.raw, &k.sm, e, e%3, (e+2)%3, f%3)
				pts = k.sm.framePoints(pts, 0, e, med, a.p, a.sr, a.k0)
			}
		}
	}
	if c1 == a.nfr {
		e := c1 - 1
		a.smoothFrame(&k.raw, &k.sm, e, e%3, (e+2)%3, 0)
		pts = k.sm.framePoints(pts, 0, e, med, a.p, a.sr, a.k0)
	}
	return pts, nil
}

// windowChunkPoints fills k.raw once, derives per-frame sliding-window medians
// reusing k.raw.pw, and smooths each frame into k.sm's single row.
func (a *analysis) windowChunkPoints(ctx context.Context, k *chunker, c0, c1 int) ([]Point, error) {
	if err := k.raw.fill(ctx, k.s, max(c0-1, 0), min(c1+1, a.nfr), a.k0); err != nil {
		return nil, err
	}
	wmed, err := a.windowMedians(ctx, k, c0, c1)
	if err != nil {
		return nil, err
	}
	var pts []Point
	for f := c0; f < c1; f++ {
		cur := f - k.raw.first
		a.smoothFrame(&k.raw, &k.sm, f, cur, max(cur-1, 0), min(cur+1, k.raw.rows-1))
		pts = k.sm.framePoints(pts, 0, f, wmed[(f-c0)*a.nb:(f-c0+1)*a.nb], a.p, a.sr, a.k0)
	}
	return pts, nil
}

// spectra reads frames and transforms them. It reuses its buffers, so each
// goroutine needs its own.
type spectra struct {
	a        *analysis
	win      []float64
	raw      []float32 // one frame's samples, for a frame outside the block
	block    []float32 // the samples of frames blo to bhi, read in one call
	blo, bhi int
	c        [4][]complex128
}

func (a *analysis) newSpectra() *spectra {
	s := &spectra{a: a, win: Hann(a.p.N), raw: make([]float32, a.p.N*4)}
	for i := range s.c {
		s.c[i] = make([]complex128, a.p.N)
	}
	return s
}

// load reads the samples of frames lo to hi in one call. Samples past the
// end of the file are zero, as ReadFrames gives them frame by frame.
func (s *spectra) load(lo, hi int) error {
	p := s.a.p
	need := ((hi-1-lo)*p.Hop + p.N) * 4
	if cap(s.block) < need {
		s.block = make([]float32, need)
	}
	s.block = s.block[:need]
	s.blo, s.bhi = 0, 0
	if err := s.a.r.ReadFrames(int64(lo)*int64(p.Hop), s.block); err != nil {
		return err
	}
	s.blo, s.bhi = lo, hi
	return nil
}

// frame returns frame f's spectra in capsule order FLU, FRD, BLD, BRU, from
// the loaded block if f is in it. They are valid until the next call.
func (s *spectra) frame(f int) ([4][]complex128, error) {
	p := s.a.p
	raw := s.raw
	if f >= s.blo && f < s.bhi {
		o := (f - s.blo) * p.Hop * 4
		raw = s.block[o : o+p.N*4]
	} else if err := s.a.r.ReadFrames(int64(f)*int64(p.Hop), s.raw); err != nil {
		return [4][]complex128{}, err
	}
	for n := range p.N {
		for ch := range 4 {
			s.c[ch][n] = complex(float64(raw[n*4+ch])*s.win[n], 0)
		}
	}
	for ch := range 4 {
		if err := FFT(s.c[ch]); err != nil {
			return [4][]complex128{}, err
		}
	}
	k := s.a.caps
	return [4][]complex128{s.c[k[0]], s.c[k[1]], s.c[k[2]], s.c[k[3]]}, nil
}

// bformat converts bin k of the capsule spectra (FLU, FRD, BLD, BRU) to
// B-format and returns the intensity terms, the power |W|^2 and the energy.
// Both passes use it, so pass 1's power is bit-for-bit pass 2's.
func bformat(c *[4][]complex128, k int) (ix, iy, iz, pw, en float32) {
	flu, frd, bld, bru := c[0][k], c[1][k], c[2][k], c[3][k]
	w := flu + frd + bld + bru
	x := (flu + frd - bld - bru) * sqrt3
	y := (flu - frd + bld - bru) * sqrt3
	z := (flu - frd - bld + bru) * sqrt3
	cw := complex(real(w), -imag(w))
	return float32(real(cw * x)), float32(real(cw * y)), float32(real(cw * z)), float32(real(cw * w)),
		float32(0.5 * (real(cw*w) + sq(x) + sq(y) + sq(z)))
}

// grid holds one value per (frame, bin) of the band for rows frames starting
// at frame first, frame-major.
type grid struct {
	rows, nb, first    int
	ix, iy, iz, en, pw []float32
}

func newGrid(rows, nb int) grid {
	return grid{rows: rows, nb: nb,
		ix: make([]float32, rows*nb), iy: make([]float32, rows*nb), iz: make([]float32, rows*nb),
		en: make([]float32, rows*nb), pw: make([]float32, rows*nb)}
}

// fill computes the unsmoothed intensity, energy and power of frames lo to
// hi, reading blockFrames frames at a time.
func (g *grid) fill(ctx context.Context, s *spectra, lo, hi, k0 int) error {
	g.first, g.rows = lo, hi-lo
	for b0 := lo; b0 < hi; b0 += blockFrames {
		if err := ctx.Err(); err != nil {
			return err
		}
		b1 := min(b0+blockFrames, hi)
		if err := s.load(b0, b1); err != nil {
			return err
		}
		for f := b0; f < b1; f++ {
			if err := g.fillFrame(s, f, f-lo, k0); err != nil {
				return err
			}
		}
	}
	return nil
}

// fillFrame writes frame f's unsmoothed intensity, power and energy into row.
func (g *grid) fillFrame(s *spectra, f, row, k0 int) error {
	c, err := s.frame(f)
	if err != nil {
		return err
	}
	o := row * g.nb
	for b := range g.nb {
		g.ix[o+b], g.iy[o+b], g.iz[o+b], g.pw[o+b], g.en[o+b] = bformat(&c, k0+b)
	}
	return nil
}

// smoothFrame writes the 3-frame running mean around frame f into row 0 of sm.
// cur, prev and next are the rows in raw holding frames f, f-1 and f+1 (prev
// is ignored at f == 0, next at f == a.nfr-1). The file's first and last
// frames still divide by 3, as the reference does.
func (a *analysis) smoothFrame(raw, sm *grid, f, cur, prev, next int) {
	pairs := [5][2][]float32{{raw.ix, sm.ix}, {raw.iy, sm.iy}, {raw.iz, sm.iz}, {raw.en, sm.en}, {raw.pw, sm.pw}}
	co, po, no := cur*a.nb, prev*a.nb, next*a.nb
	for _, pr := range pairs {
		v, out := pr[0], pr[1]
		for b := range a.nb {
			s := v[co+b]
			if f > 0 {
				s += v[po+b]
			}
			if f < a.nfr-1 {
				s += v[no+b]
			}
			out[b] = s / 3
		}
	}
}

type cand struct {
	b   int
	lvl float64
}

// framePoints appends frame f's kept bins to pts: those above their median
// by SNRdB and at least MinDirect, the strongest TopPerFrame of them. Frame f
// is row row of g.
func (g *grid) framePoints(pts []Point, row, f int, med []float32, p Params, sr float64, k0 int) []Point {
	var cs []cand
	for b := range g.nb {
		o := row*g.nb + b
		in := g.intensity(o)
		direct := in / math.Max(float64(g.en[o]), 1e-30)
		snr := 10 * math.Log10(math.Max(float64(g.pw[o]), 1e-30)/math.Max(float64(med[b]), 1e-30))
		if snr > p.SNRdB && direct > p.MinDirect {
			cs = append(cs, cand{b, 10 * math.Log10(math.Max(float64(g.pw[o]), 1e-30))})
		}
	}
	sort.Slice(cs, func(i, j int) bool { return cs[i].lvl > cs[j].lvl })
	if len(cs) > p.TopPerFrame {
		cs = cs[:p.TopPerFrame]
	}
	for _, cnd := range cs {
		o := row*g.nb + cnd.b
		in := g.intensity(o)
		pts = append(pts, Point{
			T:       (float64(f)*float64(p.Hop) + float64(p.N)/2) / sr,
			Freq:    float32(float64(k0+cnd.b) * sr / float64(p.N)),
			X:       float32(float64(g.ix[o]) / in),
			Y:       float32(float64(g.iy[o]) / in),
			Z:       float32(float64(g.iz[o]) / in),
			LevelDB: float32(cnd.lvl),
			SNRdB:   float32(10 * math.Log10(math.Max(float64(g.pw[o]), 1e-30)/math.Max(float64(med[cnd.b]), 1e-30))),
			Direct:  float32(in / math.Max(float64(g.en[o]), 1e-30)),
		})
	}
	return pts
}

// intensity is |I| at grid offset o.
func (g *grid) intensity(o int) float64 {
	return math.Sqrt(float64(g.ix[o])*float64(g.ix[o]) + float64(g.iy[o])*float64(g.iy[o]) + float64(g.iz[o])*float64(g.iz[o]))
}

func sq(c complex128) float64 { return real(c)*real(c) + imag(c)*imag(c) }

// MeanBearing is the level-weighted mean direction of the points in a time
// and frequency window. conc is 0..1: how tightly the points agree.
// Never average azimuth angles as plain numbers: -179 and +179 are 2 degrees
// apart. Average the vectors (GOTCHAS.md 11).
func MeanBearing(pts []Point, t0, t1 float64, f0, f1 float32) (azDeg, elDeg, conc float64, n int) {
	var sx, sy, sz, sw float64
	for _, p := range pts {
		if p.T < t0 || p.T >= t1 || p.Freq < f0 || p.Freq > f1 {
			continue
		}
		w := math.Pow(10, float64(p.LevelDB)/20)
		sx += float64(p.X) * w
		sy += float64(p.Y) * w
		sz += float64(p.Z) * w
		sw += w
		n++
	}
	if n == 0 {
		return 0, 0, 0, 0
	}
	azDeg, elDeg = AzEl(sx, sy, sz)
	return azDeg, elDeg, math.Sqrt(sx*sx+sy*sy+sz*sz) / sw, n
}
