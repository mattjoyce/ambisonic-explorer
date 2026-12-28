package ambi

import (
	"context"
	"encoding/binary"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestRenderAdjacentJoinsSampleExactly verifies R3.3's join criterion:
// rendering [0, 2 s) and [2, 4 s) concatenates bit-for-bit identically to
// rendering [0, 4 s), for every mode, filter setting, and arbitrary split
// points not aligned to FFT block boundaries.
func TestRenderAdjacentJoinsSampleExactly(t *testing.T) {
	t.Parallel()
	r := mustOpen(t, fixtureWAV)
	l, err := r.Info().Layout()
	if err != nil {
		t.Fatal(err)
	}
	gainDB, err := EstimateAutoGain(t.Context(), r, l, AutoGainParams{
		HighpassHz: 150,
		Percentile: 99.9,
		LimitDBFS:  -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("fixture EstimateAutoGain (99.9th pct -> -1 dBFS): %+.2f dB", gainDB)

	modes := []struct {
		name  string
		mode  RenderMode
		hp    float64
		bLo   float64
		bHi   float64
		split float64
		end   float64
	}{
		{"omni_0_2_4", RenderOmni, 150, 0, 0, 2.0, 4.0},
		{"stereo_wide_0_2_4", RenderStereoWide, 150, 0, 0, 2.0, 4.0},
		{"stereo_narrow_0_2_4", RenderStereoNarrow, 150, 0, 0, 2.0, 4.0},
		{"beam_0_2_4", RenderBeam, 150, 0, 0, 2.0, 4.0},
		{"beam_bandpass_unaligned", RenderBeam, 150, 900, 2200, 1.37, 3.11},
		{"omni_nofilter", RenderOmni, 0, 0, 0, 2.0, 4.0},
	}
	for _, tc := range modes {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			base := DefaultRenderParams()
			base.Mode = tc.mode
			base.Az = -60
			base.El = 3
			base.Pattern = 0.5
			base.HighpassHz = tc.hp
			base.BandLoHz = tc.bLo
			base.BandHiHz = tc.bHi
			base.AutoGain = false
			base.GainDB = gainDB

			pFull := base
			pFull.From, pFull.Duration = 0, tc.end
			full, err := Render(t.Context(), r, l, pFull)
			if err != nil {
				t.Fatal(err)
			}
			pA := base
			pA.From, pA.Duration = 0, tc.split
			partA, err := Render(t.Context(), r, l, pA)
			if err != nil {
				t.Fatal(err)
			}
			pB := base
			pB.From, pB.Duration = tc.split, tc.end-tc.split
			partB, err := Render(t.Context(), r, l, pB)
			if err != nil {
				t.Fatal(err)
			}
			joined := append(slices.Clone(partA.Samples), partB.Samples...)
			if !slices.Equal(joined, full.Samples) {
				t.Fatalf("joined len=%d != full len=%d or sample mismatch", len(joined), len(full.Samples))
			}
		})
	}
}

func synthToneWAV(t *testing.T, sr, frames int, fn func(i int) (az, el, s float64)) string {
	t.Helper()
	data := make([]byte, 0, frames*4*2)
	for n := range frames {
		az, el, s := fn(n)
		flu, frd, bld, bru := capsuleSignals(az, el, s)
		for _, v := range [4]float32{flu, frd, bld, bru} {
			data = binary.LittleEndian.AppendUint16(data, uint16(int16(max(-32768, min(32767, math.Round(float64(v)*32767))))))
		}
	}
	return newWAV("RIFF").zoomBext("FLU", "FRD", "BLD", "BRU").fmtChunk(sr, 4).
		chunk("data", uint32(len(data)), data).write(t)
}

func rmsChannel(samples []int16, nCh, ch int) float64 {
	var sum float64
	n := len(samples) / nCh
	for i := range n {
		v := float64(samples[i*nCh+ch]) / 32768
		sum += v * v
	}
	return math.Sqrt(sum / float64(n))
}

func TestRenderStereoLeftRightAndFilters(t *testing.T) {
	t.Parallel()
	const sr = 48000
	// Source on the left (+90 deg): 1 kHz tone plus strong 40 Hz handling rumble.
	path := synthToneWAV(t, sr, sr, func(i int) (float64, float64, float64) {
		tm := float64(i) / sr
		s := 0.1*math.Sin(2*math.Pi*1000*tm) + 0.6*math.Sin(2*math.Pi*40*tm)
		return 90, 0, s
	})
	r := mustOpen(t, path)
	l, err := r.Info().Layout()
	if err != nil {
		t.Fatal(err)
	}

	// Stereo wide (+90/-90 cardioids): left channel should see full source, right is in the cardioid null.
	p := DefaultRenderParams()
	p.Mode = RenderStereoWide
	p.HighpassHz = 150
	p.AutoGain = false
	p.GainDB = 0
	st, err := Render(t.Context(), r, l, p)
	if err != nil {
		t.Fatal(err)
	}
	if st.Channels != 2 || st.Frames != sr {
		t.Fatalf("stereo wide: ch=%d frames=%d, want 2, %d", st.Channels, st.Frames, sr)
	}
	leftRMS := rmsChannel(st.Samples, 2, 0)
	rightRMS := rmsChannel(st.Samples, 2, 1)
	if ratio := 20 * math.Log10(leftRMS/max(rightRMS, 1e-9)); ratio < 30 {
		t.Errorf("stereo-wide +90° source L/R ratio = %.1f dB, want > 30 dB", ratio)
	}

	// Stereo narrow (+45/-45 cardioids): left still clearly louder than right.
	p.Mode = RenderStereoNarrow
	sn, err := Render(t.Context(), r, l, p)
	if err != nil {
		t.Fatal(err)
	}
	lNarrow := rmsChannel(sn.Samples, 2, 0)
	rNarrow := rmsChannel(sn.Samples, 2, 1)
	if ratio := 20 * math.Log10(lNarrow/max(rNarrow, 1e-9)); ratio < 12 {
		t.Errorf("stereo-narrow +90° source L/R ratio = %.1f dB, want > 12 dB", ratio)
	}

	// Auto-gain must ignore the huge 40 Hz rumble (< 150 Hz) and boost the 0.1 amplitude 1 kHz tone by ~18 dB!
	gainDB, err := EstimateAutoGain(t.Context(), r, l, AutoGainParams{
		HighpassHz: 0, // even when HPF is requested 0, auto-gain keeps <150 Hz out
		Percentile: 99.9,
		LimitDBFS:  -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if gainDB < 15 || gainDB > 21 {
		t.Errorf("auto-gain with huge 40 Hz rumble = %+.2f dB, want ~18 dB (rumble should be excluded)", gainDB)
	}
}

func TestRenderLimiterAndWAVRoundTrip(t *testing.T) {
	t.Parallel()
	const sr = 48000
	path := synthToneWAV(t, sr, sr/2, func(i int) (float64, float64, float64) {
		tm := float64(i) / sr
		return 0, 0, 0.5 * math.Sin(2*math.Pi*1000*tm)
	})
	r := mustOpen(t, path)
	l, err := r.Info().Layout()
	if err != nil {
		t.Fatal(err)
	}
	p := DefaultRenderParams()
	p.Mode = RenderOmni
	p.AutoGain = false
	p.GainDB = 24 // drives well past -1 dBFS ceiling
	p.LimitDBFS = -1
	out, err := Render(t.Context(), r, l, p)
	if err != nil {
		t.Fatal(err)
	}
	if out.Limited == 0 {
		t.Fatal("expected soft limiter to engage at +24 dB gain")
	}
	if out.PeakDBFS > -0.99 {
		t.Errorf("peak %.3f dBFS exceeded -1 dBFS ceiling", out.PeakDBFS)
	}
	wavPath := filepath.Join(t.TempDir(), "out.wav")
	if err := WriteWAV16(wavPath, out); err != nil {
		t.Fatal(err)
	}
	rd := mustOpen(t, wavPath)
	info := rd.Info()
	if info.SampleRate != sr || info.Channels != 1 || info.BitsPerSample != 16 || info.Frames != int64(out.Frames) {
		t.Fatalf("round-trip WAV info = %+v", info)
	}
	got := make([]float32, out.Frames)
	if err := rd.ReadFrames(0, got); err != nil {
		t.Fatal(err)
	}
	for i, s := range out.Samples {
		want := float32(s) / 32768
		if math.Abs(float64(got[i]-want)) > 1e-4 {
			t.Fatalf("sample %d: got %v want %v", i, got[i], want)
		}
	}
}

func TestRenderValidationAndCancel(t *testing.T) {
	t.Parallel()
	r := mustOpen(t, fixtureWAV)
	l, err := r.Info().Layout()
	if err != nil {
		t.Fatal(err)
	}
	base := DefaultRenderParams()
	base.Duration = 0.5
	cases := []struct {
		name string
		mod  func(*RenderParams)
		want string
	}{
		{"bad_mode", func(p *RenderParams) { p.Mode = "quad" }, "render mode"},
		{"pattern_low", func(p *RenderParams) { p.Pattern = 0.1 }, "beam pattern"},
		{"pattern_high", func(p *RenderParams) { p.Pattern = 1.2 }, "beam pattern"},
		{"bad_el", func(p *RenderParams) { p.El = 95 }, "elevation"},
		{"neg_from", func(p *RenderParams) { p.From = -1 }, "render start"},
		{"past_end", func(p *RenderParams) { p.From = 99 }, "past the end"},
		{"bad_band", func(p *RenderParams) { p.BandLoHz, p.BandHiHz = 2000, 1000 }, "must exceed"},
		{"bad_limit", func(p *RenderParams) { p.LimitDBFS = 1 }, "limiter ceiling"},
		{"bad_pct", func(p *RenderParams) { p.AutoGainPercentile = 0 }, "percentile"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := base
			tc.mod(&p)
			_, err := Render(t.Context(), r, l, p)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got err=%v, want containing %q", err, tc.want)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Render(ctx, r, l, base); err == nil {
		t.Fatal("expected error on cancelled context")
	}
}
