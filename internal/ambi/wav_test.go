package ambi

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// wavFile builds small WAV files for reader tests, chunk by chunk.
type wavFile struct{ b []byte }

func newWAV(riff string) *wavFile { return &wavFile{b: []byte(riff + "\x00\x00\x00\x00WAVE")} }

// chunk appends a chunk that declares size bytes and carries payload.
func (w *wavFile) chunk(id string, size uint32, payload []byte) *wavFile {
	w.b = append(w.b, id...)
	w.b = binary.LittleEndian.AppendUint32(w.b, size)
	w.b = append(w.b, payload...)
	if len(payload)%2 == 1 && int(size) == len(payload) {
		w.b = append(w.b, 0)
	}
	return w
}

// fmtChunk appends a PCM fmt chunk for 16-bit samples.
func (w *wavFile) fmtChunk(rate, channels int) *wavFile {
	le := binary.LittleEndian
	b := le.AppendUint16(nil, 1)
	b = le.AppendUint16(b, uint16(channels))
	b = le.AppendUint32(b, uint32(rate))
	b = le.AppendUint32(b, uint32(rate*channels*2))
	b = le.AppendUint16(b, uint16(channels*2))
	b = le.AppendUint16(b, 16)
	return w.chunk("fmt ", 16, b)
}

// bext appends a bext chunk whose description is desc.
func (w *wavFile) bext(desc string) *wavFile {
	b := make([]byte, 602)
	copy(b, desc)
	return w.chunk("bext", uint32(len(b)), b)
}

func (w *wavFile) data(frames, channels int) *wavFile {
	n := frames * channels * 2
	return w.chunk("data", uint32(n), make([]byte, n))
}

func (w *wavFile) write(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "x.wav")
	if err := os.WriteFile(p, w.b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func mustOpen(t *testing.T, path string) *Reader {
	t.Helper()
	r, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func wantOpenError(t *testing.T, path, mention string) {
	t.Helper()
	_, err := Open(path)
	if err == nil || !strings.Contains(err.Error(), mention) {
		t.Errorf("want an error mentioning %q, got %v", mention, err)
	}
}

func TestIXMLIsRead(t *testing.T) {
	t.Parallel()
	x := "<NAME>FLU</NAME><NAME>FRD</NAME><NAME>BLD</NAME><NAME>BRU</NAME>"
	r := mustOpen(t, newWAV("RIFF").fmtChunk(48000, 4).data(1, 4).chunk("iXML", uint32(len(x)), []byte(x)).write(t))
	if !r.IsAFormat() {
		t.Errorf("tracks %v, want FLU FRD BLD BRU from iXML", r.TrackNames)
	}
}

// A damaged iXML chunk is reported, not silently dropped (Sol's review,
// R0.4): dropping it would turn "the file declares its layout" into "the
// file declares nothing".
func TestOversizedIXMLIsReported(t *testing.T) {
	t.Parallel()
	wantOpenError(t, newWAV("RIFF").fmtChunk(48000, 4).data(1, 4).chunk("iXML", 100<<20, []byte("<NAME>FLU</NAME>")).write(t), "iXML")
}

// An iXML chunk cut off by the end of the file is a truncated recording:
// the audio is kept and the partial iXML dropped (GOTCHAS.md 8).
func TestTruncatedIXMLKeepsTheAudio(t *testing.T) {
	t.Parallel()
	r := mustOpen(t, newWAV("RIFF").fmtChunk(48000, 4).data(1, 4).chunk("iXML", 5000, []byte("<NAME>FLU</NAME>")).write(t))
	if r.Frames != 1 || r.IXML != "" {
		t.Errorf("frames %d, iXML %q", r.Frames, r.IXML)
	}
}

// Track names go to the channel their number says, not the order they are
// written in (Opus's review, H2). Swapping FLU and FRD would turn every
// bearing 180 degrees about X.
func TestTrackNumbersPlaceTheNames(t *testing.T) {
	t.Parallel()
	r := mustOpen(t, newWAV("RIFF").bext("zTRK2=FLU\nzTRK1=FRD\nzTRK3=BLD\nzTRK4=BRU\n").fmtChunk(48000, 4).data(1, 4).write(t))
	if got := strings.Join(r.TrackNames, " "); got != "FRD FLU BLD BRU" {
		t.Errorf("tracks %q, want FRD FLU BLD BRU", got)
	}
	if r.IsAFormat() {
		t.Error("FRD first is not the FLU FRD BLD BRU layout")
	}
}

func TestDuplicateTrackNumbersAreRefused(t *testing.T) {
	t.Parallel()
	wantOpenError(t, newWAV("RIFF").bext("zTRK1=FLU\nzTRK1=FRD\nzTRK3=BLD\nzTRK4=BRU\n").fmtChunk(48000, 4).data(1, 4).write(t), "zTRK")
}

func TestDamagedHeadersSayWhatIsWrong(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, mention string
		file          *wavFile
	}{
		{"empty file", "shorter than a WAV header", &wavFile{}},
		{"sample rate 0", "format chunk is damaged", newWAV("RIFF").fmtChunk(0, 4).data(1, 4)},
		{"no channels", "format chunk is damaged", newWAV("RIFF").fmtChunk(48000, 0).data(1, 4)},
		{"short ds64", "ds64", newWAV("RF64").chunk("ds64", 8, make([]byte, 8)).fmtChunk(48000, 4).data(1, 4)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			wantOpenError(t, c.file.write(t), c.mention)
		})
	}
}

// An RF64 file takes its data size from ds64 when the data chunk says
// 0xFFFFFFFF. Synthetic: no real RF64 recording has been seen (GOTCHAS.md).
func TestRF64DataSizeComesFromDS64(t *testing.T) {
	t.Parallel()
	ds := make([]byte, 28)
	binary.LittleEndian.PutUint64(ds[8:16], 3*8) // 3 frames of 4 x 16-bit
	w := newWAV("RF64").chunk("ds64", 28, ds).fmtChunk(48000, 4).chunk("data", 0xFFFFFFFF, make([]byte, 5*8))
	if r := mustOpen(t, w.write(t)); r.Frames != 3 {
		t.Errorf("frames %d, want 3 from ds64", r.Frames)
	}
}
