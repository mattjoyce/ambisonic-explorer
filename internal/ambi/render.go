package ambi

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
)

// RenderMode selects how the four ambisonic channels are mixed for listening
// (SPEC.md 5.6).
type RenderMode string

const (
	// RenderOmni renders W/2 (mono omnidirectional).
	RenderOmni RenderMode = "omni"
	// RenderStereoWide renders two virtual cardioids at azimuth +90° (left) and -90° (right).
	RenderStereoWide RenderMode = "stereo-wide"
	// RenderStereoNarrow renders two virtual cardioids at azimuth +45° (left) and -45° (right).
	RenderStereoNarrow RenderMode = "stereo-narrow"
	// RenderBeam renders one steered first-order virtual microphone at (Az, El) with Pattern.
	RenderBeam RenderMode = "beam"
)

// ParseRenderMode parses a CLI or HTTP mode name ("omni", "stereo",
// "stereo-wide", "stereo-narrow", "beam").
func ParseRenderMode(s string) (RenderMode, error) {
	switch s {
	case "omni":
		return RenderOmni, nil
	case "stereo", "stereo-wide":
		return RenderStereoWide, nil
	case "stereo-narrow":
		return RenderStereoNarrow, nil
	case "beam":
		return RenderBeam, nil
	default:
		return "", fmt.Errorf("render mode %q: use omni, stereo, stereo-wide, stereo-narrow or beam", s)
	}
}

// RenderParams configure one audio render (SPEC.md 5.6).
type RenderParams struct {
	From     float64    // start time in seconds from the start of the file
	Duration float64    // duration in seconds; 0 renders to the end of the file
	Mode     RenderMode // omni, stereo-wide, stereo-narrow or beam
	Az       float64    // beam azimuth in degrees (positive left); used for RenderBeam
	El       float64    // beam elevation in degrees (positive up); used for RenderBeam
	Pattern  float64    // beam pattern in [0.25, 1.0]: 0.25 hypercardioid, 0.5 cardioid, 1.0 omni

	HighpassHz float64 // high-pass cutoff in Hz (default 150; 0 disables unless BandLoHz > 0)
	BandLoHz   float64 // optional band-pass low cutoff in Hz (0 = none)
	BandHiHz   float64 // optional band-pass high cutoff in Hz (0 = none)

	AutoGain           bool    // if true, estimate gain from the file (bins < 150 Hz excluded)
	AutoGainPercentile float64 // percentile in (0, 100], default 99.9
	GainDB             float64 // explicit gain in dB when AutoGain is false
	LimitDBFS          float64 // soft-limiter ceiling in dBFS (<= 0, default -1)
}

// DefaultRenderParams returns the listening defaults from SPEC.md 5.6 and
// internal/config/defaults.yaml.
func DefaultRenderParams() RenderParams {
	return RenderParams{
		Mode:               RenderBeam,
		Pattern:            0.5,
		HighpassHz:         150,
		AutoGain:           true,
		AutoGainPercentile: 99.9,
		LimitDBFS:          -1,
	}
}

// RenderedAudio is 16-bit PCM output from Render, ready to encode as WAV or
// inspect in tests.
type RenderedAudio struct {
	Samples    []int16 // interleaved 16-bit signed PCM (len == Frames * Channels)
	SampleRate int
	Channels   int
	Frames     int
	GainDB     float64 // gain applied before the limiter, in dB
	PeakDBFS   float64 // peak output amplitude in dBFS (-Inf for silence)
	Limited    int     // number of samples compressed by the soft limiter
}

// WAV encodes a as a standard 16-bit little-endian PCM RIFF/WAVE file.
func (a RenderedAudio) WAV() []byte {
	dataBytes := len(a.Samples) * 2
	buf := make([]byte, 44+dataBytes)
	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], uint32(36+dataBytes)) //nolint:gosec // G115: rendered WAV fits well inside 4 GB RIFF limit
	copy(buf[8:12], "WAVE")
	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16)
	binary.LittleEndian.PutUint16(buf[20:22], 1)                                 // PCM
	binary.LittleEndian.PutUint16(buf[22:24], uint16(a.Channels))                //nolint:gosec // G115: Channels is 1 or 2
	binary.LittleEndian.PutUint32(buf[24:28], uint32(a.SampleRate))              //nolint:gosec // G115: SampleRate is positive
	binary.LittleEndian.PutUint32(buf[28:32], uint32(a.SampleRate*a.Channels*2)) //nolint:gosec // G115: byte rate fits uint32
	binary.LittleEndian.PutUint16(buf[32:34], uint16(a.Channels*2))              //nolint:gosec // G115: block align is 2 or 4
	binary.LittleEndian.PutUint16(buf[34:36], 16)                                // bits per sample
	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], uint32(dataBytes)) //nolint:gosec // G115: dataBytes checked above
	for i, s := range a.Samples {
		binary.LittleEndian.PutUint16(buf[44+i*2:46+i*2], uint16(s)) //nolint:gosec // G115: lossless int16 bit pattern for PCM
	}
	return buf
}

// WriteWAV16 writes a to path atomically via a temporary file in the same
// directory so a failed or interrupted write leaves any previous file intact.
func WriteWAV16(path string, a RenderedAudio) error {
	if a.SampleRate <= 0 || (a.Channels != 1 && a.Channels != 2) {
		return fmt.Errorf("cannot write WAV: invalid format %d Hz, %d channels", a.SampleRate, a.Channels)
	}
	if int64(len(a.Samples))*2+36 > math.MaxUint32 {
		return errors.New("rendered audio exceeds 4 GB RIFF WAV limit: render a shorter range")
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp*")
	if err != nil {
		return fmt.Errorf("create WAV temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpPath) }
	if _, err := tmp.Write(a.WAV()); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		cleanup()
		return fmt.Errorf("save WAV %s: %w", path, err)
	}
	return nil
}

// Overlap-save linear-phase FIR parameters.
// firHalf = 1024 gives a 2049-tap (42.7 ms at 48 kHz) Blackman-windowed sinc
// filter (~74 dB stopband, zero phase delay). Anchoring blocks to multiples of
// firStep guarantees that adjacent renders [a, b) and [b, c) execute the exact
// same FFT blocks and join bit-for-bit with [a, c).
const (
	firHalf = 1024
	firTaps = 2*firHalf + 1
	firFFT  = 8192
	firStep = firFFT - (firTaps - 1) // 6144 samples per block
)

// AutoGainMinHighpassHz is the floor below which handling noise and wind live
// and are always kept out of auto-gain (GOTCHAS.md 22).
const AutoGainMinHighpassHz = 150.0

// AutoGainParams control per-file listening gain estimation.
type AutoGainParams struct {
	HighpassHz float64 // high-pass cutoff in Hz; clamped to at least 150 Hz for auto-gain
	Percentile float64 // amplitude percentile in (0, 100], default 99.9
	LimitDBFS  float64 // target ceiling in dBFS (<= 0, default -1)
}

// EstimateAutoGain samples up to 24 evenly spaced 1-second windows across r,
// filters omni W/2 with at least a 150 Hz high-pass (GOTCHAS.md 22), and
// returns the gain in dB that brings the Percentile-th amplitude percentile up
// to LimitDBFS (clamped to [-12, +36] dB). Computing this once per file keeps
// chunked streaming renders level-consistent and sample-exact across joins.
func EstimateAutoGain(ctx context.Context, r *Reader, l Layout, p AutoGainParams) (float64, error) {
	ch, err := l.capsuleChannels()
	if err != nil {
		return 0, err
	}
	if !isFinite(p.Percentile) || p.Percentile <= 0 || p.Percentile > 100 {
		return 0, fmt.Errorf("auto-gain percentile %v: set a value in (0, 100]", p.Percentile)
	}
	if !isFinite(p.LimitDBFS) || p.LimitDBFS > 0 {
		return 0, fmt.Errorf("limiter ceiling %v dBFS: set 0 or below", p.LimitDBFS)
	}
	info := r.Info()
	if info.Frames <= 0 {
		return 0, errors.New("recording has no audio frames")
	}
	hp := max(p.HighpassHz, AutoGainMinHighpassHz)
	if hp >= float64(info.SampleRate)/2 {
		hp = 0
	}
	filt, err := newFIRFilter(info.SampleRate, hp, 0)
	if err != nil {
		return 0, err
	}
	winFrames := min(int64(info.SampleRate), info.Frames)
	const maxWindows = 24
	nWin := min(maxWindows, max(1, int(info.Frames/winFrames)))
	var hist gainHistogram
	for w := range nWin {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		var start int64
		if nWin > 1 {
			start = int64(w) * (info.Frames - winFrames) / int64(nWin-1)
		}
		samples, err := renderFloatRange(ctx, r, ch, RenderParams{Mode: RenderOmni}, filt, start, start+winFrames)
		if err != nil {
			return 0, err
		}
		for _, v := range samples {
			hist.add(math.Abs(v))
		}
	}
	pDB, ok := hist.percentile(p.Percentile)
	if !ok {
		return 0, nil
	}
	gainDB := p.LimitDBFS - pDB
	const minGainDB, maxGainDB = -12.0, 36.0
	return max(minGainDB, min(maxGainDB, gainDB)), nil
}

// Render mixes, filters, gains and limits [p.From, p.From+p.Duration] into
// 16-bit PCM. Adjacent renders with the same GainDB (AutoGain: false) join
// sample-exactly because the linear-phase FIR blocks align to absolute sample
// indices and the soft limiter is memoryless.
func Render(ctx context.Context, r *Reader, l Layout, p RenderParams) (RenderedAudio, error) {
	ch, err := l.capsuleChannels()
	if err != nil {
		return RenderedAudio{}, err
	}
	info := r.Info()
	if err := p.check(info); err != nil {
		return RenderedAudio{}, err
	}
	startSample, endSample, err := renderSampleRange(info, p.From, p.Duration)
	if err != nil {
		return RenderedAudio{}, err
	}
	fLo := max(p.HighpassHz, p.BandLoHz)
	fHi := p.BandHiHz
	filt, err := newFIRFilter(info.SampleRate, fLo, fHi)
	if err != nil {
		return RenderedAudio{}, err
	}
	gainDB := p.GainDB
	if p.AutoGain {
		gainDB, err = EstimateAutoGain(ctx, r, l, AutoGainParams{
			HighpassHz: max(p.HighpassHz, p.BandLoHz),
			Percentile: p.AutoGainPercentile,
			LimitDBFS:  p.LimitDBFS,
		})
		if err != nil {
			return RenderedAudio{}, err
		}
	}
	raw, err := renderFloatRange(ctx, r, ch, p, filt, startSample, endSample)
	if err != nil {
		return RenderedAudio{}, err
	}
	out, peakDBFS, limited := quantiseAndLimit(raw, gainDB, p.LimitDBFS)
	return RenderedAudio{
		Samples:    out,
		SampleRate: info.SampleRate,
		Channels:   modeChannels(p.Mode),
		Frames:     int(endSample - startSample),
		GainDB:     gainDB,
		PeakDBFS:   peakDBFS,
		Limited:    limited,
	}, nil
}

func quantiseAndLimit(raw []float64, gainDB, limitDBFS float64) (out []int16, peakDBFS float64, limited int) {
	gainLin := math.Pow(10, gainDB/20)
	ceil := math.Pow(10, limitDBFS/20)
	out = make([]int16, len(raw))
	var peak float64
	for i, v := range raw {
		y, hit := limitSample(v*gainLin, ceil)
		if hit {
			limited++
		}
		if a := math.Abs(y); a > peak {
			peak = a
		}
		s := math.Round(y * 32767)
		s = max(-32768, min(32767, s))
		out[i] = int16(s)
	}
	peakDBFS = math.Inf(-1)
	if peak > 0 {
		peakDBFS = 20 * math.Log10(peak)
	}
	return out, peakDBFS, limited
}

func (p RenderParams) check(info Info) error {
	nyq := float64(info.SampleRate) / 2
	switch {
	case p.Mode != RenderOmni && p.Mode != RenderStereoWide && p.Mode != RenderStereoNarrow && p.Mode != RenderBeam:
		return fmt.Errorf("render mode %q: use omni, stereo-wide, stereo-narrow or beam", p.Mode)
	case p.Mode == RenderBeam && (!isFinite(p.Pattern) || p.Pattern < 0.25 || p.Pattern > 1):
		return fmt.Errorf("beam pattern %v: set a value from 0.25 (hypercardioid) to 1 (omni)", p.Pattern)
	case p.Mode == RenderBeam && (!isFinite(p.Az) || !isFinite(p.El) || p.El < -90 || p.El > 90):
		return fmt.Errorf("beam direction (az %v, el %v): elevation must be in [-90, 90] degrees", p.Az, p.El)
	case !isFinite(p.From) || p.From < 0:
		return fmt.Errorf("render start %v s: set 0 or more", p.From)
	case !isFinite(p.Duration) || p.Duration < 0:
		return fmt.Errorf("render duration %v s: set 0 (to end of file) or a positive duration", p.Duration)
	case !isFinite(p.HighpassHz) || p.HighpassHz < 0 || p.HighpassHz >= nyq:
		return fmt.Errorf("high-pass %.1f Hz: set 0 (off) or below Nyquist (%.0f Hz)", p.HighpassHz, nyq)
	case !isFinite(p.BandLoHz) || p.BandLoHz < 0 || p.BandLoHz >= nyq:
		return fmt.Errorf("band-pass low %.1f Hz: set 0 (off) or below Nyquist (%.0f Hz)", p.BandLoHz, nyq)
	case !isFinite(p.BandHiHz) || p.BandHiHz < 0 || p.BandHiHz >= nyq:
		return fmt.Errorf("band-pass high %.1f Hz: set 0 (off) or below Nyquist (%.0f Hz)", p.BandHiHz, nyq)
	case p.BandHiHz > 0 && p.BandHiHz <= max(p.HighpassHz, p.BandLoHz):
		return fmt.Errorf("band-pass high %.1f Hz must exceed low cutoff %.1f Hz", p.BandHiHz, max(p.HighpassHz, p.BandLoHz))
	case p.AutoGain && (!isFinite(p.AutoGainPercentile) || p.AutoGainPercentile <= 0 || p.AutoGainPercentile > 100):
		return fmt.Errorf("auto-gain percentile %v: set a value in (0, 100]", p.AutoGainPercentile)
	case !p.AutoGain && !isFinite(p.GainDB):
		return fmt.Errorf("gain %v dB: set a finite number of dB", p.GainDB)
	case !isFinite(p.LimitDBFS) || p.LimitDBFS > 0:
		return fmt.Errorf("limiter ceiling %v dBFS: set 0 or below", p.LimitDBFS)
	}
	return nil
}

func renderSampleRange(info Info, fromS, durS float64) (start, end int64, err error) {
	sr := float64(info.SampleRate)
	start = int64(math.Round(fromS * sr))
	if start >= info.Frames {
		return 0, 0, fmt.Errorf("render start %.3f s is at or past the end of the file (%.3f s)",
			fromS, float64(info.Frames)/sr)
	}
	if durS == 0 {
		end = info.Frames
	} else {
		end = start + int64(math.Round(durS*sr))
		if end > info.Frames {
			end = info.Frames
		}
	}
	if end <= start {
		return 0, 0, fmt.Errorf("render range %.3f s for %.3f s contains no samples", fromS, durS)
	}
	return start, end, nil
}

func modeChannels(m RenderMode) int {
	if m == RenderStereoWide || m == RenderStereoNarrow {
		return 2
	}
	return 1
}

// firFilter is a zero-phase Blackman-windowed sinc FIR kernel in frequency
// domain, or nil when no filtering is requested.
type firFilter struct {
	freq []complex128
}

func newFIRFilter(sr int, fLo, fHi float64) (*firFilter, error) {
	if fLo <= 0 && fHi <= 0 {
		return nil, nil
	}
	h := make([]complex128, firFFT)
	fs := float64(sr)
	for n := range firTaps {
		m := float64(n - firHalf)
		var v float64
		switch {
		case fLo > 0 && fHi > 0:
			v = sincLP(fHi, fs, m) - sincLP(fLo, fs, m)
		case fLo > 0:
			if n == firHalf {
				v = 1 - 2*fLo/fs
			} else {
				v = -sincLP(fLo, fs, m)
			}
		default:
			v = sincLP(fHi, fs, m)
		}
		h[n] = complex(v*blackman(n, firTaps), 0)
	}
	if err := FFT(h); err != nil {
		return nil, err
	}
	return &firFilter{freq: h}, nil
}

func sincLP(fc, fs, m float64) float64 {
	if m == 0 {
		return 2 * fc / fs
	}
	return math.Sin(2*math.Pi*fc*m/fs) / (math.Pi * m)
}

func blackman(n, total int) float64 {
	t := 2 * math.Pi * float64(n) / float64(total-1)
	return 0.42 - 0.5*math.Cos(t) + 0.08*math.Cos(2*t)
}

// renderFloatRange mixes and filters [startSample, endSample) using absolute
// block alignment (multiples of firStep) so adjacent renders join bit-for-bit.
func renderFloatRange(ctx context.Context, r *Reader, ch [4]int, p RenderParams, filt *firFilter,
	startSample, endSample int64,
) ([]float64, error) {
	nCh := modeChannels(p.Mode)
	nFrames := int(endSample - startSample)
	out := make([]float64, nFrames*nCh)
	totalFrames := r.Info().Frames

	if filt == nil {
		pcm := make([]float32, firStep*4)
		for pos := startSample; pos < endSample; pos += firStep {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			n := int(min(int64(firStep), endSample-pos))
			if err := r.ReadFrames(pos, pcm[:n*4]); err != nil {
				return nil, err
			}
			mixBlock(pcm[:n*4], ch, p, out[int(pos-startSample)*nCh:int(pos-startSample+int64(n))*nCh])
		}
		return out, nil
	}

	b0 := startSample / firStep
	b1 := (endSample - 1) / firStep
	pcm := make([]float32, firFFT*4)
	mixed := make([]float64, firFFT*nCh)
	fftBuf := make([]complex128, firFFT)
	for b := b0; b <= b1; b++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		blockStart := b * firStep
		inStart := blockStart - firHalf
		if err := readPaddedFrames(r, totalFrames, inStart, firFFT, pcm); err != nil {
			return nil, err
		}
		mixBlock(pcm, ch, p, mixed)
		copyLo := max(startSample, blockStart)
		copyHi := min(endSample, blockStart+firStep)
		for c := range nCh {
			for i := range firFFT {
				fftBuf[i] = complex(mixed[i*nCh+c], 0)
			}
			if err := convolveInPlace(fftBuf, filt.freq); err != nil {
				return nil, err
			}
			for s := copyLo; s < copyHi; s++ {
				q := int(s - blockStart)
				out[int(s-startSample)*nCh+c] = real(fftBuf[2*firHalf+q])
			}
		}
	}
	return out, nil
}

// readPaddedFrames reads count frames starting at start (which may be negative
// or extend past totalFrames), zero-filling samples outside [0, totalFrames).
func readPaddedFrames(r *Reader, totalFrames, start int64, count int, dst []float32) error {
	clear(dst[:count*4])
	lo := max(int64(0), start)
	hi := min(totalFrames, start+int64(count))
	if hi <= lo {
		return nil
	}
	off := int(lo-start) * 4
	n := int(hi-lo) * 4
	return r.ReadFrames(lo, dst[off:off+n])
}

func mixBlock(pcm []float32, ch [4]int, p RenderParams, dst []float64) {
	n := len(pcm) / 4
	switch p.Mode {
	case RenderOmni:
		for i := range n {
			w, _, _, _ := AToB(pcm[i*4+ch[0]], pcm[i*4+ch[1]], pcm[i*4+ch[2]], pcm[i*4+ch[3]])
			dst[i] = float64(w) / 2
		}
	case RenderBeam:
		for i := range n {
			w, x, y, z := AToB(pcm[i*4+ch[0]], pcm[i*4+ch[1]], pcm[i*4+ch[2]], pcm[i*4+ch[3]])
			dst[i] = float64(Beam(w, x, y, z, p.Az, p.El, p.Pattern))
		}
	case RenderStereoWide:
		for i := range n {
			w, x, y, z := AToB(pcm[i*4+ch[0]], pcm[i*4+ch[1]], pcm[i*4+ch[2]], pcm[i*4+ch[3]])
			dst[i*2] = float64(Beam(w, x, y, z, 90, 0, 0.5))
			dst[i*2+1] = float64(Beam(w, x, y, z, -90, 0, 0.5))
		}
	case RenderStereoNarrow:
		for i := range n {
			w, x, y, z := AToB(pcm[i*4+ch[0]], pcm[i*4+ch[1]], pcm[i*4+ch[2]], pcm[i*4+ch[3]])
			dst[i*2] = float64(Beam(w, x, y, z, 45, 0, 0.5))
			dst[i*2+1] = float64(Beam(w, x, y, z, -45, 0, 0.5))
		}
	}
}

func convolveInPlace(x, h []complex128) error {
	if err := FFT(x); err != nil {
		return err
	}
	for i := range x {
		x[i] *= h[i]
	}
	// Inverse FFT via conjugate -> FFT -> conjugate / N.
	for i, v := range x {
		x[i] = complex(real(v), -imag(v))
	}
	if err := FFT(x); err != nil {
		return err
	}
	invN := 1 / float64(len(x))
	for i, v := range x {
		x[i] = complex(real(v)*invN, -imag(v)*invN)
	}
	return nil
}

// limitSample applies a stateless C1-continuous soft-knee tanh limiter:
// linear (1:1) up to 0.75*ceil, smoothly compressing higher peaks strictly
// below ceil so loud handling thumps cannot clip or hurt ears.
func limitSample(x, ceil float64) (float64, bool) {
	if !isFinite(x) {
		return 0, true
	}
	ax := math.Abs(x)
	knee := 0.75 * ceil
	if ax <= knee {
		return x, false
	}
	head := ceil - knee
	y := knee + head*math.Tanh((ax-knee)/head)
	if x < 0 {
		return -y, true
	}
	return y, true
}

// gainHistogram bins sample amplitudes in 0.05 dB steps from -120 to +20 dBFS
// so EstimateAutoGain finds exact-to-0.025 dB percentiles in fixed 22 KB memory.
const (
	gainHistMinDB = -120.0
	gainHistStep  = 0.05
	gainHistBins  = 2801 // -120.00 to +20.00 dBFS
)

type gainHistogram struct {
	counts [gainHistBins]uint64
	total  uint64
}

func (h *gainHistogram) add(amp float64) {
	h.total++
	if !isFinite(amp) || amp <= 0 {
		h.counts[0]++
		return
	}
	db := 20 * math.Log10(amp)
	var b int
	switch {
	case db <= gainHistMinDB:
		b = 0
	case db >= gainHistMinDB+float64(gainHistBins-1)*gainHistStep:
		b = gainHistBins - 1
	default:
		b = int((db - gainHistMinDB) / gainHistStep)
	}
	h.counts[b]++
}

func (h *gainHistogram) percentile(pct float64) (float64, bool) {
	if h.total == 0 {
		return 0, false
	}
	target := uint64(math.Ceil(pct / 100 * float64(h.total)))
	if target == 0 {
		target = 1
	}
	var acc uint64
	for i, c := range h.counts {
		acc += c
		if acc >= target {
			if i == 0 {
				return 0, false // essentially silent
			}
			return gainHistMinDB + (float64(i)+0.5)*gainHistStep, true
		}
	}
	return gainHistMinDB + (float64(gainHistBins-1)+0.5)*gainHistStep, true
}
