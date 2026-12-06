// Command ambix explores a first-order ambisonic field recording: where each
// sound came from, when, and what it sounds like listening toward it.
//
//	ambix <recording.wav>            analyse if needed, serve, open the browser
//	ambix info <recording.wav>       print what the file says about itself
//	ambix analyse <recording.wav>    build the cache and exit
//	ambix track <recording.wav> --from 797 --to 822 [--csv out.csv]
//	ambix beam <recording.wav> out.wav --az -70 --el -15 [--from --to --pattern]
//	ambix config                     print the effective configuration and where each value came from
//
// See SPEC.md section 9.
package main

import (
	"os"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}
