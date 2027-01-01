package web_test

import (
	"io/fs"
	"strings"
	"testing"

	"github.com/mattjoyce/ambisonic-explorer/internal/web"
)

func TestEmbeddedAssetsExistAndHaveNoExternalURLs(t *testing.T) {
	t.Parallel()
	fsys := web.FS()
	for _, name := range []string{"index.html", "r7_helpers.js", "player.js", "live.js", "app.js", "help.js", "vendor/three.min.js", "vendor/OrbitControls.js"} {
		b, err := fs.ReadFile(fsys, name)
		if err != nil {
			t.Fatalf("missing embedded asset %s: %v", name, err)
		}
		if len(b) == 0 {
			t.Fatalf("embedded asset %s is empty", name)
		}
	}

	// No CDN or Google Fonts links allowed in our HTML or JS (GOTCHAS.md 25, R5.4).
	for _, name := range []string{"index.html", "r7_helpers.js", "player.js", "live.js", "app.js", "help.js"} {
		b, err := fs.ReadFile(fsys, name)
		if err != nil {
			t.Fatal(err)
		}
		src := string(b)
		for _, forbidden := range []string{"https://", "http://", "fonts.googleapis.com", "cdnjs.cloudflare.com", "cdn.jsdelivr.net"} {
			if strings.Contains(src, forbidden) {
				t.Errorf("%s contains external URL %q", name, forbidden)
			}
		}
	}

	htmlBytes, err := fs.ReadFile(fsys, "index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(htmlBytes)
	// Honest label must always be present (SPEC.md section 8).
	if !strings.Contains(html, "Direction is measured. Distance is not.") {
		t.Errorf("index.html missing honest label")
	}
	// Required live controls (R5.4 + R6.1-R6.4).
	for _, id := range []string{
		`id="win"`, `id="flo"`, `id="fhi"`, `id="minLvl"`, `id="minSnr"`, `id="minDir"`,
		`id="audOmni"`, `id="audStereoW"`, `id="audStereoN"`, `id="audBeam"`,
		`id="audPattern"`, `id="audHp"`, `id="audMatchPitch"`, `id="audGainAuto"`, `id="audGain"`,
		`value="0.5"`, `value="1"`, `value="2"`, `value="4"`, `value="16"`, `value="60"`,
	} {
		if !strings.Contains(html, id) {
			t.Errorf("index.html missing control %s", id)
		}
	}
}
