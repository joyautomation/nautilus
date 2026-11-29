//go:build !js

package server

import "net/http"

// What only a controller wires to the replicated log: the playground
// (GOOS=js) links no oplog, so notes and out-of-service are not served there
// (oplog_js.go).

// observeLogs tells the logs to report what they apply that this server
// proposed, so an "outcome unknown" is resolved on evidence, and an alarm
// lapse is journalled (oplog_unknown.go, alarms_oplog.go).
func (s *Server) observeLogs() {
	if s.subLog != nil {
		s.subLog.observe(s.unknowns.applied)
	}
	if s.alarmLog != nil {
		s.alarmLog.observe(s.unknowns.applied, s.audit.recordBatch)
	}
	if s.notesLog != nil {
		s.notesLog.observe(s.unknowns.applied)
	}
}

func (s *Server) bindSessionLog(sl *SessionLog) {
	sl.bind(s.sessions)
	sl.OnLocal(s.journalLocalSession)
}

func (s *Server) mountNotes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/notes", s.handleNotesList)
	mux.HandleFunc("GET /api/notes/counts", s.handleNotesCounts)
	mux.HandleFunc("GET /api/notes/{id}", s.handleNoteGet)
	mux.Handle("POST /api/notes", s.audited("note.add", noteAddTarget, s.handleNoteAdd))
	mux.Handle("POST /api/notes/{id}/revise", s.audited("note.revise", noteChangeTarget, s.handleNoteRevise))
	mux.Handle("POST /api/notes/{id}/retract", s.audited("note.retract", noteChangeTarget, s.handleNoteRetract))
}

func (s *Server) mountOutOfService(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/alarms/out-of-service", s.handleOutOfServiceList)
	mux.Handle("POST /api/alarms/out-of-service", s.audited("alarm.out-of-service", oosTarget, s.handleOutOfService))
	mux.Handle("POST /api/alarms/in-service", s.audited("alarm.in-service", inServiceTarget, s.handleInService))
}
