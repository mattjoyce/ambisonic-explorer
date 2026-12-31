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
// From and To are endpoints in seconds (To == 0 renders to the end of the
// file). Rounding each endpoint independently guarantees that adjacent renders
// [a, b] and [b, c] share the exact sample index round(b*sr) at every sample
// rate, including 44.1 kHz (Fable R3.5 review, H1).
type RenderParams struct {
	From    float64    // start time in seconds from the start of the file
	To      float64    // end time in seconds; 0 renders to the end of the file
	Mode    RenderMode // omni, stereo-wide, stereo-narrow or beam
	Az      float64    // beam azimuth in degrees (positive left); used for RenderBeam
	El      float64    // beam elevation in degrees (positive up); used for RenderBeam
	Pattern float64    // beam pattern in [0.25, 1.0]: 0.25 hypercardioid, 0.5 cardioid, 1.0 omni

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

// RenderStats describes one completed audio render.
type RenderStats struct {
	SampleRate int
	Channels   int
	Frames     int
	GainDB     float64 // gain applied before the limiter, in dB
	PeakDBFS   float64 // peak output amplitude in dBFS (-Inf for silence)
	Limited    int     // number of finite samples compressed by the soft limiter
	NonFinite  int     // number of non-finite source samples zeroed before filtering
}

// RenderedAudio is 16-bit PCM output from Render, ready to encode as WAV or
// inspect in tests.
type RenderedAudio struct {
	Samples []int16 // interleaved 16-bit signed PCM (len == Frames * Channels)
	RenderStats
}

const (
	// minRealisableCutoffHz and minRealisableBandHz are the lowest non-zero
	// cutoff and band-pass width the 42.7 ms Blackman-windowed FIR can deliver
	// without collapsing the passband (Fable R3.5 review, H4).
	minRealisableCutoffHz = 20.0
	minRealisableBandHz   = 50.0
	// maxRIFFSamples is the maximum number of 16-bit samples that fit inside a
	// standard 4 GB RIFF/WAVE file.
	maxRIFFSamples = (math.MaxUint32 - 36) / 2
)

// wavHeader writes a standard 44-byte 16-bit little-endian PCM RIFF/WAVE header.
func wavHeader(dst []byte, sampleRate, channels int, dataBytes uint32) {
	copy(dst[0:4], "RIFF")
	binary.LittleEndian.PutUint32(dst[4:8], 36+dataBytes)
	copy(dst[8:12], "WAVE")
	copy(dst[12:16], "fmt ")
	binary.LittleEndian.PutUint32(dst[16:20], 16)
	binary.LittleEndian.PutUint16(dst[20:22], 1)                             // PCM
	binary.LittleEndian.PutUint16(dst[22:24], uint16(channels))              //nolint:gosec // G115: channels is 1 or 2
	binary.LittleEndian.PutUint32(dst[24:28], uint32(sampleRate))            //nolint:gosec // G115: sampleRate is positive
	binary.LittleEndian.PutUint32(dst[28:32], uint32(sampleRate*channels*2)) //nolint:gosec // G115: byte rate fits uint32
	binary.LittleEndian.PutUint16(dst[32:34], uint16(channels*2))            //nolint:gosec // G115: block align is 2 or 4
	binary.LittleEndian.PutUint16(dst[34:36], 16)                            // bits per sample
	copy(dst[36:40], "data")
	binary.LittleEndian.PutUint32(dst[40:44], dataBytes)
}

// WAV encodes a as a standard 16-bit little-endian PCM RIFF/WAVE file.
func (a RenderedAudio) WAV() ([]byte, error) {
	if a.SampleRate <= 0 || (a.Channels != 1 && a.Channels != 2) {
		return nil, fmt.Errorf("cannot encode WAV: invalid format %d Hz, %d channels", a.SampleRate, a.Channels)
	}
	if int64(len(a.Samples)) > maxRIFFSamples {
		return nil, errors.New("rendered audio exceeds 4 GB RIFF WAV limit: render a shorter range")
	}
	dataBytes := uint32(len(a.Samples) * 2) //nolint:gosec // G115: bounded by maxRIFFSamples above
	buf := make([]byte, 44+int(dataBytes))
	wavHeader(buf[:44], a.SampleRate, a.Channels, dataBytes)
	encodePCM16(buf[44:], a.Samples)
	return buf, nil
}

func encodePCM16(dst []byte, samples []int16) {
	for i, s := range samples {
		binary.LittleEndian.PutUint16(dst[i*2:i*2+2], uint16(s)) //nolint:gosec // G115: lossless int16 bit pattern for PCM
	}
}

// WriteWAV16 writes a to path atomically via a temporary file in the same
// directory so a failed or interrupted write leaves any previous file intact.
func WriteWAV16(path string, a RenderedAudio) error {
	wav, err := a.WAV()
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp*")
	if err != nil {
		return fmt.Errorf("create WAV temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpPath) }
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if _, err := tmp.Write(wav); err != nil {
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

// AutoGainMinHighpassHz is the floor below which handling noise and wind live
// and are always kept out of auto-gain (GOTCHAS.md 22).
const AutoGainMinHighpassHz = 150.0

// AutoGainParams control per-file listening gain estimation.
type AutoGainParams struct {
	HighpassHz float64 // high-pass cutoff in Hz; clamped to at least 150 Hz for auto-gain
	Percentile float64 // amplitude percentile in (0, 100], default 99.9
	LimitDBFS  float64 // target ceiling in dBFS (<= 0, default -1)
}

func checkGainParams(pct, limitDBFS float64) error {
	if !isFinite(pct) || pct <= 0 || pct > 100 {
		return fmt.Errorf("auto-gain percentile %v: set a value in (0, 100]", pct)
	}
	if !isFinite(limitDBFS) || limitDBFS > 0 {
		return fmt.Errorf("limiter ceiling %v dBFS: set 0 or below", limitDBFS)
	}
	return nil
}

// EstimateAutoGain samples up to 24 evenly spaced 1-second windows across r,
// filters omni W/2 with at least a 150 Hz high-pass (GOTCHAS.md 22), and
// returns the gain in dB that brings the Percentile-th amplitude percentile up
// to LimitDBFS (clamped to [-12, +36] dB). Computing this once per file keeps
// chunked streaming renders level-consistent and sample-exact across joins.
func EstimateAutoGain(ctx context.Context, r *Reader, l Layout, p AutoGainParams) (float64, error) {
	info := r.Info()
	if info.Channels != 4 {
		return 0, fmt.Errorf("the file has %d channels: audio rendering needs 4 channels", info.Channels)
	}
	bmap, err := l.bFormat()
	if err != nil {
		return 0, err
	}
	if err := checkGainParams(p.Percentile, p.LimitDBFS); err != nil {
		return 0, err
	}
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
	omniParams := RenderParams{Mode: RenderOmni}
	for w := range nWin {
		if err := ctx.Err(); err != nil {
			return 0, context.Cause(ctx)
		}
		var start int64
		if nWin > 1 {
			start = int64(w) * (info.Frames - winFrames) / int64(nWin-1)
		}
		err := streamFloatBlocks(ctx, r, bmap, omniParams, filt, start, start+winFrames, true, func(blk []float64, _ int) error {
			for _, v := range blk {
				hist.add(math.Abs(v))
			}
			return nil
		})
		if err != nil {
			return 0, err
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

// renderPlan holds the validated range, filter, and resolved gain for one render.
type renderPlan struct {
	bmap        bFormatMap
	sr          int
	nCh         int
	startSample int64
	endSample   int64
	nFrames     int
	filt        *firFilter
	gainDB      float64
	limitDBFS   float64
}

func planRender(ctx context.Context, r *Reader, l Layout, p RenderParams) (*renderPlan, error) {
	info := r.Info()
	if info.Channels != 4 {
		return nil, fmt.Errorf("the file has %d channels: audio rendering needs 4 channels", info.Channels)
	}
	bmap, err := l.bFormat()
	if err != nil {
		return nil, err
	}
	if err := p.check(info); err != nil {
		return nil, err
	}
	startSample, endSample, err := renderSampleRange(info, p.From, p.To)
	if err != nil {
		return nil, err
	}
	nCh := modeChannels(p.Mode)
	totalSamples := (endSample - startSample) * int64(nCh)
	if totalSamples > maxRIFFSamples {
		return nil, errors.New("rendered audio exceeds 4 GB RIFF WAV limit: render a shorter range")
	}
	fLo := max(p.HighpassHz, p.BandLoHz)
	filt, err := newFIRFilter(info.SampleRate, fLo, p.BandHiHz)
	if err != nil {
		return nil, err
	}
	gainDB := p.GainDB
	if p.AutoGain {
		gainDB, err = EstimateAutoGain(ctx, r, l, AutoGainParams{
			HighpassHz: fLo,
			Percentile: p.AutoGainPercentile,
			LimitDBFS:  p.LimitDBFS,
		})
		if err != nil {
			return nil, err
		}
	}
	return &renderPlan{
		bmap:        bmap,
		sr:          info.SampleRate,
		nCh:         nCh,
		startSample: startSample,
		endSample:   endSample,
		nFrames:     int(endSample - startSample),
		filt:        filt,
		gainDB:      gainDB,
		limitDBFS:   p.LimitDBFS,
	}, nil
}

// Validate checks that p's audio rendering parameters (mode, beam angles,
// pattern, filter cutoffs, gain, limiter) and time range are valid for info.
func (p RenderParams) Validate(info Info) error {
	if err := p.check(info); err != nil {
		return err
	}
	_, _, err := renderSampleRange(info, p.From, p.To)
	return err
}

// Render mixes, filters, gains and limits [p.From, p.To] into 16-bit PCM in
// memory (suited for short chunks such as HTTP audio streaming). For long
// exports to disk use RenderToWAV, which streams in fixed memory.
// Adjacent renders [a, b] and [b, c] with the same GainDB (AutoGain: false)
// join bit-for-bit identically at every sample rate.
func Render(ctx context.Context, r *Reader, l Layout, p RenderParams) (RenderedAudio, error) {
	rp, err := planRender(ctx, r, l, p)
	if err != nil {
		return RenderedAudio{}, err
	}
	out := make([]int16, 0, rp.nFrames*rp.nCh)
	stats, err := rp.streamPCM16(ctx, r, p, func(blk []int16) error {
		out = append(out, blk...)
		return nil
	})
	if err != nil {
		return RenderedAudio{}, err
	}
	return RenderedAudio{Samples: out, RenderStats: stats}, nil
}

// RenderFrames renders [startFrame, min(startFrame+frames, info.Frames)) using
// exact integer frame indices with no float-to-sample rounding (Fable R4.3
// lesson #2). Adjacent integer-frame renders with the same GainDB join
// bit-for-bit identically at every sample rate.
func RenderFrames(ctx context.Context, r *Reader, l Layout, p RenderParams, startFrame int64, frames int) (RenderedAudio, error) {
	info := r.Info()
	if info.Channels != 4 {
		return RenderedAudio{}, fmt.Errorf("the file has %d channels: audio rendering needs 4 channels", info.Channels)
	}
	bmap, err := l.bFormat()
	if err != nil {
		return RenderedAudio{}, err
	}
	if info.Frames <= 0 {
		return RenderedAudio{}, errors.New("recording has no audio frames")
	}
	if startFrame < 0 || startFrame >= info.Frames {
		return RenderedAudio{}, fmt.Errorf("start_frame %d is outside recording [0, %d)", startFrame, info.Frames)
	}
	if frames <= 0 {
		return RenderedAudio{}, fmt.Errorf("frames %d must be positive", frames)
	}
	p.From = 0
	p.To = 0
	if err := p.check(info); err != nil {
		return RenderedAudio{}, err
	}
	endSample := min(startFrame+int64(frames), info.Frames)
	nCh := modeChannels(p.Mode)
	totalSamples := (endSample - startFrame) * int64(nCh)
	if totalSamples > maxRIFFSamples {
		return RenderedAudio{}, errors.New("rendered audio exceeds 4 GB RIFF WAV limit: render a shorter range")
	}
	rp, err := finalizeRenderPlan(ctx, r, l, p, bmap, info, startFrame, endSample, nCh)
	if err != nil {
		return RenderedAudio{}, err
	}
	out := make([]int16, 0, rp.nFrames*rp.nCh)
	stats, err := rp.streamPCM16(ctx, r, p, func(blk []int16) error {
		out = append(out, blk...)
		return nil
	})
	if err != nil {
		return RenderedAudio{}, err
	}
	return RenderedAudio{Samples: out, RenderStats: stats}, nil
}

// RenderToWAV streams [p.From, p.To] directly into path as a 16-bit PCM WAV
// via a temporary file beside path, using constant memory regardless of
// duration (Fable R3.5 review, A2/A4/A5). The temporary file is created before
// rendering starts so an unwritable output path fails immediately, and removed
// if the render fails or is cancelled.
func RenderToWAV(ctx context.Context, r *Reader, l Layout, p RenderParams, path string) (RenderStats, error) {
	tmpPath, stats, err := RenderToWAVTemp(ctx, r, l, p, filepath.Dir(path), filepath.Base(path)+".tmp*")
	if err != nil {
		return RenderStats{}, err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return RenderStats{}, fmt.Errorf("save WAV %s: %w", path, err)
	}
	return stats, nil
}

// RenderToWAVTemp streams [p.From, p.To] into a synced, closed temporary WAV
// file in dir matching pattern and returns its path. On error the temporary
// file is removed. Callers that need atomic no-clobber placement (e.g.,
// os.Link) can place the returned file and remove it on failure.
func RenderToWAVTemp(ctx context.Context, r *Reader, l Layout, p RenderParams, dir, pattern string) (string, RenderStats, error) {
	info := r.Info()
	if info.Channels != 4 {
		return "", RenderStats{}, fmt.Errorf("the file has %d channels: audio rendering needs 4 channels", info.Channels)
	}
	bmap, err := l.bFormat()
	if err != nil {
		return "", RenderStats{}, err
	}
	if err := p.check(info); err != nil {
		return "", RenderStats{}, err
	}
	startSample, endSample, err := renderSampleRange(info, p.From, p.To)
	if err != nil {
		return "", RenderStats{}, err
	}
	nCh := modeChannels(p.Mode)
	totalSamples := (endSample - startSample) * int64(nCh)
	if totalSamples > maxRIFFSamples {
		return "", RenderStats{}, errors.New("rendered audio exceeds 4 GB RIFF WAV limit: render a shorter range")
	}
	tmp, err := createWAVTempIn(dir, pattern)
	if err != nil {
		return "", RenderStats{}, err
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	rp, err := finalizeRenderPlan(ctx, r, l, p, bmap, info, startSample, endSample, nCh)
	if err != nil {
		cleanup()
		return "", RenderStats{}, err
	}
	stats, err := writeStreamedWAV(ctx, tmp, r, rp, p, totalSamples)
	if err != nil {
		cleanup()
		return "", RenderStats{}, err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return "", RenderStats{}, err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", RenderStats{}, err
	}
	return tmpPath, stats, nil
}

func createWAVTempIn(dir, pattern string) (*os.File, error) {
	tmp, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return nil, fmt.Errorf("create WAV temp file: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmpPath := tmp.Name()
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return nil, err
	}
	return tmp, nil
}

func finalizeRenderPlan(ctx context.Context, r *Reader, l Layout, p RenderParams,
	bmap bFormatMap, info Info, startSample, endSample int64, nCh int,
) (*renderPlan, error) {
	fLo := max(p.HighpassHz, p.BandLoHz)
	filt, err := newFIRFilter(info.SampleRate, fLo, p.BandHiHz)
	if err != nil {
		return nil, err
	}
	gainDB := p.GainDB
	if p.AutoGain {
		gainDB, err = EstimateAutoGain(ctx, r, l, AutoGainParams{
			HighpassHz: fLo,
			Percentile: p.AutoGainPercentile,
			LimitDBFS:  p.LimitDBFS,
		})
		if err != nil {
			return nil, err
		}
	}
	return &renderPlan{
		bmap: bmap, sr: info.SampleRate, nCh: nCh,
		startSample: startSample, endSample: endSample, nFrames: int(endSample - startSample),
		filt: filt, gainDB: gainDB, limitDBFS: p.LimitDBFS,
	}, nil
}

func writeStreamedWAV(ctx context.Context, tmp *os.File, r *Reader, rp *renderPlan, p RenderParams, totalSamples int64) (RenderStats, error) {
	var hdr [44]byte
	wavHeader(hdr[:], rp.sr, rp.nCh, uint32(totalSamples*2)) //nolint:gosec // G115: bounded by maxRIFFSamples above
	if _, err := tmp.Write(hdr[:]); err != nil {
		return RenderStats{}, err
	}
	var rawBuf []byte
	return rp.streamPCM16(ctx, r, p, func(blk []int16) error {
		need := len(blk) * 2
		if cap(rawBuf) < need {
			rawBuf = make([]byte, need)
		}
		b := rawBuf[:need]
		encodePCM16(b, blk)
		_, werr := tmp.Write(b)
		return werr
	})
}

func (rp *renderPlan) streamPCM16(ctx context.Context, r *Reader, p RenderParams, emit func([]int16) error) (RenderStats, error) {
	gainLin := math.Pow(10, rp.gainDB/20)
	ceil := math.Pow(10, rp.limitDBFS/20)
	var peak float64
	var limited, nonFinite int
	var pcmBuf []int16
	err := streamFloatBlocks(ctx, r, rp.bmap, p, rp.filt, rp.startSample, rp.endSample, false, func(blk []float64, nf int) error {
		nonFinite += nf
		if cap(pcmBuf) < len(blk) {
			pcmBuf = make([]int16, len(blk))
		}
		dst := pcmBuf[:len(blk)]
		for i, v := range blk {
			y, hit := limitSample(v*gainLin, ceil)
			if hit {
				limited++
			}
			if a := math.Abs(y); a > peak {
				peak = a
			}
			s := math.Round(y * 32767)
			s = max(-32768, min(32767, s))
			dst[i] = int16(s)
		}
		return emit(dst)
	})
	if err != nil {
		return RenderStats{}, err
	}
	peakDBFS := math.Inf(-1)
	if peak > 0 {
		peakDBFS = 20 * math.Log10(peak)
	}
	return RenderStats{
		SampleRate: rp.sr,
		Channels:   rp.nCh,
		Frames:     rp.nFrames,
		GainDB:     rp.gainDB,
		PeakDBFS:   peakDBFS,
		Limited:    limited,
		NonFinite:  nonFinite,
	}, nil
}

func (p RenderParams) check(info Info) error {
	nyq := float64(info.SampleRate) / 2
	fLo := max(p.HighpassHz, p.BandLoHz)
	switch {
	case p.Mode != RenderOmni && p.Mode != RenderStereoWide && p.Mode != RenderStereoNarrow && p.Mode != RenderBeam:
		return fmt.Errorf("render mode %q: use omni, stereo-wide, stereo-narrow or beam", p.Mode)
	case p.Mode == RenderBeam && (!isFinite(p.Pattern) || p.Pattern < 0.25 || p.Pattern > 1):
		return fmt.Errorf("beam pattern %v: set a value from 0.25 (hypercardioid) to 1 (omni)", p.Pattern)
	case p.Mode == RenderBeam && !isFinite(p.Az):
		return fmt.Errorf("beam azimuth %v: set a finite angle in degrees", p.Az)
	case p.Mode == RenderBeam && (!isFinite(p.El) || p.El < -90 || p.El > 90):
		return fmt.Errorf("beam elevation %v: set a value in [-90, 90] degrees", p.El)
	case !isFinite(p.From) || p.From < 0:
		return fmt.Errorf("render start %v s: set 0 or more", p.From)
	case !isFinite(p.To) || p.To < 0:
		return fmt.Errorf("render end %v s: set 0 (end of file) or a time after --from", p.To)
	case p.To > 0 && p.To <= p.From:
		return fmt.Errorf("render time range %.3g to %.3g s is empty: set --to greater than --from", p.From, p.To)
	case !isFinite(p.HighpassHz) || p.HighpassHz < 0 || p.HighpassHz >= nyq:
		return fmt.Errorf("high-pass %.1f Hz: set 0 (off) or below Nyquist (%.0f Hz)", p.HighpassHz, nyq)
	case p.HighpassHz > 0 && p.HighpassHz < minRealisableCutoffHz:
		return fmt.Errorf("high-pass %.3g Hz is below %.0f Hz: set 0 (off) or at least %.0f Hz",
			p.HighpassHz, minRealisableCutoffHz, minRealisableCutoffHz)
	case !isFinite(p.BandLoHz) || p.BandLoHz < 0 || p.BandLoHz >= nyq:
		return fmt.Errorf("band-pass low %.1f Hz: set 0 (off) or below Nyquist (%.0f Hz)", p.BandLoHz, nyq)
	case p.BandLoHz > 0 && p.BandLoHz < minRealisableCutoffHz:
		return fmt.Errorf("band-pass low %.3g Hz is below %.0f Hz: set 0 (off) or at least %.0f Hz",
			p.BandLoHz, minRealisableCutoffHz, minRealisableCutoffHz)
	case !isFinite(p.BandHiHz) || p.BandHiHz < 0 || p.BandHiHz >= nyq:
		return fmt.Errorf("band-pass high %.1f Hz: set 0 (off) or below Nyquist (%.0f Hz)", p.BandHiHz, nyq)
	case p.BandHiHz > 0 && p.BandHiHz <= fLo:
		return fmt.Errorf("band-pass high %.1f Hz must exceed low cutoff %.1f Hz", p.BandHiHz, fLo)
	case p.BandHiHz > 0 && p.BandHiHz-fLo < minRealisableBandHz:
		return fmt.Errorf("band-pass %.1f to %.1f Hz is narrower than %.0f Hz: widen the band so the FIR filter passes it cleanly",
			fLo, p.BandHiHz, minRealisableBandHz)
	case !p.AutoGain && !isFinite(p.GainDB):
		return fmt.Errorf("gain %v dB: set a finite number of dB", p.GainDB)
	}
	if p.AutoGain {
		return checkGainParams(p.AutoGainPercentile, p.LimitDBFS)
	}
	if !isFinite(p.LimitDBFS) || p.LimitDBFS > 0 {
		return fmt.Errorf("limiter ceiling %v dBFS: set 0 or below", p.LimitDBFS)
	}
	return nil
}

// renderSampleRange converts [fromS, toS] in seconds to sample indices
// [start, end), clamping in float64 before int64 conversion so huge values
// cannot overflow on amd64 (Fable R3.5 review, H1 + A1).
func renderSampleRange(info Info, fromS, toS float64) (start, end int64, err error) {
	sr := float64(info.SampleRate)
	dur := float64(info.Frames) / sr
	if fromS >= dur {
		return 0, 0, fmt.Errorf("render start %.3f s is at or past the end of the file (%.3f s)", fromS, dur)
	}
	start = min(info.Frames, int64(math.Round(fromS*sr)))
	if start >= info.Frames {
		return 0, 0, fmt.Errorf("render start %.3f s is at or past the end of the file (%.3f s)", fromS, dur)
	}
	if toS == 0 || toS >= dur {
		end = info.Frames
	} else {
		end = min(info.Frames, int64(math.Round(toS*sr)))
	}
	if end <= start {
		return 0, 0, fmt.Errorf("render range %.3f to %.3f s contains no samples", fromS, toS)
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
// domain, scaled with the file's sample rate to preserve a ~42.7 ms impulse
// response (2,049 taps at 48 kHz, 4,097 at 96 kHz; Fable R3.5 review, H4).
type firFilter struct {
	half int
	taps int
	fftN int
	step int
	freq []complex128
}

func newFIRFilter(sr int, fLo, fHi float64) (*firFilter, error) {
	if fLo <= 0 && fHi <= 0 {
		return nil, nil
	}
	half := max(256, min(4096, NearestPow2(1024*sr/48000)))
	taps := 2*half + 1
	fftN := 8 * half
	step := fftN - (taps - 1) // 6 * half (6144 at 48 kHz)
	h := make([]complex128, fftN)
	fs := float64(sr)
	for n := range taps {
		m := float64(n - half)
		var v float64
		switch {
		case fLo > 0 && fHi > 0:
			v = sincLP(fHi, fs, m) - sincLP(fLo, fs, m)
		case fLo > 0:
			if n == half {
				v = 1 - 2*fLo/fs
			} else {
				v = -sincLP(fLo, fs, m)
			}
		default:
			v = sincLP(fHi, fs, m)
		}
		h[n] = complex(v*blackman(n, taps), 0)
	}
	if err := FFT(h); err != nil {
		return nil, err
	}
	return &firFilter{half: half, taps: taps, fftN: fftN, step: step, freq: h}, nil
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

// streamFloatBlocks mixes and filters [startSample, endSample) in grid-aligned
// overlap-save blocks, reading multi-block chunks from r so network shares pay
// few round trips while keeping memory fixed (~3 MB). Each block is passed to
// emit along with the count of non-finite source samples zeroed inside it.
func streamFloatBlocks(ctx context.Context, r *Reader, bmap bFormatMap, p RenderParams, filt *firFilter,
	startSample, endSample int64, clampOutliers bool, emit func(blk []float64, nonFinite int) error,
) error {
	nCh := modeChannels(p.Mode)
	mixer := newBlockMixer(bmap, p, clampOutliers)
	if filt == nil {
		return streamUnfilteredBlocks(ctx, r, &mixer, nCh, startSample, endSample, emit)
	}
	return streamFilteredBlocks(ctx, r, &mixer, nCh, filt, startSample, endSample, emit)
}

func streamUnfilteredBlocks(ctx context.Context, r *Reader, mixer *blockMixer, nCh int,
	startSample, endSample int64, emit func(blk []float64, nonFinite int) error,
) error {
	const plainStep = 24576 // ~0.5 s at 48 kHz
	pcm := make([]float32, plainStep*4)
	out := make([]float64, plainStep*nCh)
	for pos := startSample; pos < endSample; pos += plainStep {
		if err := ctx.Err(); err != nil {
			return context.Cause(ctx)
		}
		n := int(min(int64(plainStep), endSample-pos))
		if err := r.ReadFrames(pos, pcm[:n*4]); err != nil {
			return err
		}
		nf := mixer.mix(pcm[:n*4], out[:n*nCh])
		if err := emit(out[:n*nCh], nf); err != nil {
			return err
		}
	}
	return nil
}

func streamFilteredBlocks(ctx context.Context, r *Reader, mixer *blockMixer, nCh int, filt *firFilter,
	startSample, endSample int64, emit func(blk []float64, nonFinite int) error,
) error {
	// Read up to 8 FIR steps per ReadFrames call (~1 s at 48 kHz) to amortise
	// SMB round trips while still running every FFT on the exact grid b*step.
	const blocksPerRead = 8
	totalFrames := r.Info().Frames
	step := int64(filt.step)
	half := int64(filt.half)
	b0 := startSample / step
	b1 := (endSample - 1) / step
	chunkPCM := make([]float32, (blocksPerRead*filt.step+2*filt.half)*4)
	mixed := make([]float64, filt.fftN*nCh)
	fftBuf := make([]complex128, filt.fftN)
	outBlk := make([]float64, filt.step*nCh)

	for bc := b0; bc <= b1; bc += blocksPerRead {
		if err := ctx.Err(); err != nil {
			return context.Cause(ctx)
		}
		bcEnd := min(b1, bc+blocksPerRead-1)
		nBlks := int(bcEnd - bc + 1)
		readStart := bc*step - half
		readCount := nBlks*filt.step + 2*filt.half
		if err := readPaddedFrames(r, totalFrames, readStart, readCount, chunkPCM); err != nil {
			return err
		}
		for i := range nBlks {
			b := bc + int64(i)
			blockStart := b * step
			off := i * filt.step * 4
			pcm := chunkPCM[off : off+filt.fftN*4]
			nf := mixer.mix(pcm, mixed)
			copyLo := max(startSample, blockStart)
			copyHi := min(endSample, blockStart+step)
			nOut := int(copyHi - copyLo)
			out := outBlk[:nOut*nCh]
			for c := range nCh {
				for k := range filt.fftN {
					fftBuf[k] = complex(mixed[k*nCh+c], 0)
				}
				if err := convolveInPlace(fftBuf, filt.freq); err != nil {
					return err
				}
				for s := copyLo; s < copyHi; s++ {
					q := int(s - blockStart)
					out[int(s-copyLo)*nCh+c] = real(fftBuf[2*filt.half+q])
				}
			}
			// Only count non-finite samples within [copyLo, copyHi) so halo
			// samples shared by neighbouring blocks are not double-counted.
			if nf > 0 {
				nf = countNonFinite(pcm[int(copyLo-blockStart+half)*4 : int(copyHi-blockStart+half)*4])
			}
			if err := emit(out, nf); err != nil {
				return err
			}
		}
	}
	return nil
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

// blockMixer precomputes steering unit vectors once per render instead of
// running sin/cos on every sample (Fable R3.5 review, H6) and sanitises
// non-finite float samples before the FIR filter (A6).
type blockMixer struct {
	bmap          bFormatMap
	mode          RenderMode
	pattern       float64
	ux, uy, uz    float64
	ux2, uy2, uz2 float64
	clampOutliers bool
}

func newBlockMixer(bmap bFormatMap, p RenderParams, clampOutliers bool) blockMixer {
	m := blockMixer{bmap: bmap, mode: p.Mode, pattern: p.Pattern, clampOutliers: clampOutliers}
	switch p.Mode {
	case RenderBeam:
		m.ux, m.uy, m.uz = Unit(p.Az, p.El)
	case RenderStereoWide:
		m.pattern = 0.5
		m.ux, m.uy, m.uz = Unit(90, 0)
		m.ux2, m.uy2, m.uz2 = Unit(-90, 0)
	case RenderStereoNarrow:
		m.pattern = 0.5
		m.ux, m.uy, m.uz = Unit(45, 0)
		m.ux2, m.uy2, m.uz2 = Unit(-45, 0)
	}
	return m
}

func (m blockMixer) clean(v float32) (float32, bool) {
	f := float64(v)
	if !isFinite(f) {
		return 0, true
	}
	if m.clampOutliers && math.Abs(f) > 10 {
		return 0, false
	}
	return v, false
}

func (m blockMixer) mix(pcm []float32, dst []float64) int {
	n := len(pcm) / 4
	var nf int
	pat := m.pattern
	vpat := 1 - pat
	ch := m.bmap.ch
	for i := range n {
		c0, b0 := m.clean(pcm[i*4+ch[0]])
		c1, b1 := m.clean(pcm[i*4+ch[1]])
		c2, b2 := m.clean(pcm[i*4+ch[2]])
		c3, b3 := m.clean(pcm[i*4+ch[3]])
		if b0 || b1 || b2 || b3 {
			nf++
		}
		w, x, y, z := m.bmap.toB32(c0, c1, c2, c3)
		omni := float64(w) / 2
		switch m.mode {
		case RenderOmni:
			dst[i] = omni
		case RenderBeam:
			vel := (float64(x)*m.ux + float64(y)*m.uy + float64(z)*m.uz) / 2
			dst[i] = pat*omni + vpat*vel
		case RenderStereoWide, RenderStereoNarrow:
			velL := (float64(x)*m.ux + float64(y)*m.uy + float64(z)*m.uz) / 2
			velR := (float64(x)*m.ux2 + float64(y)*m.uy2 + float64(z)*m.uz2) / 2
			dst[i*2] = pat*omni + vpat*velL
			dst[i*2+1] = pat*omni + vpat*velR
		}
	}
	return nf
}

func countNonFinite(pcm []float32) int {
	var nf int
	for i := 0; i < len(pcm); i += 4 {
		if !isFinite(float64(pcm[i])) || !isFinite(float64(pcm[i+1])) ||
			!isFinite(float64(pcm[i+2])) || !isFinite(float64(pcm[i+3])) {
			nf++
		}
	}
	return nf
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
		return 0, false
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
