package live

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"
)

// WAVRecorder writes a live 4-channel 24-bit signed PCM RIFF/WAVE file. About
// once a second of audio it flushes and rewrites the header sizes, so a file
// left behind by a crash or a closed terminal is a valid WAV missing at most
// its last second. Close writes the final sizes.
type WAVRecorder struct {
	mu         sync.Mutex
	file       *os.File
	bw         *bufio.Writer
	path       string
	sampleRate int
	frames     int64
	bytes      int64
	closed     bool
	scratch    []byte
	sinceSync  int64 // frames written since the header was last brought up to date
}

const maxWAVDataBytes = math.MaxUint32 - 36

// NewWAVRecorder creates path for 4-channel 24-bit PCM WAV recording. It never
// overwrites: an existing file, which could be a source recording, is an error.
func NewWAVRecorder(path string, sampleRate int) (*WAVRecorder, error) {
	if path == "" {
		return nil, errors.New("recording output path is required")
	}
	if sampleRate <= 0 {
		return nil, fmt.Errorf("invalid sample rate %d", sampleRate)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolving recording path: %w", err)
	}
	f, err := os.OpenFile(abs, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // G304: user-specified export path
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil, fmt.Errorf("file %s already exists and a live recording never overwrites: choose a new filename", abs)
		}
		return nil, fmt.Errorf("creating %s: %w", abs, err)
	}
	var hdr [44]byte
	writeWAV4Ch24Header(hdr[:], sampleRate, 0)
	if _, err := f.Write(hdr[:]); err != nil {
		_ = f.Close()
		_ = os.Remove(abs)
		return nil, fmt.Errorf("writing WAV header: %w", err)
	}
	return &WAVRecorder{
		file:       f,
		bw:         bufio.NewWriterSize(f, 64*1024),
		path:       abs,
		sampleRate: sampleRate,
	}, nil
}

func writeWAV4Ch24Header(dst []byte, sampleRate int, dataBytes uint32) {
	const channels = 4
	const bps = 3 // 24-bit signed PCM
	copy(dst[0:4], "RIFF")
	binary.LittleEndian.PutUint32(dst[4:8], 36+dataBytes)
	copy(dst[8:12], "WAVE")
	copy(dst[12:16], "fmt ")
	binary.LittleEndian.PutUint32(dst[16:20], 16)
	binary.LittleEndian.PutUint16(dst[20:22], 1) // PCM
	binary.LittleEndian.PutUint16(dst[22:24], channels)
	binary.LittleEndian.PutUint32(dst[24:28], uint32(sampleRate))              //nolint:gosec // G115: sampleRate validated > 0
	binary.LittleEndian.PutUint32(dst[28:32], uint32(sampleRate*channels*bps)) //nolint:gosec // G115: fits uint32
	binary.LittleEndian.PutUint16(dst[32:34], channels*bps)
	binary.LittleEndian.PutUint16(dst[34:36], 24)
	copy(dst[36:40], "data")
	binary.LittleEndian.PutUint32(dst[40:44], dataBytes)
}

// WriteFrames appends interleaved 4-channel float32 frames as 24-bit PCM.
func (w *WAVRecorder) WriteFrames(interleaved []float32) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return errors.New("recorder is closed")
	}
	if len(interleaved)%4 != 0 {
		return fmt.Errorf("PCM slice length %d is not a multiple of 4", len(interleaved))
	}
	frames := len(interleaved) / 4
	if frames == 0 {
		return nil
	}
	need := frames * 4 * 3
	if w.bytes+int64(need) > maxWAVDataBytes {
		return errors.New("recording stopped at the 4 GB limit of a WAV file: start a new recording to continue")
	}
	if cap(w.scratch) < need {
		w.scratch = make([]byte, need)
	}
	buf := w.scratch[:need]
	for i, v := range interleaved {
		f := float64(v)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			f = 0
		}
		if f > 1.0 {
			f = 1.0
		} else if f < -1.0 {
			f = -1.0
		}
		q := int32(math.Round(f * 8388607.0))
		if q > 8388607 {
			q = 8388607
		} else if q < -8388608 {
			q = -8388608
		}
		u := uint32(q) //nolint:gosec // G115: lossless two's-complement bit pattern for 24-bit PCM
		off := i * 3
		buf[off] = byte(u & 0xff)
		buf[off+1] = byte((u >> 8) & 0xff)
		buf[off+2] = byte((u >> 16) & 0xff)
	}
	if _, err := w.bw.Write(buf); err != nil {
		return fmt.Errorf("writing %s (is the disk full?): %w", w.path, err)
	}
	w.frames += int64(frames)
	w.bytes += int64(need)
	w.sinceSync += int64(frames)
	if w.sinceSync >= int64(w.sampleRate) {
		w.sinceSync = 0
		return w.syncHeader()
	}
	return nil
}

// syncHeader flushes buffered audio and rewrites the header with the sizes so
// far. The caller holds w.mu.
func (w *WAVRecorder) syncHeader() error {
	if err := w.bw.Flush(); err != nil {
		return fmt.Errorf("writing %s: %w", w.path, err)
	}
	var hdr [44]byte
	writeWAV4Ch24Header(hdr[:], w.sampleRate, uint32(w.bytes)) //nolint:gosec // G115: bounded by maxWAVDataBytes
	if _, err := w.file.WriteAt(hdr[:], 0); err != nil {
		return fmt.Errorf("updating the header of %s: %w", w.path, err)
	}
	return nil
}

// Discard closes the recorder and removes its file. It is for a recorder that
// was created but never used.
func (w *WAVRecorder) Discard() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	w.closed = true
	_ = w.file.Close()
	_ = os.Remove(w.path)
}

// Stats returns the current output path, frame count, and elapsed seconds.
func (w *WAVRecorder) Stats() (path string, frames int64, seconds float64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.path, w.frames, float64(w.frames) / float64(w.sampleRate)
}

// Close flushes pending audio, updates the RIFF/data sizes, syncs, and closes.
func (w *WAVRecorder) Close() (string, int64, int64, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return w.path, w.frames, w.bytes + 44, nil
	}
	w.closed = true
	flushErr := w.bw.Flush()
	var hdr [44]byte
	writeWAV4Ch24Header(hdr[:], w.sampleRate, uint32(w.bytes)) //nolint:gosec // G115: bounded by maxWAVDataBytes
	_, hdrErr := w.file.WriteAt(hdr[:], 0)
	syncErr := w.file.Sync()
	closeErr := w.file.Close()
	err := errors.Join(flushErr, hdrErr, syncErr, closeErr)
	return w.path, w.frames, w.bytes + 44, err
}
