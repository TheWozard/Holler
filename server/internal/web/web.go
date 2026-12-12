// Package web embeds the built front end. `just build` copies web/dist into
// ./dist before the Go build; without it, only the placeholder is embedded.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// Dist returns the built front end, rooted at its index.html.
func Dist() fs.FS {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		// "dist" is a fixed, valid path, so this can't happen.
		panic(err)
	}
	return sub
}
