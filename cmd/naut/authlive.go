package main

// Role changes on a running controller (#1568): naut auth grant and
// revoke with --host apply the change at once, naut auth reset puts the
// manifest's grants back, and naut auth status lists what was changed
// live and how it stands against the manifest.

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"strings"
	"time"

	"github.com/joyautomation/nautilus/internal/apiclient"
)

// grantHost is the controller a command changes: --host, --port.
type grantHost struct {
	host *string
	port *int
}

func addGrantHostFlags(fset *flag.FlagSet) grantHost {
	return grantHost{
		host: fset.String("host", "", "the running controller to apply the change to at once (hostname, IP or https://host:port); sends NAUTILUS_TOKEN"),
		port: fset.Int("port", 8080, "its tag API port"),
	}
}

func (t grantHost) set() bool { return *t.host != "" }

// liveAnswer is the controller's answer to a live change (server
// grantAnswer).
type liveAnswer struct {
	Principal     string `json:"principal"`
	Changed       bool   `json:"changed"`
	Was           string `json:"was"`
	Now           string `json:"now"`
	Manifest      string `json:"manifest"`
	Live          bool   `json:"live"`
	SessionsEnded int    `json:"sessionsEnded"`
}

// liveRequest calls the controller: method on path with body (nil for none).
func (t grantHost) call(method, path string, body any, out any) error {
	base, err := apiclient.BaseURL(*t.host, *t.port)
	if err != nil {
		return err
	}
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, base+path, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	apiclient.Authorize(req)
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return fmt.Errorf("no controller at %s: %w", base, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		msg := strings.TrimSpace(string(b))
		if json.Unmarshal(b, &e) == nil && e.Error != "" {
			msg = e.Error
		}
		return fmt.Errorf("%s answered %s: %s%s", base, resp.Status, msg, apiclient.RefusalHint(resp.StatusCode))
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			return fmt.Errorf("%s: an answer this naut cannot read: %w", base, err)
		}
	}
	return nil
}

// applyLive applies a grant (revoke false) or revoke to the controller.
func (t grantHost) applyLive(revoke, oidc bool, name, role string, areas []string) (liveAnswer, error) {
	path := "/api/auth/grant"
	if revoke {
		path = "/api/auth/revoke"
	}
	var a liveAnswer
	err := t.call(http.MethodPost, path, map[string]any{"name": name, "oidc": oidc, "role": role, "areas": areas}, &a)
	return a, err
}

// reportLive says what a live change did.
func reportLive(w io.Writer, host string, a liveAnswer) {
	switch {
	case !a.Changed:
		fmt.Fprintf(w, "controller %s: %s holds %s already: nothing changed\n", host, a.Principal, a.Now)
		return
	default:
		fmt.Fprintf(w, "controller %s: %s = %s (was %s), applied now", host, a.Principal, a.Now, a.Was)
	}
	if a.SessionsEnded > 0 {
		fmt.Fprintf(w, "; %d session(s) ended, so the browser signs in again", a.SessionsEnded)
	}
	fmt.Fprintln(w)
	if a.Live {
		fmt.Fprintf(w, "The manifest the controller was built with says %s: until a deploy carries the same, the controller keeps this change in live-grants.json (naut auth status).\n", a.Manifest)
	}
}

// noManifestHere reports a grant where no project's manifest is at hand
// (on a box a built controller runs on).
func noManifestHere(err error) bool { return errors.Is(err, fs.ErrNotExist) }

// authResetMain is naut auth reset <name> [--oidc] --host h: the
// controller drops the name's live grants, and the manifest's apply.
func authResetMain(args []string, stderr io.Writer) int {
	fset := flag.NewFlagSet("naut auth reset", flag.ContinueOnError)
	fset.SetOutput(stderr)
	fset.Usage = func() { fmt.Fprint(stderr, authUsage) }
	oidc := fset.Bool("oidc", false, "an OIDC name (auth.oidc.users), not a local user")
	t := addGrantHostFlags(fset)
	pos, err := parseInterspersed(fset, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if len(pos) != 1 || !t.set() {
		fmt.Fprintf(stderr, "naut auth reset takes a name and the controller, e.g. naut auth reset alice --host plc1\n\n%s", authUsage)
		return 2
	}
	var a liveAnswer
	if err := t.call(http.MethodPost, "/api/auth/reset", map[string]any{"name": pos[0], "oidc": *oidc}, &a); err != nil {
		fmt.Fprintf(stderr, "naut auth reset: %v\n", err)
		return 1
	}
	fmt.Fprintf(stderr, "controller %s: %s = %s, the manifest's (was %s), applied now", *t.host, a.Principal, a.Now, a.Was)
	if a.SessionsEnded > 0 {
		fmt.Fprintf(stderr, "; %d session(s) ended", a.SessionsEnded)
	}
	fmt.Fprintln(stderr)
	return 0
}

// liveListRow is one name in GET /api/auth/grants.
type liveListRow struct {
	Principal string    `json:"principal"`
	Live      string    `json:"live"`
	Manifest  string    `json:"manifest"`
	Base      string    `json:"base"`
	By        string    `json:"by"`
	At        time.Time `json:"at"`
	State     string    `json:"state"`
	Settle    string    `json:"settle"`
	Reason    string    `json:"reason"`
}

// authStatusMain is naut auth status --host h: the grants changed on the
// controller, and how each stands against its manifest.
func authStatusMain(args []string, stdout, stderr io.Writer) int {
	fset := flag.NewFlagSet("naut auth status", flag.ContinueOnError)
	fset.SetOutput(stderr)
	fset.Usage = func() { fmt.Fprint(stderr, authUsage) }
	t := addGrantHostFlags(fset)
	pos, err := parseInterspersed(fset, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if len(pos) != 0 || !t.set() {
		fmt.Fprintf(stderr, "naut auth status takes the controller, e.g. naut auth status --host plc1\n\n%s", authUsage)
		return 2
	}
	var out struct {
		Unavailable string        `json:"unavailable"`
		Names       []liveListRow `json:"names"`
	}
	if err := t.call(http.MethodGet, "/api/auth/grants", nil, &out); err != nil {
		fmt.Fprintf(stderr, "naut auth status: %v\n", err)
		return 1
	}
	if out.Unavailable != "" {
		fmt.Fprintf(stdout, "The live grants file cannot be read, so no local user or OIDC name holds a role: %s\nFix it, then restart the controller.\n", out.Unavailable)
		return 1
	}
	if len(out.Names) == 0 {
		fmt.Fprintln(stdout, "No grants changed on this controller: the manifest's apply.")
		return 0
	}
	trouble := false
	for _, r := range out.Names {
		fmt.Fprintf(stdout, "%s: live %s, manifest %s (set %s by %s)\n", r.Principal, r.Live, r.Manifest, r.At.Format(time.RFC3339), r.By)
		switch r.State {
		case "differs":
			trouble = true
			fmt.Fprintf(stdout, "  DIFFERS: the manifest changed since (it was %s); the lesser of the two applies. Settle it: %s\n", r.Base, r.Settle)
		case "invalid":
			trouble = true
			fmt.Fprintf(stdout, "  HOLDS NOTHING: %s. Settle it: %s\n", r.Reason, r.Settle)
		case "inactive":
			fmt.Fprintln(stdout, "  not applied: this controller signs no one in with OIDC")
		default:
			fmt.Fprintln(stdout, "  applies over the manifest; a deploy whose manifest says the same drops it")
		}
	}
	if trouble {
		return 1
	}
	return 0
}

// authBoxMain is a built controller's naut auth: grant, revoke, reset and
// status against a running controller (--host); init needs a project.
func authBoxMain(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, authUsage)
		return 2
	}
	switch args[0] {
	case "grant", "revoke":
		return authGrantRun(args[0], args[1:], stderr, true)
	case "reset":
		return authResetMain(args[1:], stderr)
	case "status":
		return authStatusMain(args[1:], stdout, stderr)
	}
	fmt.Fprintf(stderr, "naut auth %s needs the project's checkout; on the box: grant, revoke, reset and status, with --host <controller>\n", args[0])
	return 2
}
