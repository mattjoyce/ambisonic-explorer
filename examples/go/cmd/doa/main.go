// doa prints the bearing of the loudest clear tones in a band, second by second.
//
//	go run ./cmd/doa ../../fixtures/circles_pack2_797s_25s.wav 900 2200
package main

import (
	"fmt"
	"os"
	"strconv"

	"ambiexample/ambi"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: doa file.wav [fLo fHi]")
		os.Exit(2)
	}
	f0, f1 := 900.0, 2200.0
	if len(os.Args) >= 4 {
		f0, _ = strconv.ParseFloat(os.Args[2], 64)
		f1, _ = strconv.ParseFloat(os.Args[3], 64)
	}
	r, err := ambi.Open(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer r.Close()
	p := ambi.DefaultParams(r.SampleRate)
	pts := ambi.Analyse(r, p)
	fmt.Printf("%d points from %.1f s\n", len(pts), float64(r.Frames)/float64(r.SampleRate))
	dur := float64(r.Frames) / float64(r.SampleRate)
	for t := 0.0; t < dur; t += 0.5 {
		az, el, conc, n := ambi.MeanBearing(pts, t, t+0.5, float32(f0), float32(f1))
		if n < 3 {
			fmt.Printf("%6.1f s   -\n", t)
			continue
		}
		side := "left "
		if az < 0 {
			side = "right"
		}
		fmt.Printf("%6.1f s   az %+5.0f (%s)  el %+4.0f  agreement %.2f  n=%d\n", t, az, side, el, conc, n)
	}
}
