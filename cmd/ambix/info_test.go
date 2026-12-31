package main

import (
	"bytes"
	"encoding/binary"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	fixtureWAV    = "../../fixtures/circles_pack2_797s_25s.wav"
	fixtureHeader = "../../fixtures/original_header_32k.bin"
)

var recording = flag.String("recording",
	"/Volumes/Projects/fpv/flights/2026-12-06-bark-huts-reserve/evidence/audio/261206_001.WAV",
	"the full recording, for the tests that compare against it (only read)")

func runInfo(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var o, e bytes.Buffer
	code = run(append([]string{"info"}, args...), testEnv(&o, &e))
	return code, o.String(), e.String()
}

// field returns the value printed for key, or "" if there is no such line.
// Keys fill a 15-character column (infoText).
func field(out, key string) string {
	for l := range strings.Lines(out) {
		if len(l) > 16 && strings.TrimSpace(l[:15]) == key {
			return strings.TrimSpace(l[16:])
		}
	}
	return ""
}

// Acceptance test 1 (SPEC.md 10).
func TestInfoOnTheFixture(t *testing.T) {
	t.Parallel()
	code, out, errOut := runInfo(t, fixtureWAV)
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	want := map[string]string{
		"format":       "48000 Hz, 4 channels, 24-bit PCM",
		"mode":         "Ambisonics A",
		"mic position": "Upright",
		"layout":       "h3vr-a-upright: A-format, FLU FRD BLD BRU, mic Upright (bext and iXML)",
		"A-format":     "true",
		"problems":     "none",
	}
	for k, v := range want {
		if got := field(out, k); got != v {
			t.Errorf("%s: %q, want %q", k, got, v)
		}
	}
	if c := field(out, "recorder clock"); !strings.Contains(c, "07:07:35") || !strings.Contains(c, "not the time") {
		t.Errorf("recorder clock %q should be labelled as the recorder's", c)
	}
}

// The full recording and its first 32 KB declare the same layout (card
// R1.3). Skipped when the recording is not on this machine.
func TestInfoFullRecordingAndHeaderAgree(t *testing.T) {
	t.Parallel()
	if _, err := os.Stat(*recording); err != nil {
		t.Skipf("no recording at %s", *recording)
	}
	_, full, _ := runInfo(t, *recording)
	_, head, _ := runInfo(t, fixtureHeader)
	if f, h := field(full, "layout"), field(head, "layout"); f == "" || f != h {
		t.Errorf("layout: recording %q, header %q", f, h)
	}
	if d := field(full, "duration"); !strings.HasPrefix(d, "37 min") {
		t.Errorf("duration %q", d)
	}
}

// plainWAV is a 4-channel file with no metadata at all, as ffmpeg leaves a
// cut (GOTCHAS.md 6).
func plainWAV(t *testing.T) string {
	t.Helper()
	le := binary.LittleEndian
	b := []byte("RIFF\x00\x00\x00\x00WAVEfmt ")
	b = le.AppendUint32(b, 16)
	b = le.AppendUint16(b, 1)
	b = le.AppendUint16(b, 4)
	b = le.AppendUint32(b, 48000)
	b = le.AppendUint32(b, 48000*8)
	b = le.AppendUint16(b, 8)
	b = le.AppendUint16(b, 16)
	b = append(b, "data"...)
	b = le.AppendUint32(b, 80)
	b = append(b, make([]byte, 80)...)
	p := filepath.Join(t.TempDir(), "cut.wav")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// A file that declares no layout still shows what it is, and is refused a
// layout with a sentence that says how to state one.
func TestInfoWithNoDeclaredLayout(t *testing.T) {
	t.Parallel()
	code, out, errOut := runInfo(t, plainWAV(t))
	if code != exitFailed || !strings.Contains(errOut, "--layout h3vr-a-upright") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
	if field(out, "format") != "48000 Hz, 4 channels, 16-bit PCM" || field(out, "A-format") != "false" {
		t.Errorf("the rest should still be printed:\n%s", out)
	}
}

func TestInfoLayoutStatedByHand(t *testing.T) {
	t.Parallel()
	code, out, errOut := runInfo(t, "--layout", "h3vr-a-upright", plainWAV(t))
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if l := field(out, "layout"); !strings.HasSuffix(l, "(stated by hand)") {
		t.Errorf("layout %q", l)
	}
	if d := field(out, "file declares"); !strings.Contains(d, "no usable layout") {
		t.Errorf("file declares %q", d)
	}
}

func TestInfoBFormatLayoutsStatedByHand(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		id     string
		prefix string
	}{
		{"ambix", "ambix: AmbiX, W Y Z X, mic none (stated by hand)"},
		{"fuma", "fuma: FuMa, W X Y Z, mic none (stated by hand)"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			t.Parallel()
			code, out, errOut := runInfo(t, "--layout", tc.id, plainWAV(t))
			if code != exitOK {
				t.Fatalf("exit %d: %s", code, errOut)
			}
			if got := field(out, "layout"); got != tc.prefix {
				t.Errorf("layout = %q, want %q", got, tc.prefix)
			}
			if got := field(out, "A-format"); got != "false" {
				t.Errorf("A-format = %q, want false", got)
			}
		})
	}
}

func TestInfoRefusesWhatItCannotUse(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		args     []string
		code     int
		mentions string
	}{
		{"no recording", nil, exitBadUsage, "give one recording"},
		{"two recordings", []string{fixtureWAV, fixtureWAV}, exitBadUsage, "give one recording"},
		{"missing file", []string{"/nonexistent/x.wav"}, exitFailed, "/nonexistent/x.wav"},
		{"not a WAV", []string{"info_test.go"}, exitFailed, "not a WAV file"},
		{"unknown layout", []string{"--layout", "h3vr", fixtureWAV}, exitFailed, "not a layout ambix knows"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if code, _, errOut := runInfo(t, c.args...); code != c.code || !strings.Contains(errOut, c.mentions) {
				t.Errorf("exit %d, want %d; stderr %q should mention %q", code, c.code, errOut, c.mentions)
			}
		})
	}
}
