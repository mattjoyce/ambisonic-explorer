package ambi

import (
	"math"
	"os"
	"testing"
)

// capsules returns what four ideal cardioids at the H3-VR directions record
// for a unit plane wave arriving FROM (az, el).
func capsules(az, el float64, s float64) (flu, frd, bld, bru float32) {
	ux, uy, uz := Unit(az, el)
	g := func(nx, ny, nz float64) float32 {
		return float32(s * 0.5 * (1 + (ux*nx+uy*ny+uz*nz)/sqrt3))
	}
	return g(1, 1, 1), g(1, -1, -1), g(-1, 1, -1), g(-1, -1, 1)
}

// The sign and axis conventions are the easiest thing to get wrong. This
// test pins them: a source on the left must come out at positive azimuth,
// a source overhead at positive elevation.
func TestAToBDirection(t *testing.T) {
	for _, c := range [][2]float64{{0, 0}, {90, 0}, {-90, 0}, {180, 0}, {45, 30}, {-120, -20}, {10, 80}} {
		flu, frd, bld, bru := capsules(c[0], c[1], 1)
		w, x, y, z := AToB(flu, frd, bld, bru)
		// intensity for a real in-phase signal is just W*[X,Y,Z]
		az, el := AzEl(float64(w*x), float64(w*y), float64(w*z))
		if d := math.Abs(angDiff(az, c[0])); d > 0.01 && math.Abs(c[1]) < 89 {
			t.Errorf("source az %v el %v: got az %v", c[0], c[1], az)
		}
		if math.Abs(el-c[1]) > 0.01 {
			t.Errorf("source az %v el %v: got el %v", c[0], c[1], el)
		}
		if n := math.Sqrt(float64(x*x+y*y+z*z)) / float64(w); math.Abs(n-1) > 1e-5 {
			t.Errorf("plane wave should give |XYZ| = |W|, ratio %v", n)
		}
	}
}

func TestBeamRejectsTheBack(t *testing.T) {
	flu, frd, bld, bru := capsules(180, 0, 1) // source directly behind
	w, x, y, z := AToB(flu, frd, bld, bru)
	if got := Beam(w, x, y, z, 0, 0, 0.5); math.Abs(float64(got)) > 1e-6 {
		t.Errorf("cardioid aimed front should null the back, got %v", got)
	}
	if got := Beam(w, x, y, z, 180, 0, 0.5); math.Abs(float64(got)-1) > 1e-6 {
		t.Errorf("cardioid aimed at the source should give 1, got %v", got)
	}
}

func TestFFTTone(t *testing.T) {
	n := 1024
	a := make([]complex128, n)
	for i := range a {
		a[i] = complex(math.Cos(2*math.Pi*37*float64(i)/float64(n)), 0)
	}
	FFT(a)
	if m := math.Hypot(real(a[37]), imag(a[37])); math.Abs(m-float64(n)/2) > 1e-6 {
		t.Errorf("bin 37 magnitude %v, want %v", m, n/2)
	}
}

// Real data. In fixtures/circles_pack2_797s_25s.wav the quad circles the mic
// and then passes almost straight overhead at about 14.1 to 14.3 s.
func TestFixtureOverheadPass(t *testing.T) {
	const path = "../../../fixtures/circles_pack2_797s_25s.wav"
	if _, err := os.Stat(path); err != nil {
		t.Skip("fixture not present")
	}
	r, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if r.SampleRate != 48000 || r.Channels != 4 || r.BitsPerSample != 24 {
		t.Fatalf("unexpected format %+v", r.Info)
	}
	pts := Analyse(r, DefaultParams(r.SampleRate))
	if len(pts) < 200 {
		t.Fatalf("only %d points", len(pts))
	}
	var high int
	for _, p := range pts {
		if p.T > 13.8 && p.T < 14.6 && p.Freq > 700 && p.Freq < 2600 {
			if _, el := AzEl(float64(p.X), float64(p.Y), float64(p.Z)); el > 50 {
				high++
			}
		}
	}
	if high == 0 {
		t.Errorf("expected points above 50 degrees elevation near 14.2 s (the overhead pass)")
	}
}

func angDiff(a, b float64) float64 {
	d := math.Mod(a-b+540, 360) - 180
	return d
}

// The untouched first 32 KB of the full recording. Its sizes still describe
// the 1.28 GB file, so this also tests the "data size runs past the end of
// the file" clamp. Note the PAD chunk between fmt and data.
func TestHeaderOfOriginal(t *testing.T) {
	const path = "../../../fixtures/original_header_32k.bin"
	if _, err := os.Stat(path); err != nil {
		t.Skip("fixture not present")
	}
	r, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if !r.IsAFormat() || r.MicPosition != "Upright" || r.RecMode != "Ambisonics A" {
		t.Errorf("got tracks %v, mode %q, mic %q", r.TrackNames, r.RecMode, r.MicPosition)
	}
	if r.DataOffset != 32768 {
		t.Errorf("data offset %d, want 32768", r.DataOffset)
	}
	if r.Date != "2026-12-06" || r.Time != "07:07:35" || r.TimeReference != 1231440000 {
		t.Errorf("bext clock %q %q %d", r.Date, r.Time, r.TimeReference)
	}
}
