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
		usage(stderr)
		return exitBadUsage
	}
	switch args[0] {
	case "-h", "-help", "--help", "help":
		usage(stdout)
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
	if len(args) > 1 {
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

func usage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "ambix explores a first-order ambisonic field recording.")
	_, _ = fmt.Fprintln(w, "Direction is measured. Distance is not.")
	_, _ = fmt.Fprintln(w)
	_, _ = fmt.Fprintln(w, "Usage:")
	_, _ = fmt.Fprintf(w, "  %-34s %s\n", "ambix <recording.wav>", "open the recording in the browser")
	for _, c := range commands {
		_, _ = fmt.Fprintf(w, "  %-34s %s\n", "ambix "+c.name, c.summary)
	}
	_, _ = fmt.Fprintln(w)
	_, _ = fmt.Fprintln(w, "Each command's full usage: ambix <command> -h (as each is built).")
}
