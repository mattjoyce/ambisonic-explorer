package config

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/mattjoyce/ambisonic-explorer/internal/ambi"
)

// Check refuses values that make no sense whatever the recording. Checks that
// need the file (a band inside its Nyquist frequency) happen where the file
// is known. Every failed check is reported, not only the first.
func (c Config) Check() error {
	a, t, au := c.Analysis, c.Tracker, c.Audio
	var errs []error
	bad := func(fail bool, key string, val any, want string) {
		if fail {
			errs = append(errs, fmt.Errorf("%s is %v: %s", key, val, want))
		}
	}
	bad(!(a.FLoHz >= 0 && a.FHiHz > a.FLoHz && !math.IsInf(a.FHiHz, 0)), "analysis.f_lo_hz to f_hi_hz", fmt.Sprintf("%g to %g Hz", a.FLoHz, a.FHiHz),
		"set a band with 0 <= f_lo_hz < f_hi_hz")
	bad(a.SNRdB < 0, "analysis.snr_db", a.SNRdB, "set 0 or more (10 worked)")
	bad(a.MinDirect <= 0 || a.MinDirect > 1, "analysis.min_direct", a.MinDirect, "set a value in (0, 1] (0.7 worked)")
	bad(a.Top < 1, "analysis.top", a.Top, "keep at least 1 bin a frame (12 worked)")
	bad(a.FrameRateHz <= 0 || a.FrameRateHz > 1000, "analysis.frame_rate_hz", a.FrameRateHz, "set a rate in (0, 1000] (10 worked)")
	bad(!powerOfTwo(a.FFTSizeAt48k, 256, 65536), "analysis.fft_size_at_48k", a.FFTSizeAt48k,
		"set a power of two from 256 to 65536 (4096 worked)")
	bad(a.Median != "file" && a.Median != "window", "analysis.median", strconv.Quote(a.Median), `set "file" or "window"`)
	bad(a.MedianStride < 1, "analysis.median_stride", a.MedianStride, "set 1 (every frame) or more")
	bad(!(a.MedianWindowS > 0 && a.MedianWindowS <= 300 && !math.IsInf(a.MedianWindowS, 0)),
		"analysis.median_window_s", a.MedianWindowS,
		"set a positive number of seconds up to 300 (for longer backgrounds, set analysis.median=file)")
	bad(t.F0LoHz <= 0 || t.F0HiHz <= t.F0LoHz, "tracker.f0_lo_hz to f0_hi_hz", fmt.Sprintf("%g to %g Hz", t.F0LoHz, t.F0HiHz),
		"set a range with 0 < f0_lo_hz < f0_hi_hz")
	if _, err := t.Excludes(); err != nil {
		errs = append(errs, err)
	}
	bad(t.Threshold <= 0, "tracker.threshold", t.Threshold, "set a positive score (3.4 worked)")
	bad(t.MinDirect < 0 || t.MinDirect > 1, "tracker.min_direct", t.MinDirect, "set a value in [0, 1] (0.35 worked)")
	bad(au.HighpassHz < 0 || (au.HighpassHz > 0 && au.HighpassHz < 20), "audio.highpass_hz", au.HighpassHz,
		"set 0 (off) or at least 20 Hz (150 is the default)")
	bad(au.AutoGainPercentile <= 0 || au.AutoGainPercentile > 100, "audio.auto_gain_percentile", au.AutoGainPercentile,
		"set a percentile in (0, 100]")
	bad(au.LimitDBFS > 0, "audio.limit_dbfs", au.LimitDBFS, "set 0 or below: full scale is the most a WAV can hold")
	bad(c.Server.Port < 0 || c.Server.Port > 65535, "server.port", c.Server.Port, "set 0 (pick a free port) or 1 to 65535")
	if len(errs) > 0 {
		return fmt.Errorf("configuration: %w", errors.Join(errs...))
	}
	return nil
}

func powerOfTwo(n, lo, hi int) bool { return n >= lo && n <= hi && n&(n-1) == 0 }

// Range is a frequency range in Hz, aliased to ambi.FreqRange so config and
// ambi share one type without manual conversion (Fable R3.5 review, H6).
type Range = ambi.FreqRange

// ParseExcludeHz parses comma-separated "lo-hi" frequency ranges in Hz.
func ParseExcludeHz(s string) ([]Range, error) {
	var out []Range
	for part := range strings.SplitSeq(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		lo, hi, ok := strings.Cut(part, "-")
		l, err1 := strconv.ParseFloat(strings.TrimSpace(lo), 64)
		h, err2 := strconv.ParseFloat(strings.TrimSpace(hi), 64)
		finite := !math.IsNaN(l) && !math.IsInf(l, 0) && !math.IsNaN(h) && !math.IsInf(h, 0)
		if !ok || err1 != nil || err2 != nil || !finite || l < 0 || h <= l {
			return nil, fmt.Errorf("exclude range %q: write each range as lo-hi in Hz, "+
				"such as \"1850-1910, 3700-3800\"", part)
		}
		out = append(out, Range{Lo: l, Hi: h})
	}
	return out, nil
}

// Excludes parses tracker.exclude_hz: comma-separated "lo-hi" ranges.
func (t Tracker) Excludes() ([]Range, error) {
	ranges, err := ParseExcludeHz(t.ExcludeHz)
	if err != nil {
		return nil, fmt.Errorf("tracker.exclude_hz: %w", err)
	}
	return ranges, nil
}

// Params returns the tone tracker settings for a file at sampleRate.
func (t Tracker) Params(sampleRate int) (ambi.TrackParams, error) {
	ex, err := t.Excludes()
	if err != nil {
		return ambi.TrackParams{}, err
	}
	p := ambi.DefaultTrackParams(sampleRate)
	p.F0Lo = t.F0LoHz
	p.F0Hi = t.F0HiHz
	p.Threshold = t.Threshold
	p.MinDirect = t.MinDirect
	p.Exclude = ex
	return p, nil
}

// RenderParams returns the audio renderer defaults populated from config.
func (au Audio) RenderParams() ambi.RenderParams {
	p := ambi.DefaultRenderParams()
	p.HighpassHz = au.HighpassHz
	p.AutoGainPercentile = au.AutoGainPercentile
	p.LimitDBFS = au.LimitDBFS
	return p
}

// Params returns the analysis settings for a file at sampleRate. The FFT
// length keeps the window's duration: fft_size_at_48k scaled to the rate and
// rounded to a power of two.
func (a Analysis) Params(sampleRate int) ambi.Params {
	var winS float64
	if a.Median == "window" {
		winS = a.MedianWindowS
	}
	return ambi.Params{
		N:             ambi.NearestPow2(a.FFTSizeAt48k * sampleRate / 48000),
		Hop:           int(math.Round(float64(sampleRate) / a.FrameRateHz)),
		FLo:           a.FLoHz,
		FHi:           a.FHiHz,
		SNRdB:         a.SNRdB,
		MinDirect:     a.MinDirect,
		TopPerFrame:   a.Top,
		MedianStride:  a.MedianStride,
		MedianWindowS: winS,
	}
}
