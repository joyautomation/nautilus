package tiadtest

import (
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/siemens/tiad"
)

// Made-up SHA-256 fingerprints: the CPU's certificate, and a stale pin.
const (
	certCPU   = "0f1e2d3c4b5a69788796a5b4c3d2e1f00f1e2d3c4b5a69788796a5b4c3d2e1f0"
	certStale = "aa55aa55aa55aa55aa55aa55aa55aa55aa55aa55aa55aa55aa55aa55aa55aa55"
)

// notComparedCases are the ways a pin meets a TIA that asks no
// certificate question and that holds it against nothing (#2218): each
// refuses, and says why.
var notComparedCases = []struct {
	name string
	cs   CertificateScript
	says []string
}{
	{"the project holds another", CertificateScript{Project: certCPU}, []string{"compared with nothing", "The TIA project holds the certificate SHA-256 " + certCPU, "pin it instead, or pin none"}},
	{"the project holds none", CertificateScript{}, []string{"compared with nothing", "the project holds none", "pin none"}},
	{"the project's cannot be read", CertificateScript{ProjectFails: "no such attribute"}, []string{"compared with nothing", "could not read", "no such attribute", "pin none"}},
}

// contractPinCompared: a pinned certificate goes through only when it was
// compared with something, and the reply says with what (#2218).
func contractPinCompared(t *testing.T, start Starter) {
	t.Run("Health", func(t *testing.T) {
		if h, err := start(t, Config{}).Client().Health(ctx); err != nil || !h.CertificateCheck {
			t.Fatalf("health: %+v %v, want certificateCheck", h, err)
		}
	})
	t.Run("Download", func(t *testing.T) { contractPinDownload(t, start) })
	t.Run("DryRun", func(t *testing.T) { contractPinDryRun(t, start) })
	t.Run("NoCheckAsked", func(t *testing.T) { contractPinNoCheckAsked(t, start) })
	t.Run("Verify", func(t *testing.T) { contractPinVerify(t, start) })
	t.Run("Online", func(t *testing.T) { contractPinOnline(t, start) })
	t.Run("HardwareLoadForgets", func(t *testing.T) { contractPinHardwareLoad(t, start) })
	t.Run("BlindTrust", func(t *testing.T) { contractPinBlindTrust(t, start) })
	t.Run("Upload", func(t *testing.T) { contractPinUpload(t, start) })
	t.Run("UploadNoPassword", func(t *testing.T) { contractPinUploadNoPassword(t, start) })
	t.Run("UploadStaysOnline", func(t *testing.T) { contractPinUploadStaysOnline(t, start) })
}

func pinnedSoftware(pin string) tiad.DownloadRequest {
	return tiad.DownloadRequest{Address: benchCPU, Software: true, Announced: true, Secrets: BenchDownloadSecrets(),
		Decisions: tiad.Decisions{ResetData: tiad.Yes(), StopCPU: tiad.Yes(), StartAfter: tiad.No(), TrustCertificate: pin}}
}

// wantNotCompared checks err is the pin's refusal and says every text.
func wantNotCompared(t *testing.T, what string, err error, says ...string) {
	t.Helper()
	if tiad.Kind(err) != tiad.KindCertificateNotCompared {
		t.Fatalf("%s: %v, want %s", what, err, tiad.KindCertificateNotCompared)
	}
	for _, s := range says {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("%s: %v, want it to say %q", what, err, s)
		}
	}
}

// contractPinDownload: refused at TIA's first check, before anything is
// answered or loaded, and recorded as not loaded; then each of the three
// ways a pin holds.
func contractPinDownload(t *testing.T, start Starter) {
	a, s := compiledBench(t, start)
	a.SetQuestions(t, []tiad.Question{qStop})
	for _, tc := range notComparedCases {
		a.SetCertificate(t, tc.cs)
		_, err := s.Download(ctx, pinnedSoftware(certStale))
		wantNotCompared(t, tc.name, err, append(tc.says, "nothing was loaded")...)
		if len(tiad.ActingAnswers(err)) != 0 {
			t.Errorf("%s: acting answers %v, want none", tc.name, tiad.ActingAnswers(err))
		}
		list, lerr := a.Client().Deploys(ctx, benchCPU)
		if lerr != nil || len(list.Deploys) == 0 || list.Deploys[0].Status != tiad.DeployNotLoaded {
			t.Fatalf("%s: deploys %+v %v, want the newest not loaded", tc.name, list.Deploys, lerr)
		}
	}
	if n := len(a.Loaded(t)); n != 0 {
		t.Fatalf("a pin compared with nothing loaded %d times", n)
	}
	// Without a pin the same CPU loads, and nothing is claimed.
	a.SetCertificate(t, CertificateScript{Project: certCPU})
	r, err := s.Download(ctx, pinnedSoftware(""))
	if err != nil || r.CertificateCheck != "" {
		t.Fatalf("no pin: %q %v", r.CertificateCheck, err)
	}
	for _, step := range []struct {
		cs   CertificateScript
		want string
	}{
		{CertificateScript{Project: certCPU}, tiad.CertificateComparedProject},
		{CertificateScript{Presented: certCPU}, tiad.CertificateCompared},
		{CertificateScript{Presented: certCPU}, tiad.CertificateComparedEarlier},
	} {
		a.SetCertificate(t, step.cs)
		r, err := s.Download(ctx, pinnedSoftware(certCPU))
		if err != nil || r.CertificateCheck != step.want {
			t.Fatalf("download with %+v: %q %v, want %q", step.cs, r.CertificateCheck, err, step.want)
		}
	}
}

func contractPinDryRun(t *testing.T, start Starter) {
	a, s := compiledBench(t, start)
	a.SetQuestions(t, []tiad.Question{qStop})
	dry := func(pin string) (tiad.DownloadResult, error) {
		req := pinnedSoftware(pin)
		req.DryRun = true
		return s.Download(ctx, req)
	}
	a.SetCertificate(t, CertificateScript{Project: certCPU})
	_, err := dry(certStale)
	wantNotCompared(t, "dry run", err, "nothing was loaded")
	if r, err := dry(certCPU); err != nil || r.CertificateCheck != tiad.CertificateComparedProject {
		t.Fatalf("dry run: %q %v", r.CertificateCheck, err)
	}
	if n := len(a.Loaded(t)); n != 0 {
		t.Fatalf("%d loads", n)
	}
}

// contractPinNoCheckAsked: a TIA that asks no check at all gives the agent
// no moment to cancel, so the load is in doubt, never a success.
func contractPinNoCheckAsked(t *testing.T, start Starter) {
	a, s := compiledBench(t, start)
	a.SetCertificate(t, CertificateScript{Project: certCPU})
	_, err := s.Download(ctx, pinnedSoftware(certStale))
	if !tiad.OutcomeUnknown(err) || !strings.Contains(err.Error(), "compared with nothing") {
		t.Fatalf("a load with no check asked: %v, want outcome_unknown naming the pin", err)
	}
}

func contractPinVerify(t *testing.T, start Starter) {
	a, s := compiledBench(t, start)
	r, err := s.Download(ctx, pinnedSoftware(""))
	if err != nil || r.Deploy == nil {
		t.Fatalf("download: %+v %v", r, err)
	}
	closeFirst(t, s)
	verify := func(pin string) (tiad.VerifyResult, error) {
		return a.Client().VerifyDeploy(ctx, tiad.VerifyRequest{Deploy: r.Deploy.ID, Secrets: BenchLogin, TrustCertificate: pin})
	}
	for _, tc := range notComparedCases {
		a.SetCertificate(t, tc.cs)
		_, err := verify(certStale)
		wantNotCompared(t, tc.name, err, append(tc.says, "verify: ")...)
	}
	for _, step := range []struct {
		pin  string
		cs   CertificateScript
		want string
	}{
		{"", CertificateScript{Project: certCPU}, ""},
		{certCPU, CertificateScript{Project: certCPU}, tiad.CertificateComparedProject},
		{certCPU, CertificateScript{Presented: certCPU}, tiad.CertificateCompared},
		{certCPU, CertificateScript{Presented: certCPU}, tiad.CertificateComparedEarlier},
	} {
		a.SetCertificate(t, step.cs)
		if v, err := verify(step.pin); err != nil || v.Verdict != tiad.VerifyEqual || v.CertificateCheck != step.want {
			t.Fatalf("verify pinning %q with %+v: %+v %v, want equal, %q", step.pin, step.cs, v, err, step.want)
		}
	}
}

// contractPinOnline: a go-online whose pin was compared with nothing is
// taken offline again; one on a project held online leaves it online.
func contractPinOnline(t *testing.T, start Starter) {
	a, s := compiledBenchWith(t, start, Config{UI: true})
	online := func(pin string) (tiad.OnlineResult, error) {
		return s.Online(ctx, tiad.OnlineRequest{Online: true, Secrets: BenchLogin, TrustCertificate: pin})
	}
	var events []string
	for _, tc := range notComparedCases {
		a.SetCertificate(t, tc.cs)
		_, err := online(certStale)
		wantNotCompared(t, tc.name, err, append(tc.says, "taken offline again")...)
		events = append(events, "online "+benchCPU, "offline "+benchCPU)
	}
	if got := a.OnlineEvents(t); !slices.Equal(got, events) {
		t.Fatalf("online events %v, want %v", got, events)
	}
	// Going offline again fails: the refusal says the project is online.
	a.SetReleaseOnlineFails(t, "TIA is busy")
	_, err := online(certStale)
	wantNotCompared(t, "a release that fails", err, "STILL ONLINE", "TIA is busy")
	a.SetReleaseOnlineFails(t, "")
	if _, err := s.Online(ctx, tiad.OnlineRequest{Online: false}); err != nil {
		t.Fatal(err)
	}
	events = append(events, "online "+benchCPU, "offline "+benchCPU)
	a.SetCertificate(t, CertificateScript{Project: certCPU})
	if r, err := online(certCPU); err != nil || r.CertificateCheck != tiad.CertificateComparedProject {
		t.Fatalf("online: %+v %v", r, err)
	}
	events = append(events, "online "+benchCPU)
	_, err = online(certStale)
	wantNotCompared(t, "a stale pin while held", err, "still online")
	if r, err := online(certCPU); err != nil || r.CertificateCheck != tiad.CertificateComparedProject {
		t.Fatalf("the right pin while held: %+v %v", r, err)
	}
	if got := a.OnlineEvents(t); !slices.Equal(got, events) {
		t.Fatalf("online events %v, want %v", got, events)
	}
}

// contractPinHardwareLoad: a hardware load may give the CPU the project's
// certificate, so the one compared before it vouches for no later pin.
// This is how the bench's stale pin came about.
func contractPinHardwareLoad(t *testing.T, start Starter) {
	a, s := compiledBench(t, start)
	a.SetQuestions(t, []tiad.Question{qStop})
	a.SetCertificate(t, CertificateScript{Presented: certStale, Project: certCPU})
	hw := AcceptHardware(pinnedSoftware(certStale))
	hw.Hardware = true
	// One that loads nothing leaves the CPU's certificate as it was.
	declined := hw
	declined.Decisions.StopCPU = tiad.No()
	if _, err := s.Download(ctx, declined); tiad.Kind(err) != tiad.KindDeclined {
		t.Fatalf("a hardware download with the stop declined: %v", err)
	}
	dry := pinnedSoftware(certStale)
	dry.DryRun = true
	if r, err := s.Download(ctx, dry); err != nil || r.CertificateCheck != tiad.CertificateComparedEarlier {
		t.Fatalf("the pin after a hardware download that loaded nothing: %q %v", r.CertificateCheck, err)
	}
	if r, err := s.Download(ctx, hw); err != nil || r.CertificateCheck != tiad.CertificateComparedEarlier {
		t.Fatalf("the hardware load: %q %v", r.CertificateCheck, err)
	}
	_, err := s.Download(ctx, pinnedSoftware(certStale))
	wantNotCompared(t, "the old pin after a hardware load", err, "The TIA project holds the certificate SHA-256 "+certCPU, "restart the agent and pin it instead")
	// Which it takes: TIA still trusts the old one, so its silence would
	// say nothing about the new pin.
	if _, err := s.Download(ctx, pinnedSoftware(certCPU)); tiad.Kind(err) != tiad.KindBadRequest || !strings.Contains(err.Error(), "restart the agent") {
		t.Fatalf("the new pin in the old instance: %v", err)
	}
	if n := len(a.Loaded(t)); n != 1 {
		t.Fatalf("%d loads, want the hardware load only", n)
	}
}

// contractPinBlindTrust: while the TIA instance trusts a certificate
// blindly, TIA's silence may come from that trust, so the project's own
// certificate vouches for nothing.
func contractPinBlindTrust(t *testing.T, start Starter) {
	a, s := compiledBench(t, start)
	a.SetQuestions(t, []tiad.Question{qStop})
	a.SetFingerprint(t, FingerprintScript{AsksTLS: true})
	if _, err := s.Fingerprint(ctx, tiad.FingerprintRequest{TrustUnverifiedCertificate: true}); err != nil {
		t.Fatal(err)
	}
	a.SetCertificate(t, CertificateScript{Project: certCPU})
	req := pinnedSoftware(certCPU)
	req.Decisions.AcceptBlindTrust = tiad.Yes()
	_, err := s.Download(ctx, req)
	wantNotCompared(t, "a pin beside a blind trust", err, "blindly")
	if n := len(a.Loaded(t)); n != 0 {
		t.Fatalf("%d loads", n)
	}
	// A pin TIA compares after the blind trust holds, for the compare after
	// the load too.
	shown := pinnedSoftware(strings.Repeat("ab12cd34", 8))
	shown.Decisions.AcceptBlindTrust = tiad.Yes()
	a.SetQuestions(t, []tiad.Question{qCert, qStop})
	if r, err := s.Download(ctx, shown); err != nil || r.CertificateCheck != tiad.CertificateCompared {
		t.Fatalf("a pin compared after a blind trust: %q %v", r.CertificateCheck, err)
	}
	a.SetQuestions(t, []tiad.Question{qStop})
	if r, err := s.Download(ctx, shown); err != nil || r.CertificateCheck != tiad.CertificateComparedEarlier {
		t.Fatalf("the same pin again: %q %v", r.CertificateCheck, err)
	}
	// One compared before a blind trust does not.
	b, s2 := compiledBench(t, start)
	b.SetQuestions(t, []tiad.Question{qCert, qStop})
	if r, err := s2.Download(ctx, shown); err != nil || r.CertificateCheck != tiad.CertificateCompared {
		t.Fatalf("a pin compared: %q %v", r.CertificateCheck, err)
	}
	b.SetQuestions(t, []tiad.Question{qStop})
	b.SetFingerprint(t, FingerprintScript{AsksTLS: true})
	if _, err := s2.Fingerprint(ctx, tiad.FingerprintRequest{TrustUnverifiedCertificate: true}); err != nil {
		t.Fatal(err)
	}
	_, err = s2.Download(ctx, shown)
	wantNotCompared(t, "a pin compared before a blind trust", err, "blindly")
}

func pinnedUpload(pin string) tiad.UploadRequest {
	return tiad.UploadRequest{Secrets: BenchLogin, TrustCertificate: pin}
}

// contractPinUpload: an upload's pin is compared going online, before the
// upload, by the rules of every other pin; one that does not hold leaves
// the project as it was, and one that does makes no device pin.
func contractPinUpload(t *testing.T, start Starter) {
	a, s := compiledBench(t, start)
	a.SetQuestions(t, []tiad.Question{qStop})
	var events []string
	for _, tc := range notComparedCases {
		a.SetCertificate(t, tc.cs)
		_, err := s.UploadWith(ctx, pinnedUpload(certStale))
		wantNotCompared(t, tc.name, err, append(tc.says, "taken offline again and nothing was uploaded")...)
		events = append(events, "online "+benchCPU, "offline "+benchCPU)
	}
	// The project's own certificate goes with the station an upload
	// replaces, so TIA would not trust the CPU any more (bench): refused
	// before the project changes.
	a.SetCertificate(t, CertificateScript{Project: certCPU})
	if _, err := s.UploadWith(ctx, pinnedUpload(certCPU)); tiad.Kind(err) != tiad.KindBadRequest || !strings.Contains(err.Error(), UploadProjectOnly+"; the project was taken offline again and nothing was uploaded") {
		t.Fatalf("the project's own certificate: %v", err)
	}
	events = append(events, "online "+benchCPU, "offline "+benchCPU)
	// Another certificate, and a blind trust beside a pin, for a CPU that presents one.
	a.SetCertificate(t, CertificateScript{Presented: certCPU})
	if _, err := s.UploadWith(ctx, pinnedUpload(certStale)); tiad.Kind(err) != tiad.KindOperationFailed || !strings.Contains(err.Error(), "not the pinned") {
		t.Fatalf("another certificate: %v", err)
	}
	both := pinnedUpload(certCPU)
	both.Secrets, both.TrustUnverifiedCertificate = nil, true
	if _, err := s.UploadWith(ctx, both); tiad.Kind(err) != tiad.KindBadRequest || !strings.Contains(err.Error(), "exclude each other") {
		t.Fatalf("a pin and a blind trust: %v", err)
	}
	if status, b := rawJSON(t, a.Client(), "POST", "/v1/sessions/"+s.ID+"/upload", map[string]any{"trustCertificate": "ab"}); status != 400 {
		t.Fatalf("a malformed pin: HTTP %d %s", status, b)
	}
	// None of them touched the project: it is still compiled and saves.
	if _, err := s.Save(ctx, false); err != nil {
		t.Fatalf("a save after refused pins: %v", err)
	}
	dry := pinnedSoftware("")
	dry.DryRun = true
	a.SetCertificate(t, CertificateScript{})
	if _, err := s.Download(ctx, dry); err != nil {
		t.Fatalf("a dry run after refused pins: %v", err)
	}
	for _, step := range []struct {
		cs     CertificateScript
		want   string
		online bool
	}{
		{CertificateScript{Presented: certCPU, Project: certStale}, tiad.CertificateCompared, true},
		{CertificateScript{Project: certCPU}, tiad.CertificateComparedEarlier, false},
	} {
		a.SetCertificate(t, step.cs)
		r, err := s.UploadWith(ctx, pinnedUpload(certCPU))
		if err != nil || r.CertificateCheck != step.want || r.Pin != tiad.PinNone || r.BlindTrust != nil || len(r.TrustedBlindly) != 0 {
			t.Fatalf("upload with %+v: %+v %v, want %q and no device pin", step.cs, r, err, step.want)
		}
		if step.online {
			events = append(events, "online "+benchCPU, "offline "+benchCPU)
		}
	}
	if got := a.OnlineEvents(t); !slices.Equal(got, events) {
		t.Fatalf("online events %v, want %v", got, events)
	}
	// The instance trusts certCPU now: another pin could not be compared.
	if _, err := s.UploadWith(ctx, pinnedUpload(certStale)); tiad.Kind(err) != tiad.KindBadRequest || !strings.Contains(err.Error(), "restart the agent") {
		t.Fatalf("another pin in an instance that trusts one: %v", err)
	}
	if ps := pinsOf(t, a.Client()); len(ps) != 0 {
		t.Fatalf("a pinned upload made device pins %+v", ps)
	}
	// Without a pin the device pin is made as ever; a pinned upload then
	// checks it.
	if r, err := s.UploadWith(ctx, pinnedUpload("")); err != nil || r.Pin != tiad.PinFirstTrust || r.CertificateCheck != "" {
		t.Fatalf("an upload without a pin: %+v %v", r, err)
	}
	if r, err := s.UploadWith(ctx, pinnedUpload(certCPU)); err != nil || r.Pin != tiad.PinMatched {
		t.Fatalf("a pinned upload of a CPU with a device pin: %+v %v", r, err)
	}
	a.SetDevice(t, tiad.DeviceIdentity{Order: "6ES7 510-1DK03-0AB0", Firmware: "V3.2"}, false)
	if _, err := s.UploadWith(ctx, pinnedUpload(certCPU)); tiad.Kind(err) != tiad.KindDeviceChanged {
		t.Fatalf("a pinned upload of another device: %v", err)
	}
}

// contractPinUploadNoPassword: no upload that refuses its certificate
// sends the password. The scripted TIA keeps a logon, so a compare without
// a password goes through once any call before it sent the right one.
func contractPinUploadNoPassword(t *testing.T, start Starter) {
	a, s := compiledBench(t, start)
	hw := AcceptHardware(pinnedSoftware(""))
	hw.Hardware = true
	if r, err := s.Download(ctx, hw); err != nil || !r.Downloaded {
		t.Fatalf("the load that turns access control on: %+v %v", r, err)
	}
	a.SetLogon(t, LogonScript{KeepsLogon: true})
	notSent := func(what string) {
		t.Helper()
		a.SetCertificate(t, CertificateScript{})
		if _, err := s.Compare(ctx); err == nil || !strings.Contains(err.Error(), LoginNoPassword) {
			t.Fatalf("%s: a compare without the password: %v, want TIA to ask for one", what, err)
		}
	}
	for _, tc := range notComparedCases {
		a.SetCertificate(t, tc.cs)
		_, err := s.UploadWith(ctx, pinnedUpload(certStale))
		wantNotCompared(t, tc.name, err, append(tc.says, "no password was sent and nothing was uploaded")...)
		notSent(tc.name)
	}
	a.SetCertificate(t, CertificateScript{Project: certCPU})
	if _, err := s.UploadWith(ctx, pinnedUpload(certCPU)); tiad.Kind(err) != tiad.KindBadRequest || !strings.Contains(err.Error(), UploadProjectOnly+"; no password was sent and nothing was uploaded") {
		t.Fatalf("the project's own certificate: %v", err)
	}
	notSent("the project's own certificate")
	a.SetCertificate(t, CertificateScript{Presented: certCPU})
	if _, err := s.UploadWith(ctx, pinnedUpload(certStale)); tiad.Kind(err) != tiad.KindOperationFailed {
		t.Fatalf("another certificate: %v", err)
	}
	notSent("another certificate")
	a.SetCertificate(t, CertificateScript{Presented: certCPU})
	if _, err := s.UploadWith(ctx, pinnedUpload("")); tiad.Kind(err) != tiad.KindOperationFailed || !strings.Contains(err.Error(), "trust the TLS certificate of PLC_1") {
		t.Fatalf("no pin for a CPU that needs one: %v", err)
	}
	notSent("no pin")
	// The right one logs on, and what it sent is what notSent looks for.
	a.SetCertificate(t, CertificateScript{Presented: certCPU})
	if r, err := s.UploadWith(ctx, pinnedUpload(certCPU)); err != nil || r.CertificateCheck != tiad.CertificateCompared || r.Pin != tiad.PinNone {
		t.Fatalf("the right pin: %+v %v", r, err)
	}
	if _, err := s.Compare(ctx); err != nil && strings.Contains(err.Error(), LoginNoPassword) {
		t.Fatalf("the logon was not kept, so this test shows nothing: %v", err)
	}
}

// contractPinUploadStaysOnline: when the project cannot be taken offline
// after the check, nothing is uploaded, whether the pin held or not, and
// the session stays held, to be closed again.
func contractPinUploadStaysOnline(t *testing.T, start Starter) {
	for _, pin := range []string{certStale, certCPU} {
		a, s := compiledBench(t, start)
		if pin == certCPU {
			a.SetCertificate(t, CertificateScript{Presented: certCPU})
		}
		a.SetReleaseOnlineFails(t, "TIA is busy")
		_, err := s.UploadWith(ctx, pinnedUpload(pin))
		want := tiad.KindOperationFailed
		if pin == certStale {
			want = tiad.KindCertificateNotCompared
		}
		if tiad.Kind(err) != want || !strings.Contains(err.Error(), "STILL ONLINE") || !strings.Contains(err.Error(), "nothing was uploaded") {
			t.Fatalf("pin %s: %v, want %s", pin, err, want)
		}
		if _, err := s.UploadWith(ctx, pinnedUpload(pin)); tiad.Kind(err) != tiad.KindBusy || !strings.Contains(err.Error(), "close the session") {
			t.Fatalf("pin %s: an upload while still online: %v", pin, err)
		}
		dry := pinnedSoftware("")
		dry.DryRun = true
		for _, req := range []tiad.DownloadRequest{dry, pinnedSoftware("")} {
			if _, err := s.Download(ctx, req); tiad.Kind(err) != tiad.KindBusy {
				t.Fatalf("pin %s: a download while still online (dry run %v): %v", pin, req.DryRun, err)
			}
		}
		a.SetReleaseOnlineFails(t, "")
		closeFirst(t, s)
		if got := a.OnlineEvents(t); !slices.Equal(got, []string{"online " + benchCPU, "offline " + benchCPU}) {
			t.Fatalf("pin %s: online events %v", pin, got)
		}
	}
}
