package importer

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/lang/lint"
	"github.com/joyautomation/nautilus/lang/st"
	"github.com/joyautomation/nautilus/logix/pragma"
)

// scope is where a routine's operands resolve: the program's own tags
// over the controller's, or an Add-On Instruction's parameters and
// locals and nothing else.
type scope struct {
	owner  string // "Program/Routine" or "AOI:Name"
	local  map[string]*l5x.Tag
	params map[string]*l5x.Parameter
	ctrl   map[string]*l5x.Tag
	// blockOwner maps a timer/counter instance (lower-cased) to the
	// routine that runs its instruction, for a program whose routines
	// share program tags.
	blockOwner map[string]string
	// promoted renames program tags to <Program>_<Tag> controller tags,
	// for a program with more than one routine.
	promoted string
	// only, when set, limits promoted to these program tags (lower-cased):
	// a program of one routine promotes the structures that start at values
	// (promotedStructs).
	only map[string]bool
	// im types a controller alias tag through its target (alias.go); nil
	// in an Add-On Instruction, which has no alias tags.
	im *importer
	// routine is the routine being imported (nil in an Add-On
	// Instruction's scope): sharedInstance looks at the others.
	routine *l5x.Routine
	// named are the program tags (lower-cased) a rung or statement looked
	// up, declared or folded into another form (a one-shot's storage bit):
	// declareUnused leaves them be.
	named map[string]bool
	// everyScan: the routine runs on every scan of a continuous or
	// periodic task (its program's main routine, or one the dispatcher
	// calls), so a block in it is called every scan (aoisnap.go).
	everyScan bool
	// enableOut: an Add-On Instruction scope whose EnableOut is the
	// block's ENO (aoiEnableOut): a body naming EnableOut names ENO.
	enableOut bool
	// held are the inputs (lower-cased) each Add-On Instruction instance
	// (lower-cased) keeps at its stored value in a ladder routine: a call
	// passes the instance's own parameter (noteHeld).
	held map[string]map[string]bool
	// resetRES are the counters whose RES folds into their R: the pragma
	// reset: RES keeps that form (localPragma), and a note says so.
	resetRES []string
	// resetAfter are the timers whose RES after their TON folds into their
	// Reset (selfReset): the pragma reset: after keeps that place.
	resetAfter []string
}

// found is one resolved operand base.
type found struct {
	tag   *l5x.Tag
	param *l5x.Parameter
	ext   bool // a controller tag (VAR_EXTERNAL), not a local
	name  string
	dtype string
	dims  string
	// refused is why the operand cannot be carried: an alias tag nautilus
	// cannot type (alias.go), or a promoted name that is already a
	// controller tag's. An operand naming it is refused with this, by
	// name, never carried as something else.
	refused *refusal
}

func (s *scope) lookup(base string) *found {
	k := strings.ToLower(base)
	if p, ok := s.params[k]; ok {
		f := &found{param: p, name: l5x.Ident(p.Name), dtype: p.DataType, dims: dimText(p.Dimension)}
		if s.enableOut && strings.EqualFold(p.Name, "EnableOut") {
			f.name = "ENO"
		}
		return f
	}
	if t, ok := s.local[k]; ok {
		if s.named == nil {
			s.named = map[string]bool{}
		}
		s.named[k] = true
		f := &found{tag: t, name: l5x.Ident(t.Name), dtype: t.DataType, dims: t.Dimensions}
		if s.promotes(t) {
			f.name = l5x.Ident(s.promoted) + "_" + f.name
			f.ext = true
			// The promoted name must be the program tag's alone: a
			// controller tag already named so would silently become the
			// same tag, and a write-back would put both on one.
			if c, clash := s.ctrl[strings.ToLower(f.name)]; clash {
				f.refused = refuse("collision", "program tag %s becomes controller tag %s, which the export already has (%s); rename one of them in Logix and export again", t.Name, f.name, c.Name)
				return f
			}
		}
		if t.AliasFor != "" {
			f.refused = refuse("alias", "%s is a program-scoped alias tag (of %s); nautilus binds an alias on a controller tag", t.Name, t.AliasFor)
		}
		return f
	}
	if t, ok := s.ctrl[k]; ok {
		f := &found{tag: t, ext: true, name: l5x.Ident(t.Name), dtype: t.DataType, dims: t.Dimensions}
		if t.AliasFor != "" && s.im != nil {
			// An alias tag has no DataType in an export: its target's.
			f.dtype, f.dims, f.refused = s.im.aliasType(t)
		}
		return f
	}
	return nil
}

func dimText(d int) string {
	if d <= 0 {
		return ""
	}
	return fmt.Sprint(d)
}

// decl is one declaration the emitted POU needs.
type decl struct {
	Name, Type, Init string
	Section          string // VAR_EXTERNAL | VAR | VAR_INPUT | VAR_OUTPUT | VAR_IN_OUT
	Comment          string
	// Desc is the tag's Logix description, written after Comment as the
	// declaration's trailing comment (describe).
	Desc string
	// Pragma is the (* @logix ... *) text written on the line above, "" for none.
	Pragma string
	// ranTON: a TON call has run this timer (or an element of this array)
	// as a plain TON, so it cannot become a TONR for another call.
	ranTON bool
}

// pou is one emitted POU: a PROGRAM per routine, a FUNCTION_BLOCK per
// Add-On Instruction.
type pou struct {
	kind   string // "PROGRAM" | "FUNCTION_BLOCK"
	name   string
	header []string // comment lines under the POU line
	pragma string   // the (* @logix ... *) text on the line above the POU line
	// aoi and lost: for a block, the definition it comes from and the names
	// of its local tags no declaration was made for (not-carried).
	aoi      *l5x.AddOnInstruction
	lost     map[string]bool
	decls    []*decl
	declIdx  map[string]*decl
	rungs    []outRung
	lowered  []lowered // what each rung carried as ladder became (net.go)
	stText   string    // an ST routine's text, identifiers mapped
	complete bool
	// gap says why an Add-On Instruction is not carried whole (a scan hook
	// the import drops), "" when nothing is lost that way.
	gap      string
	total    int
	imported int
	// verbatim counts the imported rungs kept as Logix text.
	verbatim int
	// latchReads counts an FBD routine's reads a nautilus run sees
	// differently from Logix (fbd.go).
	latchReads int
	// src and sc: for a ladder routine, the Logix routine and its scope;
	// notLadder: its rungs kept as Logix text (true) or as a comment
	// (false), by index; selfCheck: why the self-check marked it not
	// complete (selfcheck.go).
	src       *l5x.Routine
	sc        *scope
	notLadder map[int]bool
	selfCheck string
}

// markSource records that source rung i is kept as Logix text (kept) or as
// a comment, not lowered to ladder.
func (p *pou) markSource(i int, kept bool) {
	if p.notLadder == nil {
		p.notLadder = map[int]bool{}
	}
	p.notLadder[i] = kept
}

type outRung struct {
	Name    string
	Comment string   // the header's (* … *)
	Lines   []string // // lines above the rung
	Body    string
	// Skipped is a rung kept as a comment only: Body is the Logix text.
	Skipped string // the reason
}

func (p *pou) declare(d decl) {
	if p.declIdx == nil {
		p.declIdx = map[string]*decl{}
	}
	k := strings.ToLower(d.Section + ":" + d.Name)
	if _, ok := p.declIdx[k]; ok {
		return
	}
	dd := d
	p.declIdx[k] = &dd
	p.decls = append(p.decls, &dd)
}

type declGroup struct {
	sec   string
	decls []*decl
}

// sections groups the declarations into the VAR blocks a POU writes. A
// program's sit in sectionOrder. An Add-On Instruction's parameters keep
// their DEFINITION order, a block re-opened wherever the usage changes
// (VAR_INPUT, VAR_OUTPUT, VAR_INPUT again): an instance's data is
// positional in Logix, so the order the export gave is the order a
// download must give back.
func (p *pou) sections() []declGroup {
	var out []declGroup
	isParam := func(s string) bool { return s == "VAR_INPUT" || s == "VAR_OUTPUT" || s == "VAR_IN_OUT" }
	if p.kind == "FUNCTION_BLOCK" {
		for _, d := range p.decls {
			if !isParam(d.Section) {
				continue
			}
			if n := len(out); n > 0 && out[n-1].sec == d.Section {
				out[n-1].decls = append(out[n-1].decls, d)
			} else {
				out = append(out, declGroup{sec: d.Section, decls: []*decl{d}})
			}
		}
	}
	for _, sec := range sectionOrder {
		if p.kind == "FUNCTION_BLOCK" && isParam(sec) {
			continue
		}
		var ds []*decl
		for _, d := range p.decls {
			if d.Section == sec {
				ds = append(ds, d)
			}
		}
		if len(ds) > 0 {
			out = append(out, declGroup{sec: sec, decls: ds})
		}
	}
	return out
}

var sectionOrder = []string{"VAR_INPUT", "VAR_OUTPUT", "VAR_IN_OUT", "VAR_EXTERNAL", "VAR"}

// ldPragma is the first line of every ladder file the import writes: an
// @allow pragma above the POU, so it covers the file, switching off every
// ladder structure rule (lang/lint, #561). The vendor's rungs come across
// as they were written — two coils on one tag, literal trip points, rungs
// with no comment — and an import that warns on every routine would bury
// what `naut check` says about the import itself. The reason says where
// the rungs came from and how to have them linted: delete the line.
func (im *importer) ldPragma() string {
	var ids []string
	for _, r := range lint.Rules {
		if strings.HasPrefix(r.ID, "LD") {
			ids = append(ids, r.ID)
		}
	}
	src := im.opts.Source
	if src == "" {
		src = "the " + im.file.Controller.Name + " export"
	}
	return fmt.Sprintf("(* @allow %s: imported from %s by `naut logix import`; delete this line to lint it *)",
		strings.Join(ids, " "), safeComment(src))
}

// writeHeader writes the POU line, its header comment and its VAR
// sections: everything ahead of the body.
func (p *pou) writeHeader(b *strings.Builder) {
	if p.pragma != "" {
		fmt.Fprintf(b, "(* %s *)\n", p.pragma)
	}
	fmt.Fprintf(b, "%s %s\n", p.kind, p.name)
	if len(p.header) > 0 {
		b.WriteString("(* ")
		for i, line := range p.header {
			if i > 0 {
				b.WriteString("   ")
			}
			b.WriteString(line)
			if i < len(p.header)-1 {
				b.WriteString("\n")
			}
		}
		b.WriteString(" *)\n")
	}
	for _, g := range p.sections() {
		sec, ds := g.sec, g.decls
		if sec == "VAR_EXTERNAL" {
			sort.Slice(ds, func(i, j int) bool { return strings.ToLower(ds[i].Name) < strings.ToLower(ds[j].Name) })
		}
		fmt.Fprintf(b, "%s\n", sec)
		width := 0
		for _, d := range ds {
			if len(d.Name) > width {
				width = len(d.Name)
			}
		}
		for _, d := range ds {
			if d.Pragma != "" {
				fmt.Fprintf(b, "    (* %s *)\n", d.Pragma)
			}
			fmt.Fprintf(b, "    %-*s : %s", width, d.Name, d.Type)
			if d.Init != "" {
				fmt.Fprintf(b, " := %s", d.Init)
			}
			b.WriteString(";")
			b.WriteString(d.trailing())
			b.WriteString("\n")
		}
		b.WriteString("END_VAR\n")
	}
}

func (p *pou) source(pragma string) []byte {
	var b strings.Builder
	if pragma != "" {
		b.WriteString(pragma + "\n")
	}
	p.writeHeader(&b)
	b.WriteString("LD\n")
	for i, r := range p.rungs {
		if i > 0 {
			b.WriteString("\n")
		}
		for _, line := range r.Lines {
			fmt.Fprintf(&b, "  // %s\n", line)
		}
		// The writer refuses a source holding this form (logix/writer/incomplete.go knows only "// not imported (NAME"): change one, change both.
		if r.Skipped != "" {
			fmt.Fprintf(&b, "  // not imported (%s): %s\n", r.Skipped, r.Body)
			continue
		}
		if r.Comment != "" {
			fmt.Fprintf(&b, "  RUNG %s (* %s *)\n", r.Name, r.Comment)
		} else {
			fmt.Fprintf(&b, "  RUNG %s\n", r.Name)
		}
		if r.Body != "" { // an empty rung has no body
			fmt.Fprintf(&b, "    %s\n", r.Body)
		}
	}
	b.WriteString("END_LD\n")
	fmt.Fprintf(&b, "END_%s\n", p.kind)
	return []byte(b.String())
}

func safeComment(s string) string {
	s = strings.ReplaceAll(s, "*)", "* )")
	s = strings.ReplaceAll(s, "(*", "( *")
	return strings.TrimSpace(s)
}

// rungComment splits a Logix rung comment into the header's one-liner
// or the // lines above the rung.
func rungComment(text string) (header string, lines []string) {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if text == "" {
		return "", nil
	}
	if !strings.Contains(text, "\n") && !strings.Contains(text, "*)") && !strings.Contains(text, "(*") && len(text) <= 72 {
		return text, nil
	}
	return "", strings.Split(text, "\n")
}

// ── programs ────────────────────────────────────────────────────────────────

var blockInstr = map[string]bool{"TON": true, "TOF": true, "RTO": true, "CTU": true, "CTD": true, "MSG": true}

// progFile is one imported routine: the file it became and where it was.
// Unscheduled is a routine the program's dispatcher never calls: imported,
// but in no task.
type progFile struct {
	File, Program, Routine string
	Unscheduled            bool
	// At is the routine's JSR on a dispatcher's sheet.
	At *jsrAt
}

type jsrAt struct{ Sheet, X, Y int }

// progRecord is what target.logix.programs says about one Logix program:
// its main routine, a dispatcher's sheets, its routines' files, and the
// program tags its files declare (VAR) themselves.
type progRecord struct {
	Name, Main string
	// Protected are the program's source-protected routines, which have no file.
	Protected []string
	// Split: the program became more than one nautilus program, or its
	// main routine is a dispatcher with no file.
	Split      bool
	Dispatcher *dispatchSheets
	Files      []progFile
	// Vars are the program tags a file declares as VAR (a block instance),
	// lower-cased: the tag file does not declare them again.
	Vars map[string]bool
	// unused declares, in a program of one ladder or ST file, the program
	// tags no rung or statement names, and writes the file again. It runs
	// only when the project records no programs (im.record): then the tag
	// file carries them instead (#1877). In a program of another shape
	// (more than one routine, a dispatcher, an FBD routine) it notes
	// them by name: declaring them there is not done yet.
	unused func()
}

type dispatchSheets struct {
	Sheets            int
	Descriptions      map[int]string
	Size, Orientation string
	TextBoxes         []dispatchText
}

// dispatchText is a text box on a dispatcher's sheet.
type dispatchText struct {
	Sheet, X, Y int
	Text        string
}

// importProgram emits one POU per routine and returns their files.
func (im *importer) importProgram(prog *l5x.Program, task *l5x.Task) ([]progFile, *progRecord) {
	rec := &progRecord{Name: prog.Name, Main: prog.MainRoutineName, Vars: map[string]bool{}}
	for _, e := range prog.EncodedRoutines {
		if e.Name != "" { // one with no name cannot be listed: the note says it
			rec.Protected = append(rec.Protected, e.Name)
		}
	}
	local := map[string]*l5x.Tag{}
	for _, t := range prog.Tags {
		local[strings.ToLower(t.Name)] = t
	}
	var logic []*l5x.Routine
	// A main routine that only calls the others (an FBD sheet of JSRs) is
	// not logic of its own: its calls are the program's order (the
	// manifest's task list), and a routine it never calls is in no task.
	var order []string
	var at map[string]*jsrAt
	for _, r := range prog.Routines {
		if r.Type == "FBD" && strings.EqualFold(r.Name, prog.MainRoutineName) {
			if body, err := l5x.ParseFBD(r); err == nil && isDispatcher(body, prog.Routines) {
				order = dispatchOrder(body)
				rec.Dispatcher = &dispatchSheets{Sheets: len(body.Sheets), Descriptions: map[int]string{}, Size: body.SheetSize, Orientation: body.SheetOrientation}
				for _, sh := range body.Sheets {
					if sh.Description != "" {
						rec.Dispatcher.Descriptions[sh.Number] = sh.Description
					}
					for _, el := range sh.Elements {
						if el.Kind == "TextBox" {
							rec.Dispatcher.TextBoxes = append(rec.Dispatcher.TextBoxes, dispatchText{sh.Number, el.X, el.Y, strings.TrimSpace(el.Text)})
						}
					}
				}
				at = dispatchPlaces(body)
				im.proj.RoutineResults = append(im.proj.RoutineResults, RoutineResult{
					Program: prog.Name, Routine: r.Name, Language: "fbd", Complete: true,
					Reasons: []string{"dispatcher: its JSRs are the task's program order; no file of its own"},
				})
				im.proj.note(prog.Name+"/"+r.Name, -1, "dispatcher", fmt.Sprintf("the main routine only calls the others (%d JSRs): their order is the program's task order", len(order)))
				continue
			}
		}
		if r.Type == "RLL" || r.Type == "ST" || r.Type == "FBD" {
			logic = append(logic, r)
		} else {
			im.proj.note(prog.Name+"/"+r.Name, -1, r.Type, "routine type has no nautilus import yet")
		}
	}
	if order != nil {
		logic = byDispatch(logic, order)
	}
	// A source-protected routine is a routine too: it shares the program's
	// tags with the others, which therefore become the project's.
	multi := len(logic)+len(prog.EncodedRoutines) > 1
	var starts map[string]bool
	if !multi {
		starts = im.promotedStructs(prog)
		why := ""
		if !im.soleProgram() {
			why = "the project has more than one program"
		}
		if len(starts) > 0 && why == "" {
			if im.starts == nil {
				im.starts = map[string]map[string]bool{}
			}
			im.starts[prog.Name] = starts
		} else {
			for _, t := range prog.Tags {
				// (An idle timer's loss is said by noteLostPresets.)
				// (An array the program's VAR declares with its values is
				// not lost.)
				_, carried := varList(t.Value, t.DataType, t.Dimensions)
				carried = carried && len(logic) == 1 && logic[0].Type != "FBD"
				if starts[strings.ToLower(t.Name)] && !carried && !strings.EqualFold(t.DataType, "TIMER") {
					im.proj.note(prog.Name, -1, "init", t.Name+" ("+logixTypeOf(t)+"): the export's start values are not carried, as "+why+"; the tag starts at zero")
				}
			}
			starts = nil
		}
	}
	owners := map[string]string{}
	for _, r := range logic {
		if r.Type != "RLL" {
			continue
		}
		for _, rg := range r.Rungs {
			terms, err := l5x.ParseRung(rg.Text)
			if err != nil {
				continue
			}
			walkTerms(terms, func(in *l5x.Instr) {
				if blockInstr[strings.ToUpper(in.Mnemonic)] && len(in.Args) > 0 {
					k := strings.ToLower(in.Args[0])
					if _, taken := owners[k]; !taken {
						owners[k] = r.Name
					}
				}
			})
		}
	}
	var files []progFile
	var scopes []*scope
	for _, r := range logic {
		sc := &scope{owner: prog.Name + "/" + r.Name, local: local, ctrl: im.ctrl, blockOwner: owners, im: im, routine: r}
		sc.everyScan = task != nil && (task.Type == "CONTINUOUS" || task.Type == "PERIODIC") &&
			(strings.EqualFold(r.Name, prog.MainRoutineName) || order != nil && calls(order, r.Name))
		name := l5x.Ident(prog.Name)
		if multi {
			sc.promoted = prog.Name
			name = l5x.Ident(prog.Name) + "_" + l5x.Ident(r.Name)
		} else if len(starts) > 0 {
			sc.promoted, sc.only = prog.Name, starts
		}
		scopes = append(scopes, sc)
		p := &pou{kind: "PROGRAM", name: name}
		var file, lang string
		var reasons, kinds []string
		var merged int
		switch r.Type {
		case "ST":
			im.lowerST(sc, r, p)
			file, lang = im.fileName(name, ".st"), "st"
			im.proj.Files[file] = p.stSource(r.Text)
		case "FBD":
			// A block's backing tag is the file's own (a named wire, or an
			// instance it declares), so the tag file does not declare it.
			if body, err := l5x.ParseFBD(r); err == nil {
				for _, sh := range body.Sheets {
					for _, el := range sh.Elements {
						if (el.Kind == "Block" || el.Kind == "AddOnInstruction") && el.Operand != "" {
							rec.Vars[strings.ToLower(l5x.Ident(el.Operand))] = true
						}
					}
				}
			}
			fl := im.lowerFBD(sc, r, p)
			file, lang = im.fileName(name, ".fbd"), "fbd"
			im.proj.Files[file] = im.fbdSource(p, fl)
			reasons, kinds, merged = fl.refused, fl.kinds, len(fl.merged)
		default:
			im.lowerRoutine(sc, r, p)
			file, lang = im.fileName(name, ".ld"), "ld"
			im.proj.Files[file] = p.source(im.ldPragma())
			im.ladders = append(im.ladders, ladderFile{file, sc.owner, p})
			if !p.complete {
				reasons = []string{fmt.Sprintf("%d of %d rungs carried", p.imported, p.total)}
				if p.selfCheck != "" {
					reasons = append(reasons, "self-check: "+p.selfCheck)
				}
			}
		}
		if !multi && order == nil && (lang == "ld" || lang == "st") {
			rec.unused = func() {
				unit := "rung"
				if lang == "st" {
					unit = "statement"
				}
				if !im.declareUnused(sc, prog.Tags, p, unit) {
					return
				}
				if lang == "st" {
					im.proj.Files[file] = p.stSource(r.Text)
				} else {
					im.proj.Files[file] = p.source(im.ldPragma())
				}
			}
		}
		for _, d := range p.decls {
			if d.Section == "VAR" {
				rec.Vars[strings.ToLower(d.Name)] = true
			}
		}
		im.noteLiteralNames(sc.owner, p)
		pf := progFile{File: file, Program: prog.Name, Routine: r.Name, At: at[strings.ToLower(r.Name)]}
		if order != nil && !calls(order, r.Name) {
			pf.Unscheduled = true
			im.proj.note(prog.Name+"/"+r.Name, -1, "unscheduled", "the main routine never calls it: imported, in no task")
		}
		files = append(files, pf)
		im.proj.RoutineResults = append(im.proj.RoutineResults, RoutineResult{
			Program: prog.Name, Routine: r.Name, File: file, Language: lang, Complete: p.complete, Reasons: reasons, LatchReads: p.latchReads, LayoutMerged: merged, kinds: kinds,
		})
	}
	if multi {
		im.proj.note(prog.Name, -1, "promoted", fmt.Sprintf("%d routines: the program's tags become controller tags named %s_<Tag>, one PROGRAM per routine", len(logic)+len(prog.EncodedRoutines), l5x.Ident(prog.Name)))
	}
	rec.Split = multi || order != nil
	rec.Files = files
	if rec.unused == nil && len(logic) > 0 {
		rec.unused = func() { im.noteUnused(prog, scopes, rec) }
	}
	return files, rec
}

// declareUnused declares in p, the program's one file (or a ladder Add-On
// Instruction's FUNCTION_BLOCK, for its local tags), each tag of tags
// no rung or statement names, in export order, as an operand naming it
// would (type, initial value, description, Logix attributes): a
// write-back must give the program every tag it had (#1877). One that
// cannot be declared (an alias, a type nautilus lacks) is noted by name,
// never left out without a word. It reports whether it declared any.
// unit is what in the logic names a tag: "rung", "statement" or "block",
// for the notes.
func (im *importer) declareUnused(sc *scope, tags []*l5x.Tag, p *pou, unit string) bool {
	added := false
	for _, t := range tags {
		if sc.named[strings.ToLower(t.Name)] {
			continue
		}
		// The block is here without this local: a write that sends the
		// block would take it out of the controller's (not-carried).
		markLost := func(p *pou) {
			if p.aoi == nil {
				return
			}
			if p.lost == nil {
				p.lost = map[string]bool{}
			}
			p.lost[strings.ToLower(t.Name)] = true
			p.pragma = aoiPragmaText(p.aoi, im.sealedLocals(p.aoi, p.lost))
		}
		f := sc.lookup(t.Name)
		if f == nil || f.tag != t {
			continue
		}
		if _, ok := p.declIdx[strings.ToLower("VAR:"+f.name)]; ok {
			// Declared already: as itself, or as another tag whose name
			// spells the same (Exit becomes Exit_, beside a tag Exit_).
			for _, o := range tags {
				if o != t && strings.EqualFold(l5x.Ident(o.Name), f.name) {
					im.proj.note(sc.owner, -1, "tag", fmt.Sprintf("%s: no %s names it, and it is not carried: its nautilus name %s is %s's", t.Name, unit, f.name, o.Name))
					markLost(p)
					break
				}
			}
			continue
		}
		if f.refused != nil {
			im.proj.note(sc.owner, -1, "tag", t.Name+": no "+unit+" names it, and it is not carried: "+f.refused.text)
			markLost(p)
			continue
		}
		if !im.declareFound(sc, p, f, "") {
			im.proj.note(sc.owner, -1, "tag", fmt.Sprintf("%s (%s): no %s names it, and nautilus has no declaration for its type, so it is not carried", t.Name, logixTypeOf(t), unit))
			markLost(p)
			continue
		}
		added = true
	}
	im.noteLiteralNames(sc.owner, p) // a tag no rung names is declared too
	return added
}

// noteUnused notes by name each tag of a program declareUnused does not
// serve (more than one routine, a dispatcher, an FBD routine) that no
// routine names, nor a file declares: it is not carried, and a
// write-back leaves it out (#1877).
func (im *importer) noteUnused(prog *l5x.Program, scopes []*scope, rec *progRecord) {
	for _, t := range prog.Tags {
		k := strings.ToLower(t.Name)
		named := rec.Vars[strings.ToLower(l5x.Ident(t.Name))]
		for _, sc := range scopes {
			named = named || sc.named[k]
		}
		if !named {
			im.proj.note(prog.Name, -1, "tag", t.Name+": no routine names it, and it is not carried: only a program of one ladder or ST routine declares such a tag yet")
		}
	}
}

// dispatchPlaces is where a dispatcher draws each routine's JSR, by
// lower-cased routine name.
func dispatchPlaces(body *l5x.FBDBody) map[string]*jsrAt {
	out := map[string]*jsrAt{}
	for _, sh := range body.Sheets {
		for _, el := range sh.Elements {
			if el.Kind == "JSR" {
				out[strings.ToLower(el.Routine)] = &jsrAt{Sheet: sh.Number, X: el.X, Y: el.Y}
			}
		}
	}
	return out
}

// byDispatch orders a program's routines as its dispatcher calls them;
// the ones it never calls follow, in export order.
func byDispatch(rs []*l5x.Routine, order []string) []*l5x.Routine {
	var out []*l5x.Routine
	used := map[*l5x.Routine]bool{}
	for _, name := range order {
		for _, r := range rs {
			if strings.EqualFold(r.Name, name) && !used[r] {
				out = append(out, r)
				used[r] = true
			}
		}
	}
	for _, r := range rs {
		if !used[r] {
			out = append(out, r)
		}
	}
	return out
}

func calls(order []string, name string) bool {
	for _, n := range order {
		if strings.EqualFold(n, name) {
			return true
		}
	}
	return false
}

func walkTerms(terms []l5x.Term, fn func(*l5x.Instr)) {
	for _, t := range terms {
		if t.Instr != nil {
			fn(t.Instr)
		}
		for _, leg := range t.Legs {
			walkTerms(leg, fn)
		}
	}
}

// ── Add-On Instructions ─────────────────────────────────────────────────────

// aoiEnableOut reports an Add-On Instruction whose power out is its ENO:
// a ladder or ST one (an FBD body carries no ENO yet) without a member
// already named ENO. A call of it is bare in ladder: the rung's power
// leaves on EnableOut, which the logic may clear.
func aoiEnableOut(a *l5x.AddOnInstruction) bool {
	return hasENOBody(a) && enoClash(a) == ""
}

// hasENOBody reports a ladder or ST Logic routine.
func hasENOBody(a *l5x.AddOnInstruction) bool {
	for _, r := range a.Routines {
		if strings.EqualFold(r.Name, "Logic") {
			return r.Type == "RLL" || r.Type == "ST"
		}
	}
	return false
}

// enoClash says which member already takes the name ENO, "" for none.
func enoClash(a *l5x.AddOnInstruction) string {
	for _, p := range a.Parameters {
		if strings.EqualFold(p.Name, "ENO") {
			return "parameter " + p.Name
		}
	}
	for _, t := range a.LocalTags {
		if strings.EqualFold(t.Name, "ENO") {
			return "local tag " + t.Name
		}
	}
	return ""
}

func (im *importer) importAOI(a *l5x.AddOnInstruction) {
	owner := "AOI:" + a.Name
	sc := &scope{owner: owner, local: map[string]*l5x.Tag{}, params: map[string]*l5x.Parameter{}}
	for _, t := range a.LocalTags {
		sc.local[strings.ToLower(t.Name)] = t
	}
	for i := range a.Parameters {
		p := &a.Parameters[i]
		sc.params[strings.ToLower(p.Name)] = p
	}
	var logic *l5x.Routine
	for _, r := range a.Routines {
		if strings.EqualFold(r.Name, "Logic") {
			logic = r
		} else {
			im.proj.note(owner, -1, "routine", r.Name+": only the Logic routine is imported")
		}
	}
	if logic == nil {
		im.proj.note(owner, -1, "routine", "no Logic routine")
		return
	}
	eno := aoiEnableOut(a)
	if why := enoClash(a); why != "" && hasENOBody(a) {
		im.proj.note(owner, -1, "eno-name", why+": ENO is the block's EnableOut, so the Add-On Instruction is not imported (rename it in Logix and export again)")
		return
	}
	sc.enableOut = eno
	p := &pou{kind: "FUNCTION_BLOCK", name: l5x.Ident(a.Name), gap: aoiScanGap(a), pragma: aoiPragmaText(a, im.sealedLocals(a, nil)), aoi: a}
	for _, d := range []struct{ what, v string }{{"CreatedDate", a.CreatedDate}, {"EditedDate", a.EditedDate}} {
		if _, ok := pragma.LogixDate(d.v); !ok {
			im.proj.note(owner, -1, "aoi-date", fmt.Sprintf("%s %q is in no shape the Logix writer reads (2026-01-01T00:00:00.000Z): not carried, and the write-back has none", d.what, d.v))
		}
	}
	if _, ok := pragma.LogixSoftwareRevision(a.SoftwareRevision); !ok {
		im.proj.note(owner, -1, "aoi-software-revision", fmt.Sprintf("SoftwareRevision %q is in no shape the Logix writer reads (v38.01): not carried, and the write-back has none", a.SoftwareRevision))
	}
	if p.gap != "" {
		im.proj.note(owner, -1, "aoi-scan", p.gap)
	}
	if a.Description != "" {
		p.header = strings.Split(safeComment(a.Description), "\n")
	}
	// Every parameter is part of the interface whether or not the logic
	// touches it: a caller binds by name.
	for i := range a.Parameters {
		pr := &a.Parameters[i]
		// An array parameter (Dimension > 0) is nothing to carry: Logix
		// holds it as an InOut reference to the caller's array, so the
		// instance has no values of its own for it (#1844).
		if strings.EqualFold(pr.Name, "EnableIn") || strings.EqualFold(pr.Name, "EnableOut") {
			continue
		}
		typ, ok := im.typeText(pr.DataType, dimText(pr.Dimension))
		if !ok {
			text := pr.Name + ": parameter " + typeMissing(pr.DataType)
			switch {
			case !moduleDefined(pr.DataType):
			case logic != nil && logic.Type == "ST":
				text += ", so it is left out; the ST routine is carried as written and still names it, which naut check reports"
			default:
				text += ", so it is left out, and so is every rung that names it; " + moduleAdvice
			}
			im.proj.note(owner, -1, "type", text)
			continue
		}
		sec := map[string]string{"Input": "VAR_INPUT", "Output": "VAR_OUTPUT", "InOut": "VAR_IN_OUT"}[pr.Usage]
		if sec == "" {
			continue
		}
		d := decl{Name: l5x.Ident(pr.Name), Type: typ, Section: sec, Init: paramDefault(pr), Pragma: paramPragma(pr, func(s string) { im.proj.note(owner, -1, "radix", s) })}
		im.describe(owner, &d, pr.Description)
		p.declare(d)
	}
	if eno {
		// Power leaves the block on ENO, which the body presets to TRUE
		// (Logix presets EnableOut to the rung-in, and the block only runs
		// with it) and may clear. The writer drops the preset.
		p.declare(decl{Name: "ENO", Type: "BOOL", Section: "VAR_OUTPUT", Pragma: pragma.Attrs{EnableOut: true}.Text()})
	}
	if logic.Type == "ST" {
		im.lowerST(sc, logic, p)
		if eno {
			p.stText = "ENO := TRUE; " + p.stText // on the first line: the export's line numbers hold
		}
		// A local tag no statement names is part of the instance's data
		// all the same: declared, as a ladder instruction's is.
		im.declareUnused(sc, a.LocalTags, p, "statement")
		p.markGap()
		im.noteLiteralNames(owner, p)
		im.addLib(im.fileName(p.name, ".st"), p.stSource(logic.Text))
		return
	}
	if logic.Type == "FBD" {
		fl := im.lowerFBD(sc, logic, p)
		// The same for a local tag no block or wire names.
		im.declareUnused(sc, a.LocalTags, p, "block")
		im.noteLiteralNames(owner, p)
		if p.gap != "" {
			fl.refused = append(fl.refused, p.gap)
		}
		p.markGap()
		file := im.addLib(im.fileName(p.name, ".fbd"), im.fbdSource(p, fl))
		// An AOI's body is a routine too: its completeness is reported
		// like a program routine's (a routine calling the AOI runs it).
		im.proj.RoutineResults = append(im.proj.RoutineResults, RoutineResult{
			Program: "AOI:" + a.Name, Routine: logic.Name, File: file, Language: "fbd",
			Complete: p.complete, Reasons: fl.refused, LatchReads: p.latchReads, LayoutMerged: len(fl.merged), kinds: fl.kinds,
		})
		return
	}
	im.lowerRoutine(sc, logic, p)
	if eno {
		p.rungs = append([]outRung{{Name: "eno", Body: "( ENO )"}}, p.rungs...)
	}
	// A local tag no rung names is part of the instance's data all the
	// same: declared, as a program's is (#1877).
	im.declareUnused(sc, a.LocalTags, p, "rung")
	p.markGap()
	im.noteLiteralNames(owner, p)
	file := im.addLib(im.fileName(p.name, ".ld"), p.source(im.ldPragma()))
	im.ladders = append(im.ladders, ladderFile{file, sc.owner, p})
}

// sharedInstance reports an Add-On Instruction instance that routines
// other than this one also name. Logix shares it: one routine calls it,
// others read and write its members. A nautilus instance belongs to the
// one program that declares it, and the import makes a program per
// routine, so each would get its own copy — the reading routines a copy
// that never runs. Until programs can share an instance, such an operand
// is refused (a program tag: the program's other routines; a controller
// tag: every routine).
func (im *importer) sharedInstance(sc *scope, f *found) bool {
	if shared, global := im.sharedBlock(sc, f); shared {
		return !global
	}
	// An ST routine's timer or counter (sttimer.go) has no global form, so one that
	// another routine names is refused like a block instance.
	if sc == nil || sc.routine == nil || f == nil || f.tag == nil || (im.aois[strings.ToLower(f.dtype)] == nil && !strings.EqualFold(f.dtype, "FBD_TIMER") && !strings.EqualFold(f.dtype, "FBD_COUNTER")) {
		return false
	}
	return im.namedElsewhere(sc, f)
}

// sharedBlock reports a split program's own TIMER, COUNTER or MESSAGE that
// routines other than this one also name. global is set for a timer only
// TON instructions run (on any routine): it goes in the tag file as the
// program's tag, a global TON (role: state, its PRE its PT), and each file
// names it <Program>_<Tag> in its VAR_EXTERNAL, so every routine has the
// one instance, as in Logix. Any other is refused by name.
func (im *importer) sharedBlock(sc *scope, f *found) (shared, global bool) {
	if sc == nil || sc.routine == nil || sc.promoted == "" || f == nil || f.tag == nil || f.tag.Scope == "" || !f.ext {
		return false, false
	}
	up := strings.ToUpper(f.dtype)
	if up != "TIMER" && up != "COUNTER" && up != "MESSAGE" {
		return false, false
	}
	if !im.namedElsewhere(sc, f) {
		return false, false
	}
	if up != "TIMER" || f.dims != "" {
		return true, false
	}
	for _, p := range im.file.Controller.Programs {
		if !strings.EqualFold(p.Name, f.tag.Scope) {
			continue
		}
		for _, r := range p.Routines {
			for _, rg := range r.Rungs {
				terms, err := l5x.ParseRung(rg.Text)
				if err != nil {
					return true, false
				}
				ok := true
				walkTerms(terms, func(in *l5x.Instr) {
					m := strings.ToUpper(in.Mnemonic)
					if blockInstr[m] && m != "TON" && len(in.Args) > 0 && strings.EqualFold(baseOf(strings.TrimSpace(in.Args[0])), f.tag.Name) {
						ok = false
					}
					if m == "RES" && len(in.Args) > 0 && strings.EqualFold(baseOf(strings.TrimSpace(in.Args[0])), f.tag.Name) {
						ok = false // a RES makes it a TONR
					}
				})
				if !ok {
					return true, false
				}
			}
		}
	}
	return true, true
}

// namedElsewhere reports a tag another routine of its program (or, for a
// controller tag, any routine) names. A source-protected routine is not
// looked in: nautilus never runs it, and no fold or drop rests on this.
func (im *importer) namedElsewhere(sc *scope, f *found) bool {
	re := regexp.MustCompile(`(^|[^a-z0-9_.])` + regexp.QuoteMeta(strings.ToLower(f.tag.Name)) + `($|[^a-z0-9_])`)
	for _, p := range im.file.Controller.Programs {
		if f.tag.Scope != "" && !strings.EqualFold(p.Name, f.tag.Scope) {
			continue
		}
		for _, r := range p.Routines {
			if r != sc.routine && re.MatchString(im.textOf(r)) {
				return true
			}
		}
	}
	return false
}

// sharedRefusal is the refusal for an operand naming a shared instance.
func sharedRefusal(f *found) *refusal {
	what := "an Add-On Instruction instance"
	switch strings.ToUpper(f.dtype) {
	case "FBD_TIMER":
		what = "a function block timer (FBD_TIMER)"
	case "FBD_COUNTER":
		what = "a function block counter (FBD_COUNTER)"
	case "TIMER":
		what = "a timer other than a plain TON"
	case "COUNTER":
		what = "a counter"
	case "MESSAGE":
		what = "a MSG instance"
	}
	return refuse("shared-instance", "%s is %s other routines also use; a nautilus instance belongs to one program, so this routine would run its own copy", f.tag.Name, what)
}

// typeMissing says why a type has no nautilus declaration: a
// module-defined type (_0001:Device_1234ABCD:I:0, a device's I/O
// structure, which the export keeps with the module, not in DataTypes) is
// not carried; anything else is simply not declared.
func typeMissing(dtype string) string {
	if moduleDefined(dtype) {
		return "type " + dtype + " is module-defined (a device's I/O structure), which the import does not carry"
	}
	return "type " + dtype + " has no nautilus declaration"
}

// moduleDefined reports a module-defined type: _0001:Device_1234ABCD:I:0,
// AB:ETHERNET_MODULE_SINT_120Bytes:O:0. Its layout lives with the module,
// never in DataTypes. (A TIMER or COUNTER parameter is a block, declared
// its own way, and is not one.)
func moduleDefined(dtype string) bool { return strings.Contains(dtype, ":") }

// moduleAdvice says what to do about rungs on a module-defined type.
const moduleAdvice = "declare a STRUCT for the device's data and rewrite them against it"

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	return s
}

// ── ST routines ─────────────────────────────────────────────────────────────

var identRe = regexp.MustCompile(`(?:^|[^A-Za-z0-9_.])([A-Za-z_][A-Za-z0-9_]*)`)

// literalTagsNamed lists the tags named TRUE or FALSE (any case) that ST text
// names by a bare name, once each, as the text spells them first: a name
// after a dot is a member, and a string or a comment names nothing.
func literalTagsNamed(sc *scope, text string) []string {
	var out []string
	seen := map[string]bool{}
	toks, _ := tokens(text)
	for i, t := range toks {
		if t.Type != st.TokenTrue && t.Type != st.TokenFalse {
			continue
		}
		qualified := i > 1 && toks[i-1].Type == st.TokenDot && qualifiedBy(text, toks[i-2])
		if i > 0 && toks[i-1].Type == st.TokenDot && !qualified {
			continue // a member (`\Prog.True`, a program's tag, is not one)
		}
		k := strings.ToLower(t.Literal)
		if !seen[k] && (qualified || sc.lookup(t.Literal) != nil) {
			seen[k] = true
			out = append(out, t.Literal)
		}
	}
	return out
}

// noteLiteralNames says, once for each name a pou declares, which of the pou's names are a tag
// called TRUE or FALSE that came in escaped (True_): a program's tag, a
// block's local or parameter, in a body of any language.
func (im *importer) noteLiteralNames(owner string, p *pou) {
	for _, d := range p.decls {
		if k := strings.ToLower(d.Name); k != "true_" && k != "false_" || im.litNoted[owner+"|"+k] {
			continue
		}
		if im.litNoted == nil {
			im.litNoted = map[string]bool{}
		}
		im.litNoted[owner+"|"+strings.ToLower(d.Name)] = true
		im.proj.note(owner, -1, "true-false-tag-name", fmt.Sprintf("tag %s comes in as %s: TRUE and FALSE are literals in nautilus, so `naut logix write` refuses that name until the tag is renamed (in Logix, then export again)", strings.TrimSuffix(d.Name, "_"), d.Name))
	}
}

// qualifiedBy says the token is the program name of a `\Prog.Tag`.
func qualifiedBy(text string, t st.Token) bool {
	return t.Off > 0 && t.Off <= len(text) && text[t.Off-1] == '\\'
}

// literalTagWhy is why a routine, or an FBD sheet, that names a tag called TRUE
// or FALSE is not carried.
func literalTagWhy(name, where, what string) string {
	return fmt.Sprintf("%s is a tag, and %s names it: Logix reads the tag there, and nautilus's TRUE and FALSE are the literals, so the %s is not carried; rename the tag in Logix and export again", name, where, what)
}

// lowerST declares what an ST routine refers to. The text is carried as
// written but for the string instructions, a string's .LEN and the REAL
// stored into an integer, which Logix spells otherwise (strings.go, each
// a fixed table, never a guess), and for timers (sttimer.go): Logix ST and
// nautilus ST share the IEC core, and the other dialect differences (the
// BOOL spellings) are `naut check`'s to report line by line.
func (im *importer) lowerST(sc *scope, r *l5x.Routine, p *pou) {
	seen := map[string]bool{}
	renames := map[string]string{} // by lower-cased name: Logix names ignore case
	spelled := map[string]string{} // the first spelling of each
	refused := false
	// A tag called TRUE or FALSE: Logix's ST reads the tag where nautilus's
	// reads the literal, so the text cannot be carried (measured: with a tag
	// True at 0, `y := True` gave 0).
	for _, n := range literalTagsNamed(sc, r.Text) {
		refused = true
		im.proj.note(sc.owner, -1, "true-false-tag", literalTagWhy(n, "the ST text", "routine"))
	}
	// Before the names are looked up, so S and FS are not taken for tags.
	rewritten, rw := im.rewriteST(sc, firstScanPass(r.Text))
	rw.noteHeld(rewritten)
	for _, m := range identRe.FindAllStringSubmatch(rewritten, -1) {
		name := m[1]
		k := strings.ToLower(name)
		if seen[k] {
			continue
		}
		seen[k] = true
		if k == "true" || k == "false" {
			// The literal: the import's own spelling of a BOOL's 1 and 0, or
			// the text's (a tag of that name was refused above). Never a tag.
			continue
		}
		f := sc.lookup(name)
		if f == nil {
			continue
		}
		if f.refused == nil && im.sharedInstance(sc, f) {
			f.refused = sharedRefusal(f)
		}
		if f.refused != nil {
			// Verbatim text cannot leave the name out: the routine is
			// incomplete, and says why.
			refused = true
			im.proj.note(sc.owner, -1, f.refused.reason, f.refused.text)
			continue
		}
		im.declareFound(sc, p, f, "")
		if f.name != name {
			renames[k] = f.name
			spelled[k] = name
		}
	}
	// A promoted program tag, an escaped keyword, a member: the text
	// follows the declaration, identifier by identifier.
	text := respellST(rewritten, renames)
	back := map[string]string{}
	for k, to := range renames {
		back[strings.ToLower(to)] = spelled[k]
	}
	resolve := func(n string) string {
		if o, ok := back[strings.ToLower(n)]; ok {
			return o
		}
		return n
	}
	text = rw.aoiPass(text, resolve)
	text, timed := rw.timerPass(text, resolve, p)
	p.stText = text
	p.total = strings.Count(r.Text, "\n") + 1
	p.imported = p.total
	p.complete = rw.notes(sc.owner) && !refused && timed
	im.proj.note(sc.owner, -1, "st-verbatim", "the ST routine is carried as written but for timers, counters, the string instructions, .LEN, S:FS and a REAL stored into an integer (#1842); `naut check` reports what nautilus ST lacks")
}

// aoiScanGap says what the import would drop from an Add-On Instruction's
// scan hooks: a definition that turns Prescan, Postscan or EnableInFalse
// on, or any routine but Logic. Writing it back would leave that logic off
// the controller, so the import marks the program NOT deployable.
func aoiScanGap(a *l5x.AddOnInstruction) string {
	var why []string
	for _, h := range []struct {
		on   bool
		name string
	}{{a.ExecutePrescan, "Prescan"}, {a.ExecutePostscan, "Postscan"}, {a.ExecuteEnableInFalse, "EnableInFalse"}} {
		if h.on {
			why = append(why, h.name+" is turned on")
		}
	}
	for _, r := range a.Routines {
		if !strings.EqualFold(r.Name, "Logic") {
			why = append(why, "routine "+r.Name+" is not imported")
		}
	}
	if len(why) == 0 {
		return ""
	}
	return a.Name + ": " + strings.Join(why, ", ") + ", and the controller would run it"
}

// markGap makes an Add-On Instruction with a gap incomplete: the header
// says so and the writer refuses it.
func (p *pou) markGap() {
	if p.gap == "" {
		return
	}
	p.complete = false
	p.header = append(p.header, "Not carried: "+p.gap+".", "This program is NOT deployable until that logic is rewritten in nautilus.")
}

func (p *pou) stSource(text string) []byte {
	if p.stText != "" {
		text = p.stText
	}
	var b strings.Builder
	if p.pragma != "" {
		fmt.Fprintf(&b, "(* %s *)\n", p.pragma)
	}
	fmt.Fprintf(&b, "%s %s\n", p.kind, p.name)
	b.WriteString("(* Imported from the Logix ST routine by `naut logix import`: as written,\n   but for timers, counters, the string instructions, .LEN, S:FS and a REAL\n   stored into an integer. Logix dialect — 1/0 for BOOL — is reported by `naut check`. *)\n")
	if p.gap != "" {
		fmt.Fprintf(&b, "(* Not carried: %s.\n   This program is NOT deployable until that logic is rewritten in nautilus. *)\n", safeComment(p.gap))
	} else if !p.complete {
		b.WriteString("(* It names a tag the import could not carry (the import's report says\n   which and why): this program is NOT deployable until that is resolved. *)\n")
	}
	for _, g := range p.sections() {
		fmt.Fprintf(&b, "%s\n", g.sec)
		for _, d := range g.decls {
			if d.Pragma != "" {
				fmt.Fprintf(&b, "    (* %s *)\n", d.Pragma)
			}
			fmt.Fprintf(&b, "    %s : %s", d.Name, d.Type)
			if d.Init != "" {
				fmt.Fprintf(&b, " := %s", d.Init)
			}
			b.WriteString(";" + d.trailing() + "\n")
		}
		b.WriteString("END_VAR\n")
	}
	b.WriteString("\n")
	b.WriteString(strings.TrimRight(strings.ReplaceAll(text, "\r\n", "\n"), "\n"))
	b.WriteString("\n")
	fmt.Fprintf(&b, "END_%s\n", p.kind)
	return []byte(b.String())
}

// ── declarations ────────────────────────────────────────────────────────────

var elementary = map[string]bool{"BOOL": true, "SINT": true, "INT": true, "DINT": true, "LINT": true, "USINT": true, "UINT": true, "UDINT": true, "ULINT": true, "REAL": true, "LREAL": true}

// typeText renders a Logix data type as the nautilus declaration, or
// reports that it has none (an opaque firmware structure, a
// multi-dimensional array).
func (im *importer) typeText(dtype, dims string) (string, bool) {
	up := strings.ToUpper(dtype)
	base := ""
	_, isString := l5x.StringLength(im.dataType(dtype))
	switch {
	case elementary[up]:
		base = up
	case up == "STRING":
		// A Logix STRING, and a string type of the project's own length
		// (an alias of STRING in the types file), are nautilus STRINGs
		// (#1842).
		base = "STRING"
	case isString:
		base = l5x.Ident(dtype)
	case im.types[l5x.Ident(dtype)]:
		base = l5x.Ident(dtype)
	case im.aois[strings.ToLower(dtype)] != nil:
		base = l5x.Ident(im.aois[strings.ToLower(dtype)].Name)
	default:
		return "", false
	}
	if dims == "" {
		return base, true
	}
	if strings.Contains(strings.TrimSpace(dims), " ") {
		return "", false
	}
	n := 0
	fmt.Sscan(dims, &n)
	if n <= 0 {
		return "", false
	}
	return fmt.Sprintf("ARRAY [0..%d] OF %s", n-1, base), true
}

// declareFound adds the declaration an operand needs. blockType is the
// instruction that drives a TIMER/COUNTER instance ("TON", "CTU"), or ""
// for a plain read of its members.
func (im *importer) declareFound(sc *scope, p *pou, f *found, blockType string) bool {
	up := strings.ToUpper(f.dtype)
	if f.param != nil {
		// Declared from the interface, unless its type has no nautilus
		// declaration: then the interface left it out, and a rung naming
		// it would not compile (#776).
		_, ok := im.typeText(f.param.DataType, dimText(f.param.Dimension))
		return ok || !moduleDefined(f.param.DataType)
	}
	if up == "MESSAGE" {
		// A MESSAGE is a READ or WRITE instance, by its MessageType.
		if f.tag == nil || f.dims != "" {
			return false
		}
		m := im.message(f.tag)
		if m.refused != nil || (blockType != "" && blockType != m.block) {
			return false
		}
		k := strings.ToLower("VAR:" + l5x.Ident(f.tag.Name))
		if _, ok := p.declIdx[k]; ok {
			return true
		}
		d := decl{Name: l5x.Ident(f.tag.Name), Type: m.block, Section: "VAR"}
		im.describe(sc.owner, &d, f.tag.Description)
		if im.promotedLocal(f) {
			f.name = d.Name
		} else if f.ext && sc.ctrl != nil {
			d.Comment = strings.TrimSpace(movedComment + d.Comment)
			im.movedInstance(f)
		}
		d.Pragma = localPragma(sc, f)
		p.declare(d)
		return true
	}
	if _, global := im.sharedBlock(sc, f); global {
		// A timer the program's routines share: the program's tag in the
		// tag file (a global TON), named <Program>_<Tag> here.
		if blockType != "" && blockType != "TON" {
			return false
		}
		p.declare(decl{Name: f.name, Type: "TON", Section: "VAR_EXTERNAL"})
		return true
	}
	if up == "TIMER" && f.tag != nil && f.dims == "" && f.ext && blockType == "" && sc != nil && sc.promoted != "" && sc.only[strings.ToLower(f.tag.Name)] && sc.local[strings.ToLower(f.tag.Name)] == f.tag {
		// An idle timer the program's start values made a tag of the project
		// (idleTimer): a global TON in the tag file, named <Program>_<Tag>.
		p.declare(decl{Name: f.name, Type: "TON", Section: "VAR_EXTERNAL"})
		return true
	}
	// An FBD_TIMER or FBD_COUNTER is a nautilus block only where an ST
	// routine's TONR, TOFR or CTUD was folded into a call, which names the
	// block (sttimer.go).
	if up == "TIMER" || up == "COUNTER" || ((up == "FBD_TIMER" || up == "FBD_COUNTER") && blockType != "") {
		typ := blockType
		if typ == "" {
			typ = "TON"
			if up == "COUNTER" {
				typ = "CTU"
			}
		}
		if im.promotedLocal(f) {
			f.name = l5x.Ident(f.tag.Name) // the file's own instance, as declared below
		}
		k := strings.ToLower("VAR:" + l5x.Ident(f.tag.Name))
		if d, ok := p.declIdx[k]; ok {
			have := d.Type
			if i := strings.LastIndex(have, " OF "); strings.HasPrefix(have, "ARRAY") && i >= 0 {
				have = have[i+4:]
			}
			if blockType != "" && have != blockType {
				// Declared a TON by a member it was read through, it is
				// the TONR its call runs; one a TON call ran stays a TON:
				// an array holds one block type for all its elements.
				if have == "TON" && blockType == "TONR" && !d.ranTON {
					d.Type = strings.Replace(d.Type, "TON", "TONR", 1)
					return true
				}
				return false
			}
			d.ranTON = d.ranTON || blockType == "TON"
			return true
		}
		if f.dims != "" {
			n := 0
			fmt.Sscan(f.dims, &n)
			if n <= 0 || strings.Contains(strings.TrimSpace(f.dims), " ") {
				return false
			}
			typ = fmt.Sprintf("ARRAY [0..%d] OF %s", n-1, typ)
		}
		d := decl{Name: l5x.Ident(f.tag.Name), Type: typ, Section: "VAR", ranTON: blockType == "TON"}
		im.describe(sc.owner, &d, f.tag.Description)
		if f.ext && sc.ctrl != nil && !im.promotedLocal(f) {
			d.Comment = strings.TrimSpace(movedComment + d.Comment)
			im.movedInstance(f)
		}
		d.Pragma = localPragma(sc, f)
		p.declare(d)
		return true
	}
	typ, ok := im.typeText(f.dtype, f.dims)
	if !ok {
		return false
	}
	d := decl{Name: f.name, Type: typ, Section: "VAR"}
	im.describe(sc.owner, &d, descOf(f))
	if a := im.aois[strings.ToLower(f.dtype)]; a != nil {
		// An Add-On Instruction instance is a block instance: program-local.
		if f.dims != "" {
			return false
		}
		if im.promotedLocal(f) {
			d.Name = l5x.Ident(f.tag.Name)
			f.name = d.Name
		} else {
			if f.ext && sc.ctrl != nil {
				d.Comment = strings.TrimSpace(movedComment + d.Comment)
				im.movedInstance(f)
			}
			if f.ext && f.tag != nil {
				im.aoiDeclared[strings.ToLower(f.tag.Name)] = true
			}
		}
		// An FBD routine initializes its instances where it lowers the
		// call (it knows which pins a wire feeds); the others from here.
		if f.tag != nil {
			held := sc.held[strings.ToLower(f.tag.Name)]
			// No routine, but held: an Add-On Instruction's ladder body.
			if sc.routine != nil && sc.routine.Type != "FBD" || sc.routine == nil && sc.held != nil {
				d.Init = aoiInstanceInit(a, f.tag.Value, im, held)
			}
		}
		d.Pragma = localPragma(sc, f)
		p.declare(d)
		return true
	}
	if f.ext {
		if f.tag != nil {
			im.external[strings.ToLower(f.tag.Name)] = true
		}
		d.Section = "VAR_EXTERNAL"
		d.Comment, d.Desc = "", ""
	} else if f.tag != nil {
		d.Init = initText(f.tag.Value, up)
		if why := im.stringRefused(f.dtype, f.tag.Value); why != "" {
			im.proj.note(sc.owner, -1, "init", d.Name+": a string's value is carried, but it is one `naut logix write` refuses by name: "+why)
		}
		if s, ok := f.tag.Value.(string); ok && s != "" && strings.HasPrefix(sc.owner, "AOI:") {
			im.proj.note(sc.owner, -1, "init", d.Name+": a string's value is carried, but an Add-On Instruction's string local is written empty, so `naut logix write` refuses it by name (#1842)")
		}
		if list, ok := f.tag.Value.([]any); ok && !allZero(list) {
			init, carried := varList(f.tag.Value, f.dtype, f.dims)
			if carried && sc.routine != nil && sc.routine.Type != "FBD" && !strings.HasPrefix(sc.owner, "AOI:") {
				d.Init = init
			} else {
				im.proj.note(sc.owner, -1, "init", d.Name+": a program's array starts at zero in nautilus; the export's values for it are not carried")
			}
		}
	}
	d.Pragma = localPragma(sc, f)
	p.declare(d)
	return true
}

// aoiInstanceInit is the initializer an Add-On Instruction instance gets
// from the export's stored values: `(Gain := 3, Raw := 0)`, every
// parameter whose stored value differs from the parameter's default (a
// stored 0 against a default of 27648 is carried as 0), in definition
// order. Left out: Required inputs and InOuts (a call binds them), except
// one in held (the call passes the instance's own parameter, so it keeps
// the stored value),
// EnableIn/EnableOut, array and non-scalar parameters, and outputs the
// body overwrites on every run (a snapshot, aoisnap.go). "" when nothing
// differs or the export stores no values. skipped says a call can be
// skipped (its rung has a condition ahead of the call), so the body does not
// rewrite the outputs on every scan and a snapshot is a value to keep.
func aoiInstanceInit(a *l5x.AddOnInstruction, value any, im *importer, held map[string]bool, skipped ...bool) string {
	order, lits, _ := aoiCarried(a, value, im, held, skipped...)
	return initList(order, lits)
}

// aoiCarried is the parameters aoiInstanceInit carries, in order, as
// literals and as the export's own values (a tag file's init: takes values).
func aoiCarried(a *l5x.AddOnInstruction, value any, im *importer, held map[string]bool, skipped ...bool) (order []string, lits map[string]string, vals map[string]any) {
	m, ok := value.(map[string]any)
	if !ok {
		return nil, nil, nil
	}
	if im.snaps == nil {
		im.snaps = map[*l5x.AddOnInstruction]map[string]bool{}
	}
	if _, ok := im.snaps[a]; !ok {
		im.snaps[a] = snapshotOutputs(a)
	}
	lits, vals = map[string]string{}, map[string]any{}
	for i := range a.Parameters {
		pr := &a.Parameters[i]
		if strings.EqualFold(pr.Name, "EnableIn") || strings.EqualFold(pr.Name, "EnableOut") ||
			pr.Usage == "InOut" || pr.Dimension > 0 ||
			(pr.Required && !held[strings.ToLower(pr.Name)]) {
			continue
		}
		if pr.Usage == "Output" && im.snaps[a][strings.ToLower(pr.Name)] && !(len(skipped) > 0 && skipped[0]) {
			continue
		}
		if _, ok := im.typeText(pr.DataType, ""); !ok {
			continue
		}
		for k, v := range m {
			if !strings.EqualFold(k, pr.Name) {
				continue
			}
			if lit, carry, ok := carryStored(v, pr.DataType, paramDefault(pr)); ok && carry {
				name := l5x.Ident(pr.Name)
				lits[name], vals[name] = lit, v
				order = append(order, name)
			}
		}
	}
	return order, lits, vals
}

// movedComment heads the declaration of a controller-scoped block
// instance: a block instance is a program's in nautilus, and the
// manifest's target.logix.controller-scoped puts it back at controller
// scope when the program is written as Logix (#371).
const movedComment = l5x.NoteMoved

// movedInstance records a controller tag the import declared as a block
// instance inside a program: it is program-scoped now, so the tag file
// must not also carry it, or every program declaring it shadows a
// project tag of the same name; the manifest lists it under
// target.logix.controller-scoped instead.
// promotedLocal reports a program tag that a split program's scope named
// <Program>_<Tag> (scope.promoted), not a controller tag. A block instance
// of it (a timer, a counter, a MSG, an Add-On Instruction instance) is the
// file's own VAR under its own name, which the write-back gives back as
// the program's tag; rungs name it so too.
func (im *importer) promotedLocal(f *found) bool {
	return f.ext && f.tag != nil && im.ctrl[strings.ToLower(f.tag.Name)] != f.tag
}

// instanceName is the name declareFound declares f under, for a reader that
// runs before it does: an Add-On Instruction instance of a split program
// keeps its own (promotedLocal), every other tag has its scope's.
func (im *importer) instanceName(f *found) string {
	if im.promotedLocal(f) && im.aois[strings.ToLower(f.dtype)] != nil {
		return l5x.Ident(f.tag.Name)
	}
	return f.name
}

func (im *importer) movedInstance(f *found) {
	if f.tag != nil && im.ctrl[strings.ToLower(f.tag.Name)] == f.tag {
		im.moved[strings.ToLower(f.tag.Name)] = true
	}
}

func descOf(f *found) string {
	if f.tag != nil {
		return f.tag.Description
	}
	return ""
}

// initText renders a scalar initial value, or "" for zero / none.
func initText(v any, dtype string) string {
	switch x := v.(type) {
	case string:
		// A string's value, which the Logix writer writes (#1842).
		if x != "" {
			return stQuote(x)
		}
	case bool:
		if x {
			return "TRUE"
		}
	case int64:
		if x != 0 {
			return fmt.Sprint(x)
		}
	case float64:
		if !isPosZero(x) {
			s := iecReal(x)
			return s
		}
	}
	return ""
}

// The attributes Logix gives a thing when the export says nothing: a
// parameter's, by usage; a local tag's; the Add-On Instruction's own.
func boolPtr(b bool) *bool { return &b }

// paramPragma is the @logix pragma a parameter needs to be written back as
// it was: whatever differs from the writer's defaults for its usage.
func paramPragma(pr *l5x.Parameter, note func(string)) string {
	var a pragma.Attrs
	defExt, defReq := "Read/Write", true
	switch pr.Usage {
	case "Output":
		defExt, defReq = "Read Only", false
	case "InOut":
		defExt = ""
	}
	if pr.ExternalAccess != defExt && !(pr.ExternalAccess == "" && defExt != "") {
		a.ExternalAccess = pr.ExternalAccess
	}
	if pr.Radix != "" && pr.Radix != l5x.DefaultRadix(pr.DataType) && pr.Usage != "InOut" {
		if writerSpellsRadix(pr.DataType, pr.Radix) {
			a.Radix = pr.Radix
		} else {
			note("the " + pr.Radix + " radix of parameter " + pr.Name + " is not carried (nautilus does not write a value in it yet); `naut logix diff` reads it CHANGED")
		}
	}
	if pr.Required != defReq {
		a.Required = boolPtr(pr.Required)
	}
	if !pr.Visible {
		a.Visible = boolPtr(false)
	}
	return a.Text()
}

// writerSpellsRadix is false for the radixes the writer cannot write a value
// in (ASCII, Date/Time): a pragma for one would be refused on the way back,
// so none is written, and `naut logix diff` reads the radix as CHANGED.
func writerSpellsRadix(_, r string) bool {
	return r != "ASCII" && !strings.HasPrefix(r, "Date/Time")
}

// localPragma is the pragma a local tag needs. An Add-On Instruction's local
// (ExternalAccess other than None, a non-default radix); a program's own tag
// (ExternalAccess other than Read/Write, a non-default radix, Constant). A
// tag the program shares at controller scope has it in the tag file instead.
// "" where nothing differs.
func localPragma(sc *scope, f *found) string {
	if sc == nil || f == nil || f.tag == nil {
		return ""
	}
	aoi := strings.HasPrefix(sc.owner, "AOI:")
	var a pragma.Attrs
	for _, c := range sc.resetRES {
		a.ResetRES = a.ResetRES || strings.EqualFold(c, f.tag.Name)
	}
	for _, t := range sc.resetAfter {
		a.ResetAfter = a.ResetAfter || strings.EqualFold(t, f.tag.Name)
	}
	if !aoi && f.ext {
		return a.Text()
	}
	def := "Read/Write"
	if aoi {
		def = "None"
	}
	if f.tag.ExternalAccess != "" && f.tag.ExternalAccess != def {
		a.ExternalAccess = f.tag.ExternalAccess
	}
	if f.tag.Radix != "" && f.tag.Radix != l5x.DefaultRadix(f.tag.DataType) {
		if writerSpellsRadix(f.tag.DataType, f.tag.Radix) {
			a.Radix = f.tag.Radix
		} else if sc.im != nil {
			sc.im.proj.note(sc.owner, -1, "radix", f.tag.Name+": the "+f.tag.Radix+" radix of a "+f.tag.DataType+" tag is not carried (nautilus does not write a value in it yet); `naut logix diff` reads it CHANGED")
		}
	}
	if !aoi && f.tag.Constant {
		t := true
		a.Constant = &t
	}
	return a.Text()
}

// aoiPragmaText is the pragma on a block's FUNCTION_BLOCK line: its
// definition's revision, vendor and class where they differ from the
// writer's own (1.0, Standard; no Vendor attribute), and the local tags the
// block here is without (sealedLocals).
func aoiPragmaText(a *l5x.AddOnInstruction, notCarried string) string {
	at := pragma.Attrs{NotCarried: notCarried}
	if a.Revision != "" && a.Revision != "1.0" {
		at.Revision = a.Revision
	}
	if a.HasVendor {
		at.Vendor, at.VendorSet = a.Vendor, true
	}
	if a.Class != "" && a.Class != "Standard" {
		at.Class = a.Class
	}
	if a.Class == "" {
		at.Class = "none" // the export states no Class: the write-back writes none
	}
	// The header as the export has it, Description included, so the write-
	// back stamps nothing of its own on an imported definition.
	at.CreatedBy, at.EditedBy = a.CreatedBy, a.EditedBy
	at.CreatedDate, _ = pragma.LogixDate(a.CreatedDate)
	at.EditedDate, _ = pragma.LogixDate(a.EditedDate)
	at.SoftwareRev, _ = pragma.LogixSoftwareRevision(a.SoftwareRevision)
	at.Description, at.DescriptionSet, at.HeaderSet = a.Description, true, true
	return at.Text()
}

// sealedLocals are a's local tags whose type is a source-protected Add-On
// Instruction of the export, "H : Sealed1, K : Sealed2[4]": the export holds
// such a type encoded, so nautilus has nothing to declare the tag with, and
// the block goes into the project without it.
//
// lost names more of a's locals (lower case) that nothing declared, a
// CONTROL no rung names: the block is without them as well.
func (im *importer) sealedLocals(a *l5x.AddOnInstruction, lost map[string]bool) string {
	var out []string
	for _, t := range a.LocalTags {
		if lost[strings.ToLower(t.Name)] || slices.ContainsFunc(im.file.Controller.EncodedAOIs, func(e *l5x.EncodedAOI) bool { return strings.EqualFold(e.Name, t.DataType) }) {
			out = append(out, t.Name+" : "+logixTypeOf(t))
		}
	}
	return strings.Join(out, ", ")
}

// respellST follows the declarations in an ST routine's code, identifier by
// identifier: a tag named in renames (by lower-cased name; a promoted program tag, an escaped
// keyword) as its declaration is, and a member after a dot as the member's
// declaration is (Constant.To is Constant_.To_). Comments and string
// literals stay byte for byte.
func respellST(text string, renames map[string]string) string {
	var b strings.Builder
	afterDot := false
	for i := 0; i < len(text); {
		c := text[i]
		switch {
		case c == '/' && i+1 < len(text) && text[i+1] == '/':
			j := strings.IndexByte(text[i:], '\n')
			if j < 0 {
				j = len(text) - i
			}
			b.WriteString(text[i : i+j])
			i += j
		case st.BlockCommentOpens(text, i):
			end, _ := st.BlockCommentEnd(text, i)
			b.WriteString(text[i:end])
			i = end
		case c == '\'':
			j := i + 1
			for j < len(text) && text[j] != '\'' && text[j] != '\n' {
				if text[j] == '$' {
					j++
				}
				j++
			}
			j = min(j+1, len(text))
			b.WriteString(text[i:j])
			i, afterDot = j, false
		case c >= '0' && c <= '9':
			j := i
			for j < len(text) && (text[j] >= '0' && text[j] <= '9' || text[j] >= 'A' && text[j] <= 'Z' || text[j] >= 'a' && text[j] <= 'z' || text[j] == '_' || text[j] == '#') {
				j++
			}
			b.WriteString(text[i:j])
			i, afterDot = j, false
		case c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z':
			j := i
			for j < len(text) && (text[j] == '_' || text[j] >= '0' && text[j] <= '9' || text[j] >= 'A' && text[j] <= 'Z' || text[j] >= 'a' && text[j] <= 'z') {
				j++
			}
			word := text[i:j]
			if afterDot {
				word = l5x.Ident(word)
			} else if to, ok := renames[strings.ToLower(word)]; ok {
				word = to
			}
			b.WriteString(word)
			i, afterDot = j, false
		case c == '.' && !(i+1 < len(text) && text[i+1] == '.'):
			b.WriteByte(c)
			i++
			afterDot = true
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			b.WriteByte(c)
			i++
		default:
			b.WriteByte(c)
			i, afterDot = i+1, false
		}
	}
	return b.String()
}

// describe gives d a tag's Logix description: its declaration's trailing
// comment, every line of it, which the writer reads back as the tag's
// description (writer.declDescription). A description a comment cannot hold
// exactly (a line with blanks at its ends, an unbalanced comment mark, a
// start with @) stays as it was before: its first line, safe to read as a
// comment, and one note naming the tag.
func (im *importer) describe(owner string, d *decl, desc string) {
	desc = strings.ReplaceAll(desc, "\r\n", "\n")
	if strings.TrimSpace(desc) == "" {
		return
	}
	if commentHolds(desc) {
		d.Desc = desc
		return
	}
	d.Comment = firstLine(desc)
	im.proj.note(owner, -1, "desc", d.Name+": its description cannot be a declaration's comment (it has a line with blanks at its ends, a comment mark that does not pair, or starts with @ or like a note of the import's own): only its first line is carried")
}

// commentHolds: desc is what a (* … *) trailing comment gives back exactly
// (the writer trims each line, so a line has no blank at its ends).
func commentHolds(desc string) bool {
	if desc != strings.TrimSpace(desc) || strings.HasPrefix(desc, "@") || l5x.StartsLikeNote(desc) {
		return false
	}
	for _, l := range strings.Split(desc, "\n") {
		if l != strings.TrimSpace(l) || strings.ContainsAny(l, "\r\x00") {
			return false
		}
	}
	depth := 0
	for i := 0; i+1 < len(desc); i++ {
		switch desc[i : i+2] {
		case "(*":
			depth++
			i++
		case "*)":
			if depth--; depth < 0 {
				return false
			}
			i++
		}
	}
	return depth == 0
}

// trailing is the declaration's trailing comment, its note then its
// description, "" for neither; a description's later lines are indented.
func (d decl) trailing() string {
	if d.Comment == "" && d.Desc == "" {
		return ""
	}
	c := safeComment(d.Comment)
	if d.Desc != "" {
		c = strings.TrimSpace(c + " " + d.Desc)
	}
	return " (* " + strings.ReplaceAll(c, "\n", "\n        ") + " *)"
}
