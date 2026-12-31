package ambi

import (
	"bytes"
	"encoding/binary"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestBFormatDirectionAndScale verifies AmbiX (SN3D: W, Y, Z, X) and FuMa
// (W, X, Y, Z with W = p/sqrt(2)) map to the exact same internal B-format
// convention as AToB: |XYZ| = |W|, direction vectors point toward the source,
// and Beam(omni) = W/2 = p.
func TestBFormatDirectionAndScale(t *testing.T) {
	t.Parallel()
	dirs := [][2]float64{{0, 0}, {90, 0}, {-90, 0}, {180, 0}, {45, 30}, {-120, -20}, {10, 80}}
	for _, c := range dirs {
		ux, uy, uz := Unit(c[0], c[1])
		// Reference A-format
		flu, frd, bld, bru := capsuleSignals(c[0], c[1], 1)
		aw, ax, ay, az := AToB(flu, frd, bld, bru)

		// AmbiX SN3D: W=p, Y=p*uy, Z=p*uz, X=p*ux
		xw, xx, xy, xz := FromAmbiX(1, float32(uy), float32(uz), float32(ux))
		// FuMa: W=p/sqrt(2), X=p*ux, Y=p*uy, Z=p*uz
		fw, fx, fy, fz := FromFuMa(float32(1/math.Sqrt2), float32(ux), float32(uy), float32(uz))

		for _, tc := range []struct {
			name       string
			w, x, y, z float32
		}{
			{"AmbiX", xw, xx, xy, xz},
			{"FuMa", fw, fx, fy, fz},
		} {
			if math.Abs(float64(tc.w-aw)) > 1e-5 || math.Abs(float64(tc.x-ax)) > 1e-5 ||
				math.Abs(float64(tc.y-ay)) > 1e-5 || math.Abs(float64(tc.z-az)) > 1e-5 {
				t.Errorf("%s (%v,%v): got (%v,%v,%v,%v), want AToB (%v,%v,%v,%v)",
					tc.name, c[0], c[1], tc.w, tc.x, tc.y, tc.z, aw, ax, ay, az)
			}
			gotAz, gotEl := AzEl(float64(tc.w*tc.x), float64(tc.w*tc.y), float64(tc.w*tc.z))
			if d := math.Abs(angDiff(gotAz, c[0])); d > 0.01 && math.Abs(c[1]) < 89 {
				t.Errorf("%s (%v,%v): got az %v", tc.name, c[0], c[1], gotAz)
			}
			if math.Abs(gotEl-c[1]) > 0.01 {
				t.Errorf("%s (%v,%v): got el %v", tc.name, c[0], c[1], gotEl)
			}
			ratio := math.Sqrt(float64(tc.x*tc.x+tc.y*tc.y+tc.z*tc.z)) / float64(tc.w)
			if math.Abs(ratio-1) > 1e-5 {
				t.Errorf("%s (%v,%v): |XYZ|/|W| = %v, want 1", tc.name, c[0], c[1], ratio)
			}
			if got := Beam(tc.w, tc.x, tc.y, tc.z, c[0], c[1], 0.5); math.Abs(float64(got)-1) > 1e-5 {
				t.Errorf("%s (%v,%v): cardioid aimed at source = %v, want 1", tc.name, c[0], c[1], got)
			}
			if got := Beam(tc.w, tc.x, tc.y, tc.z, c[0]+180, -c[1], 0.5); math.Abs(float64(got)) > 1e-5 {
				t.Errorf("%s (%v,%v): cardioid aimed opposite = %v, want 0", tc.name, c[0], c[1], got)
			}
		}
	}
}

func TestBFormatMapDirectAndZeroPanic(t *testing.T) {
	t.Parallel()
	// Exercise bFormatMap directly (toB32, toBComplex, wSpec, wInternal) against A-format.
	ux, uy, uz := Unit(35, 25)
	flu, frd, bld, bru := capsuleSignals(35, 25, 0.75)
	rawA := []float32{flu, frd, bld, bru}
	rawAmbiX := []float32{0.75, float32(0.75 * uy), float32(0.75 * uz), float32(0.75 * ux)}
	rawFuMa := []float32{float32(0.75 / math.Sqrt2), float32(0.75 * ux), float32(0.75 * uy), float32(0.75 * uz)}

	aLay, err := LayoutByID("h3vr-a-upright")
	if err != nil {
		t.Fatal(err)
	}
	aMap, err := aLay.bFormat()
	if err != nil {
		t.Fatal(err)
	}
	refW, refX, refY, refZ := aMap.toB32(rawA[aMap.ch[0]], rawA[aMap.ch[1]], rawA[aMap.ch[2]], rawA[aMap.ch[3]])
	refSpec := aMap.wSpec(rawA, 0)
	refInt := aMap.wInternal(rawA, 0)

	for _, tc := range []struct {
		id  string
		raw []float32
	}{
		{"ambix", rawAmbiX},
		{"fuma", rawFuMa},
	} {
		lay, err := LayoutByID(tc.id)
		if err != nil {
			t.Fatal(err)
		}
		bm, err := lay.bFormat()
		if err != nil {
			t.Fatal(err)
		}
		w, x, y, z := bm.toB32(tc.raw[bm.ch[0]], tc.raw[bm.ch[1]], tc.raw[bm.ch[2]], tc.raw[bm.ch[3]])
		if math.Abs(float64(w-refW)) > 1e-5 || math.Abs(float64(x-refX)) > 1e-5 ||
			math.Abs(float64(y-refY)) > 1e-5 || math.Abs(float64(z-refZ)) > 1e-5 {
			t.Errorf("%s toB32 mismatch: got (%v,%v,%v,%v) want (%v,%v,%v,%v)", tc.id, w, x, y, z, refW, refX, refY, refZ)
		}
		cw, cx, cy, cz := bm.toBComplex(
			complex(float64(tc.raw[bm.ch[0]]), 0),
			complex(float64(tc.raw[bm.ch[1]]), 0),
			complex(float64(tc.raw[bm.ch[2]]), 0),
			complex(float64(tc.raw[bm.ch[3]]), 0),
		)
		if math.Abs(real(cw)-float64(refW)) > 1e-5 || math.Abs(real(cx)-float64(refX)) > 1e-5 ||
			math.Abs(real(cy)-float64(refY)) > 1e-5 || math.Abs(real(cz)-float64(refZ)) > 1e-5 {
			t.Errorf("%s toBComplex mismatch", tc.id)
		}
		if math.Abs(bm.wSpec(tc.raw, 0)-refSpec) > 1e-5 {
			t.Errorf("%s wSpec = %v, want %v", tc.id, bm.wSpec(tc.raw, 0), refSpec)
		}
		if math.Abs(bm.wInternal(tc.raw, 0)-refInt) > 1e-5 {
			t.Errorf("%s wInternal = %v, want %v", tc.id, bm.wInternal(tc.raw, 0), refInt)
		}
	}

	// Zero-value bFormatMap must panic loudly instead of silently returning zeros (S7).
	var zero bFormatMap
	assertPanics := func(name string, fn func()) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Errorf("%s on zero bFormatMap did not panic", name)
			}
		}()
		fn()
	}
	assertPanics("toB32", func() { _, _, _, _ = zero.toB32(1, 0, 0, 0) })
	assertPanics("toBComplex", func() { _, _, _, _ = zero.toBComplex(1, 0, 0, 0) })
	assertPanics("wSpec", func() { _ = zero.wSpec(rawA, 0) })
	assertPanics("wInternal", func() { _ = zero.wInternal(rawA, 0) })
}

func TestLayoutConflict(t *testing.T) {
	t.Parallel()
	aInfo := Info{
		Channels:    4,
		RecMode:     "Ambisonics A",
		MicPosition: "Upright",
		BextTracks:  []string{"FLU", "FRD", "BLD", "BRU"},
	}
	aLay, _ := LayoutByID("h3vr-a-upright")
	xLay, _ := LayoutByID("ambix")
	fLay, _ := LayoutByID("fuma")

	if w := aInfo.LayoutConflict(aLay); w != "" {
		t.Errorf("agreeing A-format gave unexpected conflict: %q", w)
	}
	if w := aInfo.LayoutConflict(xLay); !strings.Contains(w, "overrides") || !strings.Contains(w, "A-format") {
		t.Errorf("conflicting AmbiX on A-format gave %q, want warning", w)
	}
	xInfo := Info{
		Channels:    4,
		RecMode:     "Ambisonics B (AmbiX)",
		MicPosition: "Upright",
		BextTracks:  []string{"W", "Y", "Z", "X"},
	}
	if w := xInfo.LayoutConflict(xLay); w != "" {
		t.Errorf("agreeing AmbiX (with Mic Upright) gave unexpected conflict: %q", w)
	}
	if w := xInfo.LayoutConflict(fLay); !strings.Contains(w, "overrides") {
		t.Errorf("conflicting FuMa on AmbiX gave %q, want warning", w)
	}
	plain := Info{Channels: 4}
	if w := plain.LayoutConflict(xLay); w != "" {
		t.Errorf("plain file without declared layout gave unexpected conflict: %q", w)
	}
}

// writeSyntheticBFormatWAV creates a 4-channel 16-bit PCM WAV holding a
// synthetic harmonic/narrow-band plane wave from (azDeg, elDeg) in A-format,
// AmbiX (SN3D), or FuMa, with matching bext track/mode metadata.
func writeSyntheticBFormatWAV(t *testing.T, format string, tracks []string, azDeg, elDeg float64, secs int) string {
	t.Helper()
	const sr = 48000
	nFrames := sr * secs
	ux, uy, uz := Unit(azDeg, elDeg)

	pcm := make([]byte, nFrames*4*2)
	for i := range nFrames {
		ts := float64(i) / float64(sr)
		// 1000 Hz + harmonics (for DOA + tracker) and 1880 Hz tone (for presence)
		// plus tiny uncorrelated noise floor so median SNR / sidebands are well-defined.
		sig := 0.18*math.Sin(2*math.Pi*1000*ts) +
			0.10*math.Sin(2*math.Pi*2000*ts) +
			0.06*math.Sin(2*math.Pi*3000*ts) +
			0.12*math.Sin(2*math.Pi*1880*ts)
		// Deterministic pseudo-noise floor (~ -60 dB) so whitener/sidebands are non-zero.
		noise := 0.0004 * math.Sin(2*math.Pi*float64(i)*0.1731+float64(i%13)*0.7)

		var ch [4]float32
		switch format {
		case FormatA:
			flu, frd, bld, bru := capsuleSignals(azDeg, elDeg, sig)
			ch = [4]float32{flu + float32(noise), frd - float32(noise), bld + float32(noise*0.5), bru - float32(noise*0.5)}
		case FormatAmbiX:
			// ACN order W, Y, Z, X; SN3D
			vals := map[string]float32{
				"W": float32(sig + noise), "ACN0": float32(sig + noise),
				"Y": float32(sig*uy - noise*0.5), "ACN1": float32(sig*uy - noise*0.5),
				"Z": float32(sig*uz + noise*0.3), "ACN2": float32(sig*uz + noise*0.3),
				"X": float32(sig*ux - noise*0.7), "ACN3": float32(sig*ux - noise*0.7),
			}
			for k, name := range tracks {
				ch[k] = vals[strings.ToUpper(name)]
			}
		case FormatFuMa:
			vals := map[string]float32{
				"W": float32((sig + noise) / math.Sqrt2),
				"X": float32(sig*ux - noise*0.7),
				"Y": float32(sig*uy - noise*0.5),
				"Z": float32(sig*uz + noise*0.3),
			}
			for k, name := range tracks {
				ch[k] = vals[strings.ToUpper(name)]
			}
		default:
			t.Fatalf("unknown format %q", format)
		}
		for c := range 4 {
			s := max(-32767, min(32767, int(math.Round(float64(ch[c])*32767))))
			binary.LittleEndian.PutUint16(pcm[(i*4+c)*2:], uint16(int16(s)))
		}
	}

	// Build bext chunk with H3-VR style Description (zTRK1..4) and CodingHistory (Rec Mode / Mic Position).
	var desc strings.Builder
	for k, name := range tracks {
		desc.WriteString("zTRK" + string(rune('1'+k)) + "=" + name + "\r\n")
	}
	recMode := "Ambisonics A"
	switch format {
	case FormatAmbiX:
		recMode = "Ambisonics AmbiX"
	case FormatFuMa:
		recMode = "Ambisonics FuMa"
	}
	coding := "A=PCM,F=48000,W=16,M=multi,T=ZOOM H3-VR; Rec Mode=" + recMode + "; Mic Position=Upright;\r\n"
	bext := make([]byte, 602+len(coding))
	copy(bext[:256], desc.String())
	copy(bext[602:], coding)
	if len(bext)%2 == 1 {
		bext = append(bext, 0)
	}

	var fmtChunk [16]byte
	binary.LittleEndian.PutUint16(fmtChunk[0:], 1)      // PCM
	binary.LittleEndian.PutUint16(fmtChunk[2:], 4)      // channels
	binary.LittleEndian.PutUint32(fmtChunk[4:], sr)     // sample rate
	binary.LittleEndian.PutUint32(fmtChunk[8:], sr*4*2) // byte rate
	binary.LittleEndian.PutUint16(fmtChunk[12:], 4*2)   // block align
	binary.LittleEndian.PutUint16(fmtChunk[14:], 16)    // bits per sample

	var buf bytes.Buffer
	riffSize := uint32(4 + (8 + len(bext)) + (8 + len(fmtChunk)) + (8 + len(pcm)))
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, riffSize)
	buf.WriteString("WAVE")
	buf.WriteString("bext")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(bext)))
	buf.Write(bext)
	buf.WriteString("fmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(fmtChunk)))
	buf.Write(fmtChunk[:])
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(pcm)))
	buf.Write(pcm)

	path := filepath.Join(t.TempDir(), strings.ToLower(format)+".wav")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestBFormatEndToEndParity verifies that AmbiX (including ACN0..3 and permuted
// track orders) and FuMa recordings produce identical bearings, directness,
// omni/beam levels, spectrogram range, tone tracks, and narrow-band presence
// compared to an equivalent A-format recording.
func TestBFormatEndToEndParity(t *testing.T) {
	t.Parallel()
	const wantAz, wantEl = -55.0, 28.0

	cases := []struct {
		name   string
		format string
		tracks []string
		wantID string
	}{
		{"A-format reference", FormatA, []string{"FLU", "FRD", "BLD", "BRU"}, "h3vr-a-upright"},
		{"AmbiX WYZX", FormatAmbiX, []string{"W", "Y", "Z", "X"}, "ambix"},
		{"AmbiX ACN0..3", FormatAmbiX, []string{"ACN0", "ACN1", "ACN2", "ACN3"}, "ambix"},
		{"AmbiX permuted XWZY", FormatAmbiX, []string{"X", "W", "Z", "Y"}, "ambix"},
		{"FuMa WXYZ", FormatFuMa, []string{"W", "X", "Y", "Z"}, "fuma"},
		{"FuMa permuted ZYXW", FormatFuMa, []string{"Z", "Y", "X", "W"}, "fuma"},
	}

	var refOmniRMS float64
	var refSpecRange SpecRange
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeSyntheticBFormatWAV(t, tc.format, tc.tracks, wantAz, wantEl, 3)
			r, err := Open(path)
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			defer func() { _ = r.Close() }()

			layout, err := r.Info().Layout()
			if err != nil {
				t.Fatalf("Info.Layout: %v", err)
			}
			if layout.ID != tc.wantID || layout.Format != tc.format {
				t.Fatalf("layout = %+v, want ID=%q Format=%q", layout, tc.wantID, tc.format)
			}

			// 1. Tone tracker (Track) — full DOA Analyse is verified on pulsed
			// bursts in TestBFormatAnalyseBursts below.
			tp := DefaultTrackParams(48000)
			tp.From, tp.To = 0.2, 2.8
			tp.F0Lo, tp.F0Hi = 800, 1400
			rows, err := Track(t.Context(), r, layout, tp)
			if err != nil {
				t.Fatalf("Track: %v", err)
			}
			if len(rows) == 0 {
				t.Fatalf("Track returned 0 rows")
			}
			mid := rows[len(rows)/2]
			if math.Abs(mid.F0-1000) > 10 {
				t.Errorf("Track f0 = %.2f Hz, want ~1000 Hz", mid.F0)
			}
			if math.Abs(angDiff(mid.Az, wantAz)) > 1.0 || math.Abs(mid.El-wantEl) > 1.0 {
				t.Errorf("Track bearing = (%.2f, %.2f), want (%.2f, %.2f)", mid.Az, mid.El, wantAz, wantEl)
			}
			if mid.Direct < 0.95 {
				t.Errorf("Track direct = %.3f, want >= 0.95", mid.Direct)
			}

			// 3. Narrow-band presence (1880 Hz tone)
			pp := DefaultPresenceParams(1880)
			pp.HalfBandHz = 20
			pp.ThresholdDB = 10
			pres, err := Presence(t.Context(), r, layout, pp, 2)
			if err != nil {
				t.Fatalf("Presence: %v", err)
			}
			if len(pres.Rows) < 2 || !pres.Rows[1].On || pres.Rows[1].AzDeg == nil || pres.Rows[1].ElDeg == nil {
				t.Fatalf("Presence did not detect 1880 Hz tone: %+v", pres.Rows)
			}
			if math.Abs(angDiff(*pres.Rows[1].AzDeg, wantAz)) > 1.0 || math.Abs(*pres.Rows[1].ElDeg-wantEl) > 1.0 {
				t.Errorf("Presence bearing = (%.2f, %.2f), want (%.2f, %.2f)",
					*pres.Rows[1].AzDeg, *pres.Rows[1].ElDeg, wantAz, wantEl)
			}

			// 4. Audio rendering: omni level parity + cardioid beam front-to-back rejection
			omni, err := Render(t.Context(), r, layout, RenderParams{
				From: 0.5, To: 1.5, Mode: RenderOmni, HighpassHz: 150, AutoGain: false, GainDB: 0, LimitDBFS: -1,
			})
			if err != nil {
				t.Fatalf("Render omni: %v", err)
			}
			omniRMS := pcmRMS(omni.Samples)
			if i == 0 {
				refOmniRMS = omniRMS
			} else if dB := 20 * math.Log10(omniRMS/refOmniRMS); math.Abs(dB) > 0.1 {
				t.Errorf("omni level delta vs A-format = %.3f dB, want within 0.1 dB", dB)
			}

			beamFront, err := Render(t.Context(), r, layout, RenderParams{
				From: 0.5, To: 1.5, Mode: RenderBeam, Az: wantAz, El: wantEl, Pattern: 0.5,
				HighpassHz: 150, AutoGain: false, GainDB: 0, LimitDBFS: -1,
			})
			if err != nil {
				t.Fatalf("Render beamFront: %v", err)
			}
			beamBack, err := Render(t.Context(), r, layout, RenderParams{
				From: 0.5, To: 1.5, Mode: RenderBeam, Az: wantAz + 180, El: -wantEl, Pattern: 0.5,
				HighpassHz: 150, AutoGain: false, GainDB: 0, LimitDBFS: -1,
			})
			if err != nil {
				t.Fatalf("Render beamBack: %v", err)
			}
			fbrDB := 20 * math.Log10(pcmRMS(beamFront.Samples)/max(1e-9, pcmRMS(beamBack.Samples)))
			if fbrDB < 25 {
				t.Errorf("cardioid front-to-back ratio = %.2f dB, want >= 25 dB", fbrDB)
			}

			// 5. Spectrogram range + PNG tile parity
			srng, err := EstimateSpecRange(t.Context(), r, layout)
			if err != nil {
				t.Fatalf("EstimateSpecRange: %v", err)
			}
			if i == 0 {
				refSpecRange = srng
			} else if math.Abs(srng.MaxDB-refSpecRange.MaxDB) > 0.25 || math.Abs(srng.MinDB-refSpecRange.MinDB) > 0.5 {
				t.Errorf("SpecRange = %+v, want close to A-format %+v", srng, refSpecRange)
			}
			tilePNG, err := RenderSpecTile(t.Context(), r, layout, 0, 0, srng)
			if err != nil {
				t.Fatalf("RenderSpecTile: %v", err)
			}
			img, err := png.Decode(bytes.NewReader(tilePNG))
			if err != nil || img.Bounds().Dx() != SpecTileWidth || img.Bounds().Dy() != SpecTileHeight {
				t.Fatalf("invalid spec tile PNG: err=%v bounds=%v", err, img)
			}
		})
	}
}

// TestBFormatAnalyseBursts verifies full DOA point-cloud analysis (pass 1 +
// pass 2) on pulsed AmbiX and FuMa plane waves across multiple octants.
func TestBFormatAnalyseBursts(t *testing.T) {
	t.Parallel()
	const sr = 48000
	const secs = 4
	nFrames := sr * secs

	dirs := [][2]float64{{35, 20}, {-135, -25}, {90, 55}}
	for _, format := range []string{FormatAmbiX, FormatFuMa} {
		for _, d := range dirs {
			ux, uy, uz := Unit(d[0], d[1])
			pcm := make([]byte, nFrames*4*2)
			for i := range nFrames {
				ts := float64(i) / float64(sr)
				// Tone only active in [2.0, 3.0) so file median is the noise floor.
				sig := 0.0
				if ts >= 2.0 && ts < 3.0 {
					sig = 0.25 * math.Sin(2*math.Pi*1200*ts)
				}
				noise := 0.0005 * math.Sin(2*math.Pi*float64(i)*0.213+float64(i%17)*0.4)
				var ch [4]float32
				if format == FormatAmbiX {
					ch = [4]float32{
						float32(sig + noise),
						float32(sig*uy - noise*0.6),
						float32(sig*uz + noise*0.4),
						float32(sig*ux - noise*0.8),
					}
				} else {
					ch = [4]float32{
						float32((sig + noise) / math.Sqrt2),
						float32(sig*ux - noise*0.8),
						float32(sig*uy - noise*0.6),
						float32(sig*uz + noise*0.4),
					}
				}
				for c := range 4 {
					s := max(-32767, min(32767, int(math.Round(float64(ch[c])*32767))))
					binary.LittleEndian.PutUint16(pcm[(i*4+c)*2:], uint16(int16(s)))
				}
			}

			var fmtChunk [16]byte
			binary.LittleEndian.PutUint16(fmtChunk[0:], 1)
			binary.LittleEndian.PutUint16(fmtChunk[2:], 4)
			binary.LittleEndian.PutUint32(fmtChunk[4:], sr)
			binary.LittleEndian.PutUint32(fmtChunk[8:], sr*4*2)
			binary.LittleEndian.PutUint16(fmtChunk[12:], 4*2)
			binary.LittleEndian.PutUint16(fmtChunk[14:], 16)
			var buf bytes.Buffer
			buf.WriteString("RIFF")
			_ = binary.Write(&buf, binary.LittleEndian, uint32(4+8+len(fmtChunk)+8+len(pcm)))
			buf.WriteString("WAVE")
			buf.WriteString("fmt ")
			_ = binary.Write(&buf, binary.LittleEndian, uint32(len(fmtChunk)))
			buf.Write(fmtChunk[:])
			buf.WriteString("data")
			_ = binary.Write(&buf, binary.LittleEndian, uint32(len(pcm)))
			buf.Write(pcm)

			p := filepath.Join(t.TempDir(), "burst.wav")
			if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
				t.Fatal(err)
			}
			r, err := Open(p)
			if err != nil {
				t.Fatal(err)
			}
			layoutID := "ambix"
			if format == FormatFuMa {
				layoutID = "fuma"
			}
			layout, err := LayoutByID(layoutID)
			if err != nil {
				t.Fatal(err)
			}
			pts, err := Analyse(t.Context(), r, layout, DefaultParams(sr))
			_ = r.Close()
			if err != nil {
				t.Fatalf("%s (%v,%v) Analyse: %v", format, d[0], d[1], err)
			}
			az, el, conc, n := MeanBearing(pts, 2.1, 2.9, 1000, 1400)
			if n == 0 {
				t.Fatalf("%s (%v,%v): 0 points in burst window", format, d[0], d[1])
			}
			if math.Abs(angDiff(az, d[0])) > 1.0 || math.Abs(el-d[1]) > 1.0 || conc < 0.99 {
				t.Errorf("%s (%v,%v): got az=%.2f el=%.2f conc=%.4f (n=%d)", format, d[0], d[1], az, el, conc, n)
			}
		}
	}
}

func pcmRMS(samples []int16) float64 {
	if len(samples) == 0 {
		return 0
	}
	var sum float64
	for _, s := range samples {
		v := float64(s) / 32767.0
		sum += v * v
	}
	return math.Sqrt(sum / float64(len(samples)))
}
