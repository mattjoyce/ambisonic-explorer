package ambi

import (
	"context"
	"encoding/binary"
	"math"
	"os"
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
			pFull.From, pFull.To = 0, tc.end
			full, err := Render(t.Context(), r, l, pFull)
			if err != nil {
				t.Fatal(err)
			}
			pA := base
			pA.From, pA.To = 0, tc.split
			partA, err := Render(t.Context(), r, l, pA)
			if err != nil {
				t.Fatal(err)
			}
			pB := base
			pB.From, pB.To = tc.split, tc.end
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

// TestRender44100MillisecondJoins verifies H1: at 44.1 kHz, arbitrary
// millisecond split points (such as a=0.001, b=0.036, c=0.100) join
// sample-for-sample with zero dropped or duplicated samples.
func TestRender44100MillisecondJoins(t *testing.T) {
	t.Parallel()
	const sr = 44100
	path := synthToneWAV(t, sr, sr/4, func(i int) (float64, float64, float64) {
		tm := float64(i) / sr
		return -30, 10, 0.25 * math.Sin(2*math.Pi*1000*tm)
	})
	r := mustOpen(t, path)
	l, err := r.Info().Layout()
	if err != nil {
		t.Fatal(err)
	}
	base := DefaultRenderParams()
	base.Mode = RenderBeam
	base.Az, base.El = -30, 10
	base.AutoGain = false
	base.GainDB = 0

	splits := [][3]float64{
		{0.001, 0.036, 0.100},
		{0.003, 0.047, 0.119},
		{0.017, 0.083, 0.151},
	}
	for _, sp := range splits {
		pFull := base
		pFull.From, pFull.To = sp[0], sp[2]
		full, err := Render(t.Context(), r, l, pFull)
		if err != nil {
			t.Fatal(err)
		}
		pA := base
		pA.From, pA.To = sp[0], sp[1]
		partA, err := Render(t.Context(), r, l, pA)
		if err != nil {
			t.Fatal(err)
		}
		pB := base
		pB.From, pB.To = sp[1], sp[2]
		partB, err := Render(t.Context(), r, l, pB)
		if err != nil {
			t.Fatal(err)
		}
		joined := append(slices.Clone(partA.Samples), partB.Samples...)
		if !slices.Equal(joined, full.Samples) {
			t.Fatalf("44.1 kHz split %v: joined len=%d != full len=%d or sample mismatch", sp, len(joined), len(full.Samples))
		}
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

func synthFloatWAV(t *testing.T, sr, frames int, fn func(i int) [4]float32) string {
	t.Helper()
	data := make([]byte, 0, frames*4*4)
	for n := range frames {
		for _, v := range fn(n) {
			data = binary.LittleEndian.AppendUint32(data, math.Float32bits(v))
		}
	}
	return newWAV("RIFF").zoomBext("FLU", "FRD", "BLD", "BRU").fmtRaw(3, 4, sr, 4*4, 32).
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

// TestRenderHighSampleRateFIRScaling verifies H4: at 96 kHz the FIR scales its
// tap count to preserve the 42.7 ms impulse length, keeping strong stopband
// rejection at 80 Hz with a 150 Hz high-pass.
func TestRenderHighSampleRateFIRScaling(t *testing.T) {
	t.Parallel()
	const sr = 96000
	path := synthToneWAV(t, sr, sr/2, func(i int) (float64, float64, float64) {
		tm := float64(i) / sr
		return 0, 0, 0.5 * math.Sin(2*math.Pi*80*tm)
	})
	r := mustOpen(t, path)
	l, err := r.Info().Layout()
	if err != nil {
		t.Fatal(err)
	}
	p := DefaultRenderParams()
	p.Mode = RenderOmni
	p.HighpassHz = 150
	p.AutoGain = false
	p.GainDB = 0
	out, err := Render(t.Context(), r, l, p)
	if err != nil {
		t.Fatal(err)
	}
	// Trim edge transients (first/last 50 ms) and measure 80 Hz rejection.
	trim := sr / 20
	mid := out.Samples[trim : len(out.Samples)-trim]
	rms := rmsChannel(mid, 1, 0)
	// Input W/2 RMS of 0.5*sin is ~0.3536 (about -9 dBFS). Expect > 40 dB attenuation (< -49 dBFS).
	attDB := 20 * math.Log10(max(rms, 1e-9)/0.3536)
	if attDB > -40 {
		t.Errorf("96 kHz 150 Hz HPF attenuation at 80 Hz = %.1f dB, want < -40 dB", attDB)
	}
}

// TestRenderStreamMatchesMemoryAndPermissions verifies A2, A4, A5: RenderToWAV
// streams byte-for-byte identically to Render().WAV(), writes mode 0644, and
// rejects unwritable destinations upfront.
func TestRenderStreamMatchesMemoryAndPermissions(t *testing.T) {
	t.Parallel()
	r := mustOpen(t, fixtureWAV)
	l, err := r.Info().Layout()
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []RenderMode{RenderBeam, RenderStereoWide} {
		p := DefaultRenderParams()
		p.Mode = mode
		p.Az, p.El = -60, 3
		p.From, p.To = 7.5, 9.0
		mem, err := Render(t.Context(), r, l, p)
		if err != nil {
			t.Fatal(err)
		}
		wantBytes, err := mem.WAV()
		if err != nil {
			t.Fatal(err)
		}
		outPath := filepath.Join(t.TempDir(), string(mode)+".wav")
		stats, err := RenderToWAV(t.Context(), r, l, p, outPath)
		if err != nil {
			t.Fatal(err)
		}
		if stats != mem.RenderStats {
			t.Fatalf("%s: RenderToWAV stats %+v != Render stats %+v", mode, stats, mem.RenderStats)
		}
		gotBytes, err := os.ReadFile(outPath)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(gotBytes, wantBytes) {
			t.Fatalf("%s: streamed WAV (%d B) differs from in-memory WAV (%d B)", mode, len(gotBytes), len(wantBytes))
		}
		st, err := os.Stat(outPath)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o644 {
			t.Errorf("%s: file mode = %o, want 0644", mode, st.Mode().Perm())
		}
	}
	// Missing parent directory fails upfront.
	p := DefaultRenderParams()
	p.From, p.To = 0, 1
	if _, err := RenderToWAV(t.Context(), r, l, p, filepath.Join(t.TempDir(), "no-such-dir", "out.wav")); err == nil {
		t.Fatal("expected error for missing output directory")
	}
}

// TestRenderNonFiniteAndGlitchAutoGain verifies A6: NaN/Inf source samples are
// counted in NonFinite (not Limited), and a single huge float glitch does not
// collapse EstimateAutoGain to -12 dB.
func TestRenderNonFiniteAndGlitchAutoGain(t *testing.T) {
	t.Parallel()
	const sr = 48000
	path := synthFloatWAV(t, sr, sr/2, func(i int) [4]float32 {
		tm := float64(i) / sr
		s := 0.1 * math.Sin(2*math.Pi*1000*tm)
		flu, frd, bld, bru := capsuleSignals(0, 0, s)
		if i == 10000 {
			flu = float32(math.NaN())
		}
		if i == 12000 {
			frd = 1e30
		}
		return [4]float32{flu, frd, bld, bru}
	})
	r := mustOpen(t, path)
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
	if gainDB < 15 || gainDB > 21 {
		t.Errorf("auto-gain with 1e30 glitch and NaN = %+.2f dB, want ~18 dB", gainDB)
	}

	p := DefaultRenderParams()
	p.Mode = RenderOmni
	p.AutoGain = false
	p.GainDB = 0
	out, err := Render(t.Context(), r, l, p)
	if err != nil {
		t.Fatal(err)
	}
	if out.NonFinite != 1 {
		t.Errorf("NonFinite = %d, want 1", out.NonFinite)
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

func TestRenderValidationHugeTimesAndCancel(t *testing.T) {
	t.Parallel()
	r := mustOpen(t, fixtureWAV)
	l, err := r.Info().Layout()
	if err != nil {
		t.Fatal(err)
	}
	base := DefaultRenderParams()
	base.To = 0.5
	cases := []struct {
		name string
		mod  func(*RenderParams)
		want string
	}{
		{"bad_mode", func(p *RenderParams) { p.Mode = "quad" }, "render mode"},
		{"pattern_low", func(p *RenderParams) { p.Pattern = 0.1 }, "beam pattern"},
		{"pattern_high", func(p *RenderParams) { p.Pattern = 1.2 }, "beam pattern"},
		{"bad_az_nan", func(p *RenderParams) { p.Az = math.NaN() }, "azimuth"},
		{"bad_el", func(p *RenderParams) { p.El = 95 }, "elevation"},
		{"neg_from", func(p *RenderParams) { p.From = -1 }, "render start"},
		{"past_end", func(p *RenderParams) { p.From = 99; p.To = 0 }, "past the end"},
		{"huge_from_1e300", func(p *RenderParams) { p.From = 1e300; p.To = 0 }, "past the end"},
		{"huge_from_1e19", func(p *RenderParams) { p.From = 1e19; p.To = 0 }, "past the end"},
		{"bad_band", func(p *RenderParams) { p.BandLoHz, p.BandHiHz = 2000, 1000 }, "must exceed"},
		{"hp_too_low", func(p *RenderParams) { p.HighpassHz = 5 }, "at least 20 Hz"},
		{"band_too_narrow", func(p *RenderParams) { p.BandLoHz, p.BandHiHz = 1000, 1010 }, "narrower than 50 Hz"},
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

	// A1: To=1e300 clamps cleanly to the end of the file without panicking on amd64.
	pHugeTo := DefaultRenderParams()
	pHugeTo.Mode = RenderOmni
	pHugeTo.AutoGain = false
	pHugeTo.From = 24.5
	pHugeTo.To = 1e300
	got, err := Render(t.Context(), r, l, pHugeTo)
	if err != nil {
		t.Fatalf("To=1e300 failed: %v", err)
	}
	wantFrames := int(r.Info().Frames - int64(math.Round(24.5*float64(r.Info().SampleRate))))
	if got.Frames != wantFrames {
		t.Fatalf("To=1e300 frames = %d, want %d", got.Frames, wantFrames)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Render(ctx, r, l, base); err == nil {
		t.Fatal("expected error on cancelled context")
	}
}

func TestRenderFramesExactJoin(t *testing.T) {
	t.Parallel()
	r := mustOpen(t, fixtureWAV)
	l, err := r.Info().Layout()
	if err != nil {
		t.Fatal(err)
	}
	p := DefaultRenderParams()
	p.Mode = RenderBeam
	p.Az = -60
	p.El = 3
	p.Pattern = 0.5
	p.AutoGain = false
	p.GainDB = 18

	const start int64 = 12345
	const part1 = 33333
	const part2 = 62667
	whole, err := RenderFrames(t.Context(), r, l, p, start, part1+part2)
	if err != nil {
		t.Fatalf("whole RenderFrames: %v", err)
	}
	a, err := RenderFrames(t.Context(), r, l, p, start, part1)
	if err != nil {
		t.Fatalf("part1 RenderFrames: %v", err)
	}
	b, err := RenderFrames(t.Context(), r, l, p, start+part1, part2)
	if err != nil {
		t.Fatalf("part2 RenderFrames: %v", err)
	}
	if a.Frames != part1 || b.Frames != part2 || whole.Frames != part1+part2 {
		t.Fatalf("frames mismatch: %d + %d vs %d", a.Frames, b.Frames, whole.Frames)
	}
	joined := make([]int16, 0, len(a.Samples)+len(b.Samples))
	joined = append(joined, a.Samples...)
	joined = append(joined, b.Samples...)
	for i := range whole.Samples {
		if joined[i] != whole.Samples[i] {
			t.Fatalf("sample %d differs: joined=%d whole=%d", i, joined[i], whole.Samples[i])
		}
	}

	// Tail clamp at EOF.
	tailStart := r.Info().Frames - 500
	tail, err := RenderFrames(t.Context(), r, l, p, tailStart, 2000)
	if err != nil {
		t.Fatalf("tail RenderFrames: %v", err)
	}
	if tail.Frames != 500 {
		t.Fatalf("tail frames = %d, want 500", tail.Frames)
	}
	// Bounds rejections.
	if _, err := RenderFrames(t.Context(), r, l, p, -1, 100); err == nil {
		t.Fatal("expected error for negative startFrame")
	}
	if _, err := RenderFrames(t.Context(), r, l, p, r.Info().Frames, 100); err == nil {
		t.Fatal("expected error for startFrame == info.Frames")
	}
	if _, err := RenderFrames(t.Context(), r, l, p, 0, 0); err == nil {
		t.Fatal("expected error for frames == 0")
	}
}
