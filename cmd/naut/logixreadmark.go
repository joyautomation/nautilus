package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// When the controller was last read for logix-pulled.json, for naut logix
// serve's program view (serveAgreed). The record is committed and a pull
// that finds nothing new leaves it, and the whole project, as it was; a
// time in it would change it at every pull. And a time on disk is no time
// of reading: a git checkout gives an old record a new mtime.
//
// So a pull and a verified deploy leave, beside the deploy marks in the
// user's cache directory (logixsent.go), the sum of the record they left
// and when they read the controller. It says the record's word is that
// recent only while the record is that very one: a record git restored, or
// written by anything else, has another sum and no time. Like the deploy
// marks it is for this user on this machine, and one that cannot be
// written leaves serve on what it knew, so its errors are no pull's.

type readMark struct {
	Record string    `json:"record"`
	Read   time.Time `json:"read"`
}

func readMarkPath(dir string) (string, error) {
	d, err := projectCache(dir, "logix-read")
	return d + ".json", err
}

// markRead notes that the controller was read at read for the record now
// in dir.
func markRead(dir string, read time.Time) {
	raw, err := os.ReadFile(filepath.Join(dir, pullRecordName))
	if err != nil {
		return
	}
	path, err := readMarkPath(dir)
	if err != nil {
		return
	}
	b, err := json.Marshal(readMark{Record: sumOf(raw), Read: read})
	if err != nil {
		return
	}
	if os.MkdirAll(filepath.Dir(path), 0o700) == nil {
		_ = writeUnder(path, b)
	}
}

// readAt is when the controller was read for the record raw, and false
// when no mark is for it.
func readAt(dir string, raw []byte) (time.Time, bool) {
	path, err := readMarkPath(dir)
	if err != nil {
		return time.Time{}, false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return time.Time{}, false
	}
	var m readMark
	if json.Unmarshal(b, &m) != nil || m.Record != sumOf(raw) || m.Read.IsZero() {
		return time.Time{}, false
	}
	return m.Read, true
}
