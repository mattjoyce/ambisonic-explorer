package ambi

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Layout says what each channel of a recording holds and how the mic stood.
// It is data: a new microphone is a new entry in knownLayouts, not new code.
type Layout struct {
	ID     string   // "h3vr-a-upright", "ambix", or "fuma", for stating a layout by hand
	Format string   // FormatA (capsules), FormatAmbiX or FormatFuMa (B-format)
	Tracks []string // what each channel holds, in channel order (e.g. FLU FRD BLD BRU or W Y Z X)
	Mic    string   // mic position: "Upright" (required for A-format; optional for B-format)
	From   string   // where it came from: "bext and iXML", "bext", "stated by hand"
}

// The formats a layout can declare.
const (
	FormatA     = "A-format"
	FormatAmbiX = "AmbiX"
	FormatFuMa  = "FuMa"
)

// knownLayouts are the layouts ambix knows, by the name used to state one by
// hand. Unexported, so no caller can change it; LayoutByID hands out copies.
// Only h3vr-a-upright has been verified against a real Zoom H3-VR recording;
// ambix and fuma implement the published SN3D/FuMa specs and are verified on
// synthetic and converted audio, not yet on a real H3-VR B-format file
// (docs/GOTCHAS.md, "Not verified").
var knownLayouts = []Layout{
	{ID: "h3vr-a-upright", Format: FormatA, Tracks: []string{"FLU", "FRD", "BLD", "BRU"}, Mic: "Upright"},
	{ID: "ambix", Format: FormatAmbiX, Tracks: []string{"W", "Y", "Z", "X"}},
	{ID: "fuma", Format: FormatFuMa, Tracks: []string{"W", "X", "Y", "Z"}},
}

// capsules are the A-format capsule names in the order AToB takes them.
var capsules = [4]string{"FLU", "FRD", "BLD", "BRU"}

// StateByHand is the sentence every "no usable layout" error ends with.
func StateByHand() string {
	ids := make([]string, len(knownLayouts))
	for i, l := range knownLayouts {
		ids[i] = l.ID
	}
	if len(ids) <= 1 {
		return "state the layout by hand with --layout " + strings.Join(ids, "")
	}
	return "state the layout by hand with --layout " + strings.Join(ids[:len(ids)-1], ", ") + " or " + ids[len(ids)-1]
}

// LayoutByID returns a known layout, marked as stated by hand.
func LayoutByID(id string) (Layout, error) {
	for _, l := range knownLayouts {
		if l.ID == id {
			l.Tracks = slices.Clone(l.Tracks)
			l.From = "stated by hand"
			return l, nil
		}
	}
	return Layout{}, fmt.Errorf("--layout %q is not a layout ambix knows: %s", id, StateByHand())
}

// Layout returns the layout the file declares (GOTCHAS.md 5). It never
// guesses: no track names, track lists that disagree, or no recording mode
// is an error that says how to state the layout by hand.
func (i Info) Layout() (Layout, error) {
	tracks, from, err := i.declaredTracks()
	if err != nil {
		return Layout{}, err
	}
	if len(tracks) != i.Channels || slices.Contains(tracks, "") {
		return Layout{}, fmt.Errorf("the file names %d tracks for %d channels: %s", len(tracks), i.Channels, StateByHand())
	}
	l := Layout{Tracks: tracks, Mic: i.MicPosition, From: from}
	mode := strings.ToLower(i.RecMode)
	switch {
	case mode == "ambisonics a":
		l.Format = FormatA
	case strings.Contains(mode, "ambix"):
		l.Format = FormatAmbiX
	case strings.Contains(mode, "fuma"):
		l.Format = FormatFuMa
	case mode == "":
		return Layout{}, fmt.Errorf("the file names its tracks but not its recording mode (A-format, AmbiX or FuMa): %s",
			StateByHand())
	default:
		return Layout{}, fmt.Errorf("recording mode %q is not one ambix knows: %s", i.RecMode, StateByHand())
	}
	if l.Format == FormatA && l.Mic == "" {
		return Layout{}, fmt.Errorf("the file is A-format but does not say how the mic stood: %s", StateByHand())
	}
	for _, k := range knownLayouts {
		if k.Format != l.Format {
			continue
		}
		if k.Mic != "" && k.Mic != l.Mic {
			continue
		}
		if sameTrackSet(l.Format, k.Tracks, l.Tracks) {
			l.ID = k.ID
		}
	}
	return l, nil
}

// declaredTracks takes the track names from bext and iXML. Both are read and
// must agree: a file that contradicts itself has no trustworthy layout
// (Opus's R0 review, deferred to R1.3).
func (i Info) declaredTracks() ([]string, string, error) {
	b, x := i.BextTracks, i.IXMLTracks
	switch {
	case b != nil && x != nil && !slices.Equal(b, x):
		return nil, "", fmt.Errorf("bext names the tracks %s but iXML names them %s: the file contradicts itself; %s",
			strings.Join(b, " "), strings.Join(x, " "), StateByHand())
	case b != nil && x != nil:
		return slices.Clone(b), "bext and iXML", nil
	case b != nil:
		return slices.Clone(b), "bext", nil
	case x != nil:
		return slices.Clone(x), "iXML", nil
	}
	return nil, "", errors.New("the file names no tracks (cutting a file with ffmpeg drops them, GOTCHAS.md 6): " +
		StateByHand())
}

func sameTrackSet(format string, want, got []string) bool {
	if len(want) != len(got) {
		return false
	}
	if format == FormatAmbiX || format == FormatFuMa {
		_, err := bFormatChannels(format, got)
		return err == nil
	}
	a, b := slices.Sorted(slices.Values(want)), slices.Sorted(slices.Values(got))
	return slices.Equal(a, b)
}

// IsAFormat reports whether the file declares an A-format layout.
func (i Info) IsAFormat() bool {
	l, err := i.Layout()
	return err == nil && l.Format == FormatA
}

// LayoutConflict reports a human-readable warning when an explicitly chosen
// layout contradicts a usable layout declared by the file itself. It returns ""
// when the file declares no usable layout or agrees with chosen.
func (i Info) LayoutConflict(chosen Layout) string {
	declared, err := i.Layout()
	if err != nil {
		return ""
	}
	if declared.Format == chosen.Format &&
		slices.Equal(declared.Tracks, chosen.Tracks) &&
		(chosen.Format != FormatA || declared.Mic == chosen.Mic) {
		return ""
	}
	return fmt.Sprintf("stated layout %s (%s, %s) overrides what the file declares (%s, %s)",
		chosen.ID, chosen.Format, strings.Join(chosen.Tracks, " "),
		declared.Format, strings.Join(declared.Tracks, " "))
}

type bFormatKind uint8

const (
	bKindInvalid bFormatKind = iota // zero value is invalid; never silently produces zeros
	bKindAFormat
	bKindBFormat
)

// bFormatMap converts raw 4-channel frames from A-format or B-format
// (AmbiX SN3D or FuMa) into ambix's internal B-format convention
// (W = 2p, [X, Y, Z] = 2p*u).
// For A-format, ch holds channel indices for [FLU, FRD, BLD, BRU].
// For B-format, ch holds channel indices for [W, X, Y, Z] scaled by wGain and
// xyzGain; spectrogram pressure W/2 uses 0.5*wGain.
type bFormatMap struct {
	kind    bFormatKind
	ch      [4]int
	wGain   float64
	xyzGain float64
}

func invalidBFormatMap(k bFormatKind) {
	panic(fmt.Sprintf("ambi: invalid bFormatMap kind %d", k)) //nolint:forbidigo // invariant guard: zero-value bFormatMap is a bug, never emit silent zeros (Fable R8.4 S7)
}

func (m bFormatMap) toB32(c0, c1, c2, c3 float32) (w, x, y, z float32) {
	switch m.kind {
	case bKindAFormat:
		return AToB(c0, c1, c2, c3)
	case bKindBFormat:
		wg, xg := float32(m.wGain), float32(m.xyzGain)
		return wg * c0, xg * c1, xg * c2, xg * c3
	default:
		invalidBFormatMap(m.kind)
		return 0, 0, 0, 0
	}
}

func (m bFormatMap) toBComplex(c0, c1, c2, c3 complex128) (w, x, y, z complex128) {
	switch m.kind {
	case bKindAFormat:
		w = c0 + c1 + c2 + c3
		x = (c0 + c1 - c2 - c3) * sqrt3
		y = (c0 - c1 + c2 - c3) * sqrt3
		z = (c0 - c1 - c2 + c3) * sqrt3
		return w, x, y, z
	case bKindBFormat:
		wg, xg := complex(m.wGain, 0), complex(m.xyzGain, 0)
		return wg * c0, xg * c1, xg * c2, xg * c3
	default:
		invalidBFormatMap(m.kind)
		return 0, 0, 0, 0
	}
}

// wSpec returns pressure-scaled omni W/2 = p for spectrogram rendering.
func (m bFormatMap) wSpec(raw []float32, base int) float64 {
	switch m.kind {
	case bKindAFormat:
		return 0.5 * (cleanSample32(raw[base+m.ch[0]]) + cleanSample32(raw[base+m.ch[1]]) +
			cleanSample32(raw[base+m.ch[2]]) + cleanSample32(raw[base+m.ch[3]]))
	case bKindBFormat:
		return (0.5 * m.wGain) * cleanSample32(raw[base+m.ch[0]])
	default:
		invalidBFormatMap(m.kind)
		return 0
	}
}

// wInternal returns internal-scaled omni W = 2p (matching toB32 / toBComplex).
func (m bFormatMap) wInternal(raw []float32, base int) float64 {
	switch m.kind {
	case bKindAFormat:
		return cleanSample32(raw[base+m.ch[0]]) + cleanSample32(raw[base+m.ch[1]]) +
			cleanSample32(raw[base+m.ch[2]]) + cleanSample32(raw[base+m.ch[3]])
	case bKindBFormat:
		return m.wGain * cleanSample32(raw[base+m.ch[0]])
	default:
		invalidBFormatMap(m.kind)
		return 0
	}
}

// bFormat resolves a Layout into a validated 4-channel converter. It refuses
// any layout without a checked conversion so analysis never runs on a guess.
func (l Layout) bFormat() (bFormatMap, error) {
	switch l.Format {
	case FormatA:
		if l.Mic != "Upright" {
			return bFormatMap{}, fmt.Errorf("mic position %q: only Upright has a checked conversion (GOTCHAS.md, \"Not verified\")", l.Mic)
		}
		if len(l.Tracks) != 4 {
			return bFormatMap{}, fmt.Errorf("an A-format layout has 4 capsules, this one names %d tracks", len(l.Tracks))
		}
		var ch [4]int
		for k, name := range capsules {
			c := slices.Index(l.Tracks, name)
			if c < 0 {
				return bFormatMap{}, fmt.Errorf("the layout names tracks %s, with no %s capsule: %s",
					strings.Join(l.Tracks, " "), name, StateByHand())
			}
			ch[k] = c
		}
		return bFormatMap{kind: bKindAFormat, ch: ch}, nil
	case FormatAmbiX:
		ch, err := bFormatChannels(FormatAmbiX, l.Tracks)
		if err != nil {
			return bFormatMap{}, err
		}
		return bFormatMap{kind: bKindBFormat, ch: ch, wGain: ambixWGain, xyzGain: bFormatXYZ}, nil
	case FormatFuMa:
		ch, err := bFormatChannels(FormatFuMa, l.Tracks)
		if err != nil {
			return bFormatMap{}, err
		}
		return bFormatMap{kind: bKindBFormat, ch: ch, wGain: fumaWGain, xyzGain: bFormatXYZ}, nil
	default:
		return bFormatMap{}, fmt.Errorf("layout format %q is not one ambix can analyse", l.Format)
	}
}

// bFormatChannels resolves a 4-track B-format track list into channel indices
// for [W, X, Y, Z]. AmbiX accepts W/X/Y/Z or ACN0..ACN3; FuMa accepts W/X/Y/Z.
func bFormatChannels(format string, tracks []string) ([4]int, error) {
	var ch [4]int
	if len(tracks) != 4 {
		return ch, fmt.Errorf("a first-order %s layout has 4 channels, this one names %d tracks: %s",
			format, len(tracks), StateByHand())
	}
	ch = [4]int{-1, -1, -1, -1}
	names := [4]string{"W", "X", "Y", "Z"}
	for i, raw := range tracks {
		comp := normalizeBFormatTrack(format, raw)
		if comp < 0 {
			return [4]int{}, fmt.Errorf("the %s layout names tracks %s; track %q is not a recognised B-format channel: %s",
				format, strings.Join(tracks, " "), raw, StateByHand())
		}
		if ch[comp] >= 0 {
			return [4]int{}, fmt.Errorf("the %s layout names tracks %s, with duplicate %s channel: %s",
				format, strings.Join(tracks, " "), names[comp], StateByHand())
		}
		ch[comp] = i
	}
	for comp, idx := range ch {
		if idx < 0 {
			return [4]int{}, fmt.Errorf("the %s layout names tracks %s, with no %s channel: %s",
				format, strings.Join(tracks, " "), names[comp], StateByHand())
		}
	}
	return ch, nil
}

// normalizeBFormatTrack maps a declared B-format track name to [0=W, 1=X, 2=Y, 3=Z].
func normalizeBFormatTrack(format, raw string) int {
	t := strings.ToUpper(strings.TrimSpace(raw))
	switch t {
	case "W":
		return 0
	case "X":
		return 1
	case "Y":
		return 2
	case "Z":
		return 3
	}
	if format == FormatAmbiX {
		switch t {
		case "ACN0", "ACN 0":
			return 0
		case "ACN1", "ACN 1":
			return 2 // Y
		case "ACN2", "ACN 2":
			return 3 // Z
		case "ACN3", "ACN 3":
			return 1 // X
		}
	}
	return -1
}
