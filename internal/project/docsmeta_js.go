//go:build js

package project

import "io/fs"

// introViaSymlink: the playground has no files of its own to link out of.
func introViaSymlink(fs.FS, string) bool { return false }
