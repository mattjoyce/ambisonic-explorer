package ambi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
)

const (
	// SpecTileWidth is the pixel width of every spectrogram PNG tile.
	SpecTileWidth = 512
	// SpecTileHeight is the pixel height of every spectrogram PNG tile (0..MaxHz).
	SpecTileHeight = 256
	// SpecMaxHz is the upper frequency edge of spectrogram tiles (clamped to Nyquist).
	SpecMaxHz = 12000.0
	// SpecZoom0Seconds is the time span of one overview tile (R7.1: ~60 s x 512 px).
	SpecZoom0Seconds = 60.0
	// SpecZoom1Seconds is the time span of one zoomed detail tile (4x horizontal zoom).
	SpecZoom1Seconds = 15.0

	specBlockSeconds = 5.0
	specCalibSlices  = 24
	specMinSpanDB    = 35.0
	specMaxSpanDB    = 75.0
	specFloorEps     = 1e-20
)

// SpecZoomInfo describes one spectrogram zoom level for a recording.
type SpecZoomInfo struct {
	Zoom        int     `json:"zoom"`
	TileSeconds float64 `json:"tile_seconds"`
	TileCount   int     `json:"tile_count"`
}

// SpecLayout describes the spectrogram tile geometry for a recording.
type SpecLayout struct {
	WidthPx  int            `json:"tile_width_px"`
	HeightPx int            `json:"height_px"`
	MaxHz    float64        `json:"max_hz"`
	FFTSize  int            `json:"fft_size"`
	Zooms    []SpecZoomInfo `json:"zooms"`
}

// SpecRange holds the per-recording log-magnitude dB range used to colour every
// spectrogram tile consistently without brightness seams across tile edges.
type SpecRange struct {
	MinDB float64 `json:"min_db"`
	MaxDB float64 `json:"max_db"`
}

// PlanSpec computes the deterministic tile geometry for a recording.
func PlanSpec(info Info) SpecLayout {
	sr := info.SampleRate
	if sr <= 0 {
		sr = 48000
	}
	durS := 0.0
	if info.Frames > 0 {
		durS = float64(info.Frames) / float64(sr)
	}
	maxHz := min(SpecMaxHz, float64(sr)/2)
	fftN := clampInt(NearestPow2(int(math.Round(2048.0*float64(sr)/48000.0))), 512, 8192)
	z0Count := max(1, int(math.Ceil(durS/SpecZoom0Seconds)))
	z1Count := max(1, int(math.Ceil(durS/SpecZoom1Seconds)))
	return SpecLayout{
		WidthPx:  SpecTileWidth,
		HeightPx: SpecTileHeight,
		MaxHz:    maxHz,
		FFTSize:  fftN,
		Zooms: []SpecZoomInfo{
			{Zoom: 0, TileSeconds: SpecZoom0Seconds, TileCount: z0Count},
			{Zoom: 1, TileSeconds: SpecZoom1Seconds, TileCount: z1Count},
		},
	}
}

// ZoomInfo returns the duration in seconds and tile count for zoom (0 or 1).
func (l SpecLayout) ZoomInfo(zoom int) (SpecZoomInfo, error) {
	for _, z := range l.Zooms {
		if z.Zoom == zoom {
			return z, nil
		}
	}
	return SpecZoomInfo{}, fmt.Errorf("unknown spectrogram zoom %d: use 0 or 1", zoom)
}

// EstimateSpecRange samples up to 24 evenly spaced windows across the recording
// and returns a per-file dB display range calibrated over [150 Hz, MaxHz] so
// low-frequency wind/handling noise does not flatten higher-frequency contrast.
func EstimateSpecRange(ctx context.Context, r *Reader, layout Layout) (SpecRange, error) {
	if r == nil {
		return SpecRange{}, errors.New("spectrogram reader is nil")
	}
	caps, err := layout.capsuleChannels()
	if err != nil {
		return SpecRange{}, err
	}
	info := r.Info()
	if info.Frames <= 0 || info.SampleRate <= 0 {
		return SpecRange{MinDB: -95, MaxDB: -35}, nil
	}
	sp := PlanSpec(info)
	n := sp.FFTSize
	hann := Hann(n)
	norm := float64(n) * float64(n)

	loBin, hiBin := specCalibBins(info.SampleRate, n, sp.MaxHz)
	slicesCount := specCalibSlices
	if info.Frames < int64(n*slicesCount) {
		slicesCount = max(1, int(info.Frames/int64(n)))
	}

	buf := make([]float32, n*info.Channels)
	fftBuf := make([]complex128, n)
	vals := make([]float64, 0, slicesCount*(hiBin-loBin+1))

	for i := range slicesCount {
		if err := ctx.Err(); err != nil {
			return SpecRange{}, err
		}
		start := specSampleStart(info.Frames, n, i, slicesCount)
		got := min(n, int(info.Frames-start))
		if got <= 0 {
			continue
		}
		if err := r.ReadFrames(start, buf[:got*info.Channels]); err != nil {
			return SpecRange{}, err
		}
		fillSpecWindow(fftBuf, buf[:got*info.Channels], info.Channels, caps, got, hann)
		if err := FFT(fftBuf); err != nil {
			return SpecRange{}, err
		}
		for k := loBin; k <= hiBin; k++ {
			re, im := real(fftBuf[k]), imag(fftBuf[k])
			vals = append(vals, 10.0*math.Log10((re*re+im*im)/norm+specFloorEps))
		}
	}
	return specRangeFromPercentiles(vals), nil
}

func specCalibBins(sr, n int, maxHz float64) (int, int) {
	loBin := max(1, int(math.Floor(150.0*float64(n)/float64(sr))))
	hiBin := min(n/2, int(math.Ceil(maxHz*float64(n)/float64(sr))))
	if loBin >= hiBin {
		return 1, max(2, n/2)
	}
	return loBin, hiBin
}

func specSampleStart(totalFrames int64, n, idx, count int) int64 {
	if count <= 1 {
		return max(0, (totalFrames-int64(n))/2)
	}
	span := max(int64(0), totalFrames-int64(n))
	return (span * int64(idx)) / int64(count-1)
}

func specRangeFromPercentiles(vals []float64) SpecRange {
	if len(vals) == 0 {
		return SpecRange{MinDB: -95, MaxDB: -35}
	}
	slices.Sort(vals)
	p10 := vals[int(float64(len(vals)-1)*0.10)]
	p995 := vals[int(float64(len(vals)-1)*0.995)]
	minDB := p10 - 2.0
	maxDB := p995 + 4.0
	if maxDB-minDB < specMinSpanDB {
		maxDB = minDB + specMinSpanDB
	}
	if maxDB-minDB > specMaxSpanDB {
		minDB = maxDB - specMaxSpanDB
	}
	return SpecRange{MinDB: minDB, MaxDB: maxDB}
}

// RenderSpecTile renders one spectrogram tile as a 512x256 paletted PNG
// covering [index*tileSec, (index+1)*tileSec) over [0, MaxHz] on the W channel.
func RenderSpecTile(ctx context.Context, r *Reader, layout Layout, zoom, index int, dbRange SpecRange) ([]byte, error) {
	if r == nil {
		return nil, errors.New("spectrogram reader is nil")
	}
	caps, err := layout.capsuleChannels()
	if err != nil {
		return nil, err
	}
	info := r.Info()
	sp := PlanSpec(info)
	zi, err := sp.ZoomInfo(zoom)
	if err != nil {
		return nil, err
	}
	if index < 0 || index >= zi.TileCount {
		return nil, fmt.Errorf("spectrogram tile index %d out of range [0, %d)", index, zi.TileCount)
	}
	if dbRange.MaxDB <= dbRange.MinDB {
		dbRange = SpecRange{MinDB: -95, MaxDB: -35}
	}

	img := image.NewPaletted(image.Rect(0, 0, sp.WidthPx, sp.HeightPx), specPalette)
	if err := fillSpecTileImage(ctx, r, info, caps, sp, zi, index, dbRange, img); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&out, img); err != nil {
		return nil, fmt.Errorf("encode spectrogram PNG: %w", err)
	}
	return out.Bytes(), nil
}

// BuildSpecTiles renders and caches all spectrogram tiles for one zoom level
// into outDir (as z{zoom}_{index}.png), skipping tiles already present on disk.
func BuildSpecTiles(ctx context.Context, r *Reader, layout Layout, zoom int, dbRange SpecRange, workers int, outDir string) (int, error) {
	if r == nil {
		return 0, errors.New("spectrogram reader is nil")
	}
	info := r.Info()
	sp := PlanSpec(info)
	zi, err := sp.ZoomInfo(zoom)
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(outDir, 0o750); err != nil {
		return 0, fmt.Errorf("create spectrogram cache dir: %w", err)
	}
	if workers <= 0 {
		workers = runtime.NumCPU()
	}
	err = fanOut(ctx, workers, zi.TileCount, func(ctx context.Context, _ int, idx int) error {
		dst := filepath.Join(outDir, SpecTileFilename(zoom, idx))
		if fi, statErr := os.Stat(dst); statErr == nil && fi.Size() > 0 {
			return nil
		}
		pngBytes, rerr := RenderSpecTile(ctx, r, layout, zoom, idx, dbRange)
		if rerr != nil {
			return rerr
		}
		return writeSpecTileAtomic(dst, pngBytes)
	})
	if err != nil {
		return 0, err
	}
	return zi.TileCount, nil
}

// SpecTileFilename returns the canonical cache filename for a tile.
func SpecTileFilename(zoom, index int) string {
	return "z" + strconv.Itoa(zoom) + "_" + strconv.Itoa(index) + ".png"
}

func fillSpecTileImage(ctx context.Context, r *Reader, info Info, caps [4]int, sp SpecLayout, zi SpecZoomInfo, index int, dbRange SpecRange, img *image.Paletted) error {
	sr := float64(info.SampleRate)
	n := sp.FFTSize
	halfN := n / 2
	hann := Hann(n)
	norm := float64(n) * float64(n)
	invSpan := 1.0 / (dbRange.MaxDB - dbRange.MinDB)

	rowBins := specRowBinMap(sp.HeightPx, n, sr, sp.MaxHz)
	t0 := float64(index) * zi.TileSeconds
	colS := zi.TileSeconds / float64(sp.WidthPx)

	// Read in ~5 s contiguous blocks so SMB round-trips stay minimal while
	// memory per worker stays under ~5 MB.
	blockFrames := max(n*4, int(math.Round(specBlockSeconds*sr)))
	raw := make([]float32, blockFrames*info.Channels)
	fftBuf := make([]complex128, n)

	var bufStart int64 = -1
	var bufCount int

	for x := range sp.WidthPx {
		if x&31 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		center := int64(math.Round((t0 + (float64(x)+0.5)*colS) * sr))
		if center < 0 || center >= info.Frames {
			continue
		}
		winStart := center - int64(halfN)
		readLo := max(int64(0), winStart)
		readHi := min(info.Frames, winStart+int64(n))
		if readLo >= readHi {
			continue
		}
		if bufStart < 0 || readLo < bufStart || readHi > bufStart+int64(bufCount) {
			bufStart = readLo
			bufCount = int(min(int64(blockFrames), info.Frames-bufStart))
			if err := r.ReadFrames(bufStart, raw[:bufCount*info.Channels]); err != nil {
				return err
			}
		}
		fillSpecWindowOffset(fftBuf, raw, info.Channels, caps, bufStart, bufCount, winStart, hann)
		if err := FFT(fftBuf); err != nil {
			return err
		}
		writeSpecColumn(img, x, fftBuf, rowBins, norm, dbRange.MinDB, invSpan)
	}
	return nil
}

type binRange struct {
	lo int
	hi int
}

func specRowBinMap(height, fftN int, sr, maxHz float64) []binRange {
	out := make([]binRange, height)
	maxBin := fftN / 2
	hzPerBin := sr / float64(fftN)
	for y := range height {
		// y=0 is top (maxHz), y=height-1 is bottom (0 Hz).
		fLo := maxHz * float64(height-1-y) / float64(height)
		fHi := maxHz * float64(height-y) / float64(height)
		b0 := clampInt(int(math.Floor(fLo/hzPerBin)), 0, maxBin)
		b1 := clampInt(int(math.Ceil(fHi/hzPerBin)), b0, maxBin)
		out[y] = binRange{lo: b0, hi: b1}
	}
	return out
}

func writeSpecColumn(img *image.Paletted, x int, fftBuf []complex128, rowBins []binRange, norm, minDB, invSpan float64) {
	stride := img.Stride
	pix := img.Pix
	for y, br := range rowBins {
		maxP := 0.0
		for k := br.lo; k <= br.hi; k++ {
			re, im := real(fftBuf[k]), imag(fftBuf[k])
			p := re*re + im*im
			if p > maxP {
				maxP = p
			}
		}
		db := 10.0 * math.Log10(maxP/norm+specFloorEps)
		u := (db - minDB) * invSpan
		pix[y*stride+x] = specPaletteIndex(u)
	}
}

func specPaletteIndex(u float64) uint8 {
	if math.IsNaN(u) || u <= 0 {
		return 1
	}
	if u >= 1 {
		return 255
	}
	v := 1 + int(math.Round(u*254.0))
	if v < 1 {
		return 1
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}

// fillSpecWindow fills fftBuf from a contiguous block starting at sample 0 of raw.
// W = 0.5 * (FLU + FRD + BLD + BRU) is invariant to capsule permutation.
func fillSpecWindow(fftBuf []complex128, raw []float32, ch int, caps [4]int, got int, hann []float64) {
	n := len(fftBuf)
	for i := range n {
		if i >= got {
			fftBuf[i] = 0
			continue
		}
		base := i * ch
		w := 0.5 * (cleanSample32(raw[base+caps[0]]) + cleanSample32(raw[base+caps[1]]) +
			cleanSample32(raw[base+caps[2]]) + cleanSample32(raw[base+caps[3]]))
		fftBuf[i] = complex(w*hann[i], 0)
	}
}

func fillSpecWindowOffset(fftBuf []complex128, raw []float32, ch int, caps [4]int, bufStart int64, bufCount int, winStart int64, hann []float64) {
	n := len(fftBuf)
	for i := range n {
		sIdx := winStart + int64(i) - bufStart
		if sIdx < 0 || sIdx >= int64(bufCount) {
			fftBuf[i] = 0
			continue
		}
		base := int(sIdx) * ch
		w := 0.5 * (cleanSample32(raw[base+caps[0]]) + cleanSample32(raw[base+caps[1]]) +
			cleanSample32(raw[base+caps[2]]) + cleanSample32(raw[base+caps[3]]))
		fftBuf[i] = complex(w*hann[i], 0)
	}
}

func cleanSample32(v float32) float64 {
	f := float64(v)
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	return f
}

func writeSpecTileAtomic(dst string, data []byte) error {
	dir := filepath.Dir(dst)
	tmp, err := os.CreateTemp(dir, ".spec-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp spectrogram tile: %w", err)
	}
	tmpPath := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return err
	}
	ok = true
	return nil
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// specPalette is a 256-entry perceptual dark-navy -> indigo -> magenta -> amber
// -> pale-yellow palette matching the ambix viewer theme. Index 0 is reserved
// for out-of-recording pixels (#0b1016).
var specPalette = buildSpecPalette()

func buildSpecPalette() color.Palette {
	stops := []struct {
		t       float64
		r, g, b float64
	}{
		{0.00, 11, 16, 22},
		{0.20, 24, 34, 68},
		{0.45, 92, 36, 120},
		{0.68, 200, 62, 118},
		{0.86, 255, 168, 24},
		{1.00, 255, 246, 186},
	}
	pal := make(color.Palette, 256)
	pal[0] = color.RGBA{R: 11, G: 16, B: 22, A: 255}
	for i := 1; i < 256; i++ {
		u := float64(i-1) / 254.0
		var s0, s1 = stops[0], stops[len(stops)-1]
		for j := 0; j < len(stops)-1; j++ {
			if u >= stops[j].t && u <= stops[j+1].t {
				s0, s1 = stops[j], stops[j+1]
				break
			}
		}
		f := 0.0
		if s1.t > s0.t {
			f = (u - s0.t) / (s1.t - s0.t)
		}
		pal[i] = color.RGBA{
			R: uint8(math.Round(s0.r + f*(s1.r-s0.r))),
			G: uint8(math.Round(s0.g + f*(s1.g-s0.g))),
			B: uint8(math.Round(s0.b + f*(s1.b-s0.b))),
			A: 255,
		}
	}
	return pal
}
