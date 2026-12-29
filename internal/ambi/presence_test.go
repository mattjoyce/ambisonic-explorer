package ambi

import (
	"math"
	"math/rand/v2"
	"os"
	"testing"
	"time"
)

func TestPresenceDetectsPulsedToneAndBearing(t *testing.T) {
	t.Parallel()
	const sr = 48000
	const durS = 10
	const toneHz = 1880.0
	const wantAz = -70.0
	const wantEl = -15.0

	// Plane wave from (wantAz, wantEl) into upright H3-VR tetrahedral capsules:
	// capsule response = 0.5 * (1 + u.n) where n are the four tetrahedral unit vectors.
	ux, uy, uz := Unit(wantAz, wantEl)
	invS3 := 1.0 / math.Sqrt(3)
	gFLU := 0.5 * (1.0 + (ux+uy+uz)*invS3)
	gFRD := 0.5 * (1.0 + (ux-uy-uz)*invS3)
	gBLD := 0.5 * (1.0 + (-ux+uy-uz)*invS3)
	gBRU := 0.5 * (1.0 + (-ux-uy+uz)*invS3)

	rng := rand.New(rand.NewPCG(42, 99))
	path := writeSyntheticAFormatWAV(t, sr, sr*durS, func(i int) (float64, float64, float64, float64) {
		tt := float64(i) / sr
		n0 := (rng.Float64()*2 - 1) * 0.004
		n1 := (rng.Float64()*2 - 1) * 0.004
		n2 := (rng.Float64()*2 - 1) * 0.004
		n3 := (rng.Float64()*2 - 1) * 0.004
		var s float64
		if (tt >= 1.0 && tt < 4.0) || (tt >= 7.0 && tt < 10.0) {
			s = 0.25 * math.Sin(2*math.Pi*toneHz*tt)
		}
		return n0 + s*gFLU, n1 + s*gFRD, n2 + s*gBLD, n3 + s*gBRU
	})

	r := mustOpen(t, path)
	layout, err := r.Info().Layout()
	if err != nil {
		t.Fatal(err)
	}
	params := DefaultPresenceParams(toneHz)
	res1, err := Presence(t.Context(), r, layout, params, 1)
	if err != nil {
		t.Fatal(err)
	}
	res4, err := Presence(t.Context(), r, layout, params, 4)
	if err != nil {
		t.Fatal(err)
	}
	if len(res1.Rows) != durS || len(res4.Rows) != durS {
		t.Fatalf("rows len = %d / %d, want %d", len(res1.Rows), len(res4.Rows), durS)
	}
	for i := range res1.Rows {
		r1, r4 := res1.Rows[i], res4.Rows[i]
		if r1.TimeS != r4.TimeS || r1.ExcessDB != r4.ExcessDB || r1.PeakHz != r4.PeakHz || r1.On != r4.On {
			t.Fatalf("row %d differs across workers: %+v vs %+v", i, r1, r4)
		}
		if (r1.AzDeg == nil) != (r4.AzDeg == nil) || (r1.AzDeg != nil && *r1.AzDeg != *r4.AzDeg) {
			t.Fatalf("row %d AzDeg differs across workers", i)
		}
		if !r1.On && (r1.AzDeg != nil || r1.ElDeg != nil || r1.Direct != nil) {
			t.Fatalf("off row %d should omit bearing fields, got %+v", i, r1)
		}
	}
	if len(res1.Intervals) != 2 {
		t.Fatalf("intervals = %+v, want 2 intervals [1..4] and [7..10]", res1.Intervals)
	}
	iv0, iv1 := res1.Intervals[0], res1.Intervals[1]
	if iv0.FromS != 1 || iv0.ToS != 4 || iv1.FromS != 7 || iv1.ToS != 10 {
		t.Fatalf("unexpected intervals: %+v", res1.Intervals)
	}
	if angleDiffDeg(iv0.AzDeg, wantAz) > 2.0 || math.Abs(iv0.ElDeg-wantEl) > 2.0 {
		t.Fatalf("bearing = (%.1f, %.1f), want (%.1f, %.1f)", iv0.AzDeg, iv0.ElDeg, wantAz, wantEl)
	}
	if math.Abs(iv0.MedianHz-toneHz) > 12.0 {
		t.Fatalf("median Hz = %.1f, want ~%.1f", iv0.MedianHz, toneHz)
	}
	if res1.Rows[3].Direct == nil || *res1.Rows[3].Direct < 0.9 {
		t.Fatalf("directness during clean plane wave = %v, want >= 0.9", res1.Rows[3].Direct)
	}
}

func TestPresenceValidatesParams(t *testing.T) {
	t.Parallel()
	r := mustOpen(t, fixtureWAV)
	layout, err := r.Info().Layout()
	if err != nil {
		t.Fatal(err)
	}
	cases := []PresenceParams{
		{CenterHz: 5},
		{CenterHz: 25000},
		{CenterHz: 1880, ThresholdDB: 80},
		{CenterHz: 1880, FromS: 10, ToS: 5},
		{CenterHz: 1880, FromS: -1},
	}
	for _, p := range cases {
		if _, err := Presence(t.Context(), r, layout, p, 1); err == nil {
			t.Fatalf("expected error for params %+v", p)
		}
	}
}

func TestBarkHutsPresenceAndSpec(t *testing.T) {
	if os.Getenv("AMBIX_FULL_VERIFY") != "1" {
		t.Skip("set AMBIX_FULL_VERIFY=1 to run full-recording R7.1/R7.5 verification")
	}
	if _, err := os.Stat(*recording); err != nil {
		t.Skipf("no recording at %s", *recording)
	}
	r := mustOpen(t, *recording)
	layout, err := r.Info().Layout()
	if err != nil {
		t.Fatal(err)
	}

	t0 := time.Now()
	p := DefaultPresenceParams(1880)
	p.FromS = 1420
	p.ToS = 2020
	pres, err := Presence(t.Context(), r, layout, p, 4)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("Presence(1880 Hz, 1420..2020 s) took %v, %d intervals:", time.Since(t0).Round(time.Millisecond), len(pres.Intervals))
	for _, iv := range pres.Intervals {
		t.Logf("  %6.0f - %6.0f s (%4.0f s) peak=%5.1f dB f=%.0f Hz az=%+6.1f° el=%+5.1f°",
			iv.FromS, iv.ToS, iv.DurationS, iv.PeakDB, iv.MedianHz, iv.AzDeg, iv.ElDeg)
	}

	t1 := time.Now()
	rng, err := EstimateSpecRange(t.Context(), r, layout)
	if err != nil {
		t.Fatal(err)
	}
	tRange := time.Since(t1)
	// Tile covering 1439 s at zoom 0 is index 23 (1380..1440 s) and 24 (1440..1500 s).
	t2 := time.Now()
	tile24, err := RenderSpecTile(t.Context(), r, layout, 0, 24, rng)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("Spec range=%+v (%v), RenderSpecTile(z=0, idx=24, %d bytes) took %v",
		rng, tRange.Round(time.Millisecond), len(tile24), time.Since(t2).Round(time.Millisecond))
}
