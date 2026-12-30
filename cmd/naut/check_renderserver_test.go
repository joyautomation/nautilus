package main

import (
	"crypto/sha256"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/joyautomation/nautilus/internal/project"
	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/runtime"
)

// With render on, project JavaScript runs in a browser that can call the
// server naut check puts behind it (renderServer). Whatever a page sends to
// any mutating route, no project file may change and no driver may be
// written. Every mutating route in server/ is fired (a new one fails
// TestRenderServerRouteListIsComplete until it is listed and looked at).

// writeRecorder is a driver that counts what the runtime does to it.
type writeRecorder struct{ reads, writes atomic.Int64 }

func (w *writeRecorder) ReadInputs() (nio.Values, error) { w.reads.Add(1); return nio.Values{}, nil }
func (w *writeRecorder) WriteOutputs(nio.Values) error   { w.writes.Add(1); return nil }

var mutatingRoute = regexp.MustCompile(`^(POST|PUT|DELETE|PATCH) (/[A-Za-z0-9/{}_.-]*)$`)

// routePattern resolves a mux pattern written as a string literal or as a
// concatenation of literals and http.MethodXxx constants ("POST /x",
// http.MethodPost+" /x"). ok is false for anything else.
func routePattern(e ast.Expr) (string, bool) {
	switch v := e.(type) {
	case *ast.BasicLit:
		if v.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(v.Value)
		return s, err == nil
	case *ast.SelectorExpr:
		if x, ok := v.X.(*ast.Ident); ok && x.Name == "http" && strings.HasPrefix(v.Sel.Name, "Method") {
			return strings.ToUpper(strings.TrimPrefix(v.Sel.Name, "Method")), true
		}
	case *ast.BinaryExpr:
		if v.Op != token.ADD {
			return "", false
		}
		l, ok1 := routePattern(v.X)
		r, ok2 := routePattern(v.Y)
		return l + r, ok1 && ok2
	}
	return "", false
}

// serverMutatingRoutes is every mutating pattern registered in server/'s
// non-test sources (any Handle or HandleFunc call whose pattern names a
// method other than GET). A pattern the scan cannot read as literals fails the
// test: a route must be written so a person and this test can read it.
func serverMutatingRoutes(t *testing.T) []string {
	t.Helper()
	seen := map[string]bool{}
	files, _ := filepath.Glob("../../server/*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) < 2 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || (sel.Sel.Name != "HandleFunc" && sel.Sel.Name != "Handle") {
				return true
			}
			pat, ok := routePattern(call.Args[0])
			if !ok {
				t.Errorf("%s: a route whose pattern is not literals: write it as \"METHOD /path\" (or http.MethodX+\" /path\")", f)
				return true
			}
			if mutatingRoute.MatchString(pat) {
				seen[pat] = true
			} else if !strings.HasPrefix(pat, "GET ") && !strings.HasPrefix(pat, "HEAD ") {
				t.Errorf("%s: route %q has a method this test does not fire", f, pat)
			}
			return true
		})
	}
	var out []string
	for r := range seen {
		out = append(out, r)
	}
	sort.Strings(out)
	return out
}

func treeHash(t *testing.T, dir string) string {
	t.Helper()
	h := sha256.New()
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, _ := os.ReadFile(path)
		rel, _ := filepath.Rel(dir, path)
		fmt.Fprintf(h, "%s %d %x\n", rel, len(b), sha256.Sum256(b))
		return nil
	})
	return fmt.Sprintf("%x", h.Sum(nil))
}

func TestRenderServerMutatingRoutesChangeNoFileAndWriteNoDriver(t *testing.T) {
	routes := serverMutatingRoutes(t) // before the chdir: it reads ../../server
	dir := t.TempDir()
	copyForNoNet(t, "../../examples/lift-station", dir)
	wd := t.TempDir()
	t.Chdir(wd)

	proj, err := project.Load(os.DirFS(dir), project.ManifestName)
	if err != nil {
		t.Fatal(err)
	}
	rec := &writeRecorder{}
	opts := proj.Runtime
	opts.Driver = rec
	rt, err := runtime.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	res, err := buildHMI(proj, dir)
	if err != nil {
		t.Fatal(err)
	}
	if res == nil {
		t.Fatal("no screen was built: the copy of examples/lift-station has no screen source")
	}
	h := renderServer(rt, res.FS()).Handler()

	beforeProject, beforeCwd := treeHash(t, dir), treeHash(t, wd)
	tag := ""
	for _, d := range proj.Runtime.Tags {
		tag = d.Name
		break
	}
	bodies := []string{`{}`, `{"name":"` + tag + `","value":1}`, `{"name":"` + tag + `","value":true}`, `{"id":"x","tag":"` + tag + `"}`, `[]`, ``}
	// What a page may do to the throwaway runtime behind the render server:
	// set a tag's value, force and unforce one (in memory; the runtime never
	// scans, so nothing reaches a driver), and sign out. Any other route
	// answering 2xx is a finding to look at.
	inMemoryOnly := map[string]bool{"POST /api/tags": true, "POST /api/forces": true, "POST /api/forces/clear": true, "POST /api/signout": true}
	fired := 0
	codes := map[int]int{}
	for _, route := range routes {
		m := mutatingRoute.FindStringSubmatch(route)
		path := regexp.MustCompile(`\{[^}]*\}`).ReplaceAllString(m[2], "x")
		for _, body := range bodies {
			req := httptest.NewRequest(m[1], path, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Host = "127.0.0.1:41234" // what the browser's own page sends: same origin
			req.Header.Set("Origin", "http://127.0.0.1:41234")
			req.RemoteAddr = "127.0.0.1:50000"
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if rr.Code >= 500 && rr.Code != http.StatusServiceUnavailable && rr.Code != http.StatusBadGateway && rr.Code != http.StatusNotImplemented {
				t.Errorf("%s %s body %q: status %d (a server error is a bug, not a refusal)", m[1], path, body, rr.Code)
			}
			fired++
			codes[rr.Code]++
			if rr.Code >= 200 && rr.Code < 300 && !inMemoryOnly[route] {
				t.Errorf("%s %s body %q: status %d: the render server accepted a mutation", m[1], path, body, rr.Code)
			}
		}
	}
	t.Logf("statuses: %v", codes)
	if fired < 60 {
		t.Fatalf("only %d requests fired; the route scan found too little", fired)
	}
	if got := treeHash(t, dir); got != beforeProject {
		t.Error("a mutating route changed a file in the project directory")
	}
	if got := treeHash(t, wd); got != beforeCwd {
		t.Error("a mutating route wrote to the working directory")
	}
	if n := rec.writes.Load(); n != 0 {
		t.Errorf("a mutating route reached the driver: %d WriteOutputs call(s)", n)
	}
}

// A new mutating route has to be looked at: the list below is the routes the
// test above was written against.
func TestRenderServerRouteListIsComplete(t *testing.T) {
	got := strings.Join(serverMutatingRoutes(t), "\n")
	want := strings.TrimSpace(renderServerKnownRoutes)
	if got != want {
		t.Errorf("server/ mutating routes changed. If the new route can write a project file or a driver, check's render server must not serve it; then update renderServerKnownRoutes:\n%s", got)
	}
}

const renderServerKnownRoutes = `
DELETE /api/forces/{name}
DELETE /api/push/subscribe
DELETE /api/substitutes/{id}
POST /alarm-ack/{token}
POST /alarm-inbound/sms
POST /alarm-inbound/voice/{token}
POST /api/alarms/ack
POST /api/alarms/in-service
POST /api/alarms/out-of-service
POST /api/alarms/shelve
POST /api/alarms/unshelve
POST /api/auth/grant
POST /api/auth/reset
POST /api/auth/revoke
POST /api/camera-snapshots/purge
POST /api/cameras/{id}/ptz
POST /api/cameras/{id}/ptz/stop
POST /api/checkout/runs
POST /api/checkout/runs/{id}/abandon
POST /api/checkout/runs/{id}/force
POST /api/checkout/runs/{id}/force/release
POST /api/checkout/runs/{id}/results
POST /api/checkout/runs/{id}/seal
POST /api/cluster/clear-duplicate
POST /api/cluster/commission
POST /api/cluster/failback
POST /api/cluster/recommission
POST /api/cluster/release-hold
POST /api/cluster/switchover
POST /api/cluster/unpin
POST /api/cluster/vouch
POST /api/config/commit
POST /api/config/save
POST /api/elevate
POST /api/forces
POST /api/forces/clear
POST /api/io/revert/cancel
POST /api/io/staged
POST /api/io/staged/{id}/apply
POST /api/io/staged/{id}/validate
POST /api/notes
POST /api/notes/{id}/retract
POST /api/notes/{id}/revise
POST /api/parameters/import
POST /api/program/activate
POST /api/program/rollback
POST /api/push/confirm-revocations
POST /api/push/subscribe
POST /api/sfc/step
POST /api/sfc/transition
POST /api/signin
POST /api/signout
POST /api/substitutes
POST /api/substitutes/ack
POST /api/tags
PUT /api/iolink/{port}/params/{ref}
PUT /api/program
`
