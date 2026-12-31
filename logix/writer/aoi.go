package writer

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/joyautomation/nautilus/lang/fbcatalog"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/lang/st"
	"github.com/joyautomation/nautilus/logix/pragma"
)

// User function blocks as Add-On Instructions (logix-authoring.md Phase
// D, step 3). A nautilus FUNCTION_BLOCK — ladder or ST, in a library or
// the program's own file — becomes an AOI definition: VAR_INPUT are
// Required input parameters, VAR_OUTPUT are output parameters read as
// instance.Name, VAR_IN_OUT are InOut parameters (a structure or an
// array, which is all Logix passes by reference), VAR are local tags, and
// the body is the Logic routine in its own language. An instance is a
// tag of the AOI's type.
//
// A ladder call `inst:Block(Pin := tag, ...)` becomes the instruction
// `Block(inst,in1,in2,...)` with an operand per Required parameter and
// InOut, in declaration order (an input marked `@logix required: false` has
// none, and an output marked required is one). The semantics that need a
// rule:
//
//   - Logix skips an AOI whose rung-in is false; nautilus runs the block
//     every scan with its power pin false. So the call always sits at the
//     head of its rung and the rung's condition is written to a generated
//     tag on a helper rung, which is the power pin's operand.
//   - Power continues from the block's BOOL output (ENO or the first
//     BOOL VAR_OUTPUT) as XIC(inst.Out), or from the condition tag when
//     the block has no BOOL output.
//   - `Out => tag` is a copy rung after the call (OTE for a BOOL, MOVE
//     otherwise). Logix skips a bare call (an ENO marked enable-out) while
//     its rung-in is false, and nautilus then leaves the tag alone: the
//     copy rung holds it too (l5x.OutputCopy). A copy that could not copy
//     this call is refused (copyAfter, calledAgain).
//   - VAR_EXTERNAL inside a block has no Logix equivalent (an AOI cannot
//     reach a controller tag) and is refused; promote it to a parameter.
//
// An ST call `inst(Pin := x, ...)` becomes `Block(inst, x, ...);` with the
// same operand order, outputs read as `inst.Out` afterwards.

type aoiDef struct {
	Name   string
	Params []aoiParam
	Locals []tagDef
	// movedPre is the body's (lowered): the locals whose preset the
	// body's logic sets, for CodeValues.
	movedPre map[string]bool
	Rungs    []rungOut // ladder body
	Lines    []string  // ST body
	ST       bool
	// tree is the body as the tree writes it, and own the lowering that
	// wrote it (with the block's source text and name): the body's own text
	// is checked against the tree again once both are renamed (recheckBody).
	tree          []string
	own           *lowered
	ownSrc        string
	ownName       string
	ownSrcComment bool
	ownLine       int
	// enableOut: power leaves a call on the definition's EnableOut, so the
	// call is bare in the rung (finishEnableOut).
	enableOut bool
	// powerOut is the pin a ladder rung's power leaves on (ENO, else the
	// first BOOL output); the power-in pin is chosen per call.
	powerOut string
	// revision, vendor and class are the definition's @logix pragma
	// ("" is the writer's own: 1.0, Standard, and no Vendor attribute);
	// vendorSet says an empty vendor was asked for.
	revision, vendor, class string
	// header is the pragma's stated header (created-by, … description), as
	// an import carried it; unstated parts are the writer's own.
	header    pragma.Found
	vendorSet bool
}

type aoiParam struct {
	Name     string
	DataType string
	Usage    string // Input | Output | InOut
	Dim      int
	Struct   *udt
	// AOI, set for an InOut of another Add-On Instruction's type (an
	// IEC VAR_IN_OUT of a block type): the caller's instance, by reference.
	AOI *aoiDef
	// Str marks a string (strings.go): a structure on Logix, so InOut.
	Str bool
	// Desc is the parameter's Logix description: its declaration's trailing
	// comment (declDescription).
	Desc string
	// IEC is the declared type (TIME for a DINT of milliseconds); Init
	// the declared initial value's text, "" for none.
	IEC  string
	Init string
	// ext, radixOv, required and visible are the parameter's @logix pragma
	// (nil / "" are Logix's defaults for its usage).
	ext, radixOv      string
	required, visible *bool
	// enableOut: the block's ENO (@logix enable-out) is the Add-On
	// Instruction's EnableOut: no parameter of its own (finishEnableOut).
	enableOut bool
}

// paramNames lists the block's parameters of one usage (Input, Output,
// InOut), or all of them for "", for a diagnostic.
func (a *aoiDef) hasOutput() bool {
	for _, p := range a.Params {
		if p.Usage == "Output" {
			return true
		}
	}
	return false
}

func (a *aoiDef) paramNames(usage string) string {
	var names []string
	for _, p := range a.Params {
		if usage == "" || p.Usage == usage {
			names = append(names, p.Name)
		}
	}
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

// isRequired says a Logix call of the block, ladder or ST, passes an
// operand for the parameter (l5x.TakesOperand).
func (p *aoiParam) isRequired() bool {
	req := p.Usage == "Input"
	if p.required != nil {
		req = *p.required
	}
	return l5x.TakesOperand(p.Usage, req)
}

// reimport is a hint for a call of a block with as many Inputs a call leaves
// out as Outputs it passes: an earlier import took the operands for the wrong
// parameters, and their count did not show it. It named no Required output
// (the => bindings are in args), and following another offer would keep the
// misread operands, so the hint comes first.
func (a *aoiDef) reimport(args string) string {
	for _, arg := range splitArgs(args) {
		if pin, _, isOut, _ := splitBinding(arg); isOut && a.param(pin) != nil && a.param(pin).isRequired() {
			return ""
		}
	}
	left, passed := 0, 0
	for i := range a.Params {
		switch p := &a.Params[i]; {
		case p.Usage == "Input" && !p.isRequired():
			left++
		case p.Usage == "Output" && p.isRequired():
			passed++
		}
	}
	if left == 0 || left != passed {
		return ""
	}
	return "if an earlier naut imported this program, import it again and change nothing here: it read the operands of such a call for the wrong parameters. Otherwise: "
}

// callRe finds a function call in a value: few have a Logix expression form.
var callRe = regexp.MustCompile(`[A-Za-z0-9_]\s*\(`)

// setAhead is how to give an input a call has no operand for the value val:
// a rung ahead of the call, with a coil for a BOOL (Logix's MOVE takes none),
// else an assignment.
func (p *aoiParam) setAhead(inst, val string) string {
	ref := inst + "." + p.Name
	if p.DataType != "BOOL" && callRe.MatchString(val) {
		return "compute it on a rung ahead of the call and store it in " + ref
	}
	rung := val + " ( " + ref + " )"
	switch {
	case p.DataType != "BOOL":
		rung = "{ " + ref + " := " + val + " }"
	case strings.EqualFold(val, "TRUE") || val == "1":
		rung = "( " + ref + " )"
	case strings.EqualFold(val, "FALSE") || val == "0":
		rung = "( R " + ref + " )"
	case !isRef(strings.TrimPrefix(val, "/")):
		rung = "contacts for " + val + " and then ( " + ref + " )"
	}
	return "set it on a rung ahead of the call, " + rung
}

func (a *aoiDef) param(name string) *aoiParam {
	for i := range a.Params {
		if strings.EqualFold(a.Params[i].Name, name) {
			return &a.Params[i]
		}
	}
	return nil
}

// resolveAOI builds (once) the AOI for a user block name, from the
// libraries or the program's own file. ok is false with diagnostics
// raised when the block cannot be an AOI.
func (lw *lowered) resolveAOI(name string, line int) (*aoiDef, bool) {
	if strings.EqualFold(name, pidAOI) && !lw.ownsPIDName() {
		name = "PID" // the twin asked for by its own name is the same definition
	}
	key := strings.ToLower(name)
	if a, seen := lw.aois[key]; seen {
		return a, a != nil
	}
	lw.aois[key] = nil
	if isPIDType(name) {
		if lw.ownsPIDName() {
			lw.diag(ruleFunctionBlock, line, "", "%s is the name the Logix writer gives nautilus's PID; rename your block or type %s", pidAOI, pidAOI)
			return nil, false
		}
		name = pidAOI // the definition's name; aois stays keyed "pid"
	}
	src, lang := lw.blockSource(name)
	if src == "" {
		return nil, false
	}
	var a *aoiDef
	var ok bool
	switch lang {
	case "ld":
		a, ok = lw.aoiFromLadder(name, src, line)
	case "st":
		a, ok = lw.aoiFromST(name, src, line)
	}
	if !ok {
		if lw.inAOI {
			lw.diag(ruleFunctionBlock, line, "", "block %s is built on block %s, which cannot be written for the reason given", lw.opts.Program, name)
		}
		return nil, false
	}
	if pf, has := lw.aoiPragma(src, name); has {
		defer lw.inBlock(len(lw.diags), name, src)
		if !lw.checkPragmaFor(pf, "", "block "+name, true, false, "revision", "vendor", "class", "description", "created-by", "created-date", "edited-by", "edited-date", "software-revision", "not-carried") {
			return nil, false
		}
		a.revision, a.vendor, a.class = pf.Revision, pf.Vendor, pf.Class
		a.header = pf
		for _, k := range pf.Keys {
			a.vendorSet = a.vendorSet || k == "vendor"
		}
	}
	lw.aois[key] = a
	lw.aoiOrder = append(lw.aoiOrder, a)
	return a, true
}

// ownsPIDName reports that the project has a block or a type of its own
// under the name the twin takes.
func (lw *lowered) ownsPIDName() bool {
	key := strings.ToLower(pidAOI)
	if _, ok := lw.libs().blocks[key]; ok {
		return true
	}
	if m := lw.top().model; m != nil {
		for _, b := range m.Blocks {
			if strings.EqualFold(b.Name, pidAOI) {
				return true
			}
		}
	}
	return lw.rawTypes[key] != nil
}

// blockSource finds the source that declares a FUNCTION_BLOCK: the
// program's own ladder file first, then each library.
func (lw *lowered) blockSource(name string) (string, string) {
	// nautilus resolves its own blocks ahead of a project's of that name,
	// so PID is always its own, written from pid.st (pid.go).
	if isPIDType(name) || strings.EqualFold(name, pidAOI) && !lw.ownsPIDName() {
		return pidST, "st"
	}
	if lw.model != nil && !lw.st {
		for _, b := range lw.model.Blocks {
			if strings.EqualFold(b.Name, name) {
				return lw.src, "ld"
			}
		}
	}
	if b, ok := lw.libs().blocks[strings.ToLower(name)]; ok {
		return b.src, b.lang
	}
	return "", ""
}

// libIndex is what the libraries declare, read once per lowering. The
// rules ask per operand, and the editor runs them on every keystroke:
// rescanning every library per question cost 100 ms on a 45-line routine
// with a large project library (corpus, 2026-10-05).
type libIndex struct {
	blocks   map[string]libBlock // by lower-cased name; the first library wins
	fbs, fns map[string]bool     // FUNCTION_BLOCKs and FUNCTIONs an ST library declares
}

type libBlock struct{ src, lang string }

// libs builds the index on first use, after the lowering has settled its
// library list (an ST program's own blocks join it), and shares it with
// the block bodies lowered beneath.
func (lw *lowered) libs() *libIndex {
	if lw.libIx != nil {
		return lw.libIx
	}
	ix := &libIndex{blocks: map[string]libBlock{}, fbs: map[string]bool{}, fns: map[string]bool{}}
	for _, lib := range lw.opts.Libs {
		lang := "st"
		if ld.HasBlock(lib) {
			lang = "ld"
		}
		for _, sig := range fbcatalog.ScanSigs(lib) {
			if k := strings.ToLower(sig.Name); ix.blocks[k] == (libBlock{}) {
				ix.blocks[k] = libBlock{lib, lang}
			}
		}
		if prog, err := st.Parse(lib); err == nil {
			for _, fb := range prog.FBDecls {
				ix.fbs[strings.ToLower(fb.Name)] = true
			}
			for _, fn := range prog.FuncDecls {
				ix.fns[strings.ToLower(fn.Name)] = true
			}
		}
	}
	lw.libIx = ix
	return ix
}

// child is a lowering scope for one block body: its own variables, the
// parent's types and options.
func (lw *lowered) child(name string, vars []ld.VarDecl) *lowered {
	c := &lowered{model: &ld.Model{Name: name}, opts: lw.opts, vars: map[string]ld.VarDecl{},
		presetVars: map[string]bool{}, computedIdx: map[string]bool{}, genNames: map[string]string{}, types: lw.types, rawTypes: lw.rawTypes, typeSrc: lw.typeSrc, enums: lw.enums, structTypes: lw.structTypes,
		aois: lw.aois, inAOI: true, st: lw.st, libIx: lw.libs(), clocks: map[string]bool{}, clockUsed: map[string]bool{},
		strTypes: lw.strTypes, usedStr: lw.usedStr, root: lw.top()}
	c.opts.Program = name
	// A block's locals are its own: the program's scope choices and the
	// manifest's unnamed tags are not the block's to declare.
	c.opts.ControllerScoped, c.opts.AllTags = nil, false
	for _, v := range vars {
		c.vars[strings.ToLower(v.Name)] = v
	}
	return c
}

// takeBlocksOf gives lw what the lowering of a block's body found: its
// diagnostics, and the blocks the body is built on. resolveAOI lists the
// block itself after this, so each block comes after the ones it uses.
func (lw *lowered) takeBlocksOf(c *lowered) {
	lw.diags = append(lw.diags, c.diags...)
	lw.aoiOrder = append(lw.aoiOrder, c.aoiOrder...)
}

// inBlock marks the diagnostics raised since the first n as being at lines of
// src, the library that declares block name. One a nested block already marked
// keeps its own. A block the checked source declares itself needs no mark, and
// nautilus's PID is no file of the project's.
func (lw *lowered) inBlock(n int, name, src string) {
	if src == pidST || src == lw.top().src {
		return
	}
	for i := n; i < len(lw.diags); i++ {
		if d := &lw.diags[i]; d.Lib == "" {
			d.Block, d.Lib, d.File = name, src, lw.opts.LibNames[src]
		}
	}
}

// aoiParams declares a block's interface from its VarDecls, returning the
// parameters and the locals; everything else is a diagnostic.
func (c *lowered) aoiParams(block string, vars []ld.VarDecl, line int) ([]aoiParam, bool) {
	var params []aoiParam
	good := true
	blockSrc, _ := c.blockSource(block)
	cs := fbcatalog.NewCommentSrc(blockSrc)
	for _, v := range vars {
		sec := strings.ToUpper(v.Section)
		switch sec {
		case "VAR_INPUT", "VAR_OUTPUT", "VAR_IN_OUT":
		case "VAR", "VAR_TEMP":
			// A local tag, with the attributes its pragma gives.
			if pf, has := c.pragmaAt(blockSrc, v.Line); has && c.takeReset(&pf, v) {
				if !c.checkPragmaFor(pf, v.Type, "block "+block+" local "+v.Name, false, true, "external-access", "radix", "pre-of") {
					good = false
					continue
				}
				if pf.PreOf != "" {
					c.notePreOf(v, pf)
					continue
				}
				c.declAttrs = &pf
			}
			c.declName, c.declDesc = strings.ToLower(v.Name), c.declDescription(cs, vars, v)
			c.declare(v)
			c.declName, c.declDesc, c.declAttrs = "", "", nil
			continue
		case "VAR_EXTERNAL":
			c.diag(ruleFunctionBlock, v.Line, "", "block %s: VAR_EXTERNAL %s has no Logix equivalent (an Add-On Instruction cannot reach a controller tag); promote it to a VAR_INPUT or VAR_IN_OUT", block, v.Name)
			good = false
			continue
		default:
			c.diag(ruleVarSection, v.Line, "", "block %s: %s %s has no place in an Add-On Instruction; declare it VAR, VAR_INPUT, VAR_OUTPUT or VAR_IN_OUT", block, v.Section, v.Name)
			good = false
			continue
		}
		if !c.checkName(v.Name, v.Line, "") {
			good = false
			continue
		}
		p := aoiParam{Name: v.Name, Init: strings.TrimSpace(v.Init), Desc: c.declDescription(cs, vars, v)}
		typ := strings.TrimSpace(v.Type)
		if m := arrayRe.FindStringSubmatch(typ); m != nil {
			lo, hi := atoiSafe(m[1]), atoiSafe(m[2])
			if m[3] != "" || lo != 0 {
				c.diag(ruleArrayShape, v.Line, "", "block %s: parameter %s: a Logix array is one-dimensional from 0; declare ARRAY [0..%d]", block, v.Name, max(hi-lo, 0))
				good = false
				continue
			}
			p.Dim = hi + 1
			typ = m[4]
		}
		u := strings.ToUpper(typ)
		p.IEC = u
		_, isStr := c.stringType(typ)
		switch {
		case isStr:
			if sec != "VAR_IN_OUT" {
				c.diag(ruleType, v.Line, "", "block %s: %s %s: a string is a structure on Logix, which an Add-On Instruction takes only by reference; declare it VAR_IN_OUT (#1842)", block, sec, v.Name)
				good = false
				continue
			}
			dt, ok := c.useStringType(typ, p.Dim, v.Line, "block "+block+" parameter "+v.Name)
			if !ok {
				good = false
				continue
			}
			p.DataType, p.Str = dt, true
		case scalarTypes[u] != "":
			p.DataType = scalarTypes[u]
		case u == "TIME":
			p.DataType = "DINT"
		case c.rawTypes[strings.ToLower(u)] != nil:
			udt, ok := c.resolveType(typ, v.Line, "block "+block+" parameter "+v.Name)
			if !ok {
				good = false
				continue
			}
			p.DataType, p.Struct = udt.Name, udt
		case c.libs().blocks[strings.ToLower(u)] != (libBlock{}):
			// Another block's instance: Logix passes an AOI only by
			// reference, as an InOut of that AOI's type (IEC 61131-3 ed.3
			// VAR_IN_OUT of a block type).
			if sec != "VAR_IN_OUT" {
				c.diag(ruleType, v.Line, "", "block %s: %s %s: an Add-On Instruction instance is passed only by reference; declare it VAR_IN_OUT", block, sec, v.Name)
				good = false
				continue
			}
			if p.Dim > 0 {
				c.diag(ruleType, v.Line, "", "block %s: parameter %s: an array of Add-On Instruction instances is not in the Logix v1 subset", block, v.Name)
				good = false
				continue
			}
			a, ok := c.resolveAOI(typ, v.Line)
			if !ok {
				good = false
				continue
			}
			p.DataType, p.AOI = a.Name, a
		default:
			c.diag(ruleType, v.Line, "", "block %s: parameter %s: type %s cannot be an Add-On Instruction parameter; use BOOL, SINT, INT, DINT, REAL, LREAL, TIME, a library STRUCT, or (VAR_IN_OUT) another block", block, v.Name, v.Type)
			good = false
			continue
		}
		switch sec {
		case "VAR_INPUT":
			p.Usage = "Input"
			if p.Struct != nil || p.Dim > 0 {
				c.diag(ruleType, v.Line, "", "block %s: VAR_INPUT %s: a structure or array parameter must be VAR_IN_OUT (Logix passes those by reference)", block, v.Name)
				good = false
				continue
			}
		case "VAR_OUTPUT":
			p.Usage = "Output"
			if p.Struct != nil || p.Dim > 0 {
				c.diag(ruleType, v.Line, "", "block %s: VAR_OUTPUT %s: a structure or array parameter must be VAR_IN_OUT", block, v.Name)
				good = false
				continue
			}
		case "VAR_IN_OUT":
			p.Usage = "InOut"
			if p.Struct == nil && p.Dim == 0 && p.AOI == nil && !p.Str {
				c.diag(ruleType, v.Line, "", "block %s: VAR_IN_OUT %s: Logix passes only structures and arrays by reference; make a scalar a VAR_INPUT or VAR_OUTPUT", block, v.Name)
				good = false
				continue
			}
		}
		if pf, has := c.pragmaAt(blockSrc, v.Line); has {
			if !c.checkPragmaFor(pf, p.DataType, "block "+block+" parameter "+v.Name, p.Struct != nil || p.Str || p.AOI != nil, true, "external-access", "radix", "required", "visible", "enable-out") {
				good = false
				continue
			}
			p.ext, p.radixOv, p.required, p.visible = pf.ExternalAccess, pf.Radix, pf.Required, pf.Visible
			if pf.EnableOut {
				if p.Usage != "Output" || p.DataType != "BOOL" || !strings.EqualFold(p.Name, "ENO") {
					c.diag(ruleType, v.Line, "", "block %s: %s: enable-out marks the BOOL VAR_OUTPUT ENO", block, v.Name)
					good = false
					continue
				}
				p.enableOut = true
			}
		}
		if p.Init != "" && p.Str {
			c.diag(ruleInit, v.Line, "", "block %s: parameter %s: a string starts empty on this target (#1842); an initial value is not written", block, v.Name)
			good = false
			continue
		}
		if p.Init != "" && p.Usage != "InOut" {
			if why := timeWhy(p.Init); why != "" && strings.EqualFold(p.IEC, "TIME") {
				c.diag(ruleInit, v.Line, "", "block %s: parameter %s: %s", block, v.Name, why)
				good = false
				continue
			}
			if _, ok := paramLiteral(p, p.Init); !ok {
				c.diag(ruleInit, v.Line, "", "block %s: parameter %s: initial value %q is not a %s literal the Add-On Instruction's default can carry", block, v.Name, p.Init, p.IEC)
				good = false
				continue
			}
		}
		params = append(params, p)
	}
	return params, good
}

func atoiSafe(s string) int {
	n := 0
	fmt.Sscanf(s, "%d", &n)
	return n
}

// aoiFromLadder lowers a ladder FUNCTION_BLOCK's rungs with its own
// variables in scope.
func (lw *lowered) aoiFromLadder(name, src string, line int) (*aoiDef, bool) {
	m, err := ld.Graph(src, lw.opts.Libs...)
	if err != nil {
		lw.diag(ruleFunctionBlock, line, "", "block %s: %v", name, err)
		return nil, false
	}
	defer lw.inBlock(len(lw.diags), name, src)
	var vars []ld.VarDecl
	for _, v := range m.Vars {
		if strings.EqualFold(v.POU, name) {
			vars = append(vars, v)
		}
	}
	c := lw.child(name, vars)
	// The block body is ladder even when the caller is ST: child() copies
	// the caller's st flag, which would make the body's own ladder folds
	// (SET_CLOCK) refuse as if they were ST.
	c.st = false
	c.model = m
	c.src = src
	c.blockAllows(name, src)
	params, ok := c.aoiParams(name, vars, line)
	for _, r := range m.Rungs {
		if strings.EqualFold(r.POU, name) {
			c.scanPresets(r.Elements)
		}
	}
	notes := c.notesByLine()
	c.planClocks(m.Rungs, name)
	c.checkPreOfInstances()
	enoPreset := hasEnableOut(params)
	for _, r := range m.Rungs {
		if strings.EqualFold(r.POU, name) {
			if enoPreset && isENOPreset(r) {
				// The importer's `( ENO )`: Logix's EnableOut starts as the
				// rung-in, which is the call's own.
				enoPreset = false
				continue
			}
			c.rung(r, notes[r.Line])
		}
	}
	c.checkPreOfBound()
	c.checkResetBound()
	c.dropUnusedClocks()
	lw.takeBlocksOf(c)
	if !ok || len(c.diags) > 0 {
		return nil, false
	}
	a := &aoiDef{Name: name, Params: params, Locals: append(c.ctrlTags, c.progTags...), Rungs: c.rungs, movedPre: c.movedPre}
	a.finishEnableOut()
	_, a.powerOut = powerPins(a.Params)
	return a, true
}

// aoiFromST lowers an ST FUNCTION_BLOCK's statements.
func (lw *lowered) aoiFromST(name, src string, line int) (*aoiDef, bool) {
	prog, err := st.Parse(src)
	if err != nil {
		lw.diag(ruleFunctionBlock, line, "", "block %s: %v", name, err)
		return nil, false
	}
	var decl *st.FunctionBlockDecl
	for _, fb := range prog.FBDecls {
		if strings.EqualFold(fb.Name, name) {
			decl = fb
		}
	}
	if decl == nil {
		lw.diag(ruleFunctionBlock, line, "", "block %s: not found in its library", name)
		return nil, false
	}
	defer lw.inBlock(len(lw.diags), name, src)
	var vars []ld.VarDecl
	unfolded := false
	libs := parsedLibs(lw.opts.Libs, src)
	// Source order, as lowering declares the block: a constant folds for
	// every declaration after it. Emitted order below stays as it was.
	blocks := decl.VarBlocks
	for _, vb := range decl.VarBlocks {
		for _, v := range vb.Variables {
			if _, ok := v.Initial.(*st.StructInit); ok && !lw.blockSourceExists(v.Datatype) {
				// As for a program's VAR (stwriter.go): dropped, the
				// parameter or local would start at zero on the controller.
				// A nested instance's is its data (aoidata.go).
				lw.diag(ruleInit, v.Pos.Line, "", "block %s: %s: a structured initial value (Name := ...) has no Logix form yet; set the members in code", name, v.Name)
			}
			init, why := declInit(prog, blocks, v, libs)
			if why != "" {
				lw.diag(ruleInit, v.Pos.Line, "", "block %s: %s: %s", name, v.Name, why)
				unfolded = true
				continue
			}
			vars = append(vars, ld.VarDecl{Name: v.Name, Type: v.Datatype, Init: init, Section: vb.Kind, Line: v.Pos.Line, POU: name})
		}
	}
	if unfolded {
		return nil, false
	}
	c := lw.child(name, vars)
	c.st = true
	c.blockAllows(name, src)
	c.cs = &constScope{file: prog, blocks: blocks, libs: libs}
	params, ok := c.aoiParams(name, vars, line)
	// The body goes out as its own text where that says what the tree says,
	// as a program's does (stsource.go).
	w := &stWriter{lw: c}
	if !lw.opts.TreeSTBlocks {
		w.src = newFBSource(src, prog, decl)
	}
	stmts := decl.Statements
	if hasEnableOut(params) && len(stmts) > 0 && isENOPresetST(stmts[0]) {
		if w.src != nil {
			var next st.Statement
			if len(stmts) > 1 {
				next = stmts[1]
			}
			w.src.skip(stmts[0], next)
		}
		stmts = stmts[1:] // the importer's `ENO := TRUE;`
	}
	c.checkCounterCU(stmts)
	w.block(stmts, 0)
	lines := w.finishSource(name, src)
	lw.takeBlocksOf(c)
	if !ok || len(c.diags) > 0 {
		return nil, false
	}
	a := &aoiDef{Name: name, Params: params, Locals: append(c.ctrlTags, c.progTags...), Lines: lines, ST: true}
	if w.src != nil {
		a.tree, a.own, a.ownSrc, a.ownName, a.ownSrcComment = w.tree, c, src, name, len(w.src.coms) > 0
		a.ownLine = 1 + strings.Count(src[:w.src.b0], "\n")
	}
	a.finishEnableOut()
	_, a.powerOut = powerPins(a.Params)
	return a, true
}

func hasEnableOut(params []aoiParam) bool {
	for _, p := range params {
		if p.enableOut {
			return true
		}
	}
	return false
}

// isENOPreset reports the rung `( ENO )`: an unconditioned plain coil.
func isENOPreset(r ld.Rung) bool {
	n, plain := 0, false
	r.EachCoil(func(c ld.Element) {
		n++
		plain = c.Mode == "" && strings.EqualFold(c.Ref, "ENO")
	})
	return len(r.Elements) == 0 && n == 1 && plain
}

// isENOPresetST reports the statement `ENO := TRUE;`.
func isENOPresetST(s st.Statement) bool {
	as, ok := s.(*st.AssignStmt)
	if !ok {
		return false
	}
	if !strings.EqualFold(as.Target, "ENO") {
		return false
	}
	b, ok := as.Value.(*st.BoolLit)
	return ok && b.Value
}

var enoRe = regexp.MustCompile(`(^|[^A-Za-z0-9_.])ENO\b`)

// finishEnableOut drops the block's ENO from its parameters (EnableOut is
// every definition's own) and spells it EnableOut in the body.
func (a *aoiDef) finishEnableOut() {
	if !hasEnableOut(a.Params) {
		return
	}
	a.enableOut = true
	var keep []aoiParam
	for _, p := range a.Params {
		if !p.enableOut {
			keep = append(keep, p)
		}
	}
	a.Params = keep
	sub := func(t string) string { return enoRe.ReplaceAllString(t, "${1}EnableOut") }
	for i := range a.Rungs {
		a.Rungs[i].Text = sub(a.Rungs[i].Text)
	}
	rename := func(l []string) []string {
		if len(l) == 0 {
			return l
		}
		return strings.Split(renameENO(strings.Join(l, "\n")), "\n")
	}
	a.Lines, a.tree = rename(a.Lines), rename(a.tree)
}

// renameENO spells every name ENO in ST text EnableOut, as a token: a
// comment or a string that says ENO is left alone, and so is a member of
// that name (`x.ENO`).
func renameENO(text string) string {
	var b strings.Builder
	at := 0
	toks := st.Lex(text)
	for i, t := range toks {
		if t.Type != st.TokenIdent || !strings.EqualFold(t.Literal, "ENO") || i > 0 && toks[i-1].Type == st.TokenDot {
			continue
		}
		b.WriteString(text[at:t.Off])
		b.WriteString("EnableOut")
		at = t.End
	}
	b.WriteString(text[at:])
	return b.String()
}

// powerPins picks the pins a ladder rung's power enters and leaves on,
// the way lang/ld does: EN / ENO when declared, else the first BOOL
// input and the first BOOL output.
func powerPins(params []aoiParam) (in, out string) {
	for _, p := range params {
		if p.Usage == "Input" && p.DataType == "BOOL" && strings.EqualFold(p.Name, "EN") {
			in = p.Name
		}
		if p.Usage == "Output" && p.DataType == "BOOL" && strings.EqualFold(p.Name, "ENO") {
			out = p.Name
		}
	}
	for _, p := range params {
		if in == "" && p.Usage == "Input" && p.DataType == "BOOL" {
			in = p.Name
		}
		if out == "" && p.Usage == "Output" && p.DataType == "BOOL" {
			out = p.Name
		}
	}
	return in, out
}

// aoiCall lowers a ladder call of a user block: a helper rung for the
// condition when the block takes power, the instruction with its
// operands, copy rungs for output bindings. It returns the instruction
// text and the continuation contact. partsBefore is the rung's text so far.
func (c *rungCtx) aoiCall(e ld.Element, partsBefore []string, top, railEnd bool) (text, cont string, bare, ok bool) {
	if isPIDType(e.Type) || strings.EqualFold(e.Type, pidAOI) && !c.lw.ownsPIDName() {
		c.lw.diag(ruleFB, c.r.Line, c.r.Name, "%s:%s: the Logix writer does not write a PID in a ladder program yet; call it from an ST program", e.Inst, e.Type)
		return "", "", false, false
	}
	a, ok := c.lw.resolveAOI(e.Type, c.r.Line)
	if !ok {
		if c.lw.aois[strings.ToLower(e.Type)] == nil && c.lw.blockSourceMissing(e.Type) {
			c.lw.diag(ruleFB, c.r.Line, c.r.Name, "%s:%s: not in the Logix v1 subset; the v1 blocks are TON, TOF and CTU, and user blocks declared in this file or a library", e.Inst, e.Type)
		}
		return "", "", false, false
	}
	if v, declared := c.lw.vars[strings.ToLower(e.Inst)]; !declared || !strings.EqualFold(strings.TrimSpace(v.Type), e.Type) {
		return "", "", false, false // the compiler's diagnostic
	}
	if railEnd && !a.hasOutput() {
		// The Studio 5000 build refuses a rung that ends on an Add-On
		// Instruction with no output parameter (RxCMP_E_AUDIT_OUTPUTS: an
		// instruction touching the right rail is not an output instruction).
		c.lw.diag(ruleFBNoOutput, c.r.Line, c.r.Name, "%s:%s ends the rung but %s has no VAR_OUTPUT, and Logix needs an output instruction at the right rail; give %s a VAR_OUTPUT (it can stay unwired) or put a coil after the call", e.Inst, e.Type, e.Type, e.Type)
		return "", "", false, false
	}
	bound := map[string]string{} // own value for an input with no operand
	type capture struct {
		p      *aoiParam
		target string
	}
	var captures []capture
	for _, arg := range splitArgs(e.Args) {
		pin, val, isOut, ok := splitBinding(arg)
		if !ok {
			c.lw.diag(ruleFBPin, c.r.Line, c.r.Name, "%s:%s: cannot read the binding %q", e.Inst, e.Type, arg)
			return "", "", false, false
		}
		p := a.param(pin)
		if p == nil {
			c.lw.diag(ruleFBPin, c.r.Line, c.r.Name, "%s:%s: no parameter %s (parameters: %s)", e.Inst, e.Type, pin, a.paramNames(""))
			return "", "", false, false
		}
		if isOut {
			if p.Usage != "Output" {
				c.lw.diag(ruleFBPin, c.r.Line, c.r.Name, "%s:%s: %s is not an output; capture one of %s with =>", e.Inst, e.Type, pin, a.paramNames("Output"))
				return "", "", false, false
			}
			target, ok := c.ref(val)
			if !ok {
				return "", "", false, false
			}
			if p.isRequired() {
				if first, twice := bound[strings.ToLower(p.Name)]; twice {
					c.lw.diag(ruleFBPin, c.r.Line, c.r.Name, "%s:%s: output %s is Required, so a Logix call stores it in one tag, and this one names two, %s and %s; keep one, and copy %s.%s to the other on a rung after the call", e.Inst, e.Type, p.Name, first, target, e.Inst, p.Name)
					return "", "", false, false
				}
				bound[strings.ToLower(p.Name)] = target // the call stores it
				continue
			}
			captures = append(captures, capture{p, target})
			continue
		}
		if p.Usage == "Output" {
			c.lw.diag(ruleFBPin, c.r.Line, c.r.Name, "%s:%s: %s is an output; capture it with =>", e.Inst, e.Type, pin)
			return "", "", false, false
		}
		if own := e.Inst + "." + p.Name; !p.isRequired() {
			if !strings.EqualFold(strings.TrimSpace(val), own) {
				c.lw.diag(ruleFBPin, c.r.Line, c.r.Name, "%s%s:%s: input %s is not Required, so a Logix call has no operand for it; %s, or mark it required, and every Logix call of %s then passes it", a.reimport(e.Args), e.Inst, e.Type, p.Name, p.setAhead(e.Inst, strings.TrimSpace(val)), e.Type)
				return "", "", false, false
			}
			bound[strings.ToLower(p.Name)] = own
			continue
		}
		operand, ok := c.operand(val, ld.Element{Fn: e.Type, Args: e.Args})
		if !ok {
			return "", "", false, false
		}
		if p.DataType == "BOOL" && p.Usage == "Input" {
			// Logix ladder text has no TRUE or FALSE: a BOOL literal is 1 or 0.
			switch strings.ToUpper(operand) {
			case "TRUE":
				operand = "1"
			case "FALSE":
				operand = "0"
			}
		}
		bound[strings.ToLower(p.Name)] = operand
	}
	// The rung's power lands on EN, else the first BOOL input the call
	// leaves unbound (the ladder compiler's rule). Every input bound: the
	// block takes no power and must sit alone on the rail.
	powerIn := ""
	for _, p := range a.Params {
		if p.Usage == "Input" && p.DataType == "BOOL" && strings.EqualFold(p.Name, "EN") {
			powerIn = p.Name
		}
	}
	if powerIn == "" {
		for _, p := range a.Params {
			if p.Usage == "Input" && p.DataType == "BOOL" {
				if _, isBound := bound[strings.ToLower(p.Name)]; !isBound {
					powerIn = p.Name
					break
				}
			}
		}
	}
	if powerIn != "" && !a.param(powerIn).isRequired() {
		keep := ""
		if !strings.EqualFold(powerIn, "EN") {
			keep = fmt.Sprintf(", or bind %s := %s.%s to leave it at its own value", powerIn, e.Inst, powerIn)
		}
		c.lw.diag(ruleFBPin, c.r.Line, c.r.Name, "%s%s:%s: the rung's power drives input %s, which is not Required, so a Logix call has no operand for it; mark it required%s", a.reimport(e.Args), e.Inst, e.Type, powerIn, keep)
		return "", "", false, false
	}
	enable := ""
	if powerIn != "" {
		if len(partsBefore) == 0 && top {
			enable = "1"
		} else {
			en := "en_" + sanitizeIdent(enRung(c.r)) + "_" + sanitizeIdent(e.Inst)
			marker := ""
			if n := pragma.EnRung(c.r.Comment); n != "" {
				marker = pragma.EnRungMarker(n)
			}
			c.lw.genTagMarked(en, c.r.Line, c.r.Name, marker)
			c.pre = append(c.pre, rungOut{Text: join(partsBefore, top) + "OTE(" + en + ")", Source: c.r.Name, Line: c.r.Line})
			enable = en
		}
		bound[strings.ToLower(powerIn)] = enable
	} else if len(partsBefore) > 0 && !a.enableOut {
		c.lw.diag(ruleFBPin, c.r.Line, c.r.Name, "%s:%s has no free BOOL input for the rung's power; leave its power pin unbound, or give the block an EN input", e.Inst, e.Type)
		return "", "", false, false
	}
	operands := []string{e.Inst}
	for _, p := range a.Params {
		if !p.isRequired() {
			continue
		}
		switch p.Usage {
		case "Input":
			v, ok := bound[strings.ToLower(p.Name)]
			if !ok {
				// IEC keeps an input a call leaves out at its last value, and
				// Logix stores every operand into its parameter: the operand
				// is the instance's own parameter, which stores it back
				// unchanged (not 0, which would write one, #1977).
				v = e.Inst + "." + p.Name
			}
			operands = append(operands, v)
		case "InOut":
			v, ok := bound[strings.ToLower(p.Name)]
			if !ok {
				c.lw.diag(ruleFBPin, c.r.Line, c.r.Name, "%s:%s: VAR_IN_OUT %s must be bound; add %s := a tag", e.Inst, e.Type, p.Name, p.Name)
				return "", "", false, false
			}
			operands = append(operands, v)
		case "Output":
			v, ok := bound[strings.ToLower(p.Name)]
			if !ok {
				c.lw.diag(ruleFBPin, c.r.Line, c.r.Name, "%s%s:%s: output %s is Required, so a Logix call must name a tag for it; add %s => a tag", a.reimport(e.Args), e.Inst, e.Type, p.Name, p.Name)
				return "", "", false, false
			}
			operands = append(operands, v)
		}
	}
	bare = a.enableOut && powerIn == ""
	held := bare && c.stopsPower(partsBefore)
	for _, cp := range captures {
		if !c.copyAfter(e, cp.p.Name, cp.target, l5x.OutputCopy(e.Inst, cp.p.Name, cp.target, cp.p.DataType == "BOOL", held)) {
			return "", "", false, false
		}
	}
	text = e.Type + "(" + strings.Join(operands, ",") + ")"
	switch {
	case a.enableOut:
		// Power leaves on EnableOut, which is the call's own: the rung
		// carries on from the call with no contact.
	case a.powerOut != "":
		cont = "XIC(" + e.Inst + "." + a.powerOut + ")"
	case enable != "" && enable != "1":
		cont = "XIC(" + enable + ")"
	}
	return text, cont, bare, true
}

// stopsPower reports that the Logix text of a rung so far can keep its power
// from what follows (l5x.StopsPower, which the importer asks too).
func (c *rungCtx) stopsPower(parts []string) bool {
	terms, err := l5x.ParseRung(join(parts, true) + ";")
	return err != nil || l5x.StopsPower(terms, func(in *l5x.Instr) (stops, isCall bool) {
		a := c.lw.aois[strings.ToLower(in.Mnemonic)]
		return a != nil && (a.enableOut || a.powerOut != ""), a != nil
	})
}

// copyAfter adds the rung that copies e's output out to target. Those rungs
// run after the whole rung (post), so a ( RETURN ) on it would skip them.
func (c *rungCtx) copyAfter(e ld.Element, out, target, text string) bool {
	returns := false
	c.r.EachCoil(func(e ld.Element) { returns = returns || e.Mode == "RETURN" })
	if returns {
		c.lw.diag(ruleFBPin, c.r.Line, c.r.Name, "%s:%s: the rung that copies %s to %s runs after this one, and this one ends in ( RETURN ), so the controller would not copy it on the scan that returns; put the ( RETURN ) on a rung of its own", e.Inst, e.Type, out, target)
		return false
	}
	c.copies = append(c.copies, outCopy{e.Inst, out, target, len(c.post)})
	c.post = append(c.post, rungOut{Text: text, Source: c.r.Name, Line: c.r.Line})
	return true
}

// calledAgain refuses a second call of an instance whose output the rung
// already copies: the copy runs after both calls.
func (c *rungCtx) calledAgain(e ld.Element) bool {
	for _, cp := range c.copies {
		if strings.EqualFold(cp.inst, e.Inst) {
			c.lw.diag(ruleFBPin, c.r.Line, c.r.Name, "%s:%s is called again later on this rung, and the rung that copies %s to %s runs after both calls, so it would copy the last call's value; give the second call an instance of its own, or a rung of its own", e.Inst, e.Type, cp.out, cp.target)
			return true
		}
	}
	return false
}

func (lw *lowered) blockSourceMissing(name string) bool {
	src, _ := lw.blockSource(name)
	return src == ""
}

// recheckBody checks the block's finished text against the tree's once both
// are renamed (EnableOut, the controller's names), as a program's is
// (recheckST), and falls back to the tree's where they differ.
func (a *aoiDef) recheckBody() {
	if a.own == nil || stCheckSame(a.Lines, a.tree) {
		return
	}
	a.Lines = a.tree
	a.own.warnSTSource(a.ownName, a.ownLine, a.ownSrcComment, a.ownSrc)
}
