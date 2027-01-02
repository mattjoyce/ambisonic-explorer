package ambi

import (
	"math"
	"testing"
)

// synthLivePlaneWave generates interleaved 4-channel float32 samples of a quiet
// background floor followed by a burst of a sinusoidal plane wave from (azDeg, elDeg).
func synthLivePlaneWave(sr int, layoutID string, azDeg, elDeg, freqHz float64, silenceFrames, toneFrames int) []float32 {
	ux, uy, uz := Unit(azDeg, elDeg)
	total := silenceFrames + toneFrames
	out := make([]float32, total*4)
	// Tiny deterministic pseudo-noise floor so rolling median is finite and well below the burst.
	const noiseAmp = 1e-4
	const toneAmp = 0.25
	state := uint32(0x12345678)
	nextNoise := func() float64 {
		state = state*1664525 + 1013904223
		return (float64(state>>8)/float64(1<<24) - 0.5) * 2 * noiseAmp
	}
	for i := range total {
		p := 0.0
		if i >= silenceFrames {
			p = toneAmp * math.Sin(2*math.Pi*freqHz*float64(i)/float64(sr))
		}
		var ch [4]float64
		switch layoutID {
		case "h3vr-a-upright":
			// Capsule directions (+1,+1,+1)/sqrt3, (+1,-1,-1)/sqrt3, (-1,+1,-1)/sqrt3, (-1,-1,+1)/sqrt3.
			invS3 := 1.0 / math.Sqrt(3)
			ch[0] = 0.5 * p * (1 + (ux+uy+uz)*invS3)
			ch[1] = 0.5 * p * (1 + (ux-uy-uz)*invS3)
			ch[2] = 0.5 * p * (1 + (-ux+uy-uz)*invS3)
			ch[3] = 0.5 * p * (1 + (-ux-uy+uz)*invS3)
		case "ambix":
			// ACN W Y Z X, SN3D.
			ch[0] = p
			ch[1] = p * uy
			ch[2] = p * uz
			ch[3] = p * ux
		case "fuma":
			// W X Y Z, W at -3 dB.
			ch[0] = p / math.Sqrt2
			ch[1] = p * ux
			ch[2] = p * uy
			ch[3] = p * uz
		default:
			panic("unknown test layout " + layoutID)
		}
		for c := range 4 {
			out[i*4+c] = float32(ch[c] + nextNoise())
		}
	}
	return out
}

func TestLiveProcessorPlaneWaveDirections(t *testing.T) {
	t.Parallel()
	const sr = 44100
	cases := []struct {
		name     string
		layoutID string
		az, el   float64
		freq     float64
	}{
		{"h3vr_front", "h3vr-a-upright", 0, 0, 1400},
		{"h3vr_left_up", "h3vr-a-upright", 65, 28, 1800},
		{"h3vr_back_right", "h3vr-a-upright", -135, -15, 1100},
		{"ambix_diag", "ambix", -40, 35, 1500},
		{"fuma_diag", "fuma", 120, 20, 1250},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			layout, err := LayoutByID(tc.layoutID)
			if err != nil {
				t.Fatalf("LayoutByID(%q): %v", tc.layoutID, err)
			}
			p := DefaultLiveParams(sr)
			lp, err := NewLiveProcessor(layout, p)
			if err != nil {
				t.Fatalf("NewLiveProcessor: %v", err)
			}
			if d := lp.NominalDelayMS(); d < 85 || d > 115 {
				t.Fatalf("NominalDelayMS = %.1f ms, want ~98 ms at 44.1 kHz", d)
			}
			// 0.6 s quiet baseline so rolling median locks onto floor, then 0.5 s plane wave.
			pcm := synthLivePlaneWave(sr, tc.layoutID, tc.az, tc.el, tc.freq, sr*6/10, sr*5/10)
			// Push in realistic 50 ms hops.
			var last LiveFrame
			var gotFrames int
			step := p.Hop * 4
			for off := 0; off < len(pcm); off += step {
				end := min(off+step, len(pcm))
				frames, err := lp.Push(pcm[off:end])
				if err != nil {
					t.Fatalf("Push: %v", err)
				}
				for _, fr := range frames {
					gotFrames++
					if len(fr.Points) > 0 {
						last = fr
					}
				}
			}
			if gotFrames < 10 {
				t.Fatalf("expected >= 10 live frames, got %d", gotFrames)
			}
			if last.Dominant == nil {
				t.Fatalf("expected dominant directional point during plane wave")
			}
			if len(last.Spec) != p.SpecBins {
				t.Fatalf("spec len = %d, want %d", len(last.Spec), p.SpecBins)
			}
			ux, uy, uz := Unit(tc.az, tc.el)
			dot := ux*float64(last.Dominant.X) + uy*float64(last.Dominant.Y) + uz*float64(last.Dominant.Z)
			if dot > 1 {
				dot = 1
			}
			angErr := math.Acos(dot) * 180 / math.Pi
			if angErr > 1.5 {
				gotAz, gotEl := AzEl(float64(last.Dominant.X), float64(last.Dominant.Y), float64(last.Dominant.Z))
				t.Fatalf("angle error %.2f deg (got az=%.1f el=%.1f, want az=%.1f el=%.1f)", angErr, gotAz, gotEl, tc.az, tc.el)
			}
			if last.Dominant.Direct < 0.95 {
				t.Fatalf("directness = %.3f, want >= 0.95 for clean plane wave", last.Dominant.Direct)
			}
		})
	}
}

func TestLiveProcessorNaNAndLayoutSwitch(t *testing.T) {
	t.Parallel()
	layoutA, _ := LayoutByID("h3vr-a-upright")
	layoutB, _ := LayoutByID("ambix")
	p := DefaultLiveParams(44100)
	lp, err := NewLiveProcessor(layoutA, p)
	if err != nil {
		t.Fatalf("NewLiveProcessor: %v", err)
	}
	bad := make([]float32, (p.N+p.Hop)*4)
	bad[0] = float32(math.NaN())
	bad[1] = float32(math.Inf(1))
	bad[2] = float32(math.Inf(-1))
	frames, err := lp.Push(bad)
	if err != nil {
		t.Fatalf("Push with non-finite samples failed: %v", err)
	}
	if len(frames) == 0 {
		t.Fatalf("expected at least 1 frame after N+Hop samples")
	}
	for ch := range 4 {
		if math.IsNaN(float64(frames[0].RMSDB[ch])) || math.IsNaN(float64(frames[0].PeakDB[ch])) {
			t.Fatalf("meter ch%d produced NaN", ch)
		}
	}
	if err := lp.SetLayout(layoutB); err != nil {
		t.Fatalf("SetLayout: %v", err)
	}
	if _, err := lp.Push([]float32{0, 0, 0}); err == nil {
		t.Fatalf("expected error on non-multiple-of-4 buffer")
	}
}

func TestLiveBeamRendererDirectionalSelectivity(t *testing.T) {
	t.Parallel()
	const sr = 44100
	layout, _ := LayoutByID("h3vr-a-upright")
	pcm := synthLivePlaneWave(sr, "h3vr-a-upright", 35, 10, 1200, 0, sr/2)

	rmsOf := func(cfg LiveBeamConfig) float64 {
		r, err := NewLiveBeamRenderer(sr, layout, cfg)
		if err != nil {
			t.Fatalf("NewLiveBeamRenderer: %v", err)
		}
		out := r.RenderBlock(pcm)
		// Measure second half after HPF settles.
		start := len(out) / 2
		var sum float64
		for i := start; i < len(out); i += 2 {
			v := float64(out[i]) / 32767.0
			sum += v * v
		}
		return math.Sqrt(sum / float64((len(out)-start)/2))
	}

	onAxis := rmsOf(LiveBeamConfig{
		Mode: RenderBeam, Az: 35, El: 10, Pattern: 0.5, HighpassHz: 150, AutoGain: false, GainDB: 0,
	})
	rearNull := rmsOf(LiveBeamConfig{
		Mode: RenderBeam, Az: -145, El: -10, Pattern: 0.5, HighpassHz: 150, AutoGain: false, GainDB: 0,
	})
	if onAxis <= 0.01 {
		t.Fatalf("on-axis RMS too low: %v", onAxis)
	}
	ratioDB := 20 * math.Log10(onAxis/math.Max(rearNull, 1e-9))
	if ratioDB < 20 {
		t.Fatalf("cardioid front-to-back ratio = %.1f dB, want >= 20 dB on synthetic plane wave", ratioDB)
	}
}

// liveChannelRMS renders pcm with cfg and returns the RMS of the left and
// right output channels over the second half, after the high-pass settles.
func liveChannelRMS(t *testing.T, sr int, pcm []float32, cfg LiveBeamConfig) (left, right float64) {
	t.Helper()
	layout, err := LayoutByID("h3vr-a-upright")
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewLiveBeamRenderer(sr, layout, cfg)
	if err != nil {
		t.Fatalf("NewLiveBeamRenderer: %v", err)
	}
	out := r.RenderBlock(pcm)
	start := len(out) / 2
	start -= start % 2
	var sl, sr2 float64
	for i := start; i < len(out); i += 2 {
		l, ri := float64(out[i])/32767.0, float64(out[i+1])/32767.0
		sl += l * l
		sr2 += ri * ri
	}
	n := float64((len(out) - start) / 2)
	return math.Sqrt(sl / n), math.Sqrt(sr2 / n)
}

// A sign-convention test (GOTCHAS 10 and 13): keep it. A source on the mic's
// left is louder in the left ear; with front and back swapped the picture is
// turned half a circle, so it is drawn on the right and must be heard there.
func TestLiveStereoLeftRightAndSwap(t *testing.T) {
	t.Parallel()
	const sr = 44100
	pcm := synthLivePlaneWave(sr, "h3vr-a-upright", 90, 0, 1200, 0, sr/2) // a source on the mic's left
	cfg := LiveBeamConfig{Mode: RenderStereoWide, Pattern: 0.5, HighpassHz: 150}

	l, r := liveChannelRMS(t, sr, pcm, cfg)
	if db := 20 * math.Log10(l/math.Max(r, 1e-9)); db < 20 {
		t.Fatalf("source on the left: left is %.1f dB above right, want at least 20", db)
	}
	cfg.SwapFrontBack = true
	l, r = liveChannelRMS(t, sr, pcm, cfg)
	if db := 20 * math.Log10(r/math.Max(l, 1e-9)); db < 20 {
		t.Fatalf("swapped: right is %.1f dB above left, want at least 20", db)
	}
}

// The beam's azimuth is mic-relative whether or not the picture is swapped:
// the page sends the bearing of the dot that was clicked. The renderer once
// added 180 degrees when swapped, which aimed the beam's null at the source.
func TestLiveBeamAimIsMicRelativeUnderSwap(t *testing.T) {
	t.Parallel()
	const sr = 44100
	pcm := synthLivePlaneWave(sr, "h3vr-a-upright", 35, 10, 1200, 0, sr/2)
	cfg := LiveBeamConfig{Mode: RenderBeam, Az: 35, El: 10, Pattern: 0.5, HighpassHz: 150}
	plain, _ := liveChannelRMS(t, sr, pcm, cfg)
	cfg.SwapFrontBack = true
	swapped, _ := liveChannelRMS(t, sr, pcm, cfg)
	if plain <= 0.01 {
		t.Fatalf("on-axis RMS too low: %v", plain)
	}
	if db := 20 * math.Log10(swapped/plain); math.Abs(db) > 0.1 {
		t.Fatalf("aimed at the source, swap changed the level by %.2f dB, want 0", db)
	}
}
