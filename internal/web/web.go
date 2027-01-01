// Package web embeds ambix's offline-capable browser viewer and its vendored
// Three.js r128 assets. Nothing in this package fetches from the internet.
package web

import (
	"embed"
	"io/fs"
)

//go:embed index.html r7_helpers.js player.js live.js app.js help.js vendor/three.min.js vendor/OrbitControls.js
var assets embed.FS

// FS returns the embedded static web filesystem rooted at /.
func FS() fs.FS {
	return assets
}
