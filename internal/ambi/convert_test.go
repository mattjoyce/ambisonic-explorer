package ambi

import (
	"math"
	"testing"
)

// capsuleSignals returns what four ideal cardioids at the H3-VR directions record
// for a unit plane wave arriving FROM (az, el).
func capsuleSignals(az, el, s float64) (flu, frd, bld, bru float32) {
	ux, uy, uz := Unit(az, el)
	g := func(nx, ny, nz float64) float32 {
		return float32(s * 0.5 * (1 + (ux*nx+uy*ny+uz*nz)/sqrt3))
	}
	return g(1, 1, 1), g(1, -1, -1), g(-1, 1, -1), g(-1, -1, 1)
}

func angDiff(a, b float64) float64 {
	return math.Mod(a-b+540, 360) - 180
}

// The sign and axis conventions are the easiest thing to get wrong. This
// test pins them: a source on the left must come out at positive azimuth,
// a source overhead at positive elevation. Keep it forever (GOTCHAS.md 10).
func TestAToBDirection(t *testing.T) {
	t.Parallel()
	for _, c := range [][2]float64{{0, 0}, {90, 0}, {-90, 0}, {180, 0}, {45, 30}, {-120, -20}, {10, 80}} {
		flu, frd, bld, bru := capsuleSignals(c[0], c[1], 1)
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
	t.Parallel()
	flu, frd, bld, bru := capsuleSignals(180, 0, 1) // source directly behind
	w, x, y, z := AToB(flu, frd, bld, bru)
	if got := Beam(w, x, y, z, 0, 0, 0.5); math.Abs(float64(got)) > 1e-6 {
		t.Errorf("cardioid aimed front should null the back, got %v", got)
	}
	if got := Beam(w, x, y, z, 180, 0, 0.5); math.Abs(float64(got)-1) > 1e-6 {
		t.Errorf("cardioid aimed at the source should give 1, got %v", got)
	}
}

func TestFFTTone(t *testing.T) {
	t.Parallel()
	n := 1024
	a := make([]complex128, n)
	for i := range a {
		a[i] = complex(math.Cos(2*math.Pi*37*float64(i)/float64(n)), 0)
	}
	if err := FFT(a); err != nil {
		t.Fatal(err)
	}
	if m := math.Hypot(real(a[37]), imag(a[37])); math.Abs(m-float64(n)/2) > 1e-6 {
		t.Errorf("bin 37 magnitude %v, want %v", m, n/2)
	}
}

func TestFFTRejectsLengthsThatAreNotPowersOfTwo(t *testing.T) {
	t.Parallel()
	for _, n := range []int{0, 3, 1000} {
		if err := FFT(make([]complex128, n)); err == nil {
			t.Errorf("length %d: want an error", n)
		}
	}
}
