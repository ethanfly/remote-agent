package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var raw embed.FS

// DistFS returns the embedded production PWA bundle (web/dist).
func DistFS() (fs.FS, error) {
	return fs.Sub(raw, "dist")
}
