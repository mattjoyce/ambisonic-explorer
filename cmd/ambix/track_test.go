package main

import (
	"encoding/csv"
	"flag"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestTrackFixtureAndCSV(t *testing.T) {
	t.Parallel()
	outCSV := filepath.Join(t.TempDir(), "track.csv")
	// Use SPEC.md 9 order: recording path BEFORE flags.
	code, out, errOut := runArgs("track", fixtureWAV, "--from", "7", "--to", "16", "--csv", outCSV)
	if code != exitOK {
		t.Fatalf("exit %d, stderr:\n%s", code, errOut)
	}
	for _, want := range []string{"range", "7.00 to 16.00 s", "700 to 2600 Hz", "f0_Hz"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout missing %q:\n%s", want, out)
		}
	}
	st, err := os.Stat(outCSV)
	if err != nil {
		t.Fatalf("stat CSV: %v", err)
	}
	if st.Mode().Perm() != 0o644 {
		t.Errorf("CSV mode = %o, want 0644", st.Mode().Perm())
	}
	f, err := os.Open(outCSV)
	if err != nil {
		t.Fatalf("open CSV: %v", err)
	}
	defer func() { _ = f.Close() }()
	recs, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatalf("read CSV: %v", err)
	}
	if len(recs) < 50 {
		t.Fatalf("expected many track rows over 7..16 s, got %d", len(recs)-1)
	}
	wantHeader := []string{"time", "f0", "azimuth", "elevation", "score", "directness"}
	if strings.Join(recs[0], ",") != strings.Join(wantHeader, ",") {
		t.Fatalf("CSV header = %v, want %v", recs[0], wantHeader)
	}
	// Overwriting existing CSV requires --force (H2/A3).
	code, _, errOut = runArgs("track", fixtureWAV, "--from", "7", "--to", "8", "--csv", outCSV)
	if code != exitBadUsage || !strings.Contains(errOut, "--force") {
		t.Errorf("existing CSV without --force: exit %d, stderr %q", code, errOut)
	}
	code, _, errOut = runArgs("track", fixtureWAV, "--from", "7", "--to", "8", "--csv", outCSV, "--force")
	if code != exitOK {
		t.Errorf("existing CSV with --force: exit %d, stderr %q", code, errOut)
	}
}

func TestTrackFlagsBeforeFileAndExclude(t *testing.T) {
	t.Parallel()
	// Flags before file path, repeatable --exclude, --f-lo / --f-hi overrides,
	// plus non-rounded threshold (H5) and narrow-exclude FFT-bin note (H5).
	code, out, errOut := runArgs("track", "--from", "5", "--to", "15",
		"--f-lo", "800", "--f-hi", "2200",
		"--exclude", "1000-1400", "--exclude", "1882-1883",
		"--set", "tracker.threshold=12.56",
		fixtureWAV)
	if code != exitOK {
		t.Fatalf("exit %d, stderr:\n%s", code, errOut)
	}
	for _, want := range []string{
		"800 to 2200 Hz (exclude: 1000-1400, 1882-1883 Hz)",
		"score >= 12.56",
		"removes no bins",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout missing %q:\n%s", want, out)
		}
	}
}

func TestTrackRefusesBadUsageAndUnsafeCSV(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	// Missing file.
	code, _, errOut := runArgs("track", "--from", "0", "--to", "5")
	if code != exitBadUsage || !strings.Contains(errOut, "give one recording") {
		t.Errorf("missing file: exit %d, stderr %q", code, errOut)
	}
	// --csv pointing to recording itself (even with --force).
	code, _, errOut = runArgs("track", fixtureWAV, "--csv", fixtureWAV, "--force")
	if code != exitBadUsage || !strings.Contains(errOut, "never written to") {
		t.Errorf("csv==recording --force: exit %d, stderr %q", code, errOut)
	}
	// --csv pointing to a directory (even with --force).
	code, _, errOut = runArgs("track", fixtureWAV, "--csv", dir, "--force")
	if code != exitBadUsage || !strings.Contains(errOut, "is a directory") {
		t.Errorf("csv==dir --force: exit %d, stderr %q", code, errOut)
	}
	// --csv pointing to an existing notes.md or WAV is refused without --force (H2/A3).
	note := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(note, []byte("# keep me\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errOut = runArgs("track", fixtureWAV, "--csv", note)
	if code != exitBadUsage || !strings.Contains(errOut, "already exists") {
		t.Errorf("csv==notes.md: exit %d, stderr %q", code, errOut)
	}
	// Consistent exitBadUsage (2) for bad CLI flag values (H3/H5).
	badCases := []struct {
		args []string
		want string
	}{
		{[]string{"track", fixtureWAV, "--exclude", "bad"}, "--exclude"},
		{[]string{"track", fixtureWAV, "--from", "-1"}, "--from"},
		{[]string{"track", fixtureWAV, "--to", "-1"}, "--to"},
		{[]string{"track", fixtureWAV, "--from", "30"}, "past the end"},
	}
	for _, bc := range badCases {
		code, _, errOut = runArgs(bc.args...)
		if code != exitBadUsage || !strings.Contains(errOut, bc.want) {
			t.Errorf("%v: exit %d, stderr %q (want exit 2 containing %q)", bc.args, code, errOut, bc.want)
		}
	}
	// Missing parent dir for --csv fails cleanly.
	code, _, errOut = runArgs("track", fixtureWAV, "--from", "0", "--to", "1",
		"--csv", filepath.Join(dir, "no-such-dir", "track.csv"))
	if code != exitFailed || !strings.Contains(errOut, "CSV temp file") {
		t.Errorf("missing csv dir: exit %d, stderr %q", code, errOut)
	}
	// Help flag works even after positional arg.
	code, _, errOut = runArgs("track", fixtureWAV, "-h")
	if code != exitOK || !strings.Contains(errOut, "Usage:") {
		t.Errorf("help: exit %d, stderr %q", code, errOut)
	}
}

func TestParseInterspersedEdgeCases(t *testing.T) {
	t.Parallel()
	newFS := func() (*flag.FlagSet, *string, *float64, *bool) {
		fs := flag.NewFlagSet("t", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		csv := fs.String("csv", "", "")
		from := fs.Float64("from", 0, "")
		force := fs.Bool("force", false, "")
		return fs, csv, from, force
	}

	// Fable H7 case: "--csv --from -- -a -b" must treat --from as value of --csv,
	// "--" as real terminator, and "-a", "-b" as positionals.
	fs, csvVal, fromVal, _ := newFS()
	pos, err := parseInterspersed(fs, []string{"--csv", "--from", "--", "-a", "-b"})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if *csvVal != "--from" || *fromVal != 0 || !slices.Equal(pos, []string{"-a", "-b"}) {
		t.Fatalf("got csv=%q from=%v pos=%v", *csvVal, *fromVal, pos)
	}

	// "--" consumed as a flag's value does not terminate parsing.
	fs, csvVal, fromVal, forceVal := newFS()
	pos, err = parseInterspersed(fs, []string{"in.wav", "--csv", "--", "--from", "2.5", "--force", "-"})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if *csvVal != "--" || *fromVal != 2.5 || !*forceVal || !slices.Equal(pos, []string{"in.wav", "-"}) {
		t.Fatalf("got csv=%q from=%v force=%v pos=%v", *csvVal, *fromVal, *forceVal, pos)
	}

	// Real "--" after positional stops parsing later flags.
	fs, _, fromVal, _ = newFS()
	pos, err = parseInterspersed(fs, []string{"in.wav", "--", "--from", "9"})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if *fromVal != 0 || !slices.Equal(pos, []string{"in.wav", "--from", "9"}) {
		t.Fatalf("got from=%v pos=%v", *fromVal, pos)
	}
}
