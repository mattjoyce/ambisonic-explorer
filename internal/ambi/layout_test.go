package ambi

import (
	"strings"
	"testing"
)

func TestDeclaredLayout(t *testing.T) {
	t.Parallel()
	h3 := []string{"FLU", "FRD", "BLD", "BRU"}
	base := Info{Channels: 4, BextTracks: h3, IXMLTracks: h3, RecMode: "Ambisonics A", MicPosition: "Upright"}
	with := func(f func(*Info)) Info { i := base; f(&i); return i }
	cases := []struct {
		name    string
		info    Info
		want    string // "ID format from" when it works
		mention string // in the error when it does not
	}{
		{"both agree", base, "h3vr-a-upright A-format bext and iXML", ""},
		{"bext only", with(func(i *Info) { i.IXMLTracks = nil }), "h3vr-a-upright A-format bext", ""},
		{"iXML only", with(func(i *Info) { i.BextTracks = nil }), "h3vr-a-upright A-format iXML", ""},
		{"swapped, both agree", with(func(i *Info) {
			i.BextTracks = []string{"FRD", "FLU", "BLD", "BRU"}
			i.IXMLTracks = i.BextTracks
		}), "h3vr-a-upright A-format bext and iXML", ""},
		{"AmbiX is recognised", with(func(i *Info) {
			i.BextTracks, i.IXMLTracks, i.RecMode = []string{"W", "Y", "Z", "X"}, nil, "Ambisonics AmbiX"
		}), "ambix AmbiX bext", ""},
		{"AmbiX ACN tracks with no mic pos", with(func(i *Info) {
			i.BextTracks, i.IXMLTracks, i.RecMode, i.MicPosition = []string{"ACN0", "ACN1", "ACN2", "ACN3"}, nil, "Ambisonics AmbiX", ""
		}), "ambix AmbiX bext", ""},
		{"FuMa is recognised", with(func(i *Info) {
			i.BextTracks, i.IXMLTracks, i.RecMode = []string{"W", "X", "Y", "Z"}, nil, "Ambisonics FuMa"
		}), "fuma FuMa bext", ""},
		{"the sources disagree", with(func(i *Info) { i.IXMLTracks = []string{"FRD", "FLU", "BLD", "BRU"} }),
			"", "contradicts itself"},
		{"no track names", with(func(i *Info) { i.BextTracks, i.IXMLTracks = nil, nil }), "", "names no tracks"},
		{"no mode", with(func(i *Info) { i.RecMode = "" }), "", "not its recording mode"},
		{"unknown mode", with(func(i *Info) { i.RecMode = "Binaural" }), "", `"Binaural"`},
		{"no mic position", with(func(i *Info) { i.MicPosition = "" }), "", "how the mic stood"},
		{"tracks and channels differ", with(func(i *Info) { i.Channels = 2 }), "", "4 tracks for 2 channels"},
		{"an unnamed track", with(func(i *Info) { i.BextTracks, i.IXMLTracks = []string{"FLU", "", "BLD", "BRU"}, nil }),
			"", "tracks for 4 channels"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			l, err := c.info.Layout()
			if c.mention != "" {
				if err == nil || !strings.Contains(err.Error(), c.mention) || !strings.Contains(err.Error(), "--layout") {
					t.Errorf("want an error mentioning %q and --layout, got %v", c.mention, err)
				}
				return
			}
			if got := l.ID + " " + l.Format + " " + l.From; err != nil || got != c.want {
				t.Errorf("got %q (%v), want %q", got, err, c.want)
			}
		})
	}
}

func TestLayoutByID(t *testing.T) {
	t.Parallel()
	l, err := LayoutByID("h3vr-a-upright")
	if err != nil || l.From != "stated by hand" || strings.Join(l.Tracks, " ") != "FLU FRD BLD BRU" {
		t.Errorf("%+v, %v", l, err)
	}
	l.Tracks[0] = "BRU" // a copy: the table must not change
	if again, _ := LayoutByID("h3vr-a-upright"); again.Tracks[0] != "FLU" {
		t.Error("LayoutByID handed out the table's own slice")
	}
	ambix, err := LayoutByID("ambix")
	if err != nil || ambix.Format != FormatAmbiX || strings.Join(ambix.Tracks, " ") != "W Y Z X" {
		t.Errorf("ambix layout: %+v, %v", ambix, err)
	}
	fuma, err := LayoutByID("fuma")
	if err != nil || fuma.Format != FormatFuMa || strings.Join(fuma.Tracks, " ") != "W X Y Z" {
		t.Errorf("fuma layout: %+v, %v", fuma, err)
	}
	if _, err := LayoutByID("h3vr"); err == nil ||
		!strings.Contains(err.Error(), "h3vr-a-upright") ||
		!strings.Contains(err.Error(), "ambix") ||
		!strings.Contains(err.Error(), "fuma") {
		t.Errorf("want the known layouts listed, got %v", err)
	}
}
