package main

import (
	"bytes"
	"context"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/mattjoyce/ambisonic-explorer/internal/ambi"
)

const fixturePointsBin = "../../internal/ambi/testdata/fixture_points.bin"

func runAnalyseArgs(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var o, e bytes.Buffer
	code = run(append([]string{"analyse"}, args...), testEnv(&o, &e))
	return code, o.String(), e.String()
}

func angDiff(a, b float64) float64 {
	return math.Mod(a-b+540, 360) - 180
}

// End-to-end: ambix analyse writes the fixture's points.bin, matches the
// committed golden binary byte for byte, and passes acceptance tests 2 to 4
// when read back from points.bin (card R2.5, SPEC.md section 10).
func TestAnalyseOnTheFixture(t *testing.T) {
	t.Parallel()
	outPath := filepath.Join(t.TempDir(), "points.bin")
	code, out, errOut := runAnalyseArgs(t, "--out", outPath, fixtureWAV)
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if got := field(out, "band"); !strings.Contains(got, "600 to 12000 Hz") {
		t.Errorf("band: %q", got)
	}
	if got := field(out, "median"); got != "file (stride 1; requested 5, capped for short file)" {
		t.Errorf("median: %q", got)
	}
	if got := field(out, "points"); got != "1801 (11 above 6000 Hz)" {
		t.Errorf("points: %q", got)
	}
	if got := field(out, "elapsed"); !strings.HasSuffix(got, " s") {
		t.Errorf("elapsed: %q", got)
	}

	gotBytes, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	wantBytes, err := os.ReadFile(fixturePointsBin)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotBytes, wantBytes) {
		t.Fatalf("written points.bin (%d bytes) differs from %s (%d bytes)", len(gotBytes), fixturePointsBin, len(wantBytes))
	}

	pts, err := ambi.ReadPoints(outPath, ambi.PointLevelMinDB)
	if err != nil {
		t.Fatal(err)
	}
	// Acceptance test 2 on the written points.bin.
	if len(pts) < 1500 || len(pts) > 2100 {
		t.Errorf("test 2: %d points, want 1500 to 2100", len(pts))
	}
	// Acceptance test 3 on the written points.bin.
	_, el, _, n := ambi.MeanBearing(pts, 14.0, 14.5, 900, 2200)
	if n == 0 || el <= 50 {
		t.Errorf("test 3: elevation %+.1f (n %d), want > 50 deg", el, n)
	}
	// Acceptance test 4 on the written points.bin.
	steps := []float64{7.0, 7.5, 8.0, 8.5, 9.0, 9.5, 10.0, 10.5, 11.0}
	var prevAz, total float64
	for i, s := range steps {
		az, _, _, m := ambi.MeanBearing(pts, s, s+0.5, 900, 2200)
		if m == 0 {
			t.Fatalf("test 4: no points at %.1f..%.1f s", s, s+0.5)
		}
		if i > 0 {
			d := angDiff(az, prevAz)
			if d <= 0 {
				t.Errorf("test 4: %.1f -> %.1f s delta %+.1f deg, want > 0", steps[i-1], s, d)
			}
			total += d
		}
		prevAz = az
	}
	if total < 250 || total > 360 {
		t.Errorf("test 4: total sweep %.1f deg, want 250 to 360", total)
	}
}

func TestAnalyseHonoursConfigFlags(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ambix.yaml")
	if err := os.WriteFile(cfgPath, []byte("analysis:\n  f_hi_hz: 5600\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out5600 := filepath.Join(dir, "p5600.bin")
	code, out, errOut := runAnalyseArgs(t, "--config", cfgPath, "--out", out5600, fixtureWAV)
	if code != exitOK {
		t.Fatalf("5600 Hz exit %d: %s", code, errOut)
	}
	if got := field(out, "band"); !strings.Contains(got, "600 to 5600 Hz") {
		t.Errorf("band: %q", got)
	}
	if got := field(out, "points"); got != "1791 (0 above 6000 Hz)" {
		t.Errorf("points at 5.6 kHz: %q", got)
	}

	outWin := filepath.Join(dir, "win.bin")
	code, out, errOut = runAnalyseArgs(t,
		"--set", "analysis.median=window",
		"--set", "analysis.median_window_s=10",
		"--out", outWin, fixtureWAV)
	if code != exitOK {
		t.Fatalf("window exit %d: %s", code, errOut)
	}
	if got := field(out, "median"); got != "window 10 s (100 frames)" {
		t.Errorf("median: %q", got)
	}
	if got := field(out, "points"); got != "1632 (28 above 6000 Hz)" {
		t.Errorf("points at window 10 s: %q", got)
	}

	// Default 60 s window covers the 25 s fixture: stdout must say it ran as file mode stride 1 (Fable H1).
	outWide := filepath.Join(dir, "wide.bin")
	code, out, errOut = runAnalyseArgs(t, "--set", "analysis.median=window", "--out", outWide, fixtureWAV)
	if code != exitOK {
		t.Fatalf("60s window exit %d: %s", code, errOut)
	}
	if got := field(out, "median"); got != "file (stride 1; requested window 60 s covers the file)" {
		t.Errorf("wide window median: %q", got)
	}
}

func TestAnalyseRefusesWhatItCannotUse(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	out := filepath.Join(dir, "points.bin")
	unrelated := filepath.Join(dir, "other.wav")
	if err := os.WriteFile(unrelated, []byte("RIFFnot-points-bin"), 0o600); err != nil {
		t.Fatal(err)
	}
	plain := plainWAV(t)
	link := filepath.Join(dir, "link.wav")
	absFixture, err := filepath.Abs(fixtureWAV)
	if err != nil {
		t.Fatal(err)
	}
	symlinkErr := os.Symlink(absFixture, link)
	if symlinkErr != nil && runtime.GOOS != "windows" {
		t.Fatal(symlinkErr)
	}

	cases := []struct {
		name     string
		args     []string
		code     int
		mentions string
	}{
		{"no args", nil, exitBadUsage, "give one recording"},
		{"two recordings", []string{"--out", out, fixtureWAV, fixtureWAV}, exitBadUsage, "give one recording"},
		{"out is recording", []string{"--out", fixtureWAV, fixtureWAV}, exitBadUsage, "never written to"},
		{"out is symlink to recording", []string{"--out", link, fixtureWAV}, exitBadUsage, "never written to"},
		{"out is unrelated file", []string{"--out", unrelated, fixtureWAV}, exitBadUsage, "not a points.bin"},
		{"out is directory", []string{"--out", dir, fixtureWAV}, exitBadUsage, "is a directory"},
		{"missing file", []string{"--out", out, "/nonexistent/x.wav"}, exitFailed, "/nonexistent/x.wav"},
		{"no declared layout", []string{"--out", out, plain}, exitFailed, "--layout h3vr-a-upright"},
		{"too short with layout", []string{"--layout", "h3vr-a-upright", "--out", out, plain}, exitFailed, "at least"},
		{"unknown layout", []string{"--layout", "h3vr", "--out", out, fixtureWAV}, exitFailed, "not a layout ambix knows"},
		{"bad setting", []string{"--set", "analysis.snr_db=-5", "--out", out, fixtureWAV}, exitFailed, "analysis.snr_db"},
		{"window too wide", []string{"--set", "analysis.median_window_s=600", "--out", out, fixtureWAV}, exitFailed, "analysis.median_window_s"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if c.name == "out is symlink to recording" && symlinkErr != nil {
				t.Skipf("symlinks unavailable on Windows without Developer Mode/elevation: %v", symlinkErr)
			}
			code, _, errOut := runAnalyseArgs(t, c.args...)
			if code != c.code || !strings.Contains(errOut, c.mentions) {
				t.Errorf("exit %d, want %d; stderr %q should mention %q", code, c.code, errOut, c.mentions)
			}
		})
	}
}

func TestAnalyseWarnsOnConflictingLayout(t *testing.T) {
	t.Parallel()
	out := filepath.Join(t.TempDir(), "points.bin")
	code, _, errOut := runAnalyseArgs(t, "--layout", "ambix", "--out", out, fixtureWAV)
	if code != exitOK {
		t.Fatalf("exit %d, stderr: %s", code, errOut)
	}
	if !strings.Contains(errOut, "warning:") || !strings.Contains(errOut, "overrides what the file declares") {
		t.Errorf("expected layout conflict warning on stderr, got %q", errOut)
	}
}

func TestAnalyseUsesCacheFolderByDefault(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src, err := os.ReadFile(fixtureWAV)
	if err != nil {
		t.Fatal(err)
	}
	rec := filepath.Join(dir, "clip.wav")
	if err := os.WriteFile(rec, src, 0o644); err != nil {
		t.Fatal(err)
	}

	// First run builds <recording>.ambix/points.bin + meta.json.
	code, out, errOut := runAnalyseArgs(t, rec)
	if code != exitOK {
		t.Fatalf("first run exit %d: %s", code, errOut)
	}
	if got := field(out, "cache"); !strings.Contains(got, "rebuilt") {
		t.Errorf("first run cache = %q, want rebuilt", got)
	}
	if got := field(out, "points"); got != "1801 (11 above 6000 Hz)" {
		t.Errorf("first run points = %q", got)
	}

	// Drop markers.json in the cache folder; verify cache hit and rebuild preserve it.
	markersPath := filepath.Join(rec+".ambix", "markers.json")
	sentinel := []byte(`{"version":1,"settings":{"clock_start":"06:24:34"},"markers":[]}`)
	if err := os.WriteFile(markersPath, sentinel, 0o644); err != nil {
		t.Fatal(err)
	}

	// Second run hits cache.
	code, out, errOut = runAnalyseArgs(t, rec)
	if code != exitOK {
		t.Fatalf("second run exit %d: %s", code, errOut)
	}
	if got := field(out, "cache"); !strings.Contains(got, "hit") {
		t.Errorf("second run cache = %q, want hit", got)
	}

	// Third run with changed param rebuilds while keeping markers.json.
	code, out, errOut = runAnalyseArgs(t, rec, "--set", "analysis.f_hi_hz=5600")
	if code != exitOK {
		t.Fatalf("rebuild exit %d: %s", code, errOut)
	}
	if got := field(out, "cache"); !strings.Contains(got, "analysis parameters changed") {
		t.Errorf("rebuild cache = %q", got)
	}
	if got := field(out, "points"); got != "1791 (0 above 6000 Hz)" {
		t.Errorf("rebuild points = %q", got)
	}
	gotMarkers, err := os.ReadFile(markersPath)
	if err != nil || !bytes.Equal(gotMarkers, sentinel) {
		t.Fatalf("markers.json did not survive rebuild: %q (%v)", gotMarkers, err)
	}
}

// A failed run (too-short file, bad band, or cancelled context) must leave any
// earlier points.bin at --out untouched and remove its temporary file.
func TestAnalyseFailureLeavesEarlierOutputUntouched(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	out := filepath.Join(dir, "points.bin")
	sentinel := []byte("AMBP-keep-me-intact")
	if err := os.WriteFile(out, sentinel, 0o600); err != nil {
		t.Fatal(err)
	}

	// Failure 1: analysis validation error (band past Nyquist).
	code, _, errOut := runAnalyseArgs(t, "--set", "analysis.f_hi_hz=30000", "--out", out, fixtureWAV)
	if code != exitFailed || !strings.Contains(errOut, "band") {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	got, err := os.ReadFile(out)
	if err != nil || !bytes.Equal(got, sentinel) {
		t.Fatalf("after validation failure: %q (%v), want sentinel untouched", got, err)
	}

	// Failure 2: cancelled context.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var o, e bytes.Buffer
	te := testEnv(&o, &e)
	te.ctx = ctx
	code = run([]string{"analyse", "--out", out, fixtureWAV}, te)
	if code != exitFailed {
		t.Fatalf("cancelled run exited %d, want %d", code, exitFailed)
	}
	got, err = os.ReadFile(out)
	if err != nil || !bytes.Equal(got, sentinel) {
		t.Fatalf("after cancellation: %q (%v), want sentinel untouched", got, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "points.bin" {
		t.Errorf("leftover temp files in %s: %v", dir, entries)
	}
}

func TestAnalyseHelpExitsOK(t *testing.T) {
	t.Parallel()
	code, _, errOut := runAnalyseArgs(t, "-h")
	if code != exitOK || !strings.Contains(errOut, "ambix analyse [--out FILE]") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
}

func TestAnalyseStdoutWriteFailureFails(t *testing.T) {
	t.Parallel()
	out := filepath.Join(t.TempDir(), "points.bin")
	var e bytes.Buffer
	code := run([]string{"analyse", "--out", out, fixtureWAV}, testEnv(failingWriter{}, &e))
	if code != exitFailed || !strings.Contains(e.String(), "disk full") {
		t.Errorf("exit %d, stderr %q", code, e.String())
	}
}
