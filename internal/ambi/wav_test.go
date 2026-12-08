package ambi

import (
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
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

// fmtRaw appends a fmt chunk with the fields as given. Tag 0xFFFE gets an
// EXTENSIBLE body when sub is non-zero, holding sub as the real tag.
func (w *wavFile) fmtRaw(tag, channels, rate, blockAlign, bits int) *wavFile {
	le := binary.LittleEndian
	b := le.AppendUint16(nil, uint16(tag))
	b = le.AppendUint16(b, uint16(channels))
	b = le.AppendUint32(b, uint32(rate))
	b = le.AppendUint32(b, uint32(rate*blockAlign))
	b = le.AppendUint16(b, uint16(blockAlign))
	b = le.AppendUint16(b, uint16(bits))
	return w.chunk("fmt ", uint32(len(b)), b)
}

// fmtExtensible appends an EXTENSIBLE fmt chunk whose GUID carries sub, as
// ffmpeg writes for 4-channel or 24-bit audio (GOTCHAS.md 3).
func (w *wavFile) fmtExtensible(sub, channels, rate, width int) *wavFile {
	le := binary.LittleEndian
	b := le.AppendUint16(nil, 0xFFFE)
	b = le.AppendUint16(b, uint16(channels))
	b = le.AppendUint32(b, uint32(rate))
	b = le.AppendUint32(b, uint32(rate*channels*width))
	b = le.AppendUint16(b, uint16(channels*width))
	b = le.AppendUint16(b, uint16(width*8))
	b = le.AppendUint16(b, 22)              // cbSize
	b = le.AppendUint16(b, uint16(width*8)) // valid bits
	b = le.AppendUint32(b, 0)               // channel mask
	b = le.AppendUint16(b, uint16(sub))     // SubFormat GUID, first two bytes
	b = append(b, make([]byte, 14)...)      // rest of the GUID
	return w.chunk("fmt ", uint32(len(b)), b)
}

// bext appends a bext chunk whose description is desc.
func (w *wavFile) bext(desc string) *wavFile { return w.bextHistory(desc, "") }

// bextHistory appends a bext chunk with a description and coding history.
func (w *wavFile) bextHistory(desc, history string) *wavFile {
	b := make([]byte, 602, 602+len(history))
	copy(b, desc)
	b = append(b, history...)
	return w.chunk("bext", uint32(len(b)), b)
}

// zoomBext is the H3-VR's declaration of tracks in the given order, in
// A-format with the mic upright.
func (w *wavFile) zoomBext(tracks ...string) *wavFile {
	var d strings.Builder
	for i, t := range tracks {
		fmt.Fprintf(&d, "zTRK%d=%s\r\n", i+1, t)
	}
	return w.bextHistory(d.String(), "A=PCM,F=48000,W=16;Rec Mode=Ambisonics A;Mic Position=Upright;")
}

// ixml appends an iXML chunk whose TRACK_LIST names tracks, given as
// interleave index to name.
func (w *wavFile) ixml(tracks map[int]string) *wavFile {
	var d strings.Builder
	d.WriteString("<BWFXML><TRACK_LIST>")
	for _, n := range slices.Sorted(maps.Keys(tracks)) {
		fmt.Fprintf(&d, "<TRACK><INTERLEAVE_INDEX>%d</INTERLEAVE_INDEX><NAME>%s</NAME></TRACK>", n, tracks[n])
	}
	d.WriteString("</TRACK_LIST></BWFXML>")
	return w.chunk("iXML", uint32(d.Len()), []byte(d.String()))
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

// iXML names go to their INTERLEAVE_INDEX, not the order they are written
// in, as zTRK names go to their number.
func TestIXMLTracksArePlacedByIndex(t *testing.T) {
	t.Parallel()
	w := newWAV("RIFF").fmtChunk(48000, 4).data(1, 4).ixml(map[int]string{2: "FRD", 1: "FLU", 4: "BRU", 3: "BLD"})
	if got := mustOpen(t, w.write(t)).Info().IXMLTracks; strings.Join(got, " ") != "FLU FRD BLD BRU" {
		t.Errorf("iXML tracks %v", got)
	}
}

func TestIXMLWithOddIndicesIsAProblem(t *testing.T) {
	t.Parallel()
	x := "<BWFXML><TRACK_LIST><TRACK><INTERLEAVE_INDEX>1</INTERLEAVE_INDEX><NAME>FLU</NAME></TRACK>" +
		"<TRACK><INTERLEAVE_INDEX>1</INTERLEAVE_INDEX><NAME>FRD</NAME></TRACK></TRACK_LIST></BWFXML>"
	i := wantProblem(t, newWAV("RIFF").fmtChunk(48000, 4).data(1, 4).chunk("iXML", uint32(len(x)), []byte(x)).write(t),
		"iXML", "INTERLEAVE_INDEX")
	if i.IXMLTracks != nil {
		t.Errorf("tracks %v from a list that numbers its tracks oddly", i.IXMLTracks)
	}
}

// wantProblem opens path, which must open, and wants one problem in chunk
// mentioning mention, with the audio still there.
func wantProblem(t *testing.T, path, chunk, mention string) Info {
	t.Helper()
	i := mustOpen(t, path).Info()
	if len(i.Problems) != 1 || i.Problems[0].Chunk != chunk || !strings.Contains(i.Problems[0].What, mention) {
		t.Errorf("problems %v, want one in %s mentioning %q", i.Problems, chunk, mention)
	}
	if i.Frames == 0 {
		t.Error("the audio was lost with the metadata")
	}
	return i
}

// Damaged metadata opens the audio and reports the damage as data (Matt's
// choice B, docs/decisions.md R1.1). It is never dropped silently: that
// would turn "the file declares its layout" into "the file declares nothing".
func TestOversizedIXMLIsAProblem(t *testing.T) {
	t.Parallel()
	wantProblem(t, newWAV("RIFF").fmtChunk(48000, 4).data(1, 4).chunk("iXML", 100<<20, []byte("<NAME>FLU</NAME>")).write(t),
		"iXML", "too large")
}

// An iXML chunk cut off by the end of the file is a truncated recording
// (GOTCHAS.md 8): the audio is kept, the partial iXML is not parsed, and
// the cut is reported.
func TestTruncatedIXMLIsAProblem(t *testing.T) {
	t.Parallel()
	i := wantProblem(t, newWAV("RIFF").fmtChunk(48000, 4).data(1, 4).chunk("iXML", 5000, []byte("<NAME>FLU</NAME>")).write(t),
		"iXML", "cut short")
	if i.IXML != "" || i.IXMLTracks != nil {
		t.Errorf("iXML %q, tracks %v: a partial iXML must not declare a layout", i.IXML, i.IXMLTracks)
	}
}

func TestShortBextIsAProblem(t *testing.T) {
	t.Parallel()
	i := wantProblem(t, newWAV("RIFF").chunk("bext", 100, make([]byte, 100)).fmtChunk(48000, 4).data(1, 4).write(t),
		"bext", "shorter than the 602")
	if i.Date != "" {
		t.Errorf("date %q from a short bext", i.Date)
	}
}

// Track names go to the channel their number says, not the order they are
// written in (Opus's review, H2). Swapping FLU and FRD would turn every
// bearing 180 degrees about X.
func TestTrackNumbersPlaceTheNames(t *testing.T) {
	t.Parallel()
	i := mustOpen(t, newWAV("RIFF").bext("zTRK2=FLU\nzTRK1=FRD\nzTRK3=BLD\nzTRK4=BRU\n").fmtChunk(48000, 4).data(1, 4).write(t)).Info()
	if got := strings.Join(i.BextTracks, " "); got != "FRD FLU BLD BRU" {
		t.Errorf("tracks %q, want FRD FLU BLD BRU", got)
	}
}

func TestDuplicateTrackNumbersAreAProblem(t *testing.T) {
	t.Parallel()
	i := wantProblem(t, newWAV("RIFF").bext("zTRK1=FLU\nzTRK1=FRD\nzTRK3=BLD\nzTRK4=BRU\n").fmtChunk(48000, 4).data(1, 4).write(t),
		"bext", "zTRK")
	if i.BextTracks != nil {
		t.Errorf("tracks %v from a list that numbers its tracks oddly", i.BextTracks)
	}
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
		{"no data chunk", "missing fmt or data", newWAV("RIFF").fmtChunk(48000, 4)},
		{"not a WAV", "not a WAV file", &wavFile{b: []byte("RIFF\x00\x00\x00\x00AVI ")}},
		{"block align not whole samples", "block align 7", newWAV("RIFF").fmtRaw(1, 4, 48000, 7, 16).data(1, 4)},
		{"5-byte samples", "unsupported sample size 5", newWAV("RIFF").fmtRaw(1, 4, 48000, 20, 40).data(1, 4)},
		{"8-byte float", "unsupported sample size 8", newWAV("RIFF").fmtRaw(3, 4, 48000, 32, 64).data(1, 4)},
		{"short EXTENSIBLE", "EXTENSIBLE", newWAV("RIFF").fmtRaw(0xFFFE, 4, 48000, 8, 16).data(1, 4)},
		{"mu-law", "format tag 7", newWAV("RIFF").fmtRaw(7, 4, 48000, 4, 8).data(1, 4)},
		// Astra's R1 review: decoded as 16-bit while info said 24.
		{"depth contradicts block align", "contradicts itself", newWAV("RIFF").fmtRaw(1, 4, 48000, 8, 24).data(1, 4)},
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
	if r := mustOpen(t, w.write(t)); r.Info().Frames != 3 {
		t.Errorf("frames %d, want 3 from ds64", r.Info().Frames)
	}
}

// Samples decode the same whatever the container: 24-bit plain PCM and
// EXTENSIBLE, with the sign taken from the top byte (GOTCHAS.md 3 and 4),
// and 32-bit float.
func TestSamplesDecode(t *testing.T) {
	t.Parallel()
	// One frame of 4 channels: -1, just under +1, -0.5, 0.
	s24 := []byte{0, 0, 0x80, 0xFF, 0xFF, 0x7F, 0, 0, 0xC0, 0, 0, 0}
	f32 := binary.LittleEndian.AppendUint32(nil, math.Float32bits(-1))
	for _, v := range []float32{0.5, -0.5, 0} {
		f32 = binary.LittleEndian.AppendUint32(f32, math.Float32bits(v))
	}
	cases := []struct {
		name string
		file *wavFile
		want []float32
	}{
		{"24-bit PCM", newWAV("RIFF").fmtRaw(1, 4, 48000, 12, 24).chunk("data", 12, s24),
			[]float32{-1, 8388607.0 / 8388608, -0.5, 0}},
		{"24-bit EXTENSIBLE", newWAV("RIFF").fmtExtensible(1, 4, 48000, 3).chunk("data", 12, s24),
			[]float32{-1, 8388607.0 / 8388608, -0.5, 0}},
		{"32-bit float EXTENSIBLE", newWAV("RIFF").fmtExtensible(3, 4, 48000, 4).chunk("data", 16, f32),
			[]float32{-1, 0.5, -0.5, 0}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got := make([]float32, 4)
			if err := mustOpen(t, c.file.write(t)).ReadFrames(0, got); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}

// An odd-sized chunk is followed by a pad byte (GOTCHAS.md 2); a reader that
// misses it reads the next chunk's id one byte late and never finds data.
func TestOddChunkIsWordAligned(t *testing.T) {
	t.Parallel()
	r := mustOpen(t, newWAV("RIFF").chunk("junk", 3, []byte{1, 2, 3}).fmtChunk(48000, 4).data(2, 4).write(t))
	if i := r.Info(); i.Frames != 2 || i.DataOffset%2 != 0 {
		t.Errorf("frames %d at %d, want 2 at an even offset", i.Frames, i.DataOffset)
	}
}

// Info is a copy: changing it cannot change how the file is read (Opus's
// review, deferred to R1.1). Before, r.Channels = 0 made the next read panic.
func TestInfoIsACopy(t *testing.T) {
	t.Parallel()
	r := mustOpen(t, newWAV("RIFF").zoomBext("FLU", "FRD", "BLD", "BRU").fmtChunk(48000, 4).data(2, 4).write(t))
	i := r.Info()
	i.Channels, i.Frames, i.BlockAlign = 0, 0, 0
	i.BextTracks[0] = "BRU"
	if err := r.ReadFrames(0, make([]float32, 8)); err != nil {
		t.Fatal(err)
	}
	if again := r.Info(); again.Channels != 4 || again.Frames != 2 || !again.IsAFormat() {
		t.Errorf("the reader changed with its copy: %+v", again)
	}
}

// One Reader serves many goroutines: R2.2 reads chunks in parallel from one
// file. The race detector in the gate is the check.
func TestReadFramesFromManyGoroutines(t *testing.T) {
	t.Parallel()
	r, err := Open(fixtureWAV)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	want := make([]float32, 4800*4)
	if err := r.ReadFrames(48000, want); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for g := range errs {
		wg.Go(func() {
			got := make([]float32, len(want))
			for range 20 {
				if err := r.ReadFrames(48000, got); err != nil {
					errs[g] = err
					return
				}
				if !slices.Equal(got, want) {
					errs[g] = errors.New("a concurrent read returned different samples")
					return
				}
			}
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Error(err)
	}
}

// A second bext, damaged, must not leave the first one's layout looking
// sound (Astra's R1 review): two declarations, so neither is used.
func TestRepeatedBextIsAProblem(t *testing.T) {
	t.Parallel()
	w := newWAV("RIFF").zoomBext("FLU", "FRD", "BLD", "BRU").fmtChunk(48000, 4).data(1, 4)
	w.b = append(binary.LittleEndian.AppendUint32(append(w.b, "bext"...), 602), make([]byte, 10)...)
	i := mustOpen(t, w.write(t)).Info()
	if _, err := i.Layout(); err == nil {
		t.Error("a layout from a file with two bext chunks, one damaged")
	}
	if !slices.ContainsFunc(i.Problems, func(p Problem) bool { return strings.Contains(p.What, "2 bext chunks") }) {
		t.Errorf("problems %v should say there are two bext chunks", i.Problems)
	}
}

func TestRepeatedIXMLIsAProblem(t *testing.T) {
	t.Parallel()
	tracks := map[int]string{1: "FLU", 2: "FRD", 3: "BLD", 4: "BRU"}
	i := mustOpen(t, newWAV("RIFF").fmtChunk(48000, 4).ixml(tracks).data(1, 4).ixml(tracks).write(t)).Info()
	if i.IXMLTracks != nil || len(i.Problems) != 1 || !strings.Contains(i.Problems[0].What, "2 iXML chunks") {
		t.Errorf("tracks %v, problems %v", i.IXMLTracks, i.Problems)
	}
}

// An unnamed track cannot hide a duplicate index (Astra's R1 review: 1,1,3,4
// with the first name empty gave the layout FLU "" BLD BRU).
func TestIXMLUnnamedTrackIsAProblem(t *testing.T) {
	t.Parallel()
	i := wantProblem(t, newWAV("RIFF").fmtChunk(48000, 4).data(1, 4).ixml(map[int]string{1: "", 2: "FLU", 3: "BLD", 4: "BRU"}).write(t),
		"iXML", "no name")
	if i.IXMLTracks != nil {
		t.Errorf("tracks %q", i.IXMLTracks)
	}
}
