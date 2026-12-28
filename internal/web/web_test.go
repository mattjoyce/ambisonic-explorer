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
	for _, name := range []string{"index.html", "app.js", "vendor/three.min.js", "vendor/OrbitControls.js"} {
		b, err := fs.ReadFile(fsys, name)
		if err != nil {
			t.Fatalf("missing embedded asset %s: %v", name, err)
		}
		if len(b) == 0 {
			t.Fatalf("embedded asset %s is empty", name)
		}
	}

	htmlBytes, err := fs.ReadFile(fsys, "index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(htmlBytes)
	// No CDN or Google Fonts links allowed (GOTCHAS.md 25, R5.4).
	for _, forbidden := range []string{"https://", "http://", "fonts.googleapis.com", "cdnjs.cloudflare.com", "cdn.jsdelivr.net"} {
		if strings.Contains(html, forbidden) {
			t.Errorf("index.html contains external URL %q", forbidden)
		}
	}
	// Honest label must always be present (SPEC.md section 8).
	if !strings.Contains(html, "Direction is measured. Distance is not.") {
		t.Errorf("index.html missing honest label")
	}
	// Required live controls (R5.4).
	for _, id := range []string{`id="win"`, `id="flo"`, `id="fhi"`, `id="minLvl"`, `id="minSnr"`, `id="minDir"`} {
		if !strings.Contains(html, id) {
			t.Errorf("index.html missing control %s", id)
		}
	}
}
