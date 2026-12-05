package web

import (
	"embed"
	"io/fs"
)

// DistFS embeds all built frontend assets under web/dist.
//
//go:embed all:dist
var DistFS embed.FS

// GetDistFS returns a read-only filesystem rooted at dist/.
func GetDistFS() fs.FS {
	sub, err := fs.Sub(DistFS, "dist")
	if err != nil {
		return DistFS
	}
	return sub
}

