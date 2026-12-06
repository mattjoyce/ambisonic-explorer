package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func runArgs(args ...string) (code int, stdout, stderr string) {
	var o, e bytes.Buffer
	code = run(args, &o, &e)
	return code, o.String(), e.String()
}

func TestHelpListsEveryCommand(t *testing.T) {
	t.Parallel()
	code, out, _ := runArgs("-h")
	if code != exitOK {
		t.Fatalf("exit %d, want %d", code, exitOK)
	}
	for _, c := range commands {
		if !strings.Contains(out, "ambix "+c.name) {
			t.Errorf("help does not mention %q:\n%s", c.name, out)
		}
	}
	if !strings.Contains(out, "Distance is not.") {
		t.Errorf("help should carry the honest label:\n%s", out)
	}
}

func TestNoArgumentsShowsUsageAndFails(t *testing.T) {
	t.Parallel()
	code, _, errOut := runArgs()
	if code != exitBadUsage || !strings.Contains(errOut, "Usage:") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
}

func TestUnknownCommandSaysWhatToType(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"anlayse", "x.wav"}, {"--nope"}} {
		code, _, errOut := runArgs(args...)
		if code != exitBadUsage || !strings.Contains(errOut, "ambix -h") {
			t.Errorf("%v: exit %d, stderr %q", args, code, errOut)
		}
	}
}

func TestStubsNameTheirCard(t *testing.T) {
	t.Parallel()
	for _, c := range commands {
		code, _, errOut := runArgs(c.name)
		if code != exitFailed || !strings.Contains(errOut, c.card) {
			t.Errorf("%s: exit %d, stderr %q", c.name, code, errOut)
		}
	}
	code, _, errOut := runArgs("recording.wav", "--no-browser")
	if code != exitFailed || !strings.Contains(errOut, "R5.2") {
		t.Errorf("open: exit %d, stderr %q", code, errOut)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

// Help that cannot be written must not report success (review finding, R0.4).
func TestHelpThatCannotBeWrittenFails(t *testing.T) {
	t.Parallel()
	var e bytes.Buffer
	if code := run([]string{"-h"}, failingWriter{}, &e); code != exitFailed {
		t.Errorf("exit %d, want %d", code, exitFailed)
	}
	if !strings.Contains(e.String(), "disk full") {
		t.Errorf("stderr should say why: %q", e.String())
	}
}
