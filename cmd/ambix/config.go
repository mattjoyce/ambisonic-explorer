package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"

	"github.com/mattjoyce/ambisonic-explorer/internal/config"
)

// configFlags are the flags every command that reads settings takes.
type configFlags struct {
	file string
	sets []string
}

func (cf *configFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&cf.file, "config", "", "read settings from `FILE` instead of the user config file")
	fs.Func("set", "set one setting, as `section.key=value`; repeatable; overrides everything else",
		func(s string) error { cf.sets = append(cf.sets, s); return nil })
}

// load composes the settings: built-in defaults, the config file, AMBIX_
// variables, --set flags.
func (cf *configFlags) load(e env) (config.Loaded, error) {
	o := config.Options{File: cf.file, FileRequired: cf.file != "", Environ: e.environ, Sets: cf.sets}
	if cf.file == "" {
		if dir, err := e.configDir(); err == nil {
			o.File = filepath.Join(dir, "ambix", "config.yaml")
		}
	}
	if dir, err := e.cacheDir(); err == nil {
		o.CacheDir = filepath.Join(dir, "ambix")
	}
	return config.Load(context.Background(), o)
}

// newFlags makes a command's flag set. Errors and -h go to stderr.
func newFlags(name, usage string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		_, _ = fmt.Fprintf(stderr, "Usage: %s\n\nFlags:\n", usage)
		fs.PrintDefaults()
	}
	return fs
}

// exitCode is the exit for a flag parse error: -h is not a failure, and
// flag has already said what was wrong with anything else.
func exitCode(err error) int {
	if errors.Is(err, flag.ErrHelp) {
		return exitOK
	}
	return exitBadUsage
}

// parse parses args for a command that takes no arguments, and returns an
// exit code when the command should stop.
func parse(fs *flag.FlagSet, args []string, stderr io.Writer) (int, bool) {
	err := fs.Parse(args)
	switch {
	case err != nil:
		return exitCode(err), true
	case fs.NArg() > 0:
		_, _ = fmt.Fprintf(stderr, "ambix %s: unexpected argument %q. Run 'ambix %s -h'.\n", fs.Name(), fs.Arg(0), fs.Name())
		return exitBadUsage, true
	}
	return 0, false
}

func configCmd(args []string, e env) int {
	var cf configFlags
	fs := newFlags("config", "ambix config [--config FILE] [--set section.key=value]...", e.stderr)
	cf.register(fs)
	if code, stop := parse(fs, args, e.stderr); stop {
		return code
	}
	l, err := cf.load(e)
	if err != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix config: %v\n", err)
		return exitFailed
	}
	if _, err := io.WriteString(e.stdout, l.Report()); err != nil {
		_, _ = fmt.Fprintf(e.stderr, "ambix config: could not write the report: %v\n", err)
		return exitFailed
	}
	return exitOK
}
