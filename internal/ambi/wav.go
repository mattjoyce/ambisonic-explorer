package ambi

import (
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Info is what the file says about itself. It is a value: changing a copy
// changes nothing about how the file is read.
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

	// Track names in channel order, from each place the file gives them.
	// Layout() checks that they agree.
	BextTracks  []string // bext description, zTRKn=NAME
	IXMLTracks  []string // iXML TRACK_LIST, by INTERLEAVE_INDEX
	RecMode     string   // "Ambisonics A", "FuMa", "AmbiX", ... as written by the recorder
	MicPosition string   // "Upright", "Upside Down", "Endfire", ...

	// Problems are faults in the file's metadata that did not stop its audio
	// being read. The field a problem names is left empty; whatever needs it
	// refuses at the point of use (docs/decisions.md, R1.1).
	Problems []Problem
}

// Problem is one fault in a file's metadata, as data.
type Problem struct {
	Chunk string // the chunk it was found in: "bext", "iXML", "data"
	What  string // what is wrong and what is missing because of it
}

func (p Problem) String() string { return p.Chunk + ": " + p.What }

// Reader gives random access to sample frames as float32 in -1..1. After
// Open it changes nothing, so one Reader may serve many goroutines.
type Reader struct {
	info Info
	plan readPlan
	f    *os.File
}

// readPlan is how samples are found and decoded, fixed when the file is
// opened and checked then, not at each read.
type readPlan struct {
	offset     int64 // byte offset of frame 0
	frames     int64
	blockAlign int // bytes per frame
	channels   int
	width      int // bytes per sample
	float      bool
}

// Open reads a WAV file's chunks and returns a Reader on its samples. The
// file is only read, never written. Open fails only when the samples cannot
// be found or decoded; faults in the metadata come back in Info().Problems.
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

// Info returns what the file says about itself, as a copy.
func (r *Reader) Info() Info {
	i := r.info
	i.BextTracks = slices.Clone(i.BextTracks)
	i.IXMLTracks = slices.Clone(i.IXMLTracks)
	i.Problems = slices.Clone(i.Problems)
	return i
}

// Close releases the file.
func (r *Reader) Close() error { return r.f.Close() }

// chunkWalk is the state of one pass over a file's chunks.
type chunkWalk struct {
	fileSize  int64
	dataBytes int64 // -1 until a data chunk is seen
	ds64Data  int64 // RF64's 64-bit data size, -1 if there is no ds64 chunk
	bexts     int   // bext chunks seen
	ixmls     int   // iXML chunks seen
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
	for pos := int64(12); pos+8 <= cw.fileSize; {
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
		pos = next + next%2 // chunks are word aligned (GOTCHAS.md 2)
	}
	if r.info.Channels == 0 || cw.dataBytes < 0 {
		return errors.New("missing fmt or data chunk: the file is not a complete WAV")
	}
	if err := r.makePlan(cw.dataBytes); err != nil {
		return err
	}
	r.dropRepeats(cw)
	r.readZoomHints()
	return nil
}

// dropRepeats empties what a repeated bext or iXML chunk declared: with two,
// which one is right cannot be told, and a later damaged one must not leave
// the earlier one's fields looking sound (Astra's R1 review).
func (r *Reader) dropRepeats(cw chunkWalk) {
	i := &r.info
	if cw.bexts > 1 {
		r.problem("bext", "the file has %d bext chunks: which is right cannot be told, so none is used", cw.bexts)
		i.Description, i.Originator, i.Date, i.Time, i.TimeReference, i.CodingHistory = "", "", "", "", 0, ""
	}
	if cw.ixmls > 1 {
		r.problem("iXML", "the file has %d iXML chunks: which is right cannot be told, so none is used", cw.ixmls)
		i.IXML, i.IXMLTracks = "", nil
	}
}

// makePlan fixes how samples are read, and refuses a layout the decoder
// cannot read now rather than failing on the first read.
func (r *Reader) makePlan(dataBytes int64) error {
	i := &r.info
	if i.BlockAlign <= 0 || i.BlockAlign%i.Channels != 0 {
		return fmt.Errorf("fmt chunk gives block align %d for %d channels: the file's format chunk is damaged",
			i.BlockAlign, i.Channels)
	}
	w := i.BlockAlign / i.Channels
	if (i.Float && w != 4) || w < 2 || w > 4 {
		return fmt.Errorf("unsupported sample size %d bytes (float %v): only 16, 24 and 32-bit integer and "+
			"32-bit float samples are read", w, i.Float)
	}
	// The decoder follows block align; the declared depth must agree with it,
	// or "24-bit" would be decoded as 16 (Astra's R1 review).
	if (i.BitsPerSample+7)/8 != w {
		return fmt.Errorf("fmt chunk says %d-bit samples but its block align gives %d bytes a sample: "+
			"the format chunk contradicts itself", i.BitsPerSample, w)
	}
	i.Frames = dataBytes / int64(i.BlockAlign)
	r.plan = readPlan{offset: i.DataOffset, frames: i.Frames, blockAlign: i.BlockAlign,
		channels: i.Channels, width: w, float: i.Float}
	return nil
}

// chunk handles one chunk whose body starts at body, and returns where the
// next chunk header is (before word alignment).
func (r *Reader) chunk(cw *chunkWalk, id string, size, body int64) (int64, error) {
	var err error
	switch id {
	case "ds64": // RF64: 64-bit sizes live here
		err = r.readDS64(cw, size, body)
	case "fmt ":
		err = r.readFmt(size, body)
	case "bext":
		cw.bexts++
		r.readBext(size, body)
	case "iXML":
		cw.ixmls++
		r.readIXML(size, body)
	case "data":
		r.info.DataOffset = body
		cw.dataBytes = size
		if size == 0xFFFFFFFF && cw.ds64Data >= 0 {
			cw.dataBytes = cw.ds64Data
		}
		// A recorder that lost power can leave size 0 or a size past the
		// end of the file. Read what is really there (GOTCHAS.md 8), and say so.
		if cw.dataBytes <= 0 || body+cw.dataBytes > cw.fileSize {
			r.problem("data", "the header says %d bytes of audio, the file holds %d: the recording was cut short "+
				"or never finished; what is there is read", cw.dataBytes, cw.fileSize-body)
			cw.dataBytes = cw.fileSize - body
		}
		// Keep walking: Zoom puts iXML before data, others after.
		return body + cw.dataBytes, nil
	}
	return body + size, err
}

func (r *Reader) problem(chunk, format string, a ...any) {
	r.info.Problems = append(r.info.Problems, Problem{Chunk: chunk, What: fmt.Sprintf(format, a...)})
}

func (r *Reader) readBody(size, body int64) ([]byte, error) {
	if size < 0 || size > 64<<20 {
		return nil, fmt.Errorf("a %d-byte metadata chunk is too large to be real: the file is damaged", size)
	}
	b := make([]byte, size)
	_, err := r.f.ReadAt(b, body)
	return b, err
}

func (r *Reader) readDS64(cw *chunkWalk, size, body int64) error {
	b, err := r.readBody(size, body)
	switch {
	case err != nil:
		return fmt.Errorf("ds64 chunk: %w", err)
	case len(b) < 24:
		return fmt.Errorf("ds64 chunk is %d bytes, need at least 24: the RF64 file is damaged", len(b))
	}
	cw.ds64Data = int64(binary.LittleEndian.Uint64(b[8:16])) //nolint:gosec // G115: a size past the file is clamped in the data case
	return nil
}

func (r *Reader) readFmt(size, body int64) error {
	b, err := r.readBody(size, body)
	if err != nil {
		return fmt.Errorf("fmt chunk: %w", err)
	}
	if len(b) < 16 {
		return fmt.Errorf("fmt chunk is %d bytes, need at least 16: the file is damaged", len(b))
	}
	i := &r.info
	tag := binary.LittleEndian.Uint16(b[0:2])
	i.Channels = int(binary.LittleEndian.Uint16(b[2:4]))
	i.SampleRate = int(binary.LittleEndian.Uint32(b[4:8]))
	i.BlockAlign = int(binary.LittleEndian.Uint16(b[12:14]))
	i.BitsPerSample = int(binary.LittleEndian.Uint16(b[14:16]))
	if i.SampleRate <= 0 || i.Channels <= 0 {
		return fmt.Errorf("fmt chunk gives %d Hz and %d channels: the file's format chunk is damaged", i.SampleRate, i.Channels)
	}
	// 0xFFFE = WAVE_FORMAT_EXTENSIBLE: the real tag is the first two bytes of
	// the SubFormat GUID at offset 24. ffmpeg writes this for any 4-channel or
	// 24-bit file; the H3-VR itself writes plain tag 1 (GOTCHAS.md 3).
	if tag == 0xFFFE {
		if len(b) < 26 {
			return fmt.Errorf("fmt chunk is EXTENSIBLE but %d bytes, need at least 26 for its format GUID: "+
				"the file is damaged", len(b))
		}
		tag = binary.LittleEndian.Uint16(b[24:26])
	}
	switch tag {
	case 1:
	case 3:
		i.Float = true
	default:
		return fmt.Errorf("unsupported WAV format tag %d: only PCM (1) and float (3) are read", tag)
	}
	return nil
}

// bextFixed is the length of bext's fixed fields; coding history follows.
const bextFixed = 602

func (r *Reader) readBext(size, body int64) {
	b, err := r.readBody(size, body)
	switch {
	case err != nil:
		r.problem("bext", "unreadable (%v): no track names, recording mode, mic position or recorder clock from it", err)
		return
	case len(b) < bextFixed:
		r.problem("bext", "%d bytes, shorter than the %d the standard fixes: none of its fields were read", len(b), bextFixed)
		return
	}
	i := &r.info
	i.Description = cstr(b[0:256])
	i.Originator = cstr(b[256:288])
	i.Date = cstr(b[320:330])
	i.Time = cstr(b[330:338])
	i.TimeReference = uint64(binary.LittleEndian.Uint32(b[338:342])) |
		uint64(binary.LittleEndian.Uint32(b[342:346]))<<32
	i.CodingHistory = cstr(b[bextFixed:])
}

func (r *Reader) readIXML(size, body int64) {
	b, err := r.readBody(size, body)
	switch {
	case errors.Is(err, io.EOF):
		// A truncated recording (GOTCHAS.md 8): the audio is kept, the
		// partial iXML is not parsed.
		r.problem("iXML", "cut short by the end of the file (a truncated recording?): not read")
	case err != nil:
		r.problem("iXML", "unreadable (%v): no track names from it", err)
	default:
		r.info.IXML = cstr(b)
		names, err := ixmlTracks(r.info.IXML)
		if err != nil {
			r.problem("iXML", "%v", err)
		}
		r.info.IXMLTracks = names
	}
}

// ixmlTracks reads TRACK_LIST and places each NAME at its INTERLEAVE_INDEX,
// the track's position in the file. The order the tracks are written in is
// not used: it is not what decides the channel.
func ixmlTracks(doc string) ([]string, error) {
	var x struct {
		Tracks []struct {
			Interleave string `xml:"INTERLEAVE_INDEX"`
			Name       string `xml:"NAME"`
		} `xml:"TRACK_LIST>TRACK"`
	}
	if err := xml.Unmarshal([]byte(doc), &x); err != nil {
		return nil, fmt.Errorf("not readable as XML (%w): no track names from it", err)
	}
	if len(x.Tracks) == 0 {
		return nil, nil
	}
	names := make([]string, len(x.Tracks))
	taken := make([]bool, len(x.Tracks))
	for _, t := range x.Tracks {
		n, err := strconv.Atoi(strings.TrimSpace(t.Interleave))
		if strings.TrimSpace(t.Name) == "" {
			return nil, fmt.Errorf("track %q in the track list has no name: its names are not used", t.Interleave)
		}
		if err != nil || n < 1 || n > len(names) || taken[n-1] {
			return nil, fmt.Errorf("the track list numbers its tracks oddly (INTERLEAVE_INDEX %q for %s among %d tracks): "+
				"its names are not used", t.Interleave, strings.TrimSpace(t.Name), len(names))
		}
		names[n-1], taken[n-1] = strings.TrimSpace(t.Name), true
	}
	return names, nil
}

var (
	reTrk  = regexp.MustCompile(`zTRK(\d+)=([A-Za-z0-9]+)`)
	reMode = regexp.MustCompile(`Rec Mode=([^;]+);`)
	reMic  = regexp.MustCompile(`Mic Position=([^;]+);`)
)

func (r *Reader) readZoomHints() {
	i := &r.info
	names, err := trackNamesByIndex(reTrk.FindAllStringSubmatch(i.Description, -1))
	if err != nil {
		r.problem("bext", "%v", err)
	}
	i.BextTracks = names
	if m := reMode.FindStringSubmatch(i.CodingHistory); m != nil {
		i.RecMode = strings.TrimSpace(m[1])
	}
	if m := reMic.FindStringSubmatch(i.CodingHistory); m != nil {
		i.MicPosition = strings.TrimSpace(m[1])
	}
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
			return nil, fmt.Errorf("the track list numbers its tracks oddly (zTRK%s=%s among %d tracks): "+
				"its layout is not used; state the layout by hand", m[1], m[2], len(ms))
		}
		names[n-1] = m[2]
	}
	return names, nil
}

// ReadFrames fills dst (interleaved, len = n*Channels) with n frames starting
// at frame index start. Frames past the end of the file are returned as zero.
// It reads only the bytes of those frames, and is safe to call from many
// goroutines at once.
func (r *Reader) ReadFrames(start int64, dst []float32) error {
	p := r.plan
	n := len(dst) / p.channels
	clear(dst)
	if start >= p.frames || start < 0 {
		return nil
	}
	if start+int64(n) > p.frames {
		n = int(p.frames - start)
	}
	buf := make([]byte, n*p.blockAlign)
	got, err := r.f.ReadAt(buf, p.offset+start*int64(p.blockAlign))
	if err != nil {
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("reading frames %d to %d: file shrank (got %d of %d bytes)", start, start+int64(n), got, len(buf))
		}
		return fmt.Errorf("reading frames %d to %d: %w", start, start+int64(n), err)
	}
	decodeSamples(dst[:n*p.channels], buf, p.width, p.float)
	return nil
}

// decodeSamples converts little-endian samples of width bytes each to
// float32. makePlan has already refused any width it cannot decode.
func decodeSamples(dst []float32, buf []byte, width int, float bool) {
	for i := range dst {
		b := buf[i*width:]
		switch {
		case float:
			dst[i] = math.Float32frombits(binary.LittleEndian.Uint32(b))
		case width == 2:
			dst[i] = float32(int16(binary.LittleEndian.Uint16(b))) / 32768 //nolint:gosec // G115: reinterpreting the 16 bits as signed is the point
		case width == 3: // 24-bit little endian, sign in the top byte (GOTCHAS.md 4)
			v := int32(b[0]) | int32(b[1])<<8 | int32(int8(b[2]))<<16 //nolint:gosec // G115: reinterpreting the top byte as signed is the point
			dst[i] = float32(v) / 8388608
		default:
			dst[i] = float32(int32(binary.LittleEndian.Uint32(b))) / 2147483648 //nolint:gosec // G115: reinterpreting the 32 bits as signed is the point
		}
	}
}

func cstr(b []byte) string {
	if i := strings.IndexByte(string(b), 0); i >= 0 {
		b = b[:i]
	}
	return strings.TrimSpace(string(b))
}
