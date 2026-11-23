// Package spa embeds the built Nuxt SPA (ADR 0003). `make build` copies
// web/.output/public into dist/; without it the binary embeds a placeholder index,
// so a fresh clone still compiles.
package spa

import (
	"embed"
	"io/fs"
)

//go:embed all:dist placeholder
var files embed.FS

// FS returns the SPA's files, rooted so that index.html is at the top.
func FS() fs.FS {
	dir := "dist"
	if _, err := fs.Stat(files, "dist/index.html"); err != nil {
		dir = "placeholder"
	}
	sub, err := fs.Sub(files, dir)
	if err != nil {
		panic(err) // both directories are embedded, so this cannot happen
	}
	return sub
}
