package ambi

import (
	"fmt"
	"math"
	"math/bits"
	"math/cmplx"
)

// FFT is an in-place radix-2 transform. len(a) must be a power of two.
// The whole 37-minute file needs only about 90,000 transforms of 4096 points.
func FFT(a []complex128) error {
	n := len(a)
	if n == 0 || n&(n-1) != 0 {
		return fmt.Errorf("FFT length %d is not a power of two: use a power of two such as 4096", n)
	}
	shift := 64 - uint(bits.TrailingZeros(uint(n)))
	for i := range n {
		j := int(bits.Reverse64(uint64(i)) >> shift) //nolint:gosec // G115: i < n, so the reversed index fits in an int
		if j > i {
			a[i], a[j] = a[j], a[i]
		}
	}
	for size := 2; size <= n; size <<= 1 {
		half := size / 2
		step := cmplx.Rect(1, -2*math.Pi/float64(size))
		for start := 0; start < n; start += size {
			w := complex(1, 0)
			for k := range half {
				u, v := a[start+k], a[start+k+half]*w
				a[start+k], a[start+k+half] = u+v, u-v
				w *= step
			}
		}
	}
	return nil
}

// Hann returns a Hann window of length n.
func Hann(n int) []float64 {
	w := make([]float64, n)
	for i := range w {
		w[i] = 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/float64(n-1))
	}
	return w
}
