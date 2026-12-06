package ambi

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// Info is what the file says about itself.
type Info struct {
	SampleRate    int
	Channels      int
	BitsPerSample int
	Float         bool  // IEEE float samples
	BlockAlign    int   // bytes per frame (all channels)
	DataOffset    int64 // byte offset of the first sample
	Frames        int64 // sample frames in the data chunk

	// Broadcast WAV ("bext") fields. Zoom writes these.
	Description   string // holds zTRK1=FLU ... lines on the H3-VR
	Originator    string
	Date, Time    string // the RECORDER'S clock. Do not trust it. See GOTCHAS.md 7.
	TimeReference uint64 // samples since midnight, same clock
	CodingHistory string // "...Rec Mode=Ambisonics A;Mic Position=Upright;..."

	IXML string // raw iXML chunk, if present

	TrackNames  []string // from bext zTRKn= or iXML <NAME>; e.g. FLU FRD BLD BRU
	RecMode     string   // "Ambisonics A", "FuMa", "AmbiX", ... as written by the recorder
	MicPosition string   // "Upright", "Upside Down", "Endfire", ...
}

// Reader gives random access to sample frames as float32 in -1..1.
type Reader struct {
	Info
	f *os.File
}

// Open reads a WAV file's chunks and returns a Reader positioned on its
// samples. The file is only read, never written.
func Open(path string) (*Reader, error) {
	f, err := os.Open(path) //nolint:gosec // G304: the user names the recording to open; it is only read
	if err != nil {
		return nil, err
	}
	r := &Reader{f: f}
	if err := r.parse(); err != nil {
		return nil, errors.Join(fmt.Errorf("%s: %w", path, err), f.Close())
	}
	return r, nil
}

// Close releases the file.
func (r *Reader) Close() error { return r.f.Close() }

// chunkWalk is the state of one pass over a file's chunks.
type chunkWalk struct {
	fileSize  int64
	dataBytes int64 // -1 until a data chunk is seen
	ds64Data  int64 // RF64's 64-bit data size, -1 if there is no ds64 chunk
}

func (r *Reader) parse() error {
	var hdr [12]byte
	if _, err := io.ReadFull(r.f, hdr[:]); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return errors.New("the file is shorter than a WAV header (12 bytes): it is not a recording")
		}
		return err
	}
	riff := string(hdr[0:4])
	if (riff != "RIFF" && riff != "RF64") || string(hdr[8:12]) != "WAVE" {
		return errors.New("not a WAV file: it does not start with RIFF or RF64 and WAVE")
	}
	st, err := r.f.Stat()
	if err != nil {
		return err
	}
	cw := chunkWalk{fileSize: st.Size(), dataBytes: -1, ds64Data: -1}
	pos := int64(12)
	for pos+8 <= cw.fileSize {
		var ch [8]byte
		if _, err := r.f.ReadAt(ch[:], pos); err != nil {
			// pos+8 is inside the file, so this is a read fault, not the end:
			// say so rather than blame the file's structure.
			return fmt.Errorf("reading the chunk header at byte %d: %w", pos, err)
		}
		next, err := r.chunk(&cw, string(ch[0:4]), int64(binary.LittleEndian.Uint32(ch[4:8])), pos+8)
		if err != nil {
			return err
		}
		pos = next
		if pos%2 == 1 { // chunks are word aligned
			pos++
		}
	}
	if r.Channels == 0 || cw.dataBytes < 0 {
		return errors.New("missing fmt or data chunk: the file is not a complete WAV")
	}
	if r.BlockAlign <= 0 {
		return fmt.Errorf("fmt chunk gives block align %d: the file's format chunk is damaged", r.BlockAlign)
	}
	r.Frames = cw.dataBytes / int64(r.BlockAlign)
	return r.readZoomHints()
}

// chunk handles one chunk whose body starts at body, and returns where the
// next chunk header is (before word alignment).
func (r *Reader) chunk(cw *chunkWalk, id string, size, body int64) (int64, error) {
	var err error
	switch id {
	case "ds64": // RF64: 64-bit sizes live here
		b, rerr := r.readBody(size, body)
		switch {
		case rerr != nil:
			err = fmt.Errorf("ds64 chunk: %w", rerr)
		case len(b) < 24:
			err = fmt.Errorf("ds64 chunk is %d bytes, need at least 24: the RF64 file is damaged", len(b))
		default:
			cw.ds64Data = int64(binary.LittleEndian.Uint64(b[8:16])) //nolint:gosec // G115: a size past the file is clamped in the data case
		}
	case "fmt ":
		err = r.readFmt(size, body)
	case "bext":
		err = r.readBext(size, body)
	case "iXML":
		// A body cut short by the end of the file is a truncated recording
		// (GOTCHAS.md 8): keep the audio, drop the partial iXML. Any other
		// failure is a damaged file and is reported, not hidden.
		b, rerr := r.readBody(size, body)
		switch {
		case rerr == nil:
			r.IXML = cstr(b)
		case !errors.Is(rerr, io.EOF):
			err = fmt.Errorf("iXML chunk: %w", rerr)
		}
	case "data":
		r.DataOffset = body
		cw.dataBytes = size
		if size == 0xFFFFFFFF && cw.ds64Data >= 0 {
			cw.dataBytes = cw.ds64Data
		}
		// A recorder that lost power can leave size 0 or a size past the
		// end of the file. Clamp to what is really there (GOTCHAS.md 8).
		if cw.dataBytes <= 0 || body+cw.dataBytes > cw.fileSize {
			cw.dataBytes = cw.fileSize - body
		}
		// Keep walking: Zoom puts iXML before data, others after.
		return body + cw.dataBytes, nil
	}
	return body + size, err
}

func (r *Reader) readBody(size, body int64) ([]byte, error) {
	if size < 0 || size > 64<<20 {
		return nil, fmt.Errorf("a %d-byte metadata chunk is too large to be real: the file is damaged", size)
	}
	b := make([]byte, size)
	_, err := r.f.ReadAt(b, body)
	return b, err
}

func (r *Reader) readFmt(size, body int64) error {
	b, err := r.readBody(size, body)
	if err != nil {
		return err
	}
	if len(b) < 16 {
		return fmt.Errorf("fmt chunk is %d bytes, need at least 16: the file is damaged", len(b))
	}
	tag := binary.LittleEndian.Uint16(b[0:2])
	r.Channels = int(binary.LittleEndian.Uint16(b[2:4]))
	r.SampleRate = int(binary.LittleEndian.Uint32(b[4:8]))
	r.BlockAlign = int(binary.LittleEndian.Uint16(b[12:14]))
	r.BitsPerSample = int(binary.LittleEndian.Uint16(b[14:16]))
	// 0xFFFE = WAVE_FORMAT_EXTENSIBLE: the real tag is the first two bytes of
	// the SubFormat GUID at offset 24. ffmpeg writes this for any 4-channel or
	// 24-bit file; the H3-VR itself writes plain tag 1 (GOTCHAS.md 3).
	if r.SampleRate <= 0 || r.Channels <= 0 {
		return fmt.Errorf("fmt chunk gives %d Hz and %d channels: the file's format chunk is damaged", r.SampleRate, r.Channels)
	}
	if tag == 0xFFFE && len(b) >= 26 {
		tag = binary.LittleEndian.Uint16(b[24:26])
	}
	switch tag {
	case 1:
	case 3:
		r.Float = true
	default:
		return fmt.Errorf("unsupported WAV format tag %d: only PCM (1) and float (3) are read", tag)
	}
	return nil
}

func (r *Reader) readBext(size, body int64) error {
	b, err := r.readBody(size, body)
	if err != nil {
		return err
	}
	if len(b) >= 602 {
		r.Description = cstr(b[0:256])
		r.Originator = cstr(b[256:288])
		r.Date = cstr(b[320:330])
		r.Time = cstr(b[330:338])
		r.TimeReference = uint64(binary.LittleEndian.Uint32(b[338:342])) |
			uint64(binary.LittleEndian.Uint32(b[342:346]))<<32
		r.CodingHistory = cstr(b[602:])
	}
	return nil
}

var (
	reTrk  = regexp.MustCompile(`zTRK(\d+)=([A-Za-z0-9]+)`)
	reName = regexp.MustCompile(`<NAME>([^<]*)</NAME>`)
	reMode = regexp.MustCompile(`Rec Mode=([^;]+);`)
	reMic  = regexp.MustCompile(`Mic Position=([^;]+);`)
)

func (r *Reader) readZoomHints() error {
	names, err := trackNamesByIndex(reTrk.FindAllStringSubmatch(r.Description, -1))
	if err != nil {
		return err
	}
	r.TrackNames = names
	if len(r.TrackNames) == 0 {
		for _, m := range reName.FindAllStringSubmatch(r.IXML, -1) {
			r.TrackNames = append(r.TrackNames, strings.TrimSpace(m[1]))
		}
	}
	if m := reMode.FindStringSubmatch(r.CodingHistory); m != nil {
		r.RecMode = strings.TrimSpace(m[1])
	}
	if m := reMic.FindStringSubmatch(r.CodingHistory); m != nil {
		r.MicPosition = strings.TrimSpace(m[1])
	}
	return nil
}

// trackNamesByIndex places each zTRKn=NAME at channel n-1, so the names'
// order in the text cannot reorder the channels: a swapped pair would turn
// every bearing 180 degrees about X and still look plausible (GOTCHAS.md 10).
// Duplicate or missing track numbers are refused.
func trackNamesByIndex(ms [][]string) ([]string, error) {
	if len(ms) == 0 {
		return nil, nil
	}
	names := make([]string, len(ms))
	for _, m := range ms {
		n, err := strconv.Atoi(m[1])
		if err != nil || n < 1 || n > len(ms) || names[n-1] != "" {
			return nil, fmt.Errorf("bext track list numbers its tracks oddly (zTRK%s=%s among %d tracks): "+
				"the layout cannot be trusted; state it by hand", m[1], m[2], len(ms))
		}
		names[n-1] = m[2]
	}
	return names, nil
}

// IsAFormat reports whether the file declares the raw capsule layout this
// code knows how to convert: FLU, FRD, BLD, BRU.
func (i Info) IsAFormat() bool {
	want := []string{"FLU", "FRD", "BLD", "BRU"}
	if i.Channels != 4 || len(i.TrackNames) != 4 {
		return false
	}
	for k := range want {
		if i.TrackNames[k] != want[k] {
			return false
		}
	}
	return true
}

// ReadFrames fills dst (interleaved, len = n*Channels) with n frames starting
// at frame index start. Frames past the end of the file are returned as zero.
func (r *Reader) ReadFrames(start int64, dst []float32) error {
	ch := r.Channels
	n := len(dst) / ch
	clear(dst)
	if start >= r.Frames || start < 0 {
		return nil
	}
	if start+int64(n) > r.Frames {
		n = int(r.Frames - start)
	}
	buf := make([]byte, n*r.BlockAlign)
	if _, err := r.f.ReadAt(buf, r.DataOffset+start*int64(r.BlockAlign)); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return decodeSamples(dst[:n*ch], buf, r.BlockAlign/ch, r.Float)
}

// decodeSamples converts little-endian samples of bps bytes each to float32.
func decodeSamples(dst []float32, buf []byte, bps int, float bool) error {
	for i := range dst {
		b := buf[i*bps:]
		switch {
		case float && bps == 4:
			dst[i] = math.Float32frombits(binary.LittleEndian.Uint32(b))
		case bps == 2:
			dst[i] = float32(int16(binary.LittleEndian.Uint16(b))) / 32768 //nolint:gosec // G115: reinterpreting the 16 bits as signed is the point
		case bps == 3: // 24-bit little endian, sign in the top byte (GOTCHAS.md 4)
			v := int32(b[0]) | int32(b[1])<<8 | int32(int8(b[2]))<<16 //nolint:gosec // G115: reinterpreting the top byte as signed is the point
			dst[i] = float32(v) / 8388608
		case bps == 4:
			dst[i] = float32(int32(binary.LittleEndian.Uint32(b))) / 2147483648 //nolint:gosec // G115: reinterpreting the 32 bits as signed is the point
		default:
			return fmt.Errorf("unsupported sample size %d bytes: only 16, 24 and 32-bit samples are read", bps)
		}
	}
	return nil
}

func cstr(b []byte) string {
	if i := strings.IndexByte(string(b), 0); i >= 0 {
		b = b[:i]
	}
	return strings.TrimSpace(string(b))
}
