package server

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"

	"github.com/joyautomation/nautilus/audit"
)

// errNotOurCert is the leader presenting a certificate this controller
// does not serve.
var errNotOurCert = errors.New("the leader's certificate is not this controller's (A and B must serve the same server.tls certificate)")

// ParseTrustedProxies reads server.trusted-proxies: addresses ("10.0.0.5")
// or prefixes ("10.0.0.0/24").
func ParseTrustedProxies(list []string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, s := range list {
		s = strings.TrimSpace(s)
		if p, err := netip.ParsePrefix(s); err == nil {
			if p != p.Masked() {
				// 10.0.0.5/8 is a typo for an address or for 10.0.0.0/8;
				// guessing which would trust the wrong range.
				return nil, fmt.Errorf("trusted-proxies: %q has host bits set: give the address (%s) or the prefix (%s)", s, p.Addr(), p.Masked())
			}
			out = append(out, p)
			continue
		}
		a, err := netip.ParseAddr(s)
		if err != nil {
			return nil, fmt.Errorf("trusted-proxies: %q is not an address or a prefix", s)
		}
		out = append(out, netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()))
	}
	return out, nil
}

func (s *Server) trustedProxy(addr string) bool {
	a, err := netip.ParseAddr(hostOf(addr))
	if err != nil {
		return false
	}
	a = a.Unmap()
	for _, p := range s.proxies {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// secure reports whether r reached the controller over TLS: its own
// (server.tls), or a trusted proxy's that says so (X-Forwarded-Proto:
// https from an address in server.trusted-proxies). It decides Secure
// cookies and password sign-in (#708, 5b).
func (s *Server) secure(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return s.trustedProxy(r.RemoteAddr) && strings.EqualFold(lastValue(r.Header.Values("X-Forwarded-Proto")), "https")
}

// lastValue is a header's right-most comma-separated value: what the
// proxy nearest the controller added (a client can put anything before
// it).
func lastValue(vs []string) string {
	all := strings.Split(strings.Join(vs, ","), ",")
	return strings.TrimSpace(all[len(all)-1])
}

// forwardHeaders sets what a standby tells the leader about a request it
// forwards: the X-Forwarded-* a client sent are dropped unless they came
// through a trusted proxy (the reverse proxy then appends this hop to
// X-Forwarded-For), and X-Forwarded-Proto says https only when the
// request reached this standby securely. The leader believes either only
// when it lists the standby in server.trusted-proxies.
func (s *Server) forwardHeaders(out *http.Request) {
	secure := s.secure(out)
	if !s.trustedProxy(out.RemoteAddr) {
		out.Header.Del("X-Forwarded-For")
		out.Header.Del("X-Forwarded-Host")
	}
	out.Header.Del("X-Forwarded-Proto")
	if secure {
		out.Header.Set("X-Forwarded-Proto", "https")
	}
}

// fingerprint is a SHA-256 as browsers show it: AB:CD:...
func fingerprint(sum [32]byte) string {
	parts := make([]string, len(sum))
	for i, b := range sum {
		parts[i] = fmt.Sprintf("%02X", b)
	}
	return strings.Join(parts, ":")
}

// clientAddr is who sent r, for the journal: the connection's address,
// or, from a trusted proxy, the right-most X-Forwarded-For address that is
// not itself a trusted proxy (a client can put anything on the left).
func (s *Server) clientAddr(r *http.Request) string {
	from := hostOf(r.RemoteAddr)
	if !s.trustedProxy(r.RemoteAddr) {
		return from
	}
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		h := strings.TrimSpace(hops[i])
		if h == "" {
			continue
		}
		if _, err := netip.ParseAddr(h); err != nil {
			return from // a malformed hop: trust nothing past it
		}
		if !s.trustedProxy(h) {
			return h
		}
		from = h
	}
	return from
}

// journalPinMismatch records, once until a forward succeeds again, that a
// standby refused to forward to a leader serving another certificate.
func (s *Server) journalPinMismatch(addr string) {
	s.pinMu.Lock()
	already := s.pinRefuse
	s.pinRefuse = true
	s.pinMu.Unlock()
	if already {
		return
	}
	slog.Error("tls: not forwarding to the leader", "leader", addr, "err", errNotOurCert)
	s.audit.record(audit.Entry{
		User:   "system",
		Source: audit.SourceSystem,
		Action: "cluster.forward-refused",
		Target: addr,
		Detail: map[string]any{"reason": errNotOurCert.Error()},
		Result: audit.ResultError,
	})
}
