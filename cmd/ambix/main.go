// Command ambix explores a first-order ambisonic field recording: where each
// sound came from, when, and what it sounds like listening toward it.
//
//	ambix <recording.wav>            analyse if needed, serve, open the browser
//	ambix info <recording.wav>       print what the file says about itself
//	ambix analyse <recording.wav>    build the cache and exit
//	ambix track <recording.wav> --from 797 --to 822 [--csv out.csv]
//	ambix beam <recording.wav> out.wav --az -70 --el -15 [--from --to --pattern]
//	ambix config [--config FILE] [--set section.key=value]...
//	                                 print the effective configuration and where each value came from
//
// Settings come from, lowest first: built-in defaults, the config file
// (os.UserConfigDir()/ambix/config.yaml unless --config names one), AMBIX_
// environment variables, --set flags.
//
// See SPEC.md section 9.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	// Restore default signal handling as soon as the first signal cancels ctx,
	// so a second Ctrl-C terminates even if a worker is blocked in a stalled
	// SMB read (Fable R2.6 review, A2).
	context.AfterFunc(ctx, stop)
	code := run(os.Args[1:], env{
		ctx: ctx, stdout: os.Stdout, stderr: os.Stderr, environ: os.Environ(),
		configDir: os.UserConfigDir, cacheDir: os.UserCacheDir,
	})
	stop()
	os.Exit(code)
}
