//go:build !embed_portal

package portal

import "io/fs"

func portalAssets() fs.FS { return nil }

const isDevBuild = true
