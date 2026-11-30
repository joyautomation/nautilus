//go:build js

package server

import (
	"context"
	"net/http"

	"github.com/joyautomation/nautilus/runtime"
)

// The browser has no VAPID key, no push service to call and no subscribers
// to keep: Options.Push is never set there and the push routes are mounted
// by New alone, so every line of push.go would be dead in the wasm, and its
// ECDSA, ECDH and AES code, and crypto/tls with it, would still be linked.
// These stand-ins keep Server and Options compiling without webpush.

// PushOptions is Options.Push; the playground never sets it.
type PushOptions struct{}

type pushService struct{}

func (p *pushService) run(ctx context.Context) {}

// wirePush has nothing to start: no key, no service.
func (s *Server) wirePush(*runtime.Runtime, *PushOptions) {}

// PushHeld is 0: nothing is subscribed.
func (s *Server) PushHeld() int { return 0 }

func (s *Server) pushOIDCSignIn(se session) {}

// mountPush mounts nothing: the playground has no Web Push.
func mountPush(s *Server, mux *http.ServeMux) {}
