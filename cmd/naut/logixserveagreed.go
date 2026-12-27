package main

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// serveAgreed is facade.ProgramPlane.Agreed for the program file prog of the
// project in dir, on the controller the manifest names: the file's text when
// logix-pulled.json says the controller held that very file, with the time
// the record says it was read (pullRecord.Read; a record without one, as an
// import from a file leaves, is not ok). A pull and an import leave the project the file they made
// of the controller (the record's Files); a deploy from elsewhere sends the
// project's own (its Project). Anything else (no record, another
// controller's, a file edited since) is not ok, and serve keeps what it
// knows.
func serveAgreed(dir, prog, controller string) func() (string, time.Time, bool) {
	return func() (string, time.Time, bool) {
		rec, err := readPullRecord(dir)
		if err != nil || rec == nil || rec.Read.IsZero() || controller != "" && rec.Controller != "" && !strings.EqualFold(rec.Controller, controller) {
			return "", time.Time{}, false
		}
		rel, err := filepath.Rel(dir, prog)
		if err != nil {
			return "", time.Time{}, false
		}
		b, err := os.ReadFile(prog)
		if err != nil {
			return "", time.Time{}, false
		}
		key, sum := filepath.ToSlash(rel), sumOf(b)
		if sum != rec.Files[key] && sum != rec.Project[key] {
			return "", time.Time{}, false
		}
		return string(b), rec.Read, true
	}
}
