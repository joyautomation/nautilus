package main

// `naut siemens import` and `naut siemens tags`: the commissioning side of
// the type: siemens driver (#1500 PR4), shaped like `naut opcua import |
// tags`. import browses a CPU over its PLC Web API (PlcProgram.Browse
// only: it reads, it never writes) and writes siemens_manifest.yaml plus
// the tag file; tags re-derives the tag file from a committed manifest,
// with no CPU.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	iofs "io/fs"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/internal/tagfile"
	"github.com/joyautomation/nautilus/lang/st"
	slive "github.com/joyautomation/nautilus/siemens/live"
	"github.com/joyautomation/nautilus/siemens/webapi"
)

const siemensImportUsage = `naut siemens import — a CPU's variables as tag bindings for the siemens driver

Usage:
  naut siemens import [--host <cpu>] [--root <DB>]... [--all-dbs] [flags]

Browses the CPU over its PLC Web API and writes siemens_manifest.yaml and
tags/siemens.yaml. It only reads: nothing it does writes to the CPU.
Byte-identical on re-run against an unchanged CPU.

What is imported: the PLC tag-table tags, and the data blocks you name.
The CPU does not say which data blocks are an FB's instance data, so none
is imported unless named; the summary lists every data block with its
number and member count, and the command to import it. Arrays and types
the driver does not read (STRING, WSTRING, CHAR, …) are listed as
skipped; a structured type the CPU lists with members (a DTL, an IEC
timer) is imported member by member.

Connection (each defaults to the project's type: siemens driver: the one
whose host: is --host, else the only one):
  --host         CPU address (driver host:)
  --user         Web server user (driver username:)
  --cert-sha256  The CPU certificate's SHA-256 (driver cert-sha256:; get it
                 with naut siemens cert --host <cpu>)
  --timeout      Each request's timeout (default 10s)
The password is never a flag: the driver's own route (password-env:,
password-file:, else NAUTILUS_SIEMENS_WEB_PASSWORD_<USER> or its _FILE),
else NAUTILUS_SIEMENS_PASSWORD (or _FILE).

Scope:
  --root       A data block to import, by name; repeatable. A named block
               that refuses to browse fails the import.
  --all-dbs    Import every data block; one that refuses is skipped and
               listed.
  --tags       Comma-separated globs on the generated tag names to keep
  --prefix     Prepended to every tag name

Names: the variable's path from the top, joined with "_" ("Tank"."Level"
is Tank_Level; a tag-table tag keeps its name), reduced to an identifier.
Narrowing with --root or --tags never renames a tag. Two variables that
would share a name fail the import (leave one out with --tags).

Output:
  --name       Driver name; its companions <name>__Online and <name>__Run
               go into the tag file (default: the project's driver, else
               siemens)
  --out        Project directory (default ".")
  --tags-out   Tag file, relative to --out (default tags/siemens.yaml)
  --tags-skip  Comma-separated globs to leave OUT of the tag file, for tags
               the project declares by hand

  naut siemens tags [-o tags/siemens.yaml] [--name <driver>] [--skip globs] <siemens_manifest.yaml>
        Re-derive the tag file from a committed manifest, no CPU needed.
`

const siemensManifestFile = "siemens_manifest.yaml"

type siemensImportFlags struct {
	host, user, pin, name, outDir, tagsOut string
	tags, tagsSkip, prefix                 string
	roots                                  dbList
	allDBs                                 bool
	timeout                                time.Duration
}

// dbList is the repeatable --root flag: one data block name each, taken
// whole (a name may hold a comma).
type dbList []string

func (s *dbList) String() string     { return strings.Join(*s, ",") }
func (s *dbList) Set(v string) error { *s = append(*s, strings.TrimSpace(v)); return nil }

func runSiemensImport(args []string) int {
	fs := flag.NewFlagSet("siemens import", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, siemensImportUsage) }
	var f siemensImportFlags
	fs.StringVar(&f.host, "host", "", "CPU address")
	fs.StringVar(&f.user, "user", "", "web server user")
	fs.StringVar(&f.pin, "cert-sha256", "", "CPU certificate SHA-256")
	fs.DurationVar(&f.timeout, "timeout", 10*time.Second, "each request's timeout")
	fs.Var(&f.roots, "root", "a data block to import (repeatable)")
	fs.BoolVar(&f.allDBs, "all-dbs", false, "import every data block")
	fs.StringVar(&f.tags, "tags", "", "comma-separated globs selecting generated tags")
	fs.StringVar(&f.prefix, "prefix", "", "prepended to every tag name")
	fs.StringVar(&f.name, "name", "", "driver name, for its companions")
	fs.StringVar(&f.outDir, "out", ".", "project directory")
	fs.StringVar(&f.tagsOut, "tags-out", "tags/siemens.yaml", "tag file, relative to --out")
	fs.StringVar(&f.tagsSkip, "tags-skip", "", "comma-separated globs to leave out of the tag file")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "naut siemens import: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	conn, err := resolveSiemensImport(f, os.DirFS(f.outDir), os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut siemens import:", err)
		return 2
	}
	client, err := webapi.New(conn.host, webapi.Options{User: conn.user, Password: conn.password, CertSHA256: conn.pin, Timeout: f.timeout})
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut siemens import:", err)
		return 2
	}
	// Ctrl-C cancels the walk and still logs out (the deferred logout has
	// its own context): an interrupted import must not keep one of the
	// CPU's few web sessions.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	return siemensImport(ctx, f, conn, client, os.Stdout, os.Stderr)
}

// siemensConn is the resolved connection and the driver it is for.
type siemensConn struct {
	host, user, pin, password string
	driver                    project.SiemensDriver
}

// resolveSiemensImport merges the flags over the project's siemens driver
// and finds the password: the driver's route, then the CLI's.
func resolveSiemensImport(f siemensImportFlags, projectFS iofs.FS, getenv func(string) string) (siemensConn, error) {
	var c siemensConn
	d, err := project.SiemensDriverFor(projectFS, f.name, f.host, siemensManifestFile)
	if err != nil && f.name == "" {
		return c, err
	}
	if f.name != "" && d.Name != f.name {
		// --name names the companions; the settings come from the
		// project's driver of that name, else the one host or manifest
		// finds.
		cfg := d.Config
		d = project.SiemensNamed(f.name)
		d.Config, d.How = cfg, "--name "+f.name
	}
	c.driver = d
	c.host, c.user, c.pin = f.host, f.user, f.pin
	if cfg := d.Config; cfg != nil {
		c.host = firstNonEmpty(c.host, cfg.Host)
		c.user = firstNonEmpty(c.user, cfg.Username)
		c.pin = firstNonEmpty(c.pin, cfg.CertSHA256)
	}
	var missing []string
	for _, m := range []struct{ v, flag, key string }{
		{c.host, "--host", "host:"}, {c.user, "--user", "username:"}, {c.pin, "--cert-sha256", "cert-sha256:"},
	} {
		if m.v == "" {
			missing = append(missing, m.flag+" (or the siemens driver's "+m.key+")")
		}
	}
	if len(missing) > 0 {
		return c, fmt.Errorf("no %s: the CPU to read is unknown", strings.Join(missing, ", no "))
	}
	// The driver's route when the user is the driver's; else the default
	// variable for this user.
	route := project.DriverConfig{Username: c.user}
	if cfg := d.Config; cfg != nil && cfg.Username == c.user {
		route = *cfg
	}
	pw, miss, err := project.SiemensPassword(d.Name, route, getenv)
	if err != nil {
		return c, err
	}
	if pw == "" {
		if pw, err = webapi.Secret(getenv, "NAUTILUS_SIEMENS_PASSWORD"); err != nil {
			return c, err
		}
	}
	if pw == "" {
		return c, fmt.Errorf("%s; or set NAUTILUS_SIEMENS_PASSWORD (or NAUTILUS_SIEMENS_PASSWORD_FILE)", miss)
	}
	c.password = pw
	return c, nil
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// siemensImport browses, reports and writes. Both files are rendered
// before either is written, and nothing is written on any failure.
func siemensImport(ctx context.Context, f siemensImportFlags, conn siemensConn, c *webapi.Client, stdout, stderr io.Writer) int {
	defer func() {
		lctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c.Logout(lctx) // never keep one of the CPU's few sessions
	}()
	fail := func(err error) int {
		fmt.Fprintln(stderr, "naut siemens import:", err)
		return 1
	}
	res, err := slive.Import(ctx, c, slive.ImportOptions{
		Roots: f.roots, AllDBs: f.allDBs, Patterns: splitPatterns(f.tags), Prefix: f.prefix,
		Ident:    st.EscapeKeyword,
		Progress: func(s string) { fmt.Fprintln(stderr, "  "+s) },
	})
	if err != nil {
		return fail(fmt.Errorf("%w; nothing was written", err))
	}
	siemensImportSummary(stderr, res, f)
	if len(res.Manifest.Tags) == 0 {
		return fail(errors.New("nothing to import: no variable the driver reads was selected; name a data block with --root, or widen --tags. Nothing was written"))
	}

	command := siemensImportCommand(f)
	manifest, err := res.Manifest.YAML([]string{
		fmt.Sprintf("Generated by `%s` from the CPU's variables.", command),
		"Do not edit: re-run the import to refresh. The driver's scan-rate,",
		"scan-classes and tag-classes stay in nautilus.yaml.",
	})
	if err != nil {
		return fail(err)
	}
	tags, err := siemensTagsYAML(res.Manifest, command, conn.driver, splitPatterns(f.tagsSkip))
	if err != nil {
		return fail(fmt.Errorf("%w; nothing was written", err))
	}
	// Bindings that would not load back as themselves are not written
	// (a name YAML reads as something else).
	if back, err := slive.ParseManifest(manifest); err != nil {
		return fail(fmt.Errorf("the rendered manifest does not load (a bug in the import): %w; nothing was written", err))
	} else if !reflect.DeepEqual(back, res.Manifest) {
		return fail(errors.New("the rendered manifest loads as other bindings than were generated (a bug in the import); nothing was written"))
	}
	manifestPath := filepath.Join(f.outDir, siemensManifestFile)
	tagsPath := f.tagsOut
	if !filepath.IsAbs(tagsPath) {
		tagsPath = filepath.Join(f.outDir, tagsPath)
	}
	if err := writeGeneratedPair(manifestPath, manifest, tagsPath, tags); err != nil {
		return fail(err)
	}
	fmt.Fprintf(stdout, "wrote %s (%d tag bindings) and %s; compose it with `tag-files: [%s]`\n",
		manifestPath, len(res.Manifest.Tags), tagsPath, f.tagsOut)
	fmt.Fprintf(stdout, "companions: %s, %s (%s)\n", conn.driver.Online, conn.driver.Run, conn.driver.How)
	siemensFloorNote(stdout, res.Manifest, conn)
	return 0
}

// siemensImportCommand is the import to repeat, in the generated headers:
// the scope flags only, so a header does not change with the address the
// CPU was reached at.
func siemensImportCommand(f siemensImportFlags) string {
	cmd := "naut siemens import"
	for _, r := range f.roots {
		cmd += " --root " + quoteArg(r)
	}
	if f.allDBs {
		cmd += " --all-dbs"
	}
	if f.tags != "" {
		cmd += " --tags " + quoteArg(f.tags)
	}
	if f.prefix != "" {
		cmd += " --prefix " + quoteArg(f.prefix)
	}
	return cmd
}

func quoteArg(s string) string {
	if strings.ContainsAny(s, " *?[\"'") {
		return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	}
	return s
}

// siemensImportSummary lists what was found, what was skipped, and every
// data block with the command to import the ones that were not.
func siemensImportSummary(w io.Writer, res slive.ImportResult, f siemensImportFlags) {
	fmt.Fprintf(w, "found %d tag-table tags and %d data blocks; %d bindings", res.TagTable, len(res.DBs), len(res.Manifest.Tags))
	if res.Filtered > 0 {
		fmt.Fprintf(w, " (%d left out by --tags)", res.Filtered)
	}
	fmt.Fprintln(w)
	for _, s := range res.Skipped {
		fmt.Fprintln(w, "  skipped:", s)
	}
	if len(res.DBs) == 0 {
		return
	}
	fmt.Fprintln(w, "data blocks:")
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "  NAME\tDB\tMEMBERS\t")
	notImported := 0
	for _, db := range res.DBs {
		members, state := fmt.Sprint(db.Members), "not imported"
		switch {
		case db.Refused != "":
			members, state = "-", "refused to browse: "+db.Refused
		case db.Imported:
			state = "imported"
		default:
			notImported++
		}
		fmt.Fprintf(tw, "  %s\tDB%d\t%s\t%s\n", db.Name, db.Number, members, state)
	}
	tw.Flush()
	if notImported > 0 {
		fmt.Fprintln(w, "the CPU does not say which data blocks are FB instance data, so a block is imported only when named:")
		fmt.Fprintf(w, "  %s --root <name> (repeatable), or --all-dbs for every one\n", siemensImportCommand(f))
	}
}

// siemensFloorNote states the measured read cost of the generated tags
// and, when the project's driver is configured, whether naut check will
// accept it (slive.New's own floor, not a copy of its constants).
func siemensFloorNote(w io.Writer, m slive.Manifest, conn siemensConn) {
	pts := make([]slive.Point, len(m.Tags))
	for i, t := range m.Tags {
		pts[i] = slive.Point{Area: t.Area}
	}
	round := slive.Estimate(pts)
	least := max(2*round, 100*time.Millisecond)
	db := 0
	for _, p := range pts {
		if slive.IsDataBlockArea(p.Area) {
			db++
		}
	}
	fmt.Fprintf(w, "read cost: about %v per round for %d tags in one scan class (%d data block members, %d tag-table tags; measured on one 1510SP FW 3.1), so a class period of at least %v\n",
		round.Round(100*time.Microsecond), len(m.Tags), db, len(m.Tags)-db, least.Round(time.Millisecond))
	// The connection is known good (the import just used it): only the
	// scan settings are in question.
	opts := []slive.Option{slive.WithName(conn.driver.Name), slive.WithAuth(conn.user, ""), slive.WithCertSHA256(conn.pin)}
	if cfg := conn.driver.Config; cfg != nil {
		if cfg.ScanRate != 0 {
			opts = append(opts, slive.WithScanRate(time.Duration(cfg.ScanRate)))
		}
		for name, rate := range cfg.ScanClasses {
			opts = append(opts, slive.WithScanClass(name, time.Duration(rate)))
		}
		for _, class := range slices.Sorted(maps.Keys(cfg.TagClasses)) { // the order buildDriver uses
			opts = append(opts, slive.WithTagClass(class, cfg.TagClasses[class]...))
		}
	}
	if _, err := slive.New(conn.host, m, opts...); err != nil {
		fmt.Fprintf(w, "warning: with the driver's scan settings, naut check will refuse this manifest: %v\n", err)
	}
}

// siemensTagsYAML renders the tag file: every binding an input with its
// IEC type, and the driver's two companions.
func siemensTagsYAML(m slive.Manifest, command string, d project.SiemensDriver, skip []string) ([]byte, error) {
	header := []string{
		fmt.Sprintf("Generated by `%s` from the CPU's variables.", command),
		"Do not edit: re-run the import, or `naut siemens tags siemens_manifest.yaml`",
		"to re-derive this file from the committed manifest (no CPU needed).",
	}
	if len(skip) > 0 {
		header = append(header, "", "Not generated (declared by hand in the project): "+strings.Join(skip, ", "))
	}
	for _, p := range skip {
		if _, err := filepath.Match(p, ""); err != nil {
			return nil, fmt.Errorf("skip pattern %q: %w", p, err)
		}
	}
	var out []tagfile.Tag
	skipped := 0
	for _, t := range m.Tags {
		if matchesAnyGlob(t.Name, skip) {
			skipped++
			continue
		}
		desc := t.Desc
		if desc == "" {
			desc = t.Symbol
		}
		out = append(out, tagfile.Tag{Name: t.Name, Role: "input", Type: t.Type, Desc: desc})
	}
	for _, c := range []struct{ name, desc string }{
		{d.Online, "true while the CPU answers the driver's reads (driver companion)"},
		{d.Run, "true while the CPU is in RUN (driver companion)"},
	} {
		if !matchesAnyGlob(c.name, skip) {
			out = append(out, tagfile.Tag{Name: c.name, Role: "input", Type: "BOOL", Desc: c.desc})
		} else {
			skipped++
		}
	}
	if len(skip) > 0 && skipped == 0 {
		return nil, fmt.Errorf("no binding matches any of the skip patterns (%s): a stale exclusion would silently regenerate a tag you declare by hand", strings.Join(skip, ", "))
	}
	return tagfile.Render(header, out)
}

func matchesAnyGlob(name string, pats []string) bool {
	for _, p := range pats {
		if ok, _ := filepath.Match(p, name); ok {
			return true
		}
	}
	return false
}

// writeGeneratedPair stages both files beside their targets and renames
// them in only when both are staged. If the second rename fails, the first
// file is put back, so a failure leaves both old files as they were. A
// symlinked target keeps its link: the file it points at is written. Two
// paths that name one file are refused.
func writeGeneratedPair(path1 string, data1 []byte, path2 string, data2 []byte) error {
	var staged []string
	cleanup := func() {
		for _, s := range staged {
			os.Remove(s)
		}
	}
	real1, err := resolveTarget(path1)
	if err != nil {
		return fmt.Errorf("%w; nothing was written", err)
	}
	real2, err := resolveTarget(path2)
	if err != nil {
		return fmt.Errorf("%w; nothing was written", err)
	}
	if sameTarget(real1, real2) {
		return fmt.Errorf("%s and %s are the same file, so one would overwrite the other; nothing was written", path1, path2)
	}
	for _, f := range []struct {
		path string
		data []byte
	}{{real1, data1}, {real2, data2}} {
		if err := os.MkdirAll(filepath.Dir(f.path), 0o755); err != nil {
			cleanup()
			return fmt.Errorf("%w; nothing was written", err)
		}
		tmp, err := os.CreateTemp(filepath.Dir(f.path), "."+filepath.Base(f.path)+".*")
		if err != nil {
			cleanup()
			return fmt.Errorf("%w; nothing was written", err)
		}
		staged = append(staged, tmp.Name())
		_, werr := tmp.Write(f.data)
		cerr := tmp.Close()
		if err := errors.Join(werr, cerr, os.Chmod(tmp.Name(), 0o644)); err != nil {
			cleanup()
			return fmt.Errorf("%w; nothing was written", err)
		}
	}
	old, readErr := os.ReadFile(real1)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		cleanup()
		return fmt.Errorf("%w; nothing was written", readErr)
	}
	if err := os.Rename(staged[0], real1); err != nil {
		cleanup()
		return fmt.Errorf("%w; nothing was written", err)
	}
	if err := os.Rename(staged[1], real2); err != nil {
		os.Remove(staged[1])
		var undo error
		if readErr == nil {
			undo = writeFileAtomic(real1, old)
		} else {
			undo = os.Remove(real1)
		}
		if undo != nil {
			return fmt.Errorf("%s was written but %s was not: %w; putting the old %s back failed too: %v; run the import again", path1, path2, err, path1, undo)
		}
		return fmt.Errorf("%w; nothing was written", err)
	}
	return nil
}

// resolveTarget is the absolute path of the file a write to path lands on.
// It walks the path as the OS does: a link is followed before a ".." after
// it, and a link to something that does not exist yet is followed too.
func resolveTarget(path string) (string, error) {
	abs := path
	if !filepath.IsAbs(abs) {
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		abs = wd + string(filepath.Separator) + abs // Join would collapse ".." too early
	}
	parts := func(p string) []string { return strings.Split(filepath.ToSlash(p), "/") }
	vol := filepath.VolumeName(abs)
	cur, todo, links := vol+string(filepath.Separator), parts(abs[len(vol):]), 0
	for len(todo) > 0 {
		c := todo[0]
		todo = todo[1:]
		switch c {
		case "", ".":
			continue
		case "..":
			cur = filepath.Dir(cur)
			continue
		}
		next := filepath.Join(cur, c)
		dest, err := os.Readlink(next)
		if err != nil { // not a link, or not there
			cur = next
			continue
		}
		if links++; links > 40 {
			return "", fmt.Errorf("%s: too many levels of symbolic links", path)
		}
		if filepath.IsAbs(dest) {
			v := filepath.VolumeName(dest)
			cur, dest = v+string(filepath.Separator), dest[len(v):]
		}
		todo = append(parts(dest), todo...)
	}
	return cur, nil
}

// sameTarget reports whether two resolved paths are one file: the same
// name in any case (a case-blind filesystem has one file there, and there
// may be none yet to ask), or two hard links to it.
func sameTarget(a, b string) bool {
	if strings.EqualFold(a, b) {
		return true
	}
	ai, aerr := os.Stat(a)
	bi, berr := os.Stat(b)
	return aerr == nil && berr == nil && os.SameFile(ai, bi)
}

// writeGenerated writes a generated file atomically (writeFileAtomic),
// making its directory first.
func writeGenerated(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return writeFileAtomic(path, data)
}

// runSiemensTags re-derives the tag file from a committed manifest.
func runSiemensTags(args []string) int {
	fs := flag.NewFlagSet("siemens tags", flag.ContinueOnError)
	out := fs.String("o", "tags/siemens.yaml", "output tag file")
	name := fs.String("name", "", "driver name, for its companions (default: from ./nautilus.yaml, else siemens)")
	skip := fs.String("skip", "", "comma-separated globs to leave out, for tags the project declares by hand")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: naut siemens tags [-o tags/siemens.yaml] [--name <driver>] [--skip globs] <siemens_manifest.yaml>")
		return 2
	}
	raw, err := os.ReadFile(fs.Arg(0))
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut siemens tags:", err)
		return 1
	}
	m, err := slive.ParseManifest(raw)
	if err == nil {
		err = m.Validate()
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "naut siemens tags: %s: %v\n", fs.Arg(0), err)
		return 1
	}
	d := project.SiemensNamed(*name)
	if *name == "" {
		if d, err = project.SiemensDriverFor(os.DirFS("."), "", "", filepath.ToSlash(fs.Arg(0))); err != nil {
			fmt.Fprintln(os.Stderr, "naut siemens tags:", err)
			return 2
		}
	}
	tags, err := siemensTagsYAML(m, "naut siemens tags "+fs.Arg(0), d, splitPatterns(*skip))
	if err == nil {
		err = writeGenerated(*out, tags)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut siemens tags:", err)
		return 1
	}
	fmt.Printf("wrote %s (%d tag bindings); compose it with `tag-files: [%s]`\n", *out, len(m.Tags), *out)
	return 0
}
