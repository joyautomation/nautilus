//go:build js

package server

import (
	"log/slog"
	"net/http"
)

// wireUsers wires nothing in the browser: the playground has no users file
// to sign in against (it never sets Options.Users), so s.users stays nil, as
// it does on a native server without one. An embedder that does pass one
// gets it said, not silently dropped (a nil check links no store code).
func (s *Server) wireUsers(o *Options) {
	if o.Users != nil {
		slog.Error("server: Options.Users is ignored in the browser build; no sign-in, no personal access tokens")
	}
}

// mountLiveGrants mounts nothing in the browser: there is no users file, so
// no grants to change live (#1568).
func (s *Server) mountLiveGrants(*http.ServeMux) {}

// LiveGrantsTrouble is never true in the browser.
func (s *Server) LiveGrantsTrouble() bool { return false }
