package stproject

import "io/fs"

// ComposeLibraries is Libraries in the playground, which writes to no Logix
// controller: a rung kept as Logix text is refused (composelogix.go).
func ComposeLibraries(fsys fs.FS, override map[string]string) ([]Library, error) {
	return Libraries(fsys, override)
}

// KeptHidden: no library is Kept here.
func KeptHidden([]Library, []ProgramFile) error { return nil }
