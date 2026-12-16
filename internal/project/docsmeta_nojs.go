//go:build !js

package project

import "io/fs"

// introViaSymlink: the introduction must not be, or sit under, a link.
func introViaSymlink(fsys fs.FS, p string) bool { return viaSymlink(fsys, p) }
