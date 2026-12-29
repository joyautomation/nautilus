// Package contextmap holds the executable half of docs/design/context-map.md:
// the import rules that keep nautilus's bounded contexts pointing the way the
// map says they do. There is no non-test code here on purpose — the map is a
// document, this is its check.
package contextmap

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

const module = "github.com/joyautomation/nautilus"

// rule is one kind of edge the map forbids: a package matching from may not
// import a package matching to. Entries are module-relative path prefixes; a
// bare name matches the package and its subtree. why quotes the map.
type rule struct {
	from []string
	to   []string
	why  string
}

// rules mirror docs/design/context-map.md §2. Change the map first, then
// the rule, then the code. u is the set of every package in the module, so
// a rule can say "anything except".
func rules(u universe) []rule {
	return []rule{
		{
			from: []string{"io", "lang/ir", "hist", "oplog", "audit", "internal/securefile", "internal/pairkey", "alarm/acklink"},
			to:   u.allBut(),
			why:  "substrates and seams import no other nautilus package",
		},
		{
			from: []string{"auth"},
			to:   u.allBut("internal/securefile"),
			why:  "auth is a seam: it imports no other nautilus package but the private-file helpers its users file shares with the alarm contacts",
		},
		{
			from: []string{"quorum"},
			to:   u.allBut("quorum"),
			why:  "quorum is a substrate: the vote protocol, its driver (quorum/node) and its simulator import only each other",
		},
		{
			from: u.allBut("quorum", "leader", "cmd"),
			to:   []string{"quorum"},
			why:  "only leader (which adapts it to leader.Elector) and the CLI (naut witness) know the vote protocol",
		},
		{
			from: []string{"internal/floatip"},
			to:   u.allBut(),
			why:  "the floating address is a leaf: it is given the write gate as a func and knows no election",
		},
		{
			from: u.allBut("internal/project", "cmd", "internal/floatip"),
			to:   []string{"internal/floatip"},
			why:  "only the manifest and the CLI use the floating address",
		},
		{
			from: []string{"internal/fence"},
			to:   u.allBut("io"),
			why:  "the send fence is a seam: drivers use it, and it knows only io (the pair's gate arrives as io.SendGate)",
		},
		{
			from: []string{"retain"},
			to:   u.allBut("internal/k8sapi"),
			why:  "retain is a seam: a store interface plus a file and a ConfigMap adapter",
		},
		{
			from: []string{"lang"},
			to:   u.allBut("lang", "internal/tagfile"),
			why:  "the languages know the IR, each other and the tag-file shared kernel, nothing about the runtime or any bus",
		},
		{
			from: []string{"runtime"},
			to:   u.allBut("lang", "io", "retain", "internal/stproject", "internal/fence"),
			why:  "the runtime hosts programs over the io seam; it never knows a driver, the server, alarms or the manifest",
		},
		{
			from: []string{"alarm"},
			to:   u.allBut("alarm", "lang/ir", "retain", "internal/securefile"),
			why:  "alarms are a context of their own, wired to a tag store by the manifest, not by importing one",
		},
		{
			from: []string{"alarm/escalate"},
			to:   u.allBut("alarm"),
			why:  "escalation reads the alarm engine and is handed its gate by the manifest; it never learns the runtime, the elector or the server",
		},
		{
			from: []string{"alarm/oncall"},
			to:   u.allBut("internal/securefile"),
			why:  "the contacts and channel secrets on the box know nothing of alarms: an address or a credential is data the senders look up",
		},
		{
			from: []string{"alarm/channel"},
			to:   u.allBut("alarm", "alarm/escalate", "alarm/oncall"),
			why:  "the senders resolve a principal to an address and send; the manifest composes them, and they know no server, runtime or auth",
		},
		{
			from: u.allBut("cmd"),
			to:   []string{"alarm/channel/send", "alarm/pgjournal"},
			why:  "the CLI registers the senders and the Postgres journal with the manifest, which never imports them, so the playground's wasm links neither net/smtp nor database/sql",
		},
		{
			from: []string{"notes"},
			to:   u.allBut("oplog"),
			why:  "operator notes are a revision chain kept in a file or an index of the log's note entries; they know no permission, alarm, tag or server, which decide before a revision exists",
		},
		{
			from: []string{"checkout"},
			to:   u.allBut("internal/securefile"),
			why:  "the checkout record is a sheet of points and a chained file of results; it knows no permission, tag store, alarm or server, which decide before an entry exists",
		},
		{
			from: []string{"camera"},
			to:   u.allBut(),
			why:  "a camera is a manifest row, a still, a motion-JPEG relay and a viewer cap; it knows no plant, permission, alarm or server: `server` decides who may view and journals it, and the manifest checks the asset",
		},
		{
			from: []string{"internal/webpush"},
			to:   u.allBut(),
			why:  "Web Push is a seam: it encrypts, signs and sends, and knows no principal, session, alarm or store; the server hands it strings and keeps its rows in retain",
		},
		{
			from: []string{"alarm/rationalize"},
			to:   u.allBut("alarm"),
			why:  "the master alarm database and the performance reports read definitions and journal events they are handed; they open nothing and know no server or runtime",
		},
		{
			from: []string{"modbus", "eip", "optommp", "plcnext", "profinet", "hw", "snmp", "redfish", "prom", "replay", "sparkplug/host"},
			to:   []string{"runtime", "server", "alarm", "acceptance", "internal/project", "internal/lsp", "cmd", "devbind", "devprofile", "iolink", "wiring", "wirebind", "internal/iolist", "iobind"},
			why:  "drivers sit behind io.Driver and the tag file; the protocol side of the map never reaches back into the runtime side, nor knows the device library, the IO-Link layer, struct wiring or the I/O list above it",
		},
		{
			from: []string{"logix/diff"},
			to:   u.allBut("lang/l5x", "logix/diff"),
			why:  "logix/diff judges the Logix side as Logix has it: it imports only lang/l5x, never the writer or the importer (the importer's self-check imports it)",
		},
		{
			from: []string{"lang/plcopen"},
			to:   u.allBut(),
			why:  "the PLCopen TC6 reader is a leaf over the standard library: it keeps the document faithful and knows no nautilus model",
		},
		{
			from: []string{"codesys/importer"},
			to:   []string{"runtime", "server", "alarm", "acceptance", "internal/project", "internal/lsp", "cmd"},
			why:  "the CODESYS importer is an anti-corruption layer like the Logix and Siemens ones; the CLI composes it",
		},
		{
			from: []string{"siemens/scl"},
			to:   u.allBut(),
			why:  "the SCL reader is a leaf over the standard library: it judges the Siemens side as TIA has it, never through the writer it is compared with, and knows no nautilus model",
		},
		{
			from: []string{"siemens/importer"},
			to:   u.allBut("siemens/scl", "lang/st"),
			why:  "the Siemens importer brings SCL back into ST: it knows the SCL reader and the ST lexer, and is handed the writer that proves its work, never importing it",
		},
		{
			from: []string{"siemens/live"},
			to:   u.allBut("io", "siemens/webapi"),
			why:  "the Siemens live data path is a field driver (#1500): the Web API's values and the poller sit behind io.Driver and reach the CPU only through the Web API client; siemens/facade composes it for naut siemens serve, never the reverse",
		},
		{
			from: []string{"siemens/station", "siemens/tiad", "siemens/webapi", "siemens/writer", "siemens/importer"},
			to:   []string{"runtime", "server", "alarm", "acceptance", "internal/project", "internal/lsp", "cmd"},
			why:  "the Siemens target's agent client, Web API client, writer and importer are an anti-corruption layer; only siemens/facade, an application layer, composes the runtime side",
		},
		{
			from: []string{"server"},
			to:   []string{"modbus", "eip", "optommp", "plcnext", "profinet", "hw", "snmp", "redfish", "prom", "replay", "sparkplug", "logix", "siemens", "internal/project", "wiring", "wirebind", "internal/iolist", "iobind"},
			why:  "the operator surface serves a runtime and alarms; it knows no protocol and is composed by the manifest, not the reverse",
		},
		{
			from: []string{"devprofile"},
			to:   u.allBut(),
			why:  "the device profile format is a published language: the manifest, virtual devices and the CLI read it, and it reads none of them",
		},
		{
			from: []string{"internal/plant"},
			to:   u.allBut(),
			why:  "the plant model is a published language like the profile format: the manifest, the HMI build and the CLI read it, and it reads none of them (a row's tag or device is resolved by the manifest)",
		},
		{
			from: []string{"wiring"},
			to:   u.allBut("lang/ir", "lang/st"),
			why:  "the struct wiring format is a published language like the profile format: the manifest, the device library and the CLI read it, and it reads none of them (a driver, a type's members and a tag are resolved by the manifest through hooks)",
		},
		{
			from: []string{"wirebind"},
			to:   []string{"runtime", "server", "alarm", "acceptance", "internal/project", "internal/lsp", "virtdev", "cmd"},
			why:  "wirebind derives each driver's manifest and the adapter that delivers an instance as one struct, as devbind does; the manifest composes it, so it never reaches into the runtime side",
		},
		{
			from: []string{"internal/iolist"},
			to:   u.allBut(),
			why:  "the I/O list format is a published language like the plant model: the manifest, iobind and the CLI read it, and it reads none of them (a row's equipment, tag and driver are resolved by the manifest)",
		},
		{
			from: []string{"internal/hmistyle"},
			to:   u.allBut(),
			why:  "the style file and option lists are a published language like the plant model: the CLI reads them and hands in the plant ids, asset types and components",
		},
		{
			from: []string{"internal/eqtemplate"},
			to:   u.allBut(),
			why:  "the equipment templates are embedded files: the CLI copies them into a project, and they are read there like any other file",
		},
		{
			from: u.allBut("cmd"),
			to:   []string{"internal/hmistyle", "internal/eqtemplate"},
			why:  "only the CLI reads a style file or ships equipment templates: the manifest holds only the path, the HMI build is handed JSON, and the playground links neither",
		},
		{
			from: []string{"internal/reqs"},
			to:   u.allBut(),
			why:  "the requirements file is a published language like the plant model: the manifest, the CLI and the eval read it, and it reads none of them (the plant ids, tags, alarms and tests are resolved by the CLI and handed in)",
		},
		{
			from: []string{"internal/docs"},
			to:   u.allBut("internal/plant", "internal/iolist", "internal/reqs"),
			why:  "the rendered documents (#1705 part 5) are made from the plant, the I/O list and the requirements file, which the CLI reads and hands in; they know no manifest, runtime, alarm or test runner",
		},
		{
			from: u.allBut("cmd", "internal/docs"),
			to:   []string{"internal/docs"},
			why:  "only the CLI renders documents (naut docs), so nothing that runs on a controller or in the playground links them",
		},
		{
			from: []string{"iobind"},
			to:   []string{"runtime", "server", "alarm", "acceptance", "internal/project", "internal/lsp", "virtdev", "cmd"},
			why:  "iobind derives an I/O list's tags and each driver's manifest additions from resolved inputs, as devbind does; the manifest composes it, so it never reaches into the runtime side",
		},
		{
			from: []string{"internal/assetpages"},
			to:   []string{"runtime", "server", "alarm", "acceptance", "internal/project", "internal/lsp", "cmd", "internal/iolist", "iobind"},
			why:  "the asset pages are made from what they are handed (a plant, the device rows, the I/O list's signals as assetpages.Signal), so the CLI and the playground build the same pages; they never read the manifest or the list",
		},
		{
			from: []string{"iolink/iodd"},
			to:   u.allBut(),
			why:  "the IODD model and process data codec are a published language like the profile format: the device library, the IO-Link adapter and the CLI read it, and it reads none of them",
		},
		{
			from: []string{"iolink"},
			to:   []string{"runtime", "server", "alarm", "acceptance", "internal/project", "internal/lsp", "virtdev", "cmd"},
			why:  "the IO-Link layer derives a port device and adapts its master's driver, as devbind does; the manifest composes it, so it never reaches into the runtime side",
		},
		{
			from: []string{"devbind"},
			to:   []string{"runtime", "server", "alarm", "acceptance", "internal/project", "internal/lsp", "virtdev", "cmd"},
			why:  "devbind derives a device row's type, tags and driver manifests; the manifest composes it, so it never reaches into the runtime side",
		},
		{
			from: u.allBut("cmd", "auth/oidc"),
			to:   []string{"auth/oidc"},
			why:  "only the CLI wires OIDC sign-in (naut run hands auth/oidc to the server through internal/oidcseam), so nothing else links go-oidc and x/oauth2",
		},
		{
			from: []string{"internal/report"},
			to:   u.allBut(),
			why:  "the problem report (#1600) is a leaf: the CLI hands it the names to take out, so it knows no manifest, store or driver",
		},
		{
			from: u.allBut("cmd", "internal/report"),
			to:   []string{"internal/report"},
			why:  "only the CLI makes a problem report (naut report), so nothing that runs on a controller links it",
		},
		{
			from: []string{"internal/oidcseam"},
			to:   u.allBut(),
			why:  "the OIDC seam is a leaf: the server and the CLI share its types, and it knows neither",
		},
		{
			from: u.allBut("server", "cmd", "internal/oidcseam"),
			to:   []string{"internal/oidcseam"},
			why:  "the OIDC seam is between the operator surface and the CLI's wiring; nothing else uses it",
		},
		{
			from: []string{"internal/auditpg"},
			to:   u.allBut("audit"),
			why:  "the audit journal's Postgres copy is an adapter over audit's tailer: it knows the journal and nothing else of ours",
		},
		{
			from: u.allBut("cmd", "internal/auditpg"),
			to:   []string{"internal/auditpg"},
			why:  "only the CLI wires the audit journal's Postgres copy (naut run tails into it, naut audit reads it), so nothing else links the database driver for it",
		},
		{
			from: u.allBut("cmd", "virtdev"),
			to:   []string{"virtdev"},
			why:  "virtual devices are a test and commissioning context; only the CLI and verification compose them",
		},
		{
			from: u.allBut("cmd", "internal/lsp"),
			to:   []string{"internal/project"},
			why:  "internal/project is the composition root; only the CLI and the editor-facing services may import it",
		},
		{
			from: u.allBut(),
			to:   []string{"cmd"},
			why:  "nothing imports the CLI",
		},
	}
}

// excluded are packages the map treats as verification or dogfood: they
// compose whatever they test and are not held to a context's imports.
var excluded = []string{"examples", "testdata", "tools", "lang/conformance", "acceptance", "internal/contextmap"}

type universe []string

func (u universe) allBut(keep ...string) []string {
	var out []string
	for _, p := range u {
		if !matchesAny(p, keep) {
			out = append(out, p)
		}
	}
	return out
}

func matches(pkg, prefix string) bool {
	return pkg == prefix || strings.HasPrefix(pkg, prefix+"/")
}

func matchesAny(pkg string, prefixes []string) bool {
	for _, p := range prefixes {
		if matches(pkg, p) {
			return true
		}
	}
	return false
}

// graph runs go list from the module root and returns package -> internal
// imports, both module-relative. Test imports are not included; a test may
// import whatever it needs.
func graph(t *testing.T) map[string][]string {
	t.Helper()
	out, err := exec.Command("go", "env", "GOMOD").Output()
	if err != nil {
		t.Fatalf("go env GOMOD: %v", err)
	}
	cmd := exec.Command("go", "list", "-f", "{{.ImportPath}} {{join .Imports \",\"}}", "./...")
	cmd.Dir = filepath.Dir(strings.TrimSpace(string(out)))
	out, err = cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	g := map[string][]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		pkg, imports, _ := strings.Cut(line, " ")
		pkg = strings.TrimPrefix(pkg, module+"/")
		if matchesAny(pkg, excluded) {
			continue
		}
		var deps []string
		for _, imp := range strings.Split(imports, ",") {
			if strings.HasPrefix(imp, module+"/") {
				deps = append(deps, strings.TrimPrefix(imp, module+"/"))
			}
		}
		g[pkg] = deps
	}
	return g
}

func TestContextMap(t *testing.T) {
	g := graph(t)
	var u universe
	for pkg := range g {
		u = append(u, pkg)
	}
	sort.Strings(u)
	for _, r := range rules(u) {
		for _, pkg := range u {
			if !matchesAny(pkg, r.from) {
				continue
			}
			for _, d := range g[pkg] {
				if matchesAny(d, r.to) {
					t.Errorf("%s imports %s: %s (docs/design/context-map.md §2)", pkg, d, r.why)
				}
			}
		}
	}
}

// stdlibOnly are packages that import nothing outside the standard library,
// not even a third-party module: the audit journal's integrity rests on it
// (docs/design/identity-audit.md §4).
var stdlibOnly = []string{"audit", "internal/oidcseam", "internal/pairkey", "alarm/acklink", "internal/report"}

// moduleAllowed are the packages that may import, beyond the standard
// library, only the named module path prefixes: auth/users takes argon2id
// from golang.org/x/crypto (docs/design/identity-audit.md §2, question 4).
var moduleAllowed = map[string][]string{
	"auth/users": {"golang.org/x/crypto/", "golang.org/x/sys/cpu", module + "/internal/securefile/"},
	// auth/oidc: sign-in at an OpenID Connect provider (#708 PR 6,
	// identity-audit.md §3, question 4).
	"auth/oidc": {"github.com/coreos/go-oidc/v3/", "golang.org/x/oauth2", "github.com/go-jose/go-jose/v4"},
	// internal/auditpg: the audit journal's Postgres copy (#709 PR 9,
	// identity-audit.md §4). The trailing slash makes the audit entry an
	// exact match, not a prefix of auditpg itself.
	"internal/auditpg": {module + "/audit/", "github.com/lib/pq"},
	// internal/peertls: a pair's peer TLS, its key derived from the peer
	// token (#710): the standard library and internal/pairkey only.
	"internal/peertls": {module + "/internal/pairkey"},
}

// oidcModules are the modules only auth/oidc may link, and oidcFree the
// packages whose builds must not (the operator surface, the runtime, the
// languages, the SDK's acceptance package and the wasm playground): the
// seam is internal/oidcseam, and naut run wires it.
var (
	oidcModules = []string{"github.com/coreos/go-oidc", "golang.org/x/oauth2", "github.com/go-jose/go-jose"}
	oidcFree    = []string{"./server", "./runtime", "./acceptance", "./lang/...", "./cmd/naut-wasm"}
)

func TestOIDCModulesStayInAuthOIDC(t *testing.T) {
	out, err := exec.Command("go", "env", "GOMOD").Output()
	if err != nil {
		t.Fatalf("go env GOMOD: %v", err)
	}
	root := filepath.Dir(strings.TrimSpace(string(out)))
	for _, pkg := range oidcFree {
		cmd := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}}", pkg)
		cmd.Dir = root
		if strings.HasPrefix(pkg, "./cmd/naut-wasm") {
			cmd.Env = append(os.Environ(), "GOOS=js", "GOARCH=wasm")
		}
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("go list -deps %s: %v", pkg, err)
		}
		for _, imp := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			for _, m := range oidcModules {
				if strings.HasPrefix(imp, m) {
					t.Errorf("%s depends on %s: only auth/oidc links the OIDC modules (docs/design/context-map.md §2)", pkg, imp)
				}
			}
		}
	}
}

// wasmForbidden are the packages the browser playground (cmd/naut-wasm) must
// not link: controller-only code that made the download a third bigger
// (29.9 MB at v0.22.0, 39.7 MB at 59a564af, stripped; gzip 7.27 -> 9.24).
// wasmLeaks lists the ones that still do, each with the PR that cuts it:
// the test fails on a new leak, and also on a listed one that is gone, so a
// PR that removes an edge must delete its line (the ratchet only turns one
// way). An entry matches the package and everything below it.
var (
	wasmForbidden = []string{
		module + "/quorum",             // redundancy: the vote protocol and its driver (quorum/node); leader/election.go is !js
		module + "/alarm/channel/send", // paging senders (net/smtp); their config in alarm/channel is fine
		"net/smtp",                     // ... and its standard-library half
		module + "/alarm/pgjournal",    // the alarm journal in Postgres
		module + "/internal/webpush",   // push delivery
		module + "/auth/users",         // the user store (argon2, blake2b)
		"golang.org/x/crypto/argon2",
		"golang.org/x/crypto/blake2b",
		module + "/notes",               // operator notes store
		module + "/oplog",               // the replicated operator log (notes, shift log, alarm intent); the playground keeps those local: server/oplog_js.go
		module + "/internal/xlsxtab",    // xlsx for the I/O list (naut io export/import): the CLI's, never the playground's
		module + "/checkout",            // the I/O checkout (#719): controller-only, mounted by cmd/naut
		module + "/internal/report",     // naut report (#1600): the CLI's, never the playground's
		module + "/siemens/live",        // the siemens field driver (#1500); the playground simulates it (project_js.go)
		module + "/siemens/webapi",      // ... and its Web API client
		module + "/siemens/scl",         // the SCL reader (naut siemens pull): the CLI's
		module + "/siemens/importer",    // ... and the way back into ST
		module + "/internal/hmistyle",   // the style file's rules (naut check, naut hmi build): the CLI's
		module + "/internal/eqtemplate", // naut equipment add's files: the CLI's
		"html/template",
		"github.com/lib/pq", // the Postgres driver
		"database/sql",
		"image/png", // hmibuild's PWA icons (cut: pwa_icons.go is !js)
		// The screen builder is its own module, naut-hmi.wasm (cmd/naut-wasm-hmi),
		// fetched when a screen is first asked for: 2 MB gzipped that naut.wasm
		// must not carry again (startHMI calls nautilusHMIBuild, in JavaScript).
		module + "/internal/hmibuild",
		"github.com/evanw/esbuild",
		// The Logix target (the L5X writer, importer, deploy): the editor's
		// Logix diagnostics are native only (internal/lsp/logix.go is !js).
		module + "/logix",
	}
	// wasmLeaks: today's leaks and who removes them. Keep it shrinking.
	wasmLeaks = map[string]string{
		module + "/auth/users":        "server/{authorize,signin,server}.go (server seams)",
		"golang.org/x/crypto/argon2":  "via auth/users",
		"golang.org/x/crypto/blake2b": "via auth/users",
		module + "/notes":             "server/notes.go (server seams)",
		"html/template":               "server, for server.New's pages; the playground calls NewPlayground and links none of it (TestWasmLinksNoTemplateEngine)",
	}
)

func TestWasmStaysFreeOfControllerCode(t *testing.T) {
	out, err := exec.Command("go", "env", "GOMOD").Output()
	if err != nil {
		t.Fatalf("go env GOMOD: %v", err)
	}
	root := filepath.Dir(strings.TrimSpace(string(out)))
	cmd := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}}", "./cmd/naut-wasm")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOOS=js", "GOARCH=wasm")
	listed, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list -deps ./cmd/naut-wasm: %v", err)
	}
	deps := strings.Split(strings.TrimSpace(string(listed)), "\n")
	for _, f := range wasmForbidden {
		var by string
		for _, imp := range deps {
			if imp == f || strings.HasPrefix(imp, f+"/") {
				by = imp
				break
			}
		}
		_, listedLeak := wasmLeaks[f]
		switch {
		case by != "" && !listedLeak:
			t.Errorf("cmd/naut-wasm now links %s: controller-only code does not belong in the playground download. Cut the import (a seam only cmd/naut wires, or a !js file); see GOOS=js GOARCH=wasm go list -deps ./cmd/naut-wasm", by)
		case by == "" && listedLeak:
			t.Errorf("cmd/naut-wasm no longer links %s: delete it from wasmLeaks (and lower .github/wasm-budget.txt)", f)
		}
	}
	for f := range wasmLeaks {
		found := false
		for _, g := range wasmForbidden {
			found = found || f == g
		}
		if !found {
			t.Errorf("wasmLeaks lists %s, which is not in wasmForbidden", f)
		}
	}
}

// TestWasmHMIModuleStaysSmall is the reverse guard: the screen builder
// (cmd/naut-wasm-hmi) carries its own Go runtime, so anything of the
// controller that creeps into it is paid for twice. It may import the
// builder and the mimic expander (and the root walk they share), nothing else of nautilus.
func TestWasmHMIModuleStaysSmall(t *testing.T) {
	out, err := exec.Command("go", "env", "GOMOD").Output()
	if err != nil {
		t.Fatalf("go env GOMOD: %v", err)
	}
	root := filepath.Dir(strings.TrimSpace(string(out)))
	cmd := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}}", "./cmd/naut-wasm-hmi")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOOS=js", "GOARCH=wasm")
	listed, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list -deps ./cmd/naut-wasm-hmi: %v", err)
	}
	allowed := map[string]bool{
		module + "/cmd/naut-wasm-hmi": true,
		module + "/internal/hmibuild": true,
		module + "/internal/mimicdoc": true,
		module + "/internal/walkroot": true, // standard library only, a few lines: how hmibuild walks a project that is a link
	}
	for _, imp := range strings.Split(strings.TrimSpace(string(listed)), "\n") {
		if (imp == module || strings.HasPrefix(imp, module+"/")) && !allowed[imp] {
			t.Errorf("cmd/naut-wasm-hmi now links %s: the screen builder module may import only hmibuild, mimicdoc and walkroot of nautilus (it ships its own Go runtime; controller code belongs in naut.wasm, and the two talk through the page)", imp)
		}
	}
}

func TestModuleAllowedPackages(t *testing.T) {
	out, err := exec.Command("go", "env", "GOMOD").Output()
	if err != nil {
		t.Fatalf("go env GOMOD: %v", err)
	}
	root := filepath.Dir(strings.TrimSpace(string(out)))
	for pkg, allowed := range moduleAllowed {
		cmd := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}} {{.Standard}}", "./"+pkg)
		cmd.Dir = root
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("go list -deps ./%s: %v", pkg, err)
		}
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			imp, std, _ := strings.Cut(line, " ")
			if std == "true" || imp == module+"/"+pkg {
				continue
			}
			ok := false
			for _, a := range allowed {
				ok = ok || strings.HasPrefix(imp, a) || imp == strings.TrimSuffix(a, "/")
			}
			if !ok {
				t.Errorf("%s depends on %s: it imports only the standard library and %v (docs/design/context-map.md §2)", pkg, imp, allowed)
			}
		}
	}
}

func TestStdlibOnlyPackages(t *testing.T) {
	out, err := exec.Command("go", "env", "GOMOD").Output()
	if err != nil {
		t.Fatalf("go env GOMOD: %v", err)
	}
	root := filepath.Dir(strings.TrimSpace(string(out)))
	for _, pkg := range stdlibOnly {
		cmd := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}} {{.Standard}}", "./"+pkg)
		cmd.Dir = root
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("go list -deps ./%s: %v", pkg, err)
		}
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			imp, std, _ := strings.Cut(line, " ")
			if std != "true" && imp != module+"/"+pkg {
				t.Errorf("%s depends on %s: it imports only the standard library (docs/design/context-map.md §2)", pkg, imp)
			}
		}
	}
}

// TestReportCannotReachTheNetwork: a problem report is only ever sent by a
// person (#1600: "controllers never call out"). Its package cannot open a
// connection or start a program, so `naut report` sends nothing itself.
func TestReportCannotReachTheNetwork(t *testing.T) {
	out, err := exec.Command("go", "env", "GOMOD").Output()
	if err != nil {
		t.Fatalf("go env GOMOD: %v", err)
	}
	cmd := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}}", "./internal/report")
	cmd.Dir = filepath.Dir(strings.TrimSpace(string(out)))
	listed, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list -deps ./internal/report: %v", err)
	}
	for _, imp := range strings.Split(strings.TrimSpace(string(listed)), "\n") {
		switch imp {
		case "net", "net/http", "net/smtp", "net/rpc", "crypto/tls", "os/exec":
			t.Errorf("internal/report depends on %s: a report is built here and sent only by a person (docs/design/context-map.md §2)", imp)
		}
	}
}
