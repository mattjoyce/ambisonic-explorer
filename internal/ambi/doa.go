package ambi

import (
	"fmt"
	"math"
	"sort"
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
}

// DefaultParams returns the settings that worked on the Bark Huts recording
// (NOTES.md, "Numbers worth keeping"), scaled to the sample rate.
// N is the power of two nearest to an 85 ms window, so 48 kHz gives 4096
// and 44.1 kHz gives 4096 too.
func DefaultParams(sampleRate int) Params {
	return Params{N: NearestPow2(4096 * sampleRate / 48000), Hop: sampleRate / 10, FLo: 600, FHi: 5600,
		SNRdB: 10, MinDirect: 0.7, TopPerFrame: 12}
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
	case p.Hop <= 0:
		return fmt.Errorf("hop %d samples: set a positive hop (4800 at 48 kHz is 10 frames a second)", p.Hop)
	case p.FLo < 0 || p.FHi <= p.FLo || p.FHi > float64(sampleRate)/2:
		return fmt.Errorf("band %.0f to %.0f Hz is empty or outside 0 to %d Hz: set a band inside it", p.FLo, p.FHi, sampleRate/2)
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

// grid holds one value per (frame, bin) of the analysed band, frame-major.
type grid struct {
	nfr, nb            int
	ix, iy, iz, en, pw []float32
}

func newGrid(nfr, nb int) grid {
	return grid{nfr: nfr, nb: nb,
		ix: make([]float32, nfr*nb), iy: make([]float32, nfr*nb), iz: make([]float32, nfr*nb),
		en: make([]float32, nfr*nb), pw: make([]float32, nfr*nb)}
}

// Analyse runs the whole file. It keeps five float32 per bin per frame in
// memory (about 190 MB for 37 minutes): card R2.1 replaces this with two
// streaming passes.
//
// Method: STFT of the four capsules, A to B per bin, then the active
// intensity vector I = Re(conj(W) * [X, Y, Z]). With this code's scaling the
// vector points TOWARD the source. I and the energy E are averaged over three
// frames before the direction is taken: a single frame is too noisy
// (GOTCHAS.md 16).
//
// The layout says which channel holds which capsule; one without a checked
// conversion is refused, never guessed.
func Analyse(r *Reader, l Layout, p Params) ([]Point, error) {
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
	k0, k1 := int(p.FLo*float64(p.N)/sr), int(p.FHi*float64(p.N)/sr)
	nb := k1 - k0
	nfr := int((r.plan.frames - int64(p.N)) / int64(p.Hop))
	if nb < 1 {
		return nil, fmt.Errorf("band %.0f to %.0f Hz is narrower than one FFT bin: widen it", p.FLo, p.FHi)
	}
	if nfr < 3 {
		return nil, fmt.Errorf("the file is %d frames long; analysis needs at least %d (window plus 3 hops)",
			r.plan.frames, int64(p.N)+3*int64(p.Hop))
	}
	g := newGrid(nfr, nb)
	if err := g.fill(r, caps, p, k0); err != nil {
		return nil, err
	}
	s := grid{nfr: nfr, nb: nb,
		ix: g.smooth(g.ix), iy: g.smooth(g.iy), iz: g.smooth(g.iz), en: g.smooth(g.en), pw: g.smooth(g.pw)}
	med := g.binMedians()
	var pts []Point
	for f := range nfr {
		pts = s.framePoints(pts, f, med, p, sr, k0)
	}
	return pts, nil
}

// fill computes the unsmoothed intensity, energy and power of every bin.
// caps[k] is the channel holding capsule k of FLU, FRD, BLD, BRU.
func (g *grid) fill(r *Reader, caps [4]int, p Params, k0 int) error {
	win := Hann(p.N)
	raw := make([]float32, p.N*4)
	var c [4][]complex128
	for i := range c {
		c[i] = make([]complex128, p.N)
	}
	for f := range g.nfr {
		if err := r.ReadFrames(int64(f)*int64(p.Hop), raw); err != nil {
			return err
		}
		for n := range p.N {
			for ch := range 4 {
				c[ch][n] = complex(float64(raw[n*4+ch])*win[n], 0)
			}
		}
		for ch := range 4 {
			if err := FFT(c[ch]); err != nil {
				return err
			}
		}
		byCapsule := [4][]complex128{c[caps[0]], c[caps[1]], c[caps[2]], c[caps[3]]}
		g.fillFrame(f, k0, &byCapsule)
	}
	return nil
}

// fillFrame converts one frame's capsule spectra (FLU, FRD, BLD, BRU) to
// B-format per bin and stores the intensity terms.
func (g *grid) fillFrame(f, k0 int, c *[4][]complex128) {
	for b := range g.nb {
		k := k0 + b
		flu, frd, bld, bru := c[0][k], c[1][k], c[2][k], c[3][k]
		w := flu + frd + bld + bru
		x := (flu + frd - bld - bru) * sqrt3
		y := (flu - frd + bld - bru) * sqrt3
		z := (flu - frd - bld + bru) * sqrt3
		cw := complex(real(w), -imag(w))
		o := f*g.nb + b
		g.ix[o] = float32(real(cw * x))
		g.iy[o] = float32(real(cw * y))
		g.iz[o] = float32(real(cw * z))
		g.pw[o] = float32(real(cw * w))
		g.en[o] = float32(0.5 * (real(cw*w) + sq(x) + sq(y) + sq(z)))
	}
}

// smooth is a 3-frame running mean along time.
func (g *grid) smooth(v []float32) []float32 {
	out := make([]float32, len(v))
	for f := range g.nfr {
		for b := range g.nb {
			s := v[f*g.nb+b]
			if f > 0 {
				s += v[(f-1)*g.nb+b]
			}
			if f < g.nfr-1 {
				s += v[(f+1)*g.nb+b]
			}
			out[f*g.nb+b] = s / 3
		}
	}
	return out
}

// binMedians is the median power per bin over the whole file: the
// "background" each bin is compared with (GOTCHAS.md 18). Over a long file
// this is the steady soundscape.
func (g *grid) binMedians() []float32 {
	med := make([]float32, g.nb)
	col := make([]float32, g.nfr)
	for b := range g.nb {
		for f := range g.nfr {
			col[f] = g.pw[f*g.nb+b]
		}
		sort.Slice(col, func(i, j int) bool { return col[i] < col[j] })
		med[b] = col[g.nfr/2]
	}
	return med
}

type cand struct {
	b   int
	lvl float64
}

// framePoints appends frame f's kept bins to pts: those above their median
// by SNRdB and at least MinDirect, the strongest TopPerFrame of them.
func (g *grid) framePoints(pts []Point, f int, med []float32, p Params, sr float64, k0 int) []Point {
	var cs []cand
	for b := range g.nb {
		o := f*g.nb + b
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
		o := f*g.nb + cnd.b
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
