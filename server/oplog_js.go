//go:build js

package server

import (
	"net/http"
	"time"

	"github.com/joyautomation/nautilus/audit"
)

// The playground keeps notes, substitutes, alarm intent and sessions local:
// none of it is replicated through the operator log, so cmd/naut-wasm links
// no oplog (#1458 wasm diet). These are the names the shared server code
// refers to; the real types and routes are in the !js files (oplog_mount.go,
// notes.go, alarms_oplog.go, substitutes_oplog.go, sessionlog.go).
type (
	NotesLog      struct{}
	SubstituteLog struct{}
	AlarmLog      struct{}
	SessionLog    struct{}
	GrantsLog     struct{}
	unknowns      struct{}
)

func newUnknowns(func(audit.Entry)) *unknowns { return &unknowns{} }

func (s *Server) observeLogs()               {}
func (s *Server) bindSessionLog(*SessionLog) {}
func (s *Server) mountNotes(*http.ServeMux)  {}

func (*AlarmLog) LinkSpent(string) bool { return false }

// The through-log paths run only when a log is attached, which the
// playground never does.
func (s *Server) startThroughLog(http.ResponseWriter, *http.Request, string, any, time.Duration, bool, string) {
}
func (s *Server) stopThroughLog(http.ResponseWriter, *http.Request, uint64)  {}
func (s *Server) ackThroughLog(http.ResponseWriter, *http.Request, []uint64) {}
func (s *Server) alarmAckThroughLog(http.ResponseWriter, *http.Request, []string, map[string]string, string, string) {
}
func (s *Server) alarmAckThroughLogAs(http.ResponseWriter, *http.Request, []string, map[string]string, string, string, bool, []string, string) {
}
func (s *Server) shelveThroughLog(http.ResponseWriter, *http.Request, string, time.Time, string, string) {
}

// A playground has no replicated log: out of service applies to the local
// alarm engine (outofservice.go), and these never run.
func (s *Server) oosStartViaLog(http.ResponseWriter, *http.Request, oosRequest, time.Time, string) {}
func (s *Server) inServiceViaLog(http.ResponseWriter, *http.Request, inServiceRequest, string)     {}

// owedEntries is empty here: no log, so nothing is journalled apart from it.
type owedEntries struct{}

func (s *Server) recordLater(audit.Entry) {}
func (s *Server) waitOwedJournal()        {}

const liveSaveWait = 0

func (s *Server) flushLiveGrants(time.Duration) {}
