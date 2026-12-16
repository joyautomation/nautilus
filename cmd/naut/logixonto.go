package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/logix/diff"
)

// recordedProject reads the manifest of a project that records its Logix
// programs (target.logix.programs).
func recordedProject(dir string) (*project.Manifest, error) {
	m, err := project.ReadManifest(os.DirFS(dir), "")
	if err != nil {
		return nil, err
	}
	if m.Target == nil || m.Target.Logix == nil || len(m.Target.Logix.Programs) == 0 {
		return nil, fmt.Errorf("%s records no Logix programs (target.logix.programs): a project of one routine is written whole, naut logix write <program>", filepath.Join(dir, project.ManifestName))
	}
	if probs := logixRecordProblems(dir, m); len(probs) > 0 {
		return nil, fmt.Errorf("%s: %s", filepath.Join(dir, project.ManifestName), probs[0])
	}
	return m, nil
}

// readUpload reads a controller's whole export.
func readUpload(path string) ([]byte, *l5x.File, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	f, err := l5x.Parse(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", path, err)
	}
	if f.Controller == nil || f.Partial() {
		return nil, nil, fmt.Errorf("%s is an export of a part (%s), not of the whole controller", path, f.TargetType)
	}
	return raw, f, nil
}

// readBase is the project's base; a file that says nothing to this naut is
// reported and reads as none.
func readBase(who, dir string) (*deploy.Base, error) {
	b, err := deploy.ReadBase(dir)
	var bad *deploy.BaseUnreadableError
	if errors.As(err, &bad) {
		fmt.Fprintf(os.Stderr, "%s: warning: %v\n", who, err)
		return nil, nil
	}
	return b, err
}

// planLogixOnto compares a recorded project with an upload of its
// controller: what would go, what stays and why.
func planLogixOnto(who, dir string, upload []byte, uf *l5x.File, overwrite []string) (*deploy.OntoPlan, error) {
	m, err := recordedProject(dir)
	if err != nil {
		return nil, err
	}
	base, err := readBase(who, dir)
	if err != nil {
		return nil, err
	}
	r := logixRenderRecorded(dir, m, uf, diff.Options{NotCarried: logixNotCarriedIn(uf)})
	// A guard: the settings are read by the lowering the render has passed by
	// now, so none is here today. If the two ever part, the routine must not be
	// written with a setting nobody compared.
	for name, why := range r.unsettled {
		r.unrendered[name] = why
	}
	return deploy.PlanOnto(deploy.OntoInput{
		Upload: upload, Pieces: r.pieces, Options: r.opts, Unrendered: r.unrendered,
		Settings: r.settings, Base: base, Overwrite: overwrite,
	})
}

// runLogixWriteOnto is `naut logix write --project DIR --onto UPLOAD.L5X`:
// the controller's own export with what the project changed in it.
//
// Exit 0 written (a plan that changes nothing writes the upload as it is),
// 1 refused and nothing written, 2 usage or a file that does not read. A
// run that writes nothing leaves an older OUT alone and says so.
func runLogixWriteOnto(dir, onto, out string, overwrite []string) int {
	const who = "naut logix write"
	fail := func(err error) int {
		fmt.Fprintf(os.Stderr, "%s: %v\n", who, err)
		return 2
	}
	older := false // OUT is there before this run
	if out != "" {
		var err error
		if older, err = outputMayGo(out, onto); err != nil {
			return fail(err)
		}
	}
	code := writeLogixOnto(who, dir, onto, out, overwrite)
	if code != 0 && older {
		fmt.Fprintf(os.Stderr, "%s: %s is from an earlier run, not this one\n", who, out)
	}
	return code
}

// outputMayGo says whether a file is in OUT's place already, and refuses one
// that is the upload, by any name, or no L5X export.
func outputMayGo(out, onto string) (older bool, err error) {
	fi, err := os.Stat(out)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if up, err := os.Stat(onto); err == nil && os.SameFile(fi, up) {
		return false, fmt.Errorf("-o is the upload itself; write the result beside it")
	}
	if fi.IsDir() {
		return false, fmt.Errorf("-o %s is a directory; name a file", out)
	}
	if !fi.Mode().IsRegular() {
		return false, nil // a device or a pipe
	}
	if _, err := l5x.ParseFile(out); err != nil {
		return false, fmt.Errorf("-o %s is there and is not an L5X export, so it is not written over; name another file", out)
	}
	return true, nil
}

// writeWhole puts raw in path at once: a reader finds the old file or the
// new one, never a part. A path that is no regular file is written to.
func writeWhole(path string, raw []byte) error {
	mode := os.FileMode(0o644)
	if fi, err := os.Stat(path); err == nil {
		if !fi.Mode().IsRegular() {
			return os.WriteFile(path, raw, mode)
		}
		mode = fi.Mode().Perm()
		if real, err := filepath.EvalSymlinks(path); err == nil {
			path = real
		}
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(raw)
	if err == nil {
		err = tmp.Chmod(mode)
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// recordSent notes in logix-base.json what the file just written holds, so
// that the next write knows this one when the controller has it. A base
// that does not read stays as it is.
func recordSent(who, dir string, p *deploy.OntoPlan) {
	if p.Empty() {
		return
	}
	b, err := deploy.ReadBase(dir)
	if err == nil {
		if b == nil {
			b = deploy.NewBase()
		}
		p.RecordSent(b)
		err = b.Write(dir)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: warning: %s does not say what was written, so once the controller has it, it reads as a change made there: %v\n", who, deploy.BaseName, err)
		return
	}
	fmt.Fprintf(os.Stderr, "wrote %s: what was sent; commit it\n", filepath.Join(dir, deploy.BaseName))
}

func writeLogixOnto(who, dir, onto, out string, overwrite []string) int {
	fail := func(err error) int {
		fmt.Fprintf(os.Stderr, "%s: %v\n", who, err)
		return 2
	}
	upload, uf, err := readUpload(onto)
	if err != nil {
		return fail(err)
	}
	if code := checkBeforeWrite(who, dir, "logix", "nothing written"); code != 0 {
		return code
	}
	p, err := planLogixOnto(who, dir, upload, uf, overwrite)
	if err != nil {
		return fail(err)
	}
	printOntoPlan(os.Stderr, p)
	if len(p.Refusals) > 0 {
		fmt.Fprintf(os.Stderr, "%s: refused; nothing written\n", who)
		return 1
	}
	doc, err := p.Document()
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", who, err)
		return 1
	}
	if out == "" {
		if _, err := os.Stdout.Write(doc); err != nil {
			return fail(err)
		}
		return 0
	}
	if err := writeWhole(out, doc); err != nil {
		return fail(err)
	}
	fmt.Fprintf(os.Stderr, "wrote %s\n", out)
	recordSent(who, dir, p)
	return 0
}

// printOntoPlan lists a plan: what goes, what stays, what refuses it.
func printOntoPlan(w *os.File, p *deploy.OntoPlan) {
	list := func(head string, items []deploy.OntoItem) {
		if len(items) == 0 {
			return
		}
		fmt.Fprintln(w, head)
		for _, it := range items {
			fmt.Fprintf(w, "  %s\n", it.Name)
			for _, d := range it.Details {
				fmt.Fprintf(w, "      %s\n", d)
			}
		}
	}
	if p.Empty() && len(p.Refusals) == 0 {
		if len(p.NotSent) == 0 {
			fmt.Fprintln(w, "nothing to send: the project changes nothing on the controller")
		} else {
			fmt.Fprintln(w, "nothing is written into the controller's export; what differs stays, see below")
		}
	}
	list("routines to replace:", p.Replace)
	list("routines to add:", p.Add)
	list("tags to add:", p.Tags)
	list("settings to change:", p.Settings)
	list("NOT sent, the controller's stays:", p.NotSent)
	list("kept, not compared (only on the controller, or not comparable):", p.Kept)
	fmt.Fprintln(w, "tag values are not compared: the controller's stay, and a changed init: is not written")
	for _, r := range p.Refusals {
		fmt.Fprintln(w, "refused:", r)
	}
}

// writeImportBase records what the import found, routine by routine
// (logix-base.json), for a project that records its Logix programs. An
// import without a base is still an import: what stands in the way is
// printed, and no older base is left beside the new files.
func writeImportBase(dir string, uf *l5x.File, upload []byte) {
	path := filepath.Join(dir, deploy.BaseName)
	b, err := importBase(dir, uf, upload)
	if err == nil && b != nil {
		if err = b.Write(dir); err == nil {
			fmt.Println("wrote", path)
			return
		}
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "naut logix import: warning: %s is not written, so a write of a changed routine will ask for it by name: %v\n", deploy.BaseName, err)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(os.Stderr, "naut logix import: warning: an older %s is left: %v\n", path, err)
	}
}

// importBase is the base of a project as just imported, nil when it records
// no Logix programs.
func importBase(dir string, uf *l5x.File, upload []byte) (*deploy.Base, error) {
	m, err := project.ReadManifest(os.DirFS(dir), "")
	if err != nil {
		return nil, err
	}
	if m.Target == nil || m.Target.Logix == nil || len(m.Target.Logix.Programs) == 0 || uf.Partial() {
		return nil, nil
	}
	if probs := logixRecordProblems(dir, m); len(probs) > 0 {
		return nil, errors.New(probs[0])
	}
	r := logixRenderRecorded(dir, m, uf, diff.Options{})
	up, err := diff.Fingerprints(upload)
	if err != nil {
		return nil, err
	}
	pr, err := deploy.PieceFingerprints(r.pieces)
	if err != nil {
		return nil, err
	}
	b := deploy.NewBase()
	b.SetHad(uf)
	for _, rp := range m.Target.Logix.Programs {
		names := []string{}
		if rp.Dispatcher != nil {
			names = append(names, rp.Main)
		}
		for _, rr := range rp.Routines {
			names = append(names, rr.Name)
		}
		for _, n := range names {
			name := rp.Name + "/" + n
			if s := up[strings.ToLower(name)]; s.Sum != "" {
				b.Routines[name] = deploy.BaseRoutine{Controller: s.Sum, Project: pr[strings.ToLower(name)].Sum}
			}
		}
	}
	for _, s := range r.settings {
		if !deploy.Stated(s.CodeValue) {
			continue
		}
		if v, ok := deploy.ControllerSetting(uf, s.CodeValue); ok {
			b.Settings[deploy.SettingName(s.CodeValue)] = v
		}
	}
	return b, nil
}

const logixBaseUsage = `usage: naut logix base --accept PROGRAM/ROUTINE --from UPLOAD.L5X [--project DIR]
       naut logix base --accept PROGRAM.TAG.PRE --from UPLOAD.L5X [--project DIR]
       naut logix base --accept PROGRAM.TAG --from UPLOAD.L5X [--project DIR]

Takes the controller's version of one routine (or one block setting, or the
deletion of a routine or a tag) as the new base, from a fresh upload. Use it after both sides changed a routine and
you merged the controller's change into the project by hand: the next write
then replaces the controller's routine with the project's. It changes
logix-base.json and nothing else.
`

// runLogixBase is `naut logix base --accept NAME --from UPLOAD.L5X`.
func runLogixBase(args []string) int {
	const who = "naut logix base"
	fs := flag.NewFlagSet("logix base", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, logixBaseUsage) }
	accept := fs.String("accept", "", "the routine (PROGRAM/ROUTINE), block setting (PROGRAM.TAG.PRE) or deleted tag (PROGRAM.TAG)")
	from := fs.String("from", "", "a fresh export of the whole controller")
	dir := fs.String("project", ".", "the project")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *accept == "" || *from == "" || fs.NArg() > 0 {
		fmt.Fprint(os.Stderr, logixBaseUsage)
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintf(os.Stderr, "%s: %v\n", who, err)
		return 2
	}
	m, err := recordedProject(*dir)
	if err != nil {
		return fail(err)
	}
	upload, uf, err := readUpload(*from)
	if err != nil {
		return fail(err)
	}
	// A file that does not read is not replaced: it may be a newer naut's,
	// or hold a merge to finish.
	b, err := deploy.ReadBase(*dir)
	if err != nil {
		return fail(fmt.Errorf("%w; nothing accepted (put the file right, or delete it)", err))
	}
	if b == nil {
		b = deploy.NewBase()
	}
	r := logixRenderRecorded(*dir, m, uf, diff.Options{NotCarried: logixNotCarriedIn(uf)})
	lines, err := b.Accept(*accept, upload, r.pieces, r.opts, r.settings)
	if err != nil {
		return fail(err)
	}
	if err := b.Write(*dir); err != nil {
		return fail(err)
	}
	for _, l := range lines {
		fmt.Println(l)
	}
	fmt.Println("wrote", filepath.Join(*dir, deploy.BaseName))
	return 0
}
