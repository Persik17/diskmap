package ui

import (
	"embed"
	"io/fs"
)

//go:embed static
var assets embed.FS

// staticFS exposes the embedded interface at the root of the server.
func staticFS() fs.FS {
	sub, err := fs.Sub(assets, "static")
	if err != nil {
		// Only reachable if the embed directive and this call disagree,
		// which is a build-time mistake rather than a runtime condition.
		panic("ui: embedded assets missing: " + err.Error())
	}
	return sub
}
