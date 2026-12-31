package ambi

import (
	"context"
	"errors"
	"fmt"
	"math"
	"runtime"
	"slices"
)

const (
	defaultPresenceHalfBandHz   = 25.0
	defaultPresenceGuardHz      = 25.0
	defaultPresenceSideBandHz   = 80.0
	defaultPresenceThresholdDB  = 12.0
	defaultPresenceMergeGapS    = 2
	defaultPresenceMinDurationS = 2
	presenceBlockSeconds        = 10
	presenceFloorEps            = 1e-30
)

// PresenceParams configures a narrow-band tone presence scan (R7.5, NOTES.md §4).
type PresenceParams struct {
	CenterHz     float64 `json:"center_hz"`
	HalfBandHz   float64 `json:"half_band_hz"`
	GuardHz      float64 `json:"guard_hz"`
	SideBandHz   float64 `json:"side_band_hz"`
	ThresholdDB  float64 `json:"threshold_db"`
	FromS        float64 `json:"from_s"`
	ToS          float64 `json:"to_s"`
	MergeGapS    int     `json:"merge_gap_s"`    // max off-gap (s) bridged into one interval (0 disables bridging)
	MinDurationS int     `json:"min_duration_s"` // min interval length (s) kept in Intervals (>= 1)
}

// PresenceRow is one 1-second measurement from Presence. AzDeg, ElDeg, and
// Direct are only populated when On is true so off-seconds never emit a
// fabricated (0°, 0°) bearing.
type PresenceRow struct {
	TimeS    float64  `json:"t_s"`
	ExcessDB float64  `json:"excess_db"`
	PeakHz   float64  `json:"peak_hz"`
	On       bool     `json:"on"`
	AzDeg    *float64 `json:"az_deg,omitempty"`
	ElDeg    *float64 `json:"el_deg,omitempty"`
	Direct   *float64 `json:"direct,omitempty"`
}

// PresenceInterval summarizes one contiguous "on" segment.
type PresenceInterval struct {
	FromS     float64 `json:"from_s"`
	ToS       float64 `json:"to_s"`
	DurationS float64 `json:"duration_s"`
	PeakDB    float64 `json:"peak_db"`
	MedianHz  float64 `json:"median_hz"`
	AzDeg     float64 `json:"az_deg"`
	ElDeg     float64 `json:"el_deg"`
}

// PresenceResult holds the per-second presence curve and contiguous intervals.
type PresenceResult struct {
	Params    PresenceParams     `json:"params"`
	Rows      []PresenceRow      `json:"rows"`
	Intervals []PresenceInterval `json:"intervals"`
}

// DefaultPresenceParams returns defaults matching NOTES.md §4 centered on centerHz.
func DefaultPresenceParams(centerHz float64) PresenceParams {
	return PresenceParams{
		CenterHz:     centerHz,
		HalfBandHz:   defaultPresenceHalfBandHz,
		GuardHz:      defaultPresenceGuardHz,
		SideBandHz:   defaultPresenceSideBandHz,
		ThresholdDB:  defaultPresenceThresholdDB,
		MergeGapS:    defaultPresenceMergeGapS,
		MinDurationS: defaultPresenceMinDurationS,
	}
}

// Validate checks that p is valid for info without running a scan.
func (p PresenceParams) Validate(info Info) error {
	_, _, err := p.normalizeAndCheck(info)
	if err != nil {
		return err
	}
	fftN := nextPow2AtLeast(info.SampleRate)
	bins := presenceBins(p, fftN, float64(info.SampleRate))
	if bins.targetLo > bins.targetHi {
		return errors.New("target band contains no FFT bins: widen half_band_hz")
	}
	if len(bins.side) == 0 {
		return errors.New("sidebands contain no FFT bins: adjust center_hz or side_band_hz")
	}
	return nil
}

func (p *PresenceParams) normalizeAndCheck(info Info) (int, int, error) {
	if info.SampleRate <= 0 || info.Frames <= 0 {
		return 0, 0, errors.New("recording has no audio frames")
	}
	nyq := float64(info.SampleRate) / 2
	if p.HalfBandHz == 0 {
		p.HalfBandHz = defaultPresenceHalfBandHz
	}
	if p.SideBandHz == 0 {
		p.SideBandHz = defaultPresenceSideBandHz
	}
	if p.ThresholdDB == 0 {
		p.ThresholdDB = defaultPresenceThresholdDB
	}
	if p.MinDurationS == 0 {
		p.MinDurationS = defaultPresenceMinDurationS
	}
	if err := checkFinitePresenceParams(*p, nyq); err != nil {
		return 0, 0, err
	}
	durS := float64(info.Frames) / float64(info.SampleRate)
	if p.FromS < 0 || math.IsNaN(p.FromS) || math.IsInf(p.FromS, 0) {
		return 0, 0, errors.New("from_s must be a finite non-negative number")
	}
	if p.ToS < 0 || math.IsNaN(p.ToS) || math.IsInf(p.ToS, 0) {
		return 0, 0, errors.New("to_s must be a finite non-negative number")
	}
	toS := p.ToS
	if toS == 0 || toS > durS {
		toS = durS
	}
	if p.FromS >= toS {
		return 0, 0, fmt.Errorf("from_s (%.2f) must be less than to_s (%.2f)", p.FromS, toS)
	}
	p.ToS = toS
	secStart := int(math.Floor(p.FromS))
	secEnd := int(math.Ceil(toS))
	maxSec := max(1, int(math.Ceil(durS)))
	secEnd = min(secEnd, maxSec)
	if secEnd <= secStart {
		secEnd = min(secStart+1, maxSec)
	}
	return secStart, secEnd, nil
}

func checkFinitePresenceParams(p PresenceParams, nyq float64) error {
	if !isFinite(p.CenterHz) || p.CenterHz <= 20 || p.CenterHz >= nyq-20 {
		return fmt.Errorf("center_hz must be between 20 and %.0f Hz", nyq-20)
	}
	if !isFinite(p.HalfBandHz) || p.HalfBandHz < 5 || p.HalfBandHz > nyq/4 {
		return fmt.Errorf("half_band_hz must be between 5 and %.0f Hz", nyq/4)
	}
	if !isFinite(p.GuardHz) || p.GuardHz < 0 || p.GuardHz > nyq/4 {
		return fmt.Errorf("guard_hz must be between 0 and %.0f Hz", nyq/4)
	}
	if !isFinite(p.SideBandHz) || p.SideBandHz < 10 || p.SideBandHz > nyq/4 {
		return fmt.Errorf("side_band_hz must be between 10 and %.0f Hz", nyq/4)
	}
	if !isFinite(p.ThresholdDB) || p.ThresholdDB < 1 || p.ThresholdDB > 60 {
		return errors.New("threshold_db must be between 1 and 60 dB")
	}
	if p.MergeGapS < 0 {
		return errors.New("merge_gap_s must be 0 or greater")
	}
	if p.MinDurationS < 1 {
		return errors.New("min_duration_s must be at least 1")
	}
	if p.CenterHz-p.HalfBandHz <= 0 || p.CenterHz+p.HalfBandHz >= nyq {
		return fmt.Errorf("target band [%.1f, %.1f] Hz must stay inside (0, %.0f) Hz",
			p.CenterHz-p.HalfBandHz, p.CenterHz+p.HalfBandHz, nyq)
	}
	return nil
}

// Presence measures, per second, the narrow-band peak in
// [CenterHz-HalfBandHz, CenterHz+HalfBandHz] against the median of the upper
// and lower sidebands separated by GuardHz, along with its DOA bearing.
func Presence(ctx context.Context, r *Reader, layout Layout, params PresenceParams, workers int) (PresenceResult, error) {
	if r == nil {
		return PresenceResult{}, errors.New("presence reader is nil")
	}
	info := r.Info()
	if info.Channels != 4 {
		return PresenceResult{}, fmt.Errorf("the file has %d channels: tone presence needs 4 channels", info.Channels)
	}
	bmap, err := layout.bFormat()
	if err != nil {
		return PresenceResult{}, err
	}
	secStart, secEnd, err := params.normalizeAndCheck(info)
	if err != nil {
		return PresenceResult{}, err
	}
	totalSecs := secEnd - secStart
	fftN := nextPow2AtLeast(info.SampleRate)
	bins := presenceBins(params, fftN, float64(info.SampleRate))
	if bins.targetLo > bins.targetHi {
		return PresenceResult{}, errors.New("target band contains no FFT bins: widen half_band_hz")
	}
	if len(bins.side) == 0 {
		return PresenceResult{}, errors.New("sidebands contain no FFT bins: adjust center_hz or side_band_hz")
	}

	rows := make([]PresenceRow, totalSecs)
	hann := Hann(info.SampleRate)
	nBlocks := (totalSecs + presenceBlockSeconds - 1) / presenceBlockSeconds
	if workers <= 0 {
		workers = runtime.NumCPU()
	}

	err = fanOut(ctx, workers, nBlocks, func(ctx context.Context, _ int, blk int) error {
		bStart := blk * presenceBlockSeconds
		bEnd := min(totalSecs, bStart+presenceBlockSeconds)
		return runPresenceBlock(ctx, r, info, bmap, params, fftN, hann, bins, secStart+bStart, bEnd-bStart, rows[bStart:bEnd])
	})
	if err != nil {
		return PresenceResult{}, err
	}
	intervals := buildPresenceIntervals(rows, params.MergeGapS, params.MinDurationS)
	return PresenceResult{
		Params:    params,
		Rows:      rows,
		Intervals: intervals,
	}, nil
}

func nextPow2AtLeast(n int) int {
	p := 512
	for p < n {
		p <<= 1
	}
	return p
}

type presenceBinSet struct {
	targetLo int
	targetHi int
	side     []int
	minBin   int
	maxBin   int
}

func presenceBins(p PresenceParams, fftN int, sr float64) presenceBinSet {
	hzPerBin := sr / float64(fftN)
	maxK := fftN/2 - 1
	tLo := clampInt(int(math.Floor((p.CenterHz-p.HalfBandHz)/hzPerBin)), 1, maxK)
	tHi := clampInt(int(math.Ceil((p.CenterHz+p.HalfBandHz)/hzPerBin)), tLo, maxK)

	loSideStart := clampInt(int(math.Floor((p.CenterHz-p.HalfBandHz-p.GuardHz-p.SideBandHz)/hzPerBin)), 1, maxK)
	loSideEnd := clampInt(int(math.Ceil((p.CenterHz-p.HalfBandHz-p.GuardHz)/hzPerBin)), 0, maxK)
	hiSideStart := clampInt(int(math.Floor((p.CenterHz+p.HalfBandHz+p.GuardHz)/hzPerBin)), 1, maxK)
	hiSideEnd := clampInt(int(math.Ceil((p.CenterHz+p.HalfBandHz+p.GuardHz+p.SideBandHz)/hzPerBin)), 0, maxK)

	var side []int
	for k := loSideStart; k <= loSideEnd; k++ {
		if k >= 1 && k < tLo {
			side = append(side, k)
		}
	}
	for k := hiSideStart; k <= hiSideEnd; k++ {
		if k > tHi && k <= maxK {
			side = append(side, k)
		}
	}
	minB := tLo
	maxB := tHi
	if len(side) > 0 {
		minB = min(minB, side[0])
		maxB = max(maxB, side[len(side)-1])
	}
	return presenceBinSet{targetLo: tLo, targetHi: tHi, side: side, minBin: minB, maxBin: maxB}
}

func runPresenceBlock(ctx context.Context, r *Reader, info Info, bmap bFormatMap, params PresenceParams,
	fftN int, hann []float64, bins presenceBinSet, firstSec, nSecs int, out []PresenceRow,
) error {
	sr := info.SampleRate
	startSample := int64(firstSec) * int64(sr)
	needSamples := min(int64(nSecs)*int64(sr), info.Frames-startSample)
	if needSamples <= 0 {
		return nil
	}
	raw := make([]float32, int(needSamples)*info.Channels)
	if err := r.ReadFrames(startSample, raw); err != nil {
		return err
	}

	ws := presenceScratch{
		w:     make([]complex128, fftN),
		sides: make([]float64, len(bins.side)),
	}

	for i := range nSecs {
		if err := ctx.Err(); err != nil {
			return err
		}
		secOff := i * sr
		secLen := min(sr, int(needSamples)-secOff)
		if secLen <= 0 {
			out[i] = PresenceRow{TimeS: float64(firstSec + i)}
			continue
		}
		row, err := evalPresenceSecond(raw[secOff*info.Channels:(secOff+secLen)*info.Channels],
			info.Channels, sr, bmap, params, fftN, hann, bins, float64(firstSec+i), &ws)
		if err != nil {
			return err
		}
		out[i] = row
	}
	return nil
}

type presenceScratch struct {
	w     []complex128
	sides []float64
}

func evalPresenceSecond(secRaw []float32, ch, sr int, bmap bFormatMap, params PresenceParams,
	fftN int, hann []float64, bins presenceBinSet, timeS float64, ws *presenceScratch,
) (PresenceRow, error) {
	nSamp := min(len(secRaw)/ch, len(hann))
	if nSamp <= 0 {
		return PresenceRow{TimeS: timeS}, nil
	}

	// 1-second Hann-windowed W signal zero-padded to fftN (~1 Hz effective
	// resolution, matching NOTES.md section 4 narrow-band peak vs sidebands).
	for i := range nSamp {
		w := bmap.wInternal(secRaw, i*ch)
		ws.w[i] = complex(w*hann[i], 0)
	}
	clear(ws.w[nSamp:])
	if err := FFT(ws.w); err != nil {
		return PresenceRow{}, err
	}

	peakK := bins.targetLo
	peakP := -1.0
	for k := bins.targetLo; k <= bins.targetHi; k++ {
		re, im := real(ws.w[k]), imag(ws.w[k])
		p := re*re + im*im
		if p > peakP {
			peakP = p
			peakK = k
		}
	}
	for i, k := range bins.side {
		re, im := real(ws.w[k]), imag(ws.w[k])
		ws.sides[i] = re*re + im*im
	}
	slices.Sort(ws.sides)
	medSide := ws.sides[len(ws.sides)/2]
	if len(ws.sides)%2 == 0 {
		medSide = 0.5 * (ws.sides[len(ws.sides)/2-1] + ws.sides[len(ws.sides)/2])
	}

	excessDB := 10.0 * math.Log10((peakP+presenceFloorEps)/(medSide+presenceFloorEps))
	on := excessDB >= params.ThresholdDB
	var azPtr, elPtr, dirPtr *float64
	if on {
		az, el, dir := presenceBinDOA(secRaw, ch, bmap, nSamp, hann, ws.w[peakK], peakK, fftN)
		azPtr, elPtr, dirPtr = &az, &el, &dir
	}
	return PresenceRow{
		TimeS:    timeS,
		ExcessDB: excessDB,
		PeakHz:   float64(peakK) * float64(sr) / float64(fftN),
		On:       on,
		AzDeg:    azPtr,
		ElDeg:    elPtr,
		Direct:   dirPtr,
	}, nil
}

// presenceBinDOA evaluates the exact single-bin DFT of X, Y, Z at bin peakK
// using a coupled oscillator recurrence so no extra FFTs are required.
func presenceBinDOA(secRaw []float32, ch int, bmap bFormatMap, nSamp int, hann []float64, wc complex128, peakK, fftN int) (az, el, dir float64) {
	angle := -2.0 * math.Pi * float64(peakK) / float64(fftN)
	stepRe, stepIm := math.Cos(angle), math.Sin(angle)
	cRe, cIm := 1.0, 0.0
	var xRe, xIm, yRe, yIm, zRe, zIm float64

	for i := range nSamp {
		base := i * ch
		s0 := float32(cleanSample32(secRaw[base+bmap.ch[0]]))
		s1 := float32(cleanSample32(secRaw[base+bmap.ch[1]]))
		s2 := float32(cleanSample32(secRaw[base+bmap.ch[2]]))
		s3 := float32(cleanSample32(secRaw[base+bmap.ch[3]]))
		_, bx, by, bz := bmap.toB32(s0, s1, s2, s3)
		h := hann[i]
		hx, hy, hz := float64(bx)*h, float64(by)*h, float64(bz)*h
		xRe += hx * cRe
		xIm += hx * cIm
		yRe += hy * cRe
		yIm += hy * cIm
		zRe += hz * cRe
		zIm += hz * cIm
		// Advance phasor exp(i*angle*n), renormalizing periodically to prevent drift.
		nextRe := cRe*stepRe - cIm*stepIm
		nextIm := cRe*stepIm + cIm*stepRe
		if i&255 == 255 {
			inv := 1.0 / math.Hypot(nextRe, nextIm)
			nextRe *= inv
			nextIm *= inv
		}
		cRe, cIm = nextRe, nextIm
	}

	wRe, wIm := real(wc), imag(wc)
	ix := wRe*xRe + wIm*xIm
	iy := wRe*yRe + wIm*yIm
	iz := wRe*zRe + wIm*zIm
	pw := wRe*wRe + wIm*wIm
	en := 0.5 * (pw + xRe*xRe + xIm*xIm + yRe*yRe + yIm*yIm + zRe*zRe + zIm*zIm)
	mag := math.Sqrt(ix*ix + iy*iy + iz*iz)
	if mag > 0 && en > 0 {
		az = math.Atan2(iy, ix) * 180.0 / math.Pi
		el = math.Asin(max(-1.0, min(1.0, iz/mag))) * 180.0 / math.Pi
		dir = min(1.0, mag/en)
	}
	return az, el, dir
}

func buildPresenceIntervals(rows []PresenceRow, mergeGapS, minDurS int) []PresenceInterval {
	type span struct{ start, end int }
	var spans []span
	for i := 0; i < len(rows); {
		if !rows[i].On {
			i++
			continue
		}
		j := i + 1
		for j < len(rows) && rows[j].On {
			j++
		}
		if len(spans) > 0 && i-spans[len(spans)-1].end <= mergeGapS {
			spans[len(spans)-1].end = j
		} else {
			spans = append(spans, span{start: i, end: j})
		}
		i = j
	}
	intervals := make([]PresenceInterval, 0, len(spans))
	for _, sp := range spans {
		if sp.end-sp.start < minDurS {
			continue
		}
		intervals = append(intervals, summarizePresenceInterval(rows[sp.start:sp.end]))
	}
	return intervals
}

func summarizePresenceInterval(seg []PresenceRow) PresenceInterval {
	freqs := make([]float64, 0, len(seg))
	peakDB := math.Inf(-1)
	var sx, sy, sz float64
	for _, r := range seg {
		if !r.On {
			continue
		}
		freqs = append(freqs, r.PeakHz)
		if r.ExcessDB > peakDB {
			peakDB = r.ExcessDB
		}
		if r.AzDeg != nil && r.ElDeg != nil {
			azR := *r.AzDeg * math.Pi / 180.0
			elR := *r.ElDeg * math.Pi / 180.0
			dir := 0.0
			if r.Direct != nil {
				dir = *r.Direct
			}
			w := max(0.05, dir)
			sx += w * math.Cos(elR) * math.Cos(azR)
			sy += w * math.Cos(elR) * math.Sin(azR)
			sz += w * math.Sin(elR)
		}
	}
	medHz := 0.0
	if len(freqs) > 0 {
		slices.Sort(freqs)
		medHz = freqs[len(freqs)/2]
	}
	if math.IsInf(peakDB, -1) {
		peakDB = 0
	}
	mag := math.Sqrt(sx*sx + sy*sy + sz*sz)
	az, el := 0.0, 0.0
	if mag > 0 {
		az = math.Atan2(sy, sx) * 180.0 / math.Pi
		el = math.Asin(max(-1.0, min(1.0, sz/mag))) * 180.0 / math.Pi
	}
	fromS := seg[0].TimeS
	toS := seg[len(seg)-1].TimeS + 1.0
	return PresenceInterval{
		FromS:     fromS,
		ToS:       toS,
		DurationS: toS - fromS,
		PeakDB:    peakDB,
		MedianHz:  medHz,
		AzDeg:     az,
		ElDeg:     el,
	}
}
