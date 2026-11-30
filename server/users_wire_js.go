//go:build js

package server

// wireUsers has nothing to do in the browser: the playground has no users
// file to sign in against (it never sets Options.Users), so s.users stays
// nil, as it does on a native server without one.
func (s *Server) wireUsers(*Options) {}
