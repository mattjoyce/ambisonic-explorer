package ambi

import "math"

// Axes used everywhere in this code (the usual ambisonic convention):
//
//	X = front of the microphone
//	Y = left
//	Z = up
//	azimuth  = atan2(Y, X), positive to the LEFT (anticlockwise seen from above)
//	elevation = asin(Z), positive up
//
// A-format is the four raw capsule signals of a tetrahedral microphone.
// The H3-VR in "Ambisonics A" mode, mic upright, writes them in this order:
//
//	ch0 FLU front-left-up     direction (+1,+1,+1)/sqrt3
//	ch1 FRD front-right-down  direction (+1,-1,-1)/sqrt3
//	ch2 BLD back-left-down    direction (-1,+1,-1)/sqrt3
//	ch3 BRU back-right-up     direction (-1,-1,+1)/sqrt3
//
// Each capsule is close to a cardioid: 0.5*(p + u.n), with p the pressure,
// u the particle-velocity direction term and n the capsule direction.
// Summing and differencing gives:
//
//	W = FLU+FRD+BLD+BRU  = 2p            (omni)
//	X = FLU+FRD-BLD-BRU  = (2/sqrt3) ux  (figure of eight, front-back)
//	Y = FLU-FRD+BLD-BRU  = (2/sqrt3) uy  (left-right)
//	Z = FLU-FRD-BLD+BRU  = (2/sqrt3) uz  (up-down)
//
// AToB multiplies X, Y, Z by sqrt3 so that for one plane wave |X,Y,Z| = |W|.
// That scaling is what makes the "directness" figure in doa.go read 1.0 for a
// single clean source. It is NOT a standard interchange normalisation; see
// ToAmbiX for writing files other tools can open.
//
// This is the plain matrix. It has no capsule-spacing correction filters, so
// direction gets less sure above a few kHz. See GOTCHAS.md.
const sqrt3 = 1.7320508075688772

// AToB converts one frame of capsule samples in place of four outputs.
// Works on real time-domain samples and on complex spectra alike, since it
// is linear; the complex version is inlined in doa.go.
func AToB(flu, frd, bld, bru float32) (w, x, y, z float32) {
	w = flu + frd + bld + bru
	x = (flu + frd - bld - bru) * sqrt3
	y = (flu - frd + bld - bru) * sqrt3
	z = (flu - frd - bld + bru) * sqrt3
	return
}

const (
	ambixWGain = 2.0
	fumaWGain  = 2.0 * math.Sqrt2
	bFormatXYZ = 2.0
)

// FromAmbiX converts one frame of AmbiX (ACN channel order W, Y, Z, X; SN3D
// normalisation) into ambix's internal B-format convention (W = 2p,
// [X, Y, Z] = 2p*u so |X,Y,Z| = |W| for one plane wave and Beam's W/2 = p).
func FromAmbiX(wIn, yIn, zIn, xIn float32) (w, x, y, z float32) {
	return float32(ambixWGain) * wIn, float32(bFormatXYZ) * xIn, float32(bFormatXYZ) * yIn, float32(bFormatXYZ) * zIn
}

// FromFuMa converts one frame of FuMa B-format (channel order W, X, Y, Z;
// W scaled by 1/sqrt(2) relative to X, Y, Z) into ambix's internal B-format
// convention (W = 2p, [X, Y, Z] = 2p*u so |X,Y,Z| = |W| for one plane wave
// and Beam's W/2 = p).
func FromFuMa(wIn, xIn, yIn, zIn float32) (w, x, y, z float32) {
	return float32(fumaWGain) * wIn, float32(bFormatXYZ) * xIn, float32(bFormatXYZ) * yIn, float32(bFormatXYZ) * zIn
}

// ToAmbiX rescales one AToB frame to AmbiX (channel order W,Y,Z,X = ACN,
// SN3D normalisation) at a level where a full-scale capsule signal from the
// front gives W near 0.5. Use this when writing a B-format file.
func ToAmbiX(w, x, y, z float32) (acn0, acn1, acn2, acn3 float32) {
	const g = 0.25 // W = 2p -> p/2 ; first-order SN3D components share the same gain here
	return w * g, y * g, z * g, x * g
}

// Unit returns the unit vector for an azimuth and elevation in degrees.
func Unit(azDeg, elDeg float64) (x, y, z float64) {
	a, e := azDeg*math.Pi/180, elDeg*math.Pi/180
	return math.Cos(e) * math.Cos(a), math.Cos(e) * math.Sin(a), math.Sin(e)
}

// AzEl is the inverse of Unit.
func AzEl(x, y, z float64) (azDeg, elDeg float64) {
	n := math.Sqrt(x*x + y*y + z*z)
	if n == 0 {
		return 0, 0
	}
	return math.Atan2(y, x) * 180 / math.Pi, math.Asin(z/n) * 180 / math.Pi
}

// Beam steers a first-order virtual microphone at (azDeg, elDeg).
// pattern: 0 = figure of eight, 0.5 = cardioid, 1 = omni. 0.25 (hypercardioid)
// is the most selective a first-order mic gets; its rejection is modest
// (about 6 dB directivity index), so do not promise "isolating" a source.
func Beam(w, x, y, z float32, azDeg, elDeg, pattern float64) float32 {
	ux, uy, uz := Unit(azDeg, elDeg)
	omni := float64(w) / 2
	vel := (float64(x)*ux + float64(y)*uy + float64(z)*uz) / 2
	return float32(pattern*omni + (1-pattern)*vel)
}
