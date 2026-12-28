package ambi

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
)

// points.bin (SPEC.md section 6): a 16-byte little-endian header, then
// 12-byte records in time order.
//
//	header  magic "AMBP", version u16, record size u16, count u64
//	record  t_ms u32, freq_hz u16, x y z i8 (unit vector x 127),
//	        level u8 (0.5 dB steps above level_min_db), snr u8 (0.25 dB
//	        steps), direct u8 (x 255)
//
// Confidence above SpatialAliasingHz (6 kHz, GOTCHAS.md 21) is derived from
// freq_hz via Point.LowConfidence rather than stored as a separate flag byte.
const (
	pointsMagic      = "AMBP"
	pointsVersion    = 1
	pointsHeaderSize = 16
	pointsRecordSize = 12

	levelStepDB = 0.5
	snrStepDB   = 0.25
)

// PointLevelMinDB is the level_min_db points.bin is written with: a level
// byte covers -40 to +87.5 dB. It is fixed, not the quietest point's level,
// because chunks are written before the quietest point is known
// (docs/decisions.md, "R2.3 · points.bin has a fixed level floor").
const PointLevelMinDB = -40.0

// PointsWriter writes a points.bin. The records go to a temporary file beside
// path, which takes path's name only when Close has written the count: a run
// that fails leaves whatever was at path untouched.
type PointsWriter struct {
	path    string
	f       *os.File
	w       *bufio.Writer
	n       uint64
	clipped int
	lastMs  uint32
}

// CreatePoints starts a points.bin at path. Call Close to keep it or Abort to
// drop it.
func CreatePoints(path string) (*PointsWriter, error) {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp*")
	if err != nil {
		return nil, fmt.Errorf("starting %s: %w", path, err)
	}
	w := &PointsWriter{path: path, f: f, w: bufio.NewWriter(f)}
	if _, err := w.w.Write(pointsHeader(0)); err != nil {
		w.Abort()
		return nil, fmt.Errorf("writing %s: %w", path, err)
	}
	return w, nil
}

func pointsHeader(count uint64) []byte {
	b := append(make([]byte, 0, pointsHeaderSize), pointsMagic...)
	b = binary.LittleEndian.AppendUint16(b, pointsVersion)
	b = binary.LittleEndian.AppendUint16(b, pointsRecordSize)
	return binary.LittleEndian.AppendUint64(b, count)
}

// Write appends points, which must follow the earlier ones in time. It suits
// Stream's emit.
func (w *PointsWriter) Write(pts []Point) error {
	var rec [pointsRecordSize]byte
	for _, p := range pts {
		clipped, err := encodePoint(&rec, p)
		if err != nil {
			return err
		}
		ms := binary.LittleEndian.Uint32(rec[:])
		if ms < w.lastMs {
			return fmt.Errorf("point at %.3f s comes after one at %d ms: points.bin is in time order", p.T, w.lastMs)
		}
		w.lastMs = ms
		if clipped {
			w.clipped++
		}
		if _, err := w.w.Write(rec[:]); err != nil {
			return fmt.Errorf("writing %s: %w", w.path, err)
		}
		w.n++
	}
	return nil
}

// Count is how many points have been written.
func (w *PointsWriter) Count() uint64 { return w.n }

// Clipped is how many points had a level or SNR outside what a byte holds
// and were written at the nearest end.
func (w *PointsWriter) Clipped() int { return w.clipped }

// Close writes the count and gives the file its name. On an error the
// temporary file is removed and path is as it was.
func (w *PointsWriter) Close() error {
	err := w.w.Flush()
	if err == nil {
		_, err = w.f.WriteAt(pointsHeader(w.n), 0)
	}
	if err == nil {
		err = os.Chmod(w.f.Name(), 0o644) //nolint:gosec // G302: cached points.bin files are meant to be readable by normal tools
	}
	if cerr := w.f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(w.f.Name(), w.path)
	}
	if err != nil {
		_ = os.Remove(w.f.Name())
		return fmt.Errorf("finishing %s: %w", w.path, err)
	}
	return nil
}

// Abort drops the unfinished file.
func (w *PointsWriter) Abort() {
	_ = w.f.Close()
	_ = os.Remove(w.f.Name())
}

// EncodePointsRecords encodes pts into raw 12-byte points.bin records (without
// the 16-byte file header). Points must be in non-decreasing time order.
func EncodePointsRecords(pts []Point) (records []byte, clipped int, err error) {
	out := make([]byte, len(pts)*pointsRecordSize)
	var rec [pointsRecordSize]byte
	var lastMs uint32
	for i, p := range pts {
		c, encErr := encodePoint(&rec, p)
		if encErr != nil {
			return nil, 0, encErr
		}
		ms := binary.LittleEndian.Uint32(rec[:])
		if i > 0 && ms < lastMs {
			return nil, 0, fmt.Errorf("point at %.3f s comes after one at %d ms: points.bin is in time order", p.T, lastMs)
		}
		lastMs = ms
		if c {
			clipped++
		}
		copy(out[i*pointsRecordSize:], rec[:])
	}
	return out, clipped, nil
}

// WrapPointsRecords prepends the 16-byte AMBP header to raw 12-byte records.
func WrapPointsRecords(records []byte) ([]byte, error) {
	if len(records)%pointsRecordSize != 0 {
		return nil, fmt.Errorf("points buffer length %d is not a multiple of %d", len(records), pointsRecordSize)
	}
	count := uint64(len(records) / pointsRecordSize)
	out := make([]byte, pointsHeaderSize+len(records))
	copy(out, pointsHeader(count))
	copy(out[pointsHeaderSize:], records)
	return out, nil
}

// ValidatePointsFile checks that path is a structurally valid points.bin
// (header magic, version, record size, and exact byte length) without loading
// its records into memory.
func ValidatePointsFile(path string) (count uint64, size int64, err error) {
	f, err := os.Open(path) //nolint:gosec // G304: caller chooses the points.bin path
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return 0, 0, err
	}
	n, err := readPointsHeader(f, st.Size())
	if err != nil {
		return 0, 0, err
	}
	return uint64(n), st.Size(), nil //nolint:gosec // G115: readPointsHeader guarantees n >= 0
}

// DecodePointsBin decodes a complete AMBP points.bin byte slice.
func DecodePointsBin(data []byte, levelMinDB float64) ([]Point, error) {
	if len(data) < pointsHeaderSize {
		return nil, errors.New("too short to be a points.bin")
	}
	n, err := parsePointsHeader(data[:pointsHeaderSize], int64(len(data)))
	if err != nil {
		return nil, err
	}
	pts := make([]Point, n)
	var rec [pointsRecordSize]byte
	for i := range pts {
		off := pointsHeaderSize + i*pointsRecordSize
		copy(rec[:], data[off:off+pointsRecordSize])
		pts[i] = decodePoint(&rec, levelMinDB)
	}
	return pts, nil
}

// timeRangeMs converts [fromS, toS] seconds into inclusive [fromMs, toMs]
// millisecond bounds without overflowing uint32. hasRange is false when the
// requested range cannot contain any valid uint32 timestamp.
func timeRangeMs(fromS, toS float64) (fromMs, toMs uint32, hasRange bool, err error) {
	if math.IsNaN(fromS) || math.IsNaN(toS) {
		return 0, 0, false, errors.New("time range must be a number of seconds")
	}
	if toS < fromS {
		return 0, 0, false, fmt.Errorf("time range %.3f to %.3f s is backwards: set to >= from", fromS, toS)
	}
	if toS < 0 {
		return 0, 0, false, nil
	}
	const maxSec = float64(math.MaxUint32) / 1000.0
	if fromS > maxSec {
		return 0, 0, false, nil
	}
	if fromS <= 0 {
		fromMs = 0
	} else {
		fromMs = uint32(math.Round(fromS * 1000))
	}
	if math.IsInf(toS, 1) || toS >= maxSec {
		toMs = math.MaxUint32
	} else {
		toMs = uint32(math.Round(toS * 1000))
	}
	if fromMs > toMs {
		return 0, 0, false, nil
	}
	return fromMs, toMs, true, nil
}

// SlicePointsRecords returns a complete AMBP points.bin byte slice containing
// exactly the records from raw (12 bytes per record, sorted by t_ms) whose
// timestamp falls in [fromS, toS] inclusive.
func SlicePointsRecords(raw []byte, fromS, toS float64) ([]byte, uint64, error) {
	if len(raw)%pointsRecordSize != 0 {
		return nil, 0, fmt.Errorf("points buffer length %d is not a multiple of %d", len(raw), pointsRecordSize)
	}
	fromMs, toMs, ok, err := timeRangeMs(fromS, toS)
	if err != nil {
		return nil, 0, err
	}
	n := len(raw) / pointsRecordSize
	if !ok || n == 0 {
		return pointsHeader(0), 0, nil
	}
	tsAt := func(i int) uint32 {
		return binary.LittleEndian.Uint32(raw[i*pointsRecordSize:])
	}
	lo := binarySearchRecords(n, func(i int) bool { return tsAt(i) >= fromMs })
	hi := binarySearchRecords(n, func(i int) bool { return tsAt(i) > toMs })
	if hi < lo {
		hi = lo
	}
	slice := raw[lo*pointsRecordSize : hi*pointsRecordSize]
	out, err := WrapPointsRecords(slice)
	if err != nil {
		return nil, 0, err
	}
	return out, uint64(hi - lo), nil //nolint:gosec // G115: hi >= lo is enforced immediately above
}

// ReadPointsRangeBin reads the records in path whose timestamp falls in
// [fromS, toS] inclusive using O(log N) binary search over ReadAt, returning a
// complete AMBP points.bin byte slice.
func ReadPointsRangeBin(path string, fromS, toS float64) ([]byte, uint64, error) {
	fromMs, toMs, ok, err := timeRangeMs(fromS, toS)
	if err != nil {
		return nil, 0, err
	}
	f, err := os.Open(path) //nolint:gosec // G304: caller chooses the points.bin path
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	n64, err := readPointsHeader(f, st.Size())
	if err != nil {
		return nil, 0, fmt.Errorf("%s: %w", path, err)
	}
	if !ok || n64 == 0 {
		return pointsHeader(0), 0, nil
	}
	n := int(n64)
	var readErr error
	tsAt := func(i int) uint32 {
		var buf [4]byte
		off := int64(pointsHeaderSize) + int64(i)*pointsRecordSize
		if _, rerr := f.ReadAt(buf[:], off); rerr != nil {
			readErr = rerr
			return 0
		}
		return binary.LittleEndian.Uint32(buf[:])
	}
	lo := binarySearchRecords(n, func(i int) bool { return tsAt(i) >= fromMs })
	if readErr != nil {
		return nil, 0, fmt.Errorf("%s: %w", path, readErr)
	}
	hi := binarySearchRecords(n, func(i int) bool { return tsAt(i) > toMs })
	if readErr != nil {
		return nil, 0, fmt.Errorf("%s: %w", path, readErr)
	}
	if hi <= lo {
		return pointsHeader(0), 0, nil
	}
	count := uint64(hi - lo) //nolint:gosec // G115: hi > lo is checked immediately above
	out := make([]byte, pointsHeaderSize+(hi-lo)*pointsRecordSize)
	copy(out, pointsHeader(count))
	startOff := int64(pointsHeaderSize) + int64(lo)*pointsRecordSize
	if _, err := f.ReadAt(out[pointsHeaderSize:], startOff); err != nil {
		return nil, 0, fmt.Errorf("%s: reading range: %w", path, err)
	}
	return out, count, nil
}

func binarySearchRecords(n int, pred func(int) bool) int {
	lo, hi := 0, n
	for lo < hi {
		mid := lo + (hi-lo)/2
		if pred(mid) {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	return lo
}

// encodePoint fills rec with p, rounded to the nearest step. It reports
// whether the level or SNR was clipped, and refuses values that are not
// numbers or a time or frequency the fields cannot hold.
func encodePoint(rec *[pointsRecordSize]byte, p Point) (clipped bool, err error) {
	for _, v := range [...]float64{p.T, float64(p.Freq), float64(p.X), float64(p.Y), float64(p.Z),
		float64(p.LevelDB), float64(p.SNRdB), float64(p.Direct)} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return false, fmt.Errorf("point %+v has a value that is not a number: the analysis made it, this is a bug in ambix", p)
		}
	}
	ms, hz := math.Round(p.T*1000), math.Round(float64(p.Freq))
	if ms < 0 || ms > math.MaxUint32 || hz < 0 || hz > math.MaxUint16 {
		return false, fmt.Errorf("point at %.3f s, %.1f Hz does not fit points.bin (up to 49 days and 65535 Hz)", p.T, p.Freq)
	}
	binary.LittleEndian.PutUint32(rec[0:], uint32(ms))
	binary.LittleEndian.PutUint16(rec[4:], uint16(hz))
	for i, v := range [...]float32{p.X, p.Y, p.Z} {
		rec[6+i] = byte(int8(math.Round(min(max(float64(v), -1), 1) * 127))) //nolint:gosec // G115: storing the signed value's 8 bits is the point
	}
	level, c1 := toByte((float64(p.LevelDB) - PointLevelMinDB) / levelStepDB)
	snr, c2 := toByte(float64(p.SNRdB) / snrStepDB)
	direct, _ := toByte(float64(p.Direct) * 255) // float rounding can take directness just past 1
	rec[9], rec[10], rec[11] = level, snr, direct
	return c1 || c2, nil
}

// toByte rounds v to the nearest whole number a byte holds.
func toByte(v float64) (b uint8, clipped bool) {
	r := math.Round(v)
	return uint8(min(max(r, 0), 255)), r < 0 || r > 255
}

// ReadPoints reads a points.bin whose level_min_db is levelMinDB. The
// direction is scaled back to a unit vector. A file whose size disagrees with
// its count is refused.
func ReadPoints(path string, levelMinDB float64) ([]Point, error) {
	f, err := os.Open(path) //nolint:gosec // G304: the caller chooses the file
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	n, err := readPointsHeader(f, st.Size())
	if err != nil {
		return nil, fmt.Errorf("%s: %w: analyse the recording again", path, err)
	}
	pts := make([]Point, n)
	br := bufio.NewReader(f)
	var rec [pointsRecordSize]byte
	for i := range pts {
		if _, err := io.ReadFull(br, rec[:]); err != nil {
			return nil, fmt.Errorf("%s: reading point %d of %d: %w", path, i, n, err)
		}
		pts[i] = decodePoint(&rec, levelMinDB)
	}
	return pts, nil
}

// readPointsHeader checks the header against the file's size and returns the
// count, which is then safe to allocate for.
func readPointsHeader(r io.Reader, size int64) (int64, error) {
	var h [pointsHeaderSize]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return 0, errors.New("too short to be a points.bin")
		}
		return 0, err
	}
	return parsePointsHeader(h[:], size)
}

func parsePointsHeader(h []byte, size int64) (int64, error) {
	version, recSize := binary.LittleEndian.Uint16(h[4:]), binary.LittleEndian.Uint16(h[6:])
	count := binary.LittleEndian.Uint64(h[8:])
	body := size - pointsHeaderSize
	switch {
	case string(h[:4]) != pointsMagic:
		return 0, fmt.Errorf("not a points.bin (it starts %q, not %q)", h[:4], pointsMagic)
	case version != pointsVersion || recSize != pointsRecordSize:
		return 0, fmt.Errorf("points.bin version %d with %d-byte records, this ambix reads version %d with %d",
			version, recSize, pointsVersion, pointsRecordSize)
	case body%pointsRecordSize != 0 || count != uint64(body/pointsRecordSize): //nolint:gosec // G115: the header was read, so body >= 0
		return 0, fmt.Errorf("the header counts %d points but %d bytes of them are there", count, body)
	}
	return body / pointsRecordSize, nil
}

func decodePoint(rec *[pointsRecordSize]byte, levelMinDB float64) Point {
	var v [3]float64
	for i := range v {
		v[i] = float64(int8(rec[6+i])) //nolint:gosec // G115: reinterpreting the byte as signed is the point
	}
	if l := math.Sqrt(v[0]*v[0] + v[1]*v[1] + v[2]*v[2]); l > 0 {
		v[0], v[1], v[2] = v[0]/l, v[1]/l, v[2]/l
	}
	return Point{
		T:    float64(binary.LittleEndian.Uint32(rec[0:])) / 1000,
		Freq: float32(binary.LittleEndian.Uint16(rec[4:])),
		X:    float32(v[0]), Y: float32(v[1]), Z: float32(v[2]),
		LevelDB: float32(levelMinDB + float64(rec[9])*levelStepDB),
		SNRdB:   float32(float64(rec[10]) * snrStepDB),
		Direct:  float32(float64(rec[11]) / 255),
	}
}
