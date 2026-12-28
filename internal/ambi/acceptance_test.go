package ambi

import (
	"math"
	"testing"
)

// Acceptance test 2 (SPEC.md section 10, card R2.5): analysis of the fixture
// at default parameters yields between 1,500 and 2,100 points (the 5.6 kHz
// reference gives 1,790; default 12 kHz gives 1,801).
func TestAcceptance2FixturePointCount(t *testing.T) {
	t.Parallel()
	pts := mustFixturePoints(t)
	if len(pts) < 1500 || len(pts) > 2100 {
		t.Errorf("got %d points at defaults, want between 1500 and 2100", len(pts))
	}
	t.Logf("fixture at default params: %d points", len(pts))
}

// Acceptance test 3 (SPEC.md section 10, card R2.5): in the 900 to 2200 Hz
// band, the half-second mean bearing at 14.0 s has elevation above 50 degrees
// (the pass overhead).
func TestAcceptance3OverheadPassElevation(t *testing.T) {
	t.Parallel()
	pts := mustFixturePoints(t)
	az, el, _, n := MeanBearing(pts, 14.0, 14.5, 900, 2200)
	if n == 0 {
		t.Fatal("no points in 14.0..14.5 s, 900..2200 Hz")
	}
	if el <= 50 {
		t.Errorf("mean elevation at 14.0..14.5 s is %+.1f deg (az %+.1f, n %d), want > 50 deg", el, az, n)
	}
	t.Logf("14.0..14.5 s (900..2200 Hz): az %+.1f deg, el %+.1f deg (%d points)", az, el, n)
}

// Acceptance test 4 (SPEC.md section 10, card R2.5): between 7.0 s and 11.0 s
// the mean bearing's azimuth in 900 to 2200 Hz increases monotonically when
// unwrapped, by between 250 and 360 degrees (most of one lap, anticlockwise;
// the reference gives 318 degrees).
func TestAcceptance4MonotonicAzimuthLap(t *testing.T) {
	t.Parallel()
	pts := mustFixturePoints(t)
	steps := []float64{7.0, 7.5, 8.0, 8.5, 9.0, 9.5, 10.0, 10.5, 11.0}
	var prevAz, total float64
	for i, start := range steps {
		az, _, _, n := MeanBearing(pts, start, start+0.5, 900, 2200)
		if n == 0 {
			t.Fatalf("t %.1f..%.1f s: no points in 900..2200 Hz", start, start+0.5)
		}
		if i > 0 {
			delta := angDiff(az, prevAz)
			if delta <= 0 {
				t.Errorf("t %.1f -> %.1f s: unwrapped azimuth did not rise (%+.1f -> %+.1f, delta %+.1f deg)",
					steps[i-1], start, prevAz, az, delta)
			}
			total += delta
		}
		prevAz = az
	}
	if total < 250 || total > 360 {
		t.Errorf("unwrapped azimuth sweep 7.0..11.0 s is %.1f deg, want 250 to 360 deg", total)
	}
	t.Logf("unwrapped azimuth sweep 7.0..11.0 s: %+.1f deg", total)
}

// Acceptance test 5 (SPEC.md section 10, card R2.5): a synthetic plane wave
// from each of a set of directions is recovered within 1 degree through the
// full WAV -> Open -> Analyse -> MeanBearing pipeline.
func TestAcceptance5SyntheticPlaneWaves(t *testing.T) {
	t.Parallel()
	tracks := []string{"FLU", "FRD", "BLD", "BRU"}
	dirs := [][2]float64{
		{0, 0},
		{90, 0},
		{-90, 0},
		{180, 0},
		{45, 30},
		{-120, -20},
		{10, 75},
		{-45, -45},
	}
	for _, dir := range dirs {
		r := mustOpen(t, planeWave(t, dir[0], dir[1], tracks, tracks))
		l, err := r.Info().Layout()
		if err != nil {
			t.Fatal(err)
		}
		pts, err := Analyse(t.Context(), r, l, DefaultParams(48000))
		if err != nil {
			t.Fatalf("az %+.0f el %+.0f: %v", dir[0], dir[1], err)
		}
		az, el, _, n := MeanBearing(pts, 0, 3, 900, 1100)
		if n == 0 {
			t.Fatalf("az %+.0f el %+.0f: no points recovered", dir[0], dir[1])
		}
		if d := math.Abs(angDiff(az, dir[0])); d > 1 && math.Abs(dir[1]) < 89 {
			t.Errorf("source az %+.0f el %+.0f: got az %+.2f (error %.2f deg, want <= 1)", dir[0], dir[1], az, d)
		}
		if d := math.Abs(el - dir[1]); d > 1 {
			t.Errorf("source az %+.0f el %+.0f: got el %+.2f (error %.2f deg, want <= 1)", dir[0], dir[1], el, d)
		}
	}
}

// Acceptance test 7 (SPEC.md section 10, card R3.3): over 7.5 to 8.5 s, in
// the 900 to 2200 Hz band, a cardioid beam (pattern 0.5) aimed at the source
// (azimuth -60, elevation +3) is at least 8 dB louder than the same beam aimed
// the opposite way (azimuth 120, elevation -3). Reference gives 13.1 dB; with
// pattern 0.25 (hypercardioid, which has a rear lobe) reference gives 5.3 dB.
func TestAcceptance7BeamFrontToBack(t *testing.T) {
	t.Parallel()
	r := mustOpen(t, fixtureWAV)
	l, err := r.Info().Layout()
	if err != nil {
		t.Fatal(err)
	}
	rms := func(az, el, pattern float64) float64 {
		p := DefaultRenderParams()
		p.From = 7.5
		p.Duration = 1.0
		p.Mode = RenderBeam
		p.Az = az
		p.El = el
		p.Pattern = pattern
		p.BandLoHz = 900
		p.BandHiHz = 2200
		p.AutoGain = false
		p.GainDB = 0
		a, err := Render(t.Context(), r, l, p)
		if err != nil {
			t.Fatalf("render az=%v el=%v pat=%v: %v", az, el, pattern, err)
		}
		var sum float64
		for _, s := range a.Samples {
			v := float64(s) / 32768
			sum += v * v
		}
		return math.Sqrt(sum / float64(len(a.Samples)))
	}
	cardFwd := rms(-60, 3, 0.5)
	cardBack := rms(120, -3, 0.5)
	cardDB := 20 * math.Log10(cardFwd/cardBack)
	if cardDB < 8.0 {
		t.Errorf("cardioid (0.5) front-to-back = %.2f dB, want >= 8.0 dB", cardDB)
	}

	hyperFwd := rms(-60, 3, 0.25)
	hyperBack := rms(120, -3, 0.25)
	hyperDB := 20 * math.Log10(hyperFwd/hyperBack)
	if hyperDB < 3.0 || hyperDB > 8.0 {
		t.Errorf("hypercardioid (0.25) front-to-back = %.2f dB, want near 5.3 dB (3 to 8 dB)", hyperDB)
	}
	t.Logf("7.5..8.5 s (900..2200 Hz): cardioid (0.5) = %.2f dB (ref 13.1 dB), hypercardioid (0.25) = %.2f dB (ref 5.3 dB)",
		cardDB, hyperDB)
}
