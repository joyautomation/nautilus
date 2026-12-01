//go:build !js

package server

import (
	"context"
	"net/http"
	"time"

	"github.com/joyautomation/nautilus/oplog"
)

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
	if s.grantsLog != nil {
		s.grantsLog.observe(s.unknowns.applied)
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

// oosStartViaLog takes equipment out of service through the replicated log
// (a pair): checked against the leader's engine, then proposed.
func (s *Server) oosStartViaLog(w http.ResponseWriter, r *http.Request, req oosRequest, until time.Time, by string) {
	if s.refuseAlarmBeforeRestore(w) {
		return
	}
	if err := s.alarms.CheckOutOfService(req.Equipment, until, req.Reason); err != nil {
		http.Error(w, err.Error(), alarmErrStatus(err))
		return
	}
	s.oosThroughLog(w, r, oplog.Entry{Kind: oplog.KindOutOfService, ID: req.Equipment, Until: until.UnixMilli(), Reason: req.Reason, By: by})
}

// inServiceViaLog puts equipment back in service through the log.
func (s *Server) inServiceViaLog(w http.ResponseWriter, r *http.Request, req inServiceRequest, by string) {
	if s.refuseAlarmBeforeRestore(w) {
		return
	}
	if err := s.alarms.CheckInService(req.Equipment); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.oosThroughLog(w, r, oplog.Entry{Kind: oplog.KindInService, ID: req.Equipment, By: by})
}

// oosThroughLog proposes an out-of-service or in-service entry, checked
// already against the leader's engine.
func (s *Server) oosThroughLog(w http.ResponseWriter, r *http.Request, e oplog.Entry) {
	if s.refuseAlarmWithoutMajority(w) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), substituteProposeWait)
	defer cancel()
	if _, err := s.proposeFor(ctx, r, e, true, s.alarmLog.node.Propose); err != nil {
		unknownOutcome(w, err)
		return
	}
	s.writeOutOfService(w, e.ID)
}
