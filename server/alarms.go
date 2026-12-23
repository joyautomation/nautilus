package server

// The alarm API: the active list, the journal, and the three operator
// verbs. Five routes, all GET/POST, registered beside /api/drivers.
//
//	GET  /api/alarms                    active + unack-RTN + shelved, plus the summary
//	GET  /api/alarms/journal?from&to&…  the append-only event log
//	POST /api/alarms/ack       {"ids":[…]|{"all":true}, "by":"operator1", "occurrences":{id: occ}}
//	POST /api/alarms/shelve    {"id":…, "until"|"seconds":…, "by":…}
//	POST /api/alarms/unshelve  {"id":…, "by":…}
//
// Reads follow the Host rule of every other read (GuardHost); writes go through authorizeWrite
// unchanged — same Bearer/X-Nautilus-Token rules, same same-origin base
// layer, same proxyStandby forwarding as a tag write, because an ack made
// against a standby has to reach the replica that is actually scanning.
//
// `by` is the name the alarm journal records. A request that acts as a
// user (a browser sign-in, a personal access token) is recorded as that
// user, whatever `by` it sends (recordBy, #708): that name is authenticated.
// Under a token (NAUTILUS_TOKEN, a service token) or no auth: block, `by` is
// what the client typed (an HMI kiosk on a service token names its
// operator), an AUDIT STRING the server does not authenticate; the audit
// journal names the principal beside it either way.
//
// With no engine configured every route answers 404, which is the answer
// the HMI kit's AlarmClient is written against: it flips `supported` to
// false and renders nothing, rather than showing an empty alarm list that
// looks like a quiet plant.

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/joyautomation/nautilus/alarm"
	"github.com/joyautomation/nautilus/auth"
	"github.com/joyautomation/nautilus/lang/ir"
)

// noAlarms is the 404 body. It names the manifest key, because "404" on a
// route the HMI just asked for is otherwise indistinguishable from a
// version mismatch.
const noAlarms = "this controller has no alarm engine (add an `alarms:` section to nautilus.yaml)"

// alarmsOK answers the request with 404 unless an engine is configured.
func (s *Server) alarmsOK(w http.ResponseWriter) bool {
	if s.alarms == nil {
		http.Error(w, noAlarms, http.StatusNotFound)
		return false
	}
	return true
}

// alarmsResponse is GET /api/alarms.
type alarmsResponse struct {
	TS      int64          `json:"ts"`
	Summary alarm.Summary  `json:"summary"`
	Alarms  []alarm.Record `json:"alarms"`
	// Equipment, with ?suppressed=1, names every piece of equipment the
	// alarms belong to (not the controller's own), so an HMI can offer to
	// take one out of service while all its alarms are quiet.
	Equipment []string `json:"equipment,omitempty"`
	// Flood is the alarm flood in progress, with its first alarms and
	// the equipment they came from; absent when there is none (#1249).
	Flood *alarm.Flood `json:"flood,omitempty"`
}

func (s *Server) handleAlarms(w http.ResponseWriter, r *http.Request) {
	if !s.alarmsOK(w) {
		return
	}
	list := s.activeAlarms()
	if list == nil {
		list = []alarm.Record{}
	}
	// ?suppressed=1 adds the alarms that are suppressed, each with its kind,
	// reason, who and until, so an HMI can show what is hidden and why
	// (out of service, #715). Without it the list is as it always was.
	var equipment []string
	if r.URL.Query().Get("suppressed") == "1" {
		// One snapshot of every alarm, so none is listed twice when its
		// state changes between two reads.
		listed := map[string]bool{}
		for _, rec := range list {
			listed[rec.ID] = true
		}
		seen := map[string]bool{}
		for _, rec := range s.alarms.Records() {
			if rec.State == alarm.Suppressed && !listed[rec.ID] {
				list = append(list, rec)
			}
			if k := ir.NameKey(rec.Equipment); rec.Equipment != "" && !seen[k] && !strings.HasPrefix(rec.Tag, "__nautilus.") && !strings.HasPrefix(rec.ID, "nautilus.") {
				seen[k] = true
				equipment = append(equipment, rec.Equipment)
			}
		}
		sort.Strings(equipment)
	}
	writeJSON(w, http.StatusOK, alarmsResponse{
		TS:        time.Now().UnixMilli(),
		Summary:   *s.alarmSummary(),
		Alarms:    list,
		Equipment: equipment,
		Flood:     s.alarms.Flood(),
	})
}

// journalResponse is GET /api/alarms/journal. Truncated says more events
// match than the page holds, so a journal page can offer "narrow the range"
// instead of silently showing a window that isn't the whole story.
type journalResponse struct {
	Events    []alarm.Event `json:"events"`
	Truncated bool          `json:"truncated"`
}

// defaultJournalSpan is how far back a journal query with no `from` looks.
// A day is what an operator means by "what happened".
const defaultJournalSpan = 24 * time.Hour

func (s *Server) handleAlarmJournal(w http.ResponseWriter, r *http.Request) {
	if !s.alarmsOK(w) {
		return
	}
	q := r.URL.Query()
	now := time.Now()
	to, err := parseTime(q.Get("to"), now)
	if err != nil {
		http.Error(w, "to: "+err.Error(), http.StatusBadRequest)
		return
	}
	from, err := parseTime(q.Get("from"), to.Add(-defaultJournalSpan))
	if err != nil {
		http.Error(w, "from: "+err.Error(), http.StatusBadRequest)
		return
	}
	limit := 0
	if v := q.Get("limit"); v != "" {
		if limit, err = strconv.Atoi(v); err != nil || limit < 0 {
			http.Error(w, "limit: want a non-negative integer", http.StatusBadRequest)
			return
		}
	}
	f := alarm.Filter{
		Sites:      csv(q.Get("site")),
		Priorities: csv(q.Get("priority")),
		IDs:        csv(q.Get("id")),
		Kinds:      csv(q.Get("kind")),
	}
	if len(f.Kinds) == 0 {
		// A notify row (#715) is not a state change, and an HMI that
		// predates it keys its journal rows on ts:id:kind and labels them
		// by kind: several notifications in one millisecond would collide.
		// It is shown only to a client that asks for it (kind=notify), and
		// so are the detection rows (#1249: chatter, flood), for the same
		// reason.
		f.ExceptKinds = []string{alarm.KindNotify, alarm.KindChatter, alarm.KindChatterEnd, alarm.KindFlood, alarm.KindFloodEnd, alarm.KindTuned}
	}
	if limit <= 0 {
		limit = alarm.DefaultQueryLimit
	}
	events, truncated, err := s.journalPage(from, to, f, limit, csv(q.Get("state")), q.Get("q"))
	if err != nil {
		http.Error(w, "journal: "+err.Error(), http.StatusBadGateway)
		return
	}
	if events == nil {
		events = []alarm.Event{}
	}
	writeJSON(w, http.StatusOK, journalResponse{Events: events, Truncated: truncated})
}

// maxJournalScan caps the raw journal rows one GET /api/alarms/journal may
// read while looking for a page of state=/q= matches. The journal GET is a
// read, so it is unauthenticated, and a selective filter over a long range
// would otherwise walk the whole journal: the file journal re-reads its
// whole file on every pass, and Postgres ships each pass's rows across the
// wire. Past the cap the page is what was found and truncated is true:
// narrow the range or filter by site/priority/id/kind (which the journal
// applies itself) to see further.
const maxJournalScan = 100_000

// journalPage answers one journal page: the newest `limit` events that
// match every filter, and whether more may exist in the range.
//
// state= and q= are applied here rather than in alarm.Filter: a state is a
// property of the event's OUTCOME and a text search is a UI affordance, and
// neither belongs in an interface three journal implementations (ring,
// file, Postgres) each have to reimplement. So the journal's own limit
// would cut BEFORE they apply, and a filtered page would come back short
// with more matches behind it. Instead the journal is asked for one more
// event than the page holds, filtered, and asked again for twice as many
// while the filters leave the page short and the journal had more to give,
// up to maxJournalScan rows in one pass (under 3×maxJournalScan read over
// the whole request, since each pass re-reads from the newest event).
//
// truncated is true when a matching event exists beyond the page, or when
// the scan stopped at maxJournalScan with rows still unread (so matches may
// exist beyond it). It is false only when the journal ran out.
//
// A journal that returns fewer rows than it was asked for is read as
// exhausted. A MultiJournal that fails over from its durable sink to the
// ring between two passes can therefore end the loop on the ring's shorter
// answer and give a short page with truncated false; the next request
// (against whichever journal is then answering) is consistent again.
func (s *Server) journalPage(from, to time.Time, f alarm.Filter, limit int, states []string, text string) ([]alarm.Event, bool, error) {
	n := min(limit, maxJournalScan-1) + 1
	for {
		f.Limit = n
		raw, err := s.alarms.Journal(from, to, f)
		if err != nil {
			return nil, false, err
		}
		got := len(raw)
		events := filterEvents(raw, states, text, f.ExceptKinds)
		if len(events) > limit {
			return events[:limit], true, nil
		}
		if got < n {
			// The journal returned everything in the range: what passed
			// the filters is all there is.
			return events, false, nil
		}
		if n >= maxJournalScan {
			// Rows remain unread past the cap; matches may be among them.
			return events, true, nil
		}
		n = min(n*2, maxJournalScan)
	}
}

// filterEvents applies the two filters the Journal interface deliberately
// does not carry.
//
// except drops kinds again after the journal has: ExceptKinds is newer
// than the Journal interface, and a journal written outside nautilus may
// not honour it, which would hand an old HMI notify rows it cannot key.
func filterEvents(events []alarm.Event, states []string, text string, except []string) []alarm.Event {
	if len(states) == 0 && text == "" && len(except) == 0 {
		return events
	}
	text = strings.ToLower(text)
	out := events[:0]
	for _, e := range events {
		if slices.Contains(except, e.Kind) {
			continue
		}
		if len(states) > 0 && !containsFold(states, e.State) {
			continue
		}
		if text != "" &&
			!strings.Contains(strings.ToLower(e.Name), text) &&
			!strings.Contains(strings.ToLower(e.ID), text) {
			continue
		}
		out = append(out, e)
	}
	return out
}

func containsFold(set []string, v string) bool {
	for _, s := range set {
		if strings.EqualFold(s, v) {
			return true
		}
	}
	return false
}

// ackRequest is POST /api/alarms/ack. Either a list of ids, or all: true —
// the "acknowledge everything" button, which is a real thing operators do
// and deserves to be one request rather than two thousand.
//
// Occurrences (#715, optional) names, for some of the ids, the occurrence
// the person saw (Record.Occurrence): an alarm that is on another one now
// (it returned to normal and activated again since) is refused, 409, and
// nothing is acknowledged. An id it does not name is acked on whatever
// occurrence it is on, as before. Ignored with all: true.
type ackRequest struct {
	IDs         []string          `json:"ids"`
	All         bool              `json:"all"`
	By          string            `json:"by"`
	Occurrences map[string]string `json:"occurrences,omitempty"`
}

// everything reports an acknowledge-all: {"all": true}, or ids ["*"] (the
// spelling Engine.Ack and the HMI's Ack All use).
func (r ackRequest) everything() bool {
	return r.All || (len(r.IDs) == 1 && r.IDs[0] == "*")
}

// ackAnswer is the answer to POST /api/alarms/ack: how many changed, and
// which (the journal records them for an acknowledge-all).
type ackAnswer struct {
	Acked int      `json:"acked"`
	IDs   []string `json:"ids"`
	// Skipped names the unacknowledged alarms an acknowledge-all left alone
	// because the person may not acknowledge them (another area's), and
	// SkippedWhy says why in one line. Empty when nothing was skipped.
	Skipped    []string `json:"skipped,omitempty"`
	SkippedWhy string   `json:"skippedWhy,omitempty"`
}

func (s *Server) handleAlarmAck(w http.ResponseWriter, r *http.Request) {
	if code, msg := s.authorizeWrite(r); code != 0 {
		http.Error(w, msg, code)
		return
	}
	if !s.alarmsOK(w) {
		return
	}
	var req ackRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `expected {"ids": [...], "by": "..."} or {"all": true, "by": "..."}`, http.StatusBadRequest)
		return
	}
	ids := req.IDs
	// The HMI's Ack All sends ids ["*"]: the same request as {"all": true},
	// needing ack on the whole controller, not on an alarm named "*".
	var skipped []string
	scoped := false
	var skippedWhy string
	if req.everything() {
		ids = nil // nil means everything, per Engine.Ack
		if code, msg := s.authorize(r, PermAck, auth.All); code != 0 {
			// Not allowed on the whole controller. A person who may ack
			// some areas acks the alarms of those and no others (Ack All
			// is not refused outright); one who may ack none is refused.
			if code != http.StatusForbidden {
				http.Error(w, msg, code)
				return
			}
			var may []string
			for _, rec := range s.alarms.Records() {
				if c, why := s.authorize(r, PermAck, rec.Tag); c == 0 {
					may = append(may, rec.ID)
				} else if rec.State == alarm.UnackActive || rec.State == alarm.UnackRTN {
					skipped = append(skipped, rec.ID)
					skippedWhy = why
				}
			}
			if len(may) == 0 {
				http.Error(w, msg, code)
				return
			}
			ids, scoped = may, true
		}
	} else if len(ids) == 0 {
		http.Error(w, `ack needs "ids" or "all": true — an empty ids list would silently ack nothing`,
			http.StatusBadRequest)
		return
	}
	for _, id := range ids {
		if code, msg := s.authorize(r, PermAck, s.alarmTag(id)); code != 0 {
			http.Error(w, msg, code)
			return
		}
	}
	if scoped {
		// Every alarm named is one the person may ack; the occurrences a
		// client named are for the explicit form, not this one.
		req.Occurrences = nil
	}
	// Not with a "*" among the ids: it names no alarm there and is refused,
	// but left alone in the list it would mean every alarm.
	if !req.everything() && !slices.Contains(ids, "*") && !mutServer("beside_ack_unfiltered") {
		// An alarm that is only shown has nothing to acknowledge, as one
		// with ack-required: false: it changes nothing, and it never
		// reaches the engine or a pair's log, which do not know it.
		n := len(ids)
		ids = slices.DeleteFunc(slices.Clone(ids), func(id string) bool { _, ok := s.shownOnly(id); return ok })
		if n > 0 && len(ids) == 0 {
			// Answered here: an empty list means every alarm below.
			writeJSON(w, http.StatusOK, ackAnswer{IDs: []string{}})
			return
		}
	}
	if s.alarmLog != nil {
		s.alarmAckThroughLogAs(w, r, ids, req.Occurrences, s.recordBy(r, req.By), "", scoped, skipped, skippedWhy)
		return
	}
	acked, err := s.alarms.AckIDsAt(ids, req.Occurrences, s.recordBy(r, req.By))
	if err != nil {
		http.Error(w, err.Error(), alarmErrStatus(err))
		return
	}
	writeJSON(w, http.StatusOK, ackAnswer{Acked: len(acked), IDs: acked, Skipped: skipped, SkippedWhy: skippedWhy})
}

// shelveRequest is POST /api/alarms/shelve. Until is an RFC3339 timestamp
// or epoch milliseconds; Seconds is the duration-picker form ("shelve for
// 30m"), resolved against the server's clock. One or the other.
type shelveRequest struct {
	ID      string  `json:"id"`
	Until   string  `json:"until"`
	Seconds float64 `json:"seconds"`
	By      string  `json:"by"`
	// Reason is one line saying why (on the journal's shelve row and in the
	// audit entry, on a pair too). Via is how the shelve was reached (audit
	// entry only): "chatter" is the one-click fix on a chattering alarm's
	// badge (#1249), which must say why. Both are optional otherwise.
	Reason string `json:"reason"`
	Via    string `json:"via"`
}

// shelveReasonMax is the longest shelve reason, in characters.
const shelveReasonMax = 200

// checkShelveWhy says what is wrong with a shelve's reason and via, or "".
func checkShelveWhy(req shelveRequest) string {
	reason := strings.TrimSpace(req.Reason)
	switch req.Via {
	case "", "chatter":
	default:
		return `via: "` + capText(req.Via, byMax) + `" is not one of: chatter`
	}
	// One printable line: no breaks, controls (an escape sequence would ride
	// into a terminal view of the audit log) or invisible-only text.
	visible := false
	for _, c := range reason {
		if unicode.IsControl(c) || c == '\u2028' || c == '\u2029' {
			return "reason: one line of text, no line breaks or control characters"
		}
		if !unicode.IsSpace(c) && !unicode.Is(unicode.Cf, c) {
			visible = true
		}
	}
	if reason != "" && !visible {
		return "reason: say it in words, not invisible characters"
	}
	if utf8.RuneCountInString(reason) > shelveReasonMax {
		return "reason: at most 200 characters"
	}
	if req.Via == "chatter" && reason == "" {
		return `reason: shelving a chattering alarm needs a one-line reason (say what you saw or will do)`
	}
	return ""
}

func (s *Server) handleAlarmShelve(w http.ResponseWriter, r *http.Request) {
	if code, msg := s.authorizeWrite(r); code != 0 {
		http.Error(w, msg, code)
		return
	}
	if !s.alarmsOK(w) {
		return
	}
	var req shelveRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ID == "" {
		http.Error(w, `expected {"id": "...", "until"|"seconds": ..., "by": "..."}`, http.StatusBadRequest)
		return
	}
	if code, msg := s.authorize(r, PermShelve, s.alarmTag(req.ID)); code != 0 {
		http.Error(w, msg, code)
		return
	}
	if why := checkShelveWhy(req); why != "" {
		http.Error(w, why, http.StatusBadRequest)
		return
	}
	var until time.Time
	switch {
	case req.Until != "":
		t, err := parseTime(req.Until, time.Time{})
		if err != nil {
			http.Error(w, "until: "+err.Error(), http.StatusBadRequest)
			return
		}
		until = t
	case req.Seconds > 0:
		until = time.Now().Add(time.Duration(req.Seconds * float64(time.Second)))
	default:
		http.Error(w, `shelve needs "until" (RFC3339 or epoch ms) or "seconds" — there is no permanent shelf`,
			http.StatusBadRequest)
		return
	}
	if _, ok := s.shownOnly(req.ID); ok {
		http.Error(w, s.beside.CheckShelve(req.ID, until).Error(), http.StatusBadRequest)
		return
	}
	if s.alarmLog != nil {
		s.shelveThroughLog(w, r, req.ID, until, s.recordBy(r, req.By), strings.TrimSpace(req.Reason))
		return
	}
	if err := s.alarms.ShelveWith(req.ID, until, s.recordBy(r, req.By), strings.TrimSpace(req.Reason)); err != nil {
		http.Error(w, err.Error(), alarmErrStatus(err))
		return
	}
	s.writeAlarmRecord(w, req.ID)
}

type unshelveRequest struct {
	ID string `json:"id"`
	By string `json:"by"`
}

func (s *Server) handleAlarmUnshelve(w http.ResponseWriter, r *http.Request) {
	if code, msg := s.authorizeWrite(r); code != 0 {
		http.Error(w, msg, code)
		return
	}
	if !s.alarmsOK(w) {
		return
	}
	var req unshelveRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ID == "" {
		http.Error(w, `expected {"id": "...", "by": "..."}`, http.StatusBadRequest)
		return
	}
	if code, msg := s.authorize(r, PermShelve, s.alarmTag(req.ID)); code != 0 {
		http.Error(w, msg, code)
		return
	}
	if _, ok := s.shownOnly(req.ID); ok {
		http.Error(w, s.beside.CheckUnshelve(req.ID).Error(), http.StatusBadRequest)
		return
	}
	if s.alarmLog != nil {
		s.shelveThroughLog(w, r, req.ID, time.Time{}, s.recordBy(r, req.By), "")
		return
	}
	if err := s.alarms.Unshelve(req.ID, s.recordBy(r, req.By)); err != nil {
		http.Error(w, err.Error(), alarmErrStatus(err))
		return
	}
	s.writeAlarmRecord(w, req.ID)
}

// alarmTag is the tag an alarm watches, the target areas scope its ack
// and shelving by; an id that names no alarm is its own target (refused
// to an area-limited principal; the engine says 404 to the rest). An
// alarm with no tag of the project's, such as the audit journal's system
// alarm, is in no area: only a grant over the whole controller acks it.
func (s *Server) alarmTag(id string) string {
	for _, rec := range s.alarms.Records() {
		if rec.ID == id {
			return rec.Tag
		}
	}
	if rec, ok := s.shownOnly(id); ok {
		return rec.Tag
	}
	return id
}

// alarmErrStatus maps an engine refusal to a status: an id that names no
// alarm is a 404, as it is on ack; anything else (not shelvable, a shelf
// deadline in the past, not shelved) is a request the alarm refused, a 400;
// an ack of an occurrence that has ended is a 409.
func alarmErrStatus(err error) int {
	if errors.Is(err, alarm.ErrNoAlarm) || errors.Is(err, alarm.ErrNoEquipment) {
		return http.StatusNotFound
	}
	if errors.Is(err, alarm.ErrOtherOccurrence) {
		return http.StatusConflict
	}
	return http.StatusBadRequest
}

// writeAlarmRecord answers a shelve/unshelve with the row as it now
// stands, so the caller does not have to refetch the whole list to render
// one changed cell.
func (s *Server) writeAlarmRecord(w http.ResponseWriter, id string) {
	for _, rec := range s.alarms.Records() {
		if rec.ID == id {
			writeJSON(w, http.StatusOK, rec)
			return
		}
	}
	// Unreachable: Shelve/Unshelve already resolved the id.
	http.Error(w, "no alarm "+id, http.StatusNotFound)
}

// alarmSummary is the frame's optional alarms field: counts only, never
// two thousand rows on a 250 ms tick. Nil when no engine is configured, so
// an older HMI and a controller without alarms see exactly the frame they
// saw before.
func (s *Server) alarmSummary() *alarm.Summary {
	if s.alarms == nil {
		return nil
	}
	sum := s.alarms.Summary()
	if s.beside != nil {
		sum = sum.With(s.beside.Summary())
	}
	return &sum
}

// alarmsRev is alarmSummary().Rev without the rest of the pass.
func (s *Server) alarmsRev() uint64 {
	rev := s.alarms.Rev()
	if s.beside != nil && !mutServer("beside_rev_unseen") {
		rev += s.beside.Rev()
	}
	return rev
}

// activeAlarms is the active list: the engine's, and the rows shown beside
// it (Options.AlarmsBeside), in one order.
func (s *Server) activeAlarms() []alarm.Record {
	list := s.alarms.Active()
	if s.beside == nil {
		return list
	}
	more := s.beside.Active()
	if len(more) == 0 {
		return list
	}
	list = append(list, more...)
	alarm.SortRecords(list)
	return list
}

// shownOnly reports whether id is an alarm that is only shown
// (Options.AlarmsBeside), and its record.
func (s *Server) shownOnly(id string) (alarm.Record, bool) {
	if s.beside == nil {
		return alarm.Record{}, false
	}
	return s.beside.Lookup(id)
}

// ── small helpers ──────────────────────────────────────────────────────

// parseTime accepts epoch milliseconds (what every other timestamp in this
// API is) or RFC3339 (what a human types and what JavaScript's toISOString
// emits). Empty returns the fallback.
func parseTime(s string, fallback time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return fallback, nil
	}
	if ms, err := strconv.ParseInt(s, 10, 64); err == nil {
		return time.UnixMilli(ms), nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, errBadTime
	}
	return t, nil
}

// errBadTime is a fixed message rather than time's own, which quotes the
// reference layout at a caller who never wrote it.
var errBadTime = errors.New("want epoch milliseconds or an RFC3339 timestamp")

// csv splits a comma-separated query parameter, dropping blanks — so
// `?site=` means "any site", not "the site named empty string".
func csv(s string) []string {
	if s == "" {
		return nil
	}
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// recordBy is the name an acknowledgement or a shelve is recorded under in
// the alarm journal: a request that acts as a user (a browser sign-in, a
// personal access token) is that user, whatever name the client sent, so a
// signed-in operator cannot record another's name (#708 PR 7b). A token
// (NAUTILUS_TOKEN, a service token) or no credential at all keeps the name
// the client typed, as before: an HMI behind a service token names its
// operator that way. The audit journal names the principal either way, with
// the typed name in detail.by.
func (s *Server) recordBy(r *http.Request, typed string) string {
	if a := s.actorOf(r); a.pr.Kind == auth.KindUser && a.pr.Name != "" {
		return a.pr.Name
	} else if a.pr.Kind == auth.KindOIDC && a.pr.Name != "" {
		// oidc:<name>: never read as the local user of the same name.
		return a.pr.String()
	}
	return typed
}

// alarmJournalCard is the alarm journal's file on the drivers block: nil
// while it is written and has lost nothing.
func alarmJournalCard(h alarm.JournalHealth) *DriverStatus {
	if !h.Failing && h.Dropped == 0 {
		return nil
	}
	d := &DriverStatus{Kind: "alarms", Name: "alarm journal", Detail: h.Path, State: "connected",
		Message: "the journal's file is written again; the rows that did not fit in memory meanwhile are lost",
		Metrics: []DriverMetric{
			{Label: "waiting", Value: float64(h.Waiting), Volatile: true},
			{Label: "dropped", Value: float64(h.Dropped), Volatile: true},
		}}
	if h.Failing {
		d.State, d.SinceMs = "error", h.Since.UnixMilli()
		d.Message = "the journal's file cannot be written: rows wait in memory, and are lost once the queue is full or the controller stops. Alarms and pages are not affected"
		d.LastError = "a write does not end: the disk does not answer"
		if h.Err != nil {
			d.LastError = h.Err.Error()
		}
	}
	return d
}
