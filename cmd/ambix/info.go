package main

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/mattjoyce/ambisonic-explorer/internal/ambi"
)

func infoCmd(args []string, e env) int {
	fs := newFlags("info", "ambix info [--layout ID] <recording.wav>", e.stderr)
	layoutID := fs.String("layout", "", "state the layout by `ID` instead of reading it from the file ("+
		strings.TrimPrefix(ambi.StateByHand(), "state the layout by hand with --layout ")+")")
	if err := fs.Parse(args); err != nil {
		return exitCode(err)
	}
	if fs.NArg() != 1 {
		_, _ = fmt.Fprintln(e.stderr, "ambix info: give one recording. Run 'ambix info -h'.")
		return exitBadUsage
	}
	path, err := filepath.Abs(fs.Arg(0))
	if err != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix info: %v\n", err)
		return exitFailed
	}
	r, err := ambi.Open(path)
	if err != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix info: %v\n", err)
		return exitFailed
	}
	i := r.Info()
	if err := r.Close(); err != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix info: %v\n", err)
		return exitFailed
	}
	text, layoutErr := infoText(path, i, *layoutID)
	if _, err := io.WriteString(e.stdout, text); err != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix info: could not write: %v\n", err)
		return exitFailed
	}
	if layoutErr != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix info: no usable layout: %v\n", layoutErr)
		return exitFailed
	}
	return exitOK
}

// infoText is what ambix info prints. The error is the layout's, when there
// is none to use: everything else is printed regardless (docs/decisions.md,
// R1.1: problems are shown, not hidden behind a refusal).
func infoText(path string, i ambi.Info, layoutID string) (string, error) {
	var b strings.Builder
	line := func(k, format string, a ...any) { fmt.Fprintf(&b, "%-15s %s\n", k, fmt.Sprintf(format, a...)) }
	line("file", "%s", path)
	line("format", "%d Hz, %d channels, %d-bit %s", i.SampleRate, i.Channels, i.BitsPerSample, sampleKind(i))
	line("duration", "%s (%d frames)", duration(i.Frames, i.SampleRate), i.Frames)
	line("recorder", "%s", orNone(i.Originator))
	line("mode", "%s", orNone(i.RecMode))
	line("mic position", "%s", orNone(i.MicPosition))
	line("tracks", "bext %s; iXML %s", tracks(i.BextTracks), tracks(i.IXMLTracks))
	l, err := chooseLayout(i, layoutID)
	switch {
	case err != nil:
		line("layout", "none usable (see the error below)")
	default:
		line("layout", "%s: %s, %s, mic %s (%s)", orNone(l.ID), l.Format, strings.Join(l.Tracks, " "), orNone(l.Mic), l.From)
	}
	if layoutID != "" {
		if d, derr := i.Layout(); derr != nil {
			line("file declares", "no usable layout: %v", derr)
		} else {
			line("file declares", "%s: %s, %s, mic %s (%s)", orNone(d.ID), d.Format, strings.Join(d.Tracks, " "), orNone(d.Mic), d.From)
		}
	}
	line("A-format", "%v", err == nil && l.Format == ambi.FormatA)
	if i.Date != "" || i.Time != "" {
		line("recorder clock", "%s %s, from the recorder's own clock: not the time (GOTCHAS.md 7)", i.Date, i.Time)
	} else {
		line("recorder clock", "none in the file")
	}
	if len(i.Problems) == 0 {
		line("problems", "none")
	}
	for _, p := range i.Problems {
		line("problem", "%s", p)
	}
	return b.String(), err
}

func chooseLayout(i ambi.Info, id string) (ambi.Layout, error) {
	if id != "" {
		return ambi.LayoutByID(id)
	}
	return i.Layout()
}

// warnLayoutConflict prints a stderr warning when an explicit --layout ID
// contradicts what the file itself declares (Fable R8.4 S1).
func warnLayoutConflict(stderr io.Writer, cmd string, i ambi.Info, l ambi.Layout, id string) {
	if id == "" {
		return
	}
	if msg := i.LayoutConflict(l); msg != "" {
		_, _ = fmt.Fprintf(stderr, "ambix %s: warning: %s\n", cmd, msg)
	}
}

func sampleKind(i ambi.Info) string {
	if i.Float {
		return "float"
	}
	return "PCM"
}

func duration(frames int64, rate int) string {
	s := float64(frames) / float64(rate)
	if s < 60 {
		return fmt.Sprintf("%.3f s", s)
	}
	m := int(s / 60)
	return fmt.Sprintf("%d min %06.3f s", m, s-float64(m*60))
}

func tracks(t []string) string {
	if t == nil {
		return "none"
	}
	return strings.Join(t, " ")
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}
