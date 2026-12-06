package main

import (
	"fmt"
	"io"
	"strings"
)

// command is one subcommand. Until a command is built, card names where it
// will be built.
type command struct {
	name    string
	summary string
	card    string
}

var commands = []command{
	{"info", "print what the file says about itself", "R1.3"},
	{"analyse", "find directions in the whole file and write the cache", "R2.5"},
	{"track", "follow one harmonic source and print its bearing", "R3.2"},
	{"beam", "render a virtual microphone to a WAV", "R3.4"},
	{"config", "print the effective configuration and where each value came from", "R1.2"},
}

const (
	exitOK       = 0
	exitFailed   = 1
	exitBadUsage = 2
)

// run is the whole program, apart from the process exit. It returns the exit
// code.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_ = usage(stderr) // nowhere left to report a failed write to stderr
		return exitBadUsage
	}
	switch args[0] {
	case "-h", "-help", "--help", "help":
		if err := usage(stdout); err != nil {
			_, _ = fmt.Fprintf(stderr, "ambix: could not write the help: %v\n", err)
			return exitFailed
		}
		return exitOK
	}
	for _, c := range commands {
		if c.name == args[0] {
			return notBuilt(stderr, "the "+c.name+" command", c.card)
		}
	}
	if strings.HasPrefix(args[0], "-") {
		_, _ = fmt.Fprintf(stderr, "ambix: unknown flag %q. Run 'ambix -h' to see the commands.\n", args[0])
		return exitBadUsage
	}
	if len(args) > 1 && !allFlags(args[1:]) {
		_, _ = fmt.Fprintf(stderr, "ambix: unknown command %q. Run 'ambix -h' to see the commands, "+
			"or give one recording to open it.\n", args[0])
		return exitBadUsage
	}
	return notBuilt(stderr, "opening a recording in the browser", "R5.2")
}

func notBuilt(w io.Writer, what, card string) int {
	_, _ = fmt.Fprintf(w, "ambix: %s is not built yet (card %s).\n", what, card)
	return exitFailed
}

// usage writes the command list to w in one write, and returns its error.
func usage(w io.Writer) error {
	var b strings.Builder
	b.WriteString("ambix explores a first-order ambisonic field recording.\n")
	b.WriteString("Direction is measured. Distance is not.\n\nUsage:\n")
	fmt.Fprintf(&b, "  %-34s %s\n", "ambix <recording.wav>", "open the recording in the browser")
	for _, c := range commands {
		fmt.Fprintf(&b, "  %-34s %s\n", "ambix "+c.name, c.summary)
	}
	b.WriteString("\nEach command's full usage: ambix <command> -h (as each is built).\n")
	_, err := io.WriteString(w, b.String())
	return err
}

// allFlags reports whether every arg looks like a flag, as in
// "ambix rec.wav --no-browser".
func allFlags(args []string) bool {
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			return false
		}
	}
	return true
}
