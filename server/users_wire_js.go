//go:build js

package server

import "log/slog"

// wireUsers wires nothing in the browser: the playground has no users file
// to sign in against (it never sets Options.Users), so s.users stays nil, as
// it does on a native server without one. An embedder that does pass one
// gets it said, not silently dropped (a nil check links no store code).
func (s *Server) wireUsers(o *Options) {
	if o.Users != nil {
		slog.Error("server: Options.Users is ignored in the browser build; no sign-in, no personal access tokens")
	}
}
