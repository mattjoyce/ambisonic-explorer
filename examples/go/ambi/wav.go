// Package ambi holds worked examples for the Ambisonic Explorer spec:
// reading a Zoom H3-VR A-format WAV, converting it to B-format, finding
// the direction of arrival per time-frequency bin, and steering a virtual
// microphone. Standard library only. It is reference code, not the product.
package ambi

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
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
	Date, Time    string // the RECORDER'S clock. Do not trust it. See GOTCHAS.md.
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

func Open(path string) (*Reader, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	r := &Reader{f: f}
	if err := r.parse(); err != nil {
		f.Close()
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return r, nil
}

func (r *Reader) Close() error { return r.f.Close() }

func (r *Reader) parse() error {
	var hdr [12]byte
	if _, err := io.ReadFull(r.f, hdr[:]); err != nil {
		return err
	}
	riff := string(hdr[0:4])
	if (riff != "RIFF" && riff != "RF64") || string(hdr[8:12]) != "WAVE" {
		return errors.New("not a WAV file")
	}
	st, err := r.f.Stat()
	if err != nil {
		return err
	}
	var dataBytes int64 = -1
	var ds64Data int64 = -1
	pos := int64(12)
	for pos+8 <= st.Size() {
		var ch [8]byte
		if _, err := r.f.ReadAt(ch[:], pos); err != nil {
			break
		}
		id := string(ch[0:4])
		size := int64(binary.LittleEndian.Uint32(ch[4:8]))
		body := pos + 8
		switch id {
		case "ds64": // RF64: 64-bit sizes live here
			b := make([]byte, 24)
			if _, err := r.f.ReadAt(b, body); err == nil {
				ds64Data = int64(binary.LittleEndian.Uint64(b[8:16]))
			}
		case "fmt ":
			b := make([]byte, size)
			if _, err := r.f.ReadAt(b, body); err != nil {
				return err
			}
			tag := binary.LittleEndian.Uint16(b[0:2])
			r.Channels = int(binary.LittleEndian.Uint16(b[2:4]))
			r.SampleRate = int(binary.LittleEndian.Uint32(b[4:8]))
			r.BlockAlign = int(binary.LittleEndian.Uint16(b[12:14]))
			r.BitsPerSample = int(binary.LittleEndian.Uint16(b[14:16]))
			// 0xFFFE = WAVE_FORMAT_EXTENSIBLE: the real tag is the first two
			// bytes of the SubFormat GUID at offset 24. ffmpeg writes this for
			// any 4-channel or 24-bit file; the H3-VR itself writes plain tag 1.
			if tag == 0xFFFE && len(b) >= 26 {
				tag = binary.LittleEndian.Uint16(b[24:26])
			}
			switch tag {
			case 1:
			case 3:
				r.Float = true
			default:
				return fmt.Errorf("unsupported WAV format tag %d", tag)
			}
		case "bext":
			b := make([]byte, size)
			if _, err := r.f.ReadAt(b, body); err != nil {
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
		case "iXML":
			b := make([]byte, size)
			if _, err := r.f.ReadAt(b, body); err == nil {
				r.IXML = cstr(b)
			}
		case "data":
			r.DataOffset = body
			dataBytes = size
			if size == 0xFFFFFFFF && ds64Data >= 0 {
				dataBytes = ds64Data
			}
			// A recorder that lost power can leave size 0 or a size past the
			// end of the file. Clamp to what is really there.
			if dataBytes <= 0 || body+dataBytes > st.Size() {
				dataBytes = st.Size() - body
			}
			pos = body + dataBytes // keep walking: Zoom puts iXML before data, others after
			if pos%2 == 1 {
				pos++
			}
			continue
		}
		pos = body + size
		if pos%2 == 1 { // chunks are word aligned
			pos++
		}
	}
	if r.Channels == 0 || dataBytes < 0 {
		return errors.New("missing fmt or data chunk")
	}
	r.Frames = dataBytes / int64(r.BlockAlign)
	r.readZoomHints()
	return nil
}

var (
	reTrk  = regexp.MustCompile(`zTRK(\d)=([A-Za-z0-9]+)`)
	reName = regexp.MustCompile(`<NAME>([^<]*)</NAME>`)
	reMode = regexp.MustCompile(`Rec Mode=([^;]+);`)
	reMic  = regexp.MustCompile(`Mic Position=([^;]+);`)
)

func (r *Reader) readZoomHints() {
	for _, m := range reTrk.FindAllStringSubmatch(r.Description, -1) {
		r.TrackNames = append(r.TrackNames, m[2])
	}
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
	for i := range dst {
		dst[i] = 0
	}
	if start >= r.Frames || start < 0 {
		return nil
	}
	if start+int64(n) > r.Frames {
		n = int(r.Frames - start)
	}
	buf := make([]byte, n*r.BlockAlign)
	if _, err := r.f.ReadAt(buf, r.DataOffset+start*int64(r.BlockAlign)); err != nil && err != io.EOF {
		return err
	}
	bps := r.BlockAlign / ch
	for i := 0; i < n*ch; i++ {
		b := buf[i*bps:]
		switch {
		case r.Float && bps == 4:
			dst[i] = math.Float32frombits(binary.LittleEndian.Uint32(b))
		case bps == 2:
			dst[i] = float32(int16(binary.LittleEndian.Uint16(b))) / 32768
		case bps == 3: // 24-bit little endian, sign in the top byte
			v := int32(b[0]) | int32(b[1])<<8 | int32(int8(b[2]))<<16
			dst[i] = float32(v) / 8388608
		case bps == 4:
			dst[i] = float32(int32(binary.LittleEndian.Uint32(b))) / 2147483648
		default:
			return fmt.Errorf("unsupported sample size %d bytes", bps)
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
