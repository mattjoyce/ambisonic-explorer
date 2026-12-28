package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mattjoyce/ambisonic-explorer/internal/ambi"
	"github.com/mattjoyce/ambisonic-explorer/internal/config"
)

type beamOptions struct {
	mode     string
	az, el   float64
	pattern  float64
	from, to float64
	hp       float64
	bandLo   float64
	bandHi   float64
	gain     float64
	setHP    bool
	setGain  bool
	layoutID string
	cf       configFlags
}

func beamCmd(args []string, e env) int {
	var opt beamOptions
	fs := newFlags("beam",
		"ambix beam <recording.wav> <out.wav> [--az DEG] [--el DEG] [--pattern 0.25..1] [--mode beam|omni|stereo|stereo-narrow] [--from S] [--to S] [--hp HZ] [--band-lo HZ] [--band-hi HZ] [--gain DB] [--layout ID] [--config FILE] [--set section.key=value]...",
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
	inPath, outPath, err := resolveBeamPaths(inArg, outArg)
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
	start := time.Now()
	rendered, err := ambi.Render(e.context(), r, layout, params)
	cerr := r.Close()
	if err != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix beam: %v\n", err)
		return exitFailed
	}
	if cerr != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix beam: %v\n", cerr)
		return exitFailed
	}
	if err := ambi.WriteWAV16(outPath, rendered); err != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix beam: %v\n", err)
		return exitFailed
	}
	text := beamText(inPath, outPath, info, layout, params, rendered, time.Since(start))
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
	if opt.to < 0 {
		return ambi.RenderParams{}, fmt.Errorf("--to %v s: set 0 (end of file) or a time after --from", opt.to)
	}
	if opt.to > 0 && opt.to <= opt.from {
		return ambi.RenderParams{}, fmt.Errorf("time range %.3g to %.3g s is empty: set --to greater than --from", opt.from, opt.to)
	}
	p := cfg.RenderParams()
	p.Mode = mode
	p.Az = opt.az
	p.El = opt.el
	p.Pattern = opt.pattern
	p.From = opt.from
	if opt.to > 0 {
		p.Duration = opt.to - opt.from
	}
	if opt.setHP {
		p.HighpassHz = opt.hp
	}
	p.BandLoHz = opt.bandLo
	p.BandHiHz = opt.bandHi
	if opt.setGain {
		p.AutoGain = false
		p.GainDB = opt.gain
	}
	return p, nil
}

func resolveBeamPaths(inArg, outArg string) (inPath, outPath string, err error) {
	inPath, err = filepath.Abs(inArg)
	if err != nil {
		return "", "", err
	}
	outPath, err = filepath.Abs(outArg)
	if err != nil {
		return "", "", err
	}
	if samePath(inPath, outPath) {
		return "", "", fmt.Errorf("output %s names the recording itself: the source recording is never written to", outArg)
	}
	if err := checkBeamOutputPath(outPath, outArg); err != nil {
		return "", "", err
	}
	return inPath, outPath, nil
}

// checkBeamOutputPath refuses a directory, an existing non-WAV file, or an
// existing 4-channel WAV recording so ambix beam cannot overwrite an unrelated
// file or another field recording.
func checkBeamOutputPath(outPath, outArg string) error {
	st, err := os.Stat(outPath) //nolint:gosec // G703: user-chosen CLI output path checked before overwriting
	if err != nil {
		return nil
	}
	if st.IsDir() {
		return fmt.Errorf("output %s is a directory: give a WAV file path, such as %s",
			outArg, filepath.Join(outArg, "out.wav"))
	}
	if st.Size() == 0 {
		return nil
	}
	f, err := os.Open(outPath) //nolint:gosec // G304: user-chosen CLI output path checked before overwriting
	if err != nil {
		return nil
	}
	var magic [4]byte
	n, _ := io.ReadFull(f, magic[:])
	_ = f.Close()
	if n < 4 || string(magic[:]) != "RIFF" {
		return fmt.Errorf("output %s already exists and is not a rendered WAV: choose another path or remove it first", outArg)
	}
	if rd, err := ambi.Open(outPath); err == nil {
		ch := rd.Info().Channels
		_ = rd.Close()
		if ch >= 4 {
			return fmt.Errorf("output %s is a %d-channel recording: choose another path so it is not overwritten", outArg, ch)
		}
	}
	return nil
}

func beamText(inPath, outPath string, i ambi.Info, l ambi.Layout, p ambi.RenderParams,
	a ambi.RenderedAudio, elapsed time.Duration,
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
	for _, prob := range i.Problems {
		line("problem", "%s", prob)
	}
	return b.String()
}

func filterSummary(p ambi.RenderParams) string {
	lo := max(p.HighpassHz, p.BandLoHz)
	switch {
	case lo > 0 && p.BandHiHz > 0:
		return fmt.Sprintf("band-pass %.0f to %.0f Hz", lo, p.BandHiHz)
	case lo > 0:
		return fmt.Sprintf("high-pass %.0f Hz", lo)
	case p.BandHiHz > 0:
		return fmt.Sprintf("low-pass %.0f Hz", p.BandHiHz)
	default:
		return "none"
	}
}
