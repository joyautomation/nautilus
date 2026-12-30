package main

import (
	"embed"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"text/template"

	"github.com/charmbracelet/huh"
	"golang.org/x/term"

	"github.com/joyautomation/nautilus/internal/lsp"
	"github.com/joyautomation/nautilus/internal/vcs"
)

//go:embed templates
var templates embed.FS

// Project templates. The manifest form is the base architecture — it needs
// no toolchain to run, build, or test — so it holds the unqualified names.
// Go is an SDK you opt into for custom field buses and richer simulation,
// which is what the sdk* templates prepare a project for.
const (
	tmplMinimal = "minimal"  // manifest: one task, one program, one test
	tmplDemo    = "demo"     // manifest: the feature tour, runnable on arrival
	tmplSDK     = "sdk"      // Go: main.go + a driver seam to fill in
	tmplSDKDemo = "sdk-demo" // Go: the tour, with plant physics in Go
)

var templateNames = []string{tmplMinimal, tmplDemo, tmplSDK, tmplSDKDemo}

// scaffold is the answer set the prompts (or flags) fill in; every template
// renders against it.
type scaffold struct {
	Name     string // project + program name, kebab-ish: the last element of Dir
	Dir      string // where the project is written; empty means ./Name
	Module   string // Go module path
	Program  string // PROGRAM identifier derived from Name (PascalCase)
	Language string // program language: st, fbd, ld, or sfc
	Template string // one of the tmpl* constants

	CI     bool // GitHub Actions workflow
	VSCode bool // .vscode extension recommendation + runtime URL
	Git    bool // git init
	Deploy bool // Dockerfile + k8s manifests + CD workflow (manifest tier)
	// DeploySSH: a CD workflow that runs naut deploy on a box over SSH
	// (manifest tier, #721). NautVersion pins the naut it builds on: this
	// naut's release version, or empty for a development build.
	DeploySSH   bool
	NautVersion string

	// Replace, if set, adds a filesystem `replace` directive pointing the
	// nautilus dependency at a local checkout. For contributors testing
	// `naut new` before the module is published/tagged: the generated
	// project builds against the working copy without a network/VCS fetch.
	Replace string
}

// NoGo reports a manifest project: nautilus.yaml + IEC files, no toolchain.
// Templates read it, so it stays the name they already knew.
func (s scaffold) NoGo() bool { return s.Template == tmplMinimal || s.Template == tmplDemo }

// Plant reports the Go SDK's simulated-physics demo (plant.go).
func (s scaffold) Plant() bool { return s.Template == tmplSDKDemo }

// Demo reports the manifest feature tour.
func (s scaffold) Demo() bool { return s.Template == tmplDemo }

// Blank reports a template that starts from an empty program in the chosen
// language, rather than a worked example.
func (s scaffold) Blank() bool { return s.Template == tmplMinimal || s.Template == tmplSDK }

// settle resolves the fields the chosen template decides for itself.
// --language picks the language of the BLANK program, so it applies to
// minimal and sdk; the worked examples are fixed compositions (the demo is
// the multi-language tour, and the SDK demo's plant program is ST).
func (s *scaffold) settle() {
	// The command line takes a path (naut new sites/plant): the project is
	// written there and named by its last element.
	if s.Dir == "" {
		s.Dir = s.Name
	}
	if s.Dir != "" {
		s.Dir = filepath.Clean(s.Dir)
		s.Name = filepath.Base(s.Dir)
	}
	switch s.Template {
	case tmplDemo:
		s.Language = "fbd" // control is FBD; sim is ST, interlocks are LD
	case tmplSDKDemo:
		s.Language = "st"
	case "":
		s.Template = tmplDemo
	}
	if s.Language == "" {
		s.Language = "st"
	}
	// Deploy is a manifest-tier feature: the Dockerfile wraps the binary
	// `naut build` emits, which the Go tier doesn't use. (DeploySSH is too;
	// its one gate is the file table in write.)
	if !s.NoGo() {
		s.Deploy = false
	}
	if s.NautVersion == "" && isReleaseVersion(lsp.Version) {
		s.NautVersion = "v" + strings.TrimPrefix(lsp.Version, "v")
	}
}

var identRE = regexp.MustCompile(`[^A-Za-z0-9]+`)

// runNew scaffolds a nautilus controller project, sv-create style: prompt
// for whatever wasn't given on the command line, then write the tree.
// --no-input, having no terminal to prompt on, or a name and a --template
// on the command line skip the prompts and take the defaults.
func runNew(args []string) int {
	sc, form, code := parseNew(args, stdinIsTTY())
	if code != 0 {
		return code
	}
	if form {
		if err := prompt(&sc); err != nil {
			fmt.Fprintln(os.Stderr, "naut new:", err)
			return 1
		}
	}
	sc.settle()
	if sc.Module == "" {
		sc.Module = sc.Name
	}
	sc.Program = pascalCase(sc.Name)

	if err := write(&sc); err != nil {
		fmt.Fprintln(os.Stderr, "naut new:", err)
		return 1
	}
	return created(sc)
}

// parseNew reads naut new's command line into the scaffold, and decides
// whether the interactive form still has questions to ask (form); tty is
// whether there is a terminal to ask them on. A non-zero code is the exit
// status for a bad command line, already reported.
func parseNew(args []string, tty bool) (sc scaffold, form bool, code int) {
	fs := flag.NewFlagSet("new", flag.ContinueOnError)
	module := fs.String("module", "", "Go module path (sdk templates only; default: name)")
	language := fs.String("language", "st", "program language for minimal/sdk: st, fbd, ld, or sfc")
	tmpl := fs.String("template", "", "project template: minimal, demo, sdk, or sdk-demo (default: demo)")
	// Superseded by --template; kept working so documented one-liners and
	// existing scripts don't break. It is listed in --help, so it says so.
	noGo := fs.Bool("no-go", false, "same as --template minimal (superseded by --template)")
	noInput := fs.Bool("no-input", false, "accept defaults instead of prompting (a name and --template already skip the prompts)")
	deploy := fs.Bool("deploy", false, "add Dockerfile, k8s manifests, and a CD workflow (manifest templates)")
	deploySSH := fs.Bool("deploy-ssh", false, "add a CD workflow that runs naut deploy on a box over SSH (manifest templates)")
	replace := fs.String("replace", "", "path to a local nautilus checkout; adds a filesystem replace directive so the project builds against it (for contributors, pre-publish)")
	if err := fs.Parse(args); err != nil {
		return scaffold{}, false, 2
	}
	name := ""
	if fs.NArg() > 0 {
		// Go's flag package stops at the first positional argument, so
		// `naut new water-plant --no-input` leaves the flags unparsed.
		// Take the name, then parse the remainder as flags.
		name = fs.Arg(0)
		if err := fs.Parse(fs.Args()[1:]); err != nil {
			return scaffold{}, false, 2
		}
	}

	sc = scaffold{
		Name:   name,
		Module: *module,
		CI:     true, VSCode: true, Git: true, Deploy: *deploy, DeploySSH: *deploySSH,
		Language: strings.ToLower(strings.TrimSpace(*language)),
		Template: strings.ToLower(strings.TrimSpace(*tmpl)),
	}
	switch sc.Template {
	case "":
		sc.Template = tmplDemo // a new project should run and move
		if *noGo {
			sc.Template = tmplMinimal // the flag --template replaced
		}
	case tmplMinimal, tmplDemo, tmplSDK, tmplSDKDemo:
	default:
		fmt.Fprintf(os.Stderr, "naut new: --template must be one of %s\n", strings.Join(templateNames, ", "))
		return scaffold{}, false, 2
	}
	switch sc.Language {
	case "", "st":
		sc.Language = "st"
	case "fbd", "ld", "sfc":
	default:
		fmt.Fprintln(os.Stderr, "naut new: --language must be st, fbd, ld, or sfc")
		return scaffold{}, false, 2
	}
	if *replace != "" {
		// Absolute, so the directive resolves from the generated project dir
		// regardless of where the user later runs go from.
		abs, err := filepath.Abs(*replace)
		if err != nil {
			fmt.Fprintln(os.Stderr, "naut new: --replace:", err)
			return scaffold{}, false, 2
		}
		sc.Replace = abs
	}

	templateGiven := *tmpl != "" || *noGo
	form = wantForm(*noInput, tty, sc.Name, templateGiven)
	if !form && sc.Name == "" {
		// No terminal to prompt on (CI, docker, piped input) behaves like
		// --no-input, so the documented one-liners work headlessly.
		fmt.Fprintln(os.Stderr, "naut new: a name is required when not prompting (--no-input or no terminal)")
		return scaffold{}, false, 2
	}
	return sc, form, 0
}

// created prints what naut new wrote and what to run next.
func created(sc scaffold) int {
	if sc.NoGo() {
		what := "a manifest project, no Go required"
		if sc.Demo() {
			what = "3 tasks, 3 IEC languages, simulated plant — no Go required"
		}
		fmt.Printf(`
  created %s/ — %s

  next steps:
    cd %s
    naut run     # scan loop + dashboard + tag API on http://localhost:8080
    naut test    # acceptance tests, in virtual time
    naut build   # emit ./%s — a self-contained controller binary

  open the folder in VS Code with the "nautilus IEC 61131-3" extension for
  diagnostics, the graphical editors, and live values in program.%s.
`, sc.Dir, what, sc.Dir, sc.Name, sc.Language)
		return 0
	}
	dep := "pulls github.com/joyautomation/nautilus"
	if sc.Replace != "" {
		dep = "resolves against " + sc.Replace
	}
	fmt.Printf(`
  created %s/

  next steps:
    cd %s
    go mod tidy      # %s
    go run .         # scan loop + tag API on http://localhost:8080
    go test ./...    # the program's acceptance test

  open the folder in VS Code with the "nautilus IEC 61131-3" extension for
  compile diagnostics and live tag values in program.%s while it runs.
`, sc.Dir, sc.Dir, dep, sc.Language)
	return 0
}

// wantForm reports whether naut new opens the interactive form. It does not
// with --no-input or with no terminal to prompt on, and it does not when
// the command line already names the project and its template:
// `naut new my-plant --template minimal` reads as a one-liner, and is one.
// Everything else the form asks has a default the flags set — the language
// (--language, st), the Go module (the name), and the features (CI
// workflow, VS Code setup and git init on; --deploy off) — so the form
// would only ask the person to press enter through it.
func wantForm(noInput, tty bool, name string, templateGiven bool) bool {
	if noInput || !tty {
		return false
	}
	return name == "" || !templateGiven
}

// stdinIsTTY reports whether there's a terminal to prompt on — without one,
// huh's form would die trying to open /dev/tty. (A real ioctl check, not a
// char-device stat: /dev/null is a char device too.)
func stdinIsTTY() bool {
	return term.IsTerminal(int(os.Stdin.Fd()))
}

// prompt runs the interactive form, pre-filled with current values.
func prompt(sc *scaffold) error {
	nameInput := huh.NewInput().
		Title("Project name").
		Description("Directory and program name for the new controller.").
		Placeholder("water-plant").
		Validate(func(s string) error {
			if strings.TrimSpace(s) == "" {
				return fmt.Errorf("a name is required")
			}
			if strings.ContainsAny(s, " /\\") {
				return fmt.Errorf("no spaces or slashes")
			}
			return nil
		}).
		Value(&sc.Name)

	moduleInput := huh.NewInput().
		Title("Go module path").
		Description("Leave empty to use the project name (fine for local-only builds).").
		Placeholder("github.com/you/water-plant").
		Value(&sc.Module)

	features := []string{"ci", "vscode", "git"}
	if sc.Deploy {
		features = append(features, "deploy")
	}
	if sc.DeploySSH {
		features = append(features, "deploy-ssh")
	}
	featureSelect := huh.NewMultiSelect[string]().
		Title("Features").
		Description("deploy applies to manifest templates (the Dockerfile wraps `naut build`)").
		Description("Space to toggle, enter to confirm.").
		Options(
			huh.NewOption("GitHub Actions CI (check, test, build)", "ci").Selected(true),
			huh.NewOption("VS Code setup (extension recommendation, live values)", "vscode").Selected(true),
			huh.NewOption("git init", "git").Selected(true),
			huh.NewOption("Kubernetes deploy (Dockerfile, manifests, CD workflow)", "deploy"),
			huh.NewOption("Deploy to a box over SSH (naut deploy, CD workflow)", "deploy-ssh"),
		).
		Value(&features)

	templateSelect := huh.NewSelect[string]().
		Title("Template").
		Description("A manifest project needs no toolchain to run, test, or build. The SDK templates add Go for custom field buses and richer simulation.").
		Options(
			huh.NewOption("Demo — runnable tour: 3 tasks, 3 languages, simulated plant", tmplDemo),
			huh.NewOption("Minimal — one task, one program, one test", tmplMinimal),
			huh.NewOption("SDK — Go project with a driver seam to fill in", tmplSDK),
			huh.NewOption("SDK demo — Go project with plant physics in Go", tmplSDKDemo),
		).
		Value(&sc.Template)

	languageSelect := huh.NewSelect[string]().
		Title("Program language").
		Description("All four share the same runtime, tags, and tooling.").
		Options(
			huh.NewOption("Structured Text (.st)", "st"),
			huh.NewOption("Function Block Diagram (.fbd)", "fbd"),
			huh.NewOption("Ladder Diagram (.ld)", "ld"),
			huh.NewOption("Sequential Function Chart (.sfc)", "sfc"),
		).
		Value(&sc.Language)

	groups := []*huh.Group{}
	if sc.Name == "" {
		groups = append(groups, huh.NewGroup(nameInput))
	}
	groups = append(groups, huh.NewGroup(templateSelect))
	// The worked examples are fixed compositions, and only the SDK
	// templates have a Go module — so ask each question where it applies.
	groups = append(groups,
		huh.NewGroup(languageSelect).WithHideFunc(func() bool { return !sc.Blank() }),
		huh.NewGroup(moduleInput).WithHideFunc(func() bool { return sc.NoGo() || sc.Module != "" }),
		huh.NewGroup(featureSelect),
	)

	if err := huh.NewForm(groups...).Run(); err != nil {
		return err
	}
	has := func(f string) bool {
		for _, x := range features {
			if x == f {
				return true
			}
		}
		return false
	}
	sc.CI, sc.VSCode, sc.Git, sc.Deploy = has("ci"), has("vscode"), has("git"), has("deploy")
	sc.DeploySSH = has("deploy-ssh")
	return nil
}

// write renders the template tree into the scaffold's Dir.
func write(sc *scaffold) error {
	sc.settle() // zero-value scaffolds (tests) get the defaults
	if _, err := os.Stat(sc.Dir); err == nil {
		return fmt.Errorf("%s already exists", sc.Dir)
	}

	// Template file → destination. Empty destination = skip unless the
	// guarding feature is on.
	files := []struct {
		src, dst string
		on       bool
	}{
		// Go scaffolding — the SDK templates only.
		{"go.mod.tmpl", "go.mod", !sc.NoGo()},
		{"main.go.tmpl", "main.go", !sc.NoGo()},
		{"program_test.go.tmpl", "program_test.go", !sc.NoGo()},
		{"driver.go.tmpl", "driver.go", sc.Template == tmplSDK},
		{"plant.go.tmpl", "plant.go", sc.Plant()},
		{"program_plant.st.tmpl", "program.st", sc.Plant()},
		{"blocks.st.tmpl", "blocks.st", sc.Plant()},

		// Manifest scaffolding — the base architecture, no toolchain.
		{"nautilus.yaml.tmpl", "nautilus.yaml", sc.Template == tmplMinimal},
		{"acceptance_test.yaml.tmpl", sc.Name + "_test.yaml", sc.Template == tmplMinimal},
		{"nautilus_demo.yaml.tmpl", "nautilus.yaml", sc.Demo()},
		{"acceptance_demo_test.yaml.tmpl", sc.Name + "_test.yaml", sc.Demo()},
		{"demo_program.fbd.tmpl", "program.fbd", sc.Demo()},
		{"demo_sim.st.tmpl", "sim.st", sc.Demo()},
		{"demo_interlocks.ld.tmpl", "interlocks.ld", sc.Demo()},
		{"demo_blocks.st.tmpl", "blocks.st", sc.Demo()},

		// The blank program, in the language that was asked for.
		{"program_blank.st.tmpl", "program.st", sc.Blank() && sc.Language == "st"},
		{"program_blank.fbd.tmpl", "program.fbd", sc.Blank() && sc.Language == "fbd"},
		{"program_blank.ld.tmpl", "program.ld", sc.Blank() && sc.Language == "ld"},
		{"program_blank.sfc.tmpl", "program.sfc", sc.Blank() && sc.Language == "sfc"},

		// Deploy scaffolding — commit-to-running-controller for the
		// manifest tier: the Dockerfile wraps the binary `naut build`
		// emits, the k8s manifests carry the RBAC the retain store and
		// elector need, and the workflow pushes an image on every main.
		{"Dockerfile.tmpl", "Dockerfile", sc.Deploy && sc.NoGo()},
		{"deploy_k8s.yaml.tmpl", "deploy/k8s.yaml", sc.Deploy && sc.NoGo()},
		{"deploy.yml.tmpl", ".github/workflows/deploy.yml", sc.Deploy && sc.NoGo()},
		// The SSH flavour (#721): a tag runs naut deploy update on a runner
		// that reaches the box. Its own file, so both can be chosen.
		{"deploy_ssh.yml.tmpl", ".github/workflows/deploy-ssh.yml", sc.DeploySSH && sc.NoGo()},

		// Guidance for AI coding agents (Codex, Claude Code, Cursor, …):
		// how to structure LD/FBD/SFC text so the computed diagrams read
		// well, and how to check the work. It describes a manifest project,
		// so the Go templates leave it out. CLAUDE.md only imports it.
		// They are written after the loop, through agentsWrite (agents.go),
		// so the project gets the marked block naut agents refreshes.

		{"gitignore.tmpl", ".gitignore", true},
		{"README.md.tmpl", "README.md", !sc.NoGo()},
		{"README_nogo.md.tmpl", "README.md", sc.NoGo()},
		{"ci.yml.tmpl", ".github/workflows/ci.yml", sc.CI},
		{"extensions.json.tmpl", ".vscode/extensions.json", sc.VSCode},
		{"settings.json.tmpl", ".vscode/settings.json", sc.VSCode},
	}

	for _, f := range files {
		if !f.on {
			continue
		}
		raw, err := templates.ReadFile("templates/" + f.src)
		if err != nil {
			return err
		}
		tmpl, err := template.New(f.src).Parse(string(raw))
		if err != nil {
			return err
		}
		dst := filepath.Join(sc.Dir, f.dst)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		out, err := os.Create(dst)
		if err != nil {
			return err
		}
		if err := tmpl.Execute(out, sc); err != nil {
			out.Close()
			return err
		}
		if err := out.Close(); err != nil {
			return err
		}
	}

	if sc.NoGo() {
		if _, err := agentsWrite(sc.Dir, agentsRefuse); err != nil {
			return err
		}
	}

	if sc.Git {
		// Best-effort: a missing git binary shouldn't fail the scaffold.
		if err := vcs.Init(sc.Dir); err != nil {
			fmt.Fprintln(os.Stderr, "naut new: git init skipped:", err)
		}
	}
	return nil
}

// pascalCase turns "water-plant" into "WaterPlant" for the PROGRAM name.
func pascalCase(s string) string {
	parts := identRE.Split(s, -1)
	var b strings.Builder
	for _, p := range parts {
		if p == "" {
			continue
		}
		b.WriteString(strings.ToUpper(p[:1]))
		b.WriteString(p[1:])
	}
	if b.Len() == 0 {
		return "Main"
	}
	out := b.String()
	if out[0] >= '0' && out[0] <= '9' {
		out = "P" + out
	}
	return out
}
