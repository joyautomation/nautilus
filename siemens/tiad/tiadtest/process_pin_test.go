package tiadtest_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/siemens/tiad"
	"github.com/joyautomation/nautilus/siemens/tiad/tiadtest"
)

// Made-up SHA-256 fingerprints: the CPU's certificate, and another.
const (
	pinnedCert = "0f1e2d3c4b5a69788796a5b4c3d2e1f00f1e2d3c4b5a69788796a5b4c3d2e1f0"
	otherCert  = "aa55aa55aa55aa55aa55aa55aa55aa55aa55aa55aa55aa55aa55aa55aa55aa55"
)

func pinnedDownload(pin string) tiad.DownloadRequest {
	return tiad.DownloadRequest{Address: "192.0.2.10", Software: true, Announced: true, Secrets: tiadtest.BenchDownloadSecrets(),
		Decisions: tiad.Decisions{ResetData: tiad.Yes(), StartAfter: tiad.No(), TrustCertificate: pin}}
}

// TestPinnedCertificateAnswersTheDownloadGoingOnline (#2177): a CPU whose
// certificate TIA does not know asks TLS trust going online, for the
// download and, asked again, for the compare right after it. Only the
// request's pinned certificate (decisions.trustCertificate) is trusted:
// no pin, another pin, or a certificate that changes under the answer
// loads nothing. The pinned trust is not a blind one: the credentials
// question that follows is still answered, and the audit says which.
func TestPinnedCertificateAnswersTheDownloadGoingOnline(t *testing.T) {
	p, s := loggedOnBench(t)
	before := len(p.Loaded(t))
	p.SetScript(t, tiadtest.Script{OnlineCertificate: []string{pinnedCert}, OnlineCertificateAsksAlways: true})

	for _, tc := range []struct{ name, pin, want string }{
		{"no pin", "", "trust the TLS certificate of PLC_1 (SHA-256 " + pinnedCert + ")"},
		{"another pin", otherCert, "SHA-256 " + pinnedCert + ", not the pinned " + otherCert},
	} {
		_, err := s.Download(ctx, pinnedDownload(tc.pin))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: %v, want %q", tc.name, err, tc.want)
		}
		if n := len(p.Loaded(t)); n != before {
			t.Fatalf("%s: %d loads, want %d", tc.name, n, before)
		}
	}

	p.SetScript(t, tiadtest.Script{OnlineCertificate: []string{pinnedCert}, OnlineCertificateAfter: []string{otherCert}, OnlineCertificateAsksAlways: true})
	if _, err := s.Download(ctx, pinnedDownload(pinnedCert)); err == nil || !strings.Contains(err.Error(), "changed after tiad trusted the pinned one") {
		t.Fatalf("a certificate that changes under the answer: %v", err)
	}
	if n := len(p.Loaded(t)); n != before {
		t.Fatalf("a certificate that changed: %d loads, want %d", n, before)
	}

	p.SetScript(t, tiadtest.Script{OnlineCertificate: []string{strings.ToUpper(pinnedCert)}, OnlineCertificateAsksAlways: true})
	r, err := s.Download(ctx, pinnedDownload(pinnedCert))
	if err != nil || !r.Downloaded || r.Deploy == nil || !r.CompareEqual {
		t.Fatalf("the pinned certificate: %+v %v", r, err)
	}
	if n := len(p.Loaded(t)); n != before+1 {
		t.Fatalf("the pinned certificate: %d loads, want %d", n, before+1)
	}
	log := p.Log()
	for _, want := range []string{
		`audit online-tls call=download address="192.0.2.10" pin="` + pinnedCert + `" presented=["` + strings.ToUpper(pinnedCert) + `"] answer=trusted-pinned`,
		`audit online-tls call=download compare address="192.0.2.10" pin="` + pinnedCert + `"`,
		`audit online-tls call=download address="192.0.2.10" pin=unset`,
		`audit online-login call=download address="192.0.2.10" user="nautilus": answering`,
		`audit online-login call=download compare address="192.0.2.10" user="nautilus": answering`,
	} {
		if !strings.Contains(log, want) {
			t.Errorf("the log lacks %q", want)
		}
	}
	if strings.Contains(log, "trusted-blindly") {
		t.Error("a pinned trust was logged as a blind one")
	}
}

// TestPinnedCertificateAnswersTheVerify (#2177): a deploy over an
// existing record verifies first, and that compare goes online too. Its
// TLS question is answered by the verify's trustCertificate, the same
// rule: no pin or another fails the verify, the pinned one compares.
func TestPinnedCertificateAnswersTheVerify(t *testing.T) {
	p, s := loggedOnBench(t)
	// Asked on every go-online: the verify's compare cannot ride on the
	// download's trust, as in a TIA instance started since.
	p.SetScript(t, tiadtest.Script{OnlineCertificate: []string{pinnedCert}, OnlineCertificateAsksAlways: true})
	r, err := s.Download(ctx, pinnedDownload(pinnedCert))
	if err != nil || r.Deploy == nil {
		t.Fatalf("the pinned download: %+v %v", r, err)
	}
	// A verify opens a session of its own.
	if err := s.Close(ctx); err != nil {
		t.Fatal(err)
	}
	c := p.Client()
	for _, tc := range []struct{ name, pin, want string }{
		{"no pin", "", "trust the TLS certificate of PLC_1"},
		{"another pin", otherCert, "not the pinned " + otherCert},
	} {
		v, err := c.VerifyDeploy(ctx, tiad.VerifyRequest{Deploy: r.Deploy.ID, Secrets: tiadtest.BenchLogin, TrustCertificate: tc.pin})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("verify, %s: %+v %v, want %q", tc.name, v, err, tc.want)
		}
	}
	v, err := c.VerifyDeploy(ctx, tiad.VerifyRequest{Deploy: r.Deploy.ID, Secrets: tiadtest.BenchLogin, TrustCertificate: pinnedCert})
	if err != nil || v.Verdict != tiad.VerifyEqual {
		t.Fatalf("verify with the pinned certificate: %+v %v", v, err)
	}
	if log := p.Log(); !strings.Contains(log, `audit online-tls call=verify address="192.0.2.10" pin="`+pinnedCert+`" presented=["`+pinnedCert+`"] answer=trusted-pinned`) {
		t.Errorf("no pinned audit line for the verify in:\n%s", log)
	}
}

// colonPin is pinnedCert as openssl prints a fingerprint: upper case,
// colon-separated.
func colonPin() string {
	var parts []string
	for i := 0; i < len(pinnedCert); i += 2 {
		parts = append(parts, strings.ToUpper(pinnedCert[i:i+2]))
	}
	return strings.Join(parts, ":")
}

// TestPinnedCertificateRefusesABadPin (#2177 review B1): tiad itself
// refuses, as a bad request, a pin that is not a SHA-256 after one
// normalization (':' and spaces dropped, lower case), for a download and
// a verify, past the client's own checks; even when TIA would ask
// nothing. The colon-separated form is the same pin.
func TestPinnedCertificateRefusesABadPin(t *testing.T) {
	p, s := loggedOnBench(t)
	before := len(p.Loaded(t))
	bad := []string{"AB:12:not a fingerprint", "sha256:" + pinnedCert, pinnedCert[:63], pinnedCert + "0", pinnedCert[:32] + "\n" + pinnedCert[32:], "garbage"}
	for _, pin := range bad {
		code, body := rawPost(t, p, "/v1/sessions/"+s.ID+"/download", pinnedDownload(pin))
		if code != 400 || !strings.Contains(body, "bad_request") || !strings.Contains(body, "64 hex characters") {
			t.Errorf("download pinned %q: HTTP %d %s", pin, code, body)
		}
		if _, err := s.Download(ctx, pinnedDownload(pin)); tiad.Kind(err) != tiad.KindBadRequest {
			t.Errorf("the client, download pinned %q: %v", pin, err)
		}
	}
	if n := len(p.Loaded(t)); n != before {
		t.Fatalf("bad pins loaded: %d loads, want %d", n, before)
	}
	p.SetScript(t, tiadtest.Script{OnlineCertificate: []string{pinnedCert}})
	code, body := rawPost(t, p, "/v1/sessions/"+s.ID+"/download", pinnedDownload(colonPin()))
	if code != 200 || len(p.Loaded(t)) != before+1 {
		t.Fatalf("the colon-separated pin: HTTP %d %s", code, body)
	}
	if !strings.Contains(p.Log(), `audit online-tls call=download address="192.0.2.10" pin="`+pinnedCert+`"`) {
		t.Error("the colon-separated pin was not compared in its normal form")
	}
	var env struct {
		Data tiad.DownloadResult `json:"data"`
	}
	err := json.Unmarshal([]byte(body), &env)
	r := env.Data
	if err != nil || r.Deploy == nil {
		t.Fatalf("%s: %v", body, err)
	}
	if err := s.Close(ctx); err != nil {
		t.Fatal(err)
	}
	for _, pin := range bad {
		code, body := rawPost(t, p, "/v1/deploys/verify", map[string]any{"deploy": r.Deploy.ID, "secrets": tiadtest.BenchLogin, "trustCertificate": pin})
		if code != 400 || !strings.Contains(body, "bad_request") || !strings.Contains(body, "64 hex characters") {
			t.Errorf("verify pinned %q: HTTP %d %s", pin, code, body)
		}
	}
}

// TestPinnedTrustIsRecordedPerAddress (#2177 review B2): TIA keeps a
// trust in its instance and asks nothing again, so tiad records the
// certificate it trusted as pinned for the address. A later download or
// verify pinning another certificate is refused before going online, with
// the trusted one named; the same pin goes on, audited as not compared.
func TestPinnedTrustIsRecordedPerAddress(t *testing.T) {
	p, s := loggedOnBench(t)
	p.SetScript(t, tiadtest.Script{OnlineCertificate: []string{pinnedCert}})
	r, err := s.Download(ctx, pinnedDownload(pinnedCert))
	if err != nil || r.Deploy == nil {
		t.Fatalf("the pinned download: %+v %v", r, err)
	}
	loaded := len(p.Loaded(t))
	_, err = s.Download(ctx, pinnedDownload(otherCert))
	if tiad.Kind(err) != tiad.KindBadRequest || !strings.Contains(err.Error(), "already trusts the certificate SHA-256 "+pinnedCert) ||
		!strings.Contains(err.Error(), "not the pinned "+otherCert) || !strings.Contains(err.Error(), "nothing was sent to the CPU") {
		t.Fatalf("another pin in the same TIA instance: %v", err)
	}
	if n := len(p.Loaded(t)); n != loaded {
		t.Fatalf("another pin loaded: %d loads, want %d", n, loaded)
	}
	r, err = s.Download(ctx, pinnedDownload(pinnedCert))
	if err != nil || r.Deploy == nil {
		t.Fatalf("the same pin again: %+v %v", r, err)
	}
	if err := s.Close(ctx); err != nil {
		t.Fatal(err)
	}
	c := p.Client()
	if _, err := c.VerifyDeploy(ctx, tiad.VerifyRequest{Deploy: r.Deploy.ID, Secrets: tiadtest.BenchLogin, TrustCertificate: otherCert}); tiad.Kind(err) != tiad.KindBadRequest ||
		!strings.Contains(err.Error(), "already trusts the certificate SHA-256 "+pinnedCert) {
		t.Fatalf("a verify pinning another certificate: %v", err)
	}
	if v, err := c.VerifyDeploy(ctx, tiad.VerifyRequest{Deploy: r.Deploy.ID, Secrets: tiadtest.BenchLogin, TrustCertificate: pinnedCert}); err != nil || v.Verdict != tiad.VerifyEqual {
		t.Fatalf("a verify pinning the same certificate: %+v %v", v, err)
	}
	log := p.Log()
	for _, call := range []string{"download", "download compare", "verify"} {
		want := `audit online-tls call=` + call + ` address="192.0.2.10" pin="` + pinnedCert + `" answer=not-compared why="pin not compared: TIA asked no certificate question; it equals the certificate tiad trusted for this address earlier in this TIA instance"`
		if !strings.Contains(log, want) {
			t.Errorf("the log lacks %q", want)
		}
	}
}

// TestPinNotComparedWhenTIAAsksNothing (#2218): a pin given when TIA asks
// no certificate question, tiad trusted none for the address and the
// project holds no such certificate is refused, and the audit says it was
// not compared and what the project holds. (It went on before #2218.)
func TestPinNotComparedWhenTIAAsksNothing(t *testing.T) {
	p, s := loggedOnBench(t)
	p.SetScript(t, tiadtest.Script{Questions: []tiad.Question{{ID: tiad.QuestionConsistentDownload}}, ProjectCertificate: otherCert})
	before := len(p.Loaded(t))
	if _, err := s.Download(ctx, pinnedDownload(pinnedCert)); tiad.Kind(err) != tiad.KindCertificateNotCompared || len(p.Loaded(t)) != before {
		t.Fatalf("a pinned download TIA asks no certificate for: %v, %d loads, want %d", err, len(p.Loaded(t)), before)
	}
	if held := `audit project-certificate session=` + s.ID + ` address="192.0.2.10" fingerprint="` + otherCert + `"`; !strings.Contains(p.Log(), held) {
		t.Errorf("the log lacks %q", held)
	}
	want := `audit online-tls call=download address="192.0.2.10" pin="` + pinnedCert + `" answer=not-compared why="pin not compared: TIA asked no certificate question; tiad trusted no pinned certificate for this address in this TIA instance`
	if log := p.Log(); !strings.Contains(log, want) || strings.Contains(log, "audit pinned-trust recorded") {
		t.Errorf("the log lacks %q, or recorded a trust", want)
	}
}

// onlineReady is a compiled bench project on an agent with TIA's window
// (TIAD_UI=1), the only kind that goes online in it.
func onlineReady(t *testing.T) (*tiadtest.Process, *tiad.Session) {
	t.Helper()
	p := tiadtest.StartProcess(t, fakeBin(t), tiadtest.Config{UI: true, Targets: []string{"192.0.2.10"}})
	c := p.Client()
	installBench(t, c)
	s, err := c.CreateProject(ctx, "bench", tiadtest.BenchStation(), tiadtest.BenchSecrets)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Compile(ctx, true, true); err != nil {
		t.Fatal(err)
	}
	return p, s
}

// TestPinnedCertificateAnswersGoingOnlineInTIAsWindow (#2177, the TIA
// episode): holding a project online in TIA's window asks the same TLS
// question a download does, and the same rule answers it: only the
// request's pinned certificate is trusted, never blindly; no pin, another
// pin, or a pin in a form tiad does not compare goes nowhere online.
func TestPinnedCertificateAnswersGoingOnlineInTIAsWindow(t *testing.T) {
	p, s := onlineReady(t)
	p.SetScript(t, tiadtest.Script{OnlineCertificate: []string{strings.ToUpper(pinnedCert)}, OnlineCertificateAsksAlways: true})
	for _, tc := range []struct{ name, pin, want string }{
		{"no pin", "", "trust the TLS certificate of PLC_1 (SHA-256 " + strings.ToUpper(pinnedCert) + ")"},
		{"another pin", otherCert, "not the pinned " + otherCert},
	} {
		if _, err := s.Online(ctx, tiad.OnlineRequest{Online: true, Secrets: tiadtest.BenchLogin, TrustCertificate: tc.pin}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}
	for _, pin := range []string{"sha256:" + pinnedCert, pinnedCert[:63], "garbage"} {
		code, body := rawPost(t, p, "/v1/sessions/"+s.ID+"/online", map[string]any{"online": true, "secrets": tiadtest.BenchLogin, "trustCertificate": pin})
		if code != 400 || !strings.Contains(body, "online: trustCertificate") || !strings.Contains(body, "64 hex characters") {
			t.Errorf("online pinned %q: HTTP %d %s", pin, code, body)
		}
	}
	if got := p.OnlineEvents(t); len(got) != 0 {
		t.Fatalf("refused go-onlines held the project online: %v", got)
	}

	r, err := s.Online(ctx, tiad.OnlineRequest{Online: true, Secrets: tiadtest.BenchLogin, TrustCertificate: colonPin()})
	if err != nil || !r.Online || r.Address != "192.0.2.10" {
		t.Fatalf("the pinned certificate: %+v %v", r, err)
	}
	if got := p.OnlineEvents(t); len(got) != 1 || got[0] != "online 192.0.2.10" {
		t.Fatalf("online events: %v", got)
	}
	log := p.Log()
	if want := `audit online-tls call=online address="192.0.2.10" pin="` + pinnedCert + `" presented=["` + strings.ToUpper(pinnedCert) + `"] answer=trusted-pinned`; !strings.Contains(log, want) {
		t.Errorf("the log lacks %q", want)
	}
	if strings.Contains(log, "trusted-blindly") {
		t.Error("a pinned trust was logged as a blind one")
	}
}

// TestOnlineInTIAsWindowKeepsThePinnedTrust (#2177 review B2, for the
// window): the certificate a go-online trusted as pinned is recorded for
// the TIA instance, which asks nothing again; going online later pinning
// another one is refused before going online, and the same one goes on,
// audited as not compared.
func TestOnlineInTIAsWindowKeepsThePinnedTrust(t *testing.T) {
	p, s := onlineReady(t)
	p.SetScript(t, tiadtest.Script{OnlineCertificate: []string{pinnedCert}})
	if _, err := s.Online(ctx, tiad.OnlineRequest{Online: true, Secrets: tiadtest.BenchLogin, TrustCertificate: pinnedCert}); err != nil {
		t.Fatalf("the pinned go-online: %v", err)
	}
	if _, err := s.Online(ctx, tiad.OnlineRequest{Online: false}); err != nil {
		t.Fatal(err)
	}
	_, err := s.Online(ctx, tiad.OnlineRequest{Online: true, Secrets: tiadtest.BenchLogin, TrustCertificate: otherCert})
	if tiad.Kind(err) != tiad.KindBadRequest || !strings.Contains(err.Error(), "already trusts the certificate SHA-256 "+pinnedCert) ||
		!strings.Contains(err.Error(), "not the pinned "+otherCert) {
		t.Fatalf("another pin in the same TIA instance: %v", err)
	}
	if got := p.OnlineEvents(t); len(got) != 2 {
		t.Fatalf("another pin went online: %v", got)
	}
	if _, err := s.Online(ctx, tiad.OnlineRequest{Online: true, Secrets: tiadtest.BenchLogin, TrustCertificate: pinnedCert}); err != nil {
		t.Fatalf("the same pin again: %v", err)
	}
	want := `audit online-tls call=online address="192.0.2.10" pin="` + pinnedCert + `" answer=not-compared why="pin not compared: TIA asked no certificate question; it equals the certificate tiad trusted for this address earlier in this TIA instance"`
	if log := p.Log(); !strings.Contains(log, want) {
		t.Errorf("the log lacks %q", want)
	}
}

// TestOnlineInTIAsWindowPinWhileHeld (#2185 review B1): naut siemens
// show reuses a session held online, so a pin can come while the project
// is online already. TIA asks nothing then: a pin other than the kept
// trust is refused, still one connection; so is a pin nothing vouches for
// (#2218), audited as not compared, and the project stays online.
func TestOnlineInTIAsWindowPinWhileHeld(t *testing.T) {
	p, s := onlineReady(t)
	p.SetScript(t, tiadtest.Script{OnlineCertificate: []string{pinnedCert}})
	if _, err := s.Online(ctx, tiad.OnlineRequest{Online: true, Secrets: tiadtest.BenchLogin, TrustCertificate: pinnedCert}); err != nil {
		t.Fatalf("the pinned go-online: %v", err)
	}
	_, err := s.Online(ctx, tiad.OnlineRequest{Online: true, Secrets: tiadtest.BenchLogin, TrustCertificate: otherCert})
	if tiad.Kind(err) != tiad.KindBadRequest || !strings.Contains(err.Error(), "already trusts the certificate SHA-256 "+pinnedCert) {
		t.Fatalf("another pin while held: %v", err)
	}
	if got := p.OnlineEvents(t); len(got) != 1 {
		t.Fatalf("online events: %v, want one", got)
	}

	p2, s2 := onlineReady(t)
	if _, err := s2.Online(ctx, tiad.OnlineRequest{Online: true, Secrets: tiadtest.BenchLogin}); err != nil {
		t.Fatalf("online with no pin, no question: %v", err)
	}
	if r, err := s2.Online(ctx, tiad.OnlineRequest{Online: true, Secrets: tiadtest.BenchLogin, TrustCertificate: pinnedCert}); tiad.Kind(err) != tiad.KindCertificateNotCompared {
		t.Fatalf("a pin while held: %+v %v", r, err)
	}
	if got := p2.OnlineEvents(t); len(got) != 1 {
		t.Fatalf("online events: %v, want the first go-online only", got)
	}
	want := `audit online-tls call=online address="192.0.2.10" pin="` + pinnedCert + `" answer=not-compared why="pin not compared: TIA asked no certificate question; tiad trusted no pinned certificate for this address in this TIA instance`
	if log := p2.Log(); !strings.Contains(log, want) {
		t.Errorf("the log lacks %q", want)
	}
}

// TestOnlineInTIAsWindowFailedAfterTheTrust (#2185 review B2): TIA keeps
// a trust it gave even when going online then fails, so tiad records it
// either way, and a later go-online pinning another certificate is
// refused.
func TestOnlineInTIAsWindowFailedAfterTheTrust(t *testing.T) {
	p, s := onlineReady(t)
	p.SetScript(t, tiadtest.Script{OnlineCertificate: []string{pinnedCert}, HoldOnlineFails: "Online connection failed."})
	if _, err := s.Online(ctx, tiad.OnlineRequest{Online: true, Secrets: tiadtest.BenchLogin, TrustCertificate: pinnedCert}); err == nil || !strings.Contains(err.Error(), "Online connection failed.") {
		t.Fatalf("a go-online that fails after the trust: %v", err)
	}
	p.SetScript(t, tiadtest.Script{OnlineCertificate: []string{pinnedCert}})
	_, err := s.Online(ctx, tiad.OnlineRequest{Online: true, Secrets: tiadtest.BenchLogin, TrustCertificate: otherCert})
	if tiad.Kind(err) != tiad.KindBadRequest || !strings.Contains(err.Error(), "already trusts the certificate SHA-256 "+pinnedCert) {
		t.Fatalf("another pin after a failed pinned go-online: %v", err)
	}
	if got := p.OnlineEvents(t); len(got) != 0 {
		t.Fatalf("online events: %v, want none", got)
	}
}

// TestUploadsOwnQuestionIsAnsweredNo: should TIA ask to trust the CPU
// inside an upload although it trusted the pinned certificate going online,
// it shows no certificate there (bench, 2026-12-28), and the pin does not
// answer for one it does not see.
func TestUploadsOwnQuestionIsAnsweredNo(t *testing.T) {
	p, s := loggedOnBench(t)
	p.SetScript(t, tiadtest.Script{OnlineCertificate: []string{pinnedCert}, OnlineCertificateAsksAlways: true})
	_, err := s.UploadWith(ctx, tiad.UploadRequest{Secrets: tiadtest.BenchLogin, TrustCertificate: pinnedCert})
	if tiad.Kind(err) != tiad.KindOperationFailed || !strings.Contains(err.Error(), "no certificate to compare with the pinned one") {
		t.Fatalf("an upload that asks again: %v", err)
	}
	if _, err := s.Save(ctx, false); tiad.Kind(err) != tiad.KindUncleanSession {
		t.Fatalf("a save after an upload that failed inside TIA: %v", err)
	}
	log := p.Log()
	if !strings.Contains(log, `audit certificate-check call=upload address="192.0.2.10" check=compared`) {
		t.Error("the pin did not hold going online, so this shows nothing")
	}
	if strings.Contains(log, `audit online-login call=upload address`) {
		t.Error("the upload answered credentials after a no")
	}
}
