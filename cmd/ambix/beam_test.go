package main

import (
	"os"
	"path/filepath"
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
	r, err := ambi.Open(outWAV)
	if err != nil {
		t.Fatalf("open rendered WAV: %v", err)
	}
	info := r.Info()
	_ = r.Close()
	if info.SampleRate != 48000 || info.Channels != 1 || info.BitsPerSample != 16 || info.Frames != 48000 {
		t.Fatalf("rendered WAV info = %+v, want 48000 Hz 1-ch 16-bit 48000 frames", info)
	}

	// Re-rendering onto the same 1-channel rendered WAV is allowed (manual gain + stereo).
	code, out, errOut = runArgs("beam", fixtureWAV, outWAV,
		"--mode", "stereo", "--from", "7.5", "--to", "8.0", "--gain", "6")
	if code != exitOK {
		t.Fatalf("re-render stereo: exit %d, stderr:\n%s", code, errOut)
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

func TestBeamRefusesOverwriteSourceAndUnsafePaths(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	// Direct source path.
	code, _, errOut := runArgs("beam", fixtureWAV, fixtureWAV, "--from", "0", "--to", "1")
	if code != exitBadUsage || !strings.Contains(errOut, "never written to") {
		t.Errorf("source path: exit %d, stderr %q", code, errOut)
	}
	// Symlink to source path.
	absFix, err := filepath.Abs(fixtureWAV)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.wav")
	if err := os.Symlink(absFix, link); err != nil {
		t.Fatal(err)
	}
	code, _, errOut = runArgs("beam", fixtureWAV, link, "--from", "0", "--to", "1")
	if code != exitBadUsage || !strings.Contains(errOut, "never written to") {
		t.Errorf("symlink to source: exit %d, stderr %q", code, errOut)
	}
	// Directory as output.
	code, _, errOut = runArgs("beam", fixtureWAV, dir, "--from", "0", "--to", "1")
	if code != exitBadUsage || !strings.Contains(errOut, "is a directory") {
		t.Errorf("dir output: exit %d, stderr %q", code, errOut)
	}
	// Unrelated non-WAV file.
	note := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(note, []byte("do not overwrite"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errOut = runArgs("beam", fixtureWAV, note, "--from", "0", "--to", "1")
	if code != exitBadUsage || !strings.Contains(errOut, "not a rendered WAV") {
		t.Errorf("non-WAV output: exit %d, stderr %q", code, errOut)
	}
	// Another 4-channel recording copy.
	copy4ch := filepath.Join(dir, "other_recording.wav")
	raw, err := os.ReadFile(fixtureWAV)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(copy4ch, raw[:65536], 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errOut = runArgs("beam", fixtureWAV, copy4ch, "--from", "0", "--to", "1")
	if code != exitBadUsage || !strings.Contains(errOut, "4-channel recording") {
		t.Errorf("4-ch recording output: exit %d, stderr %q", code, errOut)
	}
	// Missing output arg and invalid time range.
	code, _, errOut = runArgs("beam", fixtureWAV)
	if code != exitBadUsage || !strings.Contains(errOut, "input recording and an output WAV") {
		t.Errorf("missing out: exit %d, stderr %q", code, errOut)
	}
	code, _, errOut = runArgs("beam", fixtureWAV, filepath.Join(dir, "x.wav"), "--from", "5", "--to", "3")
	if code != exitBadUsage || !strings.Contains(errOut, "is empty") {
		t.Errorf("bad range: exit %d, stderr %q", code, errOut)
	}
}
