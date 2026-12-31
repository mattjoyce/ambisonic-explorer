package main

import (
	"flag"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"strings"
	"time"

	"github.com/mattjoyce/ambisonic-explorer/internal/ambi"
	"github.com/mattjoyce/ambisonic-explorer/internal/config"
)

type beamOptions struct {
	mode       string
	az, el     float64
	pattern    float64
	from, to   float64
	hp         float64
	bandLo     float64
	bandHi     float64
	gain       float64
	setAz      bool
	setEl      bool
	setPattern bool
	setHP      bool
	setGain    bool
	force      bool
	layoutID   string
	cf         configFlags
}

func beamCmd(args []string, e env) int {
	var opt beamOptions
	fs := newFlags("beam",
		"ambix beam <recording.wav> <out.wav> [--az DEG] [--el DEG] [--pattern 0.25..1] [--mode beam|omni|stereo|stereo-narrow] [--from S] [--to S] [--hp HZ] [--band-lo HZ] [--band-hi HZ] [--gain DB] [--force] [--layout ID] [--config FILE] [--set section.key=value]...",
		e.stderr)
	fs.StringVar(&opt.mode, "mode", "beam", "render mode: beam, omni, stereo (wide ±90°), stereo-wide or stereo-narrow (±45°)")
	fs.Float64Var(&opt.az, "az", 0, "beam azimuth in `DEGREES` (positive to the left)")
	fs.Float64Var(&opt.el, "el", 0, "beam elevation in `DEGREES` (positive up)")
	fs.Float64Var(&opt.pattern, "pattern", 0.5, "beam pattern from 0.25 (hypercardioid) through 0.5 (cardioid) to 1 (omni)")
	fs.Float64Var(&opt.from, "from", 0, "start time in `SECONDS` from the start of the file")
	fs.Float64Var(&opt.to, "to", 0, "end time in `SECONDS` (0 = end of file)")
	fs.Float64Var(&opt.hp, "hp", 0, "high-pass cutoff in `HZ` (overrides audio.highpass_hz; 0 disables)")
	fs.Float64Var(&opt.bandLo, "band-lo", 0, "optional band-pass low cutoff in `HZ`")
	fs.Float64Var(&opt.bandHi, "band-hi", 0, "optional band-pass high cutoff in `HZ`")
	fs.Float64Var(&opt.gain, "gain", 0, "explicit gain in `DB` (disables auto-gain)")
	fs.BoolVar(&opt.force, "force", false, "overwrite an existing output file (never overwrites the source recording)")
	fs.StringVar(&opt.layoutID, "layout", "", "state the layout by `ID` instead of reading it from the file ("+
		strings.TrimPrefix(ambi.StateByHand(), "state the layout by hand with --layout ")+")")
	opt.cf.register(fs)

	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return exitCode(err)
	}
	if len(pos) != 2 {
		_, _ = fmt.Fprintln(e.stderr, "ambix beam: give an input recording and an output WAV path. Run 'ambix beam -h'.")
		return exitBadUsage
	}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "az":
			opt.setAz = true
		case "el":
			opt.setEl = true
		case "pattern":
			opt.setPattern = true
		case "hp":
			opt.setHP = true
		case "gain":
			opt.setGain = true
		}
	})
	return runBeam(pos[0], pos[1], &opt, e)
}

func runBeam(inArg, outArg string, opt *beamOptions, e env) int {
	loaded, err := opt.cf.load(e)
	if err != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix beam: %v\n", err)
		return exitFailed
	}
	inPath, outPath, err := resolveBeamPaths(inArg, outArg, opt.force)
	if err != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix beam: %v\n", err)
		return exitBadUsage
	}
	params, err := buildRenderParams(loaded.Config.Audio, opt)
	if err != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix beam: %v\n", err)
		return exitBadUsage
	}
	r, err := ambi.Open(inPath)
	if err != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix beam: %v\n", err)
		return exitFailed
	}
	info := r.Info()
	layout, err := chooseLayout(info, opt.layoutID)
	if err != nil {
		_ = r.Close()
		_, _ = fmt.Fprintf(e.stderr, "ambix beam: no usable layout: %v\n", err)
		return exitFailed
	}
	warnLayoutConflict(e.stderr, "beam", info, layout, opt.layoutID)
	if err := checkRenderAgainstFile(params, info); err != nil {
		_ = r.Close()
		_, _ = fmt.Fprintf(e.stderr, "ambix beam: %v\n", err)
		return exitBadUsage
	}
	start := time.Now()
	stats, err := ambi.RenderToWAV(e.context(), r, layout, params, outPath)
	cerr := r.Close()
	if err != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix beam: %v\n", err)
		return exitFailed
	}
	if cerr != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix beam: %v\n", cerr)
		return exitFailed
	}
	text := beamText(inPath, outPath, info, layout, params, stats, time.Since(start))
	if _, err := io.WriteString(e.stdout, text); err != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix beam: could not write: %v\n", err)
		return exitFailed
	}
	return exitOK
}

func buildRenderParams(cfg config.Audio, opt *beamOptions) (ambi.RenderParams, error) {
	mode, err := ambi.ParseRenderMode(opt.mode)
	if err != nil {
		return ambi.RenderParams{}, err
	}
	if mode != ambi.RenderBeam && (opt.setAz || opt.setEl || opt.setPattern) {
		return ambi.RenderParams{}, fmt.Errorf("--az, --el and --pattern only apply with --mode beam (got --mode %s)", opt.mode)
	}
	if err := checkBeamOptionValues(mode, opt); err != nil {
		return ambi.RenderParams{}, err
	}
	p := cfg.RenderParams()
	p.Mode = mode
	p.Az = opt.az
	p.El = opt.el
	p.Pattern = opt.pattern
	p.From = opt.from
	p.To = opt.to
	if opt.setHP {
		p.HighpassHz = opt.hp
	}
	p.BandLoHz = opt.bandLo
	p.BandHiHz = opt.bandHi
	if opt.setGain {
		p.AutoGain = false
		p.GainDB = opt.gain
	}
	return p, checkBeamFilterValues(p)
}

func checkBeamOptionValues(mode ambi.RenderMode, opt *beamOptions) error {
	finite := func(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }
	if !finite(opt.from) || opt.from < 0 {
		return fmt.Errorf("--from %v s: set 0 or later", opt.from)
	}
	if !finite(opt.to) || opt.to < 0 {
		return fmt.Errorf("--to %v s: set 0 (end of file) or a time after --from", opt.to)
	}
	if opt.to > 0 && opt.to <= opt.from {
		return fmt.Errorf("time range %g to %g s is empty: set --to greater than --from", opt.from, opt.to)
	}
	if mode == ambi.RenderBeam {
		if !finite(opt.az) {
			return fmt.Errorf("--az %v: set a finite angle in degrees", opt.az)
		}
		if !finite(opt.el) || opt.el < -90 || opt.el > 90 {
			return fmt.Errorf("--el %v: elevation must be in [-90, 90] degrees", opt.el)
		}
		if !finite(opt.pattern) || opt.pattern < 0.25 || opt.pattern > 1.0 {
			return fmt.Errorf("--pattern %v: set a value in [0.25, 1.0] (0.5 cardioid)", opt.pattern)
		}
	}
	if opt.setGain && !finite(opt.gain) {
		return fmt.Errorf("--gain %v dB: set a finite gain", opt.gain)
	}
	return nil
}

func checkBeamFilterValues(p ambi.RenderParams) error {
	finite := func(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }
	if !finite(p.HighpassHz) || p.HighpassHz < 0 {
		return fmt.Errorf("--hp %v Hz: set 0 (off) or at least 20 Hz", p.HighpassHz)
	}
	if !finite(p.BandLoHz) || p.BandLoHz < 0 || !finite(p.BandHiHz) || p.BandHiHz < 0 {
		return fmt.Errorf("band cutoffs %g to %g Hz: set 0 or positive frequencies", p.BandLoHz, p.BandHiHz)
	}
	lo := max(p.HighpassHz, p.BandLoHz)
	if lo > 0 && lo < 20 {
		return fmt.Errorf("low cutoff %g Hz: set 0 (off) or at least 20 Hz", lo)
	}
	if p.BandHiHz > 0 && p.BandHiHz < 20 {
		return fmt.Errorf("--band-hi %g Hz: set 0 (off) or at least 20 Hz", p.BandHiHz)
	}
	if p.BandHiHz > 0 && lo > 0 {
		if p.BandHiHz <= lo {
			return fmt.Errorf("band-pass %g to %g Hz: high cutoff must exceed low cutoff", lo, p.BandHiHz)
		}
		if p.BandHiHz-lo < 50 {
			return fmt.Errorf("band-pass %g to %g Hz is too narrow: use at least a 50 Hz width", lo, p.BandHiHz)
		}
	}
	return nil
}

func checkRenderAgainstFile(p ambi.RenderParams, info ambi.Info) error {
	dur := float64(info.Frames) / float64(info.SampleRate)
	if p.From >= dur {
		return fmt.Errorf("--from %.2f s is past the end of the file (%.2f s)", p.From, dur)
	}
	nyq := float64(info.SampleRate) / 2
	if lo := max(p.HighpassHz, p.BandLoHz); lo >= nyq {
		return fmt.Errorf("low cutoff %g Hz must be below Nyquist (%.0f Hz)", lo, nyq)
	}
	if p.BandHiHz >= nyq {
		return fmt.Errorf("--band-hi %g Hz must be below Nyquist (%.0f Hz)", p.BandHiHz, nyq)
	}
	return nil
}

func resolveBeamPaths(inArg, outArg string, force bool) (inPath, outPath string, err error) {
	inPath, err = filepath.Abs(inArg)
	if err != nil {
		return "", "", err
	}
	outPath, err = filepath.Abs(outArg)
	if err != nil {
		return "", "", err
	}
	if err := checkExportOutputPath(inPath, outPath, outArg, "output", "out.wav", force); err != nil {
		return "", "", err
	}
	return inPath, outPath, nil
}

func beamText(inPath, outPath string, i ambi.Info, l ambi.Layout, p ambi.RenderParams,
	a ambi.RenderStats, elapsed time.Duration,
) string {
	var b strings.Builder
	line := func(k, format string, args ...any) { fmt.Fprintf(&b, "%-15s %s\n", k, fmt.Sprintf(format, args...)) }
	line("file", "%s", inPath)
	line("output", "%s", outPath)
	line("layout", "%s: %s, %s, mic %s (%s)", orNone(l.ID), l.Format, strings.Join(l.Tracks, " "), orNone(l.Mic), l.From)
	switch p.Mode {
	case ambi.RenderOmni:
		line("mode", "omni (mono W/2)")
	case ambi.RenderStereoWide:
		line("mode", "stereo-wide (cardioids at +90° left, -90° right)")
	case ambi.RenderStereoNarrow:
		line("mode", "stereo-narrow (cardioids at +45° left, -45° right)")
	case ambi.RenderBeam:
		line("mode", "beam (listening toward az %+.1f°, el %+.1f°, pattern %.2f)", p.Az, p.El, p.Pattern)
	}
	durS := float64(a.Frames) / float64(a.SampleRate)
	line("range", "%.2f to %.2f s (%.3f s, %d Hz, %d ch, 16-bit PCM)", p.From, p.From+durS, durS, a.SampleRate, a.Channels)
	line("filter", "%s", filterSummary(p))
	if p.AutoGain {
		line("gain", "%+.2f dB (auto, %.3gth percentile -> %.3g dBFS ceiling)", a.GainDB, p.AutoGainPercentile, p.LimitDBFS)
	} else {
		line("gain", "%+.2f dB (manual, %.3g dBFS ceiling)", a.GainDB, p.LimitDBFS)
	}
	line("level", "peak %.2f dBFS (%d samples limited)", a.PeakDBFS, a.Limited)
	line("elapsed", "%.3f s", elapsed.Seconds())
	if a.NonFinite > 0 {
		line("problem", "%d non-finite source samples were zeroed before filtering", a.NonFinite)
	}
	for _, prob := range i.Problems {
		line("problem", "%s", prob)
	}
	return b.String()
}

func filterSummary(p ambi.RenderParams) string {
	lo := max(p.HighpassHz, p.BandLoHz)
	switch {
	case lo > 0 && p.BandHiHz > 0:
		return fmt.Sprintf("band-pass %g to %g Hz", lo, p.BandHiHz)
	case lo > 0:
		return fmt.Sprintf("high-pass %g Hz", lo)
	case p.BandHiHz > 0:
		return fmt.Sprintf("low-pass %g Hz", p.BandHiHz)
	default:
		return "none"
	}
}
