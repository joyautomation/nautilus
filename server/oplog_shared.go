package server

// What the audit seam and the alarm routes share with the replicated-log
// files (oplog_unknown.go, outofservice.go, substitutes_oplog.go), which are
// !js: the playground links no oplog (#1458 wasm diet).

import (
	"context"
	"net/http"
	"time"
)

// oosRequest is POST /api/alarms/out-of-service. Until is an RFC3339
// timestamp or epoch milliseconds; Seconds is "for how long", resolved
// against the server's clock. One or the other.
type oosRequest struct {
	Equipment string  `json:"equipment"`
	Until     string  `json:"until"`
	Seconds   float64 `json:"seconds"`
	Reason    string  `json:"reason"`
	By        string  `json:"by"`
}

type inServiceRequest struct {
	Equipment string `json:"equipment"`
	By        string `json:"by"`
}

// oosAnswer is the answer to an out-of-service or in-service request: the
// equipment's window now (none once back in service) and its alarms as
// they stand.
type oosAnswer struct {
	Equipment    string   `json:"equipment"`
	OutOfService bool     `json:"outOfService"`
	UntilMs      int64    `json:"untilMs,omitempty"`
	By           string   `json:"by,omitempty"`
	Reason       string   `json:"reason,omitempty"`
	Alarms       []string `json:"alarms"`
	// MayAck and MayNotAck, on an in-service answer, are the alarms of the
	// equipment the person may acknowledge and those they may not (back
	// in service needs ack over one of them).
	MayAck    []string `json:"mayAck,omitempty"`
	MayNotAck []string `json:"mayNotAck,omitempty"`
}

// seamRef is the audit seam's entry for a request, before it is recorded:
// a route that answers "outcome unknown" links its resolution to it.
type seamRef struct {
	id, action, target string
	at                 time.Time
}

type seamRefKey struct{}

// withSeamRef gives r the seam entry's id, action and target.
func withSeamRef(r *http.Request, ref seamRef) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), seamRefKey{}, ref))
}

// seamRefOf is r's seam entry, if it goes through the seam.
func seamRefOf(r *http.Request) (seamRef, bool) {
	ref, ok := r.Context().Value(seamRefKey{}).(seamRef)
	return ref, ok
}

// outcomeHeader marks an answer whose outcome is unknown, for the audit
// seam (journalled as result "unknown").
const outcomeHeader = "X-Nautilus-Outcome"

// journalAsHeader makes the audit seam journal a 5xx answer as refused:
// it was a definite no (nothing was sent), not an error.
const journalAsHeader = "X-Nautilus-Journal-As"
