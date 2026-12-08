package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ambix config shows a value from each layer with the layer's name
// (card R1.2's first acceptance criterion).
func TestConfigNamesEachLayer(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "ambix.yaml")
	if err := os.WriteFile(file, []byte("analysis:\n  snr_db: 12\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var o, e bytes.Buffer
	code := run([]string{"config", "--config", file, "--set", "analysis.top=15"},
		testEnv(&o, &e, "AMBIX_SERVER_PORT=8123"))
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, e.String())
	}
	for _, line := range []string{
		"analysis.min_direct 0.7   default",
		"analysis.snr_db 12   file " + file + ":2",
		"server.port 8123   env AMBIX_SERVER_PORT",
		"analysis.top 15   --set analysis.top=15",
	} {
		if !hasLine(o.String(), line) {
			t.Errorf("no line %q in:\n%s", line, o.String())
		}
	}
}

// hasLine reports whether out has a line equal to want, ignoring runs of
// spaces (the report pads its columns).
func hasLine(out, want string) bool {
	for l := range strings.Lines(out) {
		if strings.Join(strings.Fields(l), " ") == strings.Join(strings.Fields(want), " ") {
			return true
		}
	}
	return false
}

func TestConfigRefusesWhatItCannotUse(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		args     []string
		environ  []string
		code     int
		mentions string
	}{
		{"unknown variable", []string{"config"}, []string{"AMBIX_SNR=3"}, exitFailed, "AMBIX_SNR"},
		{"unknown key", []string{"config", "--set", "analysis.snr=3"}, nil, exitFailed, "not a setting"},
		{"missing named file", []string{"config", "--config", "/nonexistent/x.yaml"}, nil, exitFailed, "/nonexistent/x.yaml"},
		{"stray argument", []string{"config", "rec.wav"}, nil, exitBadUsage, "unexpected argument"},
		{"unknown flag", []string{"config", "--port", "1"}, nil, exitBadUsage, "-port"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var o, e bytes.Buffer
			if code := run(c.args, testEnv(&o, &e, c.environ...)); code != c.code || !strings.Contains(e.String(), c.mentions) {
				t.Errorf("exit %d, want %d; stderr %q should mention %q", code, c.code, e.String(), c.mentions)
			}
		})
	}
}
