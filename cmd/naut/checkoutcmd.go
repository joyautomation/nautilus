package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/joyautomation/nautilus/audit"
	"github.com/joyautomation/nautilus/checkout"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/iobind"
	"github.com/joyautomation/nautilus/lang/ir"
)

const checkoutUsage = `naut checkout — the I/O checkout and commissioning sign-off (#719)

Usage:
  naut checkout init [--project dir] [--force]
  naut checkout verify <sealed.json> [--chain checkout.jsonl] [--audit audit.jsonl|dir] [--fingerprint <key fingerprint>]

init writes checkout.yaml: one row for each scalar input and output tag the
project declares, with the device, address, equipment and area the project
knows (an alias's hardware address; the equipment of an alarm on the tag;
the first auth area whose tag patterns match), the kind (DI, DO, AI, AO) and
the method (observe an input; force an output). With an I/O list (io-list:),
its rows come first, one point per signal: the row's kind, module and at:
(and alias), the signal's plant area, an analog's range at low, mid and
high, and a fail: nautilus records but does not enforce (IO020); an output
whose force is never sent (both:, event:) is observed; the input
and output tags the list does not declare follow. Edit the rows (the device
and equipment the project cannot know, what a pass looks like) and commit
the file. Struct and array tags are not listed: add their member rows by
hand ("P101.Speed").

verify checks a sealed record (the file GET /api/checkout/runs/{id}/sealed
gives): the signature is the payload's, the payload names the key the record
carries, and the export is the one the payload hashes. With --chain (the
controller's checkout.jsonl, or a copy of it) it also checks the results file's
own chain, that the seal is in it where the record says, and that the export
holds exactly the results the file holds for the run. With --fingerprint (the
key's fingerprint, written down from the controller's Checkout page or
GET /api/checkout earlier) it checks the key is that one. With --audit (the
controller's audit journal, or a copy kept off the box) it checks that
journal's own hash chain and finds the checkout.seal entry that carries this
record's hash in it: the audit journal is a
second, independently kept place the seal is written, so a record that matches
a copy of the journal made elsewhere was sealed when it says. It exits 1 on any
failure. The record is tamper-evident and signed by the controller's key: it
proves the record came from the holder of that key and was not altered since
(whoever holds the controller's state directory, the results file and the key,
can forge both: keep copies elsewhere, and give --chain and --audit copies made
elsewhere). The
people it names were identified by the controller's sign-in, not by a personal
certificate; it is not an electronic signature in a legal or regulatory sense.

The checkout is off until the manifest has a checkout: section:

  checkout: {}

The checkout is optional: a project without one has no checkout page, no
routes and no prompts.
`

// runCheckout is naut checkout in a project checkout.
func runCheckout(args []string) int {
	return checkoutMain(args, os.Stdout, os.Stderr)
}

func checkoutMain(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(stdout, checkoutUsage)
		return 0
	}
	switch args[0] {
	case "init":
		fs := flag.NewFlagSet("naut checkout init", flag.ContinueOnError)
		fs.SetOutput(stderr)
		dir := fs.String("project", ".", "the project directory")
		force := fs.Bool("force", false, "overwrite an existing checkout.yaml")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		return checkoutInit(*dir, *force, stdout, stderr)
	case "verify":
		return checkoutVerify(args[1:], stdout, stderr)
	}
	fmt.Fprintf(stderr, "naut checkout: unknown command %q (try naut checkout --help)\n", args[0])
	return 2
}

func checkoutInit(dir string, force bool, stdout, stderr io.Writer) int {
	m, err := project.ReadManifestForCheckoutInit(os.DirFS(dir))
	if err != nil {
		fmt.Fprintln(stderr, "naut checkout:", err)
		return 1
	}
	file := project.DefaultCheckoutFile
	if m.Checkout != nil && m.Checkout.File != "" {
		file = m.Checkout.File
	}
	dest := filepath.Join(dir, filepath.FromSlash(file))
	if _, err := os.Stat(dest); err == nil && !force {
		fmt.Fprintf(stderr, "naut checkout: %s already exists (it holds the engineer's edits): --force replaces it\n", file)
		return 1
	}
	sh, skipped := deriveSheet(m)
	if len(sh.Points) == 0 {
		fmt.Fprintln(stderr, "naut checkout: the project declares no scalar input or output tags to check")
		return 1
	}
	var buf bytes.Buffer
	buf.WriteString("# The I/O checkout sheet (#719), written by `naut checkout init`.\n# Fill in device and equipment where the project could not, say what a pass looks like in expect,\n# and commit. Enable it with `checkout: {}` in the manifest.\n")
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(sh); err != nil {
		fmt.Fprintln(stderr, "naut checkout:", err)
		return 1
	}
	if err := os.WriteFile(dest, buf.Bytes(), 0o644); err != nil {
		fmt.Fprintln(stderr, "naut checkout:", err)
		return 1
	}
	fmt.Fprintf(stdout, "wrote %s: %d points\n", file, len(sh.Points))
	if len(skipped) > 0 {
		sort.Strings(skipped)
		fmt.Fprintf(stderr, "naut checkout: %d struct, array or untyped tags are not listed (add member rows by hand): %s\n", len(skipped), strings.Join(skipped, ", "))
	}
	if m.Checkout == nil {
		fmt.Fprintln(stdout, "add `checkout: {}` to the manifest to turn the checkout on")
	}
	return 0
}

var analogTypes = map[string]bool{"REAL": true, "LREAL": true, "INT": true, "DINT": true, "SINT": true, "LINT": true, "UINT": true, "UDINT": true, "USINT": true, "ULINT": true, "WORD": true, "DWORD": true, "BYTE": true}

// deriveSheet is the sheet the project's I/O tags make, and the names of the
// tags it could not (a struct, an array, or one with no type to read).
func deriveSheet(m *project.Manifest) (*checkout.Sheet, []string) {
	// the equipment of the alarms on each tag
	equip := map[string]string{}
	if m.Alarms != nil {
		for _, d := range m.Alarms.Defs {
			if d.Tag != "" && d.Equipment != "" {
				equip[strings.ToLower(d.Tag)] = d.Equipment
			}
		}
	}
	var areas []string
	if m.Auth != nil {
		for n := range m.Auth.Areas {
			areas = append(areas, n)
		}
		sort.Strings(areas)
	}
	areaOf := func(tag string) string {
		l := strings.ToLower(tag)
		for _, a := range areas {
			for _, pat := range m.Auth.Areas[a].Tags {
				if ok, _ := path.Match(strings.ToLower(pat), l); ok {
					return a
				}
			}
		}
		return ""
	}
	sh := &checkout.Sheet{Title: m.Name + " I/O checkout"}
	// With an I/O list, its rows come first (design §11), and a tag a row
	// declares is not listed again from its role.
	onList, skipped := listPoints(m, sh, areaOf, func(tag string) string { return equip[strings.ToLower(tag)] })
	for _, t := range m.Tags {
		if onList[ir.NameKey(t.Name)] {
			continue
		}
		role := strings.ToLower(t.Role)
		if role != "input" && role != "output" {
			continue
		}
		var digital, ok bool
		switch typ := strings.ToUpper(t.Type); {
		case typ == "BOOL":
			digital, ok = true, true
		case analogTypes[typ]:
			ok = true
		case typ == "":
			switch t.Init.(type) {
			case bool:
				digital, ok = true, true
			case int, int64, uint64, float64:
				ok = true
			}
		}
		if !ok {
			skipped = append(skipped, t.Name)
			continue
		}
		kind, method := checkout.AI, checkout.Observe
		switch {
		case role == "input" && digital:
			kind = checkout.DI
		case role == "output" && digital:
			kind, method = checkout.DO, checkout.Force
		case role == "output":
			kind, method = checkout.AO, checkout.Force
		}
		sh.Points = append(sh.Points, checkout.Point{ID: t.Name, Tag: t.Name, Address: t.Alias, Equipment: equip[strings.ToLower(t.Name)],
			Area: areaOf(t.Name), Kind: kind, Method: method, Desc: t.Desc})
	}
	return sh, skipped
}

// listPoints adds a point for each of the I/O list's non-spare rows (design
// §11) and returns the tags they cover, by ir.NameKey; nil without a list.
// The point is the row's tag: what a program reads for an input, and for an
// output what it writes, so a force drives the row's own point (for a row
// bound elsewhere, the command of the device point or wiring to: member,
// never its read-back). A both: member's output is observed: a force of it
// is never sent (Manifest.ForceSendsOut).
func listPoints(m *project.Manifest, sh *checkout.Sheet, areaOf, equipOf func(string) string) (map[string]bool, []string) {
	set := m.IOListSet()
	if set == nil {
		return nil, nil
	}
	plantArea := map[string]string{}
	if pl := m.PlantModel(); pl != nil {
		for _, e := range pl.Equipment {
			plantArea[strings.ToLower(e.ID)] = e.Area
		}
	}
	alias := map[string]string{}
	for _, t := range m.Tags {
		if t.Alias != "" {
			alias[ir.NameKey(t.Name)] = t.Alias
		}
	}
	on := map[string]bool{}
	var skipped []string
	f := set.File
	for i := range f.Signals {
		sig := &f.Signals[i]
		tag := set.TagOf(i)
		if sig.Spare || tag == "" {
			continue
		}
		on[ir.NameKey(tag)] = true
		b := set.BoundBy(i)
		if b != nil && b.Type == "" {
			// a whole struct or array (a row that gave kind:): not one
			// I/O point (§11), as a struct tag is not
			skipped = append(skipped, tag)
			continue
		}
		kind := set.Kind(i)
		method := checkout.Observe
		expect := listExpect(set, i)
		switch {
		case !checkout.Output(kind):
		case b == nil || m.ForceSendsOut(tag):
			method = checkout.Force
		default:
			// written by the controller, but a force of it is never sent:
			// a checkout would record a force that did not happen
			why := m.NotSent(tag)
			if why == "" {
				why = "not an output the controller drives"
			}
			expect = strings.TrimPrefix(expect+"; "+tag+" is "+why+": a force of it is never sent to the field, so check it by what the program or the peer does", "; ")
		}
		device := ""
		if set.BoundBy(i) != nil {
			device, _, _ = strings.Cut(sig.At, ".")
		} else if sig.Module >= 0 {
			device = f.Modules[sig.Module].ID
		}
		addr := sig.At
		if a := alias[ir.NameKey(tag)]; a != "" {
			addr += " · " + a
		}
		// equipment keeps its meaning without a list (the equipment of an
		// alarm on the tag): the force interlock takes it out of service,
		// and a plant id that holds no alarm cannot be. The list's
		// equipment shows in plant-area and desc.
		desc := sig.Signal
		if sig.Desc != "" {
			desc += ": " + sig.Desc
		}
		sh.Points = append(sh.Points, checkout.Point{ID: tag, Tag: tag, Device: device, Address: addr,
			Equipment: equipOf(tag), Area: areaOf(tag), PlantArea: plantArea[strings.ToLower(sig.Equipment())],
			Kind: kind, Method: method, Desc: desc, Expect: expect})
	}
	return on, skipped
}

// listExpect is what a pass looks like, as far as the row says: an
// analog's range at low, mid and high, and a fail: nautilus does not
// enforce (IO020), so the person checking it knows to test it in the
// device's or card's own configuration.
func listExpect(set *iobind.Set, i int) string {
	sig := &set.File.Signals[i]
	var parts []string
	if r := sig.Range; r != nil && (set.Kind(i) == checkout.AI || set.Kind(i) == checkout.AO) {
		unit := ""
		if sig.Unit != "" {
			unit = " " + sig.Unit
		}
		e := fmt.Sprintf("low %g, mid %g, high %g%s", r.Lo, (r.Lo+r.Hi)/2, r.Hi, unit)
		raw := sig.Raw
		if g := set.File.ChannelGroup(sig); raw == nil && g != nil {
			raw = g.Raw
		}
		if raw != nil {
			e += fmt.Sprintf(" (raw %g, %g, %g)", raw.Lo, (raw.Lo+raw.Hi)/2, raw.Hi)
		}
		parts = append(parts, e)
	}
	if sig.Fail != nil {
		if v, _ := iobind.FailVerdict(set.FailCase(i)); v == iobind.Recorded {
			e := fmt.Sprintf("on loss of I/O: %v, recorded, not enforced by nautilus", sig.Fail)
			if where := sig.Allow["IO020"]; where != "" {
				e += " (enforced: " + where + ")"
			}
			parts = append(parts, e)
		}
	}
	return strings.Join(parts, "; ")
}

// checkoutVerify is naut checkout verify.
func checkoutVerify(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("naut checkout verify", flag.ContinueOnError)
	fs.SetOutput(stderr)
	chain := fs.String("chain", "", "the controller's checkout.jsonl (or a copy of it)")
	fp := fs.String("fingerprint", "", "the signing key's fingerprint, to compare")
	auditPath := fs.String("audit", "", "the controller's audit journal (a .jsonl file, or its directory, or a copy of either)")
	// the file may come before or after the flags
	var files []string
	rest := args
	for len(rest) > 0 {
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		rest = fs.Args()
		if len(rest) > 0 {
			files = append(files, rest[0])
			rest = rest[1:]
		}
	}
	if len(files) != 1 {
		fmt.Fprintln(stderr, "naut checkout verify: one sealed record file (try naut checkout --help)")
		return 2
	}
	rec, err := os.ReadFile(files[0])
	if err != nil {
		fmt.Fprintln(stderr, "naut checkout verify:", err)
		return 1
	}
	var cdata []byte
	if *chain != "" {
		if cdata, err = os.ReadFile(*chain); err != nil {
			fmt.Fprintln(stderr, "naut checkout verify:", err)
			return 1
		}
		if cdata == nil {
			cdata = []byte{}
		}
	}
	rep, err := checkout.Verify(rec, cdata)
	if err != nil {
		fmt.Fprintln(stderr, "naut checkout verify: FAILED:", err)
		return 1
	}
	if *fp != "" && *fp != rep.Fingerprint {
		fmt.Fprintf(stderr, "naut checkout verify: FAILED: the record is signed by key %s, not %s\n", rep.Fingerprint, *fp)
		return 1
	}
	fmt.Fprintf(stdout, "OK: run %s, signed off by %s (%s), %d result(s), signed by key %s\n", rep.Run, rep.Signer, rep.Mode, rep.Results, rep.Fingerprint)
	if rep.Statement != "" {
		fmt.Fprintln(stdout, "note:", rep.Statement)
	}
	switch {
	case rep.ChainChecked:
		fmt.Fprintln(stdout, "checked: the signature, the export's hash, the results file's chain, the seal's place in it, and that the export holds the file's results for the run")
	default:
		fmt.Fprintln(stdout, "checked: the signature and the export's hash (give --chain checkout.jsonl to check the results file too)")
	}
	if *auditPath != "" {
		sha, err := sealedPayloadSha(rec)
		if err != nil {
			fmt.Fprintln(stderr, "naut checkout verify: FAILED:", err)
			return 1
		}
		files, err := sealAuditFiles(*auditPath)
		if err != nil {
			fmt.Fprintln(stderr, "naut checkout verify: FAILED:", err)
			return 1
		}
		// The seal's entry is looked for only among the entries the chain
		// check walked (never a torn last line it set aside), and trusted
		// only when that chain holds: an entry in a journal whose lines were
		// edited, removed or tacked on proves nothing (#1258).
		var hit *audit.Entry
		chain, err := audit.VerifyCopy(files, func(e audit.Entry) {
			if hit == nil && isSealEntry(e, sha) {
				hit = &e
			}
		})
		if err != nil {
			fmt.Fprintln(stderr, "naut checkout verify: FAILED:", err)
			return 1
		}
		if !chain.OK() {
			fmt.Fprintf(stderr, "naut checkout verify: FAILED: the audit journal's own chain is broken at %v; this copy cannot anchor the seal (naut audit verify on the controller's journal says more)\n", chain.Break)
			return 1
		}
		if chain.Entries == 0 {
			fmt.Fprintln(stderr, "naut checkout verify: FAILED: the audit journal holds no complete entry")
			return 1
		}
		if hit == nil {
			fmt.Fprintln(stderr, "naut checkout verify: FAILED: the audit journal has no accepted checkout.seal entry for this record: it is another controller's journal, an older copy that ends before the seal, or the seal was never recorded there")
			return 1
		}
		fmt.Fprintf(stdout, "audit: the seal's entry is in this copy of the journal: %s (seq %d, %s, %s)\n", hit.ID, hit.Seq, hit.User, hit.TS.UTC().Format(time.RFC3339))
		if chain.Start == "" {
			fmt.Fprintf(stdout, "audit: the copy's chain holds from the journal's first entry to seq %d, head %s\n", chain.HeadSeq, chain.Head)
		} else {
			fmt.Fprintf(stdout, "audit: the copy's chain holds from seq %d to seq %d, head %s\n", chain.FirstSeq, chain.HeadSeq, chain.Head)
			fmt.Fprintf(stdout, "not checked: what came before seq %d: this copy starts there\n", chain.FirstSeq)
		}
		if chain.Torn {
			fmt.Fprintln(stdout, "note: the copy ends in a partial line, which was not checked and not searched")
		}
		fmt.Fprintln(stdout, "not checked: that this copy is the controller's journal (anyone can write a chained file): compare the head above with an anchor kept elsewhere (naut audit verify --anchor postgres) or with the controller's own journal")
	}
	if *fp == "" {
		fmt.Fprintln(stdout, "not checked: that this key is the controller's: compare the fingerprint with one you recorded from the controller (--fingerprint)")
	}
	fmt.Fprintln(stdout, checkout.SealNotice)
	return 0
}

// sealedPayloadSha is the hash of a record's payload, as the seal entry and the
// audit entry carry it.
func sealedPayloadSha(record []byte) (string, error) {
	var sr checkout.SealedRecord
	if err := json.Unmarshal(record, &sr); err != nil || len(sr.Payload) == 0 {
		return "", errors.New("not a sealed record")
	}
	return checkout.PayloadSha256(sr.Payload), nil
}

// sealAuditFiles is the journal files --audit names: a directory's
// journal files (audit-YYYYMMDD[-N].jsonl), oldest first, or the one file.
func sealAuditFiles(where string) ([]string, error) {
	fi, err := os.Stat(where)
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() {
		return []string{where}, nil
	}
	files, err := audit.JournalFiles(where)
	if err == nil && len(files) == 0 {
		err = fmt.Errorf("%s holds no audit journal files (audit-YYYYMMDD.jsonl): give the journal's directory, or one of its files", where)
	}
	return files, err
}

// isSealEntry reports whether e is the accepted checkout.seal entry whose
// after.sealSha256 is sha.
func isSealEntry(e audit.Entry, sha string) bool {
	after, _ := e.After.(map[string]any)
	got, _ := after["sealSha256"].(string)
	return e.Action == "checkout.seal" && e.Result == audit.ResultOK && got == sha
}
