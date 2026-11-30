//go:build !js

package server

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/joyautomation/nautilus/audit"
)

// CertSource is the tag API's TLS certificate (#708, server.tls): a
// certificate and key the operator supplies as files, re-read when either
// file changes (looked at no more than once a minute), so a renewal needs
// no restart. It remembers the leaf it replaced: a redundant pair renews
// one box a little before the other, and a standby still accepts the
// leader's certificate while it is either one (Pinned).
type CertSource struct {
	certPath, keyPath string
	now               func() time.Time

	mu        sync.Mutex
	cert      *tls.Certificate
	pin, prev [32]byte // SHA-256 of the current and the replaced leaf
	stamp     string
	checked   time.Time
	failed    string      // the last reload's error, "" when it loaded
	onReload  func(error) // told a failed reload once, and its recovery
	prevSince time.Time   // when prev was replaced (it is kept prevKeep at most)
	onPins    []func()    // told the accepted leaves changed
}

// prevKeep is the longest the replaced leaf stays accepted: a rolling
// renewal takes minutes, and an old certificate (a re-key after a leak)
// must not be trusted for long.
const prevKeep = 24 * time.Hour

// OnPinsChange adds what is told when the leaves Pinned accepts change (a
// renewal, the replaced one dropped): connections a standby holds to the
// leader were verified against the old ones and must be made again.
func (c *CertSource) OnPinsChange(fn func()) {
	c.mu.Lock()
	c.onPins = append(c.onPins, fn)
	c.mu.Unlock()
}

func (c *CertSource) pinsChanged() {
	c.mu.Lock()
	fns := append([]func(){}, c.onPins...)
	c.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

// certRecheck is how often the files are looked at for a renewal.
const certRecheck = time.Minute

// NewCertSource loads cert and key (PEM). A key file anyone may read is
// refused (unix): it is what impersonates the controller.
func NewCertSource(certPath, keyPath string) (*CertSource, error) {
	c := &CertSource{certPath: certPath, keyPath: keyPath, now: time.Now}
	if err := c.load(); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *CertSource) fileStamp() (string, error) {
	var parts []string
	for _, p := range []string{c.certPath, c.keyPath} {
		st, err := os.Stat(p)
		if err != nil {
			return "", err
		}
		parts = append(parts, fmt.Sprint(st.ModTime().UnixNano(), st.Size(), st.Mode()))
	}
	return strings.Join(parts, "|"), nil
}

func (c *CertSource) load() error {
	stamp, err := c.fileStamp()
	if err != nil {
		return fmt.Errorf("tls: %w", err)
	}
	if err := checkKeyMode(c.keyPath); err != nil {
		return err
	}
	pair, err := tls.LoadX509KeyPair(c.certPath, c.keyPath)
	if err != nil {
		return fmt.Errorf("tls: %w", err)
	}
	if len(pair.Certificate) == 0 {
		return errors.New("tls: the certificate file holds no certificate")
	}
	if pair.Leaf, err = x509.ParseCertificate(pair.Certificate[0]); err != nil {
		return fmt.Errorf("tls: %w", err)
	}
	pin := sha256.Sum256(pair.Certificate[0])
	c.mu.Lock()
	changed := c.cert != nil && pin != c.pin
	if changed {
		c.prev, c.prevSince = c.pin, c.now()
	}
	c.cert, c.pin, c.stamp, c.checked = &pair, pin, stamp, c.now()
	c.mu.Unlock()
	if changed {
		c.pinsChanged()
	}
	return nil
}

// OnReload sets what is told when a renewal cannot be loaded (the error,
// once per failure) and when one loads again after that (nil).
func (c *CertSource) OnReload(fn func(error)) {
	c.mu.Lock()
	c.onReload = fn
	c.mu.Unlock()
}

// refresh re-reads the files when they changed, at most once a minute
// (now: at once). A renewal that cannot be loaded (half copied, a key
// that does not match) keeps the certificate already served, is told
// once (OnReload), and is tried again later.
func (c *CertSource) refresh(now bool) {
	c.mu.Lock()
	due := now || c.now().Sub(c.checked) >= certRecheck
	if due {
		c.checked = c.now()
	}
	stamp, failed := c.stamp, c.failed
	c.mu.Unlock()
	if !due {
		return
	}
	s, err := c.fileStamp()
	if err == nil && s == stamp && failed == "" {
		return
	}
	if err == nil {
		err = c.load()
	}
	c.mu.Lock()
	tell := c.onReload
	switch {
	case err != nil && err.Error() != c.failed:
		c.failed = err.Error()
	case err == nil && c.failed != "":
		c.failed = ""
	default:
		tell = nil // nothing new to say
	}
	c.mu.Unlock()
	if tell != nil {
		tell(err)
	}
}

// current is the leaf served now and its SHA-256, without looking at the
// files.
func (c *CertSource) current() ([32]byte, *x509.Certificate) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pin, c.cert.Leaf
}

// GetCertificate serves the current certificate (tls.Config).
func (c *CertSource) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	c.refresh(false)
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cert, nil
}

// Config is the listener's TLS configuration: TLS 1.2 at least (1.3 when
// the client has it, Go's default preference), this certificate.
func (c *CertSource) Config() *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: c.GetCertificate}
}

// Pin is the SHA-256 of the leaf served now: what a redundant pair's
// handshake compares (both boxes are meant to serve one certificate).
func (c *CertSource) Pin() [32]byte {
	c.refresh(false)
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pin
}

// Pinned reports whether a peer's leaf (DER) is this controller's
// current certificate or the one it replaced. A leaf it does not know
// sends it to its own files at once, not in a minute: the leader may have
// loaded a renewal already copied here too.
//
// The replaced leaf is accepted only until the leader shows the current
// one (the renewal has reached it) and for prevKeep at most.
func (c *CertSource) Pinned(der []byte) bool {
	sum := sha256.Sum256(der)
	known := func() bool {
		c.mu.Lock()
		dropped := false
		if c.prev != [32]byte{} && (sum == c.pin || c.now().Sub(c.prevSince) >= prevKeep) {
			c.prev, dropped = [32]byte{}, true
		}
		ok := sum == c.pin || (c.prev != [32]byte{} && sum == c.prev)
		c.mu.Unlock()
		if dropped {
			c.pinsChanged()
		}
		return ok
	}
	c.refresh(false)
	if known() {
		return true
	}
	c.refresh(true)
	return known()
}

// leaderTransport is how a standby reaches the leader's tag API over TLS.
// The leader is addressed as peers: names it (often an IP) that the
// certificate's names need not cover, so instead of a name check the
// leader must present this controller's own leaf, current or previous
// (Pinned): a deliberate pin, not a skipped check.
func (c *CertSource) leaderTransport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.TLSClientConfig = &tls.Config{
		MinVersion: tls.VersionTLS12,
		// The name check is replaced by VerifyConnection's pin, which
		// runs on every handshake; nothing is accepted unverified.
		InsecureSkipVerify: true,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 || !c.Pinned(cs.PeerCertificates[0].Raw) {
				return errNotOurCert
			}
			return nil
		},
	}
	return withLeaderDeadlines(t)
}

// journalTLSReload records a renewal the controller cannot load (it keeps
// serving the certificate it has) and the first one it loads after that.
func (s *Server) journalTLSReload(err error) {
	e := audit.Entry{User: "system", Source: audit.SourceSystem, Action: "tls.reloaded", Result: audit.ResultOK}
	if err != nil {
		slog.Error("tls: a renewed certificate cannot be loaded; still serving the one loaded before", "err", err)
		e.Action, e.Result, e.Detail = "tls.reload-failed", audit.ResultError, map[string]any{"reason": err.Error()}
	}
	s.audit.record(e)
}

// noteTLSChange says out loud, and journals (tls.changed), every time the
// certificate served changes (a renewal, another one copied over the
// files): a client that pinned or accepted the old one sees the new
// fingerprint, and this is where it can be checked. Told by OnPinsChange,
// which also fires when the replaced leaf is dropped: only a change of
// the served leaf counts.
func (s *Server) noteTLSChange() {
	pin, leaf := s.tls.current()
	s.tlsMu.Lock()
	old := s.tlsPin
	s.tlsPin = pin
	s.tlsMu.Unlock()
	if pin == old {
		return
	}
	d := map[string]any{"fingerprint": fingerprint(pin), "replaced": fingerprint(old)}
	if leaf != nil {
		d["not_after"] = leaf.NotAfter.UTC().Format(time.RFC3339)
	}
	slog.Warn("tls: now serving another certificate: clients that accepted or pinned the old one must accept the new one", "fingerprint", d["fingerprint"], "replaced", d["replaced"], "not_after", d["not_after"])
	s.audit.record(audit.Entry{User: "system", Source: audit.SourceSystem, Action: "tls.changed", Result: audit.ResultOK, Detail: d})
}

// wireTLS puts the controller's certificate source in service: the leader
// transport a standby dials with, and the journal entries for a reload or a
// change of the leaf. Only New calls it (NewPlayground serves no TLS and no
// standby), which keeps crypto/tls, HTTP/2 and the client transport out of
// the browser build.
func (s *Server) wireTLS(c *CertSource) {
	s.tls, s.leaderTLS = c, c.leaderTransport()
	c.OnReload(s.journalTLSReload)
	s.tlsPin, _ = c.current()
	// A connection to the leader was verified against the leaves
	// accepted then; when they change, make it again. A change of
	// the leaf served is said and journalled (tls.changed).
	c.OnPinsChange(func() {
		s.leaderTLS.CloseIdleConnections()
		s.noteTLSChange()
	})
}
