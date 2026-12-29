package ambi

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
)

// writeSyntheticAFormatWAV writes a 4-channel 16-bit PCM WAV with H3-VR A-format
// capsule labels in bext so Info().Layout() resolves cleanly.
func writeSyntheticAFormatWAV(t *testing.T, sr, frames int, fill func(i int) (flu, frd, bld, bru float64)) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "synth_aformat.wav")
	const ch = 4
	const bps = 16
	dataBytes := frames * ch * (bps / 8)
	// Minimal bext with zTRK1..4 and CodingHistory so Layout() identifies upright H3-VR A-format.
	codingHistory := "A=PCM,F=48000,W=16,M=multi,T=ZOOM H3-VR; Rec Mode=Ambisonics A; Mic Position=Upright;\r\n"
	bextLen := 602 + len(codingHistory)
	if bextLen%2 != 0 {
		bextLen++
	}
	bext := make([]byte, bextLen)
	copy(bext[:256], "zTRK1=FLU\r\nzTRK2=FRD\r\nzTRK3=BLD\r\nzTRK4=BRU\r\n")
	copy(bext[602:], codingHistory)

	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(4+8+16+8+len(bext)+8+dataBytes))
	buf.WriteString("WAVE")

	buf.WriteString("fmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1)) // PCM
	_ = binary.Write(&buf, binary.LittleEndian, uint16(ch))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sr))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sr*ch*(bps/8)))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(ch*(bps/8)))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(bps))

	buf.WriteString("bext")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(bext)))
	buf.Write(bext)

	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(dataBytes))
	pcm := make([]int16, frames*ch)
	for i := range frames {
		flu, frd, bld, bru := fill(i)
		pcm[i*4+0] = int16(max(-32767.0, min(32767.0, math.Round(flu*32767.0))))
		pcm[i*4+1] = int16(max(-32767.0, min(32767.0, math.Round(frd*32767.0))))
		pcm[i*4+2] = int16(max(-32767.0, min(32767.0, math.Round(bld*32767.0))))
		pcm[i*4+3] = int16(max(-32767.0, min(32767.0, math.Round(bru*32767.0))))
	}
	_ = binary.Write(&buf, binary.LittleEndian, pcm)
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPlanSpecGeometry(t *testing.T) {
	t.Parallel()
	sp := PlanSpec(Info{SampleRate: 48000, Frames: 48000 * 125})
	if sp.WidthPx != SpecTileWidth || sp.HeightPx != SpecTileHeight {
		t.Fatalf("unexpected tile size %dx%d", sp.WidthPx, sp.HeightPx)
	}
	if sp.MaxHz != SpecMaxHz {
		t.Fatalf("MaxHz = %v, want %v", sp.MaxHz, SpecMaxHz)
	}
	z0, err := sp.ZoomInfo(0)
	if err != nil || z0.TileCount != 3 || z0.TileSeconds != 60 {
		t.Fatalf("z0 = %+v, err=%v", z0, err)
	}
	z1, err := sp.ZoomInfo(1)
	if err != nil || z1.TileCount != 9 || z1.TileSeconds != 15 {
		t.Fatalf("z1 = %+v, err=%v", z1, err)
	}
	if _, err := sp.ZoomInfo(2); err == nil {
		t.Fatal("expected error for zoom 2")
	}

	// Low sample rate clamps MaxHz to Nyquist.
	spLow := PlanSpec(Info{SampleRate: 16000, Frames: 16000 * 10})
	if spLow.MaxHz != 8000 {
		t.Fatalf("low sr MaxHz = %v, want 8000", spLow.MaxHz)
	}
}

func TestRenderSpecTileShows1880HzTone(t *testing.T) {
	t.Parallel()
	const sr = 48000
	const durS = 6
	const toneHz = 1880.0
	path := writeSyntheticAFormatWAV(t, sr, sr*durS, func(i int) (float64, float64, float64, float64) {
		tt := float64(i) / sr
		// Deterministic weak broadband floor + strong 1880 Hz tone from t=2..5 s.
		noise := 0.002 * math.Sin(float64(i)*1.37+math.Cos(float64(i)*0.73))
		sig := noise
		if tt >= 2.0 && tt <= 5.0 {
			sig += 0.25 * math.Sin(2*math.Pi*toneHz*tt)
		}
		return sig, sig, sig, sig
	})
	r := mustOpen(t, path)
	layout, err := r.Info().Layout()
	if err != nil {
		t.Fatal(err)
	}
	rng, err := EstimateSpecRange(t.Context(), r, layout)
	if err != nil {
		t.Fatal(err)
	}
	if rng.MaxDB <= rng.MinDB {
		t.Fatalf("invalid spec range %+v", rng)
	}
	pngBytes, err := RenderSpecTile(t.Context(), r, layout, 1, 0, rng)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatalf("decode png: %v", err)
	}
	palImg, ok := img.(*image.Paletted)
	if !ok {
		t.Fatalf("expected paletted PNG, got %T", img)
	}
	if palImg.Bounds().Dx() != SpecTileWidth || palImg.Bounds().Dy() != SpecTileHeight {
		t.Fatalf("unexpected PNG size %v", palImg.Bounds())
	}

	// Zoom 1 covers 15 s over 512 px. Check column at t=3.5 s (inside tone)
	// vs column at t=0.5 s (before tone), and compare 1880 Hz row to neighbour rows.
	colOn := int(math.Round(3.5 / SpecZoom1Seconds * float64(SpecTileWidth)))
	colOff := int(math.Round(0.5 / SpecZoom1Seconds * float64(SpecTileWidth)))
	sp := PlanSpec(r.Info())
	rowTone := int(math.Round((1.0 - toneHz/sp.MaxHz) * float64(sp.HeightPx-1)))
	rowAbove := max(0, rowTone-25)
	rowBelow := min(sp.HeightPx-1, rowTone+25)

	toneVal := palImg.ColorIndexAt(colOn, rowTone)
	offVal := palImg.ColorIndexAt(colOff, rowTone)
	bgAbove := palImg.ColorIndexAt(colOn, rowAbove)
	bgBelow := palImg.ColorIndexAt(colOn, rowBelow)
	if toneVal <= offVal+40 {
		t.Fatalf("1880 Hz tone not clearly brighter during tone: on=%d off=%d", toneVal, offVal)
	}
	if toneVal <= bgAbove+40 || toneVal <= bgBelow+40 {
		t.Fatalf("1880 Hz line not distinct from adjacent rows: tone=%d above=%d below=%d", toneVal, bgAbove, bgBelow)
	}

	// Columns past durS (e.g. t=10 s) should remain background index 0.
	colPast := int(math.Round(10.0 / SpecZoom1Seconds * float64(SpecTileWidth)))
	if got := palImg.ColorIndexAt(colPast, rowTone); got != 0 {
		t.Fatalf("past-EOF pixel = %d, want 0", got)
	}
}

func TestBuildSpecTilesCachesAndValidates(t *testing.T) {
	t.Parallel()
	r := mustOpen(t, fixtureWAV)
	layout, err := r.Info().Layout()
	if err != nil {
		t.Fatal(err)
	}
	rng, err := EstimateSpecRange(t.Context(), r, layout)
	if err != nil {
		t.Fatal(err)
	}
	outDir := filepath.Join(t.TempDir(), "spec")
	n, err := BuildSpecTiles(t.Context(), r, layout, 0, rng, 2, outDir)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("tile count = %d, want 1 for 25 s fixture at zoom 0", n)
	}
	tilePath := filepath.Join(outDir, SpecTileFilename(0, 0))
	st1, err := os.Stat(tilePath)
	if err != nil || st1.Size() == 0 {
		t.Fatalf("missing cached tile: %v", err)
	}
	// Second run skips existing file without error.
	n2, err := BuildSpecTiles(t.Context(), r, layout, 0, rng, 2, outDir)
	if err != nil || n2 != 1 {
		t.Fatalf("second BuildSpecTiles: n=%d err=%v", n2, err)
	}
	// Out of range index errors.
	if _, err := RenderSpecTile(t.Context(), r, layout, 0, 1, rng); err == nil {
		t.Fatal("expected error for out-of-range tile index")
	}
}
