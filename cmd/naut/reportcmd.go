package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"sort"
	"strings"
	"time"

	"github.com/joyautomation/nautilus/audit"
	"github.com/joyautomation/nautilus/internal/lsp"
	"github.com/joyautomation/nautilus/internal/project"
	problem "github.com/joyautomation/nautilus/internal/report"
	"golang.org/x/term"
)

// naut report (#1600 R2): a problem report a person reads and then sends.
// It gathers versions, the platform, `naut check` on the project, the
// audit journal's refusal counts and error lines piped in; takes out
// everything the project, the machine and its user are called
// (internal/report does the scrubbing; this file hands it the names);
// shows the result with every replaced span marked; writes it to a file;
// and prints both ways to send it. It never sends anything itself and
// makes no network connection: --open and --mailto hand a link to the
// person's own browser or mail program.

const reportUsage = `naut report: a problem report you read, then send

  naut report [flags] [the command that failed]

It runs naut check on the project, counts the audit journal's refusals
(last 7 days, counts only), reads error lines you pipe in, and replaces
every name it can find (project, tag, user, host, address) with a
placeholder such as <tag1>. It shows the report, every replacement marked, writes it to
nautilus-report-<date>.md, and prints two ways to send it: a GitHub issue
(public) or an e-mail (private). It sends nothing itself.

Examples:
  naut report
  naut siemens deploy 2>&1 | naut report siemens deploy
  naut report --stdin-errors < errors.txt

Flags:
`

// reportHeader starts every report file (Safe.Markdown).
const reportHeader = "## nautilus problem report\n"

// supportEmail is where a private report goes.
const supportEmail = "contact@joyautomation.com"

// issueBase is the problem-report issue form (it applies the bug and
// user-report labels itself: a URL's labels= is ignored for people who
// cannot triage).
const issueBase = "https://github.com/joyautomation/nautilus/issues/new"

// maxIssueURL bounds the prefilled issue link, encoded (GitHub refuses
// about 8 KB); the file carries the rest.
const maxIssueURL = 6000

// reportEnv is what naut report reads from the machine, so a test can
// give it a canary machine.
type reportEnv struct {
	hostname  func() (string, error)
	user      func() []string // the OS user's names: login, full name, home folder
	cwd       func() (string, error)
	now       func() time.Time
	osRelease func() string
	check     func(dir, manifest string) (out string, code int, err error)
	open      func(link string) error
	stdinData func(in io.Reader) bool // whether to read error lines from in without --stdin-errors
	warn      func(string)
	stdoutTTY bool
}

func runReport(args []string) int {
	env := reportEnv{
		hostname:  os.Hostname,
		user:      osUserNames,
		cwd:       os.Getwd,
		now:       time.Now,
		osRelease: hostOSRelease,
		check:     checkForReport,
		open:      openInBrowser,
		stdinData: stdinIsData,
		warn:      func(m string) { fmt.Fprintln(os.Stderr, m) },
		stdoutTTY: term.IsTerminal(int(os.Stdout.Fd())),
	}
	return reportMain(args, env, os.Stdin, os.Stdout, os.Stderr)
}

func reportMain(args []string, env reportEnv, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("naut report", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(stderr, reportUsage)
		fs.PrintDefaults()
	}
	dir := fs.String("project", ".", "the project directory")
	manifest := fs.String("m", "", manifestFlagUsage)
	out := fs.String("out", "", "the file to write (default nautilus-report-<date>.md in this directory)")
	stdinErrors := fs.Bool("stdin-errors", false, "read error lines from standard input (done anyway when it is a file or a pipe)")
	openIssue := fs.Bool("open", false, "open the prefilled GitHub issue (public) in your browser")
	mailto := fs.Bool("mailto", false, "start an e-mail to "+supportEmail+" (private) in your mail program")
	extVersion := fs.String("extension-version", "", "the VS Code extension's version (set by the extension)")
	codeVersion := fs.String("vscode-version", "", "VS Code's version (set by the extension)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *openIssue && *mailto {
		fmt.Fprintln(stderr, "naut report: --open and --mailto each pick one way to send it: give one")
		return 2
	}

	r := problem.Report{
		Naut:      lsp.Version,
		Go:        goruntime.Version(),
		OS:        goruntime.GOOS,
		Arch:      goruntime.GOARCH,
		OSRelease: env.osRelease(),
		Extension: *extVersion,
		VSCode:    *codeVersion,
	}
	var rest []string
	r.Command, rest = failedCommand(fs.Args())

	names := reportNames(*dir, *manifest, env)
	for _, a := range rest {
		names = append(names, problem.Name{Kind: "arg", Text: a})
	}
	s := problem.NewScrubber(names)

	if text, code, err := env.check(*dir, *manifest); err != nil {
		r.Errors = append(r.Errors, "naut check could not run: "+err.Error())
	} else {
		r.Check = parseCheck(text, code != 0)
		if code == 2 && len(r.Check.Diagnostics) == 0 {
			r.Check = nil
		}
	}
	r.Refusals = auditRefusals(*dir, *manifest, env.now())
	if *stdinErrors || env.stdinData(stdin) {
		r.Errors = append(r.Errors, lastLines(stdin, problem.MaxErrors-len(r.Errors))...)
	}

	safe := r.Scrubbed(s)

	mark := func(p string) string { return p }
	if env.stdoutTTY {
		mark = func(p string) string { return "\x1b[7m" + p + "\x1b[0m" }
	}
	fmt.Fprint(stdout, safe.Preview(mark))
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, "Every <…> and \"…\" above replaced a name, address, path or quoted text from this machine or project. Read the report before you send it: the scrubbing is careful, not perfect.")

	file := *out
	if file == "" {
		file = "nautilus-report-" + env.now().Format("2006-01-02") + ".md"
	}
	// Never over a file of the person's: only over an earlier report.
	if old, err := os.ReadFile(file); err == nil && !strings.HasPrefix(string(old), reportHeader) {
		fmt.Fprintf(stderr, "naut report: %s exists and is not a problem report: give --out a new file\n", file)
		return 1
	}
	if err := os.WriteFile(file, []byte(safe.Markdown()), 0o644); err != nil {
		fmt.Fprintln(stderr, "naut report:", err)
		return 1
	}
	// The links name the file only when it has our name: a path or a
	// name of the person's own could say where it was made.
	attach := "the report file"
	if base := filepath.Base(file); reportFileName.MatchString(base) {
		attach = base
	}
	issue := issueURL(safe, attach)
	mail := mailtoURL(safe, attach)

	fmt.Fprintf(stdout, "\nWrote %s. Send it one of two ways:\n", file)
	fmt.Fprintf(stdout, "  GitHub issue (PUBLIC: anyone can read it; attach %s for the rest):\n    %s\n", attach, issue)
	fmt.Fprintf(stdout, "  E-mail (private): %s, with %s attached.\n", supportEmail, attach)
	switch {
	case *openIssue:
		if err := env.open(issue); err != nil {
			fmt.Fprintf(stderr, "naut report: could not open a browser (%v): open the issue link above yourself\n", err)
			return 1
		}
	case *mailto:
		if err := env.open(mail); err != nil {
			fmt.Fprintf(stderr, "naut report: could not start a mail program (%v): write to %s yourself\n", err, supportEmail)
			return 1
		}
	default:
		fmt.Fprintln(stdout, "naut report --open opens the issue form; --mailto starts the e-mail.")
	}
	return 0
}

// failedCommand is the command a report is about, as given after the
// report's own flags (`naut report siemens deploy --target x`): its verbs
// (naut's own command words, leading) and its flags' names. Everything
// else it was given, an argument or a flag's value, is returned as rest:
// it may be a project, a host or a file, and is declared to the scrubber
// so an error line that repeats it is scrubbed too.
func failedCommand(args []string) (c problem.Command, rest []string) {
	if len(args) > 0 && (args[0] == "naut" || strings.HasSuffix(args[0], "/naut")) {
		args = args[1:]
	}
	verbs := true
	for _, a := range args {
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			verbs = false
			if a == "--" {
				continue
			}
			name, value, ok := strings.Cut(a, "=")
			c.Flags = append(c.Flags, name)
			if ok {
				rest = append(rest, value)
			}
			continue
		}
		if verbs && (len(c.Verb) == 0 && nautCommands[a] || len(c.Verb) > 0 && (nautCommands[a] || nautSubcommands[a])) {
			c.Verb = append(c.Verb, a)
			continue
		}
		verbs = false
		rest = append(rest, a)
	}
	return c, rest
}

// nautCommands are naut's commands (main's switch); nautSubcommands the
// words its commands take after them. A report keeps only these as the
// failed command's verbs: any other word is an argument.
var (
	nautCommands = wordSet(`lsp check docs run build deploy hmi test new agents eip logix siemens sparkplug modbus opcua
		devices iolink optommp plcnext profinet snmp redfish prometheus tags scene notes checkout io camera alarms codesys
		pull params compose historian witness redundancy audit users auth fbd ld sfc diagram version help report equipment`)
	nautSubcommands = wordSet(`add backup browse cert certs clear-duplicate commission contacts convert diag diff
		disable download drift edit emulate enable escalation export failback failover force generate get grant
		graph gsdml import import-csv info init install instances lint list live migrate model normalize oncall passwd
		pg-schema probe profiles push read recommission release release-hold render reset restore revoke rm
		rollback secrets serve set show signout status switchover token trust uninstall unpin up update verify
		vouch write tasks`)
)

func wordSet(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

// checkForReport runs `naut check` in this process, its output captured.
// A check that panics is part of the report, not the end of it.
func checkForReport(dir, manifest string) (out string, code int, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("naut check stopped: %v", p)
		}
	}()
	var extra []string
	if manifest != "" {
		extra = []string{"-m", manifest}
	}
	return runCheckCaptured(dir, extra...)
}

// parseCheck reads `naut check`'s lines into a summary. Its lines are
// "file:line:col: severity: message [rule]", or shorter ("file: message").
// A line without a severity is an error when check failed and info when
// it passed; check's own summaries ("14 alarm definitions") are info
// either way. An indented line continues the one before. A line of
// any other shape is kept too, as info of kind "other": nothing check
// says is dropped unseen (the scrubber still takes its names out).
func parseCheck(out string, failed bool) *problem.CheckSummary {
	c := &problem.CheckSummary{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r ")
		if line == "" || (strings.HasPrefix(line, "naut check: ") && strings.Contains(line, " file(s)")) {
			continue
		}
		// A wrapped line (a YAML error's second line) belongs to the one
		// before.
		if (line[0] == ' ' || line[0] == '\t') && len(c.Diagnostics) > 0 {
			d := &c.Diagnostics[len(c.Diagnostics)-1]
			d.Message += " " + strings.TrimSpace(line)
			continue
		}
		d := problem.Diagnostic{Rule: "uncoded", Severity: "info", FileKind: "other", Message: line}
		// "naut check: <error>": check's own refusal, on stderr.
		if rest, ok := strings.CutPrefix(line, "naut check: "); ok {
			line, d.Message = rest, rest
			if failed {
				d.Severity = "error"
			}
		}
		if m := reCheckLine.FindStringSubmatch(line); m != nil {
			d.FileKind = fileKind(m[1])
			fmt.Sscan(m[2], &d.Line)
			msg := m[3]
			if failed && !reCheckSummary.MatchString(msg) {
				d.Severity = "error"
			}
			if sm := reCheckSeverity.FindStringSubmatch(msg); sm != nil {
				d.Severity = map[string]string{"error": "error", "warning": "warning", "info": "info", "hint": "info"}[sm[1]]
				msg = msg[len(sm[0]):]
			}
			if rm := reCheckRule.FindStringSubmatch(msg); rm != nil {
				d.Rule = rm[1]
				msg = strings.TrimSuffix(msg, rm[0])
			}
			d.Message = msg
		}
		switch d.Severity {
		case "error":
			c.Errors++
		case "warning":
			c.Warnings++
		default:
			c.Infos++
		}
		c.Diagnostics = append(c.Diagnostics, d)
	}
	return c
}

var (
	// A file (with an extension), an optional line and column, then the
	// message. Lazy: a Windows drive's colon is not the end of the file.
	reCheckLine     = regexp.MustCompile(`^(.+?\.[A-Za-z0-9]+)(?::(\d+))?(?::\d+)?: (.*)$`)
	reCheckSeverity = regexp.MustCompile(`^(?:(?:logix|siemens) target: )?(error|warning|info|hint): `)
	// check's own summaries ("14 alarm definitions", "scene x: 9 nodes,
	// 8 pipes", "hmi: … builds"): info, whether or not check failed.
	reCheckSummary = regexp.MustCompile(`^(?:\d+ [a-z][a-z -]*$|(?:scene|screen) .*: \d+ \w+, \d+ \w+$|hmi: )`)
	reCheckRule    = regexp.MustCompile(` \[([A-Za-z][A-Za-z0-9/._-]*)\]$`)
	reportFileName = regexp.MustCompile(`^nautilus-report-[0-9-]+\.md$`)
)

// fileKind is a file's kind, never its name.
func fileKind(path string) string {
	base := strings.ToLower(filepath.Base(path))
	switch base {
	case "nautilus.yaml", "plant.yaml", "devices.yaml":
		return base
	}
	for _, k := range []string{".mimic.json", ".scene.json", ".kind.json", ".component.json"} {
		if strings.HasSuffix(base, k) {
			return k
		}
	}
	return filepath.Ext(base)
}

// auditRefusals counts the audit journal's refusals and errors of the
// last 7 days, by action, result and class: counts only, never who, what
// or from where. It reads the journal only inside the project directory;
// one kept elsewhere is simply absent.
func auditRefusals(dir, manifest string, now time.Time) []problem.Refusal {
	journal := "audit"
	if m, err := project.ReadManifest(os.DirFS(dir), manifest); err == nil && m.Audit != nil && m.Audit.Path != "" {
		journal = m.Audit.Path
	}
	if !filepath.IsLocal(journal) {
		return nil
	}
	type key struct{ action, result, class string }
	counts := map[key]int{}
	_ = audit.Scan(filepath.Join(dir, journal), now.Add(-7*24*time.Hour), func(e audit.Entry) bool {
		if e.Result == audit.ResultOK {
			return true
		}
		class, _ := e.Detail["class"].(string)
		counts[key{e.Action, e.Result, class}]++
		return true
	})
	var out []problem.Refusal
	for k, n := range counts {
		out = append(out, problem.Refusal{Action: k.action, Result: k.result, Class: k.class, Count: n})
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		return a.Action+"\x00"+a.Result+"\x00"+a.Class < b.Action+"\x00"+b.Result+"\x00"+b.Class
	})
	return out
}

// lastLines is the last n non-empty lines of in, however long it is: the
// end of a failing command's output is where its error is. A very long
// line keeps its first maxLine bytes (the scrubber keeps 200).
func lastLines(in io.Reader, n int) []string {
	if n <= 0 {
		return nil
	}
	const maxLine = 4096
	ring := make([]string, 0, n)
	br := bufio.NewReaderSize(in, 64*1024)
	var cur []byte
	flush := func() {
		if l := strings.TrimSpace(string(cur)); l != "" {
			if len(ring) == n {
				ring = append(ring[:0], ring[1:]...)
			}
			ring = append(ring, l)
		}
		cur = cur[:0]
	}
	for {
		part, isPrefix, err := br.ReadLine()
		if len(cur) < maxLine {
			cur = append(cur, part[:min(len(part), maxLine-len(cur))]...)
		}
		if err != nil {
			flush()
			break
		}
		if !isPrefix {
			flush()
		}
	}
	return ring
}

// stdinIsData says standard input is a file or a pipe (`naut report <
// err.txt`, `naut x 2>&1 | naut report`), not a terminal a person would
// have to type into.
func stdinIsData(in io.Reader) bool {
	f, ok := in.(*os.File)
	if !ok {
		return false
	}
	st, err := f.Stat()
	if err != nil {
		return false
	}
	return st.Mode()&(os.ModeNamedPipe) != 0 || st.Mode().IsRegular()
}

// issueURL is the problem-report form with the report's versions, its
// platform and as much of its Markdown as fits. Every value comes from
// the scrubbed report.
func issueURL(safe problem.Safe, attach string) string {
	r := safe.Report()
	q := url.Values{}
	q.Set("template", "problem_report.yml")
	title := "Problem report"
	if len(r.Command.Verb) > 0 {
		title += ": naut " + strings.Join(r.Command.Verb, " ")
	}
	q.Set("title", title)
	version := "nautilus " + r.Naut + " (" + r.Go + ")"
	if r.Extension != "" {
		version += ", VS Code extension " + r.Extension
	}
	q.Set("version", version)
	platform := r.OS + "/" + r.Arch
	if r.OSRelease != "" {
		platform += ", " + r.OSRelease
	}
	q.Set("platform", platform)
	md := safe.Markdown()
	q.Set("report", md)
	if u := issueBase + "?" + q.Encode(); len(u) <= maxIssueURL {
		return u
	}
	// Too long: whole lines from the top, then a note to attach the file.
	lines := strings.Split(md, "\n")
	for n := len(lines) - 1; n > 0; n-- {
		cut := strings.Join(lines[:n], "\n")
		if strings.Count(cut, "```")%2 == 1 {
			cut += "\n```"
		}
		cut += "\n\n_The report is cut short here: the rest is in " + attach + ", attached below._\n"
		q.Set("report", cut)
		if u := issueBase + "?" + q.Encode(); len(u) <= maxIssueURL {
			return u
		}
	}
	q.Del("report")
	return issueBase + "?" + q.Encode()
}

// mailtoURL is a short e-mail to support: the versions, and the file to
// attach (a mailto link carries about 2 KB, and no attachment).
func mailtoURL(safe problem.Safe, attach string) string {
	r := safe.Report()
	body := fmt.Sprintf("nautilus %s, %s/%s\n\nPlease attach %s (written by naut report) to this e-mail.\n\nWhat happened:\n\n", r.Naut, r.OS, r.Arch, attach)
	enc := func(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }
	return "mailto:" + supportEmail + "?subject=" + enc("nautilus problem report") + "&body=" + enc(body)
}

// openInBrowser hands link to the desktop's opener: a browser for an
// https link, the mail program for a mailto one.
func openInBrowser(link string) error {
	var cmd *exec.Cmd
	switch goruntime.GOOS {
	case "darwin":
		cmd = exec.Command("open", link)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", link)
	default:
		cmd = exec.Command("xdg-open", link)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

// osUserNames is what the OS calls the person running naut: login, full
// name, home folder.
func osUserNames() []string {
	var out []string
	if u, err := user.Current(); err == nil {
		out = append(out, u.Username, u.Name, filepath.Base(u.HomeDir))
	}
	for _, k := range []string{"USER", "USERNAME", "LOGNAME"} {
		if v := os.Getenv(k); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// hostOSRelease is the distribution's id and version from os-release
// (internal/report keeps a known id and a version number, nothing else).
func hostOSRelease() string {
	switch goruntime.GOOS {
	case "darwin":
		return "macos"
	case "windows":
		return "windows"
	}
	data, err := os.ReadFile("/etc/os-release")
	if err != nil {
		data, err = os.ReadFile("/usr/lib/os-release")
		if err != nil {
			return ""
		}
	}
	var id, ver string
	for _, l := range strings.Split(string(data), "\n") {
		k, v, ok := strings.Cut(l, "=")
		if !ok {
			continue
		}
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		switch k {
		case "ID":
			id = v
		case "VERSION_ID":
			ver = v
		}
	}
	return strings.TrimSpace(id + " " + ver)
}
