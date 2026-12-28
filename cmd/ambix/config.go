package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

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
	return config.Load(e.context(), o)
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

// parseInterspersed parses flags anywhere in args (before or after positional
// arguments, stopping flag parsing at a real "--") so commands match SPEC.md 9's
// "ambix track <file> --from ..." as well as Go's "--from ... <file>" order.
// Walking forward once distinguishes a "--" terminator from a "--" consumed as
// a flag's value (Fable R3.5 review, H7).
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if len(a) < 2 || a[0] != '-' {
			pos = append(pos, a)
			continue
		}
		flags = append(flags, a)
		if !strings.Contains(a, "=") && flagExpectsValue(fs, a) && i+1 < len(args) {
			i++
			flags = append(flags, args[i])
		}
	}
	if err := fs.Parse(flags); err != nil {
		return nil, err
	}
	return pos, nil
}

// flagExpectsValue reports whether token a (starting with '-') names a known
// non-boolean flag in fs that takes the next argv element as its value.
func flagExpectsValue(fs *flag.FlagSet, a string) bool {
	name := a[1:]
	if len(name) > 0 && name[0] == '-' {
		name = name[1:]
	}
	f := fs.Lookup(name)
	if f == nil {
		return false
	}
	type boolFlag interface{ IsBoolFlag() bool }
	if bf, ok := f.Value.(boolFlag); ok && bf.IsBoolFlag() {
		return false
	}
	return true
}

// checkExportOutputPath enforces one fail-closed overwrite rule for CLI
// commands that write exported files (ambix beam, ambix track --csv):
//   - never overwrite the source recording (even with --force)
//   - never write to a directory (even with --force)
//   - refuse any existing file unless --force is set (Fable R3.5 review, H2/A3).
func checkExportOutputPath(inPath, outPath, outArg, kind, exampleName string, force bool) error {
	if samePath(inPath, outPath) {
		return fmt.Errorf("%s %s names the recording itself: the source recording is never written to", kind, outArg)
	}
	if st, err := os.Stat(outPath); err == nil && st.IsDir() { //nolint:gosec // G703: user-chosen CLI output path checked before overwriting
		return fmt.Errorf("%s %s is a directory: give a file path, such as %s",
			kind, outArg, filepath.Join(outArg, exampleName))
	}
	_, err := os.Lstat(outPath) //nolint:gosec // G703: user-chosen CLI output path checked before overwriting
	switch {
	case err == nil:
		if !force {
			return fmt.Errorf("%s %s already exists: choose another path or pass --force to overwrite", kind, outArg)
		}
	case !errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("%s %s: %w", kind, outArg, err)
	}
	return nil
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
