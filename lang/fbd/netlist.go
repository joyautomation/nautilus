package fbd

import (
	"fmt"
	"strings"

	"github.com/joyautomation/nautilus/lang/fbcatalog"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/st"
)

// netlist is a parsed FBD body: wire definitions, FB instance declarations,
// FB invocations, and coils, in source order.
type netlist struct {
	wires   map[string]expr // wire name -> defining block expression
	wireSrc []string        // wire names in source order (for stable errors)
	fbDecls []fbDecl        // FB instances: inst : TYPE
	nodes   []node          // FB calls and coils, in source order
	// Edit anchors: the LHS name token and the whole statement span of each
	// wire definition, so ops can rename or delete by name.
	wirePos  map[string]exprPos
	wireSpan map[string]exprPos
	// networks in source order (see network); every statement belongs to
	// one, by index: wireNet for wires, fbDecl.net / node.net for the rest.
	networks []network
	wireNet  map[string]int
	// sourceOrder: the block's statements run in the order written, each
	// network as it stands, never reordered by dataflow (order). The LD →
	// FBD hop asks for it (a `(* @order source *)` line first in the block, read
	// only by the ladder entries): a rung runs
	// left to right, so a read written ahead of a block's call reads the
	// value from before the call, as a ladder scan and Logix do.
	sourceOrder bool
	// Execution control, indexed by prepareExec: names whose ENO is read as
	// a wire (a hidden <name>__ENO), and the first coil each EN/ENO wire
	// drives.
	hiddenENO   map[string]bool
	hiddenLine  map[string]int
	hiddenOrder []string
	execFirst   map[string]int
}

// network is one numbered network of the body (#207). A `NETWORK` line
// starts one — `NETWORK 'Dosing line A'`, the title optional — and runs
// to the next; statements before the first NETWORK line form an implicit,
// untitled first network, and a body with no NETWORK line at all is one
// network: exactly the program it always was. Networks execute in order;
// within one, the usual rule holds (an FB call runs before the statements
// that read its outputs, otherwise source order).
type network struct {
	title    string
	line     int  // the NETWORK line (1-based); 0 for the implicit one
	implicit bool // statements before the first NETWORK line
	stmts    int  // statements in it (wires, instances, calls, coils)
}

// curNet is the index of the network statements are being added to.
func (nl *netlist) curNet() int { return len(nl.networks) - 1 }

type fbDecl struct {
	generated bool // named by the transpiler, not the user
	name, typ string
	line      int     // 1-based source line of the declaration
	namePos   exprPos // the instance name token, for rename
	span      exprPos // the whole declaration statement, for delete
	net       int     // the network it is in
}

// node is an ordered netlist statement that becomes an ST statement: an FB
// call or a coil.
type node struct {
	isCall bool
	net    int     // the network it is in
	line   int     // 1-based source line of the statement, for diagnostics
	lhs    exprPos // the leading name token (target / instance), for rename
	span   exprPos // the whole statement, for delete
	// call: inst(pin := expr, ...)
	inst string
	args []namedArg
	// coil: target := expr
	target string
	source expr
}

type namedArg struct {
	pin    string
	pinPos exprPos // the pin-name token, so a disconnect can remove "PIN := expr"
	val    expr
	out    bool // `pin => target`: the standard's output binding — val is
	// the WRITE target (a variable/accessor), not an input source
}

// expr is the FBD expression tree (blocks, refs, literals, negation). Every
// node records the 1-based file span of its tokens — start of the first,
// just past the last — so diagram tooling can map graphical gestures back to
// text edits (replace an argument, insert before it, delete a NOT).
type expr interface {
	isExpr()
	pos() (line, col int)
	end() (line, col int)
}

type exprPos struct{ line, col, endLine, endCol int }

func (p exprPos) pos() (int, int) { return p.line, p.col }
func (p exprPos) end() (int, int) { return p.endLine, p.endCol }

type refExpr struct { // a variable or wire name
	exprPos
	name string
}
type accExpr struct { // array/member accessor chain: Levels[2], m[1][2], tbl[i].val
	exprPos
	base string // the declared variable at the head of the chain
	text string // canonical accessor text, emitted into ST verbatim
}
type pinExpr struct { // FB output pin: inst.pin
	exprPos
	inst, pin string
}
type litExpr struct { // literal, emitted verbatim
	exprPos
	text string
}
type notExpr struct { // inline pin negation
	exprPos
	inner expr
}
type callExpr struct { // operator/function block
	exprPos
	fn   string
	args []expr
	// names[i] is the formal name args[i] was given by (`MN := 0.0`), nil
	// for a positional call — a call is one or the other.
	names []string
	// EN := expr / ENO => target: execution control (docs/functions.md
	// "EN/ENO"). nil when unbound; they are not in args.
	en, eno expr
	// items is every argument in source order (positional, named, EN,
	// ENO), for edits that remove one with its separator.
	items []argItem
	// open is just past '(' — where a new EN := … is inserted.
	open exprPos
}

// argItem is one argument of a call as written: head is its first token
// (the pin name of a named one, else the value), val its value expression.
type argItem struct {
	head exprPos
	val  expr
	pin  string // "" for a positional argument; "EN", "ENO", or the formal name
}

// execControl reports whether the call binds EN or ENO.
func (c callExpr) execControl() bool { return c.en != nil || c.eno != nil }

// reads lists the expressions the call reads: its inputs, and EN.
func (c callExpr) reads() []expr {
	if c.en == nil {
		return c.args
	}
	return append([]expr{c.en}, c.args...)
}

func (refExpr) isExpr()  {}
func (accExpr) isExpr()  {}
func (pinExpr) isExpr()  {}
func (litExpr) isExpr()  {}
func (notExpr) isExpr()  {}
func (callExpr) isExpr() {}

// ── parser (over the ST lexer) ─────────────────────────────────────────────

type netParser struct {
	toks []st.Token
	pos  int
	// lineOffset maps token lines (relative to the FBD body) back to lines in
	// the whole .fbd file, so parse errors point at the real source line.
	lineOffset int
	// end of the most recently consumed token (file-absolute, 1-based; col
	// just past the token) — the closing edge of expression spans.
	lastEndLine, lastEndCol int
	lines                   []string // body lines, for token-width measuring
}

// parseNetlist parses one FBD block's body; lineOffset is the number of file
// lines before it. ladder says the body is lang/ld's output (see
// TranspileLadder): only then is a first-line `(* @order source *)` the
// source-order mark. Anywhere else an `@order` mark is refused by name, so
// FBD of the user's own can't switch off its dataflow order.
func parseNetlist(body string, lineOffset int, ladder bool) (*netlist, error) {
	lines := strings.Split(body, "\n")
	for i, l := range lines {
		if ladder && i == 0 && sourceOrderRe.MatchString(l) {
			continue
		}
		if loc := orderMarkRe.FindStringIndex(l); loc != nil {
			return nil, &ParseError{Line: i + 1 + lineOffset, Col: loc[0] + 1,
				Msg: "`(* @order *)` is the mark the ladder-to-FBD step writes for itself, not FBD source: remove it (an FBD block runs in dataflow order)"}
		}
	}
	toks, lexErrs := st.LexErrors(body)
	for _, e := range lexErrs {
		if e.InString { // as st.Parse does: the literal, not what follows it
			return nil, &ParseError{Line: e.Pos.Line + lineOffset, Col: e.Pos.Col, Msg: e.Msg}
		}
	}
	p := &netParser{toks: toks, lineOffset: lineOffset, lines: lines}
	nl := newNetlist()
	nl.sourceOrder = ladder && sourceOrderRe.MatchString(lines[0])
	for !p.at(st.TokenEOF) {
		if err := p.item(nl); err != nil {
			return nil, err
		}
	}
	nl.foldNames()
	return nl, nil
}

// foldNames makes the netlist's own names case-insensitive (#197): a
// reference to a wire or an FB instance in any casing is rewritten to the
// spelling that defined it — the wire's `name = …`, the instance's
// `inst : TYPE`, or else its first call — so the graph draws one node and
// the transpiler sees one name. Variables are left alone: the ST lowerer
// resolves those.
func (nl *netlist) foldNames() {
	canon := map[string]string{}
	add := func(name string) {
		if k := ir.NameKey(name); canon[k] == "" {
			canon[k] = name
		}
	}
	for _, w := range nl.wireSrc {
		add(w)
	}
	for _, d := range nl.fbDecls {
		add(d.name)
	}
	for _, n := range nl.nodes {
		if n.isCall && !strings.ContainsAny(n.inst, "[.") {
			add(n.inst)
		}
	}
	fix := func(name string) string {
		if c := canon[ir.NameKey(name)]; c != "" {
			return c
		}
		return name
	}
	var walk func(e expr) expr
	walk = func(e expr) expr {
		switch x := e.(type) {
		case refExpr:
			x.name = fix(x.name)
			return x
		case pinExpr:
			x.inst = fix(x.inst)
			return x
		case notExpr:
			x.inner = walk(x.inner)
			return x
		case callExpr:
			args := make([]expr, len(x.args))
			for i, a := range x.args {
				args[i] = walk(a)
			}
			x.args = args
			if x.en != nil {
				x.en = walk(x.en)
			}
			items := make([]argItem, len(x.items))
			for i, it := range x.items {
				it.val = walk(it.val)
				items[i] = it
			}
			x.items = items
			return x
		}
		return e
	}
	for k, e := range nl.wires {
		nl.wires[k] = walk(e)
	}
	for i := range nl.nodes {
		n := &nl.nodes[i]
		if n.isCall {
			n.inst = fix(n.inst)
			for j := range n.args {
				if !n.args[j].out {
					n.args[j].val = walk(n.args[j].val)
				}
			}
			continue
		}
		n.source = walk(n.source)
	}
}

func newNetlist() *netlist {
	return &netlist{wires: map[string]expr{}, wirePos: map[string]exprPos{}, wireSpan: map[string]exprPos{},
		wireNet: map[string]int{}, networks: []network{{implicit: true}}}
}

func (p *netParser) peek() st.Token         { return p.toks[p.pos] }
func (p *netParser) at(t st.TokenType) bool { return p.toks[p.pos].Type == t }

func (p *netParser) next() st.Token {
	t := p.toks[p.pos]
	p.pos++
	p.lastEndLine, p.lastEndCol = t.Line+p.lineOffset, t.Col+p.tokWidth(t)
	return t
}

// tokWidth is the token's source width, for expression end positions. Most
// literals carry their raw source slice; strings drop the quotes, and time
// literals drop their T#/TIME# prefix (measured back from the source).
func (p *netParser) tokWidth(t st.Token) int {
	switch t.Type {
	case st.TokenString:
		return len(t.Literal) + 2
	case st.TokenTimeLiteral:
		if t.Line-1 >= 0 && t.Line-1 < len(p.lines) {
			line := p.lines[t.Line-1]
			if t.Col-1 >= 0 && t.Col-1 < len(line) {
				if h := strings.IndexByte(line[t.Col-1:], '#'); h >= 0 {
					return h + 1 + len(t.Literal)
				}
			}
		}
		return len(t.Literal) + 2 // fallback: assume a "T#" prefix
	default:
		return len(t.Literal)
	}
}

// here is the current token's file-absolute position, for expr nodes.
func (p *netParser) here() exprPos {
	t := p.peek()
	return exprPos{line: t.Line + p.lineOffset, col: t.Col}
}

// span closes an expr's position over everything consumed since `at` — the
// end is just past the last token next() returned.
func (p *netParser) span(at exprPos) exprPos {
	at.endLine, at.endCol = p.lastEndLine, p.lastEndCol
	return at
}

func (p *netParser) posErr(msg string) error {
	t := p.peek()
	return &ParseError{Line: t.Line + p.lineOffset, Col: t.Col, Msg: msg}
}

// ParseError is a netlist parse error with a position in the .fbd file, so
// tooling (LSP diagnostics, the preview) can point at the offending line.
type ParseError struct {
	Line, Col int
	Msg       string
}

func (e *ParseError) Error() string {
	return fmt.Sprintf("fbd: line %d col %d: %s", e.Line, e.Col, e.Msg)
}

// item parses one netlist statement. Statements are terminated by an optional
// ';' but newlines also delimit (the lexer discards newlines, so we key off
// the leading form: IDENT '=' | IDENT ':=' | IDENT ':' | IDENT '(').
func (p *netParser) item(nl *netlist) error {
	// `RETURN := cond` is the one coil whose target is a keyword: it ends
	// the rest of the program or block when cond is true (an LD `( RETURN )`).
	isReturn := p.at(st.TokenReturn) && p.pos+1 < len(p.toks) && p.toks[p.pos+1].Type == st.TokenAssign
	if !p.at(st.TokenIdent) && !isReturn {
		return p.posErr(fmt.Sprintf("expected a wire, coil, or block, got %q", p.peek().Literal))
	}
	if !isReturn && p.atNetworkHeader() {
		return p.networkHeader(nl)
	}
	lhsAt := p.here()
	line := lhsAt.line
	name := p.next().Literal
	lhs := lhsAt
	lhs.endLine, lhs.endCol = lhsAt.line, lhsAt.col+len(name)
	// A coil may write an array element or struct member: Levels[2] := x,
	// M.Cmd := y. The accessor chain becomes part of the target's identity.
	if p.at(st.TokenLBracket) || p.at(st.TokenDot) {
		text, err := p.accessorChain(name)
		if err != nil {
			return err
		}
		if p.at(st.TokenLParen) {
			// Timers[2](IN := …): a call on an element of an array of
			// instances.
			args, err := p.namedArgs()
			if err != nil {
				return err
			}
			lhs = p.span(lhsAt)
			nl.nodes = append(nl.nodes, node{isCall: true, inst: text, args: args, line: line, lhs: lhs, net: nl.curNet()})
			if p.at(st.TokenSemicolon) {
				p.next()
			}
			nl.nodes[len(nl.nodes)-1].span = p.span(lhsAt)
			// It is a statement of the network it is in, like any call
			// (#783: it ran in network 0, out of rung order).
			nl.networks[nl.curNet()].stmts++
			return nil
		}
		if !p.at(st.TokenAssign) {
			return p.posErr(fmt.Sprintf("expected ':=' after %q (only coils write array elements/members)", text))
		}
		name = text
		lhs = p.span(lhsAt) // the rename anchor covers the whole target
	}
	kind := ""
	nodeIdx := -1
	switch p.peek().Type {
	case st.TokenEqual: // wire: name = <block>
		p.next()
		e, err := p.expr()
		if err != nil {
			return err
		}
		if _, prev, dup := ir.Lookup(nl.wires, name); dup {
			if prev != name {
				return p.posErr(fmt.Sprintf("wire %q defined twice (as %q; names are case-insensitive)", name, prev))
			}
			return p.posErr(fmt.Sprintf("wire %q defined twice", name))
		}
		nl.wires[name] = e
		nl.wireSrc = append(nl.wireSrc, name)
		nl.wireNet[name] = nl.curNet()
		kind = "wire"
	case st.TokenAssign: // coil: target := <expr>
		p.next()
		e, err := p.expr()
		if err != nil {
			return err
		}
		nl.nodes = append(nl.nodes, node{target: name, source: e, line: line, lhs: lhs, net: nl.curNet()})
		nodeIdx = len(nl.nodes) - 1
	case st.TokenColon: // FB instance decl: inst : TYPE  (optionally with a call)
		p.next()
		if !p.at(st.TokenIdent) {
			return p.posErr("expected a function-block type after ':'")
		}
		typ := p.next().Literal
		nl.fbDecls = append(nl.fbDecls, fbDecl{name: name, typ: typ, line: line, namePos: lhs, net: nl.curNet()})
		kind = "decl"
		if p.at(st.TokenLParen) { // inline call: inst : TON(IN := ..., ...)
			args, err := p.namedArgs()
			if err != nil {
				return err
			}
			nl.nodes = append(nl.nodes, node{isCall: true, inst: name, args: args, line: line, lhs: lhs, net: nl.curNet()})
			nodeIdx = len(nl.nodes) - 1
		}
	case st.TokenLParen: // FB call: inst(pin := ..., ...)
		args, err := p.namedArgs()
		if err != nil {
			return err
		}
		nl.nodes = append(nl.nodes, node{isCall: true, inst: name, args: args, line: line, lhs: lhs, net: nl.curNet()})
		nodeIdx = len(nl.nodes) - 1
	default:
		return p.posErr(fmt.Sprintf("expected '=', ':=', ':', or '(' after %q", name))
	}
	if p.at(st.TokenSemicolon) {
		p.next()
	}
	nl.networks[nl.curNet()].stmts++
	// Close the whole-statement span (through the trailing ';') and record
	// the edit anchors on whatever this item produced.
	span := p.span(lhsAt)
	switch kind {
	case "wire":
		nl.wirePos[name] = lhs
		nl.wireSpan[name] = span
	case "decl":
		nl.fbDecls[len(nl.fbDecls)-1].span = span
	}
	if nodeIdx >= 0 {
		nl.nodes[nodeIdx].span = span
	}
	return nil
}

// atNetworkHeader reports whether the next tokens are a NETWORK line:
// the word NETWORK (any case) not followed by what would make it a
// statement's name (`=`, `:=`, `:`, `(`, `[`, `.`) — so a tag that happens
// to be called Network still works as one.
func (p *netParser) atNetworkHeader() bool {
	if !strings.EqualFold(p.peek().Literal, "NETWORK") || p.pos+1 >= len(p.toks) {
		return false
	}
	switch p.toks[p.pos+1].Type {
	case st.TokenEqual, st.TokenAssign, st.TokenColon, st.TokenLParen, st.TokenLBracket, st.TokenDot:
		return false
	}
	return true
}

// networkHeader parses `NETWORK ['title'] [;]`, alone on its line, and
// opens the next network. A NETWORK line before any statement names the
// first network rather than adding an empty implicit one in front of it.
func (p *netParser) networkHeader(nl *netlist) error {
	kw := p.next()
	line := kw.Line + p.lineOffset
	title := ""
	if p.at(st.TokenString) && p.peek().Line == kw.Line {
		t := p.next()
		title = st.UnquoteString(t.Literal, t.Quote)
	}
	if p.at(st.TokenSemicolon) {
		p.next()
	}
	if !p.at(st.TokenEOF) && p.peek().Line == kw.Line {
		return p.posErr("a NETWORK line holds only the word NETWORK and an optional 'title'")
	}
	n := network{title: title, line: line}
	if last := &nl.networks[nl.curNet()]; last.implicit && last.stmts == 0 {
		*last = n
		return nil
	}
	nl.networks = append(nl.networks, n)
	return nil
}

// namedArgs parses "(pin := expr, ...)".
func (p *netParser) namedArgs() ([]namedArg, error) {
	if !p.at(st.TokenLParen) {
		return nil, p.posErr("expected '('")
	}
	p.next()
	var args []namedArg
	for !p.at(st.TokenRParen) {
		if !p.at(st.TokenIdent) {
			return nil, p.posErr("expected a pin name")
		}
		pinAt := p.here()
		pin := p.next().Literal
		pinAt.endLine, pinAt.endCol = pinAt.line, pinAt.col+len(pin)
		if p.at(st.TokenOutputAssign) {
			// `pin => target` — IEC's output binding: capture the pin's
			// value into a variable at the call site.
			p.next()
			e, err := p.expr()
			if err != nil {
				return nil, err
			}
			switch e.(type) {
			// A plain variable, an accessor chain, and a single `.member`
			// (a struct field — which the expression grammar reads as a
			// pin, since `inst.Q` and `M.Starts` are spelled alike) are all
			// assignable; anything else has nowhere to write.
			case refExpr, accExpr, pinExpr:
			default:
				return nil, p.posErr(fmt.Sprintf("output binding %q needs a variable target", pin))
			}
			args = append(args, namedArg{pin: pin, pinPos: pinAt, val: e, out: true})
		} else if p.at(st.TokenAssign) {
			p.next()
			e, err := p.expr()
			if err != nil {
				return nil, err
			}
			args = append(args, namedArg{pin: pin, pinPos: pinAt, val: e})
		} else {
			return nil, p.posErr(fmt.Sprintf("FB pin %q needs ':=' (input) or '=>' (output binding)", pin))
		}
		if p.at(st.TokenComma) {
			p.next()
		}
	}
	p.next() // ')'
	return args, nil
}

// expr := 'NOT' expr | primary
//
// An expression is never followed by an operator: FBD has blocks, not
// infix arithmetic, so `a + b` ends the expression at `a`. Said that way
// (nautilus#562), not as the `expected ')'` the next rule would give.
func (p *netParser) expr() (expr, error) {
	if p.at(st.TokenNot) {
		at := p.here()
		p.next()
		inner, err := p.expr()
		if err != nil {
			return nil, err
		}
		return notExpr{exprPos: p.span(at), inner: inner}, nil
	}
	e, err := p.primary()
	if err != nil {
		return nil, err
	}
	if op, fn := p.infixAhead(); fn != "" {
		return nil, p.posErr(fmt.Sprintf("FBD has no operators; write %s(a, b), not a %s b", fn, op))
	}
	if col, ok := p.ampAhead(); ok {
		return nil, &ParseError{Line: p.lastEndLine, Col: col, Msg: "FBD has no operators; write AND(a, b), not a & b"}
	}
	return e, nil
}

// ampAhead finds a `&` (ST's other spelling of AND) between the last token
// and the next one on the same line, before any comment. The lexer drops a
// character it does not know, so the token stream never shows it: without
// this, `a & b` read as two expressions in a row.
func (p *netParser) ampAhead() (col int, ok bool) {
	i := p.lastEndLine - p.lineOffset - 1
	if i < 0 || i >= len(p.lines) {
		return 0, false
	}
	line := p.lines[i]
	end := len(line)
	if t := p.peek(); t.Line+p.lineOffset == p.lastEndLine && t.Col-1 < end {
		end = t.Col - 1
	}
	for c := p.lastEndCol - 1; c >= 0 && c < end; c++ {
		if strings.HasPrefix(line[c:], "//") || st.BlockCommentOpens(line, c) {
			return 0, false // a comment: whatever it says is not code
		}
		if line[c] == '&' {
			return c + 1, true
		}
	}
	return 0, false
}

// infixAhead names the ST operator at the parser's position and the block
// that does its job ("+", "ADD"); fn is "" when the next token is not one.
// NOT is not here: it is FBD's pin negation, and parses.
func (p *netParser) infixAhead() (op, fn string) {
	switch p.peek().Type {
	case st.TokenPlus:
		return "+", "ADD"
	case st.TokenMinus:
		return "-", "SUB"
	case st.TokenStar:
		if p.pos+1 < len(p.toks) && p.toks[p.pos+1].Type == st.TokenStar {
			return "**", "EXPT"
		}
		return "*", "MUL"
	case st.TokenSlash:
		return "/", "DIV"
	case st.TokenMod:
		return "MOD", "MOD"
	case st.TokenEqual:
		return "=", "EQ"
	case st.TokenNotEqual:
		return "<>", "NE"
	case st.TokenLess:
		return "<", "LT"
	case st.TokenLessEq:
		return "<=", "LE"
	case st.TokenGreater:
		return ">", "GT"
	case st.TokenGreaterEq:
		return ">=", "GE"
	case st.TokenAnd:
		return "AND", "AND"
	case st.TokenOr:
		return "OR", "OR"
	case st.TokenXor:
		return "XOR", "XOR"
	}
	return "", ""
}

// primary := literal | IDENT ('.' IDENT)? | IDENT '(' args ')' | '(' expr ')'
func (p *netParser) primary() (expr, error) {
	at := p.here()
	// The boolean/bit/mod operators lex as keyword tokens, not identifiers,
	// but in FBD they're block-function names (AND(a,b), MOD(a,b)). Accept
	// them as function heads when followed by '('.
	if op := opKeyword(p.peek()); op != "" {
		p.next()
		c, err := p.callArgs(op)
		if err != nil {
			return nil, err
		}
		c.exprPos = p.span(at)
		return c, nil
	}
	switch t := p.peek(); t.Type {
	case st.TokenNumber, st.TokenBasedNumber, st.TokenString, st.TokenTimeLiteral, st.TokenTypedLiteral:
		p.next()
		return litExpr{exprPos: p.span(at), text: literalText(t)}, nil
	case st.TokenTrue, st.TokenFalse:
		// TRUE/FALSE lex as keywords; they're boolean literals here.
		p.next()
		return litExpr{exprPos: p.span(at), text: strings.ToUpper(t.Literal)}, nil
	case st.TokenLParen:
		p.next()
		e, err := p.expr()
		if err != nil {
			return nil, err
		}
		if !p.at(st.TokenRParen) {
			return nil, p.posErr("expected ')'")
		}
		p.next()
		return e, nil
	case st.TokenIdent:
		name := p.next().Literal
		switch p.peek().Type {
		case st.TokenLParen: // function/operator block call
			c, err := p.callArgs(fbcatalog.CallName(name))
			if err != nil {
				return nil, err
			}
			c.exprPos = p.span(at)
			return c, nil
		case st.TokenLBracket: // array element (and any trailing members)
			text, err := p.accessorChain(name)
			if err != nil {
				return nil, err
			}
			return accExpr{exprPos: p.span(at), base: name, text: text}, nil
		case st.TokenDot: // FB output pin, or a member chain with indexes
			p.next()
			if p.at(st.TokenNumber) || p.at(st.TokenPartial) { // Word.3 / Word.%X3: part of an integer
				bit := p.next().Literal
				return accExpr{exprPos: p.span(at), base: name, text: name + "." + bit}, nil
			}
			if !p.at(st.TokenIdent) {
				return nil, p.posErr("expected a pin name after '.'")
			}
			pin := p.next().Literal
			// A single `.member` stays a pin read (FB outputs, struct
			// fields); anything longer or indexed is an accessor chain.
			if p.at(st.TokenLBracket) || p.at(st.TokenDot) {
				text, err := p.accessorChain(name + "." + pin)
				if err != nil {
					return nil, err
				}
				return accExpr{exprPos: p.span(at), base: name, text: text}, nil
			}
			return pinExpr{exprPos: p.span(at), inst: name, pin: pin}, nil
		default:
			// TRUE/FALSE lex as idents in some paths — treat boolean words as
			// literals so they emit correctly.
			if u := strings.ToUpper(name); u == "TRUE" || u == "FALSE" {
				return litExpr{exprPos: p.span(at), text: u}, nil
			}
			return refExpr{exprPos: p.span(at), name: name}, nil
		}
	}
	if p.at(st.TokenMinus) {
		return nil, p.posErr("FBD has no operators; negate with SUB(0, a), and write a negative constant as a typed literal (INT#-5, REAL#-1.5)")
	}
	return nil, p.posErr(fmt.Sprintf("unexpected %q in expression", p.peek().Literal))
}

// accessorChain consumes the remaining `[index]` / `.member` segments of an
// accessor that started with head, returning the full canonical text
// ("Levels[2]", "tbl[i].vals[1]"). Indexes are numbers, identifiers, or
// nested accessors — computed indexes go through a named wire first (the
// netlist has no inline arithmetic anywhere else either).
func (p *netParser) accessorChain(head string) (string, error) {
	text := head
	for {
		switch p.peek().Type {
		case st.TokenLBracket:
			p.next()
			idx, err := p.indexText()
			if err != nil {
				return "", err
			}
			if !p.at(st.TokenRBracket) {
				if op, _ := p.infixAhead(); op != "" {
					return "", p.posErr(fmt.Sprintf("an FBD index is a number or a tag, not arithmetic (%s): compute it on a named wire first (i1 = ADD(i, 1)), then index with that wire", op))
				}
				return "", p.posErr("expected ']' after the index")
			}
			p.next()
			text += "[" + idx + "]"
		case st.TokenDot:
			p.next()
			if p.at(st.TokenNumber) || p.at(st.TokenPartial) { // a bit (or %B/%W part) of an integer member
				text += "." + p.next().Literal
				continue
			}
			if !p.at(st.TokenIdent) {
				return "", p.posErr("expected a member name after '.'")
			}
			text += "." + p.next().Literal
		default:
			return text, nil
		}
	}
}

// indexText renders one index expression: a number, or an identifier with
// its own accessor chain.
func (p *netParser) indexText() (string, error) {
	switch t := p.peek(); t.Type {
	case st.TokenNumber:
		p.next()
		return t.Literal, nil
	case st.TokenIdent:
		name := p.next().Literal
		return p.accessorChain(name)
	}
	return "", p.posErr(fmt.Sprintf("expected a number or tag as the index, got %q (compute indexes on a named wire first)", p.peek().Literal))
}

// callArgs parses a block's argument list: positional "(a, b, ...)" or
// formal "(MN := a, IN := b, ...)", either one plus EN := expr and
// ENO => target (execution control, any position).
func (p *netParser) callArgs(fn string) (callExpr, error) {
	c := callExpr{fn: fn}
	p.next() // '('
	c.open = exprPos{line: p.lastEndLine, col: p.lastEndCol}
	positional := 0
	for !p.at(st.TokenRParen) {
		if p.at(st.TokenEOF) {
			return c, p.posErr(fmt.Sprintf("%s: expected ')'", fn))
		}
		head := p.here()
		if p.at(st.TokenIdent) && p.pos+1 < len(p.toks) &&
			(p.toks[p.pos+1].Type == st.TokenAssign || p.toks[p.pos+1].Type == st.TokenOutputAssign) {
			pinTok := p.next()
			pin := pinTok.Literal
			head.endLine, head.endCol = head.line, head.col+len(pin)
			isOut := p.next().Type == st.TokenOutputAssign
			e, err := p.expr()
			if err != nil {
				return c, err
			}
			switch {
			case isOut && strings.EqualFold(pin, "ENO"):
				switch e.(type) {
				case refExpr, accExpr, pinExpr:
				default:
					return c, &ParseError{Line: head.line, Col: head.col, Msg: fmt.Sprintf("%s: ENO => needs a variable to write", fn)}
				}
				if c.eno != nil {
					return c, &ParseError{Line: head.line, Col: head.col, Msg: fmt.Sprintf("%s: ENO bound twice", fn)}
				}
				c.eno = e
				pin = "ENO"
			case isOut:
				return c, &ParseError{Line: head.line, Col: head.col, Msg: fmt.Sprintf("%s has no output %q to bind (a function's result is its OUT wire; => binds ENO only)", fn, pin)}
			case strings.EqualFold(pin, "EN"):
				if c.en != nil {
					return c, &ParseError{Line: head.line, Col: head.col, Msg: fmt.Sprintf("%s: EN given twice", fn)}
				}
				c.en = e
				pin = "EN"
			default:
				c.args = append(c.args, e)
				c.names = append(c.names, pin)
			}
			c.items = append(c.items, argItem{head: head, val: e, pin: pin})
		} else {
			e, err := p.expr()
			if err != nil {
				return c, err
			}
			c.args = append(c.args, e)
			c.items = append(c.items, argItem{head: head, val: e})
			positional++
		}
		switch {
		case p.at(st.TokenComma):
			p.next()
		case !p.at(st.TokenRParen):
			// Reported where the argument ended, not at the stray token: a
			// half-typed call must not swallow the statement after it.
			return c, &ParseError{Line: p.lastEndLine, Col: p.lastEndCol, Msg: fmt.Sprintf("%s: expected ',' or ')' after an argument", fn)}
		}
	}
	p.next() // ')'
	if positional > 0 && len(c.names) > 0 {
		return c, &ParseError{Line: c.open.line, Col: c.open.col, Msg: fmt.Sprintf("%s: give every input by name or none (a call is formal or positional, not both)", fn)}
	}
	return c, nil
}

// opKeyword returns the FBD block-function name for an operator that the ST
// lexer emits as a keyword token (AND/OR/XOR/MOD), else "". These appear in
// FBD only in function form followed by '('.
func opKeyword(t st.Token) string {
	switch t.Type {
	case st.TokenAnd:
		return "AND"
	case st.TokenOr:
		return "OR"
	case st.TokenXor:
		return "XOR"
	case st.TokenMod:
		return "MOD"
	}
	return ""
}

// literalText reconstructs a literal's source text from its token.
func literalText(t st.Token) string {
	switch t.Type {
	case st.TokenString: // as written, so ST reads the same value back
		return string(t.Quote) + t.Literal + string(t.Quote)
	case st.TokenTimeLiteral:
		return "T#" + strings.TrimPrefix(strings.TrimPrefix(t.Literal, "T#"), "t#")
	default:
		return t.Literal
	}
}
