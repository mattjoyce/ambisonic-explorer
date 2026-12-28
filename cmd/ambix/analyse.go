package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mattjoyce/ambisonic-explorer/internal/ambi"
)

func analyseCmd(args []string, e env) int {
	var cf configFlags
	fs := newFlags("analyse",
		"ambix analyse --out FILE [--layout ID] [--config FILE] [--set section.key=value]... <recording.wav>",
		e.stderr)
	outFlag := fs.String("out", "", "write points.bin to `FILE` (required until the cache folder is built in card R5.1)")
	layoutID := fs.String("layout", "", "state the layout by `ID` instead of reading it from the file ("+
		strings.TrimPrefix(ambi.StateByHand(), "state the layout by hand with --layout ")+")")
	cf.register(fs)
	if err := fs.Parse(args); err != nil {
		return exitCode(err)
	}
	if fs.NArg() != 1 {
		_, _ = fmt.Fprintln(e.stderr, "ambix analyse: give one recording. Run 'ambix analyse -h'.")
		return exitBadUsage
	}
	if *outFlag == "" {
		_, _ = fmt.Fprintln(e.stderr, "ambix analyse: give an output path with --out FILE (the cache folder is built in card R5.1). Run 'ambix analyse -h'.")
		return exitBadUsage
	}
	return runAnalyse(fs.Arg(0), *outFlag, *layoutID, &cf, e)
}

func runAnalyse(inArg, outArg, layoutID string, cf *configFlags, e env) int {
	loaded, err := cf.load(e)
	if err != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix analyse: %v\n", err)
		return exitFailed
	}
	inPath, outPath, err := resolveAnalysePaths(inArg, outArg)
	if err != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix analyse: %v\n", err)
		return exitBadUsage
	}
	r, err := ambi.Open(inPath)
	if err != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix analyse: %v\n", err)
		return exitFailed
	}
	i := r.Info()
	layout, err := chooseLayout(i, layoutID)
	if err != nil {
		_ = r.Close()
		_, _ = fmt.Fprintf(e.stderr, "ambix analyse: no usable layout: %v\n", err)
		return exitFailed
	}
	params := loaded.Config.Analysis.Params(i.SampleRate)
	plan, err := ambi.PlanAnalysis(r, layout, params)
	if err != nil {
		_ = r.Close()
		_, _ = fmt.Fprintf(e.stderr, "ambix analyse: %v\n", err)
		return exitFailed
	}
	start := time.Now()
	count, lowConf, clipped, err := streamToPointsFile(e, r, layout, params, outPath)
	cerr := r.Close()
	if err != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix analyse: %v\n", err)
		return exitFailed
	}
	if cerr != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix analyse: %v\n", cerr)
		return exitFailed
	}
	text := analyseText(inPath, outPath, i, layout, params, plan, count, lowConf, clipped, time.Since(start))
	if _, err := io.WriteString(e.stdout, text); err != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix analyse: could not write: %v\n", err)
		return exitFailed
	}
	return exitOK
}

func resolveAnalysePaths(inArg, outArg string) (inPath, outPath string, err error) {
	inPath, err = filepath.Abs(inArg)
	if err != nil {
		return "", "", err
	}
	outPath, err = filepath.Abs(outArg)
	if err != nil {
		return "", "", err
	}
	if samePath(inPath, outPath) {
		return "", "", fmt.Errorf("--out %s names the recording itself: the source recording is never written to", outArg)
	}
	if err := checkOutputPath(outPath, outArg); err != nil {
		return "", "", err
	}
	return inPath, outPath, nil
}

// checkOutputPath refuses a directory or an existing non-empty file that does
// not start with points.bin's "AMBP" magic, so --out cannot silently clobber
// an unrelated recording or document (Fable R2.6 review, A5).
func checkOutputPath(outPath, outArg string) error {
	st, err := os.Stat(outPath)
	if err != nil {
		return nil // missing or unreadable path is handled by CreatePoints
	}
	if st.IsDir() {
		return fmt.Errorf("--out %s is a directory: give a file path, such as %s",
			outArg, filepath.Join(outArg, "points.bin"))
	}
	if st.Size() == 0 {
		return nil
	}
	f, err := os.Open(outPath) //nolint:gosec // G304: caller-chosen output path checked before overwriting
	if err != nil {
		return nil
	}
	var magic [4]byte
	n, _ := io.ReadFull(f, magic[:])
	_ = f.Close()
	if n < 4 || string(magic[:]) != "AMBP" {
		return fmt.Errorf("--out %s already exists and is not a points.bin: choose another path or remove it first", outArg)
	}
	return nil
}

func samePath(a, b string) bool {
	if a == b {
		return true
	}
	stA, errA := os.Stat(a) //nolint:gosec // G703: user-chosen CLI paths compared to prevent overwriting the recording
	stB, errB := os.Stat(b) //nolint:gosec // G703: user-chosen CLI paths compared to prevent overwriting the recording
	return errA == nil && errB == nil && os.SameFile(stA, stB)
}

func streamToPointsFile(e env, r *ambi.Reader, layout ambi.Layout, params ambi.Params, outPath string) (
	count, lowConf uint64, clipped int, err error,
) {
	w, err := ambi.CreatePoints(outPath)
	if err != nil {
		return 0, 0, 0, err
	}
	err = ambi.Stream(e.context(), r, layout, params, 0, func(chunk []ambi.Point) error {
		for _, p := range chunk {
			if p.LowConfidence() {
				lowConf++
			}
		}
		return w.Write(chunk)
	})
	if err != nil {
		w.Abort()
		return 0, 0, 0, err
	}
	if err := w.Close(); err != nil {
		return 0, 0, 0, err
	}
	return w.Count(), lowConf, w.Clipped(), nil
}

func analyseText(inPath, outPath string, i ambi.Info, l ambi.Layout, p ambi.Params, plan ambi.Plan,
	count, lowConf uint64, clipped int, elapsed time.Duration,
) string {
	var b strings.Builder
	line := func(k, format string, a ...any) { fmt.Fprintf(&b, "%-15s %s\n", k, fmt.Sprintf(format, a...)) }
	line("file", "%s", inPath)
	line("output", "%s", outPath)
	line("layout", "%s: %s, %s, mic %s (%s)", orNone(l.ID), l.Format, strings.Join(l.Tracks, " "), orNone(l.Mic), l.From)
	line("band", "%.0f to %.0f Hz (low confidence above %d Hz)", p.FLo, p.FHi, ambi.SpatialAliasingHz)
	switch {
	case plan.Mode == ambi.MedianWindow:
		line("median", "window %.3g s (%d frames)", plan.WindowS, plan.WindowFrames)
	case plan.WindowCoveredFile:
		line("median", "file (stride 1; requested window %.3g s covers the file)", p.MedianWindowS)
	case plan.MedianStride != p.MedianStride:
		line("median", "file (stride %d; requested %d, capped for short file)", plan.MedianStride, p.MedianStride)
	default:
		line("median", "file (stride %d)", plan.MedianStride)
	}
	line("points", "%d (%d above %d Hz)", count, lowConf, ambi.SpatialAliasingHz)
	if clipped > 0 {
		line("clipped", "%d (level or SNR outside points.bin range; level floor %.0f dB)", clipped, ambi.PointLevelMinDB)
	}
	line("elapsed", "%.3f s", elapsed.Seconds())
	for _, prob := range i.Problems {
		line("problem", "%s", prob)
	}
	return b.String()
}
