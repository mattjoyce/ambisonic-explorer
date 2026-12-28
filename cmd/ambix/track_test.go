package main

import (
	"encoding/csv"
	"os"
	"path/filepath"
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
}

func TestTrackFlagsBeforeFileAndExclude(t *testing.T) {
	t.Parallel()
	// Flags before file path, repeatable --exclude, --f-lo / --f-hi overrides.
	code, out, errOut := runArgs("track", "--from", "5", "--to", "15",
		"--f-lo", "800", "--f-hi", "2200",
		"--exclude", "1000-1400", "--exclude", "1850-1910",
		fixtureWAV)
	if code != exitOK {
		t.Fatalf("exit %d, stderr:\n%s", code, errOut)
	}
	if !strings.Contains(out, "800 to 2200 Hz (exclude: 1000-1400, 1850-1910 Hz)") {
		t.Errorf("stdout missing effective band/exclude:\n%s", out)
	}
}

func TestTrackRefusesBadUsageAndUnsafeCSV(t *testing.T) {
	t.Parallel()
	// Missing file.
	code, _, errOut := runArgs("track", "--from", "0", "--to", "5")
	if code != exitBadUsage || !strings.Contains(errOut, "give one recording") {
		t.Errorf("missing file: exit %d, stderr %q", code, errOut)
	}
	// --csv pointing to recording itself.
	code, _, errOut = runArgs("track", fixtureWAV, "--csv", fixtureWAV)
	if code != exitBadUsage || !strings.Contains(errOut, "never written to") {
		t.Errorf("csv==recording: exit %d, stderr %q", code, errOut)
	}
	// --csv pointing to a directory.
	dir := t.TempDir()
	code, _, errOut = runArgs("track", fixtureWAV, "--csv", dir)
	if code != exitBadUsage || !strings.Contains(errOut, "is a directory") {
		t.Errorf("csv==dir: exit %d, stderr %q", code, errOut)
	}
	// --csv pointing to another WAV file.
	wavCopy := filepath.Join(dir, "other.wav")
	if err := os.WriteFile(wavCopy, []byte("RIFF\x00\x00\x00\x00WAVE"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errOut = runArgs("track", fixtureWAV, "--csv", wavCopy)
	if code != exitBadUsage || !strings.Contains(errOut, "WAV recording") {
		t.Errorf("csv==wav: exit %d, stderr %q", code, errOut)
	}
	// Invalid --exclude syntax.
	code, _, errOut = runArgs("track", fixtureWAV, "--exclude", "bad")
	if code != exitFailed || !strings.Contains(errOut, "exclude_hz") {
		t.Errorf("bad exclude: exit %d, stderr %q", code, errOut)
	}
	// Help flag works even after positional arg.
	code, _, errOut = runArgs("track", fixtureWAV, "-h")
	if code != exitOK || !strings.Contains(errOut, "Usage:") {
		t.Errorf("help: exit %d, stderr %q", code, errOut)
	}
}
