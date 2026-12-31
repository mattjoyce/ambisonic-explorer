package ambi

import (
	"context"
	"fmt"
	"math"
	"math/cmplx"
	"runtime"
	"slices"
	"sort"
)

// FreqRange is an inclusive frequency band in Hz.
type FreqRange struct {
	Lo, Hi float64
}

// TrackParams are the tone tracker's settings (SPEC.md 5.4).
// DefaultTrackParams returns the settings from NOTES.md ("Numbers worth
// keeping") scaled to the file's sample rate.
type TrackParams struct {
	From, To  float64     // time range in seconds; To == 0 runs to the end of the file
	N         int         // FFT length (8192 at 48 kHz = 5.86 Hz bins, 171 ms window)
	Hop       int         // samples between frames (2400 at 48 kHz = 20 frames a second)
	F0Lo      float64     // lowest candidate fundamental, Hz
	F0Hi      float64     // highest candidate fundamental, Hz
	Exclude   []FreqRange // frequency ranges to ignore (both as f0 and as harmonic energy)
	Threshold float64     // minimum whitened harmonic comb score (3.4 worked)
	MinDirect float64     // minimum directness 0..1 (0.35 worked)
}

// TrackRow is one tracked frame. Every row carries F0 so a constant-pitch
// source cannot pass for a moving one (GOTCHAS.md 20).
type TrackRow struct {
	T      float64 // seconds from the start of the file (window start, matching track_tone.py)
	F0     float64 // fundamental frequency, Hz
	Az     float64 // azimuth, degrees (-180..180, positive to the left)
	El     float64 // elevation, degrees (-90..90, positive up)
	Score  float64 // whitened harmonic comb score at f0 + 2*f0 + 3*f0
	Direct float64 // directness 0..1 at f0 and 2*f0 (±1 bin)
}

// DefaultTrackParams returns the tone tracker settings from SPEC.md 5.4 and
// NOTES.md, scaled to sampleRate: N = 8192 and 20 frames a second at 48 kHz,
// searching 700 to 2600 Hz with score >= 3.4 and directness >= 0.35.
func DefaultTrackParams(sampleRate int) TrackParams {
	return TrackParams{
		N:         NearestPow2(8192 * sampleRate / 48000),
		Hop:       int(math.Round(float64(sampleRate) / 20)),
		F0Lo:      700,
		F0Hi:      2600,
		Threshold: 3.4,
		MinDirect: 0.35,
	}
}

// Track follows one harmonic source across [p.From, p.To] using the whitened
// harmonic comb method from examples/python/track_tone.py (SPEC.md 5.4). It
// returns every frame whose score is at least p.Threshold and whose directness
// is at least p.MinDirect, in time order. Results are identical for any number
// of CPU workers.
func Track(ctx context.Context, r *Reader, l Layout, p TrackParams) ([]TrackRow, error) {
	all, err := trackFrames(ctx, r, l, p, 0)
	if err != nil {
		return nil, err
	}
	out := make([]TrackRow, 0, len(all))
	for _, row := range all {
		if row.Score >= p.Threshold && row.Direct >= p.MinDirect {
			out = append(out, row)
		}
	}
	return out, nil
}

// trackPlan holds the validated, resolved frame geometry and candidate bins for
// one Track call.
type trackPlan struct {
	r          *Reader
	bmap       bFormatMap
	sr         int
	n, hop     int
	pad        int
	nBins      int
	maxBin     int
	startFrame int
	nFrames    int
	cands      []int
	exclBin    []bool
	hann       []float64
	workers    int
}

func newTrackPlan(r *Reader, l Layout, p TrackParams, workers int) (*trackPlan, error) {
	info := r.Info()
	if info.Channels != 4 {
		return nil, fmt.Errorf("the file has %d channels: tone tracking needs 4 channels (A-format capsules or first-order B-format)", info.Channels)
	}
	bmap, err := l.bFormat()
	if err != nil {
		return nil, err
	}
	sr := info.SampleRate
	if err := p.check(sr); err != nil {
		return nil, err
	}
	if workers < 1 {
		workers = runtime.GOMAXPROCS(0)
	}
	startFrame, nFrames, err := trackFrameRange(info, p)
	if err != nil {
		return nil, err
	}
	cands, exclBin, maxBin, err := trackCandidates(sr, p)
	if err != nil {
		return nil, err
	}
	pad := max(1, 17*p.N/2048)
	return &trackPlan{
		r:          r,
		bmap:       bmap,
		sr:         sr,
		n:          p.N,
		hop:        p.Hop,
		pad:        pad,
		nBins:      p.N/2 + 1,
		maxBin:     maxBin,
		startFrame: startFrame,
		nFrames:    nFrames,
		cands:      cands,
		exclBin:    exclBin,
		hann:       Hann(p.N),
		workers:    workers,
	}, nil
}

// Validate checks that p is valid for a recording with format info without
// reading audio or holding a worker slot (Fable R7.9 S10).
func (p TrackParams) Validate(info Info) error {
	if err := p.check(info.SampleRate); err != nil {
		return err
	}
	if _, _, err := trackFrameRange(info, p); err != nil {
		return err
	}
	_, _, _, err := trackCandidates(info.SampleRate, p)
	return err
}

func (p TrackParams) check(sr int) error {
	switch {
	case p.N < 256 || p.N&(p.N-1) != 0:
		return fmt.Errorf("tracker FFT length %d: set a power of two of at least 256 (8192 at 48 kHz)", p.N)
	case p.Hop <= 0:
		return fmt.Errorf("tracker hop %d samples: set a positive hop (2400 at 48 kHz is 20 frames a second)", p.Hop)
	case !isFinite(p.F0Lo) || !isFinite(p.F0Hi) || p.F0Lo <= 0 || p.F0Hi <= p.F0Lo || 2*p.F0Hi >= float64(sr)/2:
		return fmt.Errorf("tracker f0 range %.0f to %.0f Hz: set 0 < f0_lo < f0_hi < %d Hz so 2*f0 stays below Nyquist",
			p.F0Lo, p.F0Hi, sr/4)
	case !isFinite(p.Threshold) || p.Threshold <= 0:
		return fmt.Errorf("tracker threshold %v: set a positive score (3.4 worked)", p.Threshold)
	case !isFinite(p.MinDirect) || p.MinDirect < 0 || p.MinDirect > 1:
		return fmt.Errorf("tracker minimum directness %v: set a value in [0, 1] (0.35 worked)", p.MinDirect)
	case !isFinite(p.From) || p.From < 0:
		return fmt.Errorf("tracker start time %v s: set 0 or more", p.From)
	case !isFinite(p.To) || p.To < 0:
		return fmt.Errorf("tracker end time %v s: set 0 (end of file) or a time after --from", p.To)
	case p.To > 0 && p.To <= p.From:
		return fmt.Errorf("tracker time range %.3g to %.3g s is empty: set --to greater than --from", p.From, p.To)
	}
	for _, ex := range p.Exclude {
		if !isFinite(ex.Lo) || !isFinite(ex.Hi) || ex.Lo < 0 || ex.Hi <= ex.Lo {
			return fmt.Errorf("tracker exclude range %.3g to %.3g Hz: set 0 <= lo < hi", ex.Lo, ex.Hi)
		}
	}
	return nil
}

func isFinite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func trackFrameRange(info Info, p TrackParams) (startFrame, nFrames int, err error) {
	sr := float64(info.SampleRate)
	dur := float64(info.Frames) / sr
	if p.From >= dur {
		return 0, 0, fmt.Errorf("tracker start %.2f s is at or past the end of the file (%.2f s)", p.From, dur)
	}
	endSample := info.Frames
	if p.To > 0 && p.To < dur {
		endSample = min(info.Frames, int64(p.To*sr))
	}
	startSample := min(info.Frames, int64(p.From*sr))
	startFrame = int(startSample / int64(p.Hop))
	if endSample-int64(startFrame)*int64(p.Hop) < int64(p.N) {
		return 0, 0, fmt.Errorf("time range %.2f to %.2f s is shorter than one tracker window (%.2f s)",
			p.From, float64(endSample)/sr, float64(p.N)/sr)
	}
	// Match track_tone.py's range(int(t0*sr/hop), int((t1*sr - N)/hop)),
	// keeping at least one frame when the range holds one full window.
	endFrame := int((endSample - int64(p.N)) / int64(p.Hop))
	if endFrame <= startFrame {
		endFrame = startFrame + 1
	}
	return startFrame, endFrame - startFrame, nil
}

func trackCandidates(sr int, p TrackParams) (cands []int, exclBin []bool, maxBin int, err error) {
	nBins := p.N/2 + 1
	exclBin = make([]bool, nBins)
	if len(p.Exclude) > 0 {
		for k := range nBins {
			f := float64(k) * float64(sr) / float64(p.N)
			for _, ex := range p.Exclude {
				if f >= ex.Lo && f <= ex.Hi {
					exclBin[k] = true
					break
				}
			}
		}
	}
	kLo := max(1, int(p.F0Lo*float64(p.N)/float64(sr)))
	kHi := int(p.F0Hi * float64(p.N) / float64(sr))
	if kHi <= kLo {
		return nil, nil, 0, fmt.Errorf("tracker f0 range %.0f to %.0f Hz contains no FFT bins at N=%d", p.F0Lo, p.F0Hi, p.N)
	}
	cands = make([]int, 0, kHi-kLo)
	for k := kLo; k < kHi; k++ {
		if !exclBin[k] {
			cands = append(cands, k)
		}
	}
	if len(cands) == 0 {
		return nil, nil, 0, fmt.Errorf("every candidate frequency in %.0f to %.0f Hz is excluded", p.F0Lo, p.F0Hi)
	}
	maxBin = min(3*(kHi-1), nBins-1)
	return cands, exclBin, maxBin, nil
}

// trackFrames runs the tracker on every frame in [p.From, p.To] and returns
// all frames unfiltered, in time order.
func trackFrames(ctx context.Context, r *Reader, l Layout, p TrackParams, workers int) ([]TrackRow, error) {
	tp, err := newTrackPlan(r, l, p, workers)
	if err != nil {
		return nil, err
	}
	const trackBlock = 50 // ~2.5 s per ReadFrames call
	nBlocks := (tp.nFrames + trackBlock - 1) / trackBlock
	out := make([]TrackRow, tp.nFrames)
	workers = min(tp.workers, nBlocks)
	st := make([]*trackWorker, workers)
	err = fanOut(ctx, workers, nBlocks, func(_ context.Context, w, b int) error {
		if st[w] == nil {
			st[w] = tp.newWorker(trackBlock)
		}
		lo := b * trackBlock
		hi := min(lo+trackBlock, tp.nFrames)
		return st[w].runBlock(lo, hi, out[lo:hi])
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// trackWorker holds one worker's scratch buffers so a block runs with zero
// per-frame allocations.
type trackWorker struct {
	tp     *trackPlan
	pcm    []float32
	buf    [4][]complex128
	w, x   []complex128
	y, z   []complex128
	logMag []float64
	wn     []float64
	win    []float64
}

func (tp *trackPlan) newWorker(maxFrames int) *trackWorker {
	tw := &trackWorker{
		tp:     tp,
		pcm:    make([]float32, ((maxFrames-1)*tp.hop+tp.n)*4),
		w:      make([]complex128, tp.nBins),
		x:      make([]complex128, tp.nBins),
		y:      make([]complex128, tp.nBins),
		z:      make([]complex128, tp.nBins),
		logMag: make([]float64, tp.nBins),
		wn:     make([]float64, tp.maxBin+1),
		win:    make([]float64, 2*tp.pad+1),
	}
	for c := range 4 {
		tw.buf[c] = make([]complex128, tp.n)
	}
	return tw
}

func (tw *trackWorker) runBlock(lo, hi int, dst []TrackRow) error {
	tp := tw.tp
	count := hi - lo
	need := (count-1)*tp.hop + tp.n
	pcm := tw.pcm[:need*4]
	startSample := int64(tp.startFrame+lo) * int64(tp.hop)
	if err := tp.r.ReadFrames(startSample, pcm); err != nil {
		return err
	}
	for i := range count {
		framePCM := pcm[i*tp.hop*4 : (i*tp.hop+tp.n)*4]
		row, err := tw.scoreFrame(tp.startFrame+lo+i, framePCM)
		if err != nil {
			return err
		}
		dst[i] = row
	}
	return nil
}

func (tw *trackWorker) scoreFrame(frameIdx int, pcm []float32) (TrackRow, error) {
	tp := tw.tp
	for c := range 4 {
		ch := tp.bmap.ch[c]
		b := tw.buf[c]
		for k := range tp.n {
			b[k] = complex(float64(pcm[k*4+ch])*tp.hann[k], 0)
		}
		if err := FFT(b); err != nil {
			return TrackRow{}, err
		}
	}
	const floor = 1e-9
	floorLog := math.Log(floor)
	for k := range tp.nBins {
		w, x, y, z := tp.bmap.toBComplex(tw.buf[0][k], tw.buf[1][k], tw.buf[2][k], tw.buf[3][k])
		tw.w[k] = w
		tw.x[k] = x
		tw.y[k] = y
		tw.z[k] = z
		mag := cmplx.Abs(w)
		if isFinite(mag) {
			tw.logMag[k] = math.Log(mag + floor)
		} else {
			tw.logMag[k] = floorLog
		}
	}
	tw.whiten()
	j, score := tw.bestCandidate()
	az, el, direct := tw.bearing(j)
	return TrackRow{
		T:      float64(frameIdx*tp.hop) / float64(tp.sr),
		F0:     float64(j) * float64(tp.sr) / float64(tp.n),
		Az:     az,
		El:     el,
		Score:  score,
		Direct: direct,
	}, nil
}

// whiten subtracts the edge-padded running median (width 2*pad+1) from log|W|
// into tw.wn[0..maxBin], zeroing excluded bins so excluded steady tones cannot
// leak into subharmonic candidates.
func (tw *trackWorker) whiten() {
	tp := tw.tp
	L := tw.logMag
	win := tw.win
	pad := tp.pad
	last := tp.nBins - 1
	for i := range len(win) {
		win[i] = L[clampIdx(i-pad, last)]
	}
	slices.Sort(win)
	tw.wn[0] = L[0] - win[pad]
	for k := 1; k <= tp.maxBin; k++ {
		out := L[clampIdx(k-1-pad, last)]
		in := L[clampIdx(k+pad, last)]
		if out != in {
			replaceSorted(win, out, in)
		}
		tw.wn[k] = L[k] - win[pad]
	}
	for k := 0; k <= tp.maxBin; k++ {
		if tp.exclBin[k] {
			tw.wn[k] = 0
		}
	}
}

func clampIdx(i, last int) int {
	if i < 0 {
		return 0
	}
	if i > last {
		return last
	}
	return i
}

// replaceSorted removes one copy of out from the ascending slice s and inserts
// in, preserving sorted order in one shift.
func replaceSorted(s []float64, out, in float64) {
	rm := sort.SearchFloat64s(s, out)
	if in > out {
		ins := rm + sort.SearchFloat64s(s[rm+1:], in)
		copy(s[rm:ins], s[rm+1:ins+1])
		s[ins] = in
		return
	}
	ins := sort.SearchFloat64s(s[:rm], in)
	copy(s[ins+1:rm+1], s[ins:rm])
	s[ins] = in
}

func (tw *trackWorker) bestCandidate() (bestK int, bestScore float64) {
	tp := tw.tp
	wn := tw.wn
	last := tp.maxBin
	bestK = tp.cands[0]
	bestScore = math.Inf(-1)
	for _, k := range tp.cands {
		sc := wn[k] + wn[2*k] + wn[min(3*k, last)]
		if sc > bestScore {
			bestScore = sc
			bestK = k
		}
	}
	return bestK, bestScore
}

// bearing computes the active intensity direction and directness summed over
// f0 and 2*f0, plus one bin on each side (6 bins total).
func (tw *trackWorker) bearing(j int) (az, el, direct float64) {
	ks := [6]int{j - 1, j, j + 1, 2*j - 1, 2 * j, 2*j + 1}
	var ix, iy, iz, e float64
	for _, k := range ks {
		w, x, y, z := tw.w[k], tw.x[k], tw.y[k], tw.z[k]
		wc := cmplx.Conj(w)
		ix += real(wc * x)
		iy += real(wc * y)
		iz += real(wc * z)
		e += 0.5 * (abs2(w) + abs2(x) + abs2(y) + abs2(z))
	}
	nrm := math.Sqrt(ix*ix + iy*iy + iz*iz)
	az = math.Atan2(iy, ix) * 180 / math.Pi
	sinEl := iz / max(nrm, 1e-12)
	sinEl = max(-1, min(1, sinEl))
	el = math.Asin(sinEl) * 180 / math.Pi
	direct = nrm / max(e, 1e-12)
	return az, el, direct
}

func abs2(c complex128) float64 {
	return real(c)*real(c) + imag(c)*imag(c)
}
