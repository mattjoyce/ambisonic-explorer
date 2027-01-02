package ambi

import (
	"errors"
	"fmt"
	"math"
	"sort"
)

// LiveParams configure the real-time streaming DOA and spectrogram processor.
type LiveParams struct {
	SampleRate   int
	N            int     // FFT length (power of two; default 2048 at 44.1/48 kHz)
	Hop          int     // samples between live frames (default sr/20 = 20 fps)
	FLo, FHi     float64 // analysed frequency band in Hz
	SNRdB        float64 // minimum bin SNR above rolling background median
	MinDirect    float64 // minimum directness in (0, 1]
	TopPerFrame  int     // maximum kept points per frame
	SmoothFrames int     // causal running mean length in frames (1..3, default 2)
	BgWindowS    float64 // causal rolling background median window in seconds (default 6 s)
	SpecBins     int     // spectrogram vertical bins covering 0..min(SpecMaxHz, sr/2)
}

// DefaultLiveParams returns responsive real-time defaults tuned for indoor and
// outdoor live listening on a 4-channel first-order ambisonic mic.
func DefaultLiveParams(sampleRate int) LiveParams {
	if sampleRate <= 0 {
		sampleRate = 48000
	}
	n := clampInt(NearestPow2(2048*sampleRate/48000), 512, 4096)
	hop := max(256, sampleRate/20)
	fHi := min(SpecMaxHz, float64(sampleRate)/2)
	return LiveParams{
		SampleRate:   sampleRate,
		N:            n,
		Hop:          hop,
		FLo:          250,
		FHi:          fHi,
		SNRdB:        4.0,
		MinDirect:    0.40,
		TopPerFrame:  12,
		SmoothFrames: 2,
		BgWindowS:    6.0,
		SpecBins:     128,
	}
}

// Validate checks that LiveParams are self-consistent.
func (p LiveParams) Validate() error {
	switch {
	case p.SampleRate <= 0:
		return fmt.Errorf("live sample rate %d must be positive", p.SampleRate)
	case p.N <= 0 || p.N&(p.N-1) != 0:
		return fmt.Errorf("live FFT size %d must be a power of two", p.N)
	case p.Hop <= 0 || p.Hop > p.N*4:
		return fmt.Errorf("live hop %d is out of range for FFT size %d", p.Hop, p.N)
	case !(p.FLo >= 0 && p.FHi > p.FLo && p.FHi <= float64(p.SampleRate)/2):
		return fmt.Errorf("live band %.0f..%.0f Hz is outside 0..%d Hz", p.FLo, p.FHi, p.SampleRate/2)
	case math.IsNaN(p.SNRdB) || math.IsInf(p.SNRdB, 0) || p.SNRdB < 0:
		return fmt.Errorf("live SNR %.2f dB must be >= 0", p.SNRdB)
	case math.IsNaN(p.MinDirect) || math.IsInf(p.MinDirect, 0) || p.MinDirect <= 0 || p.MinDirect > 1:
		return fmt.Errorf("live min directness %.2f must be in (0, 1]", p.MinDirect)
	case p.TopPerFrame < 1 || p.TopPerFrame > 128:
		return fmt.Errorf("live top_per_frame %d must be in [1, 128]", p.TopPerFrame)
	case p.SmoothFrames < 1 || p.SmoothFrames > 3:
		return fmt.Errorf("live smooth_frames %d must be in [1, 3]", p.SmoothFrames)
	case math.IsNaN(p.BgWindowS) || math.IsInf(p.BgWindowS, 0) || p.BgWindowS < 0.5 || p.BgWindowS > 60:
		return fmt.Errorf("live bg_window_s %.2f must be in [0.5, 60]", p.BgWindowS)
	case p.SpecBins < 16 || p.SpecBins > 512:
		return fmt.Errorf("live spec_bins %d must be in [16, 512]", p.SpecBins)
	}
	return nil
}

// LiveFrame is one real-time analysis step emitted by LiveProcessor.
type LiveFrame struct {
	Seq      uint64     // 1-based monotonic frame counter
	TimeS    float64    // elapsed seconds at the centre of this FFT window
	Points   []Point    // kept directional points for this frame
	Dominant *Point     // strongest point in this frame, or nil when none
	Spec     []uint8    // 0..255 spectrogram magnitudes from maxHz (index 0) down to 0 Hz
	RMSDB    [4]float32 // per-input-channel RMS level in dBFS over the hop
	PeakDB   [4]float32 // per-input-channel peak level in dBFS over the hop
}

// LiveProcessor computes causal real-time DOA points, rolling background
// medians, spectrogram columns, and channel meters from a continuous 4-channel
// interleaved float32 PCM stream. Not concurrency-safe; call from one goroutine.
type LiveProcessor struct {
	p      LiveParams
	layout Layout
	bmap   bFormatMap
	sr     float64
	k0     int
	nb     int
	maxHz  float64

	win     []float64
	fftBuf  [4][]complex128
	specMap []binRange
	norm    float64

	// Circular sample ring holding the latest N 4-channel frames plus pending hop.
	ring      []float32 // length N * 4
	ringPos   int       // next write frame index in [0, N)
	totalIn   int64     // total input frames pushed
	sinceHop  int       // frames pushed since last emitted frame
	seq       uint64
	hopRMS    [4]float64
	hopPeak   [4]float32
	hopSample int

	// Causal intensity smoothing ring (SmoothFrames rows x nb bins).
	raw       grid
	sm        grid
	smoothCnt int
	smoothRow int

	// Causal rolling background median per bin (slidingHist over bgFrames).
	bgFrames int
	bgRing   []uint16 // bgFrames * nb
	bgPos    int
	bgFilled int
	hists    []slidingHist
	histPow  []float32
	med      []float32
}

// NewLiveProcessor builds a LiveProcessor for layout and params.
func NewLiveProcessor(layout Layout, p LiveParams) (*LiveProcessor, error) {
	bmap, err := layout.bFormat()
	if err != nil {
		return nil, err
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	sr := float64(p.SampleRate)
	k0 := int(p.FLo * float64(p.N) / sr)
	nb := int(p.FHi*float64(p.N)/sr) - k0
	if nb < 1 {
		return nil, fmt.Errorf("live band %.0f..%.0f Hz is narrower than one FFT bin", p.FLo, p.FHi)
	}
	bgFrames := max(3, int(math.Round(p.BgWindowS*sr/float64(p.Hop))))
	maxHz := min(SpecMaxHz, sr/2)

	lp := &LiveProcessor{
		p:        p,
		layout:   layout,
		bmap:     bmap,
		sr:       sr,
		k0:       k0,
		nb:       nb,
		maxHz:    maxHz,
		win:      Hann(p.N),
		specMap:  specRowBinMap(p.SpecBins, p.N, sr, maxHz),
		norm:     float64(p.N) * float64(p.N),
		ring:     make([]float32, p.N*4),
		raw:      newGrid(p.SmoothFrames, nb),
		sm:       newGrid(1, nb),
		bgFrames: bgFrames,
		bgRing:   make([]uint16, bgFrames*nb),
		hists:    make([]slidingHist, nb),
		histPow:  newHistPowers(),
		med:      make([]float32, nb),
	}
	for ch := range 4 {
		lp.fftBuf[ch] = make([]complex128, p.N)
	}
	return lp, nil
}

// Params returns the processor's effective parameters.
func (lp *LiveProcessor) Params() LiveParams { return lp.p }

// MaxHz returns the upper frequency edge of emitted spectrogram columns.
func (lp *LiveProcessor) MaxHz() float64 { return lp.maxHz }

// NominalDelayMS returns the deterministic DSP analysis group delay in
// milliseconds (one hop accumulation + half Hann window + causal intensity
// smoothing group delay). It excludes external OS/USB capture and transport.
func (lp *LiveProcessor) NominalDelayMS() float64 {
	if lp.sr <= 0 {
		return 0
	}
	samples := float64(lp.p.Hop) + float64(lp.p.N)/2.0 + float64(max(0, lp.p.SmoothFrames-1))*float64(lp.p.Hop)/2.0
	return samples * 1000.0 / lp.sr
}

// SetLayout switches the input channel layout (for example A-format to AmbiX)
// without stopping the stream, resetting the short intensity smoothing ring.
func (lp *LiveProcessor) SetLayout(layout Layout) error {
	bmap, err := layout.bFormat()
	if err != nil {
		return err
	}
	lp.layout = layout
	lp.bmap = bmap
	lp.smoothCnt = 0
	lp.smoothRow = 0
	lp.bgPos = 0
	lp.bgFilled = 0
	for i := range lp.hists {
		lp.hists[i].reset()
	}
	return nil
}

// SetThresholds updates the live SNR (dB) and directness cutoffs on the fly.
func (lp *LiveProcessor) SetThresholds(snrDB, minDirect float64) error {
	if math.IsNaN(snrDB) || math.IsInf(snrDB, 0) || snrDB < 0 {
		return fmt.Errorf("snr_db %.2f must be >= 0", snrDB)
	}
	if math.IsNaN(minDirect) || math.IsInf(minDirect, 0) || minDirect <= 0 || minDirect > 1 {
		return fmt.Errorf("min_direct %.2f must be in (0, 1]", minDirect)
	}
	lp.p.SNRdB = snrDB
	lp.p.MinDirect = minDirect
	return nil
}

// Push feeds interleaved 4-channel float32 PCM samples and returns any complete
// LiveFrames produced during this block.
func (lp *LiveProcessor) Push(interleaved []float32) ([]LiveFrame, error) {
	if len(interleaved)%4 != 0 {
		return nil, fmt.Errorf("live PCM buffer length %d is not a multiple of 4 channels", len(interleaved))
	}
	frames := len(interleaved) / 4
	if frames == 0 {
		return nil, nil
	}
	var out []LiveFrame
	for i := range frames {
		base := i * 4
		ringOff := lp.ringPos * 4
		for ch := range 4 {
			v := interleaved[base+ch]
			if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
				v = 0
			}
			lp.ring[ringOff+ch] = v
			av := float32(math.Abs(float64(v)))
			if av > lp.hopPeak[ch] {
				lp.hopPeak[ch] = av
			}
			lp.hopRMS[ch] += float64(v) * float64(v)
		}
		lp.ringPos++
		if lp.ringPos == lp.p.N {
			lp.ringPos = 0
		}
		lp.totalIn++
		lp.sinceHop++
		lp.hopSample++

		if lp.totalIn >= int64(lp.p.N) && lp.sinceHop >= lp.p.Hop {
			lp.sinceHop -= lp.p.Hop
			out = append(out, lp.emitFrame())
		}
	}
	return out, nil
}

func (lp *LiveProcessor) emitFrame() LiveFrame {
	lp.seq++
	specCh := lp.windowFFT()
	lp.updateSmoothAndMedian(&specCh)

	tCenter := (float64(lp.totalIn) - float64(lp.p.N)/2) / lp.sr
	if tCenter < 0 {
		tCenter = 0
	}
	pts := lp.pickPoints(tCenter)
	var dom *Point
	if len(pts) > 0 {
		best := pts[0]
		dom = &best
	}
	specCol := lp.computeSpecColumn(&specCh)
	rmsDB, peakDB := lp.sampleHopMeters()

	return LiveFrame{
		Seq:      lp.seq,
		TimeS:    tCenter,
		Points:   pts,
		Dominant: dom,
		Spec:     specCol,
		RMSDB:    rmsDB,
		PeakDB:   peakDB,
	}
}

func (lp *LiveProcessor) windowFFT() [4][]complex128 {
	n := lp.p.N
	for i := range n {
		src := (lp.ringPos + i) % n
		w := lp.win[i]
		off := src * 4
		for ch := range 4 {
			lp.fftBuf[ch][i] = complex(float64(lp.ring[off+ch])*w, 0)
		}
	}
	for ch := range 4 {
		_ = FFT(lp.fftBuf[ch])
	}
	k := lp.bmap.ch
	return [4][]complex128{lp.fftBuf[k[0]], lp.fftBuf[k[1]], lp.fftBuf[k[2]], lp.fftBuf[k[3]]}
}

func (lp *LiveProcessor) updateSmoothAndMedian(specCh *[4][]complex128) {
	row := lp.smoothRow
	o := row * lp.nb
	bgOff := lp.bgPos * lp.nb
	evict := lp.bgFilled >= lp.bgFrames

	for b := range lp.nb {
		ix, iy, iz, pw, en := lp.bmap.intensityBin(specCh, lp.k0+b)
		lp.raw.ix[o+b] = ix
		lp.raw.iy[o+b] = iy
		lp.raw.iz[o+b] = iz
		lp.raw.pw[o+b] = pw
		lp.raw.en[o+b] = en

		bk := histBucket(pw)
		if evict {
			lp.hists[b].remove(lp.bgRing[bgOff+b])
		}
		lp.bgRing[bgOff+b] = bk
		lp.hists[b].add(bk)
		lp.med[b] = lp.hists[b].median(lp.histPow)
	}

	if lp.bgFilled < lp.bgFrames {
		lp.bgFilled++
	}
	lp.bgPos = (lp.bgPos + 1) % lp.bgFrames

	if lp.smoothCnt < lp.p.SmoothFrames {
		lp.smoothCnt++
	}
	lp.smoothRow = (lp.smoothRow + 1) % lp.p.SmoothFrames

	invCnt := float32(1.0 / float64(lp.smoothCnt))
	for b := range lp.nb {
		var six, siy, siz, sen, spw float32
		for r := range lp.smoothCnt {
			ro := r * lp.nb
			six += lp.raw.ix[ro+b]
			siy += lp.raw.iy[ro+b]
			siz += lp.raw.iz[ro+b]
			sen += lp.raw.en[ro+b]
			spw += lp.raw.pw[ro+b]
		}
		lp.sm.ix[b] = six * invCnt
		lp.sm.iy[b] = siy * invCnt
		lp.sm.iz[b] = siz * invCnt
		lp.sm.en[b] = sen * invCnt
		lp.sm.pw[b] = spw * invCnt
	}
}

func (lp *LiveProcessor) sampleHopMeters() (rmsDB, peakDB [4]float32) {
	denom := float64(max(1, lp.hopSample))
	for ch := range 4 {
		rms := math.Sqrt(lp.hopRMS[ch] / denom)
		rmsDB[ch] = float32(levelDBFS(rms))
		peakDB[ch] = float32(levelDBFS(float64(lp.hopPeak[ch])))
		lp.hopRMS[ch] = 0
		lp.hopPeak[ch] = 0
	}
	lp.hopSample = 0
	return rmsDB, peakDB
}

func levelDBFS(amp float64) float64 {
	if amp <= 1e-6 {
		return -120.0
	}
	db := 20.0 * math.Log10(amp)
	if db < -120.0 {
		return -120.0
	}
	if db > 0.0 {
		return 0.0
	}
	return db
}

func (lp *LiveProcessor) pickPoints(tCenter float64) []Point {
	var cs []cand
	for b := range lp.nb {
		in := lp.sm.intensity(b)
		direct := in / math.Max(float64(lp.sm.en[b]), 1e-30)
		snr := 10 * math.Log10(math.Max(float64(lp.sm.pw[b]), 1e-30)/math.Max(float64(lp.med[b]), 1e-30))
		if snr > lp.p.SNRdB && direct > lp.p.MinDirect {
			cs = append(cs, cand{b, 10 * math.Log10(math.Max(float64(lp.sm.pw[b]), 1e-30))})
		}
	}
	if len(cs) == 0 {
		return nil
	}
	sort.Slice(cs, func(i, j int) bool { return cs[i].lvl > cs[j].lvl })
	if len(cs) > lp.p.TopPerFrame {
		cs = cs[:lp.p.TopPerFrame]
	}
	pts := make([]Point, 0, len(cs))
	for _, c := range cs {
		b := c.b
		in := lp.sm.intensity(b)
		if in == 0 {
			continue
		}
		pts = append(pts, Point{
			T:       tCenter,
			Freq:    float32(float64(lp.k0+b) * lp.sr / float64(lp.p.N)),
			X:       float32(float64(lp.sm.ix[b]) / in),
			Y:       float32(float64(lp.sm.iy[b]) / in),
			Z:       float32(float64(lp.sm.iz[b]) / in),
			LevelDB: float32(c.lvl),
			SNRdB:   float32(10 * math.Log10(math.Max(float64(lp.sm.pw[b]), 1e-30)/math.Max(float64(lp.med[b]), 1e-30))),
			Direct:  float32(in / math.Max(float64(lp.sm.en[b]), 1e-30)),
		})
	}
	return pts
}

func (lp *LiveProcessor) computeSpecColumn(specCh *[4][]complex128) []uint8 {
	col := make([]uint8, len(lp.specMap))
	const minDB = -95.0
	const invSpan = 1.0 / 75.0 // -95 dB .. -20 dB
	for y, br := range lp.specMap {
		maxP := 0.0
		for k := br.lo; k <= br.hi; k++ {
			w, _, _, _ := lp.bmap.toBComplex(specCh[0][k], specCh[1][k], specCh[2][k], specCh[3][k])
			// Internal W = 2*p, so p = W/2 matches spec.go's W/2 pressure scaling.
			re, im := real(w)*0.5, imag(w)*0.5
			p := re*re + im*im
			if p > maxP {
				maxP = p
			}
		}
		db := 10.0 * math.Log10(maxP/lp.norm+specFloorEps)
		u := (db - minDB) * invSpan
		switch {
		case math.IsNaN(u) || u <= 0:
			col[y] = 0
		case u >= 1:
			col[y] = 255
		default:
			col[y] = uint8(math.Round(u * 255))
		}
	}
	return col
}

// LiveBeamConfig selects real-time listening beam parameters.
type LiveBeamConfig struct {
	Mode          RenderMode
	Az            float64
	El            float64
	Pattern       float64
	SwapFrontBack bool
	HighpassHz    float64
	AutoGain      bool
	GainDB        float64
}

// DefaultLiveBeamConfig returns cardioid front-facing defaults with a gentle
// 150 Hz high-pass and auto-gain.
func DefaultLiveBeamConfig() LiveBeamConfig {
	return LiveBeamConfig{
		Mode:       RenderBeam,
		Az:         0,
		El:         0,
		Pattern:    0.5,
		HighpassHz: 150,
		AutoGain:   true,
		GainDB:     12,
	}
}

// Validate checks LiveBeamConfig bounds.
func (c LiveBeamConfig) Validate(sampleRate int) error {
	switch c.Mode {
	case RenderOmni, RenderStereoWide, RenderStereoNarrow, RenderBeam:
	default:
		return fmt.Errorf("unknown live audio mode %q", c.Mode)
	}
	if math.IsNaN(c.Az) || math.IsInf(c.Az, 0) || math.IsNaN(c.El) || math.IsInf(c.El, 0) || c.El < -90 || c.El > 90 {
		return errors.New("beam azimuth/elevation out of range")
	}
	if math.IsNaN(c.Pattern) || math.IsInf(c.Pattern, 0) || c.Pattern < 0.25 || c.Pattern > 1.0 {
		return fmt.Errorf("beam pattern %.2f must be in [0.25, 1.0]", c.Pattern)
	}
	nyq := float64(sampleRate) / 2
	if math.IsNaN(c.HighpassHz) || math.IsInf(c.HighpassHz, 0) || c.HighpassHz < 0 || c.HighpassHz >= nyq*0.8 {
		return fmt.Errorf("highpass %.1f Hz out of range", c.HighpassHz)
	}
	if math.IsNaN(c.GainDB) || math.IsInf(c.GainDB, 0) || c.GainDB < -40 || c.GainDB > 60 {
		return fmt.Errorf("gain %.1f dB must be in [-40, 60]", c.GainDB)
	}
	return nil
}

// biquad is a Direct Form II Transposed 2nd-order filter for zero-latency live HPF.
type biquad struct {
	b0, b1, b2, a1, a2 float64
	z1, z2             float64
	enabled            bool
}

func (f *biquad) configureHighpass(sr, cutoffHz float64) {
	if cutoffHz < 20 || sr <= 0 || cutoffHz >= sr*0.45 {
		f.enabled = false
		f.z1, f.z2 = 0, 0
		return
	}
	w0 := 2 * math.Pi * cutoffHz / sr
	cosw := math.Cos(w0)
	sinw := math.Sin(w0)
	alpha := sinw / math.Sqrt2 // Butterworth Q = 1/sqrt(2)
	a0 := 1 + alpha
	f.b0 = ((1 + cosw) / 2) / a0
	f.b1 = (-(1 + cosw)) / a0
	f.b2 = ((1 + cosw) / 2) / a0
	f.a1 = (-2 * cosw) / a0
	f.a2 = (1 - alpha) / a0
	f.enabled = true
}

func (f *biquad) process(x float64) float64 {
	if !f.enabled {
		return x
	}
	y := f.b0*x + f.z1
	f.z1 = f.b1*x - f.a1*y + f.z2
	f.z2 = f.b2*x - f.a2*y
	return y
}

// LiveBeamRenderer renders real-time 16-bit PCM mono/stereo audio continuously
// from 4-channel interleaved float32 frames with zero block-boundary clicks.
type LiveBeamRenderer struct {
	sr     int
	bmap   bFormatMap
	cfg    LiveBeamConfig
	hpf    [2]biquad
	envRMS float64
	gainDB float64
}

// NewLiveBeamRenderer constructs a streaming beam renderer.
func NewLiveBeamRenderer(sampleRate int, layout Layout, cfg LiveBeamConfig) (*LiveBeamRenderer, error) {
	bmap, err := layout.bFormat()
	if err != nil {
		return nil, err
	}
	if sampleRate <= 0 {
		return nil, fmt.Errorf("sample rate %d must be positive", sampleRate)
	}
	if err := cfg.Validate(sampleRate); err != nil {
		return nil, err
	}
	r := &LiveBeamRenderer{
		sr:     sampleRate,
		bmap:   bmap,
		cfg:    cfg,
		envRMS: 0.05,
		gainDB: cfg.GainDB,
	}
	r.hpf[0].configureHighpass(float64(sampleRate), cfg.HighpassHz)
	r.hpf[1].configureHighpass(float64(sampleRate), cfg.HighpassHz)
	return r, nil
}

// SetLayout updates the input capsule layout.
func (r *LiveBeamRenderer) SetLayout(layout Layout) error {
	bmap, err := layout.bFormat()
	if err != nil {
		return err
	}
	r.bmap = bmap
	return nil
}

// SetConfig updates beam steering / mode / gain / HPF live.
func (r *LiveBeamRenderer) SetConfig(cfg LiveBeamConfig) error {
	if err := cfg.Validate(r.sr); err != nil {
		return err
	}
	if cfg.HighpassHz != r.cfg.HighpassHz {
		r.hpf[0].configureHighpass(float64(r.sr), cfg.HighpassHz)
		r.hpf[1].configureHighpass(float64(r.sr), cfg.HighpassHz)
	}
	r.cfg = cfg
	return nil
}

// Channels returns 2 for stereo modes and 1 for omni/beam.
func (r *LiveBeamRenderer) Channels() int {
	if r.cfg.Mode == RenderStereoWide || r.cfg.Mode == RenderStereoNarrow {
		return 2
	}
	return 1
}

// AppliedGainDB returns the most recent gain applied in dB.
func (r *LiveBeamRenderer) AppliedGainDB() float64 { return r.gainDB }

// RenderBlock renders interleaved 4-channel float32 samples into 16-bit PCM
// (always stereo 2-channel interleaved so browser WebAudio playback never has
// to change channel count when switching between Beam/Omni and Stereo!).
func (r *LiveBeamRenderer) RenderBlock(interleaved4ch []float32) []int16 {
	frames := len(interleaved4ch) / 4
	if frames == 0 {
		return nil
	}
	outL, outR, sumSq := r.mixAndFilter(interleaved4ch, frames)
	gainLin := r.resolveBlockGain(math.Sqrt(sumSq / float64(frames)))

	const ceil = 0.8912509381337456 // -1 dBFS
	pcm := make([]int16, frames*2)
	for i := range frames {
		pcm[i*2] = floatToPCM16(softClip(outL[i]*gainLin, ceil))
		pcm[i*2+1] = floatToPCM16(softClip(outR[i]*gainLin, ceil))
	}
	return pcm
}

func (r *LiveBeamRenderer) mixAndFilter(interleaved4ch []float32, frames int) (outL, outR []float64, sumSq float64) {
	outL = make([]float64, frames)
	outR = make([]float64, frames)

	// The beam's azimuth is always relative to the mic's front, swapped or
	// not: the page sends the mic-frame bearing of the dot that was clicked,
	// as file mode does. Swap only turns the stereo image around, so a sound
	// drawn on the right is heard on the right.
	az := r.cfg.Az
	swapSign := float32(1)
	if r.cfg.SwapFrontBack {
		swapSign = -1
	}
	stereoHalf := 90.0
	if r.cfg.Mode == RenderStereoNarrow {
		stereoHalf = 45.0
	}

	k := r.bmap.ch
	for i := range frames {
		base := i * 4
		w, x, y, z := r.bmap.toB32(
			interleaved4ch[base+k[0]],
			interleaved4ch[base+k[1]],
			interleaved4ch[base+k[2]],
			interleaved4ch[base+k[3]],
		)
		if math.IsNaN(float64(w)) || math.IsInf(float64(w), 0) {
			w, x, y, z = 0, 0, 0, 0
		}
		var l, ri float64
		switch r.cfg.Mode {
		case RenderOmni:
			v := float64(w) * 0.5
			l, ri = v, v
		case RenderStereoWide, RenderStereoNarrow:
			lx, ly := x*swapSign, y*swapSign
			l = float64(Beam(w, lx, ly, z, +stereoHalf, 0, 0.5))
			ri = float64(Beam(w, lx, ly, z, -stereoHalf, 0, 0.5))
		default:
			v := float64(Beam(w, x, y, z, az, r.cfg.El, r.cfg.Pattern))
			l, ri = v, v
		}
		l = r.hpf[0].process(l)
		ri = r.hpf[1].process(ri)
		outL[i] = l
		outR[i] = ri
		sumSq += 0.5 * (l*l + ri*ri)
	}
	return outL, outR, sumSq
}

func (r *LiveBeamRenderer) resolveBlockGain(blkRMS float64) float64 {
	if !r.cfg.AutoGain {
		r.gainDB = r.cfg.GainDB
		return math.Pow(10, r.cfg.GainDB/20.0)
	}
	if blkRMS > r.envRMS {
		r.envRMS = 0.7*r.envRMS + 0.3*blkRMS
	} else {
		r.envRMS = 0.96*r.envRMS + 0.04*blkRMS
	}
	const target = 0.18 // ~ -15 dBFS comfortable monitoring RMS
	db := 20.0 * math.Log10(target/math.Max(r.envRMS, 1e-4))
	db = min(max(db, 0), 36)
	r.gainDB = db
	return math.Pow(10, db/20.0)
}

func softClip(v, ceil float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	if math.Abs(v) <= ceil*0.8 {
		return v
	}
	return ceil * math.Tanh(v/ceil)
}

func floatToPCM16(v float64) int16 {
	s := math.Round(v * 32767.0)
	if s > 32767 {
		return 32767
	}
	if s < -32768 {
		return -32768
	}
	return int16(s)
}
