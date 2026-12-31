package ambi

import (
	"context"
	"math"
)

// The bin-power histogram: its range and step (docs/decisions.md, "R2.1 · Each
// bin's median level comes from a histogram"). Both whole-file and sliding-
// window medians quantise frame power to these steps, so a window that covers
// the whole file gives the exact same medians as pass 1 with stride 1.
const (
	histLoDB   = -160.0 // quieter counts here; 24-bit silence sits near -127 dB
	histHiDB   = 100.0  // louder counts here; full-scale capsules reach about 78 dB
	histStepDB = 0.05
	histSteps  = 5200 // int(math.Round((histHiDB - histLoDB) / histStepDB))
)

// histBucket maps a bin's unsmoothed power |W|^2 to its histogram step.
// Non-finite powers (from damaged 32-bit float WAVs) clamp explicitly before
// the int conversion, which is otherwise architecture-dependent.
func histBucket(pw float32) uint16 {
	f := float64(pw)
	switch {
	case math.IsNaN(f) || math.IsInf(f, -1):
		return 0
	case math.IsInf(f, 1):
		return histSteps - 1
	}
	db := 10 * math.Log10(math.Max(f, 1e-30))
	i := min(max(int(math.Floor((db-histLoDB)/histStepDB)), 0), histSteps-1)
	return uint16(i)
}

// histPower returns the power at the centre of histogram step i.
func histPower(i int) float32 {
	return float32(math.Pow(10, (histLoDB+(float64(i)+0.5)*histStepDB)/10))
}

func newHistPowers() []float32 {
	p := make([]float32, histSteps)
	for i := range p {
		p[i] = histPower(i)
	}
	return p
}

// histogram counts each bin's power in histStepDB steps. Its size is fixed by
// the band, whatever the file's length: about 20 MB at 600 to 12000 Hz.
type histogram struct {
	nb     int
	counts []uint32
}

func newHistogram(nb int) *histogram {
	return &histogram{nb: nb, counts: make([]uint32, nb*histSteps)}
}

func (h *histogram) add(b int, pw float32) {
	h.counts[b*histSteps+int(histBucket(pw))]++
}

// medians gives, per bin, the centre of the step holding the frame of rank
// n/2 (the reference takes the sorted column's [n/2]): within 0.025 dB of the
// exact median when it lies inside the range.
func (h *histogram) medians() []float32 {
	med := make([]float32, h.nb)
	for b := range h.nb {
		row := h.counts[b*histSteps : (b+1)*histSteps]
		var n uint64
		for _, c := range row {
			n += uint64(c)
		}
		var seen uint64
		for i, c := range row {
			seen += uint64(c)
			if seen > n/2 {
				med[b] = histPower(i)
				break
			}
		}
	}
	return med
}

// slidingHist maintains one bin's power histogram over a moving window of
// frames, keeping a cursor at the step holding rank n/2.
type slidingHist struct {
	counts [histSteps]uint32
	n      uint32
	med    int
	below  uint32 // sum of counts[0 : med]
}

func (h *slidingHist) reset() {
	clear(h.counts[:])
	h.n, h.med, h.below = 0, 0, 0
}

func (h *slidingHist) add(k uint16) {
	i := int(k)
	h.counts[i]++
	h.n++
	if i < h.med {
		h.below++
	}
}

func (h *slidingHist) remove(k uint16) {
	i := int(k)
	h.counts[i]--
	h.n--
	if i < h.med {
		h.below--
	}
}

// median moves the cursor to the smallest step with cumulative count > n/2
// (the same rank histogram.medians picks) and returns its centre power.
func (h *slidingHist) median(powers []float32) float32 {
	half := h.n / 2
	for h.below > half {
		h.med--
		h.below -= h.counts[h.med]
	}
	for h.below+h.counts[h.med] <= half {
		h.below += h.counts[h.med]
		h.med++
	}
	return powers[h.med]
}

// windowBounds returns the [lo, hi) frame range of width min(winF, nfr)
// centred on frame f and clamped to [0, nfr), so boundary frames still get a
// full window of samples instead of a shrinking half-window.
func windowBounds(f, winF, nfr int) (lo, hi int) {
	if winF >= nfr {
		return 0, nfr
	}
	lo = f - winF/2
	hi = lo + winF
	if lo < 0 {
		return 0, winF
	}
	if hi > nfr {
		return nfr - winF, nfr
	}
	return lo, hi
}

// windowMedians computes each frame's per-bin background median for chunk
// [c0, c1) using a sliding window of a.plan.WindowFrames frames. Frames already
// in k.raw are reused; only the halo frames outside k.raw are read from disk.
func (a *analysis) windowMedians(ctx context.Context, k *chunker, c0, c1 int) ([]float32, error) {
	winF := a.plan.WindowFrames
	wlo, _ := windowBounds(c0, winF, a.nfr)
	_, whi := windowBounds(c1-1, winF, a.nfr)
	if err := a.fillBuckets(ctx, k, wlo, whi); err != nil {
		return nil, err
	}
	rows := c1 - c0
	if need := rows * a.nb; cap(k.wmed) < need {
		k.wmed = make([]float32, need)
	}
	k.wmed = k.wmed[:rows*a.nb]
	for b := range a.nb {
		k.sh.reset()
		a0, a1 := windowBounds(c0, winF, a.nfr)
		for f := a0; f < a1; f++ {
			k.sh.add(k.buckets[(f-wlo)*a.nb+b])
		}
		k.wmed[b] = k.sh.median(a.histPow)
		for f := c0 + 1; f < c1; f++ {
			n0, n1 := windowBounds(f, winF, a.nfr)
			for r := a0; r < n0; r++ {
				k.sh.remove(k.buckets[(r-wlo)*a.nb+b])
			}
			for r := a1; r < n1; r++ {
				k.sh.add(k.buckets[(r-wlo)*a.nb+b])
			}
			a0, a1 = n0, n1
			k.wmed[(f-c0)*a.nb+b] = k.sh.median(a.histPow)
		}
	}
	return k.wmed, nil
}

// fillBuckets fills k.buckets for frames [wlo, whi): frames inside k.raw come
// from k.raw.pw, and any left or right halo is read in blockFrames blocks.
func (a *analysis) fillBuckets(ctx context.Context, k *chunker, wlo, whi int) error {
	need := (whi - wlo) * a.nb
	if cap(k.buckets) < need {
		k.buckets = make([]uint16, need)
	}
	k.buckets = k.buckets[:need]
	rlo, rhi := k.raw.first, k.raw.first+k.raw.rows
	if err := a.readPowerBuckets(ctx, k.s, k.buckets, wlo, wlo, min(whi, rlo)); err != nil {
		return err
	}
	for f := max(wlo, rlo); f < min(whi, rhi); f++ {
		src, dst := (f-rlo)*a.nb, (f-wlo)*a.nb
		for b := range a.nb {
			k.buckets[dst+b] = histBucket(k.raw.pw[src+b])
		}
	}
	return a.readPowerBuckets(ctx, k.s, k.buckets, wlo, max(wlo, rhi), whi)
}

func (a *analysis) readPowerBuckets(ctx context.Context, s *spectra, dst []uint16, base, lo, hi int) error {
	for b0 := lo; b0 < hi; b0 += blockFrames {
		if err := ctx.Err(); err != nil {
			return err
		}
		b1 := min(b0+blockFrames, hi)
		if err := s.load(b0, b1); err != nil {
			return err
		}
		for f := b0; f < b1; f++ {
			c, err := s.frame(f)
			if err != nil {
				return err
			}
			o := (f - base) * a.nb
			for b := range a.nb {
				_, _, _, pw, _ := a.bmap.intensityBin(&c, a.k0+b)
				dst[o+b] = histBucket(pw)
			}
		}
	}
	return nil
}
