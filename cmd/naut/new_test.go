package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/acceptance"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/internal/stproject"
	"github.com/joyautomation/nautilus/lang/fbd"
	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/lang/st"
	"github.com/joyautomation/nautilus/runtime"

	"gopkg.in/yaml.v3"
)

// Scaffold both variants into a temp dir and sanity-check the tree: the
// right files for the chosen features, rendered templates (no stray
// {{...}}), and control programs that actually compile.
func TestScaffoldVariants(t *testing.T) {
	cases := []struct {
		name   string
		sc     scaffold
		want   []string
		absent []string
	}{
		{
			// Deploy: true on a Go template proves the gate: the deploy
			// scaffolding wraps `naut build`, which the SDK tier
			// doesn't use, so asking for it must be a quiet no-op.
			name: "sdk-demo with everything",
			sc:   scaffold{Name: "plant-proj", Module: "example.com/plant-proj", Program: "PlantProj", Template: tmplSDKDemo, CI: true, VSCode: true, Deploy: true},
			want: []string{
				"go.mod", "main.go", "plant.go", "program.st", "blocks.st", "program_test.go",
				".github/workflows/ci.yml", ".vscode/extensions.json", ".vscode/settings.json",
				"README.md", ".gitignore",
			},
			absent: []string{"driver.go", "nautilus.yaml", "Dockerfile", "deploy/k8s.yaml", "AGENTS.md", "CLAUDE.md"},
		},
		{
			name: "sdk, blank program",
			sc:   scaffold{Name: "blank-proj", Module: "blank-proj", Program: "BlankProj", Template: tmplSDK},
			want: []string{"go.mod", "main.go", "driver.go", "program.st", "program_test.go"},
			absent: []string{
				"plant.go", "blocks.st", "nautilus.yaml", ".github/workflows/ci.yml", ".vscode/extensions.json",
				"AGENTS.md", "CLAUDE.md",
			},
		},
		{
			name:   "sdk, ladder program",
			sc:     scaffold{Name: "ld-proj", Module: "ld-proj", Program: "LdProj", Template: tmplSDK, Language: "ld"},
			want:   []string{"go.mod", "main.go", "driver.go", "program.ld", "program_test.go"},
			absent: []string{"program.st", "program.fbd", "plant.go", "blocks.st"},
		},
		{
			name:   "minimal manifest project",
			sc:     scaffold{Name: "min-proj", Program: "MinProj", Template: tmplMinimal, Language: "fbd"},
			want:   []string{"nautilus.yaml", "program.fbd", "min-proj_test.yaml", "README.md", ".gitignore", "AGENTS.md", "CLAUDE.md"},
			absent: []string{"go.mod", "main.go", "driver.go", "plant.go", "program_test.go", "sim.st"},
		},
		{
			// The manifest tour: three tasks in three languages, plus the
			// library FB and the plant simulated in IEC.
			name: "demo manifest project",
			sc:   scaffold{Name: "demo-proj", Program: "DemoProj", Template: tmplDemo, CI: true},
			want: []string{
				"nautilus.yaml", "program.fbd", "sim.st", "interlocks.ld", "blocks.st",
				"demo-proj_test.yaml", "README.md", ".github/workflows/ci.yml", "AGENTS.md", "CLAUDE.md",
			},
			absent: []string{"go.mod", "main.go", "plant.go", "program.st", "program_test.go", "Dockerfile", "deploy/k8s.yaml"},
		},
		{
			// Dockerfile and k8s manifests render template-clean; deploy.yml
			// legitimately contains "{{" (GitHub's ${{ }} syntax), so it is
			// asserted separately in TestDeployWorkflowRenders.
			name: "demo with deploy",
			sc:   scaffold{Name: "deploy-proj", Program: "DeployProj", Template: tmplDemo, CI: true, Deploy: true},
			want: []string{
				"nautilus.yaml", "Dockerfile", "deploy/k8s.yaml",
				".github/workflows/ci.yml", "README.md",
			},
			absent: []string{"go.mod"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			cwd, _ := os.Getwd()
			if err := os.Chdir(dir); err != nil {
				t.Fatal(err)
			}
			defer os.Chdir(cwd)

			if err := write(&tc.sc); err != nil {
				t.Fatal(err)
			}
			for _, f := range tc.want {
				p := filepath.Join(dir, tc.sc.Name, f)
				raw, err := os.ReadFile(p)
				if err != nil {
					t.Fatalf("missing %s: %v", f, err)
				}
				if strings.Contains(string(raw), "{{") {
					t.Errorf("%s contains unrendered template syntax", f)
				}
			}
			for _, f := range tc.absent {
				if _, err := os.Stat(filepath.Join(dir, tc.sc.Name, f)); err == nil {
					t.Errorf("%s should not exist in this variant", f)
				}
			}
			// CLAUDE.md carries no guidance of its own: Claude Code reads
			// AGENTS.md through its import line.
			if raw, err := os.ReadFile(filepath.Join(dir, tc.sc.Name, "CLAUDE.md")); err == nil &&
				!strings.Contains(string(raw), "\n@AGENTS.md") {
				t.Errorf("CLAUDE.md does not import AGENTS.md:\n%s", raw)
			}

			// The generated control program must compile — composed with
			// its library file, exactly as main.go composes it. Graphical
			// languages take their transpile hops first (ld → fbd → st).
			lang := tc.sc.Language
			if lang == "" {
				lang = "st"
			}
			src, err := os.ReadFile(filepath.Join(dir, tc.sc.Name, "program."+lang))
			if err != nil {
				t.Fatal(err)
			}
			composed := string(src)
			if lang == "ld" {
				f, err := ld.Transpile(composed)
				if err != nil {
					t.Fatalf("generated program.ld doesn't transpile: %v", err)
				}
				s, err := fbd.TranspileLadder(f)
				if err != nil {
					t.Fatalf("generated program.ld doesn't transpile from fbd: %v", err)
				}
				composed = s
			} else if lang == "fbd" {
				s, err := fbd.Transpile(composed)
				if err != nil {
					t.Fatalf("generated program doesn't transpile from fbd: %v", err)
				}
				composed = s
			}
			if blocks, err := os.ReadFile(filepath.Join(dir, tc.sc.Name, "blocks.st")); err == nil {
				composed = stproject.Join([]string{string(blocks)}, composed)
			}
			prog, err := st.Parse(composed)
			if err != nil {
				t.Fatalf("generated program.st doesn't parse: %v", err)
			}
			if prog.Name != tc.sc.Program {
				t.Errorf("PROGRAM name = %q, want %q", prog.Name, tc.sc.Program)
			}
			// A manifest project's tags are in scope without a declaration
			// (#177/#210): lower in that project's context, as runtime.New does.
			var opts st.LowerOpts
			if tags := project.TagDefsFor(filepath.Join(dir, tc.sc.Name, "program."+tc.sc.Language)); len(tags) > 0 {
				types, _ := st.Types(prog)
				scope, errs := runtime.ResolveTagScope(tags, types)
				if len(errs) > 0 {
					t.Fatalf("manifest tags: %v", errs)
				}
				opts = scope.LowerOpts()
			}
			if _, err := st.LowerWithOpts(prog, opts); err != nil {
				t.Fatalf("generated program.st doesn't lower: %v", err)
			}
		})
	}
}

// deploy.yml renders GitHub's own ${{ }} expressions, which the generic
// unrendered-"{{"-check would misread — so it gets its own assertions: Go
// template actions are gone, the workflow's expressions and the project
// name survived.
func TestDeployWorkflowRenders(t *testing.T) {
	dir := t.TempDir()
	cwd, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(cwd)

	sc := scaffold{Name: "wf-proj", Program: "WfProj", Template: tmplDemo, Deploy: true}
	if err := write(&sc); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "wf-proj", ".github", "workflows", "deploy.yml"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	for _, leftover := range []string{"{{.", "{{if", "{{end", `{{"`} {
		if strings.Contains(s, leftover) {
			t.Errorf("deploy.yml still contains template syntax %q", leftover)
		}
	}
	for _, want := range []string{"naut build -o wf-proj", "${{ github.repository }}", "ghcr.io", "naut test ."} {
		if !strings.Contains(s, want) {
			t.Errorf("deploy.yml is missing %q", want)
		}
	}
	// The manifest gained the sections the k8s Deployment depends on.
	man, err := os.ReadFile(filepath.Join(dir, "wf-proj", "nautilus.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"retain: {}", "redundancy: {}"} {
		if !strings.Contains(string(man), want) {
			t.Errorf("nautilus.yaml is missing %q with deploy on", want)
		}
	}
}

func TestPascalCase(t *testing.T) {
	for in, want := range map[string]string{
		"water-plant": "WaterPlant",
		"tank":        "Tank",
		"my_plc_2":    "MyPlc2",
		"3rd-line":    "P3rdLine",
	} {
		if got := pascalCase(in); got != want {
			t.Errorf("pascalCase(%q) = %q, want %q", in, got, want)
		}
	}
}

// The scaffolded manifest projects must load, compile every task, and pass
// their own acceptance tests — the promise `naut new` makes. This is
// the check that catches a broken template the moment it lands, rather
// than in someone's first five minutes with the tool.
func TestScaffoldedManifestProjectsPass(t *testing.T) {
	for _, tc := range []struct {
		name, template, language string
		deploy                   bool
	}{
		{"minimal-st", tmplMinimal, "st", false},
		{"minimal-fbd", tmplMinimal, "fbd", false},
		{"minimal-ld", tmplMinimal, "ld", false},
		{"minimal-sfc", tmplMinimal, "sfc", false},
		{"demo", tmplDemo, "", false},
		// deploy adds retain:/redundancy: to the manifest — the project
		// must still load, compile, and pass its suites with them present.
		{"demo-deploy", tmplDemo, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			cwd, _ := os.Getwd()
			if err := os.Chdir(dir); err != nil {
				t.Fatal(err)
			}
			defer os.Chdir(cwd)

			sc := scaffold{Name: tc.name, Program: pascalCase(tc.name), Template: tc.template, Language: tc.language, Deploy: tc.deploy}
			if err := write(&sc); err != nil {
				t.Fatal(err)
			}
			fsys := os.DirFS(filepath.Join(dir, tc.name))
			proj, err := project.Load(fsys, "")
			if err != nil {
				t.Fatalf("scaffolded project does not load: %v", err)
			}
			if _, err := runtime.New(proj.Runtime); err != nil {
				t.Fatalf("scaffolded project does not compile: %v", err)
			}
			results, err := acceptance.RunDir(fsys, proj.Runtime)
			if err != nil {
				t.Fatalf("scaffolded tests do not run: %v", err)
			}
			if len(results) == 0 {
				t.Fatal("scaffolded project has no acceptance tests")
			}
			for _, r := range results {
				if !r.Passed {
					t.Errorf("scaffolded test %q fails:\n%s", r.Name, acceptance.FormatFailure(r))
				}
			}
		})
	}
}

// A name and a template on the command line are the whole answer:
// `naut new my-plant --template minimal` writes the project without opening
// the form, in a terminal or not, and so does the older --no-go spelling. A
// name alone, or a template alone, still prompts for the rest; --no-input
// and no terminal never prompt. Driven through parseNew, the command line
// runNew reads, so the flags that count as "a template" are pinned too.
func TestNewNameAndTemplateSkipTheForm(t *testing.T) {
	for _, tc := range []struct {
		args     []string
		tty      bool
		form     bool
		template string
	}{
		{[]string{"my-plant", "--template", "minimal"}, true, false, tmplMinimal},
		{[]string{"--template", "sdk", "my-plant"}, true, false, tmplSDK},
		{[]string{"my-plant", "--no-go"}, true, false, tmplMinimal},
		{[]string{"my-plant", "--template", "demo"}, true, false, tmplDemo},
		{[]string{"my-plant"}, true, true, tmplDemo},                 // which template?
		{[]string{"--template", "minimal"}, true, true, tmplMinimal}, // which name?
		{[]string{}, true, true, tmplDemo},                           // naut new
		{[]string{"my-plant", "--language", "fbd"}, true, true, tmplDemo},
		{[]string{"my-plant", "--no-input"}, true, false, tmplDemo},
		{[]string{"my-plant"}, false, false, tmplDemo}, // no terminal
	} {
		sc, form, code := parseNew(tc.args, tc.tty)
		if code != 0 {
			t.Errorf("naut new %v: exit %d", tc.args, code)
			continue
		}
		if form != tc.form || sc.Template != tc.template {
			t.Errorf("naut new %v (tty %v): form %v, template %q; want form %v, template %q",
				tc.args, tc.tty, form, sc.Template, tc.form, tc.template)
		}
		if !form && (sc.Language != "st" || !sc.CI || !sc.VSCode || !sc.Git || sc.Deploy) {
			t.Errorf("naut new %v: defaults %+v, want st, CI, VS Code and git on, deploy off", tc.args, sc)
		}
	}
	// Without a terminal or with --no-input, a name is still required.
	if _, _, code := quietlyParse(func() (scaffold, bool, int) { return parseNew([]string{"--template", "minimal"}, false) }); code != 2 {
		t.Errorf("naut new --template minimal with no terminal: exit %d, want 2", code)
	}
}

func quietlyParse(f func() (scaffold, bool, int)) (sc scaffold, form bool, code int) {
	quietly(func() int { sc, form, code = f(); return 0 })
	return
}

// #819: a generated Kubernetes deployment lists the names its Service gives
// the controller in NAUTILUS_ALLOWED_HOSTS, so anything that reaches it by
// the Service (a historian, a dashboard) keeps working without a token;
// the probes use the pod IP.
func TestDeployK8sAllowsTheServiceNames(t *testing.T) {
	dir := t.TempDir()
	cwd, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(cwd)
	sc := scaffold{Name: "pump-ctl", Program: "PumpCtl", Template: tmplDemo, Deploy: true}
	if err := write(&sc); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "pump-ctl", "deploy", "k8s.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	k8s := string(raw)
	for _, want := range []string{
		"name: NAUTILUS_ALLOWED_HOSTS",
		`value: "pump-ctl,pump-ctl.$(POD_NAMESPACE),pump-ctl.$(POD_NAMESPACE).svc,pump-ctl.$(POD_NAMESPACE).svc.cluster.local"`,
		"fieldPath: metadata.namespace",
		"kind: Service\nmetadata:\n  name: pump-ctl",
	} {
		if !strings.Contains(k8s, want) {
			t.Errorf("deploy/k8s.yaml lacks %q", want)
		}
	}
	// The probes ask /healthz, which answers without a credential: under
	// an auth: block every /api/ read needs one, and a probe has none.
	if strings.Count(k8s, "httpGet: {path: /healthz, port: api}") != 2 || strings.Contains(k8s, "path: /api/") {
		t.Errorf("deploy/k8s.yaml's probes must both ask /healthz:\n%s", k8s)
	}
	// Kubernetes expands $(POD_NAMESPACE) only from a variable defined
	// earlier in the list; after it, the value stays literal.
	if ns, hosts := strings.Index(k8s, "- name: POD_NAMESPACE"), strings.Index(k8s, "- name: NAUTILUS_ALLOWED_HOSTS"); ns < 0 || hosts < 0 || ns > hosts {
		t.Errorf("POD_NAMESPACE (at %d) must come before NAUTILUS_ALLOWED_HOSTS (at %d) in the env list", ns, hosts)
	}
	// It still parses as the YAML documents it was.
	dec := yaml.NewDecoder(strings.NewReader(k8s))
	for {
		var doc map[string]any
		if err := dec.Decode(&doc); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			t.Fatalf("deploy/k8s.yaml does not parse: %v", err)
		}
	}
}

// The scaffolded CI follows the project's toolchain and installs the naut
// that made it (#1568: it pinned go 1.24, older than naut's own go.mod, and
// installed naut@latest, which can be a release the project was never
// checked with). A development build of naut has no release to pin.
func TestScaffoldCIPinsToolchainAndNaut(t *testing.T) {
	for _, tc := range []struct {
		name       string
		sc         scaffold
		want, nope []string
	}{
		{"manifest, release naut", scaffold{Name: "m", Program: "M", Template: tmplMinimal, CI: true, NautVersion: "v0.23.1"},
			[]string{"go-version: stable", "cmd/naut@v0.23.1"}, []string{"1.24", "@latest"}},
		{"manifest, dev naut", scaffold{Name: "d", Program: "D", Template: tmplMinimal, CI: true},
			[]string{"go-version: stable", "cmd/naut@latest"}, []string{"1.24"}},
		{"sdk", scaffold{Name: "s", Module: "example.com/s", Program: "S", Template: tmplSDKDemo, CI: true, NautVersion: "v0.23.1"},
			[]string{"go-version-file: go.mod"}, []string{"1.24", "go-version:"}},
	} {
		dir := t.TempDir()
		t.Chdir(dir)
		if err := write(&tc.sc); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(dir, tc.sc.Name, ".github/workflows/ci.yml"))
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range tc.want {
			if !strings.Contains(string(raw), w) {
				t.Errorf("%s: ci.yml lacks %q:\n%s", tc.name, w, raw)
			}
		}
		for _, n := range tc.nope {
			if strings.Contains(string(raw), n) {
				t.Errorf("%s: ci.yml has %q:\n%s", tc.name, n, raw)
			}
		}
	}
}

// naut new takes a path: the project is written there and named by its last
// element, not by the whole path.
func TestNewNestedPathNamesTheLastElement(t *testing.T) {
	for _, arg := range []string{"a/b/plant", "a/b/plant/", "a/b/plant/."} {
		t.Run(arg, func(t *testing.T) {
			t.Chdir(t.TempDir())
			var code int
			out := captureStdout(t, func() int { code = runNew([]string{arg, "--no-input", "--deploy"}); return code })
			if code != 0 {
				t.Fatalf("naut new %s: exit %d", arg, code)
			}
			for _, want := range []string{"created a/b/plant/ ", "cd a/b/plant\n", "emit ./plant "} {
				if !strings.Contains(out, want) {
					t.Errorf("next steps lack %q:\n%s", want, out)
				}
			}
			for _, f := range []string{"plant_test.yaml", "AGENTS.md", ".git"} {
				if _, err := os.Stat(filepath.Join("a", "b", "plant", f)); err != nil {
					t.Error(err)
				}
			}
			for _, f := range []string{filepath.Join("a", "b", "plant", "a"), "plant"} {
				if _, err := os.Stat(f); err == nil {
					t.Errorf("%s was written", f)
				}
			}
			for f, want := range map[string]string{
				"nautilus.yaml":   "\nname: plant\n",
				"program.fbd":     "PROGRAM Plant\n",
				"deploy/k8s.yaml": "\n  name: plant\n",
				".gitignore":      "\n/plant\n",
			} {
				raw, err := os.ReadFile(filepath.Join("a", "b", "plant", f))
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(string(raw), want) {
					t.Errorf("%s lacks %q", f, want)
				}
			}
		})
	}
}

// The SDK templates' default Go module is the project's name too.
func TestNewNestedPathNamesTheGoModule(t *testing.T) {
	t.Chdir(t.TempDir())
	if code := quietly(func() int { return runNew([]string{"a/plant", "--template", "sdk", "--no-input"}) }); code != 0 {
		t.Fatalf("exit %d", code)
	}
	raw, err := os.ReadFile(filepath.Join("a", "plant", "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(raw), "module plant\n") {
		t.Errorf("go.mod: %s", raw)
	}
}
