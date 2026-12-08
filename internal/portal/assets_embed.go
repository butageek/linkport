//go:build embed_portal

package portal

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var embeddedDist embed.FS

func portalAssets() fs.FS {
	sub, err := fs.Sub(embeddedDist, "dist")
	if err != nil {
		return nil
	}
	return sub
}

const isDevBuild = false
