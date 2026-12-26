package tiadtest_test

import (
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
