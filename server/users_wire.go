//go:build !js

package server

// wireUsers puts the users file in service (#708): sign-in, sessions, the
// OpenID Connect hop and the log's pin replay. The browser playground gives
// no Options.Users, so it links none of this (and with it none of the users
// store's parser, diff and pin code); newServer calls it for every other
// server.
func (s *Server) wireUsers(o *Options) {
	if gl := o.GrantsLog; gl != nil {
		// after the live grants took what the log replayed, or, with none
		// in service, so the log stops keeping it
		defer gl.bind(s)
	}
	if u := o.Users; u != nil {
		s.users = u
		if s.policy != nil {
			s.sessions = newSessions(s.policy.Session())
			s.sessions.OnEnd(s.endSessionStreams)
			if sl := o.SessionLog; sl != nil {
				s.bindSessionLog(sl)
			}
			s.signin = newSignInGate()
			if o.OIDC != nil && s.policy.OIDC() {
				s.oidc, s.oidcFlows, s.oidcTickets, s.oidcRedirect = o.OIDC, newOIDCFlows(), newOIDCTickets(), o.OIDCRedirectURL
				s.oidcIssuer, s.oidcPair = o.OIDCIssuer, o.SessionLog != nil
			}
		}
		if s.policy != nil {
			// the role grants changed live (#1568), before any request;
			// on a pair, with those the log replayed at start
			s.wireLiveGrants()
		}
		u.OnChange(s.journalUsersChange)
		u.OnHealth(s.journalUsersHealth)
		// What changed while the controller was stopped: first, so an
		// unpin made then ends the replayed sessions before any pins.
		u.CatchUp()
		if s.oidcPair {
			// a pair: pin names from the other controller's sign-ins,
			// those the log replayed at start first
			// The log's apply path tells adopted: pinning asks the log
			// whether it is synced, so it runs apart from that path.
			adopted := func(se session) { go s.pinFromLog(se) }
			for _, se := range s.sessions.OnAdopted(adopted) {
				s.pinFromLog(se)
			}
		}
	}
}
