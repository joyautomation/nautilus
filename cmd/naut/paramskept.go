package main

// Kept values (#1458 Q4): on a redeploy an operator's live value wins over a
// changed project init (a retained value always shadows the init), so the
// repo and the plant can disagree after a deploy. That is right, and it must
// be obvious and easy to resolve: `naut deploy` lists what it kept, and
// `naut params pull` / `naut params reset` settle each one.
//
// Everything here is keyed by the parameter's tag path (Parameter.Name, a
// path such as Tank.SP, and a member path once retained struct members are
// parameters), never by a top-level tag name.

import (
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/wiring"
)

// keptValues are the parameters whose live value a deploy did not replace
// with the project's init: the repo moved (repo-ahead) or both did
// (conflict). A plant-ahead value is an edit the repo has not seen yet, not
// something a deploy kept, so it is not listed. Sorted by path, as
// GET /api/parameters returns them.
func keptValues(ps []runtime.Parameter) []runtime.Parameter {
	var out []runtime.Parameter
	for _, p := range ps {
		if p.State == runtime.ParamRepoAhead || p.State == runtime.ParamConflict {
			out = append(out, p)
		}
	}
	return out
}

// keptReport is what `naut deploy` prints for the kept values; empty when
// there are none. hostArgs is the "--host plc1 [--port N]" the fix commands
// carry.
func keptReport(kept []runtime.Parameter, hostArgs string) string {
	if len(kept) == 0 {
		return ""
	}
	var sb strings.Builder
	noun := "values"
	if len(kept) == 1 {
		noun = "value"
	}
	fmt.Fprintf(&sb, "Kept %d operator %s (not deployed):\n", len(kept), noun)
	for _, p := range kept {
		line := fmt.Sprintf("  %s live %s", p.Name, fmtParam(p.Value))
		var who []string
		if p.EditedBy != "" {
			who = append(who, p.EditedBy)
		}
		if p.EditedAtMs > 0 {
			who = append(who, time.UnixMilli(p.EditedAtMs).Format("01-02"))
		}
		if len(who) > 0 {
			line += " (" + strings.Join(who, ", ") + ")"
		}
		line += ", project " + fmtParam(p.Init)
		if p.State == runtime.ParamConflict {
			line += " [the project's init and the plant's value both moved]"
		}
		fmt.Fprintln(&sb, line)
		fmt.Fprintf(&sb, "      keep the live value in the project:  naut params pull %s %s\n", hostArgs, shellName(p.Name))
		fmt.Fprintf(&sb, "      put the project's value on the plant: naut params reset %s %s\n", hostArgs, shellName(p.Name))
	}
	return sb.String()
}

// shellName quotes a tag path only when a shell would need it.
func shellName(s string) string {
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("._-", c)) {
			return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
		}
	}
	return s
}

// How long after a deploy the controller is waited for: it has just been
// restarted. Tests shorten both.
var (
	keptAttempts  = 6
	keptRetryWait = 2 * time.Second
)

// apiTarget is where deploy looks for a controller's API after it deploys:
// -api when given (host, host:port or a URL), else the SSH target's host
// on the default port. hostArgs is the same, as the --host/--port the fix
// commands carry.
func apiTarget(sshTarget, api string) (host string, port int, hostArgs string) {
	port = 8080
	h := api
	if h == "" {
		h = sshTarget
		if i := strings.LastIndex(h, "@"); i >= 0 {
			h = h[i+1:]
		}
	}
	if !strings.Contains(h, "://") {
		if hh, pp, err := net.SplitHostPort(h); err == nil {
			if n, err := strconv.Atoi(pp); err == nil {
				h, port = hh, n
			}
		} else if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
			h = h[1 : len(h)-1]
		}
	}
	hostArgs = "--host " + h
	if port != 8080 && !strings.Contains(h, "://") {
		hostArgs += " --port " + strconv.Itoa(port)
	}
	return h, port, hostArgs
}

// reportKeptAfterDeploy asks the controller just deployed which values it
// kept and says so on w. It never fails a deploy: a controller that cannot
// be reached or read (no route to its API from here, an API token needed) is
// a note with the command to run, and the deploy's exit status stands.
func reportKeptAfterDeploy(w io.Writer, sshTarget, api string) {
	host, port, hostArgs := apiTarget(sshTarget, api)
	var ps []runtime.Parameter
	var err error
	for i := 0; i < keptAttempts; i++ {
		if i > 0 {
			time.Sleep(keptRetryWait)
		}
		if ps, err = fetchParameters(host, port); err == nil || !strings.Contains(err.Error(), "connection refused") {
			break // answered, or a failure waiting will not cure (no route, 401)
		}
	}
	if err != nil {
		fmt.Fprintf(w, "naut deploy: could not check for kept operator values (%v); run: naut params diff %s (-api <host[:port]> says where the controller's API is)\n", err, hostArgs)
		return
	}
	if r := keptReport(keptValues(ps), hostArgs); r != "" {
		fmt.Fprint(w, r)
	}
}

// ── naut params pull ────────────────────────────────────────────────────────

// pullSelect picks the parameters to pull (or reset): the named ones, found
// case-insensitively by tag path, or with all every one whose live value is
// not the init. An unknown name is an error naming it.
func pullSelect(ps []runtime.Parameter, names []string, all bool) ([]runtime.Parameter, error) {
	if all {
		return paramsDrifted(ps), nil
	}
	byKey := map[string]runtime.Parameter{}
	for _, p := range ps {
		byKey[ir.NameKey(p.Name)] = p
	}
	var out []runtime.Parameter
	var unknown []string
	seen := map[string]bool{}
	for _, n := range names {
		p, ok := byKey[ir.NameKey(n)]
		if !ok {
			unknown = append(unknown, n)
			continue
		}
		if !seen[ir.NameKey(n)] {
			seen[ir.NameKey(n)] = true
			out = append(out, p)
		}
	}
	if len(unknown) > 0 {
		return nil, fmt.Errorf("not a parameter on this controller: %s (a scalar setpoint with a literal init: in the manifest; naut params diff --host ... lists them)", strings.Join(unknown, ", "))
	}
	return out, nil
}

func runParamsPull(args []string) int {
	fs := flag.NewFlagSet("params pull", flag.ContinueOnError)
	host := fs.String("host", "", "controller hostname or IP")
	port := fs.Int("port", 8080, "tag API port")
	all := fs.Bool("all", false, "every parameter whose live value is not the project's init")
	dry := fs.Bool("dry-run", false, "say what would change, write nothing")
	dir := fs.String("project", ".", "the project directory")
	manifest := fs.String("m", "", manifestFlagUsage)
	fs.Usage = func() { fmt.Fprint(os.Stderr, paramsUsage) }
	names, err := parseInterspersed(fs, args)
	if err != nil {
		return 2
	}
	if *host == "" {
		fmt.Fprintln(os.Stderr, "naut params pull: --host is required")
		return 2
	}
	if *all == (len(names) > 0) {
		fmt.Fprintln(os.Stderr, "naut params pull: name the parameters to pull, or --all (not both)")
		return 2
	}
	ps, err := fetchParameters(*host, *port)
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut params pull:", err)
		return 2
	}
	sel, err := pullSelect(ps, names, *all)
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut params pull:", err)
		return 2
	}
	sel, refused := splitUnsupported(sel)
	for _, r := range refused {
		fmt.Println(r)
	}
	var pend []runtime.Parameter
	for _, p := range sel {
		if runtime.ParamValuesEqual(p.Value, p.Init) {
			fmt.Printf("unchanged %s: live value %s is the project's\n", p.Name, fmtParam(p.Value))
			continue
		}
		pend = append(pend, p)
	}
	mf := *manifest
	if mf == "" {
		mf = "nautilus.yaml"
	}
	base, closeRoot, err := dirFS(*dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut params pull:", err)
		return 2
	}
	defer closeRoot()
	// The planner refuses a file whose init is not the one the controller
	// started with (the repo moved: right for the write-back). A pull is the
	// person's order to overwrite it, so each parameter is planned against
	// the init the file holds now. paramplan.go is called, not changed.
	if pend, err = initsFromFiles(base, mf, pend); err != nil {
		fmt.Fprintln(os.Stderr, "naut params pull:", err)
		return 2
	}
	plan, err := planParamWriteBack(base, mf, pend)
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut params pull:", err)
		return 2
	}
	for _, l := range plan.Lines {
		fmt.Println("pull     " + l)
	}
	for _, u := range plan.Unwritable {
		fmt.Printf("REFUSED  %s: %s\n", u.Name, u.Why)
	}
	if !*dry {
		root, err := os.OpenRoot(*dir)
		if err != nil {
			fmt.Fprintln(os.Stderr, "naut params pull:", err)
			return 2
		}
		defer root.Close()
		for _, f := range plan.Files {
			if err := root.WriteFile(f.path, []byte(f.run), 0o644); err != nil {
				fmt.Fprintln(os.Stderr, "naut params pull:", err)
				return 2
			}
		}
	}
	switch {
	case *dry:
		fmt.Println("dry run: nothing written")
	case len(plan.Files) > 0:
		fmt.Printf("wrote %d file(s); review with git diff, nothing is committed\n", len(plan.Files))
	}
	if len(plan.Unwritable) > 0 || len(refused) > 0 {
		return 1
	}
	return 0
}

// ── naut params reset ───────────────────────────────────────────────────────

func runParamsReset(args []string) int {
	fs := flag.NewFlagSet("params reset", flag.ContinueOnError)
	host := fs.String("host", "", "controller hostname or IP")
	port := fs.Int("port", 8080, "tag API port")
	all := fs.Bool("all", false, "every parameter whose live value is not the project's init")
	dry := fs.Bool("dry-run", false, "ask what would change, write nothing")
	fs.Usage = func() { fmt.Fprint(os.Stderr, paramsUsage) }
	names, err := parseInterspersed(fs, args)
	if err != nil {
		return 2
	}
	if *host == "" {
		fmt.Fprintln(os.Stderr, "naut params reset: --host is required")
		return 2
	}
	if *all == (len(names) > 0) {
		fmt.Fprintln(os.Stderr, "naut params reset: name the parameters to reset, or --all (not both)")
		return 2
	}
	ps, err := fetchParameters(*host, *port)
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut params reset:", err)
		return 2
	}
	sel, err := pullSelect(ps, names, *all)
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut params reset:", err)
		return 2
	}
	sel, refused := splitUnsupported(sel)
	for _, r := range refused {
		fmt.Println(r)
	}
	if len(refused) > 0 && !*all {
		fmt.Fprintln(os.Stderr, "naut params reset: refused: nothing was written")
		return 1
	}
	set, expect := map[string]any{}, map[string]any{}
	for _, p := range sel {
		if runtime.ParamValuesEqual(p.Value, p.Init) {
			continue
		}
		set[p.Name], expect[p.Name] = p.Init, p.Value
	}
	if len(set) == 0 {
		fmt.Println("no differences")
		if len(refused) > 0 {
			return 1
		}
		return 0
	}
	code := postParamSet("params reset", *host, *port, set, expect, *dry)
	if code == 0 && len(refused) > 0 {
		return 1 // --all: the rest was reset, these need the hand fix named above
	}
	return code
}

// unsupportedWhy is why pull and reset cannot handle a parameter yet: only
// numbers and booleans can be edited into an init: line and put on the
// plant by the import path. A TIME, enum or STRING member (retained struct
// members, #1458 slice 6) is listed by the deploy report but refused here,
// with the fix named. "" means supported.
func unsupportedWhy(p runtime.Parameter) string {
	if p.Manual != "" {
		// An instance member of a type the tools do not write yet
		// (runtime.Parameter.Manual says what to do by hand).
		return p.Manual
	}
	switch p.Value.(type) {
	case bool, float64, int, int64, uint64:
		if _, text := p.Init.(string); !text {
			return ""
		}
	}
	return "its value is not a number or boolean (a TIME, enum or STRING): pull and reset cannot move it yet; change its init: in the project by hand and redeploy, or write the live value with naut tags"
}

// splitUnsupported returns the parameters pull and reset can handle and a
// REFUSED line for each that they cannot.
func splitUnsupported(ps []runtime.Parameter) (ok []runtime.Parameter, refused []string) {
	for _, p := range ps {
		if why := unsupportedWhy(p); why != "" {
			refused = append(refused, fmt.Sprintf("REFUSED  %s: %s", p.Name, why))
			continue
		}
		ok = append(ok, p)
	}
	return ok, refused
}

// initsFromFiles returns pend with each Init set to what the project's files
// declare now, so the write-back planner's "the repo moved since start"
// guard does not apply to a pull.
func initsFromFiles(base fs.FS, manifest string, pend []runtime.Parameter) ([]runtime.Parameter, error) {
	if len(pend) == 0 {
		return pend, nil
	}
	raw, err := fs.ReadFile(base, manifest)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", manifest, err)
	}
	m, err := project.ReadManifest(overlayRead{base: base, name: manifest, data: raw}, manifest)
	if err != nil {
		return nil, err
	}
	inits := map[string]any{}
	for _, t := range m.Tags {
		inits[ir.NameKey(t.Name)] = t.Init
	}
	// An instance member's is its instance's set: value, when the files
	// give one (otherwise the TYPE's, which the planner adds a set: over).
	var insts map[string]wiring.Instance
	out := append([]runtime.Parameter(nil), pend...)
	for i := range out {
		if _, isTag := inits[ir.NameKey(out[i].Name)]; !isTag && isMemberParam(out[i].Name) {
			if insts == nil {
				if insts, err = fileInstances(base, manifest, nil); err != nil {
					return nil, err
				}
			}
			if v, ok := memberSet(insts, out[i].Name); ok && v != nil {
				out[i].Init = v
			}
			continue
		}
		if v, ok := inits[ir.NameKey(out[i].Name)]; ok && v != nil {
			out[i].Init = v
		}
	}
	return out, nil
}
