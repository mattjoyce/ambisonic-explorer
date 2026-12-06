// Package ambi reads first-order ambisonic recordings and analyses them:
// reading a Zoom H3-VR A-format WAV, converting it to B-format, finding the
// direction of arrival per time-frequency bin, and steering a virtual
// microphone.
//
// It began as the reference package in examples/go (lifted in card R0.2).
// The maths and the conventions are unchanged; the conventions are pinned by
// tests (see GOTCHAS.md 10 and 13). Do not loosen those tests.
package ambi
