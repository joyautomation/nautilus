package st

import (
	"fmt"
	"strconv"
	"strings"
)

// Parser is a recursive descent parser for IEC 61131-3 Structured Text.
type Parser struct {
	tokens  []Token
	pos     int
	pending []VarDecl // carryover from multi-name var declarations ("a, b : INT;")
	spans   map[Statement]Span
}

// tokPos lifts a token's 1-based line/col into an AST Pos. Used by every
// construction site so diagnostics can map an AST node back to source.
func tokPos(tok Token) Pos { return Pos{Line: tok.Line, Col: tok.Col} }

// peekPos returns the current token's source position. Statement / expression
// parsers grab this at entry to tag the node they're about to build.
func (p *Parser) peekPos() Pos { return tokPos(p.peek()) }

// Parse parses Structured Text source into a Program AST.
//
// What the lexer could not read is an error here, where it starts: a
// string literal that is unterminated or holds an unknown $ escape, and a
// (* comment that never closes (nautilus#609). Read on, either swallows
// the rest of its line or file and the parser reports something else, or
// nothing.
func Parse(source string) (*Program, error) {
	tokens, lexErrs := LexErrors(source)
	if len(lexErrs) > 0 {
		e := lexErrs[0]
		return nil, fmt.Errorf("line %d:%d: %s", e.Pos.Line, e.Pos.Col, e.Msg)
	}
	p := &Parser{tokens: tokens}
	return p.parseProgram()
}

func (p *Parser) peek() Token {
	if p.pos >= len(p.tokens) {
		return Token{Type: TokenEOF}
	}
	return p.tokens[p.pos]
}

func (p *Parser) peekAt(offset int) Token {
	idx := p.pos + offset
	if idx >= len(p.tokens) {
		return Token{Type: TokenEOF}
	}
	return p.tokens[idx]
}

func (p *Parser) advance() Token {
	tok := p.peek()
	p.pos++
	return tok
}

func (p *Parser) expect(tt TokenType) (Token, error) {
	tok := p.advance()
	if tok.Type != tt {
		if tok.Type == TokenHash {
			return tok, p.hashPrefixErr(tok)
		}
		return tok, fmt.Errorf("line %d: expected %s, got %s", tok.Line, tt, tok.describe())
	}
	return tok, nil
}

// hashPrefixErr is the one diagnostic for SCL's `#` local prefix (#198),
// wherever it appears: `#state := 10;` on a target, `x := #state;` in an
// expression, a `#` in an argument list. hash is the `#` token, already
// consumed. Nautilus reads IEC 61131-3 Structured Text, where a local is
// written bare; accepting the prefix is a future `dialect: siemens` choice.
func (p *Parser) hashPrefixErr(hash Token) error {
	name := ""
	if next := p.peek(); next.Type == TokenIdent && next.Line == hash.Line {
		name = next.Literal
	}
	if name != "" {
		return fmt.Errorf("line %d: the # prefix is Siemens SCL syntax; write the name without it (%s, not #%s)", hash.Line, name, name)
	}
	return fmt.Errorf("line %d: the # prefix is Siemens SCL syntax; write the name without it", hash.Line)
}

// derefErr is the diagnostic for the pointer dereference operator ^. Nautilus
// has no pointers or references (REF_TO is refused too), so the operator is
// rejected instead of being dropped by the lexer and read as the bare name.
func derefErr(caret Token) error {
	return fmt.Errorf("line %d: the ^ dereference operator is not supported (Nautilus has no pointers or REF_TO); use the variable directly", caret.Line)
}

// calendarLitErr refuses a date or time-of-day literal (D#, DATE#, TOD#,
// TIME_OF_DAY#, DT#, DATE_AND_TIME#). Those types are not run-time types, so
// their literals are rejected too, rather than compiling as bare integers.
func calendarLitErr(tok Token) error {
	prefix, _, _ := strings.Cut(tok.Literal, "#")
	switch strings.ToUpper(prefix) {
	case "D", "DATE", "LDATE", "TOD", "TIME_OF_DAY", "LTOD", "DT", "DATE_AND_TIME", "LDT":
		return fmt.Errorf("line %d: %s# literals are not supported: DATE, TIME_OF_DAY and DATE_AND_TIME are not run-time types", tok.Line, strings.ToUpper(prefix))
	}
	return nil
}

func (p *Parser) match(tt TokenType) bool {
	if p.peek().Type == tt {
		p.advance()
		return true
	}
	return false
}

// ─── Top-level ──────────────────────────────────────────────────────────────

func (p *Parser) parseProgram() (*Program, error) {
	prog := &Program{}
	defer func() { prog.Spans = p.spans }()
	nameSet := false
	progLine := 0 // the PROGRAM keyword's line, where a missing END_PROGRAM is reported

	// File-level prelude: TYPE / FUNCTION_BLOCK / FUNCTION declarations may
	// appear before (or instead of) PROGRAM. A file with no PROGRAM keyword
	// is treated as a "library": its FB/FUNC decls are still registered, and any
	// remaining bare statements parse into prog.Statements as before.
	// TopKeyword captures the first POU keyword we see for category routing.
	for {
		switch p.peek().Type {
		case TokenTypeKw:
			if err := p.parseTypeBlock(prog); err != nil {
				return nil, err
			}
			continue
		case TokenFunctionBlock:
			if prog.TopKeyword == "" {
				prog.TopKeyword = "FUNCTION_BLOCK"
			}
			fb, err := p.parseFunctionBlock()
			if err != nil {
				return nil, err
			}
			prog.FBDecls = append(prog.FBDecls, fb)
			continue
		case TokenFunction:
			if prog.TopKeyword == "" {
				prog.TopKeyword = "FUNCTION"
			}
			fn, err := p.parseFunctionDecl()
			if err != nil {
				return nil, err
			}
			prog.FuncDecls = append(prog.FuncDecls, fn)
			continue
		case TokenVarGlobal:
			// A file-level VAR_GLOBAL block (a GVL file). VAR_GLOBAL CONSTANT
			// declares project-wide constants, not tags (#176). A plain one
			// declares globals for whatever follows it — in a composed
			// source, the PROGRAM (#175); before, it ended the declaration
			// prelude and the PROGRAM after it parsed as a bare statement
			// ("undeclared identifier <ProgramName>").
			isConst := p.globalConstAhead()
			vb, err := p.parseVarBlock()
			if err != nil {
				return nil, err
			}
			if isConst {
				prog.GlobalConsts = append(prog.GlobalConsts, *vb)
			} else {
				vb.FileScope = true
				prog.VarBlocks = append(prog.VarBlocks, *vb)
			}
			continue
		case TokenProgram:
			if prog.TopKeyword == "" {
				prog.TopKeyword = "PROGRAM"
			}
			progLine = p.advance().Line
			nameTok := p.advance()
			prog.Name = nameTok.Literal
			nameSet = true
			prog.BodyStart = nameTok.End
		}
		break
	}

	// Body: var blocks, type blocks, FB declarations, and statements until
	// END_PROGRAM or EOF.
	terminator := TokenEOF
	if nameSet {
		terminator = TokenEndProgram
	}

	for p.peek().Type != terminator && p.peek().Type != TokenEOF {
		switch {
		case p.peek().Type == TokenTypeKw:
			if err := p.parseTypeBlock(prog); err != nil {
				return nil, err
			}
		case p.peek().Type == TokenFunctionBlock:
			fb, err := p.parseFunctionBlock()
			if err != nil {
				return nil, err
			}
			prog.FBDecls = append(prog.FBDecls, fb)
		case p.peek().Type == TokenFunction:
			fn, err := p.parseFunctionDecl()
			if err != nil {
				return nil, err
			}
			prog.FuncDecls = append(prog.FuncDecls, fn)
		case !nameSet && p.peek().Type == TokenVarGlobal && p.globalConstAhead():
			// A library file: its VAR_GLOBAL CONSTANT blocks are file-level
			// constants wherever they sit among its declarations.
			vb, err := p.parseVarBlock()
			if err != nil {
				return nil, err
			}
			prog.GlobalConsts = append(prog.GlobalConsts, *vb)
		case p.isVarBlockStart():
			vb, err := p.parseVarBlock()
			if err != nil {
				return nil, err
			}
			prog.VarBlocks = append(prog.VarBlocks, *vb)
		default:
			stmt, err := p.parseStatement()
			if err != nil {
				return nil, err
			}
			prog.Statements = appendStmt(prog.Statements, stmt)
			continue
		}
		// A declaration among the body's text: the body starts after it.
		if nameSet && p.pos > 0 {
			prog.BodyStart = p.tokens[p.pos-1].End
		}
	}
	if nameSet {
		bodyEnd := p.peek().Off
		if !p.match(TokenEndProgram) {
			// The loop above stops at END_PROGRAM or the end of the file:
			// here it is the end, so the POU never closed (nautilus#609).
			return nil, fmt.Errorf("line %d: PROGRAM %s has no END_PROGRAM", progLine, prog.Name)
		}
		prog.BodyEnd = bodyEnd
		// One POU per file: FUNCTION_BLOCKs and FUNCTIONs belong before
		// END_PROGRAM, so anything after it would silently never compile.
		if t := p.peek(); t.Type != TokenEOF {
			return nil, fmt.Errorf("line %d: unexpected %s after END_PROGRAM; one POU per file (declare FUNCTION_BLOCKs and FUNCTIONs before END_PROGRAM)", t.Line, t.describe())
		}
	}
	if prog.Name == "" {
		prog.Name = "main"
	}
	return prog, nil
}

// parseFunctionBlock parses
//
//	FUNCTION_BLOCK Name
//	    VAR_INPUT ... END_VAR
//	    VAR_OUTPUT ... END_VAR
//	    VAR ... END_VAR        (* internals *)
//	    <body statements>
//	END_FUNCTION_BLOCK
//
// The block kinds are stored on each VarBlock so the lowerer can route
// them into FBDef.Inputs / Outputs / Internals.
func (p *Parser) parseFunctionBlock() (*FunctionBlockDecl, error) {
	startTok := p.advance() // FUNCTION_BLOCK
	nameTok, err := p.expect(TokenIdent)
	if err != nil {
		return nil, fmt.Errorf("line %d: FUNCTION_BLOCK: expected a name, got %s", nameTok.Line, nameTok.describe())
	}
	if err := p.ooFunctionBlockHeaderErr(nameTok); err != nil {
		return nil, err
	}
	fb := &FunctionBlockDecl{Name: nameTok.Literal, Pos: tokPos(startTok), BodyStart: nameTok.End}
	for p.peek().Type != TokenEndFunctionBlock && p.peek().Type != TokenEOF {
		switch {
		case p.isVarBlockStart():
			vb, err := p.parseVarBlock()
			if err != nil {
				return nil, fmt.Errorf("FUNCTION_BLOCK %s: %w", fb.Name, err)
			}
			fb.VarBlocks = append(fb.VarBlocks, *vb)
			fb.BodyStart = p.tokens[p.pos-1].End
		default:
			stmt, err := p.parseStatement()
			if err != nil {
				return nil, fmt.Errorf("FUNCTION_BLOCK %s: %w", fb.Name, err)
			}
			fb.Statements = appendStmt(fb.Statements, stmt)
		}
	}
	fb.BodyEnd = p.peek().Off
	if _, err := p.expect(TokenEndFunctionBlock); err != nil {
		return nil, fmt.Errorf("FUNCTION_BLOCK %s: expected END_FUNCTION_BLOCK", fb.Name)
	}
	return fb, nil
}

// parseFunctionDecl parses
//
//	FUNCTION Name : ReturnType
//	    VAR_INPUT ... END_VAR
//	    VAR ... END_VAR        (* locals *)
//	    <body statements>
//	END_FUNCTION
//
// VAR_OUTPUT / VAR_IN_OUT are rejected at the lowering layer — IEC
// FUNCTIONs are single-return-value only. The return is assigned by
// writing to the function's own name inside the body.
func (p *Parser) parseFunctionDecl() (*FunctionDecl, error) {
	startTok := p.advance() // FUNCTION
	nameTok, err := p.expect(TokenIdent)
	if err != nil {
		return nil, fmt.Errorf("line %d: FUNCTION: expected a name, got %s", nameTok.Line, nameTok.describe())
	}
	if _, err := p.expect(TokenColon); err != nil {
		return nil, fmt.Errorf("FUNCTION %s: expected ':' before return type", nameTok.Literal)
	}
	retType, err := p.parseTypeExpr()
	if err != nil {
		return nil, fmt.Errorf("FUNCTION %s return type: %w", nameTok.Literal, err)
	}
	p.match(TokenSemicolon)
	fn := &FunctionDecl{Name: nameTok.Literal, ReturnType: retType, Pos: tokPos(startTok)}
	for p.peek().Type != TokenEndFunction && p.peek().Type != TokenEOF {
		switch {
		case p.isVarBlockStart():
			vb, err := p.parseVarBlock()
			if err != nil {
				return nil, fmt.Errorf("FUNCTION %s: %w", fn.Name, err)
			}
			fn.VarBlocks = append(fn.VarBlocks, *vb)
		default:
			stmt, err := p.parseStatement()
			if err != nil {
				return nil, fmt.Errorf("FUNCTION %s: %w", fn.Name, err)
			}
			fn.Statements = appendStmt(fn.Statements, stmt)
		}
	}
	if _, err := p.expect(TokenEndFunction); err != nil {
		return nil, fmt.Errorf("FUNCTION %s: expected END_FUNCTION", fn.Name)
	}
	return fn, nil
}

// parseTypeBlock parses TYPE Name : <typeExpr> ; [Name : <typeExpr> ;]* END_TYPE.
func (p *Parser) parseTypeBlock(prog *Program) error {
	p.advance() // TYPE
	for p.peek().Type != TokenEndType && p.peek().Type != TokenEOF {
		nameTok, err := p.expect(TokenIdent)
		if err != nil {
			return fmt.Errorf("type decl: %w", err)
		}
		if _, err := p.expect(TokenColon); err != nil {
			return fmt.Errorf("type decl: %w", err)
		}
		typ, err := p.parseTypeExpr()
		if err != nil {
			return fmt.Errorf("type decl %q: %w", nameTok.Literal, err)
		}
		var init Expression
		if p.match(TokenAssign) {
			if init, err = p.parseExpression(); err != nil {
				return fmt.Errorf("type decl %q initial value: %w", nameTok.Literal, err)
			}
		}
		p.match(TokenSemicolon)
		prog.TypeDecls = append(prog.TypeDecls, TypeDecl{Name: nameTok.Literal, Type: typ, Initial: init, Pos: tokPos(nameTok)})
	}
	p.match(TokenEndType)
	p.match(TokenSemicolon)
	return nil
}

// globalConstAhead reports a VAR_GLOBAL block whose qualifiers (RETAIN /
// CONSTANT, in either order) include CONSTANT. The current token is
// VAR_GLOBAL.
func (p *Parser) globalConstAhead() bool {
	for i := 1; ; i++ {
		switch p.peekAt(i).Type {
		case TokenConstant:
			return true
		case TokenRetain:
			continue
		default:
			return false
		}
	}
}

func (p *Parser) isVarBlockStart() bool {
	switch p.peek().Type {
	case TokenVar, TokenVarInput, TokenVarOutput, TokenVarInOut, TokenVarTemp, TokenVarGlobal, TokenVarExternal:
		return true
	}
	return false
}

func (p *Parser) parseVarBlock() (*VarBlock, error) {
	kindTok := p.advance()
	vb := &VarBlock{Kind: strings.ToUpper(kindTok.Literal), Generated: kindTok.Generated}

	// Optional modifiers: RETAIN / CONSTANT (may appear after the block kind).
	for {
		switch p.peek().Type {
		case TokenRetain:
			p.advance()
			vb.Retain = true
		case TokenConstant:
			p.advance()
			vb.Constant = true
		default:
			goto declarations
		}
	}
declarations:
	for p.peek().Type != TokenEndVar && p.peek().Type != TokenEOF {
		decl, err := p.parseVarDecl()
		if err != nil {
			return nil, err
		}
		vb.Variables = append(vb.Variables, *decl)
		for {
			more, ok := p.drainPending()
			if !ok {
				break
			}
			vb.Variables = append(vb.Variables, *more)
		}
	}
	p.match(TokenEndVar)
	p.match(TokenSemicolon)
	return vb, nil
}

// parseVarDecl parses `name [, name ...]: <typeExpr> [:= initial];`
// Comma-separated names share the same type/initializer (IEC allows `a, b : INT;`).
func (p *Parser) parseVarDecl() (*VarDecl, error) {
	names := []string{}
	nameTok, err := p.expect(TokenIdent)
	if err != nil {
		return nil, fmt.Errorf("var decl: %w", err)
	}
	firstPos := tokPos(nameTok)
	names = append(names, nameTok.Literal)
	for p.match(TokenComma) {
		extra, err := p.expect(TokenIdent)
		if err != nil {
			return nil, fmt.Errorf("var decl: %w", err)
		}
		names = append(names, extra.Literal)
	}
	if _, err := p.expect(TokenColon); err != nil {
		return nil, fmt.Errorf("var decl: %w", err)
	}

	typeExpr, err := p.parseTypeExpr()
	if err != nil {
		return nil, fmt.Errorf("var decl: %w", err)
	}

	var init Expression
	if p.peek().Type == TokenAssign {
		p.advance()
		init, err = p.parseInitial()
		if err != nil {
			return nil, fmt.Errorf("var decl initial: %w", err)
		}
	}
	p.match(TokenSemicolon)

	// Single-name is the overwhelmingly common case; keep the return shape
	// that callers already expect. Multi-name declarations synthesize extra
	// decls that the caller flattens on its own.
	if len(names) == 1 {
		return &VarDecl{Name: names[0], Datatype: typeExpr.String(), Type: typeExpr, Initial: init, Pos: firstPos}, nil
	}
	// Stash extras back into the token stream is awkward; instead we emit
	// the first decl here and the parseVarBlock loop picks up the rest via
	// the leftover-name mechanism. Simpler: return a synthetic block-level
	// error if this path is hit — but IEC really does allow it, so we
	// flatten inline: all N decls end up in the surrounding block through
	// successive calls. Since our contract is one-decl-per-call, we push
	// the extra names onto a sibling mechanism: synthesize them as a
	// peek-ahead in the parser is overkill. Every name shares the type
	// and the initializer (IEC 61131-3: `a, b : INT := 5` starts both at
	// 5); we return the first and stash the rest onto p.pending for the
	// next parseVarDecl call.
	first := &VarDecl{Name: names[0], Datatype: typeExpr.String(), Type: typeExpr, Initial: init, Pos: firstPos}
	for _, n := range names[1:] {
		p.pending = append(p.pending, VarDecl{Name: n, Datatype: typeExpr.String(), Type: typeExpr, Initial: init, Pos: firstPos})
	}
	return first, nil
}

// pending holds additional VarDecls produced by multi-name declarations.
// parseVarBlock drains these before reading the next token.
// Declared as a field via a compile-time init below to avoid touching every
// existing Parser construction site.
func (p *Parser) drainPending() (*VarDecl, bool) {
	if len(p.pending) == 0 {
		return nil, false
	}
	decl := p.pending[0]
	p.pending = p.pending[1:]
	return &decl, true
}

// ─── Type expressions ───────────────────────────────────────────────────────

// parseInitial reads a declaration's initial value: an expression, an
// array initialization `[value, ...]`, or a structured initialization
// `(Name := value, ...)` — told apart from a parenthesized expression by
// its `Name :=` head.
func (p *Parser) parseInitial() (Expression, error) {
	if p.peek().Type == TokenLBracket {
		return p.parseArrayInit()
	}
	if p.peek().Type == TokenLParen && p.peekAt(1).Type == TokenIdent && p.peekAt(2).Type == TokenAssign {
		return p.parseStructInit()
	}
	return p.parseExpression()
}

func (p *Parser) parseArrayInit() (*ArrayInit, error) {
	open := p.advance() // [
	ai := &ArrayInit{Pos: tokPos(open)}
	for {
		item := ArrayItem{Count: 1}
		repeat := p.peek().Type == TokenNumber && p.peekAt(1).Type == TokenLParen
		if repeat {
			t := p.advance()
			n, err := strconv.Atoi(noUnderscores(t.Literal))
			if err != nil || n < 1 {
				return nil, fmt.Errorf("line %d:%d: a repeat count is a whole number of 1 or more, not %s", t.Line, t.Col, t.Literal)
			}
			item.Count = n
			p.advance() // (
		}
		for {
			v, err := p.parseInitial()
			if err != nil {
				return nil, err
			}
			item.Values = append(item.Values, v)
			if !repeat || !p.match(TokenComma) {
				break
			}
		}
		if repeat {
			if _, err := p.expect(TokenRParen); err != nil {
				return nil, err
			}
		}
		ai.Items = append(ai.Items, item)
		if !p.match(TokenComma) || p.peek().Type == TokenRBracket {
			break // a trailing comma before ] is allowed, as before )
		}
	}
	if _, err := p.expect(TokenRBracket); err != nil {
		return nil, err
	}
	return ai, nil
}

func (p *Parser) parseStructInit() (*StructInit, error) {
	open := p.advance() // (
	si := &StructInit{Pos: tokPos(open)}
	for {
		name, err := p.expect(TokenIdent)
		if err != nil {
			return nil, err
		}
		if _, err := p.expect(TokenAssign); err != nil {
			return nil, err
		}
		v, err := p.parseInitial()
		if err != nil {
			return nil, err
		}
		si.Fields = append(si.Fields, FieldInit{Name: name.Literal, Value: v, Pos: tokPos(name)})
		if !p.match(TokenComma) || p.peek().Type == TokenRParen {
			break // a trailing comma before ) is allowed
		}
	}
	if _, err := p.expect(TokenRParen); err != nil {
		return nil, err
	}
	return si, nil
}

func (p *Parser) parseTypeExpr() (TypeExpr, error) {
	switch p.peek().Type {
	case TokenArray:
		return p.parseArrayType()
	case TokenStruct:
		return p.parseStructType()
	case TokenLParen:
		return p.parseEnumType()
	}
	if err := p.ooTypeErr(); err != nil {
		return nil, err
	}
	// A scalar or named type: consume a single identifier-like token.
	tok := p.advance()
	name := strings.ToUpper(tok.Literal)
	if IsScalarTypeName(name) {
		return &ScalarType{Name: name}, nil
	}
	// Otherwise treat as a user-defined type (UDT or FB instance type).
	return &NamedType{Name: tok.Literal}, nil
}

// parseEnumType parses an enumerated type body (#238):
//
//	( Name [:= value] {, Name [:= value]} ) [BaseType]
//
// The optional base type is the Codesys spelling `(A, B) DINT`.
func (p *Parser) parseEnumType() (TypeExpr, error) {
	open := p.advance() // (
	et := &EnumType{}
	for {
		nameTok, err := p.expect(TokenIdent)
		if err != nil {
			return nil, fmt.Errorf("enumeration: %w", err)
		}
		m := EnumMemberDecl{Name: nameTok.Literal, Pos: tokPos(nameTok)}
		if p.match(TokenAssign) {
			if m.Value, err = p.parseExpression(); err != nil {
				return nil, fmt.Errorf("enumeration value %s: %w", nameTok.Literal, err)
			}
		}
		et.Members = append(et.Members, m)
		if !p.match(TokenComma) {
			break
		}
	}
	if _, err := p.expect(TokenRParen); err != nil {
		return nil, fmt.Errorf("enumeration opened on line %d: %w", open.Line, err)
	}
	// Codesys: `(A, B) DINT` names the base integer type.
	if t := p.peek(); t.Type != TokenSemicolon && t.Type != TokenAssign && t.Type != TokenEndType {
		if IsScalarTypeName(strings.ToUpper(t.Literal)) && t.Line == p.tokens[p.pos-1].Line {
			p.advance()
			et.Base = strings.ToUpper(t.Literal)
		}
	}
	return et, nil
}

func (p *Parser) parseArrayType() (TypeExpr, error) {
	p.advance() // ARRAY
	if _, err := p.expect(TokenLBracket); err != nil {
		return nil, fmt.Errorf("array type: %w", err)
	}
	var dims []ArrayDim
	for {
		lo, err := p.parseExpression()
		if err != nil {
			return nil, fmt.Errorf("array dim lo: %w", err)
		}
		if _, err := p.expect(TokenDotDot); err != nil {
			return nil, fmt.Errorf("array dim: %w", err)
		}
		hi, err := p.parseExpression()
		if err != nil {
			return nil, fmt.Errorf("array dim hi: %w", err)
		}
		dims = append(dims, ArrayDim{Lo: lo, Hi: hi})
		if !p.match(TokenComma) {
			break
		}
	}
	if _, err := p.expect(TokenRBracket); err != nil {
		return nil, fmt.Errorf("array type: %w", err)
	}
	if _, err := p.expect(TokenOf); err != nil {
		return nil, fmt.Errorf("array type: %w", err)
	}
	elem, err := p.parseTypeExpr()
	if err != nil {
		return nil, fmt.Errorf("array elem: %w", err)
	}
	return &ArrayType{Dims: dims, Elem: elem}, nil
}

func (p *Parser) parseStructType() (TypeExpr, error) {
	p.advance() // STRUCT
	st := &StructType{}
	// EXTENDS is contextual: only here is it a keyword, so a project that
	// names a tag or member `extends` keeps working.
	// A first member that is itself called extends (`extends : BOOL`) is a
	// member: the keyword is an identifier followed by the base's name, not
	// by a colon or comma.
	if t, nx, after := p.peek(), p.peekAt(1), p.peekAt(2); t.Type == TokenIdent && strings.EqualFold(t.Literal, "EXTENDS") &&
		nx.Type == TokenIdent && after.Type != TokenColon && after.Type != TokenComma {
		p.advance()
		base, err := p.expect(TokenIdent)
		if err != nil {
			return nil, fmt.Errorf("STRUCT EXTENDS needs the name of the struct it extends: %w", err)
		}
		st.Base, st.BasePos = base.Literal, tokPos(base)
	}
	for p.peek().Type != TokenEndStruct && p.peek().Type != TokenEOF {
		field, err := p.parseVarDecl()
		if err != nil {
			return nil, fmt.Errorf("struct field: %w", err)
		}
		st.Fields = append(st.Fields, *field)
		// Absorb any sibling names produced by a comma-declaration.
		for {
			more, ok := p.drainPending()
			if !ok {
				break
			}
			st.Fields = append(st.Fields, *more)
		}
	}
	p.match(TokenEndStruct)
	return st, nil
}

// ─── Statements ─────────────────────────────────────────────────────────────

// parseStatement parses one statement and records its byte range in the
// source (Program.Spans): from its first token to its last, the closing
// semicolon included.
func (p *Parser) parseStatement() (Statement, error) {
	first := p.pos
	stmt, err := p.parseStatementBody()
	if _, isRegion := stmt.(*regionBlock); err == nil && stmt != nil && !isRegion && first < p.pos && p.pos <= len(p.tokens) {
		// A REGION leaves no statement behind (appendStmt splices its
		// statements in), so it has no span either.
		if p.spans == nil {
			p.spans = map[Statement]Span{}
		}
		p.spans[stmt] = Span{Start: p.tokens[first].Off, End: p.tokens[p.pos-1].End}
	}
	return stmt, err
}

func (p *Parser) parseStatementBody() (Statement, error) {
	switch p.peek().Type {
	case TokenIf:
		return p.parseIfStmt()
	case TokenFor:
		return p.parseForStmt()
	case TokenWhile:
		return p.parseWhileStmt()
	case TokenRepeat:
		return p.parseRepeatStmt()
	case TokenCase:
		return p.parseCaseStmt()
	case TokenReturn:
		pos := p.peekPos()
		p.advance()
		p.match(TokenSemicolon)
		return &ReturnStmt{Pos: pos}, nil
	case TokenExit:
		pos := p.peekPos()
		p.advance()
		p.match(TokenSemicolon)
		return &ExitStmt{Pos: pos}, nil
	case TokenContinue:
		pos := p.peekPos()
		p.advance()
		p.match(TokenSemicolon)
		return &ContinueStmt{Pos: pos}, nil
	case TokenSemicolon:
		p.advance()
		return nil, nil
	case TokenIdent:
		if p.atRegionStart() {
			return p.parseRegion()
		}
		if p.atEndRegion() {
			return nil, fmt.Errorf("line %d: END_REGION without a matching REGION", p.peek().Line)
		}
		if err := p.ooStatementErr(); err != nil {
			return nil, err
		}
		return p.parseAssignOrCall()
	case TokenCaret:
		return nil, derefErr(p.advance())
	case TokenHash:
		// `#state := 10;` — this used to fall through to the skip below,
		// silently dropping the `#` and running the assignment (#198).
		return nil, p.hashPrefixErr(p.advance())
	default:
		// A token that cannot start a statement: an operand left over
		// after an expression (`x := a 5;`), a stray keyword. Said, not
		// skipped (nautilus#609).
		t := p.advance()
		return nil, fmt.Errorf("line %d:%d: unexpected %s; a statement starts with a name, IF, CASE, FOR, WHILE, REPEAT, RETURN, EXIT or CONTINUE", t.Line, t.Col, t.describe())
	}
}

// regionBlock is what parseRegion returns: the statements of a REGION, to
// be spliced into the enclosing list (appendStmt). REGION … END_REGION is
// a grouping for folding and the outline (#202); it does not open a scope
// and leaves no node behind, so nothing downstream of the parser sees it.
type regionBlock struct{ stmts []Statement }

func (*regionBlock) nodeType() string { return "Region" }
func (*regionBlock) stmtNode()        {}

// appendStmt appends a parsed statement to a list, splicing a REGION's
// statements in place and dropping the nil of an empty statement.
func appendStmt(list []Statement, s Statement) []Statement {
	switch n := s.(type) {
	case nil:
		return list
	case *regionBlock:
		return append(list, n.stmts...)
	}
	return append(list, s)
}

// atRegionStart reports `REGION [name...]` at a statement start. REGION is
// not reserved (a variable may be called Region): it opens a region only
// when what follows could not continue an assignment or call.
func (p *Parser) atRegionStart() bool {
	t := p.peek()
	if t.Type != TokenIdent || !strings.EqualFold(t.Literal, "REGION") {
		return false
	}
	switch p.peekAt(1).Type {
	case TokenAssign, TokenDot, TokenLBracket, TokenLParen, TokenSemicolon, TokenOutputAssign, TokenColon, TokenComma:
		return false
	}
	return true
}

func (p *Parser) atEndRegion() bool {
	t := p.peek()
	return t.Type == TokenIdent && strings.EqualFold(t.Literal, "END_REGION")
}

// parseRegion parses REGION name … END_REGION. The name is the rest of the
// REGION line (TIA allows spaces in it). Regions nest.
func (p *Parser) parseRegion() (Statement, error) {
	open := p.advance() // REGION
	var words []string
	for t := p.peek(); t.Type != TokenEOF && t.Line == open.Line; t = p.peek() {
		if t.Type == TokenIdent && strings.EqualFold(t.Literal, "END_REGION") {
			break
		}
		if t.Type == TokenAssign || t.Type == TokenSemicolon {
			// `REGION init x := 0; END_REGION` on one line: the name runs
			// to the end of the line, so the statement would be swallowed
			// into it. Say so rather than drop it.
			return nil, fmt.Errorf("line %d: a REGION's name is the rest of its line — put the region's statements on the lines after REGION", open.Line)
		}
		words = append(words, t.Literal)
		p.advance()
	}
	name := strings.Join(words, " ")
	label := "REGION"
	if name != "" {
		label = "REGION " + name
	}
	rb := &regionBlock{}
	for {
		if p.atEndRegion() {
			p.advance()
			p.match(TokenSemicolon)
			return rb, nil
		}
		switch p.peek().Type {
		case TokenEOF, TokenEndIf, TokenElse, TokenElsif, TokenEndCase, TokenEndFor, TokenEndWhile,
			TokenUntil, TokenEndRepeat, TokenEndProgram, TokenEndFunction, TokenEndFunctionBlock:
			return nil, fmt.Errorf("line %d: %s (opened here) has no END_REGION before %s", open.Line, label, p.peek().describe())
		}
		stmt, err := p.parseStatement()
		if err != nil {
			return nil, err
		}
		rb.stmts = appendStmt(rb.stmts, stmt)
	}
}

// parseAssignOrCall parses a statement that starts with an identifier:
// either an assignment (possibly to a complex lvalue with member/index
// access) or a call statement. The structured lvalue is preserved in
// AssignStmt.TargetExpr; the legacy dot-joined string is kept in Target
// for back-compat with the Starlark codegen.
func (p *Parser) parseAssignOrCall() (Statement, error) {
	pos := p.peekPos()
	lhs, err := p.parsePostfixChain()
	if err != nil {
		return nil, err
	}

	// Call statement: the postfix chain already consumed the call if it was one.
	if call, ok := lhs.(*CallExpr); ok {
		p.match(TokenSemicolon)
		return &CallStmt{Call: call, Pos: pos}, nil
	}

	if p.peek().Type == TokenAssign {
		p.advance()
		val, err := p.parseExpression()
		if err != nil {
			return nil, err
		}
		if err := p.endOfExpression(); err != nil {
			return nil, err
		}
		p.match(TokenSemicolon)
		return &AssignStmt{
			Target:     flattenLValue(lhs),
			TargetExpr: lhs,
			Value:      val,
			Pos:        pos,
		}, nil
	}

	// A name alone (`b;`) does nothing: IEC has no expression statement
	// but a call. It used to read as `b := b`, which hid an operand left
	// over from the line before (`s := a` / `b;`) (nautilus#609).
	name := flattenLValue(lhs)
	return nil, fmt.Errorf("line %d:%d: %q alone is not a statement: assign it (%s := …), or call it as %s()", pos.Line, pos.Col, name, name, name)
}

// endOfExpression reports an expression followed, on its own line, by
// something that can only continue one: `s := a b;` is two operands with no
// operator between them, not `s := a;` and then a statement `b`
// (nautilus#609). The ';' that ends a statement stays optional before a
// new line, as it always has been here.
func (p *Parser) endOfExpression() error {
	next := p.peek()
	if p.pos == 0 || next.Line != p.tokens[p.pos-1].Line {
		return nil
	}
	if p.atEndRegion() { // END_REGION lexes as a name, and ends the statement as END_IF does
		return nil
	}
	switch next.Type {
	case TokenIdent, TokenNumber, TokenBasedNumber, TokenString, TokenTimeLiteral,
		TokenTypedLiteral, TokenTrue, TokenFalse, TokenLParen:
		return fmt.Errorf("line %d:%d: expected an operator or ';' after the expression, got %s", next.Line, next.Col, next.describe())
	}
	return nil
}

// flattenLValue renders a structured lvalue as the dot-joined string form
// the old codegen understands. Index expressions render as "base[0]"-style
// placeholders; the Starlark codegen ignores those shapes.
func flattenLValue(e Expression) string {
	switch n := e.(type) {
	case *IdentExpr:
		return n.Name
	case *MemberExpr:
		return flattenLValue(n.Object) + "." + n.Member
	case *IndexExpr:
		return flattenLValue(n.Array) + "[]"
	}
	return ""
}

func (p *Parser) parseIfStmt() (Statement, error) {
	pos := p.peekPos()
	p.advance() // IF
	cond, err := p.parseExpression()
	if err != nil {
		return nil, err
	}
	if _, err := p.expect(TokenThen); err != nil {
		return nil, err
	}

	stmt := &IfStmt{Condition: cond, Pos: pos}
	stmt.Then, err = p.parseStatementBlock(TokenElsif, TokenElse, TokenEndIf)
	if err != nil {
		return nil, err
	}

	for p.peek().Type == TokenElsif {
		ePos := p.peekPos()
		p.advance()
		elsifCond, err := p.parseExpression()
		if err != nil {
			return nil, err
		}
		p.expect(TokenThen)
		body, err := p.parseStatementBlock(TokenElsif, TokenElse, TokenEndIf)
		if err != nil {
			return nil, err
		}
		stmt.ElsIfs = append(stmt.ElsIfs, ElsIfClause{Condition: elsifCond, Body: body, Pos: ePos})
	}

	if p.peek().Type == TokenElse {
		p.advance()
		stmt.Else, err = p.parseStatementBlock(TokenEndIf)
		if err != nil {
			return nil, err
		}
	}

	p.match(TokenEndIf)
	p.match(TokenSemicolon)
	return stmt, nil
}

func (p *Parser) parseForStmt() (Statement, error) {
	pos := p.peekPos()
	p.advance() // FOR
	varTok, err := p.expect(TokenIdent)
	if err != nil {
		return nil, err
	}
	p.expect(TokenAssign)
	start, err := p.parseExpression()
	if err != nil {
		return nil, err
	}
	p.expect(TokenTo)
	end, err := p.parseExpression()
	if err != nil {
		return nil, err
	}

	stmt := &ForStmt{Variable: varTok.Literal, Start: start, End: end, Pos: pos}

	if p.peek().Type == TokenBy {
		p.advance()
		step, err := p.parseExpression()
		if err != nil {
			return nil, err
		}
		stmt.Step = step
	}

	p.expect(TokenDo)
	stmt.Body, err = p.parseStatementBlock(TokenEndFor)
	if err != nil {
		return nil, err
	}
	p.match(TokenEndFor)
	p.match(TokenSemicolon)
	return stmt, nil
}

func (p *Parser) parseWhileStmt() (Statement, error) {
	pos := p.peekPos()
	p.advance() // WHILE
	cond, err := p.parseExpression()
	if err != nil {
		return nil, err
	}
	p.expect(TokenDo)
	body, err := p.parseStatementBlock(TokenEndWhile)
	if err != nil {
		return nil, err
	}
	p.match(TokenEndWhile)
	p.match(TokenSemicolon)
	return &WhileStmt{Condition: cond, Body: body, Pos: pos}, nil
}

func (p *Parser) parseRepeatStmt() (Statement, error) {
	pos := p.peekPos()
	p.advance() // REPEAT
	body, err := p.parseStatementBlock(TokenUntil)
	if err != nil {
		return nil, err
	}
	p.expect(TokenUntil)
	cond, err := p.parseExpression()
	if err != nil {
		return nil, err
	}
	p.match(TokenEndRepeat)
	p.match(TokenSemicolon)
	return &RepeatStmt{Body: body, Condition: cond, Pos: pos}, nil
}

func (p *Parser) parseCaseStmt() (Statement, error) {
	pos := p.peekPos()
	p.advance() // CASE
	expr, err := p.parseExpression()
	if err != nil {
		return nil, err
	}
	p.expect(TokenOf)

	stmt := &CaseStmt{Expression: expr, Pos: pos}

	for p.peek().Type != TokenEndCase && p.peek().Type != TokenElse && p.peek().Type != TokenEOF {
		clausePos := p.peekPos()
		var values []Expression
		var ranges []CaseRange
		for {
			val, err := p.parseExpression()
			if err != nil {
				return nil, err
			}
			if p.match(TokenDotDot) {
				hi, err := p.parseExpression()
				if err != nil {
					return nil, fmt.Errorf("line %d: CASE range: %w", clausePos.Line, err)
				}
				ranges = append(ranges, CaseRange{Lo: val, Hi: hi})
			} else {
				values = append(values, val)
			}
			if !p.match(TokenComma) {
				break
			}
		}
		if _, err := p.expect(TokenColon); err != nil {
			return nil, fmt.Errorf("line %d: CASE label: expected ':' after the label list: %w", clausePos.Line, err)
		}
		body, err := p.parseCaseBody()
		if err != nil {
			return nil, err
		}
		stmt.Cases = append(stmt.Cases, CaseClause{Values: values, Ranges: ranges, Body: body, Pos: clausePos})

		if p.peek().Type == TokenEndCase || p.peek().Type == TokenElse || p.peek().Type == TokenEOF {
			break
		}
	}

	if p.peek().Type == TokenElse {
		p.advance()
		stmt.Else, err = p.parseStatementBlock(TokenEndCase)
		if err != nil {
			return nil, err
		}
	}

	p.match(TokenEndCase)
	p.match(TokenSemicolon)
	return stmt, nil
}

// parseCaseBody collects statements until it sees END_CASE, ELSE, EOF, or a
// token sequence that looks like a new case label (constant value[s] followed
// by `:`). Case labels aren't introduced by a keyword, so the body parse
// needs to peek ahead and stop before consuming them as statements.
func (p *Parser) parseCaseBody() ([]Statement, error) {
	var stmts []Statement
	for {
		tt := p.peek().Type
		if tt == TokenEOF || tt == TokenEndCase || tt == TokenElse {
			return stmts, nil
		}
		if p.looksLikeCaseLabel() {
			return stmts, nil
		}
		stmt, err := p.parseStatement()
		if err != nil {
			return nil, err
		}
		stmts = appendStmt(stmts, stmt)
	}
}

// looksLikeCaseLabel returns true if the upcoming tokens form
// `<label>[, <label>]* :` where a label is a constant or a `<const>..<const>`
// range. Case labels in ST are constant values — a literal, or the NAME of
// one (a VAR CONSTANT, a project constant, an enumeration member: #196) —
// and no statement starts with a name followed by `:`, `,` or `..`, so
// that shape unambiguously starts a new clause.
func (p *Parser) looksLikeCaseLabel() bool {
	// constAt reports whether a (possibly negated) constant starts at i and
	// returns the index just past it.
	constAt := func(i int) (int, bool) {
		if p.peekAt(i).Type == TokenMinus {
			i++
		}
		switch p.peekAt(i).Type {
		case TokenNumber, TokenBasedNumber, TokenTypedLiteral, TokenTrue, TokenFalse, TokenString, TokenTimeLiteral, TokenIdent:
			return i + 1, true
		}
		return i, false
	}
	labelAt := func(i int) (int, bool) {
		i, ok := constAt(i)
		if !ok {
			return i, false
		}
		if p.peekAt(i).Type == TokenDotDot {
			return constAt(i + 1)
		}
		return i, true
	}
	i, ok := labelAt(0)
	if !ok {
		return false
	}
	for p.peekAt(i).Type == TokenComma {
		if i, ok = labelAt(i + 1); !ok {
			return false
		}
	}
	return p.peekAt(i).Type == TokenColon
}

func (p *Parser) parseStatementBlock(terminators ...TokenType) ([]Statement, error) {
	var stmts []Statement
	for {
		tt := p.peek().Type
		if tt == TokenEOF {
			break
		}
		for _, term := range terminators {
			if tt == term {
				return stmts, nil
			}
		}
		stmt, err := p.parseStatement()
		if err != nil {
			return nil, err
		}
		stmts = appendStmt(stmts, stmt)
	}
	return stmts, nil
}

// ─── Expressions ────────────────────────────────────────────────────────────

func (p *Parser) parseExpression() (Expression, error) {
	return p.parseOr()
}

func (p *Parser) parseOr() (Expression, error) {
	left, err := p.parseXor()
	if err != nil {
		return nil, err
	}
	for p.peek().Type == TokenOr {
		p.advance()
		right, err := p.parseXor()
		if err != nil {
			return nil, err
		}
		left = &BinaryExpr{Left: left, Op: "OR", Right: right, Pos: nodePos(left)}
	}
	return left, nil
}

func (p *Parser) parseXor() (Expression, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.peek().Type == TokenXor {
		p.advance()
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = &BinaryExpr{Left: left, Op: "XOR", Right: right, Pos: nodePos(left)}
	}
	return left, nil
}

func (p *Parser) parseAnd() (Expression, error) {
	left, err := p.parseComparison()
	if err != nil {
		return nil, err
	}
	for p.peek().Type == TokenAnd {
		p.advance()
		right, err := p.parseComparison()
		if err != nil {
			return nil, err
		}
		left = &BinaryExpr{Left: left, Op: "AND", Right: right, Pos: nodePos(left)}
	}
	return left, nil
}

func (p *Parser) parseComparison() (Expression, error) {
	left, err := p.parseAddition()
	if err != nil {
		return nil, err
	}
	for {
		var op string
		switch p.peek().Type {
		case TokenEqual:
			op = "="
		case TokenNotEqual:
			op = "<>"
		case TokenLess:
			op = "<"
		case TokenLessEq:
			op = "<="
		case TokenGreater:
			op = ">"
		case TokenGreaterEq:
			op = ">="
		default:
			return left, nil
		}
		p.advance()
		right, err := p.parseAddition()
		if err != nil {
			return nil, err
		}
		left = &BinaryExpr{Left: left, Op: op, Right: right, Pos: nodePos(left)}
	}
}

func (p *Parser) parseAddition() (Expression, error) {
	left, err := p.parseMultiplication()
	if err != nil {
		return nil, err
	}
	for p.peek().Type == TokenPlus || p.peek().Type == TokenMinus {
		op := p.advance().Literal
		right, err := p.parseMultiplication()
		if err != nil {
			return nil, err
		}
		left = &BinaryExpr{Left: left, Op: op, Right: right, Pos: nodePos(left)}
	}
	return left, nil
}

func (p *Parser) parseMultiplication() (Expression, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for p.peek().Type == TokenStar || p.peek().Type == TokenSlash || p.peek().Type == TokenMod {
		tok := p.advance()
		op := tok.Literal
		if tok.Type == TokenMod {
			op = "MOD"
		}
		right, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		left = &BinaryExpr{Left: left, Op: op, Right: right, Pos: nodePos(left)}
	}
	return left, nil
}

func (p *Parser) parseUnary() (Expression, error) {
	if p.peek().Type == TokenNot {
		pos := p.peekPos()
		p.advance()
		operand, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return &UnaryExpr{Op: "NOT", Operand: operand, Pos: pos}, nil
	}
	if p.peek().Type == TokenMinus {
		pos := p.peekPos()
		p.advance()
		operand, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return &UnaryExpr{Op: "-", Operand: operand, Pos: pos}, nil
	}
	return p.parsePrimary()
}

// parsePrimary handles atoms and starts a postfix chain (member / index / call).
func (p *Parser) parsePrimary() (Expression, error) {
	tok := p.peek()
	pos := tokPos(tok)
	switch tok.Type {
	case TokenNumber:
		p.advance()
		return &NumberLit{Value: noUnderscores(tok.Literal), Base: 10, Pos: pos}, nil
	case TokenBasedNumber:
		p.advance()
		base, digits, err := splitBasedLiteral(tok.Literal)
		if err != nil {
			return nil, fmt.Errorf("line %d:%d: %w", pos.Line, pos.Col, err)
		}
		return &NumberLit{Value: digits, Base: base, Pos: pos}, nil
	case TokenString:
		p.advance()
		return &StringLit{Value: UnquoteString(tok.Literal, tok.Quote), Pos: pos}, nil
	case TokenTrue:
		p.advance()
		return &BoolLit{Value: true, Pos: pos}, nil
	case TokenFalse:
		p.advance()
		return &BoolLit{Value: false, Pos: pos}, nil
	case TokenTimeLiteral:
		p.advance()
		return &TimeLit{Raw: tok.Literal, Pos: pos}, nil
	case TokenTypedLiteral:
		p.advance()
		if err := calendarLitErr(tok); err != nil {
			return nil, err
		}
		lit, err := buildTypedLit(tok.Literal, pos)
		if err != nil {
			return nil, fmt.Errorf("line %d:%d: %w", pos.Line, pos.Col, err)
		}
		return lit, nil
	case TokenLParen:
		p.advance()
		expr, err := p.parseExpression()
		if err != nil {
			return nil, err
		}
		p.expect(TokenRParen)
		// The source wrote this one in parentheses: a consumer that quotes
		// the source needs to tell it from one the tree implies.
		switch e := expr.(type) {
		case *BinaryExpr:
			e.Paren = true
		case *UnaryExpr:
			e.Paren = true
		}
		return p.continuePostfix(expr)
	case TokenIdent:
		return p.parsePostfixChain()
	case TokenHash:
		return nil, p.hashPrefixErr(p.advance())
	case TokenCaret:
		return nil, derefErr(p.advance())
	default:
		if tok.Type == TokenEOF {
			return nil, fmt.Errorf("line %d: unexpected end of file", tok.Line)
		}
		return nil, fmt.Errorf("line %d: unexpected token %s", tok.Line, tok.describe())
	}
}

// parsePostfixChain parses `ident (. member | [index] | (args))*`.
// The head is always a bare identifier; postfix chains are left-associative.
func (p *Parser) parsePostfixChain() (Expression, error) {
	head, err := p.expect(TokenIdent)
	if err != nil {
		return nil, err
	}
	var expr Expression = &IdentExpr{Name: head.Literal, Pos: tokPos(head)}
	return p.continuePostfix(expr)
}

// continuePostfix extends expr with any member / index / call suffixes.
func (p *Parser) continuePostfix(expr Expression) (Expression, error) {
	for {
		switch p.peek().Type {
		case TokenCaret:
			if err := ooCaretErr(expr, p.peek()); err != nil {
				return nil, err
			}
			return nil, derefErr(p.advance())
		case TokenDot:
			p.advance()
			// Word.3: a bit of an integer, as Logix spells it (IEC ed. 3
			// writes Word.%X3). The lowering decides whether the object
			// is an integer; here it is a member whose name is a number.
			if p.peek().Type == TokenNumber {
				bitTok := p.advance()
				expr = &MemberExpr{Object: expr, Member: noUnderscores(bitTok.Literal), Pos: nodePos(expr), MemberPos: tokPos(bitTok)}
				continue
			}
			// w.%X3, w.%B1, w.%W0, w.%D0: the IEC partial access (#222).
			if p.peek().Type == TokenPartial {
				partTok := p.advance()
				expr = &MemberExpr{Object: expr, Member: partTok.Literal, Pos: nodePos(expr), MemberPos: tokPos(partTok)}
				continue
			}
			memberTok, err := p.expect(TokenIdent)
			if err != nil {
				return nil, err
			}
			expr = &MemberExpr{Object: expr, Member: memberTok.Literal, Pos: nodePos(expr), MemberPos: tokPos(memberTok)}
		case TokenLBracket:
			p.advance()
			var indices []Expression
			for {
				idx, err := p.parseExpression()
				if err != nil {
					return nil, err
				}
				indices = append(indices, idx)
				if !p.match(TokenComma) {
					break
				}
			}
			if _, err := p.expect(TokenRBracket); err != nil {
				return nil, err
			}
			expr = &IndexExpr{Array: expr, Indices: indices, Pos: nodePos(expr)}
		case TokenLParen:
			// Call-like suffix is only valid when the head is a name path
			// (ident/member). We still allow it for any expression and let
			// the lowering pass reject invalid callees.
			name := flattenCalleeName(expr)
			call, err := p.parseCallArgs(name, nodePos(expr))
			if err != nil {
				return nil, err
			}
			if name == "" {
				call.Callee = expr
			}
			expr = call
		default:
			return expr, nil
		}
	}
}

// flattenCalleeName renders a call target back into a dot-joined string
// so that existing codegen (which uses CallExpr.Name string) keeps working.
func flattenCalleeName(e Expression) string {
	switch n := e.(type) {
	case *IdentExpr:
		return n.Name
	case *MemberExpr:
		return flattenCalleeName(n.Object) + "." + n.Member
	}
	return ""
}

// parseCallArgs reads a call's argument list. Handles both positional and
// IEC-style named (`NAME := value`) arguments; they may not mix in the same
// call. Named args are detected by peeking two tokens ahead for `:=`.
func (p *Parser) parseCallArgs(name string, pos Pos) (*CallExpr, error) {
	p.expect(TokenLParen)
	call := &CallExpr{Name: name, Pos: pos}
	for p.peek().Type != TokenRParen && p.peek().Type != TokenEOF {
		// Named arg: IDENT := expr
		if p.peek().Type == TokenIdent && p.peekAt(1).Type == TokenAssign {
			argTok := p.advance()
			p.advance() // :=
			val, err := p.parseExpression()
			if err != nil {
				return nil, err
			}
			call.NamedArgs = append(call.NamedArgs, NamedArg{Name: argTok.Literal, Value: val, Pos: tokPos(argTok)})
		} else if p.peek().Type == TokenIdent && p.peekAt(1).Type == TokenOutputAssign {
			// FB output binding: IDENT => target
			argTok := p.advance()
			p.advance() // =>
			target, err := p.parseExpression()
			if err != nil {
				return nil, err
			}
			call.OutputBindings = append(call.OutputBindings, OutputBinding{Name: argTok.Literal, Target: target, Pos: tokPos(argTok)})
		} else {
			arg, err := p.parseExpression()
			if err != nil {
				return nil, err
			}
			call.Args = append(call.Args, arg)
		}
		if !p.match(TokenComma) {
			break
		}
	}
	p.expect(TokenRParen)
	return call, nil
}

// splitBasedLiteral splits a "16#FF" literal into (16, "FF").
// Malformed input yields (10, raw).
// The prefix is the base and nothing else: a sign or another base is an
// error, or -16#10 would read as the decimal 10.
func splitBasedLiteral(lit string) (int, string, error) {
	idx := strings.Index(lit, "#")
	if idx <= 0 || idx == len(lit)-1 {
		return 10, lit, nil
	}
	var base int
	switch lit[:idx] {
	case "2":
		base = 2
	case "8":
		base = 8
	case "10":
		base = 10
	case "16":
		base = 16
	default:
		return 0, "", fmt.Errorf("%s: a based literal is 2#, 8#, 10# or 16#, with no sign", lit)
	}
	return base, noUnderscores(lit[idx+1:]), nil
}

// noUnderscores drops the IEC digit separators (16#FFFF_FFFF, 1_000):
// NumberLit.Value holds the bare digits strconv parses.
func noUnderscores(digits string) string { return strings.ReplaceAll(digits, "_", "") }

// buildTypedLit converts a captured typed literal like "INT#42" or "BOOL#TRUE"
// into an Expression. The inner payload is re-parsed as the narrowest literal
// that fits (number / bool / string / time).
func buildTypedLit(raw string, pos Pos) (Expression, error) {
	idx := strings.Index(raw, "#")
	if idx <= 0 || idx == len(raw)-1 {
		return &NumberLit{Value: raw, Base: 10, Pos: pos}, nil
	}
	typeName := raw[:idx]
	payload := raw[idx+1:]

	// Nested based-number inside a typed prefix: INT#16#FF. A quoted
	// payload is a string that happens to hold a '#'.
	if inner := strings.Index(payload, "#"); inner > 0 && payload[0] != '\'' && payload[0] != '"' {
		base, digits, err := splitBasedLiteral(payload)
		if err != nil {
			return nil, err
		}
		return &TypedLit{TypeName: typeName, Inner: &NumberLit{Value: digits, Base: base, Pos: pos}, Pos: pos}, nil
	}

	upperPayload := strings.ToUpper(payload)
	switch upperPayload {
	case "TRUE":
		return &TypedLit{TypeName: typeName, Inner: &BoolLit{Value: true, Pos: pos}, Pos: pos}, nil
	case "FALSE":
		return &TypedLit{TypeName: typeName, Inner: &BoolLit{Value: false, Pos: pos}, Pos: pos}, nil
	}

	// STRING#'hello' / WSTRING#"hello" → strip the quotes, decode the $
	// escapes, and return a StringLit.
	if (typeName == "STRING" || typeName == "WSTRING") && len(payload) >= 2 {
		if q := payload[0]; (q == '\'' || q == '"') && payload[len(payload)-1] == q {
			return &TypedLit{TypeName: typeName, Inner: &StringLit{Value: UnquoteString(payload[1:len(payload)-1], q), Pos: pos}, Pos: pos}, nil
		}
	}

	// TIME#5s / LTIME#1h30m → TimeLit.
	if typeName == "TIME" || typeName == "LTIME" {
		return &TypedLit{TypeName: typeName, Inner: &TimeLit{Raw: payload, Pos: pos}, Pos: pos}, nil
	}

	// Mode#Run: a qualified enumeration value (#238). The type is a user
	// TYPE, so it is not an elementary type name, and the payload is a name.
	if !IsScalarTypeName(typeName) && isIdentText(payload) {
		return &TypedLit{TypeName: typeName, Inner: &IdentExpr{Name: payload, Pos: pos}, Pos: pos}, nil
	}

	// Default: numeric literal. Detect real by presence of '.' or exponent.
	return &TypedLit{TypeName: typeName, Inner: &NumberLit{Value: noUnderscores(payload), Base: 10, Pos: pos}, Pos: pos}, nil
}

// nodePos extracts the source position of an AST node, returning a zero
// Pos for nodes the parser hasn't tagged.
func nodePos(n Node) Pos {
	if p, ok := n.(Posed); ok {
		return p.NodePos()
	}
	return Pos{}
}

// isIdentText reports whether s is spelled like an identifier.
func isIdentText(s string) bool {
	if s == "" || !isIdentStart(s[0]) {
		return false
	}
	for i := 1; i < len(s); i++ {
		if !isIdentPart(s[i]) {
			return false
		}
	}
	return true
}
