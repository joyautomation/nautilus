package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/joyautomation/nautilus/internal/hmibuild"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/server"
)

// naut run --sim-only: what naut check --sim-only (simonly.go) does to the
// project, and what is left for a controller that stays up: where it keeps
// its state, what of the environment it listens to, and that it says so.

// simStateDir is where this process keeps the controller's state in sim-only:
// the retained values, the audit journal, the users, the notes. "" outside it.
var simStateDir string

// simDrivers is --sim-drivers: whether the replaced drivers answer
// (simDriversOnline, the default) or were never reached.
var simDrivers = simDriversOnline

const (
	simDriversOnline  = "online"
	simDriversOffline = "offline"
)

// enterSimRun is naut run's --sim-only and --state-dir, once the flags are
// read and before anything of the project is. ok is false when the run ends
// here, with the exit code to end it with; else done is called at the end.
func enterSimRun(fset *flag.FlagSet, manifest, stateDir string) (code int, done func(), ok bool) {
	dir, problems, err := openSimOnly(fset, manifest)
	if err != nil {
		fprintf(os.Stderr, "naut run: --sim-only %v\n", err)
		return 2, nil, false
	}
	for _, p := range problems {
		fprintf(os.Stderr, "naut run: %s: %s\n", filepath.Join(dir, filepath.FromSlash(p.File)), p.Msg)
	}
	if len(problems) > 0 {
		fprintln(os.Stderr, "naut run: nothing was started: sim-only reads nothing from a project that leads out of itself")
		return 1, nil, false
	}
	sd, done, err := makeSimState(stateDir, dir)
	if err != nil {
		fprintln(os.Stderr, "naut run: --state-dir:", err)
		return 2, nil, false
	}
	simStateDir = sd
	kept := ""
	if stateDir == "" {
		kept = ", removed at the end: --state-dir names one that stays"
	}
	fprintf(os.Stderr, "sim-only: the controller's state is in %s%s\n", sd, kept)
	if st, err := os.Stat(sd); err == nil && goruntime.GOOS != "windows" && st.Mode().Perm()&0o077 != 0 {
		fprintf(os.Stderr, "sim-only: warning: other users of this machine have access to %s (mode %04o); chmod 700 makes it yours alone\n", sd, uint32(st.Mode().Perm()))
	}
	return 0, done, true
}

// simPacks is where a sim-only build unpacks naut's HMI packages when this
// user's cache directory cannot have them: with the state, or for a check,
// which keeps none, in a directory of its own until simPacksDone. Never under a
// fixed name in the shared temporary directory, where somebody else can put them
// first. It is nil outside sim-only.
func simPacks(projectDir string) func() (string, error) {
	if !project.SimOnly() {
		return nil
	}
	return func() (string, error) {
		if simStateDir != "" {
			return simStateDir, nil
		}
		if simPacksDir == "" {
			dir, done, err := makeSimState("", projectDir)
			if err != nil {
				return "", err
			}
			simPacksDir, simPacksDone = dir, done
		}
		return simPacksDir, nil
	}
}

var (
	simPacksDir  string
	simPacksDone = func() {}
)

// makeSimState makes the state directory and returns its real path. With no
// name it is a new one that only this user can open, and done removes it.
func makeSimState(name, projectDir string) (dir string, done func(), err error) {
	if name == "" {
		if err := apartFrom(os.TempDir(), projectDir, false); err != nil {
			return "", nil, fmt.Errorf("the temporary directory cannot be used: %w", err)
		}
		if dir, err = os.MkdirTemp("", "naut-sim-*"); err != nil {
			return "", nil, err
		}
		return dir, func() { _ = os.RemoveAll(dir) }, nil
	}
	// Judged before it is made, so a refusal leaves nothing in the project.
	if err := apartFrom(name, projectDir, true); err != nil {
		return "", nil, err
	}
	if err := os.MkdirAll(name, 0o700); err != nil {
		return "", nil, err
	}
	if dir, err = filepath.Abs(name); err == nil {
		dir, err = filepath.EvalSymlinks(dir)
	}
	return dir, func() {}, err
}

// apartFrom refuses a directory that is the project or inside it, where the
// project could ship its own state (a program to run in place of its source,
// its own users), and with around also one that the project is inside of. The
// directories are compared, not their names, so a link, or another spelling on
// a file system that takes it, hides nothing. name need not exist yet.
func apartFrom(name, projectDir string, around bool) error {
	within := func(p, dir string) (bool, error) {
		p, err := filepath.Abs(p)
		if err != nil {
			return false, err
		}
		for { // what is not there yet is where its nearest directory is
			if _, err := os.Stat(p); err == nil {
				break
			} else if up := filepath.Dir(p); up != p {
				p = up
			} else {
				return false, err
			}
		}
		if p, err = filepath.EvalSymlinks(p); err != nil {
			return false, err
		}
		want, err := os.Stat(dir)
		if err != nil {
			return false, err
		}
		for {
			if st, err := os.Stat(p); err != nil {
				return false, err
			} else if os.SameFile(st, want) {
				return true, nil
			}
			up := filepath.Dir(p)
			if up == p {
				return false, nil
			}
			p = up
		}
	}
	if in, err := within(name, projectDir); err != nil {
		return err
	} else if in {
		return fmt.Errorf("%s is in the project: what naut keeps must not come from it", name)
	}
	if st, err := os.Stat(name); !around || err != nil || !st.IsDir() {
		return nil // one that is not there yet holds nothing
	}
	if in, err := within(projectDir, name); err != nil {
		return err
	} else if in {
		return fmt.Errorf("%s holds the project: name a directory beside it", name)
	}
	return nil
}

// simEnv is the environment variables that still count in sim-only, all of
// them the starter's: where to listen and with which certificate, the tokens
// and host names let in, and the supervisor's socket. One that is not here
// reads as unset: it could name a place to reach.
const simEnv = "NAUTILUS_ADDR NAUTILUS_TLS_CERT NAUTILUS_TLS_KEY NAUTILUS_TOKEN NAUTILUS_ALLOWED_HOSTS NOTIFY_SOCKET WATCHDOG_USEC WATCHDOG_PID"

// runEnv is os.Getenv for naut run. Everything below runProject takes it from
// there (TestEveryFileThatReadsTheEnvironmentIsListed).
func runEnv(name string) string {
	if project.SimOnly() && !slices.Contains(strings.Fields(simEnv), name) && !strings.HasPrefix(name, "NAUTILUS_TOKEN_") {
		return ""
	}
	return os.Getenv(name)
}

// simProject points a loaded project's state at the state directory, also what
// it has no key for, since the defaults are the working directory and the
// user's home. It says what does something else than the project asks for.
func simProject(proj *project.Project, stderr io.Writer) error {
	if !project.SimOnly() {
		return nil
	}
	if simDrivers == simDriversOffline {
		if err := proj.SimDriversOffline(); err != nil {
			return err
		}
	}
	proj.AuthStateDir = simStateDir
	a := project.AuditConfig{}
	if proj.Audit != nil {
		a = *proj.Audit
	}
	a.Path = filepath.Join(simStateDir, "audit")
	proj.Audit = &a
	for _, r := range proj.SimReplaced {
		fprintln(stderr, "sim-only:", r)
	}
	if was := simState.Load(); was != nil {
		st := *was
		st.Replaced = append([]project.SimReplaced{}, proj.SimReplaced...)
		simState.Store(&st)
	}
	return nil
}

// simCameras lists the project's cameras as off. cameraOptions sees none of
// them, so nothing that could reach one is built.
func simCameras(sopts *server.Options, proj *project.Project) {
	if list := proj.SimCameras(); len(list) > 0 {
		server.CamerasOff{Cameras: list, Reason: project.SimSwitchedOff}.Install(sopts)
	}
}

// simAuth is withAuth in sim-only. The project chooses its service tokens'
// names, and one whose secret the starter has not set does not stop the run:
// nobody can present it. The auth: block stays, whoever it still lets in.
func simAuth(sopts *server.Options, proj *project.Project, getenv func(string) string, stderr io.Writer) error {
	if proj.Auth == nil {
		return nil
	}
	secrets, missing, err := readServiceTokens(proj.Auth.ServiceTokens(), sopts.AuthToken, getenv)
	if err != nil {
		return err
	}
	for _, name := range missing {
		r := project.SimReplaced{Key: "auth.service-tokens." + name, Action: project.SimActionOff}
		fprintf(stderr, "sim-only: %s: %s is not set\n", r, serviceTokenEnv(name))
	}
	sopts.Auth, sopts.ServiceTokens = proj.Auth, secrets
	return nil
}

// simOnlyState is the simOnly block of GET /api/state.
type simOnlyState struct {
	KernelBackstop string `json:"kernelBackstop"`   // backstopOn or backstopOff
	Reason         string `json:"reason,omitempty"` // why it is off
	// Replaced is what does something else than the project says, as naut check
	// --sim-only --json lists it.
	Replaced []project.SimReplaced `json:"replaced"`
	// Screens is there when the project has screens that naut builds.
	Screens *simScreensState `json:"screens,omitempty"`
	// Retained is there with --retain-from-project.
	Retained *simRetainedState `json:"retained,omitempty"`
}

// simScreensState is what became of the project's screens.
type simScreensState struct {
	Built   bool         `json:"built"`            // false: the built-in dashboard has "/"
	Errors  []string     `json:"errors,omitempty"` // why not
	LeftOut []simLeftOut `json:"leftOut"`
}

// simLeftOut is a page that sim-only does not show.
type simLeftOut struct {
	Page    string `json:"page"`
	Message string `json:"message"`
	Partly  bool   `json:"partly,omitempty"` // it may open, without what it asks for later
}

// notShownInSim is the start of what a page says that is left out.
const notShownInSim = "not shown in sim-only: "

// simScreens has the simOnly block, and the dashboard when it is all there is,
// say what became of the screens.
func simScreens(proj *project.Project, res *hmibuild.Result, err error) {
	was := simState.Load()
	if was == nil || res == nil && err == nil {
		return
	}
	s := &simScreensState{Built: err == nil, LeftOut: []simLeftOut{}}
	if err != nil {
		s.Errors = []string{err.Error()}
		// The notice is read without signing in: only what is about the project.
		why := "GET /api/state says why, in simOnly.screens"
		var be *hmibuild.Error
		if errors.As(err, &be) && len(be.Messages) > 0 {
			s.Errors, why = be.Messages, be.Reason(0)
			if n := len(be.Messages) - 1; n > 0 {
				why += fmt.Sprintf(" (and %d more)", n)
			}
		}
		proj.Server.HMINotice = "This project's screens are " + notShownInSim + escaped(why) + ". This is the built-in dashboard."
	} else {
		for _, l := range res.LeftOut {
			s.LeftOut = append(s.LeftOut, simLeftOut{l.Page, l.Reason, l.Partly})
		}
	}
	st := *was
	st.Screens = s
	simState.Store(&st)
}

// leftOutText counts the pages that sim-only leaves out.
func leftOutText(res *hmibuild.Result) string {
	whole, partly := 0, 0
	for _, l := range res.LeftOut {
		if l.Partly {
			partly++
		} else {
			whole++
		}
	}
	var parts []string
	if whole > 0 {
		parts = append(parts, fmt.Sprintf("%d not shown", whole))
	}
	if partly > 0 {
		parts = append(parts, fmt.Sprintf("%d may show in part", partly))
	}
	return strings.Join(parts, ", ")
}

const (
	backstopOn  = "on"
	backstopOff = "off"
)

// simState is that block, nil until simListen has made it.
var simState atomic.Pointer[simOnlyState]

// simListen binds the tag API in sim-only and then has the kernel refuse every
// other socket, before anything of the project is read. The address is the
// starter's or the default, so it does not wait for the project; outside
// sim-only it can be the project's, and runProject binds later. A kernel that
// does not take the filter stops nothing: what naut itself keeps from reaching
// out is the same, and the banner and the API say that the backstop is off.
func simListen(dir string) (net.Listener, string, error) {
	if !project.SimOnly() {
		return nil, "", nil
	}
	addr := runEnv("NAUTILUS_ADDR")
	if addr == "" {
		addr = project.DefaultAddr
	}
	ln, addr, err := bindAPI(addr, dir, false)
	if err != nil {
		return nil, "", err
	}
	st := &simOnlyState{KernelBackstop: backstopOn}
	if err := kernelBackstop(); err != nil {
		st = &simOnlyState{KernelBackstop: backstopOff, Reason: err.Error()}
	}
	simState.Store(st)
	return ln, addr, nil
}

// simOnlyHeader is on every response of naut run --sim-only.
const simOnlyHeader = "Naut-Sim-Only"

// simHandler says on every response that nothing here is real. It hands the
// ResponseWriter on as it is: the streams flush it.
func simHandler(h http.Handler) http.Handler {
	if !project.SimOnly() {
		return h
	}
	return simHeader(simStateBlock(h, simState.Load()))
}

// simStateBlock has GET /api/state say st too. It is added here and not in the
// server, which is also in the browser build, and that is never in sim-only.
func simStateBlock(h http.Handler, st *simOnlyState) http.Handler {
	block, err := json.Marshal(st)
	if st == nil || err != nil {
		return h
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/state" {
			w = &simStateWriter{ResponseWriter: w, block: block}
		}
		h.ServeHTTP(w, r)
	})
}

// simStateWriter puts the block first in the object that a 200 is.
type simStateWriter struct {
	http.ResponseWriter
	block []byte
	begun bool // the start of the body, or another status than 200, is out
}

func (w *simStateWriter) WriteHeader(code int) {
	w.begun = w.begun || code != http.StatusOK
	w.ResponseWriter.WriteHeader(code)
}

func (w *simStateWriter) Write(b []byte) (int, error) {
	if w.begun || len(b) == 0 {
		return w.ResponseWriter.Write(b)
	}
	w.begun = true
	if b[0] != '{' {
		return w.ResponseWriter.Write(b)
	}
	if _, err := w.ResponseWriter.Write([]byte(`{"simOnly":` + string(w.block) + `,`)); err != nil {
		return 0, err
	}
	n, err := w.ResponseWriter.Write(b[1:])
	return n + 1, err
}

func simHeader(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(simOnlyHeader, "1")
		h.ServeHTTP(w, r)
	})
}

// simBanner is the banner's part.
func simBanner(addr string, up bool) []string {
	if !project.SimOnly() {
		return nil
	}
	s := "sim-only: simulated I/O, nothing real is reached"
	if simDrivers == simDriversOffline {
		s = "sim-only: drivers not connected, nothing real is reached"
	}
	if up && !loopbackListen(addr) {
		s += "; other machines can reach this one at " + addr
	}
	parts := []string{s}
	if st := simState.Load(); st != nil && st.KernelBackstop != backstopOn {
		parts = append(parts, "kernel backstop: "+st.KernelBackstop+", "+st.Reason)
	}
	if st := simState.Load(); st != nil && st.Retained != nil {
		s := "retained values: the project's"
		if !st.Retained.Used {
			s = "retained values: not the project's (why is said above)"
		}
		parts = append(parts, s)
	}
	return parts
}
