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
	ID     string   // "h3vr-a-upright", for stating a layout by hand
	Format string   // FormatA (capsules), FormatAmbiX or FormatFuMa (B-format)
	Tracks []string // what each channel holds, in channel order: FLU FRD BLD BRU
	Mic    string   // mic position: "Upright"
	From   string   // where it came from: "bext and iXML", "bext", "stated by hand"
}

// The formats a layout can declare.
const (
	FormatA     = "A-format"
	FormatAmbiX = "AmbiX"
	FormatFuMa  = "FuMa"
)

// knownLayouts are the layouts ambix knows, by the name used to state one by
// hand. Only the H3-VR's A-format, mic upright, has a conversion that has
// been checked (GOTCHAS.md, "Not verified"). Unexported, so no caller can
// change it; LayoutByID hands out copies.
var knownLayouts = []Layout{
	{ID: "h3vr-a-upright", Format: FormatA, Tracks: []string{"FLU", "FRD", "BLD", "BRU"}, Mic: "Upright"},
}

// capsules are the A-format capsule names in the order AToB takes them.
var capsules = [4]string{"FLU", "FRD", "BLD", "BRU"}

// StateByHand is the sentence every "no usable layout" error ends with.
func StateByHand() string {
	ids := make([]string, len(knownLayouts))
	for i, l := range knownLayouts {
		ids[i] = l.ID
	}
	return "state the layout by hand with --layout " + strings.Join(ids, " or ")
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
		if k.Format == l.Format && k.Mic == l.Mic && sameSet(k.Tracks, l.Tracks) {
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

func sameSet(a, b []string) bool {
	a, b = slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b))
	return slices.Equal(a, b)
}

// IsAFormat reports whether the file declares an A-format layout.
func (i Info) IsAFormat() bool {
	l, err := i.Layout()
	return err == nil && l.Format == FormatA
}

// capsuleChannels returns, for FLU, FRD, BLD and BRU in turn, the channel
// that holds it. It refuses any layout without a checked conversion, so the
// analysis never runs on a guess.
func (l Layout) capsuleChannels() ([4]int, error) {
	var ch [4]int
	switch {
	case l.Format == FormatAmbiX || l.Format == FormatFuMa:
		return ch, fmt.Errorf("the file is %s (B-format): reading B-format is card R8, not built yet", l.Format)
	case l.Format != FormatA:
		return ch, fmt.Errorf("layout format %q is not one ambix can analyse", l.Format)
	case l.Mic != "Upright":
		return ch, fmt.Errorf("mic position %q: only Upright has a checked conversion (GOTCHAS.md, \"Not verified\")", l.Mic)
	case len(l.Tracks) != 4:
		return ch, fmt.Errorf("an A-format layout has 4 capsules, this one names %d tracks", len(l.Tracks))
	}
	for k, name := range capsules {
		c := slices.Index(l.Tracks, name)
		if c < 0 {
			return ch, fmt.Errorf("the layout names tracks %s, with no %s capsule: %s",
				strings.Join(l.Tracks, " "), name, StateByHand())
		}
		ch[k] = c
	}
	return ch, nil
}
