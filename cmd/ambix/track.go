package main

import (
	"encoding/csv"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mattjoyce/ambisonic-explorer/internal/ambi"
	"github.com/mattjoyce/ambisonic-explorer/internal/config"
)

type trackOptions struct {
	from, to       float64
	fLo, fHi       float64
	setFLo, setFHi bool
	excludes       []string
	setExclude     bool
	csvPath        string
	force          bool
	layoutID       string
	cf             configFlags
}

func trackCmd(args []string, e env) int {
	var opt trackOptions
	fs := newFlags("track",
		"ambix track <recording.wav> [--from S] [--to S] [--f-lo HZ] [--f-hi HZ] [--exclude LO-HI,...] [--csv FILE] [--force] [--layout ID] [--config FILE] [--set section.key=value]...",
		e.stderr)
	fs.Float64Var(&opt.from, "from", 0, "start time in `SECONDS` from the start of the file")
	fs.Float64Var(&opt.to, "to", 0, "end time in `SECONDS` (0 = end of file)")
	fs.Float64Var(&opt.fLo, "f-lo", 0, "lowest candidate fundamental in `HZ` (overrides tracker.f0_lo_hz)")
	fs.Float64Var(&opt.fHi, "f-hi", 0, "highest candidate fundamental in `HZ` (overrides tracker.f0_hi_hz)")
	fs.Func("exclude", "frequency range `LO-HI` in Hz to ignore (comma-separated or repeatable; overrides tracker.exclude_hz)",
		func(s string) error {
			opt.setExclude = true
			opt.excludes = append(opt.excludes, s)
			return nil
		})
	fs.StringVar(&opt.csvPath, "csv", "", "write track rows as CSV to `FILE`")
	fs.BoolVar(&opt.force, "force", false, "overwrite an existing --csv file (never overwrites the source recording)")
	fs.StringVar(&opt.layoutID, "layout", "", "state the layout by `ID` instead of reading it from the file ("+
		strings.TrimPrefix(ambi.StateByHand(), "state the layout by hand with --layout ")+")")
	opt.cf.register(fs)

	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return exitCode(err)
	}
	if len(pos) != 1 {
		_, _ = fmt.Fprintln(e.stderr, "ambix track: give one recording. Run 'ambix track -h'.")
		return exitBadUsage
	}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "f-lo":
			opt.setFLo = true
		case "f-hi":
			opt.setFHi = true
		}
	})
	return runTrack(pos[0], &opt, e)
}

func runTrack(inArg string, opt *trackOptions, e env) int {
	loaded, err := opt.cf.load(e)
	if err != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix track: %v\n", err)
		return exitFailed
	}
	inPath, csvPath, err := resolveTrackPaths(inArg, opt.csvPath, opt.force)
	if err != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix track: %v\n", err)
		return exitBadUsage
	}
	if err := validateTrackFlags(loaded.Config.Tracker, opt); err != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix track: %v\n", err)
		return exitBadUsage
	}
	r, err := ambi.Open(inPath)
	if err != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix track: %v\n", err)
		return exitFailed
	}
	info := r.Info()
	layout, err := chooseLayout(info, opt.layoutID)
	if err != nil {
		_ = r.Close()
		_, _ = fmt.Fprintf(e.stderr, "ambix track: no usable layout: %v\n", err)
		return exitFailed
	}
	warnLayoutConflict(e.stderr, "track", info, layout, opt.layoutID)
	params, err := buildTrackParams(loaded.Config.Tracker, info, opt)
	if err != nil {
		_ = r.Close()
		_, _ = fmt.Fprintf(e.stderr, "ambix track: %v\n", err)
		return exitBadUsage
	}
	return executeTrack(inPath, csvPath, r, layout, params, e)
}

func executeTrack(inPath, csvPath string, r *ambi.Reader, layout ambi.Layout, params ambi.TrackParams, e env) int {
	info := r.Info()
	// Create the CSV temp file upfront so unwritable/missing directories fail
	// immediately instead of after tracking (Fable R3.5 review, A4/A5).
	var csvTmp *os.File
	var csvTmpPath string
	cleanupCSV := func() {
		if csvTmp != nil {
			_ = csvTmp.Close()
			csvTmp = nil
		}
		if csvTmpPath != "" {
			_ = os.Remove(csvTmpPath) //nolint:gosec // G703: temp file created beside the user-chosen CSV path
			csvTmpPath = ""
		}
	}
	if csvPath != "" {
		f, err := createExportTemp(csvPath, "CSV")
		if err != nil {
			_ = r.Close()
			_, _ = fmt.Fprintf(e.stderr, "ambix track: %v\n", err)
			return exitFailed
		}
		csvTmp = f
		csvTmpPath = f.Name()
	}
	start := time.Now()
	rows, err := ambi.Track(e.context(), r, layout, params)
	cerr := r.Close()
	if err != nil {
		cleanupCSV()
		_, _ = fmt.Fprintf(e.stderr, "ambix track: %v\n", err)
		return exitFailed
	}
	if cerr != nil {
		cleanupCSV()
		_, _ = fmt.Fprintf(e.stderr, "ambix track: %v\n", cerr)
		return exitFailed
	}
	if csvTmp != nil {
		if err := finishTrackCSV(csvTmp, csvTmpPath, csvPath, rows); err != nil {
			_, _ = fmt.Fprintf(e.stderr, "ambix track: %v\n", err)
			return exitFailed
		}
	}
	text := trackText(inPath, csvPath, info, layout, params, rows, time.Since(start))
	if _, err := io.WriteString(e.stdout, text); err != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix track: could not write: %v\n", err)
		return exitFailed
	}
	return exitOK
}

func validateTrackFlags(cfg config.Tracker, opt *trackOptions) error {
	if math.IsNaN(opt.from) || math.IsInf(opt.from, 0) || opt.from < 0 {
		return fmt.Errorf("--from %v s: set 0 or later", opt.from)
	}
	if math.IsNaN(opt.to) || math.IsInf(opt.to, 0) || opt.to < 0 {
		return fmt.Errorf("--to %v s: set 0 (end of file) or a time after --from", opt.to)
	}
	if opt.to > 0 && opt.to <= opt.from {
		return fmt.Errorf("time range %g to %g s is empty: set --to greater than --from", opt.from, opt.to)
	}
	fLo := cfg.F0LoHz
	if opt.setFLo {
		fLo = opt.fLo
	}
	fHi := cfg.F0HiHz
	if opt.setFHi {
		fHi = opt.fHi
	}
	if math.IsNaN(fLo) || math.IsInf(fLo, 0) || fLo <= 0 || math.IsNaN(fHi) || math.IsInf(fHi, 0) || fHi <= fLo {
		return fmt.Errorf("fundamental band %g to %g Hz: set 0 < --f-lo < --f-hi", fLo, fHi)
	}
	if opt.setExclude {
		for _, spec := range opt.excludes {
			if _, err := config.ParseExcludeHz(spec); err != nil {
				return fmt.Errorf("--exclude: %w", err)
			}
		}
	}
	return nil
}

func buildTrackParams(cfg config.Tracker, info ambi.Info, opt *trackOptions) (ambi.TrackParams, error) {
	p, err := cfg.Params(info.SampleRate)
	if err != nil {
		return ambi.TrackParams{}, err
	}
	p.From = opt.from
	p.To = opt.to
	if opt.setFLo {
		p.F0Lo = opt.fLo
	}
	if opt.setFHi {
		p.F0Hi = opt.fHi
	}
	if opt.setExclude {
		p.Exclude = nil
		for _, spec := range opt.excludes {
			ranges, err := config.ParseExcludeHz(spec)
			if err != nil {
				return ambi.TrackParams{}, fmt.Errorf("--exclude: %w", err)
			}
			p.Exclude = append(p.Exclude, ranges...)
		}
	}
	dur := float64(info.Frames) / float64(info.SampleRate)
	if p.From >= dur {
		return ambi.TrackParams{}, fmt.Errorf("--from %.2f s is past the end of the file (%.2f s)", p.From, dur)
	}
	nyq := float64(info.SampleRate) / 2
	if p.F0Hi*2 >= nyq {
		return ambi.TrackParams{}, fmt.Errorf("--f-hi %g Hz needs its 2nd harmonic below Nyquist (%.0f Hz)", p.F0Hi, nyq)
	}
	return p, nil
}

func resolveTrackPaths(inArg, csvArg string, force bool) (inPath, csvPath string, err error) {
	inPath, err = filepath.Abs(inArg)
	if err != nil {
		return "", "", err
	}
	if csvArg == "" {
		return inPath, "", nil
	}
	csvPath, err = filepath.Abs(csvArg)
	if err != nil {
		return "", "", err
	}
	if err := checkExportOutputPath(inPath, csvPath, csvArg, "--csv", "track.csv", force); err != nil {
		return "", "", err
	}
	return inPath, csvPath, nil
}

func createExportTemp(path, label string) (*os.File, error) {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp*")
	if err != nil {
		return nil, fmt.Errorf("create %s temp file: %w", label, err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmpPath := tmp.Name()
		_ = tmp.Close()
		_ = os.Remove(tmpPath) //nolint:gosec // G703: temp file just created beside output
		return nil, err
	}
	return tmp, nil
}

func finishTrackCSV(tmp *os.File, tmpPath, path string, rows []ambi.TrackRow) error {
	cleanup := func() { _ = os.Remove(tmpPath) } //nolint:gosec // G703: temp file created beside the user-chosen CSV path
	w := csv.NewWriter(tmp)
	if err := w.Write([]string{"time", "f0", "azimuth", "elevation", "score", "directness"}); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	for _, r := range rows {
		rec := []string{
			strconv.FormatFloat(r.T, 'f', 3, 64),
			strconv.FormatFloat(r.F0, 'f', 2, 64),
			strconv.FormatFloat(r.Az, 'f', 2, 64),
			strconv.FormatFloat(r.El, 'f', 2, 64),
			strconv.FormatFloat(r.Score, 'f', 3, 64),
			strconv.FormatFloat(r.Direct, 'f', 4, 64),
		}
		if err := w.Write(rec); err != nil {
			_ = tmp.Close()
			cleanup()
			return err
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil { //nolint:gosec // G703: atomic rename to user-chosen CSV path checked against source WAV
		cleanup()
		return fmt.Errorf("save CSV %s: %w", path, err)
	}
	return nil
}

func trackText(inPath, csvPath string, i ambi.Info, l ambi.Layout, p ambi.TrackParams,
	rows []ambi.TrackRow, elapsed time.Duration,
) string {
	var b strings.Builder
	line := func(k, format string, a ...any) { fmt.Fprintf(&b, "%-15s %s\n", k, fmt.Sprintf(format, a...)) }
	line("file", "%s", inPath)
	if csvPath != "" {
		line("csv", "%s", csvPath)
	}
	line("layout", "%s: %s, %s, mic %s (%s)", orNone(l.ID), l.Format, strings.Join(l.Tracks, " "), orNone(l.Mic), l.From)
	dur := float64(i.Frames) / float64(i.SampleRate)
	effTo := dur
	if p.To > 0 && p.To < effTo {
		effTo = p.To
	}
	line("range", "%.2f to %.2f s", p.From, effTo)
	if len(p.Exclude) > 0 {
		parts := make([]string, len(p.Exclude))
		for k, ex := range p.Exclude {
			parts[k] = fmt.Sprintf("%g-%g", ex.Lo, ex.Hi)
		}
		line("f0", "%g to %g Hz (exclude: %s Hz)", p.F0Lo, p.F0Hi, strings.Join(parts, ", "))
	} else {
		line("f0", "%g to %g Hz", p.F0Lo, p.F0Hi)
	}
	line("filter", "score >= %g, direct >= %g (%d rows, %.3f s)", p.Threshold, p.MinDirect, len(rows), elapsed.Seconds())
	binHz := float64(i.SampleRate) / float64(p.N)
	for _, ex := range p.Exclude {
		if int(math.Ceil(ex.Lo/binHz)) > int(math.Floor(ex.Hi/binHz)) {
			line("note", "exclude %g-%g Hz falls between FFT bins (%.2f Hz spacing) and removes no bins", ex.Lo, ex.Hi, binHz)
		}
	}
	for _, prob := range i.Problems {
		line("problem", "%s", prob)
	}
	if len(rows) > 0 {
		b.WriteString("\n   t_s   f0_Hz  az_deg  el_deg  score  direct\n")
		for _, r := range rows {
			fmt.Fprintf(&b, "%6.2f %7.1f %7.1f %7.1f %6.2f %7.2f\n", r.T, r.F0, r.Az, r.El, r.Score, r.Direct)
		}
	}
	return b.String()
}
