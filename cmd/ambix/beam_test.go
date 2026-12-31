package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/mattjoyce/ambisonic-explorer/internal/ambi"
)

func TestBeamRendersAndPrintsGainAndSettings(t *testing.T) {
	t.Parallel()
	outWAV := filepath.Join(t.TempDir(), "beam.wav")
	code, out, errOut := runArgs("beam", fixtureWAV, outWAV,
		"--az", "-60", "--el", "3", "--from", "7.5", "--to", "8.5", "--pattern", "0.5")
	if code != exitOK {
		t.Fatalf("exit %d, stderr:\n%s", code, errOut)
	}
	for _, want := range []string{
		"listening toward az -60.0°, el +3.0°, pattern 0.50",
		"7.50 to 8.50 s",
		"high-pass 150 Hz",
		"gain",
		"auto,",
		"peak ",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout missing %q:\n%s", want, out)
		}
	}
	st, err := os.Stat(outWAV)
	if err != nil {
		t.Fatalf("stat rendered WAV: %v", err)
	}
	if st.Mode().Perm() != 0o644 {
		t.Errorf("rendered WAV mode = %o, want 0644", st.Mode().Perm())
	}
	r, err := ambi.Open(outWAV)
	if err != nil {
		t.Fatalf("open rendered WAV: %v", err)
	}
	info := r.Info()
	_ = r.Close()
	if info.SampleRate != 48000 || info.Channels != 1 || info.BitsPerSample != 16 || info.Frames != 48000 {
		t.Fatalf("rendered WAV info = %+v, want 48000 Hz 1-ch 16-bit 48000 frames", info)
	}

	// Overwriting an existing rendered WAV without --force is refused (H2/A3).
	code, _, errOut = runArgs("beam", fixtureWAV, outWAV,
		"--mode", "stereo", "--from", "7.5", "--to", "8.0", "--gain", "6")
	if code != exitBadUsage || !strings.Contains(errOut, "--force") {
		t.Fatalf("overwrite without --force: exit %d, stderr %q", code, errOut)
	}

	// Re-rendering onto the same path with --force succeeds.
	code, out, errOut = runArgs("beam", fixtureWAV, outWAV,
		"--mode", "stereo", "--from", "7.5", "--to", "8.0", "--gain", "6", "--force")
	if code != exitOK {
		t.Fatalf("re-render stereo --force: exit %d, stderr:\n%s", code, errOut)
	}
	if !strings.Contains(out, "stereo-wide") || !strings.Contains(out, "+6.00 dB (manual") {
		t.Errorf("stereo stdout unexpected:\n%s", out)
	}
	r, err = ambi.Open(outWAV)
	if err != nil {
		t.Fatal(err)
	}
	info = r.Info()
	_ = r.Close()
	if info.Channels != 2 || info.Frames != 24000 {
		t.Fatalf("stereo WAV info = %+v, want 2-ch 24000 frames", info)
	}
}

func TestBeamRefusesOverwriteSourceAndBadUsage(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	// Direct source path (even with --force).
	code, _, errOut := runArgs("beam", fixtureWAV, fixtureWAV, "--from", "0", "--to", "1", "--force")
	if code != exitBadUsage || !strings.Contains(errOut, "never written to") {
		t.Errorf("source path --force: exit %d, stderr %q", code, errOut)
	}
	// Symlink to source path (even with --force).
	absFix, err := filepath.Abs(fixtureWAV)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.wav")
	if err := os.Symlink(absFix, link); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatal(err)
		}
		t.Logf("skipping symlink source check on Windows (needs Developer Mode/elevation): %v", err)
	} else {
		code, _, errOut = runArgs("beam", fixtureWAV, link, "--from", "0", "--to", "1", "--force")
		if code != exitBadUsage || !strings.Contains(errOut, "never written to") {
			t.Errorf("symlink to source --force: exit %d, stderr %q", code, errOut)
		}
	}
	// Directory as output (even with --force).
	code, _, errOut = runArgs("beam", fixtureWAV, dir, "--from", "0", "--to", "1", "--force")
	if code != exitBadUsage || !strings.Contains(errOut, "is a directory") {
		t.Errorf("dir output --force: exit %d, stderr %q", code, errOut)
	}
	// Any existing file (unrelated doc, unparseable WAV, 4-ch WAV) is refused without --force (H2/A3).
	note := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(note, []byte("do not overwrite"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errOut = runArgs("beam", fixtureWAV, note, "--from", "0", "--to", "1")
	if code != exitBadUsage || !strings.Contains(errOut, "already exists") {
		t.Errorf("existing file: exit %d, stderr %q", code, errOut)
	}
	unparseable := filepath.Join(dir, "alaw4ch.wav")
	if err := os.WriteFile(unparseable, []byte("RIFF\x00\x00\x00\x00WAVE"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errOut = runArgs("beam", fixtureWAV, unparseable, "--from", "0", "--to", "1")
	if code != exitBadUsage || !strings.Contains(errOut, "already exists") {
		t.Errorf("unparseable WAV: exit %d, stderr %q", code, errOut)
	}

	// Consistent exitBadUsage (2) for bad CLI flags and unused mode flags (H3/H4/H5).
	out := filepath.Join(dir, "x.wav")
	badCases := []struct {
		args []string
		want string
	}{
		{[]string{"beam", fixtureWAV}, "input recording and an output WAV"},
		{[]string{"beam", fixtureWAV, out, "--from", "5", "--to", "3"}, "is empty"},
		{[]string{"beam", fixtureWAV, out, "--from", "-1"}, "--from"},
		{[]string{"beam", fixtureWAV, out, "--to", "-1"}, "--to"},
		{[]string{"beam", fixtureWAV, out, "--from", "30"}, "past the end"},
		{[]string{"beam", fixtureWAV, out, "--pattern", "2"}, "--pattern"},
		{[]string{"beam", fixtureWAV, out, "--el", "91"}, "--el"},
		{[]string{"beam", fixtureWAV, out, "--az", "NaN"}, "--az"},
		{[]string{"beam", fixtureWAV, out, "--mode", "omni", "--az", "10"}, "only apply with --mode beam"},
		{[]string{"beam", fixtureWAV, out, "--mode", "stereo", "--pattern", "0.5"}, "only apply with --mode beam"},
		{[]string{"beam", fixtureWAV, out, "--hp", "10"}, "at least 20 Hz"},
		{[]string{"beam", fixtureWAV, out, "--band-lo", "1000", "--band-hi", "1010"}, "too narrow"},
	}
	for _, bc := range badCases {
		code, _, errOut = runArgs(bc.args...)
		if code != exitBadUsage || !strings.Contains(errOut, bc.want) {
			t.Errorf("%v: exit %d, stderr %q (want exit 2 containing %q)", bc.args, code, errOut, bc.want)
		}
	}
}
