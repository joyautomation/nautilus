//go:build js

package server

// The browser serves no TLS and has no standby to dial: NewPlayground gives
// no Options.TLS, so a CertSource is never made there. This stand-in keeps
// Options.TLS and Server.tls compiling without crypto/tls and crypto/x509
// (and the RSA, ECDSA and Ed25519 code they pull in) reaching the wasm.
type CertSource struct{}

// wireTLS has nothing to wire: the playground never has a CertSource.
func (s *Server) wireTLS(*CertSource) {}
