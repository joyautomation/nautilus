// Package ld compiles IEC 61131-3 Ladder Diagram programs written in
// nautilus's textual rung format. IEC defines LD only graphically; this is
// the git-friendly text form — the same posture as the FBD netlist, with
// standard semantics and no vendor dialect.
//
//	PROGRAM Main
//	VAR_EXTERNAL ... END_VAR
//	LD
//	  RUNG seal (* motor seal-in *)
//	    [ Start | Run ] /Stop ( Run )
//
//	  RUNG alarm (* 10 s on-delay *)
//	    Cold t1:TON(PT := T#10S) ( Alm )
//	END_LD
//	END_PROGRAM
//
// Rung grammar, left to right along the power rail:
//
//	Name          NO contact — passes power when Name is TRUE
//	/Name         NC contact — passes power when Name is FALSE
//	/FN(args)     negated function contact — passes power when the call
//	              yields FALSE (negation applies to any BOOL-yielding
//	              contact term: a plain ref, an accessor chain (/t1.Q),
//	              or a function call)
//	+Name         rising-edge contact — one scan TRUE on Name's 0→1
//	              transition (an implicit R_TRIG instance)
//	-Name         falling-edge contact — one scan TRUE on Name's 1→0
//	              transition (an implicit F_TRIG instance)
//	[ a | b ]     parallel branch (legs are series; branches nest)
//	FN(args)      a function used as a contact: GT(TempC, 90.0)
//	inst:TYPE(…)  a function block in the rung (inst may be an element of an
//	              array of instances, Timers[2]): power drives its boolean
//	              input (IN for timers, CU/CD for counters, CLK for edges;
//	              for a USER block, EN if it declares one, else its first
//	              BOOL VAR_INPUT the call doesn't bind by name), power
//	              continues from its boolean output (Q; for a user block,
//	              ENO or its first BOOL VAR_OUTPUT). A rung needs at least
//	              one coil or function block — the block's own output
//	              (inst.Q, inst.ET, …) is a legal sole output.
//	( Name )      output coil: Name := rung condition
//	( S Name )    set coil:    Name := OR(Name, condition)  — latches
//	( R Name )    reset coil:  Name := AND(Name, NOT condition)
//	( P Name )    rising-edge coil:  Name := TRUE for one scan when the
//	              rung condition rises (an implicit R_TRIG instance)
//	( N Name )    falling-edge coil: Name := TRUE for one scan when the
//	              rung condition falls (an implicit F_TRIG instance)
//	{ y := expr } assignment: made when the rung has power at that point
//	              (the IEC function box with EN on the rung, written as
//	              the assignment it is); power passes through unchanged.
//	              Several, separated by ';'. The value is any IEC
//	              expression — y := x, Count := Count + 1, z := (a + b)
//	              / 2 - ABS(c) MOD 4 — and is lowered as a SEL, so it is
//	              evaluated every scan like any block: an index in it
//	              must stay valid while the rung is false.
//
// Contacts and coils take a bit of an integer too — Status.3, Cmd.12 — as
// Logix spells it (docs/functions.md, "Bit access").
//
// Contacts and coils accept the same accessor references as FBD
// (Levels[2], M.Cmd). Series composes as AND, branches as OR.
//
// Edge instances (+Name, -Name, and the P/N coils) are unnamed in the
// text — the compiler derives a stable instance name from the rung name,
// the reference, and the occurrence's position among repeats of the same
// (rung, ref, edge kind) within that rung, so the name — and the R_TRIG's
// retained _prev state — survives an unrelated edit elsewhere in the
// program (a warm swap keys retained FB state by instance name).
//
// A coil writes the power that reaches it and passes that same power on
// (IEC 61131-3), so it may sit anywhere: at the rung's right end, ahead of
// more contacts or a block, or in a branch leg (`A [ B ( X ) | C ( Y ) ]`
// is an output branch). What it passes on is the power that reached it,
// never re-read after its write (see "power at a point" below); a
// ( RETURN ) stays the rung's last element. The coils at the rung's right
// end are its trailing run (Rung.Coils in the graph); one anywhere else is
// an element (Rung.Elements, or a leg), and Rung.EachCoil visits both. A
// function block that is itself the rung's last element (no trailing coil)
// is fine — that's how a rung whose sole output is a TON/CTU reads its own
// .Q/.DN elsewhere — but elements after the rung's last coil, block or
// assignment would drive nothing and are refused.
//
// A rung's elements may sit on its RUNG header line — the compact form a
// short subroutine reads best in — or start on the next line and run over
// as many as they need. Both are the same rung.
//
// # Function blocks written in ladder
//
// A `.ld` file may DEFINE FUNCTION_BLOCKs as well as (or instead of) a
// PROGRAM. Each block is an ordinary IEC POU whose body happens to be
// rungs:
//
//	FUNCTION_BLOCK PumpSeq
//	VAR_INPUT  Start : BOOL; Level : REAL; END_VAR
//	VAR_OUTPUT Run : BOOL; END_VAR
//	VAR        t1 : TON; END_VAR
//	LD
//	  RUNG seal  [ Start | Run ] /Stop ( Run )
//	  RUNG dly   Run t1:TON(PT := T#5S)
//	END_LD
//	END_FUNCTION_BLOCK
//
// The VAR_* sections pass through untouched (VAR_IN_OUT included, so a
// block can take a struct by reference), the LD body becomes an FBD
// netlist like any other, and lang/fbd emits an ordinary ST
// `FUNCTION_BLOCK … END_FUNCTION_BLOCK`. Nothing downstream has a special
// case: ST, FBD and ladder all instantiate it the same way, and the ST
// compiler type-checks every pin. A `.ld` file with no PROGRAM is a
// project LIBRARY, exactly like a PROGRAM-less `.st` — see
// internal/stproject for the composition and its order.
//
// This is what ladder has instead of a JSR: a subroutine with a real
// interface and per-instance retained state, callable as many times as
// you like.
//
// Compilation is a single hop: LD emits an FBD netlist, so the whole FBD
// toolchain — the function vocabulary, user FUNCTION_BLOCKs, arrays, the
// ST lowering, and exact diagnostics — is inherited rather than rebuilt.
package ld

import (
	"fmt"
	"github.com/joyautomation/nautilus/lang/st"
	"regexp"
	"strings"

	"github.com/joyautomation/nautilus/lang/fbcatalog"
)

var (
	ldStartRe = regexp.MustCompile(`(?i)^\s*LD\s*$`)
	ldEndRe   = regexp.MustCompile(`(?i)^\s*END_LD\s*$`)
	// A RUNG header: the keyword, an optional name, an optional (* … *)
	// comment, and — optionally — the rung's elements on the SAME line.
	// A one-line rung reads well when it is short; the elements may also
	// start on the next line and run over as many as they need.
	rungRe = regexp.MustCompile(`(?i)^\s*RUNG\b(?:\s+([A-Za-z_][A-Za-z0-9_]*))?\s*(?:\(\*\s*(.*?)\s*\*\)\s*)?(.*)$`)
)

// HasBlock reports whether source contains an LD … END_LD body. Tested
// against comment-stripped text, so a `(* ... *)` doc comment whose text
// happens to start a line with "LD" doesn't count.
func HasBlock(src string) bool {
	for _, line := range strings.Split(stripComments(src), "\n") {
		if ldStartRe.MatchString(line) {
			return true
		}
	}
	return false
}

// Transpile rewrites an LD file as an FBD-netlist file. libs are project
// library sources (ST or LD) whose FUNCTION_BLOCK signatures are in scope —
// what a rung needs to know where a user block's power pins are. Passing
// none is fine: blocks defined in this same file resolve either way, and an
// unresolved type keeps the IN/Q default.
func Transpile(src string, libs ...string) (string, error) {
	out, _, err := TranspileWithLines(src, libs...)
	return out, err
}

// TranspileWithLines also returns, for each 1-based output line, the
// 1-based source line it came from — diagnostics map back through it.
func TranspileWithLines(src string, libs ...string) (string, []int, error) {
	return TranspileWithOptions(src, TranspileOptions{}, libs...)
}

// orderMarkRe finds an `@order` mark anywhere on a line (see
// TranspileWithOptions).
var orderMarkRe = regexp.MustCompile(`\(\*\s*@order\b`)

// TranspileOptions are what a caller may let through that the default
// Transpile refuses.
type TranspileOptions struct {
	// AllowVerbatim compiles a verbatim rung (another tool's text, kept
	// because nautilus cannot carry it: see Verbatim) as a read and a write
	// of each of its operands, so an analysis sees what the rung touches.
	// That is all it does: it is never what the rung does. For analysis
	// only, `naut check` on a Logix project and the Logix writer; nothing
	// that runs or writes the program for another target sets it.
	AllowVerbatim bool
}

// VerbatimError is a verbatim rung met by a consumer that cannot carry it.
type VerbatimError struct {
	Line   int // the RUNG header's line
	Rung   string
	Vendor string
	Reason string
}

func (e *VerbatimError) Error() string {
	return fmt.Sprintf("ld: line %d: rung %s is kept as %s text (@%s verbatim: %s): nautilus cannot run it, "+
		"or write it for any target but %s", e.Line, e.Rung, vendorName(e.Vendor), e.Vendor, e.Reason, vendorName(e.Vendor))
}

func vendorName(v string) string {
	if v == "logix" {
		return "Logix"
	}
	return v
}

// TranspileWithOptions is TranspileWithLines with opts.
func TranspileWithOptions(src string, opts TranspileOptions, libs ...string) (string, []int, error) {
	if err := checkDuplicateFBs(src); err != nil {
		return "", nil, err
	}
	// The `(* @order source *)` mark below is this hop's own: the FBD side
	// honours it in ladder text only (fbd.TranspileLadder). Written by hand
	// (in an FBD body this file passes through, say) it would switch that
	// body's dataflow order off, so it is refused by name.
	for i, l := range strings.Split(src, "\n") {
		if orderMarkRe.MatchString(l) {
			return "", nil, fmt.Errorf("ld: line %d: `(* @order *)` is the mark the ladder-to-FBD step writes for itself, not ladder source: remove it", i+1)
		}
	}
	res := newResolver(src, libs)
	lines := strings.Split(src, "\n")
	// Structural matches (LD / END_LD / RUNG headers) are tested against
	// the comment-stripped text so a `(* ... *)` doc comment whose text
	// happens to start a line with one of those keywords is never mistaken
	// for real code; the RUNG match is then re-read from the ORIGINAL line
	// so its `(* ... *)` header comment (if any) still comes through.
	strippedLines := strings.Split(stripComments(src), "\n")
	var out []string
	var lineOf []int
	emit := func(text string, srcLine int) {
		out = append(out, text)
		lineOf = append(lineOf, srcLine)
	}

	inLD, sawLD := false, false
	pou := "" // the FUNCTION_BLOCK open, "" in the PROGRAM: a verbatim rung's constants
	consts := constantNames(src)
	var rung *rungParse
	// Rung-power variables the current LD body needs (see compile), declared
	// in a VAR block inserted just before its FBD line.
	var power []string
	fbdAt, fbdLine := 0, 0
	// userNames: every name the file writes, which a generated power BOOL
	// must not be.
	userNames := map[string]bool{}
	for _, n := range identRe.FindAllString(stripComments(src), -1) {
		userNames[strings.ToUpper(n)] = true
	}
	flushRung := func() error {
		if rung == nil {
			return nil
		}
		stmts, pv, err := rung.compile(res)
		if err != nil {
			return err
		}
		for _, v := range pv {
			if userNames[strings.ToUpper(v)] {
				return fmt.Errorf("ld: rung %s (line %d): %s is the name of the BOOL this rung stores its power in, and the file uses it too: rename yours", rung.name, rung.line, v)
			}
		}
		power = append(power, pv...)
		for _, s := range stmts {
			emit("  "+s, rung.line)
		}
		rung = nil
		return nil
	}

	for i := 0; i < len(lines); i++ {
		raw := lines[i]
		n := i + 1
		stripped := strippedLines[i]
		if !inLD {
			if m := fbStartRe.FindStringSubmatch(stripped); m != nil {
				pou = m[1]
			} else if fbEndRe.MatchString(stripped) {
				pou = ""
			}
		}
		switch {
		case !inLD && ldStartRe.MatchString(stripped):
			inLD, sawLD = true, true
			fbdAt, fbdLine, power = len(out), n, nil
			// A rung runs in the order it is written (the lowering
			// emits it so): the netlist keeps that order when it is read
			// through fbd.TranspileLadder, the only entry that honours
			// this mark.
			emit("FBD", n)
			emit("  (* @order source *)", n)
		case inLD && ldEndRe.MatchString(stripped):
			if err := flushRung(); err != nil {
				return "", nil, err
			}
			if len(power) > 0 {
				decl := st.GeneratedMark + " VAR_TEMP " + strings.Join(power, ", ") + " : BOOL; END_VAR (* rung power, evaluated once *)"
				out = append(out[:fbdAt], append([]string{decl}, out[fbdAt:]...)...)
				lineOf = append(lineOf[:fbdAt], append([]int{fbdLine}, lineOf[fbdAt:]...)...)
			}
			inLD = false
			emit("END_FBD", n)
		case inLD:
			trimmed := strings.TrimSpace(raw)
			if rungRe.MatchString(stripped) {
				hdr, err := parseRungHeader(lines, i)
				if err != nil {
					return "", nil, err
				}
				if err := flushRung(); err != nil {
					return "", nil, err
				}
				name := hdr.name
				if name == "" {
					name = fmt.Sprintf("rung%d", n)
				}
				rung = &rungParse{name: name, comment: hdr.comment, rawComment: hdr.raw, line: n, text: hdr.tail, pou: pou,
					allowVerbatim: opts.AllowVerbatim, consts: consts}
				// Each rung is an FBD network of its own, so rungs run top
				// to bottom: within a network an FB call runs before the
				// statements that read it, which across rungs would let a
				// rung read a block a LATER rung calls in the same scan
				// (#783). Between networks a read of a later block sees
				// last scan's value, as on any PLC. A named rung reads as a
				// comment above its network. Any lines the header's own
				// (* … *) comment ran on to (it may span several) are
				// consumed here as part of the header — they carry no code
				// of their own.
				emit("  NETWORK", n)
				emit("  // RUNG "+name, n)
				i = hdr.endLine
			} else if trimmed == "" || strings.HasPrefix(trimmed, "//") {
				// Blank lines and comments pass through inside the block.
				emit(raw, n)
			} else {
				if rung == nil {
					return "", nil, fmt.Errorf("ld: line %d: rung elements before any RUNG", n)
				}
				rung.text += " " + trimmed
			}
		default:
			emit(raw, n)
		}
	}
	if rung != nil {
		if err := flushRung(); err != nil {
			return "", nil, err
		}
	}
	if inLD {
		return "", nil, fmt.Errorf("ld: missing END_LD")
	}
	// Say it in ladder terms: without an LD block the FBD hop would fail
	// next and name ITS body, which is not what the author wrote.
	if !sawLD {
		if strings.TrimSpace(src) == "" {
			return "", nil, fmt.Errorf("ld: empty file — a ladder source must contain an LD ... END_LD body")
		}
		return "", nil, fmt.Errorf("ld: source must contain an LD ... END_LD body")
	}
	return strings.Join(out, "\n"), lineOf, nil
}

// ── rung parsing ────────────────────────────────────────────────────────────

type rungParse struct {
	name    string
	comment string // the header's (* … *) text, if any
	line    int
	text    string // the rung's element text, newlines collapsed
	pou     string // owning FUNCTION_BLOCK, "" for the file's PROGRAM
	// A one-line rung carries elements on the RUNG header itself:
	// headText is that inline text, bodyCol its 1-based column.
	headText string
	bodyCol  int
	// rawComment is the header comment as written (rungHeader.raw).
	rawComment string
	// allowVerbatim: TranspileOptions.AllowVerbatim.
	allowVerbatim bool
	// consts are the file's VAR CONSTANT names (constantNames), which a
	// verbatim rung only reads: a constant cannot be written.
	consts map[string]bool
}

// verbatim reads the rung's header as a verbatim pragma. A verbatim rung
// is its pragma alone: elements beside it are refused.
func (r *rungParse) verbatim() (Verbatim, bool, error) {
	v, ok, err := ParseVerbatim(r.rawComment)
	if !ok {
		if looksVerbatimRe.MatchString(r.rawComment) {
			// A near miss (`@logix-verbatim`, `@siemens verbatim`, the
			// pragma after other text) would be an empty rung, which
			// every writer writes as one: refused, never carried so.
			return v, true, fmt.Errorf("ld: line %d: rung %s: its header comment reads like a verbatim pragma but is not one: "+
				"the pragma is the whole comment, `@logix verbatim text: '…', reason: '…'`; "+
				"a rung header comment that is not the pragma names no @…verbatim", r.line, r.name)
		}
		if strings.TrimSpace(r.text) == "" && textKeyRe.MatchString(r.rawComment) {
			// A pragma with a typo (the @ dropped, `verbatm`) would be
			// an empty rung too.
			return v, true, fmt.Errorf("ld: line %d: rung %s has no elements and its header comment has a text: key, "+
				"so it reads like a verbatim pragma but is not one: the pragma is the whole comment, "+
				"`@logix verbatim text: '…', reason: '…'`", r.line, r.name)
		}
		return v, false, nil
	}
	if err != nil {
		return v, true, fmt.Errorf("ld: line %d: rung %s: %v", r.line, r.name, err)
	}
	if strings.TrimSpace(r.text) != "" {
		return v, true, fmt.Errorf("ld: line %d: rung %s is kept verbatim, so it has no elements of its own: "+
			"move %q to a rung of its own", r.line, r.name, strings.TrimSpace(r.text))
	}
	return v, true, nil
}

// element kinds
type contact struct {
	ref string
	neg bool
}
type branch struct{ legs [][]any }
type fnEl struct {
	fn   string
	args string
	neg  bool
}
type fbEl struct {
	inst, typ, args string
}
type coilEl struct {
	ref  string
	mode string // "", "S", "R", "P", "N"
}

// assignEl is `{ target := expr; … }`: assignments made when the rung has
// power at that point, with power passing through unchanged — the IEC
// function box with EN wired to the rung, written as the assignment it is.
type assignEl struct {
	text string
	as   []Assignment
}

// edgeEl is an edge contact (+Name / -Name): an implicit R_TRIG/F_TRIG
// instance whose Q joins the rung's condition like any other contact.
type edgeEl struct {
	ref  string
	rise bool // true: rising (R_TRIG); false: falling (F_TRIG)
}

// edgeCtx names the implicit edge-trigger instances a rung introduces —
// stable across recompiles of unchanged text, so retained state survives
// a warm swap (see the package doc).
type edgeCtx struct {
	rung string
	seen map[string]int
}

func (ec *edgeCtx) name(kind, ref string) string {
	base := kind + "_" + sanitizeIdent(ec.rung) + "_" + sanitizeIdent(ref)
	n := ec.seen[base]
	ec.seen[base] = n + 1
	if n == 0 {
		return base
	}
	return fmt.Sprintf("%s_%d", base, n+1)
}

var identSanitizeRe = regexp.MustCompile(`[^A-Za-z0-9_]+`)

// sanitizeIdent turns a reference (which may carry an accessor chain,
// e.g. Levels[2] or M.Cmd) into a plain identifier fragment for a
// synthesized instance name.
func sanitizeIdent(s string) string {
	s = identSanitizeRe.ReplaceAllString(s, "_")
	s = strings.Trim(s, "_")
	if s == "" {
		return "x"
	}
	if s[0] >= '0' && s[0] <= '9' {
		s = "_" + s
	}
	return s
}

// checkDuplicateFBs reports a FUNCTION_BLOCK name declared twice in one
// file. The ST compiler catches it too, but only after the whole file has
// been transpiled — and it cannot say which LADDER line the second one is
// on, which is the only thing the author wants to know.
//
// Scanned on comment-stripped text: a `(* ... *)` block comment whose text
// happens to contain a line starting "FUNCTION_BLOCK Name" — documentation
// showing example code, say — must not read as a second declaration.
func checkDuplicateFBs(src string) error {
	seen := map[string]int{}
	for i, l := range strings.Split(stripComments(src), "\n") {
		m := fbStartRe.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		key := strings.ToUpper(m[1])
		if prev, dup := seen[key]; dup {
			return fmt.Errorf("ld: line %d: FUNCTION_BLOCK %s is already declared on line %d", i+1, m[1], prev)
		}
		seen[key] = i + 1
	}
	return nil
}

// compile lowers one rung to netlist statements. power names the BOOL
// variables the rung stores power in, when it needs any (the caller
// declares them): a power read after a write that may change it (see
// lowering), and the condition several coils share when one of them
// writes what it reads.
func (r *rungParse) compile(res *resolver) (stmts []string, power []string, err error) {
	v, isV, err := r.verbatim()
	if err != nil {
		return nil, nil, err
	}
	if isV {
		if !r.allowVerbatim {
			return nil, nil, &VerbatimError{Line: r.line, Rung: r.name, Vendor: v.Vendor, Reason: v.Reason}
		}
		// Each operand read and written, unconditionally: what the rung
		// touches, for an analysis, never what it does.
		return v.analysisStmts(r.pou, r.consts), nil, nil
	}
	p := &rungTok{src: r.text, line: r.line}
	elems, err := p.series(false)
	if err != nil {
		return nil, nil, err
	}
	if p.peek() != "" {
		return nil, nil, p.errf("unexpected %q", p.peek())
	}
	// An empty rung (a RUNG line and nothing else, its comment the only
	// content) does nothing: a comment rung, kept so a routine keeps its
	// rungs where they were. A rung with elements but no output is still
	// refused below.
	if len(elems) == 0 {
		return nil, nil, nil
	}

	// Split trailing coils from the condition elements.
	var coils []coilEl
	condEnd := len(elems)
	for condEnd > 0 {
		if c, ok := elems[condEnd-1].(coilEl); ok {
			coils = append([]coilEl{c}, coils...)
			condEnd--
			continue
		}
		break
	}
	for i, c := range coils {
		if c.mode == "RETURN" && i != len(coils)-1 {
			return nil, nil, fmt.Errorf("ld: rung %s (line %d): ( RETURN ) must be the rung's last coil: a coil after it would never run", r.name, r.line)
		}
	}
	// A coil ahead of other elements, or in a branch leg, passes its power
	// on (IEC 61131-3); a ( RETURN ) there would end the scan with the
	// rest of the rung unrun, so it stays the rung's last element.
	if hasReturn(elems[:condEnd]) {
		return nil, nil, fmt.Errorf("ld: rung %s (line %d): ( RETURN ) must be the rung's last element: what follows it would never run", r.name, r.line)
	}
	// A rung's only output may be a function block instance — its own
	// output (inst.Q, inst.DN, …) is read elsewhere, the same way a coil
	// would be — or an assignment, or a coil in a branch leg. Only a bare
	// rung (no coil, no FB, no assignment anywhere) is illegal.
	if len(coils) == 0 && !hasOutput(elems) {
		return nil, nil, fmt.Errorf("ld: rung %s (line %d): a rung needs at least one coil, function block or assignment", r.name, r.line)
	}
	// Without a trailing coil, the rung's output is its last block,
	// assignment or coil: anything after it would be evaluated into a
	// condition nothing reads, so refuse it rather than drop it silently.
	// With a trailing coil, a block can sit anywhere and power continues
	// from its output pin.
	if len(coils) == 0 && !hasOutput(elems[len(elems)-1:]) {
		return nil, nil, fmt.Errorf("ld: rung %s (line %d): the elements after the rung's last coil, function block or assignment drive nothing — end the rung with a coil, or end it at the block", r.name, r.line)
	}

	ec := &edgeCtx{rung: r.name, seen: map[string]int{}}
	lw := &lowering{rung: r.name, ec: ec, stmts: &stmts, res: res, coils: len(coils)}
	cond, err := lw.series(elems[:condEnd], true)
	if err != nil {
		return nil, nil, fmt.Errorf("ld: rung %s (line %d): %w", r.name, r.line, err)
	}
	power = lw.stored

	// Several coils share the condition, evaluated once. A named wire says
	// so in the netlist, but FBD inlines a wire at every read — so when a
	// coil writes a tag the condition reads (`/Lamp ( Lamp ) ( Horn )`),
	// the condition is stored in a BOOL variable instead, or a later coil
	// would see the earlier coil's write.
	if len(coils) > 1 && cond != "TRUE" {
		// (A user FUNCTION contact feeding several coils is stored by
		// the lowering already, so it runs once.)
		if coilsFeedCondition(coils, cond) {
			// A generated name (a double underscore, like FBD's hidden
			// <name>__ENO): never one of the user's own variables.
			pv := r.name + "__power"
			power = append(power, pv)
			stmts = append(stmts, fmt.Sprintf("%s := %s", pv, cond))
			cond = pv
		} else {
			wire := "w_" + r.name
			stmts = append(stmts, fmt.Sprintf("%s = %s", wire, cond))
			cond = wire
		}
	}
	for _, c := range coils {
		stmts = append(stmts, coilStmts(c, cond, ec)...)
	}
	return stmts, power, nil
}

// coilStmts are the statements of one coil driven by cond: a trailing
// coil, or one mid-rung, which then passes cond on unchanged.
func coilStmts(c coilEl, cond string, ec *edgeCtx) []string {
	switch c.mode {
	case "S":
		return []string{fmt.Sprintf("%s := OR(%s, %s)", c.ref, c.ref, cond)}
	case "R":
		return []string{fmt.Sprintf("%s := AND(%s, NOT %s)", c.ref, c.ref, cond)}
	case "P":
		inst := ec.name("rt", c.ref)
		return []string{fmt.Sprintf("%s : R_TRIG(CLK := %s)", inst, cond), fmt.Sprintf("%s := %s.Q", c.ref, inst)}
	case "N":
		inst := ec.name("ft", c.ref)
		return []string{fmt.Sprintf("%s : F_TRIG(CLK := %s)", inst, cond), fmt.Sprintf("%s := %s.Q", c.ref, inst)}
	case "RETURN":
		return []string{fmt.Sprintf("RETURN := %s", cond)}
	default:
		return []string{fmt.Sprintf("%s := %s", c.ref, cond)}
	}
}

var condIdentRe = regexp.MustCompile(`(^|[^.A-Za-z0-9_])([A-Za-z_][A-Za-z0-9_]*)`)

// coilsFeedCondition reports whether any coil writes a variable the
// condition reads, comparing root names case-insensitively (`M.Cmd` and
// `Levels[2]` write M and Levels). Over-matching only costs a variable.
func coilsFeedCondition(coils []coilEl, cond string) bool {
	reads := map[string]bool{}
	for _, m := range condIdentRe.FindAllStringSubmatch(cond, -1) {
		reads[strings.ToUpper(m[2])] = true
	}
	for _, c := range coils {
		root := c.ref
		if i := strings.IndexAny(root, ".["); i >= 0 {
			root = root[:i]
		}
		if reads[strings.ToUpper(strings.TrimSpace(root))] {
			return true
		}
	}
	return false
}

// hasOutput reports whether elems contains an output — a function block
// instance, an assignment or a coil — anywhere: top level or nested in a
// branch leg.
func hasOutput(elems []any) bool {
	for _, e := range elems {
		switch x := e.(type) {
		case fbEl, assignEl, coilEl:
			return true
		case branch:
			for _, leg := range x.legs {
				if hasOutput(leg) {
					return true
				}
			}
		}
	}
	return false
}

// hasReturn reports whether elems holds a ( RETURN ) coil anywhere.
func hasReturn(elems []any) bool {
	for _, e := range elems {
		switch x := e.(type) {
		case coilEl:
			if x.mode == "RETURN" {
				return true
			}
		case branch:
			for _, leg := range x.legs {
				if hasReturn(leg) {
					return true
				}
			}
		}
	}
	return false
}

// ── power at a point ────────────────────────────────────────────────────────
//
// A rung is lowered left to right, legs top to bottom, each element once —
// the order Logix and an IEC scan evaluate it in. The power at a point is an
// FBD expression, and FBD inlines it at every read; that is only right while
// nothing the rung has written since changes what the expression reads.
//
// So, before an element that writes (an assignment, a block call), every
// power expression still to be read after it — the series so far, the
// prefix of each enclosing series, the finished legs of each open branch —
// that the write may change is stored in a BOOL (<rung>__pN) first, and read
// from there. Storing is the safe default; an expression stays inlined only
// when the write provably cannot touch it (see touches).

// powerFrame is one series being lowered.
type powerFrame struct {
	// parts are the series' AND terms so far ("TRUE" when empty).
	parts []string
	// fromRail: no enclosing prefix applies — the rung itself. A leg's
	// power-in is the branch's.
	fromRail bool
	// legs are the finished legs' outputs of a branch open in this series,
	// nil when none is open.
	legs []string
}

// lowering lowers one rung's condition elements.
type lowering struct {
	rung   string
	ec     *edgeCtx
	stmts  *[]string
	res    *resolver
	frames []*powerFrame
	// coils: the rung's trailing coils, which read its power at the end.
	coils int
	// stored are the BOOLs power was stored in, for the caller to declare.
	stored []string
}

func andOf(parts []string) string {
	switch len(parts) {
	case 0:
		return "TRUE"
	case 1:
		return parts[0]
	default:
		return "AND(" + strings.Join(parts, ", ") + ")"
	}
}

// power is the power at the current point: the series' own terms, after
// those of each enclosing series up to the rail.
func (l *lowering) power() string {
	var all []string
	for i := len(l.frames) - 1; i >= 0; i-- {
		f := l.frames[i]
		all = append(append([]string(nil), f.parts...), all...)
		if f.fromRail {
			break
		}
	}
	return andOf(all)
}

// writes is what an element may write: the root names (a target's base
// tag), or anything at all.
type writes struct {
	roots map[string]bool
	any   bool
}

var identRe = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)

// rootOf is the base tag a reference writes: Levels[i].Q writes Levels.
func rootOf(ref string) string {
	ref = strings.TrimSpace(ref)
	if i := strings.IndexAny(ref, ".["); i >= 0 {
		ref = ref[:i]
	}
	return strings.ToUpper(strings.TrimSpace(ref))
}

// readsOf is what an expression reads: every name in it, members after a
// dot excluded (an index — a[i] — reads i). any: it calls a user function,
// which may read anything.
func (l *lowering) readsOf(expr string) (roots map[string]bool, any bool) {
	roots = map[string]bool{}
	for _, m := range condIdentRe.FindAllStringSubmatchIndex(expr, -1) {
		name := expr[m[4]:m[5]]
		if strings.HasPrefix(expr[m[5]:], "(") && l.res != nil && l.res.scope != nil {
			if _, user := l.res.scope.Function(name); user {
				any = true
			}
		}
		roots[strings.ToUpper(name)] = true
	}
	return roots, any
}

// touches reports whether w may change what expr reads. A power BOOL this
// rung stored is never written. (Only those: a user's tag may have a
// double underscore in its name too.)
func (l *lowering) touches(expr string, w writes) bool {
	reads, any := l.readsOf(expr)
	for r := range reads {
		if l.isStored(r) {
			continue
		}
		if r == "TRUE" || r == "FALSE" {
			continue
		}
		if any || w.any || w.roots[r] {
			return true
		}
	}
	return false
}

// isStored reports whether name (upper case) is a power BOOL this rung
// stored.
func (l *lowering) isStored(name string) bool {
	for _, s := range l.stored {
		if strings.EqualFold(s, name) {
			return true
		}
	}
	return false
}

// store keeps expr in a new BOOL and returns its name.
func (l *lowering) store(expr string) string {
	name := fmt.Sprintf("%s__p%d", l.rung, len(l.stored)+1)
	l.stored = append(l.stored, name)
	*l.stmts = append(*l.stmts, fmt.Sprintf("%s := %s", name, expr))
	return name
}

// protect stores, ahead of a write, every power expression read after it
// that the write may change. ownLive: the current series' terms are read
// after the element (false for a block whose output replaces them).
func (l *lowering) protect(w writes, ownLive bool) {
	for i, f := range l.frames {
		if (i < len(l.frames)-1 || ownLive) && len(f.parts) > 0 {
			if e := andOf(f.parts); l.touches(e, w) {
				f.parts = []string{l.store(e)}
			}
		}
		for k, leg := range f.legs {
			if l.touches(leg, w) {
				f.legs[k] = l.store(leg)
			}
		}
	}
}

// assignWrites is what an assignment element writes. A value that calls a
// user function may write anything through it.
func (l *lowering) assignWrites(as []Assignment) writes {
	w := writes{roots: map[string]bool{}}
	for _, a := range as {
		// (A dereference target, p^, never gets here: the ST compiler
		// refuses references, lang/st/oorefuse.go.)
		w.roots[rootOf(a.Target)] = true
		if _, any := l.readsOf(a.Value.FBD()); any {
			w.any = true
		}
	}
	return w
}

// blockWrites is what a block call writes: its instance and whatever its
// arguments name (an output binding, Q => x), for a standard block or a
// user block whose body reaches nothing else (resolver.ownWritesOnly);
// any other block may write anything (a VAR_IN_OUT, a global).
func (l *lowering) blockWrites(x fbEl) writes {
	if !fbcatalog.IsStandard(x.typ) && !l.res.ownWritesOnly(x.typ) {
		return writes{any: true}
	}
	if _, user := l.readsOf(fbdArgs(x.args)); user {
		return writes{any: true} // an argument calls a user FUNCTION
	}
	w := writes{roots: map[string]bool{rootOf(x.inst): true}}
	for _, n := range identRe.FindAllString(x.args, -1) {
		w.roots[strings.ToUpper(n)] = true
	}
	return w
}

// series folds a series of condition elements into one FBD expression,
// emitting the statements of its blocks and assignments along the way, and
// returns the series' own output (its terms, without the enclosing prefix:
// a branch's output is ANDed with the prefix by the series it sits in).
func (l *lowering) series(elems []any, fromRail bool) (string, error) {
	f := &powerFrame{fromRail: fromRail}
	l.frames = append(l.frames, f)
	defer func() { l.frames = l.frames[:len(l.frames)-1] }()
	for i, e := range elems {
		// after: this series' power is read after element i — by a later
		// element, by the branch a leg sits in, or by the rung's coils.
		after := i < len(elems)-1 || len(l.frames) > 1 || l.coils > 0
		switch x := e.(type) {
		case contact:
			if x.neg {
				f.parts = append(f.parts, "NOT "+x.ref)
			} else {
				f.parts = append(f.parts, x.ref)
			}
		case fnEl:
			// A contact's arguments are IEC expressions — GT(Raw / Span,
			// 0.5) — spelled for the netlist as prefix calls.
			call := x.fn + "(" + fbdArgs(x.args) + ")"
			if x.neg {
				call = "NOT " + call
			}
			if _, user := l.readsOf(call); !user {
				f.parts = append(f.parts, call)
				continue
			}
			// A user FUNCTION may write anything, where the scan reaches
			// it: what is read after it is stored ahead of it (this
			// series' own terms are read in the same expression, first).
			// It runs once: when the power through it is read again, it
			// is stored.
			l.protect(writes{any: true}, false)
			f.parts = append(f.parts, call)
			if i < len(elems)-1 || len(l.frames) > 1 || l.coils > 1 {
				f.parts = []string{l.store(andOf(f.parts))}
			}
		case edgeEl:
			typ, kind := "R_TRIG", "rt"
			if !x.rise {
				typ, kind = "F_TRIG", "ft"
			}
			inst := l.ec.name(kind, x.ref)
			*l.stmts = append(*l.stmts, fmt.Sprintf("%s : %s(CLK := %s)", inst, typ, x.ref))
			f.parts = append(f.parts, inst+".Q")
		case branch:
			// Each leg's power-in is the branch's: the legs see this
			// series' terms and its prefix (power reads them all).
			f.legs = []string{}
			for _, leg := range x.legs {
				lc, err := l.series(leg, false)
				if err != nil {
					return "", err
				}
				f.legs = append(f.legs, lc)
			}
			f.parts = append(f.parts, "OR("+strings.Join(f.legs, ", ")+")")
			f.legs = nil
		case fbEl:
			in, out := l.res.powerPins(x.typ, x.args)
			// Power past the block is read again after it (pass-through, or
			// the rung's power ANDed with the ENO of a gated block).
			l.protect(l.blockWrites(x), (out == "" || (in == "" && strings.EqualFold(out, "ENO"))) && after)
			pw := l.power()
			gated := false
			switch {
			case in == "":
				// No pin for power to drive: every BOOL input is bound by
				// name (or the block has none). On the rail the block is
				// called as it is. A block that declares ENO (and no EN)
				// under a condition takes the rung's power as its
				// execution control (IEC 61131-3 EN): with the
				// condition false the body does not run and its outputs
				// hold (lower_eneno.go), and the power that leaves the
				// block is that condition ANDed with its output.
				args := strings.TrimSpace(x.args)
				if pw != "TRUE" && !strings.EqualFold(out, "ENO") {
					return "", fmt.Errorf("%s: %s has no free BOOL input for the rung's power — "+
						"leave its power pin unbound, or give the block an EN input", x.inst, x.typ)
				}
				if pw != "TRUE" {
					gated = true
					args = "EN := " + pw + ", " + args
					args = strings.TrimSuffix(args, ", ")
				}
				*l.stmts = append(*l.stmts, fbStmt(x.inst, x.typ, args))
			default:
				if containsPin(x.args, in) {
					return "", fmt.Errorf("%s: the rung's power drives %s — don't pass it as an argument", x.inst, in)
				}
				args := in + " := " + pw
				if strings.TrimSpace(x.args) != "" {
					args += ", " + x.args
				}
				*l.stmts = append(*l.stmts, fbStmt(x.inst, x.typ, args))
			}
			if out == "" {
				// No BOOL output — power passes through unchanged, so
				// whatever conditioned the block still conditions what
				// follows it. (An unconditioned block leaves the rail.)
				continue
			}
			// Power continues from the block's output. In a leg it still
			// ANDs with the branch's power-in, as the leg's output does
			// and as the Logix writer writes it (XIC(inst.DN) on the leg).
			if gated {
				f.parts = append(f.parts, x.inst+"."+out)
				continue
			}
			f.parts = []string{x.inst + "." + out}
		case assignEl:
			// Made when power reaches it: target := SEL(power, target, value)
			// — the value is a block like any other, so it is evaluated
			// every scan, and an index in it must stay valid while the
			// rung is false (a Logix box would be skipped; see the docs).
			// Power passes through unchanged.
			// Several assignments read the power once each, in turn.
			l.protect(l.assignWrites(x.as), after || len(x.as) > 1)
			cond := l.power()
			for _, a := range x.as {
				if cond == "TRUE" {
					*l.stmts = append(*l.stmts, fmt.Sprintf("%s := %s", a.Target, a.Value.FBD()))
				} else {
					*l.stmts = append(*l.stmts, fmt.Sprintf("%s := SEL(%s, %s, %s)", a.Target, cond, a.Target, a.Value.FBD()))
				}
			}
		case coilEl:
			// A coil ahead of other elements, or in a leg: it writes the
			// power that reached it, and passes that same power on
			// (IEC 61131-3). What it passes on is never re-read after its
			// write: a power expression that reads what the coil writes
			// is stored first (protect), so `/X ( X ) ( Y )` gives Y the
			// power /X had before X changed.
			l.protect(l.coilWrites(x), after)
			*l.stmts = append(*l.stmts, coilStmts(x, l.power(), l.ec)...)
		default:
			return "", fmt.Errorf("unexpected element %T", e)
		}
	}
	return andOf(f.parts), nil
}

// coilWrites is what a coil writes: its target's root, and for an edge
// coil its one-shot instance (a name nothing ahead of it reads).
func (l *lowering) coilWrites(c coilEl) writes {
	return writes{roots: map[string]bool{rootOf(c.ref): true}}
}

func containsPin(args, pin string) bool {
	re := regexp.MustCompile(`(?i)(^|[,(\s])` + pin + `\s*:=`)
	return re.MatchString(args)
}

// ── rung tokenizer ──────────────────────────────────────────────────────────

type rungTok struct {
	src  string
	pos  int
	line int
}

func (t *rungTok) errf(format string, a ...any) error {
	return fmt.Errorf("ld: line %d: %s", t.line, fmt.Sprintf(format, a...))
}

func (t *rungTok) ws() {
	for t.pos < len(t.src) && (t.src[t.pos] == ' ' || t.src[t.pos] == '\t') {
		t.pos++
	}
}

// peek returns the next meaningful character as a string ("" at end).
func (t *rungTok) peek() string {
	t.ws()
	if t.pos >= len(t.src) {
		return ""
	}
	return string(t.src[t.pos])
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isIdentStart(c byte) bool {
	return c == '_' || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
}
func isIdentPart(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9')
}

// ident consumes a reference: an identifier with optional accessor chain
// (Levels[2], M.Cmd) — the same references FBD accepts.
func (t *rungTok) ident() (string, error) {
	t.ws()
	start := t.pos
	if t.pos >= len(t.src) || !isIdentStart(t.src[t.pos]) {
		return "", t.errf("expected a name, got %q", t.peek())
	}
	for t.pos < len(t.src) && isIdentPart(t.src[t.pos]) {
		t.pos++
	}
	// accessor chain, verbatim
	for t.pos < len(t.src) {
		switch t.src[t.pos] {
		case '[':
			depth := 0
			for t.pos < len(t.src) {
				if t.src[t.pos] == '[' {
					depth++
				}
				if t.src[t.pos] == ']' {
					depth--
				}
				t.pos++
				if depth == 0 {
					break
				}
			}
			if depth != 0 {
				return "", t.errf("unclosed '[' in reference")
			}
			continue
		case '.':
			// .member, or .3 — a bit of an integer.
			if t.pos+1 < len(t.src) && (isIdentStart(t.src[t.pos+1]) || isDigit(t.src[t.pos+1])) {
				t.pos++
				for t.pos < len(t.src) && isIdentPart(t.src[t.pos]) {
					t.pos++
				}
				continue
			}
			// .%X3 — IEC partial access (%X bit, %B byte, %W word, %D, %L).
			if t.pos+3 < len(t.src) && t.src[t.pos+1] == '%' && strings.ContainsRune("XxBbWwDdLl", rune(t.src[t.pos+2])) && isDigit(t.src[t.pos+3]) {
				t.pos += 3
				for t.pos < len(t.src) && isDigit(t.src[t.pos]) {
					t.pos++
				}
				continue
			}
		}
		break
	}
	return t.src[start:t.pos], nil
}

// rawArgs consumes a balanced "(...)" and returns its inside verbatim.
func (t *rungTok) rawArgs() (string, error) {
	t.ws()
	if t.peek() != "(" {
		return "", t.errf("expected '('")
	}
	depth := 0
	start := t.pos + 1
	for t.pos < len(t.src) {
		switch t.src[t.pos] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				inside := t.src[start:t.pos]
				t.pos++
				return strings.TrimSpace(inside), nil
			}
		}
		t.pos++
	}
	return "", t.errf("unclosed '('")
}

// series parses elements until end of input, a ']' or '|' (inside a branch).
func (t *rungTok) series(inBranch bool) ([]any, error) {
	var out []any
	for {
		switch t.peek() {
		case "", "]", "|":
			if !inBranch && t.peek() != "" {
				return nil, t.errf("unexpected %q outside a branch", t.peek())
			}
			return out, nil
		case "/":
			t.pos++
			ref, err := t.ident()
			if err != nil {
				return nil, err
			}
			if t.pos < len(t.src) && t.src[t.pos] == '(' {
				// Negated function contact: /GT(a, b). Negation applies
				// to any BOOL-yielding contact term, not just plain refs
				// — /t1.Q already worked via the ident() accessor chain.
				args, err := t.rawArgs()
				if err != nil {
					return nil, err
				}
				out = append(out, fnEl{fn: fbcatalog.CallName(ref), args: args, neg: true})
			} else {
				out = append(out, contact{ref: ref, neg: true})
			}
		case "+":
			t.pos++
			ref, err := t.ident()
			if err != nil {
				return nil, err
			}
			out = append(out, edgeEl{ref: ref, rise: true})
		case "-":
			t.pos++
			ref, err := t.ident()
			if err != nil {
				return nil, err
			}
			out = append(out, edgeEl{ref: ref, rise: false})
		case "[":
			t.pos++
			var legs [][]any
			for {
				leg, err := t.series(true)
				if err != nil {
					return nil, err
				}
				legs = append(legs, leg)
				if t.peek() == "|" {
					t.pos++
					continue
				}
				break
			}
			if t.peek() != "]" {
				return nil, t.errf("expected ']' to close the branch")
			}
			t.pos++
			if len(legs) < 2 {
				return nil, t.errf("a branch needs at least two legs ([ a | b ])")
			}
			out = append(out, branch{legs: legs})
		case "{":
			// assignment: { target := expr; … }
			start := t.pos + 1
			depth := 0
			for t.pos < len(t.src) {
				// A comment or a string in the box is text: its braces
				// neither open nor close it.
				if st.BlockCommentOpens(t.src, t.pos) {
					if end, ok := st.BlockCommentEnd(t.src, t.pos); ok {
						t.pos = end
						continue
					}
				}
				if c := t.src[t.pos]; c == '\'' || c == '"' {
					end, _ := st.StringEnd(t.src, t.pos)
					t.pos = end
					continue
				}
				switch t.src[t.pos] {
				case '{':
					depth++
				case '}':
					depth--
				}
				if depth == 0 {
					break
				}
				t.pos++
			}
			if t.pos >= len(t.src) {
				return nil, t.errf("unclosed '{' in an assignment")
			}
			body := strings.TrimSpace(t.src[start:t.pos])
			t.pos++
			as, err := ParseAssignments(body)
			if err != nil {
				return nil, t.errf("assignment { %s }: %v", body, err)
			}
			out = append(out, assignEl{text: PrintAssignments(as), as: as})
		case "(":
			// coil: ( Name ), ( S Name ), ( R Name )
			t.pos++
			t.ws()
			mode := ""
			if t.pos+6 <= len(t.src) && strings.EqualFold(t.src[t.pos:t.pos+6], "RETURN") && (t.pos+6 == len(t.src) || !isIdentPart(t.src[t.pos+6])) {
				// ( RETURN ): ends the scan when the rung is true.
				t.pos += 6
				t.ws()
				if t.peek() != ")" {
					return nil, t.errf("expected ')' to close ( RETURN )")
				}
				t.pos++
				out = append(out, coilEl{mode: "RETURN"})
				continue
			}
			ref, err := t.ident()
			if err != nil {
				return nil, err
			}
			t.ws()
			if t.peek() != ")" && (strings.EqualFold(ref, "S") || strings.EqualFold(ref, "R") || strings.EqualFold(ref, "P") || strings.EqualFold(ref, "N")) {
				mode = strings.ToUpper(ref)
				ref, err = t.ident()
				if err != nil {
					return nil, err
				}
				t.ws()
			}
			if t.peek() != ")" {
				return nil, t.errf("expected ')' to close the coil")
			}
			t.pos++
			out = append(out, coilEl{ref: ref, mode: mode})
		default:
			name, err := t.ident()
			if err != nil {
				return nil, err
			}
			// A function contact's paren is ATTACHED — `GT(TempC, 90.0)`.
			// A detached '(' starts a coil, so `Stop ( Run )` reads as a
			// contact then a coil, never a call.
			attachedParen := t.pos < len(t.src) && t.src[t.pos] == '('
			t.ws()
			if t.pos < len(t.src) && t.src[t.pos] == ':' && (t.pos+1 >= len(t.src) || t.src[t.pos+1] != '=') {
				// inst:TYPE(args) — a function block in the rung
				t.pos++
				typ, err := t.ident()
				if err != nil {
					return nil, err
				}
				args := ""
				if t.peek() == "(" {
					if args, err = t.rawArgs(); err != nil {
						return nil, err
					}
				}
				out = append(out, fbEl{inst: name, typ: typ, args: args})
			} else if attachedParen {
				// FN(args) — a function used as a contact
				args, err := t.rawArgs()
				if err != nil {
					return nil, err
				}
				out = append(out, fnEl{fn: fbcatalog.CallName(name), args: args})
			} else {
				out = append(out, contact{ref: name})
			}
		}
	}
}

// fbdArgs rewrites a call's comma-separated arguments from IEC infix to
// the netlist's prefix calls. An argument that is not an expression (an
// output binding, something the parser does not know) passes through for
// the FBD hop to judge.
func fbdArgs(args string) string {
	parts := splitStatementsOn(args, ',')
	for i, a := range parts {
		a = strings.TrimSpace(a)
		if e, err := ParseExpr(a); err == nil {
			parts[i] = e.FBD()
		} else {
			parts[i] = a
		}
	}
	return strings.Join(parts, ", ")
}

// splitStatementsOn splits on sep outside parentheses, brackets and strings.
// A string, '…' or "…", ends where st's lexer ends it: $' and $" are quotes
// inside it, so 'it$'s;x' is one string.
func splitStatementsOn(s string, sep byte) []string {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\'' || c == '"':
			end, _ := st.StringEnd(s, i)
			i = end - 1
		case st.BlockCommentOpens(s, i):
			// A comment: its brackets and separators are text.
			if end, ok := st.BlockCommentEnd(s, i); ok {
				i = end - 1
			}
		case c == '(' || c == '[':
			depth++
		case c == ')' || c == ']':
			depth--
		case c == sep && depth == 0:
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}

// fbStmt is the netlist line for a block in a rung: `inst : TYPE(args)`
// declares and calls a named instance; an element of an array of
// instances (Timers[2]) is already declared, so it is just called.
func fbStmt(inst, typ, args string) string {
	if strings.ContainsAny(inst, "[.") {
		return fmt.Sprintf("%s(%s)", inst, args)
	}
	return fmt.Sprintf("%s : %s(%s)", inst, typ, args)
}
