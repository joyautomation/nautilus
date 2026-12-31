package lsp

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/internal/stproject"
	"github.com/joyautomation/nautilus/lang/fbd"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/lang/sfc"
	"github.com/joyautomation/nautilus/lang/st"
	"github.com/joyautomation/nautilus/runtime"
)

// Symbol is a declared name the LSP can navigate to: a variable, an FB
// instance, a user FB/FUNCTION type, or a UDT.
type Symbol struct {
	Name      string
	Datatype  string // textual type as written ("REAL", "ARRAY[1..10] OF INT", "TON")
	BlockKind string // "VAR", "VAR_INPUT", ... — or "FUNCTION_BLOCK"/"FUNCTION"/"TYPE" for POU/type decls
	Container string // enclosing POU name; "" for file scope
	Pos       st.Pos // 1-based declaration site
	// Implicit marks a project tag the file names without declaring it
	// (#177/#210): BlockKind "VAR_EXTERNAL", no declaration site here —
	// it is declared in the manifest. Visible in PROGRAM scope only; a
	// FUNCTION_BLOCK or FUNCTION body does not see tags implicitly.
	Implicit bool
}

// analysis is everything the server derives from one version of a document.
type analysis struct {
	Symbols []Symbol
	Diags   []Diagnostic
	scopes  []scope // POU body line ranges, for scoped lookup
	// types maps lowercased type names (from this file AND the project
	// prelude) to a rendered ST definition, for hover expansion.
	types map[string]string
	// typeMembers maps lowercased UDT names to their members, for member
	// completion after a dot.
	typeMembers map[string][]TypeMember
	// enums maps lowercased enumeration type names (this file and the
	// prelude) to their member names, for completion after Mode#; enumDecl
	// is the same keyed by the declared spelling. projectConsts are the
	// VAR_GLOBAL CONSTANT declarations in scope (#176).
	enums         map[string][]string
	enumDecl      map[string][]string
	projectConsts []Symbol
	// indexed reports that Symbols/types/typeMembers came from a parse —
	// of this text, of its declaration skeleton, or (carryDeclarations) of
	// the document's previous version.
	indexed bool
	// libDiags are errors that lie in a library this document composes,
	// in the library's own coordinates: published on the library's file,
	// once, never on this document at 1:1 (#199).
	libDiags []libDiag
}

// libDiag is a compile error inside a project library file.
type libDiag struct {
	path      string // absolute path of the library
	pos, end  st.Pos // in the library's own lines
	msg       string
	transpile bool // a .ld/.fbd library: the position is in generated ST
}

// env is the project a document compiles in: the libraries joined ahead
// of it (segs says which file each prelude line came from) and the tags
// every program sees without declaring them.
type env struct {
	prelude      string
	preludeLines int
	segs         []stproject.Segment
	tags         []runtime.TagDef
	libs         []string          // library sources in their original languages (the Logix rules read them)
	libNames     map[string]string // each library's path by its source, for the Logix rules
	// peers are the project's task programs, so naming another task's
	// instance (t1.Q) says that tasks share only tags (#327).
	peers []st.PeerProgram
	// manifest is the governing manifest's entry (nil outside a project):
	// a name it declares as a tag but cannot read (#518) is not in tags,
	// and an undeclared-identifier error on it is not reported — the
	// fault is the manifest's, and it is reported there.
	manifest *manifestEntry
	// logix: the project deploys to a Logix controller, where a rung kept
	// as Logix text (@logix verbatim) is the writer's to send back: the
	// ladder is analysed through its analysis copy, as `naut check` does,
	// and the rung is a warning (logixDiagnostics). Elsewhere it is an
	// error, a hole nautilus cannot run.
	logix bool
}

// TypeMember is one member of a UDT, as declared.
type TypeMember struct {
	Name     string
	Datatype string
}

// scope is the 1-based line span of a FUNCTION_BLOCK/FUNCTION body, used to
// prefer locally-declared symbols when resolving a name at a position.
type scope struct {
	name       string
	start, end int
}

// analyze runs the real compiler over the source: st.Parse for syntax
// diagnostics, st.Lower for semantic ones (undeclared identifiers, type
// errors), and walks the AST for the symbol index.
//
// prelude is library source from sibling files (see internal/stproject) that
// is in scope at runtime; it participates in lowering so cross-file types
// resolve, with diagnostic positions remapped back into the user's file.
// preludeLines is the prelude's line count.
func analyze(text, prelude string, preludeLines int) analysis {
	return analyzeIn(text, env{prelude: prelude, preludeLines: preludeLines})
}

// analyzeIn is analyze in a project env: tags in scope, library errors
// attributed to their library.
func analyzeIn(text string, e env) analysis {
	prelude, preludeLines := e.prelude, e.preludeLines
	var a analysis
	a.scopes = scanScopes(text)

	prog, err := st.Parse(text)
	if err != nil {
		// Anchor on the position the parser reported, falling back to line 1.
		// st.ParseErrorPos is the single source of truth so `naut check`
		// and this diagnostic agree.
		line := 1
		if pos, ok := st.ParseErrorPos(err); ok {
			line = pos.Line
		}
		a.Diags = append(a.Diags, Diagnostic{
			Range:    lineRange(text, line),
			Severity: SeverityError,
			Source:   "nautilus-st",
			Message:  err.Error(),
		})
		// The text is mid-edit, but its declarations are usually whole:
		// index those so hover and member completion ("settle.") keep
		// working. The parse error above stays the only diagnostic.
		skel := declSkeleton(text)
		if sp, err := st.Parse(skel); err == nil {
			lp, _ := a.index(sp, skel, prelude, preludeLines)
			a.addImplicitTags(e.tags, lp)
		}
		return a
	}

	lowerProg, preludeLines := a.index(prog, text, prelude, preludeLines)
	opts := a.addImplicitTags(e.tags, lowerProg)
	opts.Peers = e.peers
	// A program's own VAR named like a tag hides the tag in that program.
	for _, vd := range runtime.ShadowedTags(prog, e.tags) {
		a.Diags = append(a.Diags, Diagnostic{
			Range:    spanRange(text, vd.Pos, st.Pos{Line: vd.Pos.Line, Col: vd.Pos.Col + len(vd.Name)}),
			Severity: SeverityWarning,
			Source:   "nautilus-st",
			Message: "local " + vd.Name + " shadows the project tag " + vd.Name +
				" — this program reads and writes its own " + vd.Name + ", not the tag",
		})
	}
	// An FB instance named like a FUNCTION hides it in that POU (#336).
	for _, sh := range st.InstancesShadowingFunctions(prog, lowerProg) {
		vd := sh.Decl
		a.Diags = append(a.Diags, Diagnostic{
			Range:    spanRange(text, vd.Pos, st.Pos{Line: vd.Pos.Line, Col: vd.Pos.Col + len(vd.Name)}),
			Severity: SeverityWarning,
			Source:   "nautilus-st",
			Message:  sh.Message(),
		})
	}
	// A program must not assign a member its wiring reads from a device or
	// computes, itself or through a block it passes the instance to
	// (#1458, design §2.4); `naut check` says the same.
	for _, w := range st.InstanceWrites(lowerProg, runtime.WiredKinds(e.tags)) {
		if w.Pos.Line <= preludeLines {
			continue // inside a library: its own file says it
		}
		pos, end := w.Pos, w.End
		pos.Line -= preludeLines
		end.Line -= preludeLines
		blockAt := ""
		if w.BlockPos.Line > preludeLines {
			blockAt = "line " + strconv.Itoa(w.BlockPos.Line-preludeLines)
		} else if w.BlockPos.Line > 0 {
			if sg, line, ok := stproject.Locate(e.segs, w.BlockPos.Line); ok {
				blockAt = sg.Path
				if !sg.Transpiled {
					blockAt += ":" + strconv.Itoa(line)
				}
			}
		}
		a.Diags = append(a.Diags, Diagnostic{
			Range:    spanRange(text, pos, end),
			Severity: SeverityError,
			Source:   "nautilus-st",
			Message:  w.Message(blockAt),
		})
	}
	if _, err := st.LowerWithOpts(lowerProg, opts); err != nil {
		// Every error lowering found, in source order (#1843).
		les, notShown := st.AllLowerErrors(err)
		if len(les) == 0 {
			les = []*st.LowerError{{Err: err}}
		}
		for _, le := range les {
			a.lowerDiag(text, preludeLines, e, le, err)
		}
		if notShown > 0 {
			a.Diags = append(a.Diags, Diagnostic{
				Range:    lineRange(text, 1),
				Severity: SeverityError,
				Source:   "nautilus-st",
				Message:  strconv.Itoa(notShown) + " more errors not shown",
			})
		}
	}
	return a
}

// lowerDiag turns one lowering error into a diagnostic in the user's file,
// or a library diagnostic when it lies in a library.
func (a *analysis) lowerDiag(text string, preludeLines int, e env, le *st.LowerError, whole error) {
	pos := st.Pos{Line: 1, Col: 1}
	var end st.Pos
	msg := le.Err.Error()
	if le.Pos.Line > 0 {
		// The squiggle already marks the line; drop the "line N:"
		// prefix LowerError.Error() adds. Pos/End are the offending
		// name when the compiler knew it (an undeclared identifier, an
		// unknown member), else the statement start.
		pos, end = le.Pos, le.End
	} else if _, multi := whole.(*st.LowerErrors); !multi {
		msg = whole.Error()
	}
	if pos.Line > preludeLines && e.manifest.unreadTag(undeclaredName(msg)) {
		// The program names a tag the manifest cannot declare: the
		// manifest's diagnostic says why, and this one would only
		// blame the program for it. (A library sees no tags, so its
		// undeclared names stay its own errors.)
		return
	}
	if pos.Line > preludeLines {
		pos.Line -= preludeLines
		if end.Line > 0 {
			end.Line -= preludeLines
		}
	} else if preludeLines > 0 {
		// The error sits inside a library file (duplicate type, broken
		// FB, ...). It belongs on that file's own line, once — the
		// server publishes it there — not on every file that composes
		// the library (#199).
		if sg, line, ok := stproject.Locate(e.segs, pos.Line); ok {
			d := libDiag{path: sg.Path, pos: st.Pos{Line: line, Col: pos.Col}, msg: msg, transpile: sg.Transpiled}
			if end.Line > 0 {
				d.end = st.Pos{Line: end.Line - pos.Line + line, Col: end.Col}
			}
			a.libDiags = append(a.libDiags, d)
			return
		}
		pos, end = st.Pos{Line: 1, Col: 1}, st.Pos{}
		msg = "in project library files: " + msg
	}
	a.Diags = append(a.Diags, Diagnostic{
		Range:    spanRange(text, pos, end),
		Severity: SeverityError,
		Source:   "nautilus-st",
		Message:  msg,
	})
}

// index fills the symbol table and the type indexes from prog (parsed from
// text). Types come from the project prelude too, so it returns the program
// to lower — prelude+text when that combination parses — and the prelude
// line count that applies to it (0 when the prelude is not part of it).
func (a *analysis) index(prog *st.Program, text, prelude string, preludeLines int) (*st.Program, int) {
	a.Symbols = collectSymbols(prog)
	a.indexed = true

	lowerProg := prog
	if prelude != "" {
		// The prelude parsed on its own (stproject filters), so a combined
		// parse only fails on pathological interactions — fall back to the
		// solo program rather than losing lowering diagnostics entirely.
		if combined, err := st.Parse(prelude + text); err == nil {
			lowerProg = combined
		} else {
			preludeLines = 0
		}
	} else {
		preludeLines = 0
	}
	a.types = typeIndex(lowerProg.TypeDecls)
	a.typeMembers = typeMemberIndex(lowerProg.TypeDecls)
	for _, td := range lowerProg.TypeDecls {
		et, ok := td.Type.(*st.EnumType)
		if !ok {
			continue
		}
		if a.enums == nil {
			a.enums, a.enumDecl = map[string][]string{}, map[string][]string{}
		}
		names := make([]string, len(et.Members))
		for i, m := range et.Members {
			names[i] = m.Name
		}
		a.enums[strings.ToLower(td.Name)] = names
		a.enumDecl[td.Name] = names
	}
	for _, b := range lowerProg.GlobalConsts {
		for _, v := range b.Variables {
			a.projectConsts = append(a.projectConsts, Symbol{Name: v.Name, Datatype: v.Datatype, BlockKind: "VAR_GLOBAL CONSTANT", Pos: v.Pos})
		}
	}
	return lowerProg, preludeLines
}

// addImplicitTags puts the project's tags in the symbol index as the
// compiler puts them in scope: every tag the file does not declare itself
// at program level, typed as runtime.ResolveTagScope types it. Returns the
// lowering options carrying that scope.
func (a *analysis) addImplicitTags(tags []runtime.TagDef, lowerProg *st.Program) st.LowerOpts {
	if len(tags) == 0 {
		return st.LowerOpts{}
	}
	types, _ := st.Types(lowerProg)
	scope, _ := runtime.ResolveTagScope(tags, types)
	declared := map[string]bool{}
	for i := range a.Symbols {
		if a.Symbols[i].Container == "" {
			declared[ir.NameKey(a.Symbols[i].Name)] = true
		}
	}
	for _, d := range tags {
		if d.Name == "" || declared[ir.NameKey(d.Name)] {
			continue
		}
		declared[ir.NameKey(d.Name)] = true
		typ := d.Type
		if t := scope.Implicit[d.Name]; typ == "" && t != nil {
			typ = t.String()
		}
		a.Symbols = append(a.Symbols, Symbol{Name: d.Name, Datatype: typ, BlockKind: "VAR_EXTERNAL", Implicit: true})
	}
	return scope.LowerOpts()
}

// constOrMemberHover renders a project constant (VAR_GLOBAL CONSTANT, from
// this file or a library) or an enumeration member for hover; "" when word
// is neither.
func (a *analysis) constOrMemberHover(word string) string {
	for _, c := range a.projectConsts {
		if strings.EqualFold(c.Name, word) {
			return "```iec-st\n" + c.Name + " : " + c.Datatype + "\n```\n\nVAR_GLOBAL CONSTANT — a project constant"
		}
	}
	var types []string
	for typeName, members := range a.enumDecl {
		for _, m := range members {
			if strings.EqualFold(m, word) {
				types = append(types, typeName+"#"+m)
			}
		}
	}
	if len(types) == 0 {
		return ""
	}
	sort.Strings(types)
	return "```iec-st\n" + strings.Join(types, "\n") + "\n```\n\nenumeration value"
}

// hashContext detects a completion site just after `Name#`, returning Name:
// "x := Mode#R|" yields "Mode". A based number (16#) or a TIME literal (T#)
// is a hash context too — with no enumeration of that name, it offers
// nothing.
func hashContext(line string, col int) (string, bool) {
	if col > len(line) {
		col = len(line)
	}
	i := col
	for i > 0 && isIdentByte(line[i-1]) {
		i--
	}
	if i == 0 || line[i-1] != '#' {
		return "", false
	}
	end := i - 1
	j := end
	for j > 0 && isIdentByte(line[j-1]) {
		j--
	}
	if j == end {
		return "", false
	}
	return line[j:end], true
}

// analyzeLD compiles a Ladder Diagram document: LD → FBD netlist → the FBD
// analysis, with the extra line map composed so diagnostics land on the
// offending RUNG in the .ld source.
func analyzeLD(text, prelude string, preludeLines int) analysis {
	return analyzeLDIn(text, env{prelude: prelude, preludeLines: preludeLines})
}

func analyzeLDIn(text string, e env) analysis {
	src := text
	if e.logix {
		src, _ = ld.AnalysisSource(text) // line for line
	}
	fbdText, ldMap, err := ld.TranspileWithLines(src, e.prelude)
	if err != nil {
		var a analysis
		a.Diags = append(a.Diags, Diagnostic{
			Range:    lineRange(text, ldErrLine(err)),
			Severity: SeverityError,
			Source:   "nautilus-ld",
			Message:  err.Error(),
		})
		return a
	}
	a := analyzeFBDText(fbdText, e, fbd.TranspileLadderWithLines)
	for i := range a.Diags {
		orig := 1
		if l := a.Diags[i].Range.Start.Line; l >= 0 && l < len(ldMap) {
			orig = ldMap[l]
		}
		a.Diags[i].Range = lineRange(text, orig)
	}
	return a
}

// ldErrLine extracts the "line N" a lang/ld error reports, 1 if none.
var ldLineRe = regexp.MustCompile(`line (\d+)`)

func ldErrLine(err error) int {
	if m := ldLineRe.FindStringSubmatch(err.Error()); m != nil {
		if n, e := strconv.Atoi(m[1]); e == nil {
			return n
		}
	}
	return 1
}

// analyzeFBD analyzes a .fbd document: transpile the netlist to ST (the FBD
// semantics live in lang/fbd, once), run the normal ST analysis over the
// result, and project diagnostic positions back onto the .fbd source through
// the transpiler's line map. Symbol positions stay in transpiled coordinates —
// header declarations map 1:1, so hover/completion on variables still work;
// go-to-definition inside the netlist is approximate for now.
func analyzeFBD(text, prelude string, preludeLines int) analysis {
	return analyzeFBDIn(text, env{prelude: prelude, preludeLines: preludeLines})
}

func analyzeFBDIn(text string, e env) analysis {
	return analyzeFBDText(text, e, fbd.TranspileWithLines)
}

// analyzeFBDText is analyzeFBDIn with the FBD entry to read text by:
// fbd.TranspileLadderWithLines for the text the LD hop wrote, which keeps a
// rung in the order it is written.
func analyzeFBDText(text string, e env, toST func(string) (string, []int, error)) analysis {
	stText, lineMap, err := toST(text)
	if err != nil {
		var a analysis
		line := 1
		var pe *fbd.ParseError
		if errors.As(err, &pe) {
			line = pe.Line
		}
		a.Diags = append(a.Diags, Diagnostic{
			Range:    lineRange(text, line),
			Severity: SeverityError,
			Source:   "nautilus-fbd",
			Message:  err.Error(),
		})
		return a
	}
	a := analyzeIn(stText, e)
	for i := range a.Diags {
		// Diagnostics carry 0-based lines; the map is 1-based on both sides.
		orig := 1
		if l := a.Diags[i].Range.Start.Line; l >= 0 && l < len(lineMap) {
			orig = lineMap[l]
		}
		a.Diags[i].Range = lineRange(text, orig)
	}
	return a
}

// analyzeSFC analyzes a .sfc document: sfc.Parse + the §5.1 structural
// checks (lang/sfc), positioned directly on the .sfc source, plus — the
// same composition analyzeFBD/analyzeLD use for theirs — a transpile hop
// (sfc.TranspileWithLines) into ordinary ST, run through the full `analyze`
// semantic pass with diagnostics projected back through the line map. Because
// transition conditions and action bodies are spliced into the generated ST
// verbatim, this gives hover/completion/definition/undeclared-identifier
// diagnostics inside them for free, exactly as FBD's netlist does.
//
// Two additions beyond a straight FBD/LD mirror:
//   - Step positions come from the SFC AST directly (sfc.Parse re-parses the
//     original .sfc text, not the transpiled ST), so pseudo-Symbols for step
//     names carry correct .sfc-source positions with no remap needed.
//   - Every step is exposed as a Symbol of synthetic type "STEP", and a
//     synthetic UDT-like entry for "STEP" is added to typeMembers with X
//     (BOOL) and T (TIME) fields. That's enough for the existing
//     member-chain machinery (resolveChain/memberCompletions) to turn
//     "Fill." into X/T completions, and for hover on a step name (e.g. the
//     "Fill" in "Fill.X") to show "Fill : STEP — SFC step" — no new
//     machinery, just data the generic ST-hover/completion code already
//     knows how to render.
func analyzeSFC(text, prelude string, preludeLines int) analysis {
	return analyzeSFCIn(text, env{prelude: prelude, preludeLines: preludeLines})
}

func analyzeSFCIn(text string, e env) analysis {
	var a analysis
	// A new, still-empty chart (before the diagram's "initialize"): one
	// warning that says what to do, not the parser's "must contain an SFC
	// ... END_SFC body" — the same call `naut check` makes.
	if strings.TrimSpace(text) == "" {
		a.Diags = append(a.Diags, Diagnostic{
			Range:    lineRange(text, 1),
			Severity: SeverityWarning,
			Source:   "nautilus-sfc",
			Message:  `empty chart — no PROGRAM yet; open it as a diagram and click "initialize"`,
		})
		return a
	}
	prog, err := sfc.Parse(text)
	if err != nil {
		a.Diags = append(a.Diags, Diagnostic{
			Range:    lineRange(text, sfcErrLine(err)),
			Severity: SeverityError,
			Source:   "nautilus-sfc",
			Message:  err.Error(),
		})
		return a
	}

	var structDiags []Diagnostic
	var tagNames []string
	for _, d := range e.tags {
		tagNames = append(tagNames, d.Name)
	}
	if e.manifest != nil {
		for _, name := range e.manifest.unread {
			tagNames = append(tagNames, name) // declared, if not readable: the manifest says so
		}
	}
	for _, d := range sfc.CheckWith(prog, tagNames) {
		sev := SeverityError
		if d.Severity == sfc.SeverityWarning {
			sev = SeverityWarning
		}
		structDiags = append(structDiags, Diagnostic{
			Range:    posRange(text, st.Pos{Line: d.Pos.Line, Col: d.Pos.Col}),
			Severity: sev,
			Source:   "nautilus-sfc",
			Message:  d.Message,
		})
	}

	stText, lineMap, terr := sfc.TranspileWithLines(text)
	if terr != nil {
		a.Diags = append(structDiags, Diagnostic{
			Range:    lineRange(text, sfcErrLine(terr)),
			Severity: SeverityError,
			Source:   "nautilus-sfc",
			Message:  terr.Error(),
		})
		return a
	}

	a = analyzeIn(stText, e)
	for i := range a.Diags {
		// Diagnostics carry 0-based lines; the map is 1-based on both sides.
		orig := 1
		if l := a.Diags[i].Range.Start.Line; l >= 0 && l < len(lineMap) {
			orig = lineMap[l]
		}
		a.Diags[i].Range = lineRange(text, orig)
	}
	a.Diags = append(structDiags, a.Diags...)

	addStepSymbols(&a, prog)
	return a
}

// addStepSymbols exposes each SFC step as a Symbol of synthetic type "STEP"
// (Pos already in .sfc-source coordinates, straight from the AST) and
// registers "STEP"'s synthetic X/T members, so the generic hover/member-
// completion machinery picks up the Step.X / Step.T idiom for free.
func addStepSymbols(a *analysis, prog *sfc.Program) {
	if len(prog.Steps) == 0 {
		return
	}
	for _, s := range prog.Steps {
		a.Symbols = append(a.Symbols, Symbol{
			Name:      s.Name,
			Datatype:  "STEP",
			BlockKind: "SFC step",
			Pos:       st.Pos{Line: s.Pos.Line, Col: s.Pos.Col},
		})
	}
	if a.typeMembers == nil {
		a.typeMembers = map[string][]TypeMember{}
	}
	if _, exists := a.typeMembers["step"]; !exists {
		a.typeMembers["step"] = []TypeMember{
			{Name: "X", Datatype: "BOOL"},
			{Name: "T", Datatype: "TIME"},
		}
	}
}

// sfcLineRe extracts the "line N" a lang/sfc parse error reports, 1 if none
// — the same pattern ldErrLine uses for lang/ld.
var sfcLineRe = regexp.MustCompile(`line (\d+)`)

func sfcErrLine(err error) int {
	if m := sfcLineRe.FindStringSubmatch(err.Error()); m != nil {
		if n, e := strconv.Atoi(m[1]); e == nil {
			return n
		}
	}
	return 1
}

// hoverTypeMaxLines caps a struct expansion so a 170-member AOI stays a
// tooltip, not a wall.
const hoverTypeMaxLines = 30

// typeIndex renders every TYPE declaration for hover lookup, keyed by
// lowercased name (IEC identifiers are case-insensitive).
func typeIndex(decls []st.TypeDecl) map[string]string {
	if len(decls) == 0 {
		return nil
	}
	out := make(map[string]string, len(decls))
	for i := range decls {
		out[strings.ToLower(decls[i].Name)] = renderTypeDecl(decls, &decls[i])
	}
	return out
}

// renderTypeDecl renders a TYPE declaration back to ST, expanding STRUCT
// bodies the way TypeScript expands a type on hover.
func renderTypeDecl(decls []st.TypeDecl, td *st.TypeDecl) string {
	structType, ok := td.Type.(*st.StructType)
	if !ok {
		return td.Name + " : " + td.Type.String()
	}
	// The members are listed flat (base first), and the header says what the
	// struct extends, so hover shows what a program can use.
	fields, _ := st.FlattenStruct(decls, *td)
	var b strings.Builder
	b.WriteString(td.Name + " : STRUCT")
	if structType.Base != "" {
		b.WriteString(" EXTENDS " + structType.Base)
	}
	b.WriteString("\n")
	for i, f := range fields {
		if i >= hoverTypeMaxLines {
			b.WriteString("    … (" + strconv.Itoa(len(fields)-i) + " more members)\n")
			break
		}
		dt := f.Datatype
		if dt == "" && f.Type != nil {
			dt = f.Type.String()
		}
		b.WriteString("    " + f.Name + " : " + dt + ";\n")
	}
	b.WriteString("END_STRUCT")
	return b.String()
}

// typeMemberIndex extracts every STRUCT type's member list, keyed by
// lowercased type name, for member completion.
func typeMemberIndex(decls []st.TypeDecl) map[string][]TypeMember {
	if len(decls) == 0 {
		return nil
	}
	out := make(map[string][]TypeMember, len(decls))
	for i := range decls {
		if _, ok := decls[i].Type.(*st.StructType); !ok {
			continue
		}
		fields, _ := st.FlattenStruct(decls, decls[i])
		members := make([]TypeMember, 0, len(fields))
		for _, f := range fields {
			dt := f.Datatype
			if dt == "" && f.Type != nil {
				dt = f.Type.String()
			}
			members = append(members, TypeMember{Name: f.Name, Datatype: dt})
		}
		out[strings.ToLower(decls[i].Name)] = members
	}
	return out
}

// memberType resolves one step of a member chain: the declared type of
// member on a value of typeName. It knows UDT members, builtin FB slots
// (TON.Q, ...), and user FB in/out/internal variables.
func (a *analysis) memberType(typeName, member string) (string, bool) {
	base := strings.ToLower(baseTypeName(typeName))
	for _, m := range a.typeMembers[base] {
		if strings.EqualFold(m.Name, member) {
			return m.Datatype, true
		}
	}
	if def, ok := ir.FBs[strings.ToUpper(base)]; ok {
		for _, slot := range def.AllSlots() {
			if strings.EqualFold(slot.Name, member) {
				return slot.Type.String(), true
			}
		}
	}
	for i := range a.Symbols {
		s := &a.Symbols[i]
		if strings.EqualFold(s.Container, baseTypeName(typeName)) && strings.EqualFold(s.Name, member) {
			return s.Datatype, true
		}
	}
	return "", false
}

// memberCompletions lists the members of typeName as completion items:
// UDT members, builtin FB slots, or a user FB's declared variables.
func (a *analysis) memberCompletions(typeName string) []CompletionItem {
	base := baseTypeName(typeName)
	if members, ok := a.typeMembers[strings.ToLower(base)]; ok {
		items := make([]CompletionItem, 0, len(members))
		for _, m := range members {
			items = append(items, CompletionItem{Label: m.Name, Kind: CompletionKindField, Detail: m.Datatype})
		}
		return items
	}
	if def, ok := ir.FBs[strings.ToUpper(base)]; ok {
		var items []CompletionItem
		for _, slot := range def.Inputs {
			items = append(items, CompletionItem{Label: slot.Name, Kind: CompletionKindField, Detail: slot.Type.String() + " input"})
		}
		for _, slot := range def.Outputs {
			items = append(items, CompletionItem{Label: slot.Name, Kind: CompletionKindField, Detail: slot.Type.String() + " output"})
		}
		for _, slot := range def.InOuts {
			items = append(items, CompletionItem{Label: slot.Name, Kind: CompletionKindField, Detail: slot.Type.String() + " in_out"})
		}
		return items
	}
	var items []CompletionItem
	for i := range a.Symbols {
		s := &a.Symbols[i]
		if strings.EqualFold(s.Container, base) && s.BlockKind != "FUNCTION_BLOCK" && s.BlockKind != "FUNCTION" {
			items = append(items, CompletionItem{Label: s.Name, Kind: CompletionKindField, Detail: s.Datatype})
		}
	}
	return items
}

// resolveChain walks a member-access chain from a base variable: for
// "Plt[3].Header." it looks up Plt's declared type, steps through Header,
// and returns the final type whose members should be offered.
func (a *analysis) resolveChain(base string, path []string, line int) (string, bool) {
	sym := a.lookup(base, line)
	if sym == nil {
		return "", false
	}
	t := sym.Datatype
	for _, member := range path {
		next, ok := a.memberType(t, member)
		if !ok {
			return "", false
		}
		t = next
	}
	return t, true
}

// memberContext detects a member-access completion site by scanning the line
// backwards from the cursor: "X.Header.Val|" yields base "X" and path
// ["Header"] (the partial "Val" is the client's filter text, not ours).
// Array indexing between segments ("Plt[3].") is skipped.
func memberContext(line string, col int) (base string, path []string, ok bool) {
	if col > len(line) {
		col = len(line)
	}
	i := col
	for i > 0 && isIdentByte(line[i-1]) {
		i--
	}
	if i == 0 || line[i-1] != '.' {
		return "", nil, false
	}
	var segs []string
	for i > 0 && line[i-1] == '.' {
		i-- // consume '.'
		for i > 0 && line[i-1] == ']' {
			depth := 0
			j := i
			for j > 0 {
				j--
				if line[j] == ']' {
					depth++
				} else if line[j] == '[' {
					depth--
					if depth == 0 {
						break
					}
				}
			}
			if depth != 0 {
				return "", nil, false
			}
			i = j
		}
		end := i
		for i > 0 && isIdentByte(line[i-1]) {
			i--
		}
		if i == end {
			return "", nil, false
		}
		seg := line[i:end]
		if seg[0] >= '0' && seg[0] <= '9' {
			return "", nil, false
		}
		segs = append([]string{seg}, segs...)
	}
	return segs[0], segs[1:], true
}

// baseTypeName reduces a declared datatype to the name hover expansion keys
// on: "ARRAY [0..3] OF Plt_Type" → "Plt_Type", otherwise the type as written.
func baseTypeName(datatype string) string {
	s := strings.TrimSpace(datatype)
	upper := strings.ToUpper(s)
	if strings.HasPrefix(upper, "ARRAY") {
		if i := strings.LastIndex(upper, " OF "); i >= 0 {
			return strings.TrimSpace(s[i+4:])
		}
	}
	return s
}

// typeExpansion returns the rendered definition for a datatype's base type,
// when the analysis knows it.
func (a *analysis) typeExpansion(datatype string) (string, bool) {
	def, ok := a.types[strings.ToLower(baseTypeName(datatype))]
	return def, ok
}

// collectSymbols flattens the program's declarations into a lookup index.
func collectSymbols(prog *st.Program) []Symbol {
	var syms []Symbol
	addBlocks := func(container string, blocks []st.VarBlock) {
		for _, b := range blocks {
			for _, v := range b.Variables {
				syms = append(syms, Symbol{
					Name: v.Name, Datatype: v.Datatype,
					BlockKind: b.Kind, Container: container, Pos: v.Pos,
				})
			}
		}
	}
	// Program-level vars use container "" — the same value containerAt
	// returns for lines outside any FB/FUNCTION body — so scoped lookup
	// and completion treat the program body as the default scope.
	addBlocks("", prog.VarBlocks)
	addBlocks("", prog.GlobalConsts)
	for _, t := range prog.TypeDecls {
		syms = append(syms, Symbol{Name: t.Name, Datatype: t.Type.String(), BlockKind: "TYPE", Pos: t.Pos})
	}
	for _, fb := range prog.FBDecls {
		syms = append(syms, Symbol{Name: fb.Name, Datatype: fb.Name, BlockKind: "FUNCTION_BLOCK", Pos: fb.Pos})
		addBlocks(fb.Name, fb.VarBlocks)
	}
	for _, fn := range prog.FuncDecls {
		dt := ""
		if fn.ReturnType != nil {
			dt = fn.ReturnType.String()
		}
		syms = append(syms, Symbol{Name: fn.Name, Datatype: dt, BlockKind: "FUNCTION", Pos: fn.Pos})
		addBlocks(fn.Name, fn.VarBlocks)
	}
	return syms
}

// scanScopes finds FUNCTION_BLOCK/FUNCTION body line spans textually. The
// AST records where a POU starts but not where it ends, and for scoped name
// lookup an approximate keyword scan is all that's needed (POU keywords
// can't appear mid-expression in valid ST).
func scanScopes(text string) []scope {
	var scopes []scope
	var open *scope
	for i, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		upper := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(upper, "FUNCTION_BLOCK") || (strings.HasPrefix(upper, "FUNCTION") && !strings.HasPrefix(upper, "FUNCTION_")):
			fields := strings.Fields(line)
			if len(fields) >= 2 && open == nil {
				name := strings.TrimSuffix(fields[1], ";")
				name, _, _ = strings.Cut(name, ":")
				open = &scope{name: name, start: i + 1}
			}
		case strings.HasPrefix(upper, "END_FUNCTION_BLOCK") || strings.HasPrefix(upper, "END_FUNCTION"):
			if open != nil {
				open.end = i + 1
				scopes = append(scopes, *open)
				open = nil
			}
		}
	}
	if open != nil { // unterminated POU while typing — treat as open to EOF
		open.end = strings.Count(text, "\n") + 1
		scopes = append(scopes, *open)
	}
	return scopes
}

// containerAt returns the POU name whose body contains the 1-based line,
// or "" for program/file scope.
func (a *analysis) containerAt(line int) string {
	for _, s := range a.scopes {
		if line >= s.start && line <= s.end {
			return s.name
		}
	}
	return ""
}

// lookup resolves name at a position: symbols in the enclosing POU first,
// then program/file scope, then anywhere — matching IEC's case-insensitive
// identifiers (exact-case match wins within each tier).
func (a *analysis) lookup(name string, line int) *Symbol {
	container := a.containerAt(line)
	tiers := [][]func(*Symbol) bool{
		{func(s *Symbol) bool { return s.Container == container }},
		{func(s *Symbol) bool { return true }},
	}
	for _, tier := range tiers {
		var ci *Symbol
		for i := range a.Symbols {
			s := &a.Symbols[i]
			if !tier[0](s) || (s.Implicit && container != "") {
				continue
			}
			if s.Name == name {
				return s
			}
			if ci == nil && strings.EqualFold(s.Name, name) {
				ci = s
			}
		}
		if ci != nil {
			return ci
		}
	}
	return nil
}

// ─── Positions ──────────────────────────────────────────────────────────────

// lineText returns the content of a 1-based line.
func lineText(text string, line int) string {
	lines := strings.Split(text, "\n")
	if line < 1 || line > len(lines) {
		return ""
	}
	return lines[line-1]
}

// lineRange spans a whole 1-based line (as a 0-based LSP range).
func lineRange(text string, line int) Range {
	l := lineText(text, line)
	start := len(l) - len(strings.TrimLeft(l, " \t"))
	if start == len(l) {
		start = 0
	}
	return Range{
		Start: Position{Line: line - 1, Character: start},
		End:   Position{Line: line - 1, Character: len(l)},
	}
}

// spanRange covers [pos, end) when the compiler reported the offending
// token's extent (same line, inside the line's text), else falls back to
// posRange's identifier scan from pos.
func spanRange(text string, pos, end st.Pos) Range {
	if end.Line == pos.Line && pos.Col >= 1 && end.Col > pos.Col {
		if l := lineText(text, pos.Line); end.Col-1 <= len(l) {
			return Range{
				Start: Position{Line: pos.Line - 1, Character: pos.Col - 1},
				End:   Position{Line: pos.Line - 1, Character: end.Col - 1},
			}
		}
	}
	return posRange(text, pos)
}

// posRange spans the identifier starting at a 1-based compiler position,
// or the rest of the line when no identifier starts there.
func posRange(text string, pos st.Pos) Range {
	l := lineText(text, pos.Line)
	col := pos.Col - 1
	if col < 0 || col > len(l) {
		return lineRange(text, pos.Line)
	}
	end := col
	for end < len(l) && isIdentByte(l[end]) {
		end++
	}
	if end == col {
		end = len(l)
	}
	return Range{
		Start: Position{Line: pos.Line - 1, Character: col},
		End:   Position{Line: pos.Line - 1, Character: end},
	}
}

func isIdentByte(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// wordAt extracts the identifier under a 0-based LSP position, plus its range.
func wordAt(text string, p Position) (string, Range) {
	l := lineText(text, p.Line+1)
	c := p.Character
	if c > len(l) {
		c = len(l)
	}
	start, end := c, c
	for start > 0 && isIdentByte(l[start-1]) {
		start--
	}
	for end < len(l) && isIdentByte(l[end]) {
		end++
	}
	if start == end {
		return "", Range{}
	}
	word := l[start:end]
	if word[0] >= '0' && word[0] <= '9' { // numbers aren't identifiers
		return "", Range{}
	}
	return word, Range{
		Start: Position{Line: p.Line, Character: start},
		End:   Position{Line: p.Line, Character: end},
	}
}

// ─── Static completion sets ─────────────────────────────────────────────────

// staticCompletions is the position-independent completion set, derived
// entirely from the compiler's own tables so it never drifts from what the
// compiler accepts: elementary types (st.ScalarTypeNames), keywords
// (st.KeywordNames), builtin functions (ir.Builtins), and standard function
// blocks (ir.FBs). A few names (INT, REAL, BOOL, STRING, DINT, LREAL) are
// both a keyword token and an elementary type; they're offered once, as the
// type.
func staticCompletions() []CompletionItem {
	var items []CompletionItem
	types := map[string]bool{}
	for _, t := range st.ScalarTypeNames() {
		types[t] = true
		items = append(items, CompletionItem{Label: t, Kind: CompletionKindStruct, Detail: "elementary type"})
	}
	for _, k := range st.KeywordNames() {
		if types[k] {
			continue // already offered as a type
		}
		items = append(items, CompletionItem{Label: k, Kind: CompletionKindKeyword})
	}
	for name := range ir.Builtins {
		items = append(items, CompletionItem{Label: name, Kind: CompletionKindFunction, Detail: "builtin function"})
	}
	for name := range ir.FBs {
		items = append(items, CompletionItem{Label: name, Kind: CompletionKindClass, Detail: "standard function block"})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Label < items[j].Label })
	return items
}

// undeclaredName is the identifier an "undeclared identifier" error names,
// or "" for any other error. For `Pump.Speed` or `Pumps[1]` the compiler
// names the base (Pump, Pumps), which is the tag.
func undeclaredName(msg string) string {
	var name string
	if _, err := fmt.Sscanf(msg, "undeclared identifier %q", &name); err != nil {
		return ""
	}
	return name
}
