// wavinfo prints what a recording says about itself.
//
//	go run ./cmd/wavinfo ../../fixtures/original_header_32k.bin
package main

import (
	"fmt"
	"os"

	"ambiexample/ambi"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: wavinfo file.wav")
		os.Exit(2)
	}
	r, err := ambi.Open(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer r.Close()
	fmt.Printf("format      %d Hz, %d channels, %d bit, float=%v\n", r.SampleRate, r.Channels, r.BitsPerSample, r.Float)
	fmt.Printf("length      %d frames, %.2f s\n", r.Frames, float64(r.Frames)/float64(r.SampleRate))
	fmt.Printf("originator  %q\n", r.Originator)
	fmt.Printf("clock       %s %s (recorder's own clock; time reference %d samples = %.0f s after midnight)\n",
		r.Date, r.Time, r.TimeReference, float64(r.TimeReference)/float64(r.SampleRate))
	fmt.Printf("tracks      %v\n", r.TrackNames)
	fmt.Printf("rec mode    %q\n", r.RecMode)
	fmt.Printf("mic         %q\n", r.MicPosition)
	fmt.Printf("A-format    %v\n", r.IsAFormat())
}
