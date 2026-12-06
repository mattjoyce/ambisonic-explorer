package ambi

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// wavWithIXML builds a minimal 4-channel 16-bit WAV: fmt, a data chunk of
// one frame, then an iXML chunk whose header declares ixmlSize bytes but
// which carries only body.
func wavWithIXML(t *testing.T, ixmlSize uint32, body string) string {
	t.Helper()
	le := binary.LittleEndian
	var b []byte
	chunk := func(id string, size uint32, payload []byte) {
		b = append(b, id...)
		b = le.AppendUint32(b, size)
		b = append(b, payload...)
	}
	b = append(b, "RIFF\x00\x00\x00\x00WAVE"...)
	fmtBody := le.AppendUint16(nil, 1)
	fmtBody = le.AppendUint16(fmtBody, 4)
	fmtBody = le.AppendUint32(fmtBody, 48000)
	fmtBody = le.AppendUint32(fmtBody, 48000*8)
	fmtBody = le.AppendUint16(fmtBody, 8)
	fmtBody = le.AppendUint16(fmtBody, 16)
	chunk("fmt ", 16, fmtBody)
	chunk("data", 8, make([]byte, 8))
	chunk("iXML", ixmlSize, []byte(body))
	p := filepath.Join(t.TempDir(), "x.wav")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestIXMLIsRead(t *testing.T) {
	t.Parallel()
	x := "<NAME>FLU</NAME><NAME>FRD</NAME><NAME>BLD</NAME><NAME>BRU</NAME>"
	r, err := Open(wavWithIXML(t, uint32(len(x)), x))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	if !r.IsAFormat() {
		t.Errorf("tracks %v, want FLU FRD BLD BRU from iXML", r.TrackNames)
	}
}

// A damaged iXML chunk is reported, not silently dropped (review finding,
// R0.4): dropping it would turn "the file declares its layout" into "the
// file declares nothing".
func TestOversizedIXMLIsReported(t *testing.T) {
	t.Parallel()
	_, err := Open(wavWithIXML(t, 100<<20, "<NAME>FLU</NAME>"))
	if err == nil || !strings.Contains(err.Error(), "iXML") {
		t.Errorf("want an error naming iXML, got %v", err)
	}
}

// An iXML chunk cut off by the end of the file is a truncated recording:
// the audio is kept and the partial iXML dropped (GOTCHAS.md 8).
func TestTruncatedIXMLKeepsTheAudio(t *testing.T) {
	t.Parallel()
	r, err := Open(wavWithIXML(t, 5000, "<NAME>FLU</NAME>"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	if r.Frames != 1 || r.IXML != "" {
		t.Errorf("frames %d, iXML %q", r.Frames, r.IXML)
	}
}
