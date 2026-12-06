package ambi

import (
	"math"
	"math/bits"
	"math/cmplx"
)

// FFT is an in-place radix-2 transform. len(a) must be a power of two.
// Fine for reference use; the product can swap in a faster library, but the
// whole 37-minute file needs only about 90,000 transforms of 4096 points.
func FFT(a []complex128) {
	n := len(a)
	if n&(n-1) != 0 {
		panic("FFT length must be a power of two")
	}
	shift := 64 - uint(bits.TrailingZeros(uint(n)))
	for i := 0; i < n; i++ {
		j := int(bits.Reverse64(uint64(i)) >> shift)
		if j > i {
			a[i], a[j] = a[j], a[i]
		}
	}
	for size := 2; size <= n; size <<= 1 {
		half := size / 2
		step := cmplx.Rect(1, -2*math.Pi/float64(size))
		for start := 0; start < n; start += size {
			w := complex(1, 0)
			for k := 0; k < half; k++ {
				u, v := a[start+k], a[start+k+half]*w
				a[start+k], a[start+k+half] = u+v, u-v
				w *= step
			}
		}
	}
}

// Hann returns a Hann window of length n.
func Hann(n int) []float64 {
	w := make([]float64, n)
	for i := range w {
		w[i] = 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/float64(n-1))
	}
	return w
}
