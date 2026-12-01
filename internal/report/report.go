package report

import (
	"fmt"
	"regexp"
	"strings"
)

// Report is everything a problem report may carry, as gathered. It is
// never shown or sent as it is: Scrubbed turns it into a Safe, the only
// type with Markdown. Adding a field means adding it to Scrubbed (as an
// allowed value or scrubbed text) and to the allowlist in report_test.go;
// the tests fail until both are done.
type Report struct {
	Naut      string // naut's version
	Go        string // the Go it was built with
	OS        string // GOOS
	Arch      string // GOARCH
	OSRelease string // os-release ID and VERSION_ID, e.g. "ubuntu 24.04"
	Extension string // the VS Code extension's version, when it made the report
	VSCode    string // VS Code's version, likewise
	Command   Command
	Check     *CheckSummary
	Refusals  []Refusal
	Errors    []string // recent error lines
}

// Command is the command that failed: its verb and the NAMES of the flags
// it was given, never their values or its arguments.
type Command struct {
	Verb  []string // e.g. ["siemens", "deploy"]
	Flags []string // e.g. ["--target", "-m"]
}

// CheckSummary is `naut check` at report time.
type CheckSummary struct {
	Errors, Warnings, Infos int
	Diagnostics             []Diagnostic
}

// Diagnostic is one `naut check` finding.
type Diagnostic struct {
	Rule     string // the rule's code, or "uncoded"
	Severity string // error, warning, info
	FileKind string // .st, .ld, nautilus.yaml, … (never the file's name)
	Line     int
	Message  string
}

// Refusal counts the audit journal's refusals of one kind.
type Refusal struct {
	Action string // tag.write, force.set, …
	Result string // refused, error
	Class  string // the refusal's class (auth, gate, …)
	Count  int
}

// MaxErrors and MaxDiagnostics bound what a report lists.
const (
	MaxErrors      = 20
	MaxDiagnostics = 50
)

var (
	// A release (v0.23.1, 1.95.3), a pre-release (-rc.1), a git describe
	// suffix (-3-gabc1234), a Go pseudo-version's (-0.20261201180710-
	// 514dfc2b429c, a source build) or the playground's build id;
	// never any other suffix, which could be a name.
	reVersion  = regexp.MustCompile(`^(?:v?[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,4}(?:-(?:rc|beta|alpha|pre)\.?[0-9]{1,3})?(?:-[0-9]{1,5}-g[0-9a-f]{7,12})?(?:-0\.[0-9]{14}-[0-9a-f]{12})?(?:-[0-9a-f]{12})?(?:\+dirty)?|dev)$`)
	reGoVer    = regexp.MustCompile(`^go[0-9]\.[0-9]{1,2}(?:\.[0-9]{1,2})?(?:rc[0-9]|beta[0-9])?$`)
	arches     = map[string]bool{"amd64": true, "arm64": true, "arm": true, "386": true, "riscv64": true, "ppc64le": true, "ppc64": true, "s390x": true, "wasm": true, "loong64": true, "mips": true, "mipsle": true, "mips64": true, "mips64le": true}
	reVerb     = regexp.MustCompile(`^[a-z][a-z0-9-]{0,23}$`)
	reFlag     = regexp.MustCompile(`^--?[a-z][a-z0-9-]{0,31}$`)
	reRule     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9/._-]{0,47}$`)
	reAction   = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,47}$`)
	severities = map[string]bool{"error": true, "warning": true, "info": true}
	fileKinds  = map[string]bool{
		".st": true, ".ld": true, ".fbd": true, ".sfc": true, ".il": true,
		".yaml": true, ".yml": true, ".json": true, ".csv": true, ".l5x": true, ".scl": true,
		".mimic.json": true, ".scene.json": true, ".kind.json": true, ".component.json": true,
		"nautilus.yaml": true, "plant.yaml": true, "devices.yaml": true, "other": true,
	}
	// os-release IDs a report names; any other distribution is "other".
	distros = map[string]bool{
		"ubuntu": true, "debian": true, "raspbian": true, "fedora": true, "rhel": true, "centos": true, "rocky": true,
		"almalinux": true, "ol": true, "amzn": true, "alpine": true, "arch": true, "manjaro": true, "nixos": true,
		"opensuse-leap": true, "opensuse-tumbleweed": true, "sles": true, "linuxmint": true, "pop": true, "gentoo": true,
		"void": true, "poky": true, "buildroot": true, "macos": true, "windows": true,
	}
	reDistroVer = regexp.MustCompile(`^[0-9][0-9.]{0,15}$`)
	goos        = map[string]bool{"linux": true, "darwin": true, "windows": true, "freebsd": true, "openbsd": true, "netbsd": true, "js": true, "wasip1": true}
)

func keep(re *regexp.Regexp, v string) string {
	if re.MatchString(v) {
		return v
	}
	return "unknown"
}

func oneOf(set map[string]bool, v, other string) string {
	if set[v] {
		return v
	}
	return other
}

// Safe is a scrubbed report: the only form one is shown or sent in.
type Safe struct{ r Report }

// Report is a copy of the scrubbed fields (for the issue URL's version and
// platform fields).
func (x Safe) Report() Report { return x.r }

// Scrubbed is r with every string either an allowed value or text that
// has been through s.
func (r Report) Scrubbed(s *Scrubber) Safe {
	out := Report{
		Naut:      keep(reVersion, r.Naut),
		Go:        keep(reGoVer, r.Go),
		OS:        oneOf(goos, r.OS, "unknown"),
		Arch:      oneOf(arches, r.Arch, "unknown"),
		OSRelease: osRelease(r.OSRelease),
		Extension: keep(reVersion, r.Extension),
		VSCode:    keep(reVersion, r.VSCode),
	}
	if r.Extension == "" {
		out.Extension = ""
	}
	if r.VSCode == "" {
		out.VSCode = ""
	}
	for _, v := range r.Command.Verb {
		if len(out.Command.Verb) < 3 && reVerb.MatchString(v) && s.known(v) {
			out.Command.Verb = append(out.Command.Verb, v)
		}
	}
	for _, f := range r.Command.Flags {
		if len(out.Command.Flags) < 16 && reFlag.MatchString(f) && s.known(f) {
			out.Command.Flags = append(out.Command.Flags, f)
		}
	}
	if r.Check != nil {
		c := &CheckSummary{Errors: r.Check.Errors, Warnings: r.Check.Warnings, Infos: r.Check.Infos}
		for i, d := range r.Check.Diagnostics {
			if i == MaxDiagnostics {
				break
			}
			rule := d.Rule
			if !reRule.MatchString(rule) || !s.known(rule) {
				rule = "uncoded"
			}
			c.Diagnostics = append(c.Diagnostics, Diagnostic{
				Rule:     rule,
				Severity: oneOf(severities, d.Severity, "info"),
				FileKind: oneOf(fileKinds, d.FileKind, "other"),
				Line:     d.Line,
				Message:  s.Text(d.Message),
			})
		}
		out.Check = c
	}
	for _, f := range r.Refusals {
		out.Refusals = append(out.Refusals, Refusal{
			Action: s.knownOr(keep(reAction, f.Action), "unknown"),
			Result: oneOf(map[string]bool{"refused": true, "error": true, "ok": true, "unknown": true}, f.Result, "unknown"),
			Class:  s.knownOr(keep(reAction, f.Class), "unknown"),
			Count:  f.Count,
		})
	}
	for i, e := range r.Errors {
		if i == MaxErrors {
			break
		}
		if t := s.Text(e); t != "" {
			out.Errors = append(out.Errors, t)
		}
	}
	return Safe{out}
}

// Markdown is the report as a person reads it and as an issue body carries
// it.
func (x Safe) Markdown() string {
	r := x.r
	var b strings.Builder
	b.WriteString("## nautilus problem report\n\n")
	b.WriteString("Made by `naut report`. Project, tag, user, host and address names are replaced with placeholders such as `<tag1>` before anything is shown.\n\n")
	fmt.Fprintf(&b, "| | |\n|---|---|\n| naut | %s |\n| Go | %s |\n| Platform | %s/%s |\n", cell(r.Naut), cell(r.Go), cell(r.OS), cell(r.Arch))
	if r.OSRelease != "" {
		fmt.Fprintf(&b, "| OS | %s |\n", cell(r.OSRelease))
	}
	if r.Extension != "" || r.VSCode != "" {
		fmt.Fprintf(&b, "| VS Code extension | %s (VS Code %s) |\n", cell(r.Extension), cell(r.VSCode))
	}
	if len(r.Command.Verb) > 0 {
		fmt.Fprintf(&b, "| Command | `naut %s` %s |\n", strings.Join(r.Command.Verb, " "), cell(strings.Join(r.Command.Flags, " ")))
	}
	if c := r.Check; c != nil {
		fmt.Fprintf(&b, "\n### naut check\n\n%d error(s), %d warning(s), %d info.\n", c.Errors, c.Warnings, c.Infos)
		if len(c.Diagnostics) > 0 {
			b.WriteString("\n| Severity | Rule | File kind | Line | Message |\n|---|---|---|---|---|\n")
			for _, d := range c.Diagnostics {
				fmt.Fprintf(&b, "| %s | %s | %s | %d | %s |\n", d.Severity, cell(d.Rule), cell(d.FileKind), d.Line, cell(d.Message))
			}
		}
	}
	if len(r.Refusals) > 0 {
		b.WriteString("\n### Refusals (audit journal, counts only)\n\n| Action | Result | Class | Count |\n|---|---|---|---|\n")
		for _, f := range r.Refusals {
			fmt.Fprintf(&b, "| %s | %s | %s | %d |\n", cell(f.Action), cell(f.Result), cell(f.Class), f.Count)
		}
	}
	if len(r.Errors) > 0 {
		b.WriteString("\n### Recent errors\n\n```\n")
		// Scrubber.Text never leaves three backticks in a row (paired ones are
		// quoted text), so a line cannot close the fence.
		for _, e := range r.Errors {
			b.WriteString(e)
			b.WriteByte('\n')
		}
		b.WriteString("```\n")
	}
	return b.String()
}

// cell keeps a value from breaking its table row or being read as markup
// on GitHub: a placeholder (<tag1>) would otherwise vanish as an unknown
// HTML tag, a comment could hide the rest, an @name would notify someone
// and [x](y) would be a link.
var cellEscape = strings.NewReplacer(
	"|", "¦", "\n", " ", "\\", "\\\\",
	"&", "&amp;", "<", "&lt;", ">", "&gt;",
	"@", "@\u200b", "[", "\\[", "]", "\\]", "`", "'",
)

func cell(s string) string { return cellEscape.Replace(s) }

// osRelease keeps a known distribution's id and a version number, nothing
// else: a custom image's name could be a client's.
func osRelease(v string) string {
	if v == "" {
		return ""
	}
	id, ver, _ := strings.Cut(strings.TrimSpace(v), " ")
	id = oneOf(distros, strings.ToLower(id), "other")
	if reDistroVer.MatchString(ver) {
		return id + " " + ver
	}
	return id
}

// rePlaced finds what Scrubber.Text put in place of something, as Markdown
// carries it: a placeholder escaped in a table cell (&lt;tag1&gt;), one
// raw in the errors block (<tag1>), or quoted text ("…").
var rePlaced = regexp.MustCompile(`&lt;([a-z]{1,12}[0-9]*)&gt;|<([a-z]{1,12}[0-9]*)>|"…"`)

// Preview is Markdown for a person to read before sending it: every span
// the scrubber replaced is passed through mark (a terminal shows it in
// reverse video), so nothing replaced reads as the person's own text. A
// placeholder is given to mark as it reads, <tag1>, never escaped.
func (x Safe) Preview(mark func(string) string) string {
	return rePlaced.ReplaceAllStringFunc(x.Markdown(), func(m string) string {
		sub := rePlaced.FindStringSubmatch(m)
		switch {
		case sub[1] != "":
			return mark("<" + sub[1] + ">")
		case sub[2] != "":
			return mark("<" + sub[2] + ">")
		}
		return mark(m)
	})
}
