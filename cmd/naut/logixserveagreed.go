package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// serveAgreed is facade.ProgramPlane.Agreed for the program file prog of the
// project in dir, on the controller the manifest names: the file's text when
// logix-pulled.json says the controller held that very file, with the time
// the controller was read for that record (logixreadmark.go; a record with
// no mark, as an import from a file or a git checkout leaves, is not ok). A pull and an import leave the project the file they made
// of the controller (the record's Files); a deploy from elsewhere sends the
// project's own (its Project). Anything else (no record, another
// controller's, a file edited since) is not ok, and serve keeps what it
// knows.
func serveAgreed(dir, prog, controller string) func() (string, time.Time, bool) {
	return func() (string, time.Time, bool) {
		raw, err := os.ReadFile(filepath.Join(dir, pullRecordName))
		if err != nil {
			return "", time.Time{}, false
		}
		var rec pullRecord
		if json.Unmarshal(raw, &rec) != nil || controller != "" && rec.Controller != "" && !strings.EqualFold(rec.Controller, controller) {
			return "", time.Time{}, false
		}
		read, ok := readAt(dir, raw)
		if !ok {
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
		return string(b), read, true
	}
}
