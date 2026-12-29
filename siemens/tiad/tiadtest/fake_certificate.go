package tiadtest

import (
	"fmt"
	"net/http"

	"github.com/joyautomation/nautilus/siemens/tiad"
)

// CertificateScript is the CPU's certificate as TIA meets it (#2218), each
// a SHA-256 as tiad.NormalizeCertificatePin writes one.
type CertificateScript struct {
	// Presented is the certificate TIA asks trust for, going online for a
	// download, a verify or a held online, until the agent's TIA instance
	// trusted one. "" asks nothing: TIA trusts the CPU's certificate
	// already.
	// An upload's own question shows no certificate.
	Presented string
	// Project is the certificate the TIA project holds for the CPU, "" for
	// none; ProjectFails makes reading it fail inside TIA's side.
	Project, ProjectFails string
}

// certTrust is the certificate the fake's TIA instance trusted as pinned
// for one address (the agent's PinnedTrusts); stale after a hardware load or
// a blind trust.
type certTrust struct {
	fingerprint string
	stale       bool
}

// SetCertificate scripts the CPU's and the project's certificate.
func (f *Fake) SetCertificate(cs CertificateScript) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.certificate = cs
}

// pinRefusal is the agent's PinnedTrusts.Refusal: the instance trusted
// another certificate for address. "" lets the pin through.
func (f *Fake) pinRefusal(address, pin string) string {
	had := f.certTrusts[address].fingerprint
	if pin == "" || had == "" || had == pin {
		return ""
	}
	return fmt.Sprintf("this agent's TIA instance already trusts the certificate SHA-256 %s for the CPU at %s, not the pinned %s: TIA would ride on that trust without asking, so the pin could not be compared. Check the CPU's certificate; to trust another one, restart the agent for a TIA instance that trusts nothing; nothing was sent to the CPU",
		had, address, pin)
}

// askCertificate goes online to address with pin: TIA's certificate
// question, answered as the agent does. how is what pin was compared with
// (tiad.CertificateCompared, ...), "" for no pin or nothing. asked, when
// not "", is a question answered no: going online fails with it. unheld,
// when not "", is the agent's PinGate.Refusal.
func (f *Fake) askCertificate(address, pin string) (how, asked, unheld string) {
	if presented := f.certificate.Presented; presented != "" && !f.tlsTrusted {
		q := fmt.Sprintf("trust the TLS certificate of PLC_1 (SHA-256 %s)", presented)
		if pin == "" {
			return "", onlineRefused(address, q), ""
		}
		if pin != presented {
			return "", onlineRefused(address, q+": TIA presented the certificate SHA-256 "+presented+", not the pinned "+pin), ""
		}
		f.tlsTrusted = true
		if f.certTrusts == nil {
			f.certTrusts = map[string]certTrust{}
		}
		f.certTrusts[address] = certTrust{fingerprint: pin}
		return tiad.CertificateCompared, "", ""
	}
	how, unheld = f.heldPin(address, pin)
	return how, "", unheld
}

// heldPin is what pin holds against when TIA asks nothing.
func (f *Fake) heldPin(address, pin string) (how, unheld string) {
	if pin == "" {
		return "", ""
	}
	had := f.certTrusts[address]
	if had.fingerprint == pin && !had.stale {
		return tiad.CertificateComparedEarlier, ""
	}
	project := f.certificate.Project
	if f.certificate.ProjectFails != "" {
		project = ""
	}
	if f.blindTrust == nil && project == pin {
		return tiad.CertificateComparedProject, ""
	}
	why := "the pinned certificate SHA-256 " + pin + " was compared with nothing: TIA asked no certificate question going online to " + address + ", because it trusts the CPU's certificate already"
	switch {
	case f.blindTrust != nil:
		return "", why + " or trusted one blindly in this TIA instance. Close every session (the agent then retires the instance) or restart the agent, then try again"
	case project != "" && had.stale:
		return "", why + ". The TIA project holds the certificate SHA-256 " + project + " for this CPU, not the pinned one. If that is the CPU's certificate, restart the agent and pin it instead (this TIA instance still trusts the one from before the hardware load, and refuses another pin), or pin none"
	case project != "":
		return "", why + ". The TIA project holds the certificate SHA-256 " + project + " for this CPU, not the pinned one. If that is the CPU's certificate, pin it instead, or pin none"
	}
	unread := f.certificate.ProjectFails
	if unread == "" {
		unread = "the project holds none"
	}
	return "", why + ", and tiad could not read the certificate the TIA project holds for this CPU (" + unread + "). Check the CPU's certificate, then pin none to go on with the one TIA trusts"
}

// UploadProjectOnly is why the agent refuses an upload whose pin only the
// project's own certificate vouches for: a bad request.
const UploadProjectOnly = "the TIA project's own certificate for this CPU is the pinned one, so TIA asked no certificate question going online. An upload replaces the project's station, and that certificate with it: TIA would then ask to trust one it does not show. Upload into a new project instead"

// uploadCertificate is the agent's CheckUploadPin: the pin compared going
// online, before anything in the project changes.
func (f *Fake) uploadCertificate(s *session, address, password, pin string) (string, *failure) {
	if pin == "" {
		return "", nil
	}
	if why := f.pinRefusal(address, pin); why != "" {
		return "", fail(http.StatusBadRequest, tiad.KindBadRequest, "upload: %s", why)
	}
	if how, _ := f.heldPin(address, pin); how == tiad.CertificateComparedEarlier {
		return how, nil
	}
	how, asked, unheld := f.askCertificate(address, pin)
	if asked != "" {
		return "", fail(http.StatusInternalServerError, tiad.KindOperationFailed, "TIA: %s", asked)
	}
	refused := func(then string) *failure { return notCompared("upload: " + unheld + "; " + then) }
	if how == tiad.CertificateComparedProject {
		unheld = UploadProjectOnly
		refused = func(then string) *failure {
			return fail(http.StatusBadRequest, tiad.KindBadRequest, "upload: %s; %s", unheld, then)
		}
	}
	if _, asks := f.logins[address]; unheld != "" && asks && !(f.keepsLogon && f.keptLogons[address]) {
		delete(f.instanceLogons, address)
		return "", refused("no password was sent and nothing was uploaded")
	}
	if why := f.askLogin(address, password, f.blindTrust); why != "" {
		return "", fail(http.StatusInternalServerError, tiad.KindOperationFailed, "TIA: %s", why)
	}
	s.heldOnline = address
	f.online = append(f.online, "online "+address)
	f.onlinePins = append(f.onlinePins, pin)
	if _, fl := f.releaseOnline(s); fl != nil {
		still := "taking the project offline again after the certificate check failed (" + f.ReleaseOnlineFails + "), so it is STILL ONLINE: close the session; nothing was uploaded"
		if unheld != "" {
			return "", refused(still)
		}
		return "", fail(http.StatusInternalServerError, tiad.KindOperationFailed, "TIA: upload: %s", still)
	}
	if unheld != "" {
		return "", refused("the project was taken offline again and nothing was uploaded")
	}
	return how, nil
}

func notCompared(why string) *failure {
	return fail(http.StatusConflict, tiad.KindCertificateNotCompared, "%s", why)
}

// certificatePin is a validated request's pin in the one form it is
// compared in.
func certificatePin(raw string) string {
	pin, _ := tiad.NormalizeCertificatePin(raw)
	return pin
}
