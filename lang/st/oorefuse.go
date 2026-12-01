package st

import (
	"fmt"
	"strings"
)

// Object-oriented ST (IEC 61131-3 ed. 3: METHOD, INTERFACE, IMPLEMENTS,
// EXTENDS on a function block, ABSTRACT/FINAL, THIS/SUPER) and references
// (REF_TO, POINTER TO, REFERENCE TO) are not in nautilus yet (#713). Every
// one of them used to land in a generic parse error ("expected
// END_FUNCTION_BLOCK"), which told the author nothing. These refusals name
// the construct, say it is a gap on our side and point at the issue.
//
// The keywords are contextual: none of them is reserved here, so a variable
// called Method or Interface keeps working. Each check looks for the shape
// that can only be the construct (two identifiers in a row where a statement
// should start, a type position holding REF_TO, a caret after THIS).

const ooIssue = "#713"

// ooStatementErr refuses a statement that opens a declaration the language
// does not have: METHOD Name, PROPERTY Name, INTERFACE Name. It returns nil
// for anything else, including `Method := 1;`.
func (p *Parser) ooStatementErr() error {
	tok := p.peek()
	if tok.Type != TokenIdent {
		return nil
	}
	// Access and override modifiers may come first: PUBLIC METHOD Foo,
	// ABSTRACT METHOD Foo, FINAL OVERRIDE METHOD Foo. Skip them to the
	// keyword they decorate.
	i := 0
	for isOOModifier(p.peekAt(i)) && p.peekAt(i+1).Type == TokenIdent {
		i++
	}
	if i > 0 {
		if kw := strings.ToUpper(p.peekAt(i).Literal); (kw != "METHOD" && kw != "PROPERTY") || p.peekAt(i+1).Type != TokenIdent {
			return nil
		}
		tok = p.peekAt(i)
	} else if p.peekAt(1).Type != TokenIdent {
		return nil
	}
	switch kw := strings.ToUpper(tok.Literal); kw {
	case "METHOD":
		return fmt.Errorf("line %d: METHOD is not supported yet (%s): a function block has no methods. Put the logic in the function block's body, or in a FUNCTION it calls", tok.Line, ooIssue)
	case "PROPERTY":
		return fmt.Errorf("line %d: PROPERTY is not supported yet (%s): use a plain variable, or a FUNCTION that returns the value", tok.Line, ooIssue)
	case "INTERFACE":
		return fmt.Errorf("line %d: INTERFACE is not supported yet (%s): there are no interfaces or IMPLEMENTS; a function block is used by its own type", tok.Line, ooIssue)
	}
	return nil
}

func isOOModifier(t Token) bool {
	if t.Type != TokenIdent {
		return false
	}
	switch strings.ToUpper(t.Literal) {
	case "PUBLIC", "PRIVATE", "PROTECTED", "INTERNAL", "ABSTRACT", "FINAL", "OVERRIDE":
		return true
	}
	return false
}

// ooFunctionBlockHeaderErr refuses the words that can follow a function
// block's name or precede it: EXTENDS, IMPLEMENTS, and ABSTRACT or FINAL
// before the name. name is the token just read as the name.
func (p *Parser) ooFunctionBlockHeaderErr(name Token) error {
	next := p.peek()
	if next.Type != TokenIdent {
		return nil
	}
	switch strings.ToUpper(name.Literal) {
	case "ABSTRACT", "FINAL":
		if next.Line != name.Line {
			return nil // a function block named Final, with a body below
		}
		return fmt.Errorf("line %d: FUNCTION_BLOCK %s is not supported yet (%s): there are no abstract or final function blocks", name.Line, strings.ToUpper(name.Literal), ooIssue)
	}
	switch strings.ToUpper(next.Literal) {
	case "EXTENDS":
		return fmt.Errorf("line %d: FUNCTION_BLOCK %s EXTENDS is not supported yet (%s): only STRUCT EXTENDS works today. Copy the base's variables and logic into this function block, or hold the base as a VAR instance and call it", next.Line, name.Literal, ooIssue)
	case "IMPLEMENTS":
		return fmt.Errorf("line %d: FUNCTION_BLOCK %s IMPLEMENTS is not supported yet (%s): there are no interfaces", next.Line, name.Literal, ooIssue)
	}
	return nil
}

// ooTypeErr refuses a reference or pointer type in a type position:
// REF_TO T, POINTER TO T, REFERENCE TO T.
func (p *Parser) ooTypeErr() error {
	tok := p.peek()
	if tok.Type != TokenIdent {
		return nil
	}
	switch strings.ToUpper(tok.Literal) {
	case "REF_TO":
		return fmt.Errorf("line %d: REF_TO is not supported yet (%s): nautilus does not have references yet. Use the variable directly, or VAR_IN_OUT to hand one to a function block", tok.Line, ooIssue)
	case "POINTER", "REFERENCE":
		if p.peekAt(1).Type == TokenTo {
			return fmt.Errorf("line %d: %s TO is not supported yet (%s): nautilus does not have pointers or references yet. Use the variable directly, or VAR_IN_OUT to hand one to a function block", tok.Line, strings.ToUpper(tok.Literal), ooIssue)
		}
	}
	return nil
}

// ooCaretErr is the dereference diagnostic when the caret follows THIS or
// SUPER; other carets keep derefErr's text. It returns nil when expr is not
// one of those names.
func ooCaretErr(expr Expression, caret Token) error {
	id, ok := expr.(*IdentExpr)
	if !ok {
		return nil
	}
	switch strings.ToUpper(id.Name) {
	case "THIS", "SUPER":
		return fmt.Errorf("line %d: %s^ is not supported yet (%s): function blocks have no methods, so there is no instance to refer to", caret.Line, strings.ToUpper(id.Name), ooIssue)
	}
	return nil
}
