package ambi

import (
	"math"
	"sort"
)

// Params are the settings that worked on the Bark Huts recording.
type Params struct {
	N           int     // FFT length. 4096 at 48 kHz = 11.7 Hz bins, 85 ms window.
	Hop         int     // samples between frames. 4800 at 48 kHz = 10 frames a second.
	FLo, FHi    float64 // band analysed, Hz
	SNRdB       float64 // a bin must stand this far above that bin's median level
	MinDirect   float64 // 0..1; 1 = one clean plane wave, 0 = fully diffuse
	TopPerFrame int     // keep at most this many bins per frame (the strongest)
}

func DefaultParams(sampleRate int) Params {
	return Params{N: 4096 * sampleRate / 48000, Hop: sampleRate / 10, FLo: 600, FHi: 5600,
		SNRdB: 10, MinDirect: 0.7, TopPerFrame: 12}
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

// Analyse runs the whole file. It keeps five float32 per bin per frame in
// memory (about 190 MB for 37 minutes), which is fine for a reference and too
// much for a product: see SPEC.md on doing this in chunks.
//
// Method: STFT of the four capsules, A to B per bin, then the active
// intensity vector I = Re(conj(W) * [X, Y, Z]). With this code's scaling the
// vector points TOWARD the source. I and the energy E are averaged over three
// frames before the direction is taken: a single frame is too noisy.
func Analyse(r *Reader, p Params) []Point {
	sr := float64(r.SampleRate)
	k0, k1 := int(p.FLo*float64(p.N)/sr), int(p.FHi*float64(p.N)/sr)
	nb := k1 - k0
	nfr := int((r.Frames - int64(p.N)) / int64(p.Hop))
	if nfr < 3 || nb < 1 {
		return nil
	}
	win := Hann(p.N)
	ix := make([]float32, nfr*nb)
	iy := make([]float32, nfr*nb)
	iz := make([]float32, nfr*nb)
	en := make([]float32, nfr*nb)
	pw := make([]float32, nfr*nb)

	raw := make([]float32, p.N*4)
	var c [4][]complex128
	for i := range c {
		c[i] = make([]complex128, p.N)
	}
	for f := 0; f < nfr; f++ {
		_ = r.ReadFrames(int64(f)*int64(p.Hop), raw)
		for n := 0; n < p.N; n++ {
			for ch := 0; ch < 4; ch++ {
				c[ch][n] = complex(float64(raw[n*4+ch])*win[n], 0)
			}
		}
		for ch := 0; ch < 4; ch++ {
			FFT(c[ch])
		}
		for b := 0; b < nb; b++ {
			k := k0 + b
			flu, frd, bld, bru := c[0][k], c[1][k], c[2][k], c[3][k]
			w := flu + frd + bld + bru
			x := (flu + frd - bld - bru) * sqrt3
			y := (flu - frd + bld - bru) * sqrt3
			z := (flu - frd - bld + bru) * sqrt3
			cw := complex(real(w), -imag(w))
			o := f*nb + b
			ix[o] = float32(real(cw * x))
			iy[o] = float32(real(cw * y))
			iz[o] = float32(real(cw * z))
			pw[o] = float32(real(cw * w))
			en[o] = float32(0.5 * (real(cw*w) + sq(x) + sq(y) + sq(z)))
		}
	}
	// 3-frame running mean along time.
	smooth := func(v []float32) []float32 {
		out := make([]float32, len(v))
		for f := 0; f < nfr; f++ {
			for b := 0; b < nb; b++ {
				s := v[f*nb+b]
				if f > 0 {
					s += v[(f-1)*nb+b]
				}
				if f < nfr-1 {
					s += v[(f+1)*nb+b]
				}
				out[f*nb+b] = s / 3
			}
		}
		return out
	}
	six, siy, siz, sen, spw := smooth(ix), smooth(iy), smooth(iz), smooth(en), smooth(pw)

	// Median level per bin over the whole file: the "background" each bin is
	// compared with. Over a long file this is the steady soundscape.
	med := make([]float32, nb)
	col := make([]float32, nfr)
	for b := 0; b < nb; b++ {
		for f := 0; f < nfr; f++ {
			col[f] = pw[f*nb+b]
		}
		sort.Slice(col, func(i, j int) bool { return col[i] < col[j] })
		med[b] = col[nfr/2]
	}

	var pts []Point
	type cand struct {
		b   int
		lvl float64
	}
	for f := 0; f < nfr; f++ {
		var cs []cand
		for b := 0; b < nb; b++ {
			o := f*nb + b
			in := math.Sqrt(float64(six[o])*float64(six[o]) + float64(siy[o])*float64(siy[o]) + float64(siz[o])*float64(siz[o]))
			direct := in / math.Max(float64(sen[o]), 1e-30)
			snr := 10 * math.Log10(math.Max(float64(spw[o]), 1e-30)/math.Max(float64(med[b]), 1e-30))
			if snr > p.SNRdB && direct > p.MinDirect {
				cs = append(cs, cand{b, 10 * math.Log10(math.Max(float64(spw[o]), 1e-30))})
			}
		}
		sort.Slice(cs, func(i, j int) bool { return cs[i].lvl > cs[j].lvl })
		if len(cs) > p.TopPerFrame {
			cs = cs[:p.TopPerFrame]
		}
		for _, cnd := range cs {
			o := f*nb + cnd.b
			in := math.Sqrt(float64(six[o])*float64(six[o]) + float64(siy[o])*float64(siy[o]) + float64(siz[o])*float64(siz[o]))
			pts = append(pts, Point{
				T:       (float64(f)*float64(p.Hop) + float64(p.N)/2) / sr,
				Freq:    float32(float64(k0+cnd.b) * sr / float64(p.N)),
				X:       float32(float64(six[o]) / in),
				Y:       float32(float64(siy[o]) / in),
				Z:       float32(float64(siz[o]) / in),
				LevelDB: float32(cnd.lvl),
				SNRdB:   float32(10 * math.Log10(math.Max(float64(spw[o]), 1e-30)/math.Max(float64(med[cnd.b]), 1e-30))),
				Direct:  float32(in / math.Max(float64(sen[o]), 1e-30)),
			})
		}
	}
	return pts
}

func sq(c complex128) float64 { return real(c)*real(c) + imag(c)*imag(c) }

// MeanBearing is the level-weighted mean direction of the points in a time
// and frequency window. conc is 0..1: how tightly the points agree.
// Never average azimuth angles as plain numbers: -179 and +179 are 2 degrees
// apart. Average the vectors.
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
