// beam renders a virtual microphone pointed at one direction to a mono WAV.
//
//	go run ./cmd/beam in.wav out.wav -70 -15 0.25
//
// Arguments: azimuth and elevation in degrees (azimuth positive to the left),
// then the pattern: 0.5 cardioid, 0.25 hypercardioid, 1 omni.
package main

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"strconv"

	"ambiexample/ambi"
)

func main() {
	if len(os.Args) != 6 {
		fmt.Fprintln(os.Stderr, "usage: beam in.wav out.wav azDeg elDeg pattern")
		os.Exit(2)
	}
	az, _ := strconv.ParseFloat(os.Args[3], 64)
	el, _ := strconv.ParseFloat(os.Args[4], 64)
	pat, _ := strconv.ParseFloat(os.Args[5], 64)
	r, err := ambi.Open(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer r.Close()
	if !r.IsAFormat() {
		fmt.Fprintln(os.Stderr, "warning: file does not declare FLU,FRD,BLD,BRU; assuming that order")
	}
	const block = 48000
	raw := make([]float32, block*4)
	out := make([]float32, 0, r.Frames)
	var peak float64
	for pos := int64(0); pos < r.Frames; pos += block {
		if err := r.ReadFrames(pos, raw); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		n := int(min(int64(block), r.Frames-pos))
		for i := 0; i < n; i++ {
			w, x, y, z := ambi.AToB(raw[i*4], raw[i*4+1], raw[i*4+2], raw[i*4+3])
			s := ambi.Beam(w, x, y, z, az, el, pat)
			out = append(out, s)
			peak = math.Max(peak, math.Abs(float64(s)))
		}
	}
	// Field recordings are quiet. Normalise to -3 dBFS for listening, and say
	// so: a product must show the gain it applied, never hide it.
	gain := 1.0
	if peak > 0 {
		gain = 0.707 / peak
	}
	fmt.Printf("peak %.4f, applying %.1f dB gain\n", peak, 20*math.Log10(gain))
	f, err := os.Create(os.Args[2])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer f.Close()
	data := uint32(len(out) * 2)
	hdr := make([]byte, 44)
	copy(hdr[0:], "RIFF")
	binary.LittleEndian.PutUint32(hdr[4:], 36+data)
	copy(hdr[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(hdr[16:], 16)
	binary.LittleEndian.PutUint16(hdr[20:], 1)
	binary.LittleEndian.PutUint16(hdr[22:], 1)
	binary.LittleEndian.PutUint32(hdr[24:], uint32(r.SampleRate))
	binary.LittleEndian.PutUint32(hdr[28:], uint32(r.SampleRate*2))
	binary.LittleEndian.PutUint16(hdr[32:], 2)
	binary.LittleEndian.PutUint16(hdr[34:], 16)
	copy(hdr[36:], "data")
	binary.LittleEndian.PutUint32(hdr[40:], data)
	f.Write(hdr)
	b := make([]byte, len(out)*2)
	for i, s := range out {
		binary.LittleEndian.PutUint16(b[i*2:], uint16(int16(math.Round(float64(s)*gain*32767))))
	}
	f.Write(b)
}
