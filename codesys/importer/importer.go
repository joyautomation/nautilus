// Package importer turns a PLCopen XML export, as CODESYS writes it, into
// the parts of a nautilus project that are data rather than logic: the data
// types, the global variables and the task schedule. It is the CODESYS leg of
// "nautilus converts between vendors" (#713); docs/design/codesys-interop.md
// has the whole shape.
//
// The rule is the Logix importer's: what has no nautilus form is NOT guessed
// at. It is left out and the report says so, with the reason as a short
// stable key, so a person knows what to fix by hand. Nothing here is silent.
//
// This file covers types, globals and tasks. Program bodies are the next
// slice and read the same Project.
package importer

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/internal/tagfile"
	"github.com/joyautomation/nautilus/lang/plcopen"
	"github.com/joyautomation/nautilus/lang/st"
)

// Options steer an import.
type Options struct {
	// Name is the project name; default the export's own.
	Name string
	// Source names the export in the generated files' headers.
	Source string
}

// Note is one thing the import could not carry, or changed.
type Note struct {
	// Owner is the type, variable, task or POU the note is about; "" for
	// the project.
	Owner string
	// Reason is a short, stable key ("type", "init", "retain", "task",
	// "rename", "addData").
	Reason string
	Text   string
}

func (n Note) String() string {
	if n.Owner == "" {
		return n.Reason + ": " + n.Text
	}
	return n.Owner + ": " + n.Reason + ": " + n.Text
}

// Task is one cyclic task of the export: when it runs and which program
// instances it runs. The manifest is written once the programs are.
type Task struct {
	Resource string
	Name     string
	// Scan is the period in the manifest's spelling ("20ms", "1s").
	Scan string
	// Priority is the export's, carried for the report: nautilus tasks are
	// not prioritised by number.
	Priority  string
	Instances []plcopen.PouInstance
}

// Project is the import's result: files by project-relative path, the task
// schedule and the report.
type Project struct {
	Files map[string][]byte
	Tasks []Task
	Notes []Note
	// Types, Tags and Constants count what was written.
	Types, Tags, Constants int
	// POUs counts the POUs in the export, Imported the ones written.
	POUs, Imported int
	// Retained names the tags that are retained, so the manifest can ask
	// for the retain: section they need.
	Retained []string
}

func (p *Project) note(owner, reason, format string, args ...any) {
	p.Notes = append(p.Notes, Note{Owner: owner, Reason: reason, Text: fmt.Sprintf(format, args...)})
}

// Reasons returns the distinct note reasons with counts, sorted, for the
// one-line summary.
func (p *Project) Reasons() []string {
	n := map[string]int{}
	for _, x := range p.Notes {
		n[x.Reason]++
	}
	keys := make([]string, 0, len(n))
	for k := range n {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = fmt.Sprintf("%s (%d)", k, n[k])
	}
	return out
}

// Import converts the data half of the export.
func Import(f *plcopen.File, opts Options) (*Project, error) {
	if f == nil {
		return nil, fmt.Errorf("importer: no document")
	}
	p := &Project{Files: map[string][]byte{}}
	src := opts.Source
	if src == "" {
		src = "the export"
	}
	im := &importer{p: p, src: src, dropped: map[string]bool{}, enums: map[string]bool{}, qualTags: map[string]bool{}, qual: map[string]string{}, consts: map[string]bool{}}
	im.types(f)
	im.globals(f)
	im.pous(f)
	im.tasks(f)
	im.manifest(f, opts)
	if n := f.CountAddData(); n > 0 {
		p.note("", "addData", "%d vendor addData blocks are kept in the export and not read yet; CODESYS keeps methods, properties, interfaces and some globals and tasks there", n)
	}
	return p, nil
}

type importer struct {
	p   *Project
	src string
	// declared are the data type names the export declares, upper-cased.
	declared map[string]bool
	// qual maps a qualified global ("gvl.name", lower case) to the name it
	// has in nautilus, so a program's GVL.name can be rewritten.
	qual map[string]string
	// qualTags are the names of the tags written (lower case).
	qualTags map[string]bool
	// consts are the global constants written to lib/ (lower case): every
	// program sees them without a declaration, so an external declaration
	// of one would be a duplicate.
	consts map[string]bool
	// fbs are the function blocks the export declares; programFile maps a
	// program (upper-cased) to the file it became.
	fbs         map[string]bool
	refusedFB   map[string]bool
	programFile map[string]string
	// enums maps an enum type's upper-cased name to nothing; a value
	// written Type.Member is read as Type#Member.
	enums map[string]bool
	// localRetain is set when a POU declares VAR RETAIN.
	localRetain bool
	// dropped are declared types the import could not render; anything that
	// names one cannot be rendered either.
	dropped map[string]bool
}

// ─── Types ──────────────────────────────────────────────────────────────

func (im *importer) types(f *plcopen.File) {
	im.declared = map[string]bool{}
	for _, d := range f.DataTypes {
		im.declared[strings.ToUpper(d.Name)] = true
		if d.Base.Kind == "enum" {
			im.enums[strings.ToUpper(d.Name)] = true
		}
	}
	// A type that names a dropped type is dropped too, and that can chain
	// through the declaration order. Find the dropped set silently first,
	// until nothing new drops, then render once with notes on: a dropped
	// type then says why, and so does each type that named it.
	base := len(im.p.Notes)
	for {
		before := len(im.dropped)
		for _, d := range f.DataTypes {
			if _, ok := im.typeExpr(d.Name, d.Base, 1); !ok {
				im.dropped[strings.ToUpper(d.Name)] = true
			}
		}
		if len(im.dropped) == before {
			break
		}
	}
	im.p.Notes = im.p.Notes[:base]
	var b strings.Builder
	var count int
	for _, d := range f.DataTypes {
		expr, ok := im.typeExpr(d.Name, d.Base, 1)
		if !ok {
			continue
		}
		line := "TYPE " + d.Name + " : " + expr
		if d.Init != nil {
			if v, ok := im.initText(d.Init, d.Base); ok {
				line += " := " + v
			} else {
				im.p.note(d.Name, "init", "its initial value is not a single literal; the type starts at zero")
			}
		}
		b.WriteString(line + ";\nEND_TYPE\n\n")
		count++
	}
	body := b.String()
	if count == 0 {
		return
	}
	text := "(* Generated by `naut codesys import` from " + im.src + ": the project's data types.\n   Do not edit; re-run the import. *)\n\n" + body
	if _, err := st.Parse(text); err != nil {
		// A bug here would otherwise write a file nothing can read.
		im.p.note("", "type", "the generated type file does not parse (%v); it was not written", err)
		return
	}
	im.p.Files["lib/codesys_types.st"] = []byte(text)
	im.p.Types = count
}

// typeExpr renders a PLCopen type as ST. ok is false (with a note) when it
// has no nautilus form. depth indents a struct's members.
func (im *importer) typeExpr(owner string, t plcopen.Type, depth int) (string, bool) {
	switch t.Kind {
	case "elementary":
		name := strings.ToUpper(t.Name)
		if !st.IsScalarTypeName(name) {
			im.p.note(owner, "type", "%s is not a nautilus run-time type", t.Name)
			return "", false
		}
		return name, true
	case "derived":
		if !im.declared[strings.ToUpper(t.Name)] {
			im.p.note(owner, "type", "%s is not a type the export declares (a function block or library type?); it is not carried", t.Name)
			return "", false
		}
		if im.dropped[strings.ToUpper(t.Name)] {
			im.p.note(owner, "type", "%s was not imported, so this cannot be", t.Name)
			return "", false
		}
		return t.Name, true
	case "string":
		if t.Length != "" {
			im.p.note(owner, "type", "the STRING length %s is not enforced; nautilus strings have no declared length", t.Length)
		}
		return "STRING", true
	case "wstring":
		im.p.note(owner, "type", "WSTRING is not supported; use STRING")
		return "", false
	case "array":
		if t.Base == nil || len(t.Dims) == 0 {
			im.p.note(owner, "type", "an array with no element type or no dimension")
			return "", false
		}
		base, ok := im.typeExpr(owner, *t.Base, depth)
		if !ok {
			return "", false
		}
		dims := make([]string, len(t.Dims))
		for i, d := range t.Dims {
			dims[i] = d.Lower + ".." + d.Upper
		}
		return "ARRAY[" + strings.Join(dims, ", ") + "] OF " + base, true
	case "struct":
		pad := strings.Repeat("  ", depth)
		var b strings.Builder
		b.WriteString("STRUCT\n")
		for _, m := range t.Members {
			mt, ok := im.typeExpr(owner+"."+m.Name, m.Type, depth+1)
			if !ok {
				return "", false
			}
			fmt.Fprintf(&b, "%s%s : %s", pad, m.Name, mt)
			if m.Init != nil {
				if v, ok := im.initText(m.Init, m.Type); ok {
					b.WriteString(" := " + v)
				} else {
					im.p.note(owner+"."+m.Name, "init", "its initial value is not a single literal; the member starts at zero")
				}
			}
			b.WriteString(";\n")
		}
		b.WriteString(strings.Repeat("  ", depth-1) + "END_STRUCT")
		return b.String(), true
	case "enum":
		parts := make([]string, len(t.Values))
		for i, v := range t.Values {
			parts[i] = v.Name
			if v.Value != "" {
				parts[i] += " := " + v.Value
			}
		}
		out := "(" + strings.Join(parts, ", ") + ")"
		if t.Base != nil {
			if base, ok := im.typeExpr(owner, *t.Base, depth); ok {
				out += " " + base
			}
		}
		return out, true
	case "subrange":
		if t.Base == nil {
			return "", false
		}
		base, ok := im.typeExpr(owner, *t.Base, depth)
		if ok {
			im.p.note(owner, "type", "the subrange %s..%s is not enforced; it is a plain %s", t.Lower, t.Upper, base)
		}
		return base, ok
	case "pointer":
		im.p.note(owner, "type", "a POINTER type is not supported yet (#713)")
		return "", false
	}
	im.p.note(owner, "type", "an empty or unknown type")
	return "", false
}

// simpleInit renders a simple initial value for ST; ok is false for arrays
// and structs. A STRING's value is quoted if the export did not.
func simpleInit(v *plcopen.Value, t plcopen.Type) (string, bool) {
	if v == nil || v.Kind != "simple" {
		return "", false
	}
	if t.Kind == "string" || (t.Kind == "elementary" && strings.EqualFold(t.Name, "STRING")) {
		return quoteString(v.Simple), true
	}
	return v.Simple, true
}

// initText is simpleInit for an importer: an enum's value written
// Type.Member is rewritten to Type#Member, which is how nautilus spells it.
func (im *importer) initText(v *plcopen.Value, t plcopen.Type) (string, bool) {
	out, ok := simpleInit(v, t)
	if !ok {
		return out, ok
	}
	if t.Kind == "derived" && im.enums[strings.ToUpper(t.Name)] {
		if typ, member, dotted := strings.Cut(strings.TrimSpace(out), "."); dotted && strings.EqualFold(typ, t.Name) {
			return t.Name + "#" + member, true
		}
	}
	return out, true
}

// quoteString returns s as a single-quoted ST string, leaving an already
// quoted one alone.
func quoteString(s string) string {
	if len(s) >= 2 && (s[0] == '\'' && s[len(s)-1] == '\'' || s[0] == '"' && s[len(s)-1] == '"') {
		return s
	}
	return "'" + strings.ReplaceAll(strings.ReplaceAll(s, "$", "$$"), "'", "$'") + "'"
}

// ─── Globals ────────────────────────────────────────────────────────────

func (im *importer) globals(f *plcopen.File) {
	var lists []plcopen.VarList
	for _, c := range f.Configurations {
		lists = append(lists, c.GlobalVars...)
		for _, r := range c.Resources {
			lists = append(lists, r.GlobalVars...)
		}
	}
	var tags []tagfile.Tag
	var consts strings.Builder
	used := map[string]string{}
	for _, l := range lists {
		for _, v := range l.Variables {
			if l.Constant {
				if line, ok := im.constant(v); ok {
					consts.WriteString(line)
					im.p.Constants++
					im.consts[strings.ToLower(v.Name)] = true
					if l.Name != "" {
						im.qual[strings.ToLower(l.Name+"."+v.Name)] = v.Name
					}
				}
				continue
			}
			t, ok := im.tag(v, l)
			if !ok {
				continue
			}
			key := strings.ToLower(t.Name)
			if prev, dup := used[key]; dup {
				if l.Name == "" {
					im.p.note(v.Name, "rename", "declared twice (also in %s); the second is left out", prev)
					continue
				}
				t.Name = l.Name + "_" + t.Name
				for n := 2; used[strings.ToLower(t.Name)] != ""; n++ {
					t.Name = fmt.Sprintf("%s_%s_%d", l.Name, v.Name, n)
				}
				key = strings.ToLower(t.Name)
				im.p.note(v.Name, "rename", "also declared in %s; imported as %s, and a program's %s.%s becomes %s", prev, t.Name, l.Name, v.Name, t.Name)
			}
			if prevList := l.Name; prevList != "" {
				used[key] = prevList
			} else {
				used[key] = "an unnamed list"
			}
			tags = append(tags, t)
			im.qualTags[strings.ToLower(t.Name)] = true
			if l.Name != "" {
				im.qual[strings.ToLower(l.Name+"."+v.Name)] = t.Name
			}
			if t.Retain {
				im.p.Retained = append(im.p.Retained, t.Name)
			}
		}
	}
	if len(tags) > 0 {
		raw, err := tagfile.Render([]string{
			"Generated by `naut codesys import` from " + im.src + ": the project's global variables.",
			"Do not edit; re-run the import.",
		}, tags)
		if err != nil {
			im.p.note("", "tag", "the tag file was not written: %v", err)
		} else {
			im.p.Files["tags/codesys.yaml"] = raw
			im.p.Tags = len(tags)
		}
	}
	if im.p.Constants > 0 {
		im.p.Files["lib/codesys_constants.st"] = []byte("(* Generated by `naut codesys import` from " + im.src + ": the project's global constants.\n   Do not edit; re-run the import. *)\n\nVAR_GLOBAL CONSTANT\n" + consts.String() + "END_VAR\n")
	}
	sort.Strings(im.p.Retained)
	if n := len(im.p.Retained); n > 0 {
		// Without the section nothing is kept: the tags load, then forget
		// their values on every restart. Say so where the person will read it.
		im.p.note("", "retain", "%d retained tags (%s) are only kept across a restart because nautilus.yaml has a retain: section (`retain: {}`); keep that line, or nothing is kept", n, strings.Join(im.p.Retained, ", "))
	}
}

// constant renders one global constant, "  Name : TYPE := value;\n".
func (im *importer) constant(v plcopen.Variable) (string, bool) {
	typ, ok := im.typeExpr(v.Name, v.Type, 1)
	if !ok {
		return "", false
	}
	if v.Init == nil || v.Init.Kind != "simple" {
		im.p.note(v.Name, "init", "a constant with no single literal value is left out")
		return "", false
	}
	init, _ := simpleInit(v.Init, v.Type)
	return fmt.Sprintf("  %s : %s := %s;\n", v.Name, typ, init), true
}

// tag turns one global variable into a tag-file row.
func (im *importer) tag(v plcopen.Variable, l plcopen.VarList) (tagfile.Tag, bool) {
	t := tagfile.Tag{Name: v.Name, Role: "state", Desc: v.Doc}
	if v.Address != "" {
		im.p.note(v.Name, "address", "the direct address %s is not carried: bind the tag to a driver in the manifest", v.Address)
	}
	if l.Persistent {
		t.Retain = true
		im.p.note(v.Name, "retain", "PERSISTENT also survives a program download in CODESYS; nautilus keeps it across a restart (retain), not across a deploy")
	} else if l.Retain {
		t.Retain = true
	}
	switch v.Type.Kind {
	case "elementary":
		name := strings.ToUpper(v.Type.Name)
		if name == "TIME" {
			t.Type = "TIME"
			t.Init = "T#0s"
			if v.Init != nil {
				if lit := strings.TrimSpace(v.Init.Simple); v.Init.Kind == "simple" && isTimeLiteral(lit) {
					t.Init = lit
				} else {
					im.p.note(v.Name, "init", "its initial value %q is not a time literal nautilus reads; it starts at T#0s", describe(v.Init))
				}
			}
			return t, true
		}
		zero, ok := scalarZero(name)
		if !ok {
			im.p.note(v.Name, "type", "a tag of type %s is not carried yet", v.Type.Name)
			return t, false
		}
		t.Type = name // typed, or an untyped numeric init would be a REAL
		t.Init = zero
		if v.Init != nil {
			if x, ok := scalarInit(name, v.Init); ok {
				t.Init = x
			} else {
				im.p.note(v.Name, "init", "its initial value %q is not a literal nautilus reads; it starts at zero", describe(v.Init))
			}
		}
	case "string":
		t.Type = "STRING"
		t.Init = ""
		if v.Type.Length != "" {
			im.p.note(v.Name, "type", "the STRING length %s is not enforced; nautilus strings have no declared length", v.Type.Length)
		}
		if v.Init != nil {
			if x, ok := scalarInit("STRING", v.Init); ok {
				t.Init = x
			}
		}
	case "derived":
		if !im.declared[strings.ToUpper(v.Type.Name)] {
			im.p.note(v.Name, "type", "%s is not a type the export declares (a function block or library type?); the variable is not carried", v.Type.Name)
			return t, false
		}
		if im.dropped[strings.ToUpper(v.Type.Name)] {
			im.p.note(v.Name, "type", "%s was not imported, so the variable is not carried", v.Type.Name)
			return t, false
		}
		t.Type = v.Type.Name
		if v.Init != nil {
			im.p.note(v.Name, "init", "an initial value on a %s tag is not carried yet; it starts at the type's own default", v.Type.Name)
		}
	case "array":
		typ, ok := im.typeExpr(v.Name, v.Type, 1)
		if !ok {
			return t, false
		}
		t.Type = typ
		if v.Init != nil {
			im.p.note(v.Name, "init", "an array's initial values are not carried yet; it starts at zero")
		}
	default:
		im.p.note(v.Name, "type", "a global of this type is not carried yet")
		return t, false
	}
	return t, true
}

func describe(v *plcopen.Value) string {
	if v == nil {
		return ""
	}
	if v.Kind == "simple" {
		return v.Simple
	}
	return v.Kind
}

func isTimeLiteral(s string) bool {
	_, ok := scanOf(s)
	return ok
}

// scalarZero is the zero a typed scalar tag starts at.
func scalarZero(name string) (any, bool) {
	switch name {
	case "BOOL":
		return false, true
	case "SINT", "INT", "DINT", "LINT", "USINT", "UINT", "UDINT", "ULINT", "BYTE", "WORD", "DWORD", "LWORD":
		return int64(0), true
	case "REAL", "LREAL":
		return 0.0, true
	case "STRING":
		return "", true
	}
	return nil, false
}

// scalarInit reads a simple literal as the tag file's scalar: a bool, an
// integer or float, or a string with its $ escapes decoded.
func scalarInit(typ string, v *plcopen.Value) (any, bool) {
	if v.Kind != "simple" {
		return nil, false
	}
	s := strings.TrimSpace(v.Simple)
	switch typ {
	case "BOOL":
		switch strings.ToUpper(s) {
		case "TRUE", "1", "BOOL#TRUE":
			return true, true
		case "FALSE", "0", "BOOL#FALSE":
			return false, true
		}
	case "REAL", "LREAL":
		if _, rest, ok := strings.Cut(s, "#"); ok && !strings.ContainsAny(s[:len(s)-len(rest)], "0123456789") {
			s = rest // REAL#1.5
		}
		if x, err := strconv.ParseFloat(strings.ReplaceAll(s, "_", ""), 64); err == nil {
			return x, true
		}
	case "STRING":
		return unquoteString(s), true
	default:
		if x, ok := parseInt(s); ok {
			return x, true
		}
	}
	return nil, false
}

// parseInt reads an IEC integer literal: 42, -7, 16#FF, 2#1010, 8#17, with
// an optional type prefix (INT#5, DINT#16#FF) and underscores.
func parseInt(s string) (int64, bool) {
	s = strings.ReplaceAll(s, "_", "")
	// Drop a type prefix: a leading word followed by '#'.
	if i := strings.Index(s, "#"); i > 0 {
		if w := s[:i]; !strings.ContainsAny(w, "0123456789") || strings.HasPrefix(strings.ToUpper(w), "INT") {
			s = s[i+1:]
		}
	}
	base := 10
	if i := strings.Index(s, "#"); i > 0 {
		switch s[:i] {
		case "16":
			base = 16
		case "8":
			base = 8
		case "2":
			base = 2
		default:
			return 0, false
		}
		s = s[i+1:]
	}
	x, err := strconv.ParseInt(s, base, 64)
	return x, err == nil
}

// unquoteString strips the quotes of an ST string literal and decodes its $
// escapes: $$ $' $" $L $N $P $R $T and $hh.
func unquoteString(s string) string {
	if len(s) >= 2 && (s[0] == '\'' && s[len(s)-1] == '\'' || s[0] == '"' && s[len(s)-1] == '"') {
		s = s[1 : len(s)-1]
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '$' || i+1 >= len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		switch c := s[i]; c {
		case '$', '\'', '"':
			b.WriteByte(c)
		case 'L', 'l', 'N', 'n':
			b.WriteByte('\n')
		case 'P', 'p':
			b.WriteByte('\f')
		case 'R', 'r':
			b.WriteByte('\r')
		case 'T', 't':
			b.WriteByte('\t')
		default:
			if i+1 < len(s) {
				if x, err := strconv.ParseUint(s[i:i+2], 16, 8); err == nil {
					b.WriteByte(byte(x))
					i++
					continue
				}
			}
			b.WriteByte('$')
			b.WriteByte(c)
		}
	}
	return b.String()
}

// ─── Tasks ──────────────────────────────────────────────────────────────

func (im *importer) tasks(f *plcopen.File) {
	for _, c := range f.Configurations {
		for _, r := range c.Resources {
			for _, t := range r.Tasks {
				owner := r.Name + "/" + t.Name
				if t.Single != "" {
					im.p.note(owner, "task", "an event task (single=%q) is not supported; its programs are not scheduled", t.Single)
					continue
				}
				scan, ok := scanOf(t.Interval)
				if !ok {
					if t.Interval == "" {
						im.p.note(owner, "task", "a free-running task (no interval) is not supported; its programs are not scheduled")
					} else {
						im.p.note(owner, "task", "the interval %q is not a time literal nautilus reads; its programs are not scheduled", t.Interval)
					}
					continue
				}
				if t.Priority != "" {
					im.p.note(owner, "task", "priority %s is not carried: nautilus tasks run in the order the manifest lists them", t.Priority)
				}
				im.p.Tasks = append(im.p.Tasks, Task{Resource: r.Name, Name: t.Name, Scan: scan, Priority: t.Priority, Instances: t.Instances})
			}
		}
	}
}

// scanOf turns an IEC TIME literal (T#20ms, T#1s500ms, TIME#2m) into the
// manifest's scan spelling. ok is false for anything it cannot read exactly.
func scanOf(lit string) (string, bool) {
	s := strings.TrimSpace(lit)
	u := strings.ToUpper(s)
	switch {
	case strings.HasPrefix(u, "TIME#"):
		s = s[5:]
	case strings.HasPrefix(u, "T#"):
		s = s[2:]
	default:
		return "", false
	}
	s = strings.ReplaceAll(strings.ToLower(s), "_", "")
	if s == "" {
		return "", false
	}
	var totalUs int64
	for s != "" {
		i := 0
		for i < len(s) && (s[i] >= '0' && s[i] <= '9' || s[i] == '.') {
			i++
		}
		if i == 0 || i == len(s) {
			return "", false
		}
		num, err := strconv.ParseFloat(s[:i], 64)
		if err != nil {
			return "", false
		}
		j := i
		for j < len(s) && s[j] >= 'a' && s[j] <= 'z' {
			j++
		}
		var unit float64
		switch s[i:j] {
		case "d":
			unit = 86400e6
		case "h":
			unit = 3600e6
		case "m":
			unit = 60e6
		case "s":
			unit = 1e6
		case "ms":
			unit = 1e3
		case "us":
			unit = 1
		default:
			return "", false
		}
		totalUs += int64(num*unit + 0.5)
		s = s[j:]
	}
	switch {
	case totalUs <= 0:
		return "", false
	case totalUs%1000000 == 0:
		return fmt.Sprintf("%ds", totalUs/1000000), true
	case totalUs%1000 == 0:
		return fmt.Sprintf("%dms", totalUs/1000), true
	}
	return fmt.Sprintf("%dus", totalUs), true
}
