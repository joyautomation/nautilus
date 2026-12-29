// Package tiadtest is an in-memory tiad: the agent's HTTP contract
// (docs/design/siemens-ide.md §3) without TIA Portal behind it. It enforces
// the rules a caller can get wrong (the token, the work-dir sandbox, the
// target allowlist, station validation, compile-before-download and the
// download decision rule) and scripts what only TIA knows: the
// pre-download questions, the compile result and the online compare.
//
// It is the executable half of the contract. The C# agent must answer the
// same requests the same way; where the two disagree, the brief decides
// and one of them is fixed.
package tiadtest

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"maps"
	"mime"
	"net/http"
	"net/http/httptest"
	"path"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/siemens/station"
	"github.com/joyautomation/nautilus/siemens/tiad"
)

// Fake is one fake agent. Set the exported fields before serving; read
// what happened through the accessor methods.
type Fake struct {
	// Token is the bearer token every request must carry. New sets a
	// random one; the agent never runs without a token, and neither does
	// the fake (an empty Token refuses every request).
	Token string
	// Targets are the CPU addresses downloads may go to (TIAD_TARGETS).
	Targets []string
	// ReleaseOnlineFails makes taking a project offline fail inside TIA's
	// side with this message: the project stays held online, and a close
	// fails, leaving the session (the agent's broken close).
	ReleaseOnlineFails string
	// OldCertificateCheck makes health say what an agent older than #2218
	// says: nothing of a pinned certificate's check.
	OldCertificateCheck bool
	// VerifyCloseError makes a verify fail to close its session: the
	// session is kept and the reply's closeError says so (the verdict
	// stands), as the agent's does when TIA is busy closing it.
	VerifyCloseError string
	// UI is TIAD_UI=1: TIA Portal runs with its user interface, so a show
	// opens a block in its editor (Shown), and every download is refused.
	UI bool
	// projectXML and uploadXML: SetExportXML.
	projectXML, uploadXML map[string][]byte

	// UploadCPUError makes an upload succeed without its CPU: the agent's
	// upload whose read of the project's CPU failed (cpuError).
	UploadCPUError string
	// Gates are what probe reports. Empty means every gate passes. Any
	// gate that blocks (tiad.Gate.Blocks: failed, or a state it does not
	// know) makes every TIA call fail with kind "gate"; an unknown one
	// does not. Set them with SetGates, which derives OK from State.
	Gates []tiad.Gate
	// PreDownload scripts TIA's pre-download checks. Nil means none.
	PreDownload func(tiad.DownloadRequest) []tiad.Question
	// CompileResult is what compile returns. Zero means success. A result
	// with errors fails the call with kind "compile_failed".
	CompileResult tiad.CompileResult
	// CompareResult, when set, is what compare returns. Otherwise the
	// project equals the CPU exactly when this session's project is the
	// last one downloaded to the station's CPU and has not changed since.
	CompareResult *tiad.CompareResult
	// Device is the CPU's identity, as an upload and an online read
	// report it. Zero means BenchDevice.
	Device tiad.DeviceIdentity
	// SeamReserveBeforeRetire is the agent's test seam: a session is
	// reserved between a close and its retire check, so the retire's
	// "no session left" guard holds.
	SeamReserveBeforeRetire bool
	// NoIdentify makes the fake's TIA side one that cannot read a CPU's
	// identity online, as tiad.Openness cannot yet: online calls to a
	// pinned CPU then fail with device_unverified.
	NoIdentify bool
	// OtherBlocks are program blocks every project holds outside any
	// group nautilus imports into, besides Main at the root (a
	// customer's group, a probe): a software import reports them with
	// Main in its foreign list (#1326). OmitForeign makes the import
	// report no foreign list at all, as an agent older than #1326.
	OtherBlocks []tiad.ForeignBlock
	OmitForeign bool

	// policy is the projects' password policy for local users (nil:
	// TIA's default), uploadAccess the access control an upload brings
	// ("": Disabled). Set them with SetAccess.
	policy       *PasswordPolicy
	uploadAccess string
	uploadWeb    bool
	// uploadAnonymous: an upload brings an active anonymous user.
	uploadAnonymous      bool
	uploadAnonymousRoles []AnonymousRoleScript
	// turnOnPending holds the projects marked turn-on pending (the
	// agent's TurnOnRule.MarkerSuffix files).
	turnOnPending map[string]bool
	// rightsOnlyWhenOn: AccessScript.RightsOnlyWhenOn.
	rightsOnlyWhenOn bool
	uploadUsers      []string
	accessRecords    string

	// fingerprint scripts the fingerprint reads (SetFingerprint).
	// tlsTrusted is set once the fake's TIA answered a TLS question
	// trusted: as TIA does, it asks none again. blindTrust is the agent's
	// record of it (BlindTrust). loads and hardwareLoads count the loads
	// of each CPU, for its fingerprint.
	fingerprint   FingerprintScript
	tlsTrusted    bool
	blindTrust    *tiad.BlindTrust
	loads         map[string]int
	hardwareLoads map[string]int
	// logins is the password of the user "nautilus" on each CPU whose
	// access control a hardware load turned on, as that load left it:
	// going online to such a CPU asks credentials (askLogin).
	logins map[string]string
	// keepsLogon and credentialsAfterChecks script the fake's TIA
	// (SetLogon): it keeps a logon for its instance's life (keptLogons,
	// the CPUs it logged on to), and a download asks its checks before
	// credentials. instanceLogons is the agent's InstanceLogons: the
	// password of the last equal compare that logged on to each CPU in
	// this instance (the agent keeps only an HMAC of it).
	// answered is the agent's InstanceLogons.AnsweredBefore: the CPUs
	// tiad answered credentials for in this instance.
	keepsLogon, credentialsAfterChecks bool
	// importReplacesForeign: SetImportReplacesForeign.
	importReplacesForeign bool
	// obImportIgnoresClass: SetOBImportIgnoresClass.
	obImportIgnoresClass bool
	// types: SetTypes.
	types          TypesScript
	keptLogons     map[string]bool
	instanceLogons map[string]string
	answered       map[string]bool

	// deployRecs is the deploy record, oldest first, each intent with its
	// outcome once written; archives the archived projects by sha256;
	// archiveFails, when set, fails every archive (SetArchiveFails).
	deployRecs []*tiad.Deploy
	archives   map[string][]byte
	// archived is what each archive holds, by its sha256 (a retrieve
	// restores it); loadedArchive the sha256 of the archive each CPU's
	// last load was archived as, "" for a load with none, "outside" for
	// one made without the agent (LoadOutside).
	archived      map[string]archivedProject
	loadedArchive map[string]string
	// savedArchives is what each archive a save wrote holds, by sha256.
	savedArchives map[string]savedProject
	archiveFails  string
	archiveN      int
	// unreadableLines is what the deploy list reports (SetUnreadableLines).
	unreadableLines int
	// layoutScript is SetLayout; verifiedLoads each CPU's verify that
	// found it equal to its newest load (the layout gate's proof).
	layoutScript  LayoutScript
	verifiedLoads map[string]verifiedLoad
	// loadGen counts each CPU's downloads that may have reached it (the
	// agent's loadGen): an adopt baseline stands only at its count.
	loadGen map[string]int
	// routes are the routes registered, "METHOD /pattern" (GET
	// /v1/test/routes, as tiad-fake's seam).
	routes []string

	mu        sync.Mutex
	pins      map[string]tiad.DeviceIdentity // CPU address → device pin
	files     map[string][]byte
	gsd       map[string]bool
	sessions  map[string]*session
	next      int
	downloads []Download
	// verifies are the verify requests, secrets left out, in order.
	verifies    []tiad.VerifyRequest
	shown       []string
	online      []string // "online <address>" / "offline <address>", in order
	certificate CertificateScript
	certTrusts  map[string]certTrust
	onlinePins  []string          // each go-online's trustCertificate, normalized (OnlinePins)
	loaded      map[string]string // CPU address → session that last downloaded
	// saved is what a saved project holds besides its file: its CPU, the
	// devices besides it and its protection, restored when it is opened.
	saved  map[string]savedProject
	claims map[string]string // CPU address → the session that claimed it (one project per CPU)
	mux    *http.ServeMux
	once   sync.Once
}

type session struct {
	// deviceAttested is the device attestation the session's latest
	// download (or dry run) check rested on, for its response and record.
	deviceAttested *tiad.DeviceAttestationRecord
	id, project    string
	// heldOnline is the address an online call holds the project online
	// to, "" when offline (the agent's Session.HeldOnline).
	heldOnline string
	// untouched: opened, and nothing but compare or export ran
	// on it since (tiad.UntouchedKeeps); adopted is the adopt baseline an
	// equal compare of it took (#1347).
	untouched bool
	adopted   *fakeAdopt
	// adoptRefused is why the last compare that asked for an adopt
	// baseline took none.
	adoptRefused string
	// guard is the directory a created project owns, "projects/<name>/".
	guard   string
	station *tiad.Station
	blocks  []tiad.Block
	// decls is each imported block's declaration part (layoutDecl), by
	// lower-cased name: the fake's layout is made from it.
	decls    map[string]string
	compiled bool
	// changed is true until a download loads the project as it is.
	changed bool
	// uploaded is true after an upload: the project no longer matches
	// its spec until one is applied again.
	uploaded bool
	// protection is the CPU's configuration protection as the project
	// holds it (one of the Protection* states), protectedWith the
	// password it was protected with.
	protection, protectedWith string
	// cpu is the project's CPU (nil: none), others the devices besides
	// its station, kept the ones the last apply kept as found.
	cpu    *tiad.ProjectCPU
	others []tiad.KeptDevice
	kept   []tiad.KeptDevice
	// accessControl is the CPU's access control (one of the Access*
	// states), access the project's users and roles, made what applies on
	// this session made in them (an upload removes exactly that).
	accessControl string
	access        access
	made          accessMade
	// webServer is the CPU's web server: off on a new CPU and after an
	// upload (the bench CPU's), on only over access control on; webHTTPS
	// its WebserverHttpsOnly.
	webServer, webHTTPS bool
	// accessSet is set once an apply on this session asked for
	// fullAccessUser: user-management keep is refused from then on.
	accessSet bool
	// recordOnly is set once an apply on this session asked for
	// fullAccessRecordOnly (the agent's Session.AccessRecordOnly).
	recordOnly bool
	// turnOn is set once an apply on this session turned a kept CPU's
	// access control on (accessControlTurnOn), failed or not, and
	// turnOnLoaded once a download on it then loaded (the agent's
	// Session.AccessTurnOn, AccessTurnOnLoaded).
	turnOn, turnOnLoaded bool
	// turnOnTried: a gated download reached the deploy record, or the
	// session opened a project marked turn-on pending (the agent's
	// Session.AccessTurnOnTried).
	turnOnTried bool
	// uploadedFrom is the address this session last uploaded from
	// successfully, "" for none (the agent's Session.UploadedFrom): a
	// later apply keeps it, a new upload clears it when it starts.
	uploadedFrom string
	// unclean is set while an apply or upload runs and stays set when it
	// fails part-way: a later apply or save refuses.
	unclean bool
	// groups is each imported block's group, by lower-cased name;
	// mainReplaced is set once an import replaced Main [OB1]
	// (SetImportReplacesForeign); foreignChanged once an import changed a
	// block outside its group: nothing clears it, and save, the deploy
	// archive and another import refuse (the agent's ForeignChanged).
	groups         map[string]string
	mainReplaced   bool
	foreignChanged bool
	// importGroup is the session's last import's group (the agent's
	// Session.ImportGroup: a compile then checks what lies outside it);
	// typeModified is each data type's modified date once something moved
	// it, by lower-cased name.
	importGroup  string
	typeModified map[string]string
	// obInfo is each imported OB's class, number and cycle, by lower-cased
	// name, as TIA keeps them across a source that replaces its body.
	obInfo map[string]projectBlock
	// archive is the sha256 of the deploy archive made for the download
	// running, "" for none.
	archive string
	// node is the CPU's interface node as the project holds it (what an
	// apply writes); restored the sha256 of the loaded deploy archive the
	// project is, as long as it is unchanged (an adopt from it, a save
	// after its load): it compares equal to a CPU still holding that load.
	node     projectNode
	restored string
}

// savedProject is the hardware a saved project holds, as TIA keeps it.
type savedProject struct {
	cpu                       *tiad.ProjectCPU
	others                    []tiad.KeptDevice
	protection, protectedWith string
	accessControl             string
	access                    access
	webServer, webHTTPS       bool
	// blocks, groups and obInfo are its program blocks, as TIA keeps
	// them in the project: a deploy that opens it again sees its cyclic
	// interrupt OBs kept or recreated, and prune finds the blocks.
	blocks []tiad.Block
	groups map[string]string
	obInfo map[string]projectBlock
	decls  map[string]string
	// node and restored are the session's (session.node, .restored).
	node     projectNode
	restored string
}

// UploadedCPUName and UploadedIODevice are what the fake's upload brings
// besides the CPU's identity: tiad-fake's UploadedCpuName and
// UploadedIoDevice.
const UploadedCPUName = "PLC_1"

// UploadedIODevice is the IO device an upload brings beside the CPU's
// station, as the S2a upload brought one.
func UploadedIODevice() tiad.KeptDevice {
	return tiad.KeptDevice{Name: "io-device-up", ProfinetName: "io-device-up", Address: "192.0.2.30"}
}

// sameFirmware is CpuReuse.SameFirmware: exact, a leading "V" aside.
func sameFirmware(a, b string) bool {
	return strings.TrimPrefix(a, "V") == strings.TrimPrefix(b, "V")
}

func uncleanFailure(what string) *failure {
	return fail(http.StatusConflict, tiad.KindUncleanSession,
		"an apply or upload on this session failed part-way, so its project matches no spec and tiad trusts nothing in it; %s is refused: close this session without saving, then open the saved project again or create it anew", what)
}

// decideCPU is CpuReuse.Decide and CpuReuse.Collides: create, reuse, or
// a refusal naming the fix.
func (s *session) decideCPU(st tiad.Station) (reuse bool, fl *failure) {
	if s.unclean {
		return false, uncleanFailure("an apply")
	}
	if s.cpu == nil {
		return false, nil
	}
	pc := *s.cpu
	var diff []string
	if pc.Name != st.CPU.Name {
		diff = append(diff, fmt.Sprintf("name %q, not %q", pc.Name, st.CPU.Name))
	}
	if pc.Order != st.CPU.Order {
		diff = append(diff, fmt.Sprintf("order %q, not %q", pc.Order, st.CPU.Order))
	}
	if !sameFirmware(pc.Firmware, st.CPU.Firmware) {
		diff = append(diff, fmt.Sprintf("firmware %q, not %q", pc.Firmware, st.CPU.Firmware))
	}
	if len(diff) > 0 {
		return false, &failure{status: http.StatusConflict, kind: tiad.KindCPUMismatch,
			msg:  "the project's CPU has " + strings.Join(diff, ", ") + "; tiad never replaces a project's CPU on an apply: to keep it, apply a spec whose cpu name, order and firmware are the project's (in this error's data); to make a new CPU, create the project again (POST /v1/projects)",
			data: map[string]any{"cpu": pc}}
	}
	names := map[string]bool{strings.ToLower(st.CPU.Name): true, strings.ToLower(st.CPU.ProfinetName): true}
	addresses := map[string]bool{st.CPU.Address: true}
	if st.Profinet != nil {
		for _, d := range st.Profinet.Devices {
			names[strings.ToLower(d.Name)] = true
			if d.Address != "" {
				addresses[d.Address] = true
			}
		}
	}
	delete(names, "")
	var bad []string
	for _, k := range s.others {
		if names[strings.ToLower(k.Name)] || (k.ProfinetName != "" && names[strings.ToLower(k.ProfinetName)]) || (k.Address != "" && addresses[k.Address]) {
			bad = append(bad, describeKept(k))
		}
	}
	if len(bad) > 0 {
		return false, &failure{status: http.StatusConflict, kind: tiad.KindCPUMismatch,
			msg:  "the project keeps device(s) " + strings.Join(bad, "; ") + " that share a name or an address with the spec; tiad does not configure PROFINET IO devices yet and will not let two coexist: change the spec, or remove the device in the project",
			data: map[string]any{"cpu": pc, "keptDevices": s.others}}
	}
	return true, nil
}

// keptList is kept as the agent lists it: never null.
func keptList(kept []tiad.KeptDevice) []tiad.KeptDevice {
	if kept == nil {
		return []tiad.KeptDevice{}
	}
	return kept
}

// describeKept is KeptDevice.Describe.
func describeKept(k tiad.KeptDevice) string {
	d := strconv.Quote(k.Name)
	if k.ProfinetName != "" {
		d += " profinetName=" + strconv.Quote(k.ProfinetName)
	}
	if k.Address != "" {
		d += " address=" + strconv.Quote(k.Address)
	}
	return d
}

// keptNote is CpuReuse.KeptNote.
func keptNote(kept []tiad.KeptDevice) string {
	if len(kept) == 0 {
		return ""
	}
	var ds []string
	for _, k := range kept {
		ds = append(ds, describeKept(k))
	}
	return "the project's other devices are kept as found (tiad does not configure PROFINET IO devices yet), and a download loads them too: " + strings.Join(ds, "; ")
}

// The CPU's configuration protection as a project holds it: TIA's
// MasterSecretConfiguration names. ProtectionAbsent is a CPU without one.
const (
	ProtectionNone            = "None"
	ProtectionWithoutPassword = "WithoutPassword"
	ProtectionWithPassword    = "WithPassword"
	ProtectionAbsent          = ""
)

// NotConfigured is how TIA fails a hardware compile of a FW 3.1 CPU whose
// configuration protection is not set up.
const NotConfigured = "Password for confidential PLC configuration data is not configured in the PLC."

const (
	actNothing               = ""
	actProtect               = "protect"
	actProtectThenUnprotect  = "protect-then-unprotect"
	actUnprotectWithPassword = "unprotect-with-password"
)

// planProtection is tiad.Openness's rule (ConfigProtection.Plan in
// tools/tiad/core/TiaRules.cs), with its messages: the action that takes
// the project's state to what want asks, or a refusal naming the fix.
func planProtection(current, want string, havePassword bool) (string, *failure) {
	bad := func(f string, a ...any) (string, *failure) {
		return "", fail(http.StatusBadRequest, tiad.KindBadRequest, f, a...)
	}
	if want == tiad.ProtectKeep {
		if current == ProtectionWithoutPassword {
			return bad("the project's CPU has its configuration protection not set up (TIA's default for a new CPU, which does not compile), so keep has nothing to keep: set cpu.configurationProtection to password or none")
		}
		return actNothing, nil
	}
	if current == ProtectionAbsent {
		return bad("cpu.configurationProtection is %s, and the project's CPU has no configuration protection (firmware 3.1 and later have it): set it to keep", want)
	}
	if current != ProtectionNone && current != ProtectionWithoutPassword && current != ProtectionWithPassword {
		return bad("the project's CPU has its configuration protection in a state tiad does not know (%q); nothing was changed", current)
	}
	if want == tiad.ProtectPassword {
		if !havePassword {
			return bad("cpu.configurationProtection is password, and secrets.configurationPassword is empty (it comes from the secret store, never the spec)")
		}
		if current == ProtectionWithPassword {
			return actNothing, nil
		}
		return actProtect, nil
	}
	switch current {
	case ProtectionNone:
		return actNothing, nil
	case ProtectionWithoutPassword:
		return actProtectThenUnprotect, nil
	}
	if !havePassword {
		return bad("the project's CPU has its configuration protected by a password; turning that off needs it in secrets.configurationPassword")
	}
	return actUnprotectWithPassword, nil
}

// protectionNote is ConfigProtection.Note: password on a CPU already
// protected leaves it, and its password, as they are.
func protectionNote(current, want string) string {
	if current != ProtectionWithPassword || want != tiad.ProtectPassword {
		return ""
	}
	return "the CPU's configuration protection was already on and is left as it is: TIA cannot check its password offline, so a changed secrets.configurationPassword does not reach the project, and a download asks for the password the project holds; to change it, apply none with the old password, then password with the new one"
}

// protect applies cpu.configurationProtection to s's project the way
// TIA's configurator behaves, from the project's state.
func (s *session) protect(want, password string) *failure {
	act, fl := planProtection(s.protection, want, password != "")
	if fl != nil {
		return fl
	}
	tia := func(msg string) *failure {
		return fail(http.StatusInternalServerError, tiad.KindOperationFailed, "TIA: %s", msg)
	}
	switch act {
	case actProtect:
		s.protection, s.protectedWith = ProtectionWithPassword, password
	case actUnprotectWithPassword:
		if password != s.protectedWith {
			return tia("The password is not correct.")
		}
		s.protection, s.protectedWith = ProtectionNone, ""
	case actProtectThenUnprotect:
		s.protection = ProtectionNone
	}
	return nil
}

// Download records one real download. Secrets are never recorded.
type Download struct {
	Session string
	Request tiad.DownloadRequest
	State   string
	// EveryBlock: the load took the whole program (the agent's
	// DownloadOptions.Software), not only what changed.
	EveryBlock bool
}

// New returns an empty fake with a random token.
func New() *Fake { return &Fake{Token: RandomToken()} }

// RandomToken is a fresh bearer token.
func RandomToken() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// Serve starts the fake on a loopback port, closed when the test ends, and
// returns a client for it.
func (f *Fake) Serve(t testing.TB) (*httptest.Server, *tiad.Client) {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return srv, tiad.New(srv.URL, f.Token)
}

// SetGates replaces what probe reports while the fake is serving. Nil
// means every gate passes. OK is derived from State, as the agent derives
// it: true only in state ok.
func (f *Fake) SetGates(gates []tiad.Gate) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Gates = append([]tiad.Gate(nil), gates...)
	for i := range f.Gates {
		f.Gates[i].OK = f.Gates[i].State == tiad.GateOK
	}
}

// SetCompileResult replaces what compile returns while the fake is
// serving.
func (f *Fake) SetCompileResult(r tiad.CompileResult) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.CompileResult = r
}

// SetQuestions makes every download ask qs while the fake is serving.
func (f *Fake) SetQuestions(qs []tiad.Question) {
	f.mu.Lock()
	defer f.mu.Unlock()
	qs = append([]tiad.Question(nil), qs...)
	f.PreDownload = func(tiad.DownloadRequest) []tiad.Question { return append([]tiad.Question(nil), qs...) }
}

// Downloads returns every real download so far.
func (f *Fake) Downloads() []Download {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Download(nil), f.downloads...)
}

// Verifies returns every verify request so far, its secrets left out.
func (f *Fake) Verifies() []tiad.VerifyRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]tiad.VerifyRequest(nil), f.verifies...)
}

// File returns a work-dir file.
func (f *Fake) File(p string) ([]byte, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.files[p]
	return b, ok
}

// Station returns the station spec a session's project holds.
func (f *Fake) Station(sessionID string) (tiad.Station, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.sessions[sessionID]
	if !ok || s.station == nil {
		return tiad.Station{}, false
	}
	return *s.station, true
}

// Shown is every block a show opened in TIA's editor, as "group/name"
// ("name" at the root), in order.
func (f *Fake) Shown() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.shown...)
}

// Blocks returns the blocks a session's project holds, sorted by name.
func (f *Fake) Blocks(sessionID string) []tiad.Block {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.sessions[sessionID]
	if !ok {
		return nil
	}
	return append([]tiad.Block(nil), s.blocks...)
}

// --- HTTP ----------------------------------------------------------------------

type failure struct {
	status int
	kind   string
	msg    string
	data   any
}

func fail(status int, kind, f string, a ...any) *failure {
	return &failure{status: status, kind: kind, msg: fmt.Sprintf(f, a...)}
}

type handler func(r *http.Request) (any, *failure)

func (f *Fake) init() {
	f.once.Do(func() {
		f.files = map[string][]byte{}
		f.gsd = map[string]bool{}
		f.sessions = map[string]*session{}
		f.loaded = map[string]string{}
		f.claims = map[string]string{}
		f.pins = map[string]tiad.DeviceIdentity{}
		f.loads = map[string]int{}
		f.hardwareLoads = map[string]int{}
		f.logins = map[string]string{}
		f.keptLogons = map[string]bool{}
		f.instanceLogons = map[string]string{}
		f.answered = map[string]bool{}
		f.archives = map[string][]byte{}
		f.archived = map[string]archivedProject{}
		f.savedArchives = map[string]savedProject{}
		f.loadedArchive = map[string]string{}
		mux := http.NewServeMux()
		m := routeList{mux: mux, f: f}
		m.HandleFunc("GET /v1/test/routes", f.wrap(f.testRoutes, false))
		m.HandleFunc("GET /v1/health", f.wrap(f.health, false))
		m.HandleFunc("GET /v1/probe", f.wrap(f.probe, false))
		m.HandleFunc("GET /v1/files", f.wrap(f.listFiles, false))
		m.HandleFunc("PUT /v1/files/{path...}", f.wrap(f.putFile, false))
		m.HandleFunc("GET /v1/files/{path...}", f.getFile)
		m.HandleFunc("DELETE /v1/files/{path...}", f.wrap(f.deleteFile, false))
		m.HandleFunc("POST /v1/gsd/install", f.wrap(f.installGSD, true))
		m.HandleFunc("POST /v1/projects", f.wrap(f.createProject, true))
		m.HandleFunc("POST /v1/projects/adopt", f.wrap(f.adoptProject, true))
		m.HandleFunc("POST /v1/sessions", f.wrap(f.openSession, true))
		m.HandleFunc("GET /v1/sessions", f.wrap(f.listSessions, false))
		m.HandleFunc("DELETE /v1/sessions/{id}", f.wrap(f.closeSession, false))
		m.HandleFunc("PUT /v1/sessions/{id}/station", f.wrap(f.applyStation, true))
		m.HandleFunc("POST /v1/sessions/{id}/software", f.wrap(f.software, true))
		m.HandleFunc("POST /v1/sessions/{id}/compile", f.wrap(f.compile, true))
		m.HandleFunc("POST /v1/sessions/{id}/download", f.wrap(f.download, true))
		m.HandleFunc("POST /v1/sessions/{id}/layout", f.wrap(f.layout, true))
		m.HandleFunc("POST /v1/sessions/{id}/compare", f.wrap(f.compare, true))
		m.HandleFunc("POST /v1/sessions/{id}/export", f.wrap(f.export, true))
		m.HandleFunc("POST /v1/sessions/{id}/upload", f.wrap(f.upload, true))
		m.HandleFunc("POST /v1/sessions/{id}/save", f.wrap(f.save, true))
		m.HandleFunc("POST /v1/sessions/{id}/show", f.wrap(f.show, true))
		m.HandleFunc("POST /v1/sessions/{id}/online", f.wrap(f.goOnline, true))
		m.HandleFunc("POST /v1/sessions/{id}/fingerprint", f.wrap(f.readFingerprint, true))
		m.HandleFunc("GET /v1/pins", f.wrap(f.listPins, false))
		m.HandleFunc("GET /v1/deploys", f.wrap(f.listDeploys, false))
		m.HandleFunc("POST /v1/deploys/verify", f.wrap(f.verifyDeploy, true))
		m.HandleFunc("POST /v1/pins/{address}", f.wrap(f.setPin, false))
		f.mux = mux
	})
}

// ServeHTTP makes the fake an http.Handler.
func (f *Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.init()
	// No browser ever calls the agent.
	if r.Header.Get("Origin") != "" {
		reply(w, nil, fail(http.StatusForbidden, tiad.KindUnauthorized, "a request with an Origin header (a browser) is refused"))
		return
	}
	if f.Token == "" || r.Header.Get("Authorization") != "Bearer "+f.Token {
		reply(w, nil, fail(http.StatusUnauthorized, tiad.KindUnauthorized, "missing or wrong token"))
		return
	}
	f.mux.ServeHTTP(w, r)
}

func (f *Fake) wrap(h handler, needsTIA bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		// Every session call UntouchedKeeps does not name touches the
		// session before it runs, failed or not (#1347).
		if id := r.PathValue("id"); id != "" && tiad.UntouchedTouches(r.Pattern) {
			if s, ok := f.sessions[id]; ok {
				s.untouched = false
			}
		}
		if needsTIA {
			for _, g := range f.Gates {
				if g.Blocks() {
					reply(w, nil, fail(http.StatusPreconditionFailed, tiad.KindGate, "gate %s: %s", g.Name, g.Detail))
					return
				}
			}
		}
		data, fl := h(r)
		reply(w, data, fl)
	}
}

func reply(w http.ResponseWriter, data any, fl *failure) {
	w.Header().Set("Content-Type", "application/json")
	env := map[string]any{"ok": fl == nil, "events": []tiad.Event{}}
	status := http.StatusOK
	if fl != nil {
		status = fl.status
		env["error"] = map[string]any{"kind": fl.kind, "message": fl.msg, "fatal": false}
		data = fl.data
	}
	if data != nil {
		env["data"] = data
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(env)
}

// contentType refuses a body of any other media type.
func contentType(r *http.Request, want string) *failure {
	ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if !strings.EqualFold(ct, want) {
		return fail(http.StatusUnsupportedMediaType, tiad.KindBadRequest, "Content-Type must be %s", want)
	}
	return nil
}

func decode(r *http.Request, v any) *failure {
	if fl := contentType(r, "application/json"); fl != nil {
		return fl
	}
	b, err := io.ReadAll(r.Body)
	if err != nil {
		return fail(http.StatusBadRequest, tiad.KindBadRequest, "body: %v", err)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fail(http.StatusBadRequest, tiad.KindBadRequest, "body: %v", err)
	}
	// Decode reads one value and leaves the rest: a body is one document.
	if _, err := dec.Token(); err != io.EOF {
		return fail(http.StatusBadRequest, tiad.KindBadRequest, "body: invalid character after the top-level value")
	}
	// encoding/json matches field names case-insensitively, so
	// "stopCPU" would answer stopCpu. The agent matches exactly, and so
	// must the fake: a misspelt decision is never an answer.
	// A key twice is refused: "stopCpu": false, "stopCpu": true must
	// never mean yes, whichever one a parser keeps.
	if err := duplicateKey(b); err != nil {
		return fail(http.StatusBadRequest, tiad.KindBadRequest, "body: %v", err)
	}
	var raw any
	_ = json.Unmarshal(b, &raw)
	if err := exactKeys(raw, reflect.TypeOf(v), ""); err != nil {
		return fail(http.StatusBadRequest, tiad.KindBadRequest, "body: json: %v", err)
	}
	return nil
}

// duplicateKey returns an error for the first object key that appears
// twice in one object, compared decoded.
func duplicateKey(b []byte) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	type frame struct {
		object  bool
		wantKey bool
		keys    map[string]bool
	}
	var stack []*frame
	for {
		tok, err := dec.Token()
		if err != nil {
			return nil // the decode proper reports syntax errors
		}
		var top *frame
		if len(stack) > 0 {
			top = stack[len(stack)-1]
		}
		if top != nil && top.object && top.wantKey {
			if k, ok := tok.(string); ok {
				if top.keys[k] {
					return fmt.Errorf("duplicate key %q", k)
				}
				top.keys[k] = true
				top.wantKey = false
				continue
			}
		}
		switch tok {
		case json.Delim('{'):
			stack = append(stack, &frame{object: true, wantKey: true, keys: map[string]bool{}})
			continue
		case json.Delim('['):
			stack = append(stack, &frame{})
			continue
		case json.Delim('}'), json.Delim(']'):
			stack = stack[:len(stack)-1]
		}
		// A value ended: the enclosing object wants its next key.
		if len(stack) > 0 && stack[len(stack)-1].object {
			stack[len(stack)-1].wantKey = true
		}
	}
}

// exactKeys checks that every object key in raw is exactly a JSON field
// name of t, at every depth.
func exactKeys(raw any, t reflect.Type, at string) error {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch v := raw.(type) {
	case map[string]any:
		switch t.Kind() {
		case reflect.Map:
			for k, x := range v {
				if err := exactKeys(x, t.Elem(), at+k+"."); err != nil {
					return err
				}
			}
		case reflect.Struct:
			for k, x := range v {
				f, ok := fieldByTag(t, k)
				if !ok {
					return fmt.Errorf("unknown field %q", at+k)
				}
				if err := exactKeys(x, f.Type, at+k+"."); err != nil {
					return err
				}
			}
		}
	case []any:
		if t.Kind() == reflect.Slice {
			for _, x := range v {
				if err := exactKeys(x, t.Elem(), at); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func fieldByTag(t reflect.Type, name string) (reflect.StructField, bool) {
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		tag := strings.Split(f.Tag.Get("json"), ",")[0]
		if tag == "" {
			tag = f.Name
		}
		if tag == name {
			return f, true
		}
	}
	return reflect.StructField{}, false
}

// cleanPath enforces the work-dir sandbox with the client's own rule.
func cleanPath(p string) (string, *failure) {
	c, err := tiad.CleanPath(p)
	if err != nil {
		return "", fail(http.StatusBadRequest, tiad.KindBadRequest, "%v", err)
	}
	return c, nil
}

// --- handlers -----------------------------------------------------------------

func (f *Fake) health(*http.Request) (any, *failure) {
	return tiad.Health{Version: "fake", TIA: "V21", Openness: "V21", Sessions: len(f.sessions), Targets: f.Targets, UI: f.UI, CertificateCheck: !f.OldCertificateCheck}, nil
}

func (f *Fake) probe(*http.Request) (any, *failure) {
	gates := f.Gates
	if len(gates) == 0 {
		for _, n := range []string{"tia", "openness-group", "openness-allowlist", "licence", "workdir"} {
			gates = append(gates, tiad.Gate{Name: n, OK: true, State: tiad.GateOK})
		}
	}
	usable := true
	for _, g := range gates {
		usable = usable && !g.Blocks()
	}
	return tiad.Probe{Usable: usable, Gates: gates}, nil
}

func (f *Fake) listFiles(*http.Request) (any, *failure) {
	out := []tiad.FileInfo{}
	for p, b := range f.files {
		out = append(out, tiad.FileInfo{Path: p, Size: int64(len(b))})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return map[string]any{"files": out}, nil
}

func (f *Fake) putFile(r *http.Request) (any, *failure) {
	if fl := contentType(r, "application/octet-stream"); fl != nil {
		return nil, fl
	}
	p, fl := cleanPath(r.PathValue("path"))
	if fl != nil {
		return nil, fl
	}
	if isTurnOnMarker(p) {
		return nil, fail(http.StatusBadRequest, tiad.KindBadRequest, "%s", TurnOnMarkerFileRefused)
	}
	b, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, fail(http.StatusBadRequest, tiad.KindBadRequest, "body: %v", err)
	}
	f.files[p] = b
	return tiad.FileInfo{Path: p, Size: int64(len(b))}, nil
}

func (f *Fake) getFile(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, fl := cleanPath(r.PathValue("path"))
	if fl != nil {
		reply(w, nil, fl)
		return
	}
	b, ok := f.files[p]
	if !ok {
		reply(w, nil, fail(http.StatusNotFound, tiad.KindNotFound, "no file %s", p))
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = w.Write(b)
}

func (f *Fake) deleteFile(r *http.Request) (any, *failure) {
	p, fl := cleanPath(r.PathValue("path"))
	if fl != nil {
		return nil, fl
	}
	if isTurnOnMarker(p) {
		return nil, fail(http.StatusBadRequest, tiad.KindBadRequest, "%s", TurnOnMarkerFileRefused)
	}
	if _, ok := f.files[p]; !ok {
		return nil, fail(http.StatusNotFound, tiad.KindNotFound, "no file %s", p)
	}
	delete(f.files, p)
	return struct{}{}, nil
}

// isTurnOnMarker is the agent's TurnOnRule.IsMarker.
func isTurnOnMarker(p string) bool {
	return strings.HasSuffix(strings.ToLower(strings.TrimRight(p, ". ")), ".turn-on-pending")
}

func (f *Fake) installGSD(r *http.Request) (any, *failure) {
	var req struct {
		Path string `json:"path"`
	}
	if fl := decode(r, &req); fl != nil {
		return nil, fl
	}
	p, fl := cleanPath(req.Path)
	if fl != nil {
		return nil, fl
	}
	if _, ok := f.files[p]; !ok {
		return nil, fail(http.StatusNotFound, tiad.KindNotFound, "no file %s", p)
	}
	name := path.Base(p)
	if !strings.HasPrefix(strings.ToUpper(name), "GSDML-") || !strings.HasSuffix(strings.ToLower(name), ".xml") {
		return nil, fail(http.StatusBadRequest, tiad.KindBadRequest, "%s is not named like a GSDML file (GSDML-*.xml)", name)
	}
	if fl := checkGSDML(name, f.files[p]); fl != nil {
		return nil, fl
	}
	already := f.gsd[name]
	f.gsd[name] = true
	return tiad.GSDInstall{Path: p, AlreadyInstalled: already}, nil
}

// projectDirHolding returns the open session whose project directory holds
// dir: a created project's guard, an opened project's own directory. A
// project at the work dir's root holds none.
func (f *Fake) projectDirHolding(dir string) *session {
	d := strings.TrimSuffix(dir, "/") + "/"
	for _, s := range f.sessions {
		own := s.guard
		if own == "" {
			i := strings.LastIndex(s.project, "/")
			if i < 0 {
				continue
			}
			own = s.project[:i+1]
		}
		if len(d) >= len(own) && strings.EqualFold(d[:len(own)], own) {
			return s
		}
	}
	return nil
}

// checkGSDML is the agent's guard before TIA parses a GSDML file: well-
// formed XML with a root element and no DOCTYPE, so no external entity
// reaches TIA's importer.
func checkGSDML(name string, b []byte) *failure {
	dec := xml.NewDecoder(bytes.NewReader(b))
	root := false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fail(http.StatusBadRequest, tiad.KindBadRequest, "%s is not well-formed XML without a DOCTYPE: tiad never hands TIA a DOCTYPE", name)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			root = true
		case xml.Directive:
			if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(string(t))), "DOCTYPE") {
				return fail(http.StatusBadRequest, tiad.KindBadRequest, "%s is not well-formed XML without a DOCTYPE: tiad never hands TIA a DOCTYPE", name)
			}
		}
	}
	if !root {
		return fail(http.StatusBadRequest, tiad.KindBadRequest, "%s has no root element", name)
	}
	return nil
}

// checkStation applies the agent-side station rules: the spec's own, the
// secrets it needs (a password for every web user among them), installed
// GSDMLs.
func (f *Fake) checkStation(st tiad.Station, sec tiad.Secrets) *failure {
	if err := st.Validate(); err != nil {
		return fail(http.StatusBadRequest, tiad.KindBadRequest, "%v", err)
	}
	if err := sec.CheckFor(st); err != nil {
		return fail(http.StatusBadRequest, tiad.KindBadRequest, "%v", err)
	}
	if p := st.Profinet; p != nil {
		for _, d := range p.Devices {
			if !f.gsd[d.GSDML] {
				return fail(http.StatusBadRequest, tiad.KindBadRequest, "device %s: GSDML %s is not installed (POST /v1/gsd/install first)", d.Name, d.GSDML)
			}
		}
	}
	return nil
}

func (f *Fake) newSession(project string) *session {
	f.next++
	s := &session{id: fmt.Sprintf("s%d", f.next), project: project, changed: true}
	f.sessions[s.id] = s
	return s
}

// oneProject is the agent's one-project rule (Sessions.Reserve): TIA V21
// opens one project per instance (#616), so a second create or open is
// refused before anything is touched, naming the open session.
func (f *Fake) oneProject() *failure {
	for _, open := range f.sessions {
		return &failure{status: http.StatusConflict, kind: tiad.KindBusy,
			msg: fmt.Sprintf("TIA opens one project at a time, and session %s has %s open: close it first (DELETE /v1/sessions/%s); nothing was touched",
				open.id, open.project, open.id),
			data: map[string]any{"openSession": open.id, "openProject": open.project}}
	}
	return nil
}

func (f *Fake) createProject(r *http.Request) (any, *failure) {
	var req struct {
		Name    string       `json:"name"`
		Station tiad.Station `json:"station"`
		Secrets tiad.Secrets `json:"secrets"`
	}
	if fl := decode(r, &req); fl != nil {
		return nil, fl
	}
	if err := tiad.CheckProjectName(req.Name); err != nil {
		return nil, fail(http.StatusBadRequest, tiad.KindBadRequest, "%v", err)
	}
	if fl := f.checkStation(req.Station, req.Secrets); fl != nil {
		return nil, fl
	}
	project := "projects/" + req.Name + "/" + req.Name + ".ap21"
	guard := "projects/" + req.Name + "/"
	if fl := f.oneProject(); fl != nil {
		return nil, fl
	}
	s := f.newSession(project)
	s.guard = guard
	// The directory is replaced: nothing saved in it survives.
	for p := range f.saved {
		if strings.HasPrefix(strings.ToLower(p), strings.ToLower(guard)) {
			delete(f.saved, p)
		}
	}
	for p := range f.turnOnPending {
		if strings.HasPrefix(strings.ToLower(p), strings.ToLower(guard)) {
			delete(f.turnOnPending, p)
		}
	}
	// As tiad does: the new project's policy is read once it is made, so
	// a refusal comes after the old project of that name was replaced.
	if fl := f.checkPolicy(req.Station, req.Secrets); fl != nil {
		delete(f.sessions, s.id)
		f.retireIfTrusted()
		return nil, fl
	}
	// TIA makes a new CPU with its protection not set up and access
	// control on.
	s.protection = ProtectionWithoutPassword
	s.accessControl = AccessEnabled
	s.cpu = &tiad.ProjectCPU{Name: req.Station.CPU.Name, Order: req.Station.CPU.Order, Firmware: req.Station.CPU.Firmware}
	if fl := s.protect(req.Station.CPU.ConfigurationProtection, req.Secrets.ConfigurationPassword); fl != nil {
		delete(f.sessions, s.id)
		f.retireIfTrusted()
		return nil, fl
	}
	var notes []string
	if fl := s.applyAccess(req.Station.CPU.AccessControl, req.Secrets.FullAccessPassword, true, false, &notes); fl != nil {
		delete(f.sessions, s.id)
		f.retireIfTrusted()
		return nil, fl
	}
	if fl := s.applyWeb(req.Station.WebServer, req.Secrets, true, &notes); fl != nil {
		delete(f.sessions, s.id)
		f.retireIfTrusted()
		return nil, fl
	}
	st := req.Station
	s.station = &st
	s.node = nodeOf(st)
	f.files[project] = []byte("fake TIA project")
	return tiad.Session{ID: s.id, Project: project}, nil
}

func (f *Fake) openSession(r *http.Request) (any, *failure) {
	var req struct {
		Path string `json:"path"`
	}
	if fl := decode(r, &req); fl != nil {
		return nil, fl
	}
	p, fl := cleanPath(req.Path)
	if fl != nil {
		return nil, fl
	}
	if _, ok := f.files[p]; !ok {
		return nil, fail(http.StatusNotFound, tiad.KindNotFound, "no project %s", p)
	}
	if fl := f.oneProject(); fl != nil {
		return nil, fl
	}
	s := f.newSession(p)
	// The project as it was saved: its CPU and its devices.
	if sp, ok := f.saved[p]; ok {
		s.cpu, s.others, s.protection, s.protectedWith = sp.cpu, sp.others, sp.protection, sp.protectedWith
		s.accessControl, s.access, s.webServer, s.webHTTPS = sp.accessControl, sp.access.clone(), sp.webServer, sp.webHTTPS
		s.blocks, s.groups, s.obInfo = slices.Clone(sp.blocks), maps.Clone(sp.groups), maps.Clone(sp.obInfo)
		s.decls = maps.Clone(sp.decls)
		s.node, s.restored = sp.node, sp.restored
		// A project that is a loaded archive, unchanged, is what that
		// load put on the CPU.
		if sp.restored != "" {
			s.changed = false
		}
		f.openRecords(s.access)
	}
	// Opened as saved: nothing has changed it yet (#1347).
	s.untouched = true
	// A project an unverified turn-on download saved stays gated.
	if f.turnOnPending[p] {
		s.turnOn, s.turnOnTried = true, true
		return tiad.Session{ID: s.id, Project: p, Notes: []string{tiad.TurnOnPendingNote}}, nil
	}
	return tiad.Session{ID: s.id, Project: p}, nil
}

func (f *Fake) listSessions(*http.Request) (any, *failure) {
	out := []tiad.Session{}
	for _, s := range f.sessions {
		out = append(out, tiad.Session{ID: s.id, Project: s.project})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return map[string]any{"sessions": out}, nil
}

func (f *Fake) session(r *http.Request) (*session, *failure) {
	s, ok := f.sessions[r.PathValue("id")]
	if !ok {
		return nil, fail(http.StatusNotFound, tiad.KindNotFound, "no session %s", r.PathValue("id"))
	}
	return s, nil
}

func (f *Fake) closeSession(r *http.Request) (any, *failure) {
	s, fl := f.session(r)
	if fl != nil {
		return nil, fl
	}
	// As the agent: a project held online goes offline first, and a close
	// whose offline step fails keeps the session.
	if _, fl := f.releaseOnline(s); fl != nil {
		return nil, fl
	}
	delete(f.sessions, s.id)
	for addr, id := range f.claims {
		if id == s.id {
			delete(f.claims, addr)
		}
	}
	// The agent's test seam: a session reserved between the close and
	// the retire check, as a create racing the close could.
	if f.SeamReserveBeforeRetire {
		seam := f.newSession("projects/seam/seam.ap21")
		f.retireIfTrusted()
		delete(f.sessions, seam.id)
		return struct{}{}, nil
	}
	f.retireIfTrusted()
	return struct{}{}, nil
}

// retireIfTrusted is the agent's RetireIfTrusted: once the TIA instance
// trusted a CPU's certificate blindly and no session is left, the agent
// retires it, and the next instance trusts nothing.
func (f *Fake) retireIfTrusted() {
	if f.blindTrust == nil || len(f.sessions) > 0 {
		return
	}
	f.tlsTrusted = false
	f.blindTrust = nil
	clear(f.certTrusts)
	// A new instance keeps no logon, and the agent's evidence goes.
	clear(f.keptLogons)
	clear(f.instanceLogons)
	clear(f.answered)
}

func (f *Fake) applyStation(r *http.Request) (any, *failure) {
	s, fl := f.session(r)
	if fl != nil {
		return nil, fl
	}
	var req struct {
		Station              tiad.Station `json:"station"`
		Secrets              tiad.Secrets `json:"secrets"`
		FullAccessRecordOnly bool         `json:"fullAccessRecordOnly"`
		AccessControlTurnOn  bool         `json:"accessControlTurnOn"`
	}
	if fl := decode(r, &req); fl != nil {
		return nil, fl
	}
	if fl := f.checkStation(req.Station, req.Secrets); fl != nil {
		return nil, fl
	}
	if req.FullAccessRecordOnly && req.Station.CPU.AccessControl != tiad.AccessFullAccessUser {
		return nil, fail(http.StatusBadRequest, tiad.KindBadRequest, "fullAccessRecordOnly goes with cpu.accessControl fullAccessUser")
	}
	turnOn := req.AccessControlTurnOn
	if turnOn && req.Station.CPU.AccessControl != tiad.AccessFullAccessUser {
		return nil, fail(http.StatusBadRequest, tiad.KindBadRequest, "%s", TurnOnNeedsFullAccessUser)
	}
	// As the agent does: decided from the project's CPU before any write,
	// so a refusal leaves the session as it was.
	reuse, fl := s.decideCPU(req.Station)
	if fl != nil {
		return nil, fl
	}
	var notes []string
	var kept []tiad.KeptDevice
	protection := actNothing
	found := s.node
	turning := false
	if reuse {
		var fl *failure
		if protection, fl = planProtection(s.protection, req.Station.CPU.ConfigurationProtection, req.Secrets.ConfigurationPassword != ""); fl != nil {
			return nil, fl
		}
		current := s.accessControl
		if fl := planAccess(&current, req.Station.CPU.AccessControl, req.Secrets.FullAccessPassword != "", turnOn); fl != nil {
			return nil, fl
		}
		turning = turnOn && current == AccessDisabled
		after := current
		if turning {
			after = AccessEnabled
		}
		if fl := planWeb(&after, req.Station.WebServer); fl != nil {
			return nil, fl
		}
		kept = s.others
	}
	if turning {
		// Read before any write: a refusal leaves the session as it was.
		if fl := s.turnOnCheck(&notes, f.rightsOnlyWhenOn && s.accessControl != AccessEnabled); fl != nil {
			return nil, fl
		}
	} else if turnOn {
		notes = append(notes, TurnOnNothingNote)
	}
	// As the agent: a pending mark over a project whose access control
	// reads off goes.
	if !turning && s.turnOn && !s.turnOnLoaded && reuse && s.accessControl == AccessDisabled {
		delete(f.turnOnPending, s.project)
		s.turnOn, s.turnOnTried = false, false
		notes = append(notes, TurnOnClearedNote)
	}
	// As the agent: once asked on this session, failed or not, a reset to
	// tiad's user is refused (its record shows what tiad was told).
	if req.FullAccessRecordOnly {
		s.recordOnly = true
	}
	if fl := f.checkPolicy(req.Station, req.Secrets); fl != nil {
		return nil, fl
	}
	// A found user's password and a user or role tiad did not make,
	// before any write: a refusal leaves the session as it was.
	wrote, fl := s.prepareAll(req.Station, req.Secrets, req.FullAccessRecordOnly, &notes)
	if fl != nil {
		// A password set before a later user's was refused is a change.
		if wrote {
			s.compiled, s.changed = false, true
		}
		return nil, fl
	}
	prev := s.station
	if s.uploaded {
		prev = nil
	}
	// What the access and web steps may write, as found: the agent counts
	// their writes (AccessMade.Writes), the fake compares the state.
	type usersState struct {
		accessControl       string
		webServer, webHTTPS bool
		access              access
	}
	usersBefore := usersState{s.accessControl, s.webServer, s.webHTTPS, s.access.clone()}
	if !reuse {
		// TIA makes a new CPU with its protection not set up.
		s.cpu = &tiad.ProjectCPU{Name: req.Station.CPU.Name, Order: req.Station.CPU.Order, Firmware: req.Station.CPU.Firmware}
		s.others = nil
		s.protection, s.protectedWith = ProtectionWithoutPassword, ""
		s.accessControl = AccessEnabled
		s.access.dropGrants()
	}
	// Until the spec is applied the project matches no spec: a failure
	// part-way leaves nothing downloadable, and the session unclean.
	// A password set or recorded is a change to the project.
	was, wasChanged := s.compiled && !wrote, s.changed || wrote
	s.station, s.uploaded, s.compiled, s.changed = nil, false, false, true
	s.unclean = true
	if turning {
		// From the first write on; a turn-on after an upload re-arms a
		// spent gate.
		s.turnOn, s.turnOnLoaded, s.turnOnTried = true, false, false
	}
	if n := protectionNote(s.protection, req.Station.CPU.ConfigurationProtection); n != "" {
		notes = append(notes, n)
	}
	if fl := s.protect(req.Station.CPU.ConfigurationProtection, req.Secrets.ConfigurationPassword); fl != nil {
		return nil, fl
	}
	if fl := s.applyAccess(req.Station.CPU.AccessControl, req.Secrets.FullAccessPassword, !reuse, turning, &notes); fl != nil {
		return nil, fl
	}
	if fl := s.applyWeb(req.Station.WebServer, req.Secrets, !reuse, &notes); fl != nil {
		return nil, fl
	}
	if turning {
		// As the agent: read again with access control on; a refusal
		// leaves the session unclean.
		var again []string
		if fl := s.turnOnCheck(&again, f.rightsOnlyWhenOn && s.accessControl != AccessEnabled); fl != nil {
			fl.msg += TurnOnLateRefusal
			return nil, fl
		}
	}
	s.unclean = false
	if n := keptNote(kept); n != "" {
		notes = append(notes, n)
	}
	var changes []string
	switch {
	case !reuse:
		changes = StationChanges(nil, req.Station)
	case prev != nil:
		changes = StationChanges(prev, req.Station)
	default:
		usersWrote := wrote || !reflect.DeepEqual(usersState{s.accessControl, s.webServer, s.webHTTPS, s.access.clone()}, usersBefore)
		changes = FoundChanges(found, req.Station, protection, usersWrote)
	}
	st := req.Station
	s.station = &st
	s.node = nodeOf(st)
	if len(changes) > 0 {
		s.restored = ""
	}
	s.kept = kept
	if len(changes) == 0 {
		s.compiled, s.changed = was, wasChanged
	}
	return tiad.StationResult{Changes: changes, Notes: notes, KeptDevices: kept}, nil
}

// blockHead matches the first line of an SCL block in a source file.
var blockHead = regexp.MustCompile(`^\s*(ORGANIZATION_BLOCK|FUNCTION_BLOCK|FUNCTION|DATA_BLOCK|TYPE)\s+"([^"]+)"`)

var blockKind = map[string]string{
	"ORGANIZATION_BLOCK": "OB", "FUNCTION_BLOCK": "FB", "FUNCTION": "FC", "DATA_BLOCK": "DB", "TYPE": "UDT",
}

func (f *Fake) software(r *http.Request) (any, *failure) {
	s, fl := f.session(r)
	if fl != nil {
		return nil, fl
	}
	var req tiad.SoftwareRequest
	if fl := decode(r, &req); fl != nil {
		return nil, fl
	}
	if req.Group == "" {
		return nil, fail(http.StatusBadRequest, tiad.KindBadRequest, "group is empty")
	}
	if strings.ContainsAny(req.Group, `/\`) {
		return nil, fail(http.StatusBadRequest, tiad.KindBadRequest, "group %q holds a path separator: name one user group under the program blocks' root", req.Group)
	}
	// Every file first: a missing one or a bad path refuses the call
	// before anything is read.
	var ds []declared
	for _, src := range append(append([]string{}, req.Sources...), req.TagTables...) {
		p, fl := cleanPath(src)
		if fl != nil {
			return nil, fl
		}
		b, ok := f.files[p]
		if !ok {
			return nil, fail(http.StatusNotFound, tiad.KindNotFound, "no file %s", p)
		}
		if !isTagTable(p, req.TagTables) {
			for _, d := range declaredBlocks(string(b)) {
				ds = append(ds, declared{d, p})
			}
		}
	}
	if s.foreignChanged {
		return nil, foreignUnusable("another import")
	}
	if fl := mixedRefused(ds); fl != nil {
		return nil, fl
	}
	if fl := readOBs(req.OBs); fl != nil {
		return nil, fl
	}
	if fl := obSourcesRefused(ds, req.OBs); fl != nil {
		return nil, fl
	}
	before := s.projectBlocks()
	objectsBefore := f.objects(s)
	if fl := foreignConflicts(ds, objectsBefore, req.Group); fl != nil {
		return nil, fl
	}
	if req.Prune {
		if fl := pruneRefused(objectsBefore, ds, req.Group, req.PrunePrefix); fl != nil {
			return nil, fl
		}
	}
	if fl := obConstantClash(ds, before, req.OBs); fl != nil {
		return nil, fl
	}
	steps, fl := planOBs(req.OBs, before, req.Group, req.Prune)
	if fl != nil {
		return nil, fl
	}
	if s.groups == nil {
		s.groups = map[string]string{}
	}
	if s.obInfo == nil {
		s.obInfo = map[string]projectBlock{}
	}
	if s.typeModified == nil {
		s.typeModified = map[string]string{}
	}
	s.importGroup = req.Group
	typeSources := map[string]bool{}
	for _, d := range ds {
		if d.Kind == "UDT" {
			typeSources[d.source] = true
		}
	}
	// The cyclic interrupt OBs first, as the agent makes them: every
	// delete before any import.
	for _, st := range steps {
		k := strings.ToLower(st.Name)
		if st.Action == tiad.OBRemoved || st.Action == tiad.OBRecreated {
			s.blocks = slices.DeleteFunc(s.blocks, func(b tiad.Block) bool { return strings.EqualFold(b.Name, st.Name) })
			delete(s.groups, k)
			delete(s.obInfo, k)
		}
	}
	for _, st := range steps {
		k := strings.ToLower(st.Name)
		if st.Action == tiad.OBCreated || st.Action == tiad.OBRecreated {
			for _, ob := range req.OBs {
				if strings.EqualFold(ob.Name, st.Name) {
					s.blocks = append(s.blocks, tiad.Block{Name: ob.Name, Kind: "OB"})
					s.groups[k] = req.Group
					s.obInfo[k] = projectBlock{kind: "OB", number: ob.Number, class: cyclicClass, cycle: int64(ob.CycleMS) * 1000}
					if f.obImportIgnoresClass {
						s.obInfo[k] = projectBlock{kind: "OB", number: ob.Number, class: "ProgramCycle"}
					}
				}
			}
		}
	}
	res := tiad.SoftwareResult{Results: []tiad.SourceResult{}}
	var made []tiad.Block
	for _, src := range append(append([]string{}, req.Sources...), req.TagTables...) {
		p, fl := cleanPath(src)
		if fl != nil {
			return nil, fl
		}
		b, ok := f.files[p]
		if !ok {
			return nil, fail(http.StatusNotFound, tiad.KindNotFound, "no file %s", p)
		}
		sr := tiad.SourceResult{Path: p, OK: true}
		if isTagTable(p, req.TagTables) {
			res.Results = append(res.Results, sr)
			continue
		}
		var heads []tiad.Block
		sc := bufio.NewScanner(bytes.NewReader(b))
		for sc.Scan() {
			if m := blockHead.FindStringSubmatch(sc.Text()); m != nil {
				heads = append(heads, tiad.Block{Name: m[2], Kind: blockKind[m[1]]})
			}
		}
		switch conflict := constantClash(s.projectBlocks(), heads); {
		case bytes.Contains(b, []byte("FAKE_SOURCE_ERROR")):
			// An SCL error TIA reports as the source not importing.
			sr.OK = false
			sr.Messages = []string{"An error occurred during code generation. The block generation has been stopped. Row 000003: syntax error."}
		case len(heads) == 0:
			sr.OK = false
			sr.Messages = []string{"no block found in source"}
		case conflict != "":
			sr.OK = false
			sr.Messages = []string{fmt.Sprintf("An error occurred during code generation. The block generation has been stopped. Row 000000: Type conflict: Object %q cannot be overwritten.", conflict)}
		default:
			// An OB source keeps an OB of its name; with none it makes a
			// program cycle OB, numbered from 123 (TIA VM, 2026-11-22).
			for _, h := range heads {
				if _, ok := s.obInfo[strings.ToLower(h.Name)]; h.Kind == "OB" && !ok {
					s.obInfo[strings.ToLower(h.Name)] = projectBlock{kind: "OB", number: freeOB(s.projectBlocks(), 123), class: "ProgramCycle"}
				}
				// A data type named like a customer's: TIA regenerates
				// that one where it sits and hands it back, no error; the
				// glue fails on its group and the session stays unusable.
				if h.Kind != "UDT" || !typeSources[p] {
					continue
				}
				for _, ft := range f.types.Foreign {
					if strings.EqualFold(ft.Name, h.Name) {
						s.typeModified[strings.ToLower(ft.Name)] = "regenerated by an import"
						s.foreignChanged = true
						return nil, outsideGroup(p, ft, req.Group)
					}
				}
			}
			for _, h := range heads {
				// A regenerated type of nautilus's: TIA moves its date.
				if _, ok := s.groups[strings.ToLower(h.Name)]; h.Kind == "UDT" && ok {
					s.typeModified[strings.ToLower(h.Name)] = fmt.Sprintf("regenerated %d", len(s.typeModified)+1)
				}
			}
			if s.decls == nil {
				s.decls = map[string]string{}
			}
			for _, h := range heads {
				s.decls[strings.ToLower(h.Name)] = layoutDecl(string(b))
			}
			made = append(made, heads...)
		}
		res.Results = append(res.Results, sr)
	}
	byName := map[string]tiad.Block{}
	madeNow := map[string]bool{}
	for _, b := range made {
		madeNow[strings.ToLower(b.Name)] = true
	}
	for _, b := range s.blocks {
		// Prune deletes only in the import's group, blocks and data types
		// (a prune always carries prunePrefix: pruneRefused).
		if req.Prune && owned(s.groups[strings.ToLower(b.Name)], req.Group) {
			if !madeNow[strings.ToLower(b.Name)] {
				delete(s.obInfo, strings.ToLower(b.Name))
			}
			continue
		}
		byName[strings.ToLower(b.Name)] = b
	}
	for _, b := range made {
		byName[strings.ToLower(b.Name)] = b
		s.groups[strings.ToLower(b.Name)] = req.Group
	}
	s.blocks = s.blocks[:0]
	for _, b := range byName {
		s.blocks = append(s.blocks, b)
	}
	sort.Slice(s.blocks, func(i, j int) bool { return s.blocks[i].Name < s.blocks[j].Name })
	s.compiled = false
	s.changed = true
	if f.importReplacesForeign {
		s.mainReplaced = true
	}
	if f.types.ImportTouchesForeign {
		for _, ft := range f.types.Foreign {
			s.typeModified[strings.ToLower(ft.Name)] = fmt.Sprintf("touched by an import %d", len(s.typeModified)+1)
		}
	}
	if changed := foreignChanges(objectsBefore, f.objects(s), req.Group); len(changed) > 0 {
		s.foreignChanged = true
		return nil, fail(http.StatusInternalServerError, tiad.KindOperationFailed,
			"the import changed program blocks or data types outside group %q (%s): this session can no longer be saved, archived for a deploy or downloaded. Close it without saving, then open or adopt the project again",
			req.Group, strings.Join(changed, "; "))
	}
	bad := failedOBSources(ds, req.OBs, res.Results)
	if len(bad) == 0 {
		bad = verifyOBs(req.OBs, s.projectBlocks(), req.Group)
	}
	if len(bad) > 0 {
		s.foreignChanged = true
		return nil, fail(http.StatusInternalServerError, tiad.KindOperationFailed,
			"after the import, %s: this session can no longer be saved, archived for a deploy or downloaded. Close it without saving", strings.Join(bad, "; "))
	}
	res.OBs = steps
	res.Blocks = []tiad.Block{}
	for _, b := range s.blocks {
		if owned(s.groups[strings.ToLower(b.Name)], req.Group) {
			res.Blocks = append(res.Blocks, b)
		}
	}
	if !f.OmitForeign {
		res.Foreign = foreignBlocks(f.objects(s), f.OtherBlocks, req.Group)
	}
	return res, nil
}

func isTagTable(p string, tables []string) bool {
	for _, t := range tables {
		if c, _ := cleanPath(t); c == p {
			return true
		}
	}
	return false
}

func (f *Fake) compile(r *http.Request) (any, *failure) {
	s, fl := f.session(r)
	if fl != nil {
		return nil, fl
	}
	var req struct {
		Hardware bool `json:"hardware"`
		Software bool `json:"software"`
	}
	if fl := decode(r, &req); fl != nil {
		return nil, fl
	}
	if !req.Hardware && !req.Software {
		return nil, fail(http.StatusBadRequest, tiad.KindBadRequest, "neither hardware nor software selected")
	}
	// After an import, what the compile moves outside its group is a
	// change (the agent's compile check).
	var before []projectBlock
	if s.importGroup != "" {
		before = f.objects(s)
	}
	if f.types.CompileTouchesForeign {
		if s.typeModified == nil {
			s.typeModified = map[string]string{}
		}
		for _, ft := range f.types.Foreign {
			s.typeModified[strings.ToLower(ft.Name)] = fmt.Sprintf("recompiled %d", len(s.typeModified)+1)
		}
	}
	if before != nil {
		if changed := foreignChanges(before, f.objects(s), s.importGroup); len(changed) > 0 {
			s.foreignChanged = true
			s.compiled = false
			return nil, compileChanged(changed, s.importGroup)
		}
	}
	res := f.CompileResult
	if req.Hardware && s.protection == ProtectionWithoutPassword {
		res = tiad.CompileResult{Result: "error", Errors: 1, Messages: []tiad.CompileMessage{{Severity: "error", Text: NotConfigured}}}
	} else if req.Hardware && s.accessControl == AccessEnabled && !s.access.fullAccess() {
		res = tiad.CompileResult{Result: "error", Errors: 1, Messages: []tiad.CompileMessage{{Severity: "error", Text: NoFullAccess}}}
	}
	if res.Result == "" {
		res.Result = "success"
	}
	if res.Messages == nil {
		res.Messages = []tiad.CompileMessage{}
	}
	if res.Errors > 0 {
		s.compiled = false
		return nil, &failure{status: http.StatusUnprocessableEntity, kind: tiad.KindCompileFailed,
			msg: fmt.Sprintf("%d errors", res.Errors), data: res}
	}
	// Only a full compile makes the project downloadable.
	if req.Hardware && req.Software {
		s.compiled = true
	}
	return res, nil
}

func (f *Fake) download(r *http.Request) (any, *failure) {
	s, fl := f.session(r)
	if fl != nil {
		return nil, fl
	}
	var req tiad.DownloadRequest
	if fl := decode(r, &req); fl != nil {
		return nil, fl
	}
	if err := req.Validate(); err != nil {
		return nil, fail(http.StatusBadRequest, tiad.KindBadRequest, "%v", err)
	}
	if f.UI {
		return nil, fail(http.StatusBadRequest, tiad.KindBadRequest, "%s", UIRefusesDownload)
	}
	if fl := f.heldOnlineRefuses(s, "download"); fl != nil {
		return nil, fl
	}
	if !contains(f.Targets, req.Address) {
		return nil, fail(http.StatusForbidden, tiad.KindTargetRefused, "%s is not in TIAD_TARGETS", req.Address)
	}
	if s.station == nil || s.uploaded {
		return nil, fail(http.StatusBadRequest, tiad.KindBadRequest, "the project has no station spec")
	}
	if s.station.CPU.Address != req.Address {
		return nil, fail(http.StatusBadRequest, tiad.KindBadRequest,
			"the project's CPU is at %s, not %s: one station spec per CPU", s.station.CPU.Address, req.Address)
	}
	if !s.compiled {
		return nil, fail(http.StatusConflict, tiad.KindNotCompiled, "the project changed since the last full compile; compile hardware and software first")
	}
	// A stop without the consent to what it does to the data (#1341).
	if why := tiad.CheckResetData(req); why != "" {
		return nil, fail(http.StatusBadRequest, tiad.KindBadRequest, "%s", why)
	}
	if s.turnOn && !s.turnOnLoaded {
		if why := tiad.TurnOnDownloadRefusal(req, s.turnOnTried); why != "" {
			return nil, fail(http.StatusBadRequest, tiad.KindBadRequest, "%s; nothing was sent to the CPU", why)
		}
	}
	if s.station.CPU.AccessControl == tiad.AccessFullAccessUser && (req.Secrets == nil || req.Secrets.FullAccessPassword == "") {
		return nil, fail(http.StatusBadRequest, tiad.KindBadRequest, "%s", LoginDownloadNeedsPassword)
	}
	if req.Hardware && s.station.CPU.AccessControl == tiad.AccessFullAccessUser && f.blindTrust != nil {
		return nil, fail(http.StatusBadRequest, tiad.KindBadRequest, "%s; a hardware load of a fullAccessUser station has to log on for the compare after it, so nothing was sent to the CPU", loginBlocked(f.blindTrust))
	}
	if req.Hardware && !req.DryRun && f.blindTrust != nil && req.Decisions.UserManagementResetToProject != nil && *req.Decisions.UserManagementResetToProject &&
		req.Attestation != nil && req.Attestation.CPUAccessControl == tiad.AttestCPUAccessEnabled {
		return nil, fail(http.StatusBadRequest, tiad.KindBadRequest, "%s; a user-management reset by the logon route (attestation.cpuAccessControl \"enabled\") has to log on to the CPU first, so nothing was sent to the CPU", loginBlocked(f.blindTrust))
	}
	call := "download"
	if req.DryRun {
		call = "dry run"
	}
	// The hardware configuration loads unverified (#789 hardware gate):
	// the opt-in and the operator's attestation, on every CPU, before
	// anything reaches the CPU; a dry run lists the question instead.
	var attested *tiad.AttestationRecord
	if !req.DryRun {
		if why, declined := tiad.CheckHardware(req); why != "" {
			kind := tiad.KindDecisionRequired
			if declined {
				kind = tiad.KindDeclined
			}
			return nil, &failure{status: http.StatusConflict, kind: kind,
				msg:  why + "; nothing was sent to the CPU",
				data: map[string]any{"questions": []tiad.Question{tiad.HardwareQuestion()}, "keptDevices": keptList(s.kept)}}
		}
		if req.Hardware {
			attested = &tiad.AttestationRecord{By: req.Attestation.By, Text: req.Attestation.Text, CPUAccessControl: req.Attestation.CPUAccessControl,
				At: time.Now().UTC().Format("2006-01-02T15:04:05.000Z")}
		}
	}
	// The kept devices load too: a yes naming exactly them, before
	// anything reaches the CPU; a dry run lists the question instead.
	if why := tiad.CheckKept(s.kept, req.Decisions.KeptDevices); why != "" && !req.DryRun {
		return nil, &failure{status: http.StatusConflict, kind: tiad.KindDecisionRequired,
			msg:  why + "; nothing was sent to the CPU",
			data: map[string]any{"questions": []tiad.Question{tiad.KeptQuestion(s.kept)}, "keptDevices": keptList(s.kept)}}
	}
	// A user-management reset acts on the CPU's users and access control:
	// checked before anything reaches the CPU, and the same verdict
	// answers TIA's check below. A dry run never answers.
	accessControlKept := s.station != nil && s.station.CPU.AccessControl == tiad.AccessKeep && !s.accessSet
	var reset tiad.ResetGate
	if !req.DryRun && req.Decisions.UserManagementResetToProject != nil && *req.Decisions.UserManagementResetToProject {
		reset = tiad.CheckReset(req, tiad.ResetFacts{
			AccessControlKept: accessControlKept,
			FullAccessUserSet: s.station != nil && s.station.CPU.AccessControl == tiad.AccessFullAccessUser && s.accessSet,
			RecordOnly:        s.recordOnly,
			UploadedFrom:      s.uploadedFrom,
			UploadRoute:       tiad.UploadRouteEnabled,
			ProjectAccess:     func() (string, bool) { return s.accessControl, true },
			PasswordRecorded: func() (bool, bool) {
				// As the agent reads it: this agent's record of the
				// request's password, whatever the user's password is.
				u, ok := s.access.users[FullAccessUser]
				return ok && req.Secrets != nil && u.recordKey == "this" && u.recordPassword == req.Secrets.FullAccessPassword, true
			},
		})
		if !reset.Allowed {
			return nil, &failure{status: http.StatusConflict, kind: tiad.KindDecisionRequired,
				msg:  reset.Why + "; nothing was sent to the CPU",
				data: map[string]any{"questions": []tiad.Question{tiad.UserManagementResetQuestion(reset.Why)}, "keptDevices": keptList(s.kept)}}
		}
	}
	// Whether the CPU starts after loading is decided before TIA is
	// called: TIA asks it, if at all, only after loading. A dry run never
	// loads, so it needs no answer.
	if !req.DryRun && req.Decisions.StartAfter == nil {
		return nil, &failure{status: http.StatusConflict, kind: tiad.KindDecisionRequired,
			msg: "the request does not say whether the CPU starts after loading (decisions.startAfter); nothing was sent to the CPU",
			data: map[string]any{"questions": []tiad.Question{{ID: tiad.QuestionStartAfter, Message: "start the CPU after loading", Detail: "StartModules"}},
				"keptDevices": keptList(s.kept)}}
	}
	// A download, a dry run too, that would ride on the TIA instance's
	// blind trust needs the request's yes, before anything reaches the CPU.
	if why, declined := tiad.CheckBlindTrust(f.blindTrust, req.Decisions.AcceptBlindTrust); why != "" {
		kind := tiad.KindDecisionRequired
		if declined {
			kind = tiad.KindDeclined
		}
		return nil, &failure{status: http.StatusConflict, kind: kind,
			msg:  why + "; nothing was sent to the CPU",
			data: map[string]any{"questions": []tiad.Question{tiad.BlindTrustQuestion(*f.blindTrust)}, "keptDevices": keptList(s.kept), "blindTrust": f.blindTrust}}
	}
	attestedDevice, fl := f.checkDevicePin(req.Address, call, req.DeviceAttestation)
	if fl != nil {
		return nil, fl
	}
	s.deviceAttested = attestedDevice
	// One project per CPU: the first download claims the CPU for its
	// session, dry runs included, until that session is closed.
	if holder, ok := f.claims[req.Address]; ok && holder != s.id {
		return nil, fail(http.StatusConflict, tiad.KindBusy, "CPU %s belongs to session %s: one CPU, one project; close that session first", req.Address, holder)
	}
	f.claims[req.Address] = s.id
	if why := f.pinRefusal(req.Address, certificatePin(req.Decisions.TrustCertificate)); why != "" {
		return nil, fail(http.StatusBadRequest, tiad.KindBadRequest, "%s", why)
	}
	// The data layout gate (#1341): before the record, so a refusal
	// records nothing.
	layout, layoutNow := f.readLayout(s, req.Address, req.Hardware)
	if fl := layoutRefusal(layout, req); fl != nil {
		return nil, fl
	}
	everyBlock := req.Hardware || (req.Decisions.ResetData != nil && *req.Decisions.ResetData && layout.Baseline == "")
	// The deploy record of a real download: the project archived, then
	// the intent line, just before TIA's download; either failing refuses
	// it with nothing sent to the CPU.
	var run *tiad.Deploy
	if !req.DryRun {
		var fl *failure
		if run, fl = f.recordIntent(s, req, attested); fl != nil {
			return nil, fl
		}
		run.Layout = tiad.LayoutRecordOf(layoutNow, fakeTIAVersion)
		run.LayoutBaseline = layout.Baseline
		// A download to the CPU runs: the verify no longer stands, nor
		// any adopt baseline taken for it.
		delete(f.verifiedLoads, req.Address)
		if f.loadGen == nil {
			f.loadGen = map[string]int{}
		}
		f.loadGen[req.Address]++
	}
	var acting []string
	var given string
	res, fl := f.downloadTIA(s, req, attested, accessControlKept, reset, everyBlock, layout.Baseline, &acting, &given)
	if run == nil {
		return res, fl
	}
	// Unless nothing was loaded, a hardware load may have given the CPU the
	// project's certificate.
	mayLoad := fl == nil || tiad.DeployStatusOf(fl.kind) != tiad.DeployNotLoaded
	if had, ok := f.certTrusts[req.Address]; ok && req.Hardware && mayLoad {
		had.stale = true
		f.certTrusts[req.Address] = had
	}
	return f.recordOutcome(run, s, req, res, fl, acting, given)
}

// downloadTIA is the part of a download after every refusal the agent
// makes itself: TIA's checks, the load and the compare right after it.
func (f *Fake) downloadTIA(s *session, req tiad.DownloadRequest, attested *tiad.AttestationRecord, accessControlKept bool, reset tiad.ResetGate, everyBlock bool, baseline string, actingOut *[]string, givenOut *string) (_ any, fl *failure) {
	relaxed := req.Decisions.ResetData == nil || !*req.Decisions.ResetData
	var qs []tiad.Question
	if f.PreDownload != nil {
		qs = f.PreDownload(req)
	}
	if qs == nil {
		qs = []tiad.Question{}
	}
	// A protected configuration asks for its password when the hardware
	// loads (provisional until S2b).
	if req.Hardware && s.protection == ProtectionWithPassword {
		qs = append(append([]tiad.Question{}, qs...), tiad.Question{ID: tiad.QuestionConfigurationPassword,
			Message: "password for the confidential PLC configuration data", Detail: "PlcMasterSecretPassword"})
	}
	// As tiad.Openness does (#789 S2b): TIA asks its checks one at a
	// time, and each is answered on its own, only from the request. The
	// first not answered yes cancels there; a dry run cancels at the
	// first. A check tiad does not know is other.
	haveProtection := req.Secrets != nil && req.Secrets.Protection != ""
	haveConfigurationPassword := req.Secrets != nil && req.Secrets.ConfigurationPassword != ""
	// Going online for the download asks credentials first, inside TIA's
	// download call: a refusal there is in doubt.
	pw := ""
	if req.Secrets != nil {
		pw = req.Secrets.FullAccessPassword
	}
	// The agent's instance-logon evidence for this CPU and password, as
	// it stands before anything of this download reaches TIA.
	held := f.blindTrust == nil && pw != "" && f.instanceLogons[req.Address] == pw
	answeredBefore := f.answered[req.Address]
	var asked []tiad.Question
	var acting []string
	// The acting answers given, and a reset's route, for the deploy
	// record, on every end. Only a download that ended cleanly, loading
	// nothing, with no acting answer, leaves the evidence (a load drops
	// it where it loads, before the compare after it).
	given := ""
	loadedNow := false
	defer func() {
		*actingOut, *givenOut = acting, given
		clean := len(acting) == 0 && (fl == nil || fl.kind == tiad.KindDecisionRequired || fl.kind == tiad.KindDeclined || fl.kind == tiad.KindCertificateNotCompared)
		if !loadedNow && !clean {
			delete(f.instanceLogons, req.Address)
		}
	}()
	// The CPU asks credentials when its access control is on (unless
	// the fake's TIA kept a logon): answered, the download is logged on
	// for the user-management check. With credentialsAfterChecks it asks
	// them only after the checks.
	loggedOn := false
	pin := certificatePin(req.Decisions.TrustCertificate)
	pinCheck, certAsked, unheld := f.askCertificate(req.Address, pin)
	if certAsked != "" {
		return nil, outcomeUnknown("TIA: "+certAsked, nil)
	}
	if !f.credentialsAfterChecks {
		why, lo := f.login(req.Address, pw, f.blindTrust)
		if why != "" {
			return nil, outcomeUnknown("TIA: "+why, nil)
		}
		loggedOn = lo
	}
	credentialsAsked := loggedOn
	for _, q := range qs {
		if !knownQuestion(q.ID) {
			q.ID = tiad.QuestionOther
		}
		asked = append(asked, q)
		// TIA is online by its first check: a pin compared with nothing
		// cancels here, before anything is answered or loaded. TIA's own
		// certificate check compares it (Resolve).
		if unheld != "" && q.ID != tiad.QuestionCertificate {
			return nil, notCompared(unheld + "; nothing was loaded")
		}
		if req.DryRun {
			dq := append([]tiad.Question{}, asked...)
			if req.Hardware {
				dq = append(dq, tiad.HardwareQuestion())
			}
			if len(s.kept) > 0 {
				dq = append(dq, tiad.KeptQuestion(s.kept))
			}
			return tiad.DownloadResult{DryRun: true, Provisional: true, QuestionsIncomplete: true, Questions: dq, KeptDevices: keptList(s.kept), BlindTrust: f.blindTrust, CertificateCheck: pinCheck}, nil
		}
		// The RUN backstop (#1341): without the consent, a stop, a
		// reinitialize or a load of every block is a gate miss, never
		// answered.
		if relaxed && tiad.LayoutGateMissQuestion(q.ID) {
			if len(acting) > 0 {
				return nil, outcomeUnknown(tiad.LayoutGateMiss(q.ID, baseline)+"; and tiad cancelled the download at TIA's "+q.ID+" check, which the request does not answer yes", acting)
			}
			return nil, &failure{status: http.StatusConflict, kind: tiad.KindDecisionRequired,
				msg:  tiad.LayoutGateMiss(q.ID, baseline) + "; nothing was loaded",
				data: map[string]any{"questions": []tiad.Question{q}, "keptDevices": keptList(s.kept), "gateMiss": q.ID}}
		}
		now := reset
		if q.ID == tiad.QuestionUserManagement {
			now = reset.At(loggedOn, credentialsAsked, held, answeredBefore)
		}
		unanswered, declined := tiad.Resolve([]tiad.Question{q}, req.Decisions, haveProtection, haveConfigurationPassword, accessControlKept, now)
		if len(unanswered) == 0 && len(declined) == 0 {
			if q.ID == tiad.QuestionCertificate {
				pinCheck, unheld = tiad.CertificateCompared, ""
				if f.certTrusts == nil {
					f.certTrusts = map[string]certTrust{}
				}
				f.certTrusts[req.Address] = certTrust{fingerprint: pin}
			}
			// Acting by what the answer writes: start-after no and
			// user-management keep change nothing.
			yes, choice := true, ""
			switch q.ID {
			case tiad.QuestionStartAfter:
				yes = req.Decisions.StartAfter != nil && *req.Decisions.StartAfter
			case tiad.QuestionUserManagement:
				choice = tiad.UserManagementChoice(req.Decisions)
				if choice == tiad.AnswerReset {
					given = now.Route
				}
			}
			if tiad.ActingAnswer(q.ID, yes, choice) {
				acting = append(acting, q.ID)
			}
			continue
		}
		// A cancel after an acting answer is never a clean refusal: TIA
		// may have acted on it before it asked this check.
		if len(acting) > 0 {
			msg := "tiad cancelled the download at TIA's " + q.ID + " check, which the request does not answer yes"
			if q.ID == tiad.QuestionUserManagement && reset.Allowed && !now.Allowed {
				msg += "; at TIA's user-management check, " + now.Why
			}
			return nil, outcomeUnknown(msg, acting)
		}
		if len(unanswered) > 0 {
			return nil, &failure{status: http.StatusConflict, kind: tiad.KindDecisionRequired,
				msg:  "TIA asked a check the request does not answer; nothing was loaded (TIA asks one check at a time: answer it, and it may ask another)",
				data: map[string]any{"questions": unanswered, "keptDevices": keptList(s.kept)}}
		}
		return nil, &failure{status: http.StatusConflict, kind: tiad.KindDeclined,
			msg:  "TIA asked a check the request answers no; nothing was loaded",
			data: map[string]any{"questions": declined, "keptDevices": keptList(s.kept)}}
	}
	if asked == nil {
		asked = []tiad.Question{}
	}
	if f.credentialsAfterChecks {
		if why, _ := f.login(req.Address, pw, f.blindTrust); why != "" {
			return nil, outcomeUnknown("TIA: "+why, acting)
		}
	}
	state := "RUN"
	stopped := false
	for _, q := range asked {
		if q.ID == tiad.QuestionStopCPU {
			stopped = true
		}
	}
	if stopped && (req.Decisions.StartAfter == nil || !*req.Decisions.StartAfter) {
		state = "STOP"
	}
	rec := req
	rec.Secrets = nil
	f.downloads = append(f.downloads, Download{Session: s.id, Request: rec, State: state, EveryBlock: everyBlock})
	// A load may change the CPU's users: the evidence goes, and the
	// compare after it may record it again.
	loadedNow = true
	delete(f.instanceLogons, req.Address)
	f.loads[req.Address]++
	if req.Hardware {
		f.hardwareLoads[req.Address]++
		// A hardware load sets the CPU's access control and users as the
		// project holds them.
		if pw, ok := s.fullAccessPassword(); ok {
			f.logins[req.Address] = pw
		} else {
			delete(f.logins, req.Address)
		}
	}
	// tiad reports the mode only as TIA's messages say it: TIA says
	// nothing of a CPU it never stopped.
	said, source := "", ""
	if stopped {
		said, source = state, tiad.StateFromTIAMessage
	}
	f.loaded[req.Address] = s.id
	// The archive this load was archived as, once: a later load without
	// one (a dry run TIA ran) holds none.
	f.loadedArchive[req.Address] = s.archive
	s.restored = s.archive
	s.archive = ""
	s.changed = false
	// A dry run TIA asks nothing about cannot be cancelled: TIA loads,
	// and every adopt baseline for the CPU goes (#1347).
	if req.DryRun {
		if f.loadGen == nil {
			f.loadGen = map[string]int{}
		}
		f.loadGen[req.Address]++
		return nil, outcomeUnknown("TIA ran the dry run's download without asking a single check, so tiad could not cancel it", nil)
	}
	// Success only on evidence: an online compare right after, in the
	// same call, must be equal (it covers the PLC software only). The
	// compare failing, TIA's result state, and start-after named after a
	// load that ends in doubt are modelled by the C# fake only (process
	// tests, knobs downloadState, compareDiffers and compareTree).
	// The compare goes online again, after the load: a CPU the load
	// turned access control on for asks credentials now.
	why, cmpLoggedOn := f.login(req.Address, pw, f.blindTrust)
	if why != "" {
		return nil, outcomeUnknown("TIA reported the download loaded, but the compare right after it failed (TIA: "+why+")", acting)
	}
	// The compare is a go-online of its own, and TIA asks nothing now. A pin
	// still compared with nothing (TIA asked no check to cancel at) refuses
	// it, and the load is in doubt.
	if _, unheld := f.heldPin(req.Address, pin); unheld != "" {
		return nil, outcomeUnknown("TIA reported the download loaded, but the compare right after it failed (download compare: "+unheld+")", acting)
	}
	f.noteCompare(req.Address, pw, cmpLoggedOn, f.CompareResult == nil || f.CompareResult.Equal)
	if f.CompareResult != nil && !f.CompareResult.Equal {
		var names []string
		for _, d := range f.CompareResult.Differences {
			names = append(names, strings.TrimSpace(d.Object+" "+d.State))
		}
		fl := outcomeUnknown("TIA reported the download loaded, but the compare right after it differs ("+strings.Join(names, ", ")+")", acting)
		// The mode TIA's messages said, as the agent carries it.
		if said != "" {
			d, _ := fl.data.(map[string]any)
			if d == nil {
				d = map[string]any{}
			}
			d["state"], d["stateSource"] = said, source
			fl.data = d
		}
		return nil, fl
	}
	if s.turnOn && !s.turnOnLoaded {
		s.turnOnLoaded = true
		delete(f.turnOnPending, s.project)
	}
	res := tiad.DownloadResult{Downloaded: true, Questions: asked, State: said, StateSource: source, KeptDevices: keptList(s.kept), CompareEqual: true, BlindTrust: f.blindTrust, CertificateCheck: pinCheck}
	// As the agent's equal compare names them: every program block the
	// project holds, each seen identical ("Main [OB1]").
	for _, b := range s.projectBlocks() {
		res.Blocks = append(res.Blocks, fmt.Sprintf("%s [%s%d]", b.name, b.kind, b.number))
	}
	if req.Hardware {
		res.HardwareVerified = new(bool)
		res.Warning = "the hardware configuration is not verified: Openness has no online hardware compare, so only the PLC software was compared after loading"
		res.Attestation = attested
	}
	res.DeviceAttestation = s.deviceAttested
	res.UserManagementReset = given
	return res, nil
}

// knownQuestion is whether id is a pre-download check tiad maps from a
// TIA configuration type (siemens-ide.md §3.5).
func knownQuestion(id string) bool {
	switch id {
	case tiad.QuestionStopCPU, tiad.QuestionReinitialize, tiad.QuestionOverwrite, tiad.QuestionConsistentDownload, tiad.QuestionStartAfter,
		tiad.QuestionAlarmTexts, tiad.QuestionAllBlocks, tiad.QuestionUserManagement, tiad.QuestionIdentificationData,
		tiad.QuestionPassword, tiad.QuestionConfigurationPassword, tiad.QuestionCertificate:
		return true
	}
	return false
}

// outcomeUnknown is the agent's outcome_unknown for a download, naming
// the acting answers given before it ended and what they may have done.
func outcomeUnknown(why string, acting []string) *failure {
	msg := why
	var data any
	if len(acting) > 0 {
		// In the agent's order: stop, start, load, users, other.
		var stop, start, load, users, other bool
		for _, id := range acting {
			switch id {
			case tiad.QuestionStopCPU, tiad.QuestionReinitialize:
				stop = true
			case tiad.QuestionStartAfter:
				start = true
			case tiad.QuestionConsistentDownload, tiad.QuestionAlarmTexts, tiad.QuestionAllBlocks:
				load = true
			case tiad.QuestionUserManagement:
				users = true
			default:
				other = true
			}
		}
		var l []string
		if stop {
			l = append(l, "TIA may already have stopped the CPU: check its mode and start it")
		}
		if start {
			l = append(l, "TIA may already have started the CPU: check its mode")
		}
		if load {
			l = append(l, "TIA may already have loaded the software: compare")
		}
		if users {
			l = append(l, "TIA may already have reset the CPU's user management to the project's: check its users and access control")
		}
		if other {
			l = append(l, "TIA may already have acted on them: check the CPU's mode and compare")
		}
		msg += "; tiad had answered " + strings.Join(acting, ", ") + " before the download ended, so " + strings.Join(l, "; ")
		data = map[string]any{"actingAnswers": acting}
	}
	return &failure{status: http.StatusInternalServerError, kind: tiad.KindOutcomeUnknown,
		msg: msg + "; the CPU may or may not be loaded: compare before anything else", data: data}
}

func (f *Fake) compare(r *http.Request) (any, *failure) {
	s, fl := f.session(r)
	if fl != nil {
		return nil, fl
	}
	if fl := f.heldOnlineRefuses(s, "compare"); fl != nil {
		return nil, fl
	}
	var req tiad.CompareRequest
	if fl := decode(r, &req); fl != nil {
		return nil, fl
	}
	if fl := checkDeviceAttestation(req.DeviceAttestation); fl != nil {
		return nil, fl
	}
	if req.LayoutBaseline {
		// Asking again drops what an earlier compare took.
		s.adopted, s.adoptRefused = nil, ""
	}
	if f.CompareResult != nil {
		return *f.CompareResult, nil
	}
	// A project opened as found compares with its own CPU (the agent).
	addr, name := "", ""
	switch {
	case s.station != nil:
		addr, name = s.station.CPU.Address, s.station.CPU.Name
	case s.cpu != nil && s.node.read && s.node.address != "":
		addr, name = s.node.address, s.cpu.Name
	default:
		return nil, fail(http.StatusBadRequest, tiad.KindBadRequest, "the project has no station spec, and its CPU no address to compare with")
	}
	if !contains(f.Targets, addr) {
		return nil, fail(http.StatusForbidden, tiad.KindTargetRefused, "%s is not in TIAD_TARGETS", addr)
	}
	if _, fl := f.checkDevicePin(addr, "compare", req.DeviceAttestation); fl != nil {
		return nil, fl
	}
	why, loggedOn := f.login(addr, onlinePassword(req.Secrets), f.blindTrust)
	if why != "" {
		f.forgetFailedCompare(addr)
		return nil, fail(http.StatusInternalServerError, tiad.KindOperationFailed, "TIA: %s", why)
	}
	if !s.changed && (f.loaded[addr] == s.id || s.restored != "" && f.loadedArchive[addr] == s.restored) {
		f.noteCompare(addr, onlinePassword(req.Secrets), loggedOn, true)
		res := tiad.CompareResult{Equal: true, Differences: []tiad.Difference{}, BlindTrust: f.blindTrust, Address: addr}
		if req.LayoutBaseline {
			res.LayoutBaseline = f.takeAdoptBaseline(s, addr)
			s.adoptRefused = res.LayoutBaseline.Why
		}
		return res, nil
	}
	res := tiad.CompareResult{Differences: []tiad.Difference{{Object: name, State: "different"}}, BlindTrust: f.blindTrust, Address: addr}
	if req.LayoutBaseline {
		why := f.adoptBaselineRefusal(s)
		if why == "" {
			why = "the compare found the project not equal to the CPU"
		}
		res.LayoutBaseline = &tiad.AdoptBaselineResult{Why: why}
		s.adoptRefused = why
	}
	return res, nil
}

func (f *Fake) export(r *http.Request) (any, *failure) {
	s, fl := f.session(r)
	if fl != nil {
		return nil, fl
	}
	var req tiad.ExportRequest
	if fl := decode(r, &req); fl != nil {
		return nil, fl
	}
	dir, fl := cleanPath(req.Dir)
	if fl != nil {
		return nil, fl
	}
	// An export never writes into an open project's directory.
	if holder := f.projectDirHolding(dir); holder != nil {
		return nil, fail(http.StatusConflict, tiad.KindBusy, "%s is inside the directory of the open project %s", dir, holder.project)
	}
	var out []string
	put := func(name string, b []byte) {
		p := dir + "/" + name
		f.files[p] = b
		out = append(out, p)
	}
	switch req.Blocks {
	case "":
	case "scl", "xml":
		if scripted := f.scriptedXML(s); req.Blocks == "xml" && scripted != nil {
			for _, name := range slices.Sorted(maps.Keys(scripted)) {
				put(name, scripted[name])
			}
			break
		}
		for _, b := range s.blocks {
			put(b.Name+"."+req.Blocks, []byte(fmt.Sprintf("// fake export of %s %q\n", b.Kind, b.Name)))
		}
	default:
		return nil, fail(http.StatusBadRequest, tiad.KindBadRequest, "blocks %q: one of scl, xml or empty", req.Blocks)
	}
	if req.TagTables {
		put("tagtables.xml", []byte("<!-- fake tag tables -->\n"))
	}
	if req.Hardware || req.GSDML {
		if s.station == nil {
			return nil, fail(http.StatusBadRequest, tiad.KindBadRequest, "the project has no station spec")
		}
	}
	if req.Hardware {
		b, _ := json.MarshalIndent(s.station, "", "  ")
		put("station.json", b)
	}
	if req.GSDML {
		put("GSDML-V2.4-fake-"+s.station.CPU.Name+".xml", []byte("<!-- fake I-device GSDML -->\n"))
	}
	if out == nil {
		out = []string{}
	}
	return tiad.ExportResult{Files: out}, nil
}

// SetExportXML scripts an export of blocks as XML, by path below its
// directory (blocks/naut_Wash.xml): project is what a project exports,
// upload what one exports after an upload. nil keeps the fake's own.
func (f *Fake) SetExportXML(project, upload map[string][]byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.projectXML, f.uploadXML = project, upload
}

func (f *Fake) scriptedXML(s *session) map[string][]byte {
	if s.uploaded {
		return f.uploadXML
	}
	return f.projectXML
}

func (f *Fake) upload(r *http.Request) (any, *failure) {
	s, fl := f.session(r)
	if fl != nil {
		return nil, fl
	}
	if fl := f.heldOnlineRefuses(s, "upload"); fl != nil {
		return nil, fl
	}
	var req tiad.UploadRequest
	if fl := decode(r, &req); fl != nil {
		return nil, fl
	}
	if s.station == nil || !contains(f.Targets, s.station.CPU.Address) {
		return nil, fail(http.StatusForbidden, tiad.KindTargetRefused, "the project's CPU is not in TIAD_TARGETS")
	}
	pinned, err := tiad.NormalizeCertificatePin(req.TrustCertificate)
	if err != nil {
		return nil, fail(http.StatusBadRequest, tiad.KindBadRequest, "upload: trustCertificate %v", err)
	}
	if pinned != "" && req.TrustUnverifiedCertificate {
		return nil, fail(http.StatusBadRequest, tiad.KindBadRequest, "upload: trustCertificate and trustUnverifiedCertificate exclude each other: one trusts exactly the pinned certificate, the other any")
	}
	check, fl := f.uploadCertificate(s, s.station.CPU.Address, onlinePassword(req.Secrets), pinned)
	if fl != nil {
		return nil, fl
	}
	// The upload's own TLS question shows no certificate, so no pin
	// answers it. The fake does not model trusting it blindly (tiad-fake
	// does).
	if f.certificate.Presented != "" && !f.tlsTrusted && !req.TrustUnverifiedCertificate {
		s.compiled, s.unclean = false, true
		return nil, fail(http.StatusInternalServerError, tiad.KindOperationFailed, "TIA: %s", onlineRefused(s.station.CPU.Address, "trust the TLS certificate of PLC_1"))
	}
	if why := f.askLogin(s.station.CPU.Address, onlinePassword(req.Secrets), f.blindTrust); why != "" {
		return nil, fail(http.StatusInternalServerError, tiad.KindOperationFailed, "TIA: %s", why)
	}
	s.compiled = false
	s.changed = true
	s.uploaded = true
	s.uploadedFrom = ""
	s.kept = nil
	// The bench CPU's setting, as the S2a upload found it, its name, and
	// its IO device, which the CPU's station does not hold.
	s.protection, s.protectedWith = ProtectionNone, ""
	s.accessControl = f.uploadAccessControl()
	s.webServer, s.webHTTPS = f.uploadWeb, false
	s.ensureAccess()
	s.access.anonymous = f.uploadAnonymous
	s.access.dropGrants()
	s.access.anonymousRoles = nil
	for _, ar := range f.uploadAnonymousRoles {
		s.access.anonymousRoles = append(s.access.anonymousRoles, ar.Name)
		if !ar.System {
			rights := map[string]bool{}
			for _, x := range ar.Rights {
				rights[x] = true
			}
			s.access.roles[ar.Name] = rights
		}
	}
	for _, u := range f.uploadUsers {
		if _, ok := s.access.users[u]; !ok {
			s.access.users[u] = &fakeUser{roles: map[string]bool{}}
		}
	}
	// What this session made in the users and roles belongs to the
	// station the upload replaces.
	removed := s.removeMade()
	// Unclean until the CPU is known to be the pinned one.
	s.unclean = true
	up := f.device()
	s.cpu = &tiad.ProjectCPU{Name: UploadedCPUName, Order: up.Order, Firmware: up.Firmware}
	s.others = []tiad.KeptDevice{UploadedIODevice()}
	s.node, s.restored = uploadedNode(s.station.CPU.Address), ""
	// Trust on first use: the first upload pins the CPU's identity; every
	// later one must match it.
	read := f.device()
	address := s.station.CPU.Address
	pin := tiad.PinFirstTrust
	held, ok := f.pins[address]
	if err := read.Validate(); err != nil {
		what := "nothing was pinned"
		if ok {
			what = "the device pin was not checked"
		}
		return nil, fail(http.StatusConflict, tiad.KindDeviceUnverified,
			"the upload from %s went through, but the CPU's identity could not be read from it (%v), so %s; do not download from this session", address, err, what)
	}
	if !ok && check != "" {
		pin = tiad.PinNone
	} else if !ok {
		f.pins[address] = read
	} else if diff := tiad.DeviceMismatch(held, read); diff != "" {
		return nil, deviceChanged(address, held, read, diff,
			"The pin stands; the session's project now holds that CPU's program: do not download from it.")
	} else {
		pin = tiad.PinMatched
	}
	s.unclean = false
	// The project's CPU is now what this CPU reported, and the project
	// what it runs: it compares equal while that load stands.
	s.uploadedFrom = address
	s.restored, s.changed = f.loadedArchive[address], false
	if f.UploadCPUError != "" {
		// The agent's upload that could not read the project's CPU.
		return tiad.UploadResult{TrustedBlindly: []string{}, Device: read, Pin: pin, CertificateCheck: check, CPUError: f.UploadCPUError, RemovedAccess: removed, BlindTrust: f.blindTrust}, nil
	}
	return tiad.UploadResult{TrustedBlindly: []string{}, Device: read, Pin: pin, CertificateCheck: check, CPU: *s.cpu, RemovedAccess: removed, BlindTrust: f.blindTrust}, nil
}

// FingerprintScript scripts the fake CPU's fingerprint reads.
type FingerprintScript struct {
	// AsksTLS makes a read ask TLS trust, as the bench CPU's does (#789
	// stage 1b), until the fake's TIA trusted once.
	AsksTLS bool
	// AsksPasswordOnly makes TIA's fingerprint service ask its
	// password-only logon (OnlineReadAccessPassword, #1336) even when the
	// project's connection asked no credentials: a CPU whose anonymous user
	// may go online but not read. A CPU with access control on that the
	// read reaches the service of asks it anyway.
	AsksPasswordOnly bool
	// Items, when set, is what every read returns instead of the fake
	// CPU's own; NoItems makes it return none.
	Items   []tiad.FingerprintItem
	NoItems bool
	// Fails makes every read fail inside TIA's side with this message.
	Fails string
}

// SetFingerprint scripts the fingerprint reads.
func (f *Fake) SetFingerprint(fs FingerprintScript) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fingerprint = fs
}

// BlindTrust is the fake agent's record of its TIA instance's blind trust,
// or nil.
func (f *Fake) BlindTrust() *tiad.BlindTrust {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.blindTrust == nil {
		return nil
	}
	b := *f.blindTrust
	return &b
}

// recordBlindTrust is the agent's RecordBlindTrust: the first trust sets
// the instance's record.
func (f *Fake) recordBlindTrust(call, session, address string, trusted []string) {
	if len(trusted) == 0 {
		return
	}
	clear(f.instanceLogons)
	for a, had := range f.certTrusts {
		had.stale = true
		f.certTrusts[a] = had
	}
	if f.blindTrust != nil {
		return
	}
	f.blindTrust = &tiad.BlindTrust{Since: time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), Call: call, Session: session, Address: address,
		Questions: append([]string(nil), trusted...)}
}

// fingerprintUnknownTrust is the agent's UnknownTrust.
const fingerprintUnknownTrust = "unknown: the call failed after its trustUnverifiedCertificate opt-in, so TIA may have trusted a certificate"

// fingerprintItems is the fake CPU's fingerprint: the bench's eight
// identifiers, with synthetic values that change as TIA's do (#789 stage
// (C)): DownloadId and the change counters on every load, Hardware on a
// hardware load.
func (f *Fake) fingerprintItems(address string) []tiad.FingerprintItem {
	n, hw := f.loads[address], f.hardwareLoads[address]
	return []tiad.FingerprintItem{
		{Identifier: "TextLists", Value: "fake-textlists-1"},
		{Identifier: "Hardware", Value: "fake-hardware-" + strconv.Itoa(hw)},
		{Identifier: "Certificates", Value: "fake-certificates-1"},
		{Identifier: "Routing", Value: "fake-routing-1"},
		{Identifier: "Connection", Value: "fake-connection-1"},
		{Identifier: "DownloadId", Value: "fake-download-" + strconv.Itoa(n)},
		{Identifier: "ChangeCounterPersistent", Value: strconv.Itoa(100 + n)},
		{Identifier: "ChangeCounterRetain", Value: strconv.Itoa(100 + n)},
	}
}

func (f *Fake) readFingerprint(r *http.Request) (any, *failure) {
	s, fl := f.session(r)
	if fl != nil {
		return nil, fl
	}
	if fl := f.heldOnlineRefuses(s, "read the fingerprint"); fl != nil {
		return nil, fl
	}
	var req tiad.FingerprintRequest
	if fl := decode(r, &req); fl != nil {
		return nil, fl
	}
	if fl := checkDeviceAttestation(req.DeviceAttestation); fl != nil {
		return nil, fl
	}
	if s.station == nil {
		return nil, fail(http.StatusBadRequest, tiad.KindBadRequest, "the project has no station spec")
	}
	address := s.station.CPU.Address
	if !contains(f.Targets, address) {
		return nil, fail(http.StatusForbidden, tiad.KindTargetRefused, "%s is not in TIAD_TARGETS", address)
	}
	if _, fl := f.checkDevicePin(address, "fingerprint read", req.DeviceAttestation); fl != nil {
		return nil, fl
	}
	// A fingerprint read never logs on (#1336): its secrets are not used.
	return f.fingerprintOf(s, address, req.TrustUnverifiedCertificate, fingerprintTrustFix)
}

// fingerprintOf is the agent's audited read, once its gates passed: the
// trust path, then a check that the read is whole. fix is what a refusal
// of TIA's TLS question names.
func (f *Fake) fingerprintOf(s *session, address string, trust bool, fix string) (tiad.FingerprintResult, *failure) {
	const call = "fingerprint read"
	if f.fingerprint.Fails != "" {
		if trust {
			f.recordBlindTrust(call, s.id, address, []string{fingerprintUnknownTrust})
		}
		return tiad.FingerprintResult{}, fail(http.StatusInternalServerError, tiad.KindOperationFailed, "TIA: %s", f.fingerprint.Fails)
	}
	// Going online first (the project's connection, which asks
	// credentials when the CPU's access control is on), then TIA's
	// fingerprint service, which asks TLS trust, then, on a CPU with
	// access control on, a password-only logon (#1336). A fingerprint read
	// never logs on: credentials going online are answered no and the
	// service is never called; the password-only logon is answered no.
	// Neither touches the agent's logon evidence or its blind trust.
	// tiad answered credentials for the CPU earlier in this instance: its
	// access control is on, refused before going online.
	if f.answered[address] {
		return tiad.FingerprintResult{}, fail(http.StatusConflict, tiad.KindFingerprintUnavailable, "%s", fingerprintUnavailableBefore(address))
	}
	_, locked := f.logins[address]
	if locked && !(f.keepsLogon && f.keptLogons[address]) {
		return tiad.FingerprintResult{}, fail(http.StatusConflict, tiad.KindFingerprintUnavailable, "%s", fingerprintUnavailable(address, false, true))
	}
	trusted := []string{}
	if f.fingerprint.AsksTLS && !f.tlsTrusted {
		ask := "trust the TLS certificate of PLC_1 [" + address + "]: certificate not matching"
		if !trust {
			return tiad.FingerprintResult{}, fail(http.StatusInternalServerError, tiad.KindOperationFailed,
				"TIA: %s; %s", onlineRefused(address, ask), fix)
		}
		f.tlsTrusted = true
		trusted = append(trusted, ask)
	}
	if locked || f.fingerprint.AsksPasswordOnly {
		// The read failed after its trust: the agent records it as
		// unknown (TrustingCall).
		if trust && len(trusted) > 0 {
			f.recordBlindTrust(call, s.id, address, []string{fingerprintUnknownTrust})
		}
		return tiad.FingerprintResult{}, fail(http.StatusConflict, tiad.KindFingerprintUnavailable, "%s", fingerprintUnavailable(address, true, len(trusted) == 0))
	}
	f.recordBlindTrust(call, s.id, address, trusted)
	items := f.fingerprintItems(address)
	if f.fingerprint.Items != nil {
		items = append([]tiad.FingerprintItem(nil), f.fingerprint.Items...)
	}
	if f.fingerprint.NoItems {
		items = nil
	}
	if why := checkFingerprint(items); why != "" {
		return tiad.FingerprintResult{}, fail(http.StatusInternalServerError, tiad.KindOperationFailed, "fingerprint read: %s", why)
	}
	return tiad.FingerprintResult{Address: address, Items: items, TrustedBlindly: trusted, BlindTrust: f.blindTrust}, nil
}

// FingerprintUseVerify is the fix the agent's fingerprint_unavailable
// names (FingerprintRule.UseVerify).
const FingerprintUseVerify = `use verify (a compare logged on as "nautilus" with secrets.fullAccessPassword) as this CPU's reference`

// fingerprintUnavailable is the agent's FingerprintRule.Unavailable:
// service says TIA's fingerprint service asked the password-only logon
// (else the project's connection asked credentials), nothingTrusted that
// the read trusted no certificate.
func fingerprintUnavailable(address string, service, nothingTrusted bool) string {
	how := "TIA asked credentials going online"
	if service {
		how = "TIA's fingerprint service asked a password-only logon (OnlineReadAccessPassword)"
	}
	sent := "No password was sent; "
	if nothingTrusted {
		sent = "Nothing was trusted and no password was sent; "
	}
	return "fingerprint unavailable: the CPU at " + address + " has access control on (" + how + "), and a fingerprint read never logs on: " +
		"TIA's fingerprint service reads over a connection of its own, which needs a blind certificate trust and then a password-only logon, " +
		"and tiad sends no password over a connection it cannot verify. " + sent + FingerprintUseVerify
}

// fingerprintUnavailableBefore is the agent's
// FingerprintRule.UnavailableBefore.
func fingerprintUnavailableBefore(address string) string {
	return "fingerprint unavailable: the CPU at " + address + " has access control on (" + FingerprintAnsweredBefore + "), and a fingerprint read never logs on: " +
		"TIA's fingerprint service reads over a connection of its own, which needs a blind certificate trust and then a password-only logon, " +
		"and tiad sends no password over a connection it cannot verify. Nothing was trusted and no password was sent; " + FingerprintUseVerify +
		"; if its access control was turned off since, close every session (the agent then retires the TIA instance) and read again"
}

// FingerprintAnsweredBefore is how the agent's refusal before going online
// says the access control showed (FingerprintRule.AnsweredBeforeHow).
const FingerprintAnsweredBefore = "tiad answered its credentials question earlier in this TIA instance"

// fingerprintTrustFix is the agent's fix for a fingerprint read TIA's TLS
// question refused.
const fingerprintTrustFix = "to read it anyway, trust the CPU's certificate blindly (trustUnverifiedCertificate: true); the agent's TIA instance then keeps that trust, and a download in it needs decisions.acceptBlindTrust, until every session is closed (the agent then retires that instance) or the agent restarts"

// checkFingerprint is the agent's FingerprintRule.Check.
func checkFingerprint(items []tiad.FingerprintItem) string {
	const maxItems, maxIdentifier, maxValue = 64, 128, 1024
	if len(items) == 0 {
		return "TIA's fingerprint service returned no items"
	}
	if len(items) > maxItems {
		return fmt.Sprintf("TIA's fingerprint service returned %d items, more than %d", len(items), maxItems)
	}
	seen := map[string]bool{}
	for _, it := range items {
		switch {
		case it.Identifier == "":
			return "TIA's fingerprint service returned an item with no identifier"
		case len(it.Identifier) > maxIdentifier:
			return fmt.Sprintf("TIA's fingerprint service returned an identifier longer than %d bytes", maxIdentifier)
		case len(it.Value) > maxValue:
			return fmt.Sprintf("TIA's fingerprint service returned a value longer than %d bytes for %q", maxValue, it.Identifier)
		case seen[it.Identifier]:
			return fmt.Sprintf("TIA's fingerprint service returned %q twice", it.Identifier)
		}
		seen[it.Identifier] = true
	}
	return ""
}

// BenchDevice is the fake CPU's identity unless a test says otherwise.
func BenchDevice() tiad.DeviceIdentity {
	return tiad.DeviceIdentity{Order: "6ES7 510-1DK03-0AB0", Firmware: "V3.1"}
}

func (f *Fake) device() tiad.DeviceIdentity {
	if f.Device == (tiad.DeviceIdentity{}) {
		return BenchDevice()
	}
	return f.Device
}

// SetDevice scripts the CPU's identity and whether it can be read online.
func (f *Fake) SetDevice(d tiad.DeviceIdentity, noIdentify bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Device = d
	f.NoIdentify = noIdentify
}

func describe(d tiad.DeviceIdentity) string {
	show := func(v *string) string {
		if v == nil {
			return "not read"
		}
		return strconv.Quote(*v)
	}
	return "order " + show(&d.Order) + ", firmware " + show(&d.Firmware) + ", serial " + show(d.Serial) + ", mac " + show(d.MAC)
}

func deviceChanged(address string, pinned, now tiad.DeviceIdentity, diff, what string) *failure {
	return fail(http.StatusConflict, tiad.KindDeviceChanged,
		"device changed at %s: %s (pinned: %s; now: %s). %s If the CPU was replaced or updated on purpose, re-pin it: POST /v1/pins/%s with replace: true (audited)",
		address, diff, describe(pinned), describe(now), what, address)
}

// checkDevicePin is the agent's CheckDevicePin: with a device pin, the
// CPU's identity read online must match it; one it cannot read fails
// closed unless att, the operator's reading of it, matches the pin at the
// pin's precision. It returns the attestation it rested on, nil when none,
// and never adds or changes a pin.
func (f *Fake) checkDevicePin(address, call string, att *tiad.DeviceAttestation) (*tiad.DeviceAttestationRecord, *failure) {
	pinned, ok := f.pins[address]
	if !ok {
		return nil, nil
	}
	if f.NoIdentify {
		const why = "this agent's TIA side cannot read a CPU's identity online yet"
		if att == nil {
			return nil, fail(http.StatusConflict, tiad.KindDeviceUnverified,
				"%s has a device pin, but its identity could not be read (%s), so the pin cannot be checked; the %s was refused before it began%s", address, why, call, unverifiable(address))
		}
		if gap := tiad.DeviceAttestationGap(pinned, *att); gap != "" {
			return nil, fail(http.StatusConflict, tiad.KindDeviceUnverified,
				"%s has a device pin, but its identity could not be read (%s), and the attestation cannot stand in for it: %s; the %s was refused before it began", address, why, gap, call)
		}
		if diff := tiad.DeviceAttestationMismatch(pinned, *att); diff != "" {
			return nil, deviceChanged(address, pinned, tiad.DeviceIdentity{Order: att.Order, Firmware: att.Firmware}, diff,
				"The "+call+" was refused before it began (the identity is the attestation by "+strconv.Quote(att.By)+").")
		}
		return &tiad.DeviceAttestationRecord{By: att.By, Order: att.Order, Firmware: att.Firmware, Pinned: pinned, At: fakeNow()}, nil
	}
	now := f.device()
	// An identity read but unusable is a read: no attestation stands in.
	if err := now.Validate(); err != nil {
		return nil, fail(http.StatusConflict, tiad.KindDeviceUnverified,
			"%s has a device pin, but its identity could not be read (%v), so the pin cannot be checked; the %s was refused before it began; an attestation does not stand in for an identity tiad read and could not use", address, err, call)
	}
	if diff := tiad.DeviceMismatch(pinned, now); diff != "" {
		return nil, deviceChanged(address, pinned, now, diff, "The "+call+" was refused before it began.")
	}
	return nil, nil
}

// unverifiable is the agent's Unverifiable: what lifts a
// device_unverified refusal, and what does not.
func unverifiable(address string) string {
	return "; to go ahead, read the CPU's order number and firmware off the device itself (its label or display) and attest them " +
		"(deviceAttestation: {by, order, firmware}; naut: --attest-order and --attest-firmware): tiad compares them with the pin, audited. " +
		"It lifts for good once tiad can read a CPU's identity online (#789); a re-pin (POST /v1/pins/" + address +
		", audited) records a new identity but cannot lift this"
}

// checkDeviceAttestation is the agent's ReadDeviceAttestation check: a
// malformed attestation is a bad request.
func checkDeviceAttestation(a *tiad.DeviceAttestation) *failure {
	if a == nil {
		return nil
	}
	if err := a.Validate(); err != nil {
		return fail(http.StatusBadRequest, tiad.KindBadRequest, "%v", err)
	}
	return nil
}

func (f *Fake) listPins(*http.Request) (any, *failure) {
	out := []tiad.Pin{}
	for _, a := range sortedAddrs(f.pins) {
		d := f.pins[a]
		out = append(out, tiad.Pin{Address: a, Device: d, Holds: d.Holds()})
	}
	return map[string]any{"pins": out}, nil
}

func sortedAddrs(m map[string]tiad.DeviceIdentity) []string {
	var out []string
	for a := range m {
		out = append(out, a)
	}
	sort.Strings(out)
	return out
}

func (f *Fake) setPin(r *http.Request) (any, *failure) {
	address := r.PathValue("address")
	if !station.IsIPv4(address) {
		return nil, fail(http.StatusBadRequest, tiad.KindBadRequest, "pin: address %s is not an IPv4 address", strconv.Quote(address))
	}
	if !contains(f.Targets, address) {
		return nil, fail(http.StatusForbidden, tiad.KindTargetRefused, "%s is not in TIAD_TARGETS", address)
	}
	var req tiad.PinRequest
	if fl := decode(r, &req); fl != nil {
		return nil, fl
	}
	if err := req.Validate(); err != nil {
		return nil, fail(http.StatusBadRequest, tiad.KindBadRequest, "%v", err)
	}
	prev, ok := f.pins[address]
	if ok && !req.Replace {
		return nil, fail(http.StatusBadRequest, tiad.KindBadRequest, "pin: %s is pinned already (%s); replace it with replace: true", address, describe(prev))
	}
	if !ok && req.Replace {
		return nil, fail(http.StatusNotFound, tiad.KindNotFound, "pin: %s has no device pin to replace", address)
	}
	f.pins[address] = *req.Device
	p := tiad.Pin{Address: address, Device: *req.Device, Holds: req.Device.Holds()}
	if ok {
		p.Previous = &prev
	}
	return p, nil
}

func (f *Fake) save(r *http.Request) (any, *failure) {
	s, fl := f.session(r)
	if fl != nil {
		return nil, fl
	}
	var req struct {
		Archive bool `json:"archive"`
	}
	if fl := decode(r, &req); fl != nil {
		return nil, fl
	}
	if s.unclean {
		return nil, uncleanFailure("saving it")
	}
	if s.foreignChanged {
		return nil, foreignUnusable("saving it")
	}
	if s.turnOn && !s.turnOnLoaded {
		return nil, fail(http.StatusBadRequest, tiad.KindBadRequest, "%s", TurnOnSaveRefused)
	}
	p := s.project
	if req.Archive {
		p = strings.TrimSuffix(p, ".ap21") + ".zap21"
	}
	if f.saved == nil {
		f.saved = map[string]savedProject{}
	}
	sp := s.snapshot()
	f.saved[p] = sp
	if !req.Archive {
		f.files[p] = []byte("fake TIA project")
		return map[string]string{"path": p}, nil
	}
	// An archive's bytes differ each time, as a real one's do, and hold
	// the project wherever they are copied: an adopt retrieves it.
	f.archiveN++
	b := []byte(fmt.Sprintf("fake TIA project archive %d of %s (saved)", f.archiveN, s.project))
	f.files[p] = b
	sum := sha256.Sum256(b)
	f.savedArchives[hex.EncodeToString(sum[:])] = sp
	return map[string]string{"path": p}, nil
}

// StationChanges describes, in words, what applying next over prev
// changes. The real agent reports TIA's own account; the fake's is enough
// to tell "nothing" from "something" and to name added and removed
// devices and modules.
func StationChanges(prev *tiad.Station, next tiad.Station) []string {
	out := []string{}
	if prev == nil {
		return append(out, "station created")
	}
	if prev.CPU != next.CPU {
		out = append(out, "cpu "+next.CPU.Name+" changed")
	}
	if !jsonEqual(prev.WebServer, next.WebServer) {
		out = append(out, "web server changed")
	}
	mods := func(ms []tiad.Module) map[int]tiad.Module {
		m := map[int]tiad.Module{}
		for _, x := range ms {
			m[x.Slot] = x
		}
		return m
	}
	pm, nm := mods(prev.Modules), mods(next.Modules)
	for _, slot := range sortedKeys(pm, nm) {
		a, inA := pm[slot]
		b, inB := nm[slot]
		switch {
		case !inA:
			out = append(out, fmt.Sprintf("module slot %d added", slot))
		case !inB:
			out = append(out, fmt.Sprintf("module slot %d removed", slot))
		case !jsonEqual(a, b):
			out = append(out, fmt.Sprintf("module slot %d changed", slot))
		}
	}
	devs := func(p *tiad.Profinet) map[string]tiad.Device {
		m := map[string]tiad.Device{}
		if p != nil {
			for _, d := range p.Devices {
				m[d.Name] = d
			}
		}
		return m
	}
	pd, nd := devs(prev.Profinet), devs(next.Profinet)
	names := map[string]bool{}
	for n := range pd {
		names[n] = true
	}
	for n := range nd {
		names[n] = true
	}
	var sorted []string
	for n := range names {
		sorted = append(sorted, n)
	}
	sort.Strings(sorted)
	for _, n := range sorted {
		a, inA := pd[n]
		b, inB := nd[n]
		switch {
		case !inA:
			out = append(out, "device "+n+" added")
		case !inB:
			out = append(out, "device "+n+" removed")
		case !jsonEqual(a, b):
			out = append(out, "device "+n+" changed")
		}
	}
	if (prev.Profinet == nil) != (next.Profinet == nil) ||
		prev.Profinet != nil && next.Profinet != nil && prev.Profinet.UpdateTime != next.Profinet.UpdateTime {
		out = append(out, "IO system changed")
	}
	return out
}

func sortedKeys(a, b map[int]tiad.Module) []int {
	seen := map[int]bool{}
	var out []int
	for _, m := range []map[int]tiad.Module{a, b} {
		for k := range m {
			if !seen[k] {
				seen[k] = true
				out = append(out, k)
			}
		}
	}
	sort.Ints(out)
	return out
}

func jsonEqual(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

func contains(xs []string, x string) bool {
	for _, s := range xs {
		if s == x {
			return true
		}
	}
	return false
}
