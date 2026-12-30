package st

import "strings"

// Pos is a 1-based source location captured by the parser. Zero values
// mean "unknown" (e.g. synthesized nodes); diagnostic emitters fall back
// to the program's first line in that case.
type Pos struct {
	Line int
	Col  int
}

// Node is the interface for all AST nodes.
type Node interface {
	nodeType() string
}

// Posed is implemented by AST nodes that carry a source position.
// Diagnostics extract Pos via this interface so the typechecker can
// stay agnostic to the concrete node type.
type Posed interface {
	NodePos() Pos
}

// ─── Top-level ──────────────────────────────────────────────────────────────

// Program is the top-level PROGRAM ... END_PROGRAM block.
// TypeDecls are file-scope TYPE ... END_TYPE declarations; they live on
// Program for convenience even though they conceptually sit outside it.
//
// FBDecls are FUNCTION_BLOCK ... END_FUNCTION_BLOCK declarations declared
// alongside (or in place of) the program body. A "library" file with no
// PROGRAM keyword and only FB declarations parses into a Program with
// empty Statements and one or more FBDecls. The engine registers each
// FBDecl as a user FB so other programs can declare instances of it.
//
// FuncDecls are FUNCTION Name : Return ... END_FUNCTION declarations.
// Stateless callable utilities — each invocation gets a fresh frame.
// TopKeyword captures the first top-level POU keyword seen in source
// (PROGRAM / FUNCTION_BLOCK / FUNCTION / ""), used by the API to derive
// the POU category for the navigator.
type Program struct {
	Name       string
	TypeDecls  []TypeDecl
	VarBlocks  []VarBlock
	Statements []Statement
	FBDecls    []*FunctionBlockDecl
	FuncDecls  []*FunctionDecl
	TopKeyword string
	// GlobalConsts are file-level VAR_GLOBAL CONSTANT blocks — a Codesys
	// GVL of constants in a library file (#176). They are not tags: each
	// declaration is a named constant every POU in the composed source sees,
	// folded at compile time. A VAR_GLOBAL CONSTANT inside a POU stays in
	// that POU's VarBlocks and means the same thing there.
	GlobalConsts []VarBlock
	// Spans is each statement's byte range in the source Parse read, nested
	// statements included. Nil for a program not built by Parse.
	Spans map[Statement]Span
	// BodyStart and BodyEnd are the byte range of a PROGRAM's body text:
	// from after its last declaration (or its name, when it declares
	// nothing) to the START of END_PROGRAM. Both are 0 for a source with no
	// PROGRAM ... END_PROGRAM (BodyEnd == 0).
	BodyStart, BodyEnd int
}

// Span is a byte range of the source: Start is the first byte, End the one
// after the last.
type Span struct{ Start, End int }

func (p *Program) nodeType() string { return "Program" }

// FunctionBlockDecl is a FUNCTION_BLOCK Name ... END_FUNCTION_BLOCK
// declaration. Its VAR_INPUT / VAR_OUTPUT / VAR blocks define the FB's
// input, output, and internal slots (in that runtime order). Statements
// are the FB body run once per call.
type FunctionBlockDecl struct {
	Name       string
	VarBlocks  []VarBlock
	Statements []Statement
	Pos        Pos
	// BodyStart and BodyEnd are the byte range of the block's body text,
	// as a PROGRAM's are: from after its last declaration (its name, when
	// it declares nothing) to the START of END_FUNCTION_BLOCK.
	BodyStart, BodyEnd int
}

func (f *FunctionBlockDecl) nodeType() string { return "FunctionBlockDecl" }
func (f *FunctionBlockDecl) NodePos() Pos     { return f.Pos }

// FunctionDecl is a FUNCTION Name : Return ... END_FUNCTION declaration.
// FUNCTIONs are stateless: each call allocates a fresh frame holding
// VAR_INPUT bindings, locals, and the special return slot named after
// the function itself. ReturnType is the textual type expression
// captured at parse time; the lowerer resolves it to an ir.Type.
type FunctionDecl struct {
	Name       string
	ReturnType TypeExpr
	VarBlocks  []VarBlock
	Statements []Statement
	Pos        Pos
}

func (f *FunctionDecl) nodeType() string { return "FunctionDecl" }
func (f *FunctionDecl) NodePos() Pos     { return f.Pos }

// VarBlock is a VAR / VAR_INPUT / VAR_OUTPUT / VAR_IN_OUT / VAR_TEMP / VAR_GLOBAL / VAR_EXTERNAL block.
type VarBlock struct {
	Kind     string // "VAR", "VAR_INPUT", "VAR_OUTPUT", "VAR_IN_OUT", "VAR_TEMP", "VAR_GLOBAL", "VAR_EXTERNAL"
	Retain   bool   // VAR RETAIN
	Constant bool   // VAR CONSTANT
	// FileScope marks a VAR_GLOBAL block written at file level, outside
	// any POU — the Codesys GVL form (a gvl.st holding one VAR_GLOBAL
	// block). In a composed source a library's file-scope block precedes
	// the PROGRAM, and its globals are declared for that program; the
	// program may still name one in its own VAR_EXTERNAL (IEC's explicit
	// form), which must then agree in type.
	FileScope bool
	// Generated marks a block a diagram transpiler declared for its own
	// variables (GeneratedMark).
	Generated bool
	Variables []VarDecl
}

// VarDecl is a single variable declaration.
// Datatype is the textual form (scalar name, UDT name, or a rendered array
// signature like "ARRAY[1..10] OF INT") and is preserved so the LSP /
// /transpile endpoint can expose a simple string to existing consumers.
// Type carries the structured type expression used by the lowering pass.
type VarDecl struct {
	Name     string
	Datatype string
	Type     TypeExpr
	Initial  Expression
	Pos      Pos
}

func (v VarDecl) NodePos() Pos { return v.Pos }

// TypeDecl is a top-level TYPE Name : <typeExpr>; END_TYPE entry.
// Most commonly used for STRUCT UDTs, but the parser allows aliasing any
// type expression so enums/subranges can be added later without grammar churn.
type TypeDecl struct {
	Name string
	Type TypeExpr
	// Initial is the type's declared initial value (`TYPE Mode : (Idle,
	// Run) := Run; END_TYPE`); nil when none. Only an enumeration takes one.
	Initial Expression
	Pos     Pos
}

func (t *TypeDecl) nodeType() string { return "TypeDecl" }
func (t *TypeDecl) NodePos() Pos     { return t.Pos }

// ─── Type expressions ───────────────────────────────────────────────────────

// TypeExpr describes a variable's type as written in source.
// Concrete kinds: ScalarType, ArrayType, NamedType, StructType.
type TypeExpr interface {
	Node
	typeExprNode()
	// String renders the type in its canonical textual form, suitable for
	// the VarDecl.Datatype shim and LSP hover displays.
	String() string
}

// ScalarType is a builtin IEC elementary type: BOOL, INT, REAL, TIME, ...
type ScalarType struct {
	Name string
}

func (s *ScalarType) nodeType() string { return "ScalarType" }
func (s *ScalarType) typeExprNode()    {}
func (s *ScalarType) String() string   { return s.Name }

// NamedType references a user-defined type by name (UDT or FB type).
// Resolution to StructDef or FBDef happens in the lowering pass; the parser
// has no way to distinguish a UDT from an FB type here.
type NamedType struct {
	Name string
}

func (n *NamedType) nodeType() string { return "NamedType" }
func (n *NamedType) typeExprNode()    {}
func (n *NamedType) String() string   { return n.Name }

// ArrayType describes ARRAY [lo..hi [, lo..hi]*] OF Elem.
type ArrayType struct {
	Dims []ArrayDim
	Elem TypeExpr
}

func (a *ArrayType) nodeType() string { return "ArrayType" }
func (a *ArrayType) typeExprNode()    {}
func (a *ArrayType) String() string {
	out := "ARRAY["
	for i, d := range a.Dims {
		if i > 0 {
			out += ", "
		}
		out += d.String()
	}
	out += "] OF " + a.Elem.String()
	return out
}

// ArrayDim is a single dimension expressed as lo..hi. Bounds must be compile-time
// constants; the parser stores arbitrary expressions and the lowering pass evaluates them.
type ArrayDim struct {
	Lo, Hi Expression
}

func (d ArrayDim) String() string {
	// Best-effort pretty-print: only literal bounds render readably here.
	return exprShort(d.Lo) + ".." + exprShort(d.Hi)
}

// EnumType is an enumerated type body: (Idle, Run := 10, Fault) (#238).
// A member without a value takes the previous member's value plus one (the
// first, 0). Base is the integer type a Codesys declaration may name after
// the closing parenthesis (`(A, B) DINT`); every width is an int64 at run
// time, so it only documents intent.
type EnumType struct {
	Members []EnumMemberDecl
	Base    string
}

// EnumMemberDecl is one member of an EnumType.
type EnumMemberDecl struct {
	Name  string
	Value Expression // nil: previous + 1
	Pos   Pos
}

func (e *EnumType) nodeType() string { return "EnumType" }
func (e *EnumType) typeExprNode()    {}
func (e *EnumType) String() string {
	names := make([]string, len(e.Members))
	for i, m := range e.Members {
		names[i] = m.Name
	}
	return "(" + strings.Join(names, ", ") + ")"
}

// StructType is an inline STRUCT ... END_STRUCT body.
// Wrapped in a TypeDecl for user-defined UDTs; can also appear inline
// inside arrays or other structs if the parser is extended later.
type StructType struct {
	// Base is the struct this one extends (`STRUCT EXTENDS Motor`), "" when
	// none. A nautilus extension (CODESYS spells it the same way): lowering
	// flattens it, base members first, so nothing past the front end sees it.
	Base    string
	BasePos Pos
	Fields  []VarDecl
}

func (s *StructType) nodeType() string { return "StructType" }
func (s *StructType) typeExprNode()    {}
func (s *StructType) String() string   { return "STRUCT" }

// exprShort renders an expression as a compact string for type pretty-printing.
// Only covers the literal shapes that appear in array bounds / initial values.
func exprShort(e Expression) string {
	switch v := e.(type) {
	case *NumberLit:
		return v.Value
	case *IdentExpr:
		return v.Name
	case *UnaryExpr:
		return v.Op + exprShort(v.Operand)
	}
	return "?"
}

// ─── Statements ─────────────────────────────────────────────────────────────

// Statement is the interface for all statements.
type Statement interface {
	Node
	stmtNode()
}

// AssignStmt is a variable assignment: target := expr;
// Target is kept as a string for back-compat with the Starlark codegen path.
// TargetExpr holds the structured LValue (IdentExpr / MemberExpr / IndexExpr)
// and is what the IR lowering pass should consume.
type AssignStmt struct {
	Target     string
	TargetExpr Expression
	Value      Expression
	Pos        Pos
}

func (s *AssignStmt) nodeType() string { return "AssignStmt" }
func (s *AssignStmt) stmtNode()        {}
func (s *AssignStmt) NodePos() Pos     { return s.Pos }

// IfStmt is IF ... THEN ... ELSIF ... ELSE ... END_IF.
type IfStmt struct {
	Condition Expression
	Then      []Statement
	ElsIfs    []ElsIfClause
	Else      []Statement
	Pos       Pos
}

type ElsIfClause struct {
	Condition Expression
	Body      []Statement
	Pos       Pos
}

func (s *IfStmt) nodeType() string { return "IfStmt" }
func (s *IfStmt) stmtNode()        {}
func (s *IfStmt) NodePos() Pos     { return s.Pos }

// ForStmt is FOR i := start TO end [BY step] DO ... END_FOR.
type ForStmt struct {
	Variable string
	Start    Expression
	End      Expression
	Step     Expression // nil means step=1
	Body     []Statement
	Pos      Pos
}

func (s *ForStmt) nodeType() string { return "ForStmt" }
func (s *ForStmt) stmtNode()        {}
func (s *ForStmt) NodePos() Pos     { return s.Pos }

// WhileStmt is WHILE cond DO ... END_WHILE.
type WhileStmt struct {
	Condition Expression
	Body      []Statement
	Pos       Pos
}

func (s *WhileStmt) nodeType() string { return "WhileStmt" }
func (s *WhileStmt) stmtNode()        {}
func (s *WhileStmt) NodePos() Pos     { return s.Pos }

// RepeatStmt is REPEAT ... UNTIL cond END_REPEAT.
type RepeatStmt struct {
	Body      []Statement
	Condition Expression
	Pos       Pos
}

func (s *RepeatStmt) nodeType() string { return "RepeatStmt" }
func (s *RepeatStmt) stmtNode()        {}
func (s *RepeatStmt) NodePos() Pos     { return s.Pos }

// CaseStmt is CASE expr OF ... END_CASE.
type CaseStmt struct {
	Expression Expression
	Cases      []CaseClause
	Else       []Statement
	Pos        Pos
}

type CaseClause struct {
	Values []Expression
	Ranges []CaseRange // `lo..hi` labels, matched inclusively
	Body   []Statement
	Pos    Pos
}

// CaseRange is one `lo..hi` label in a CASE clause.
type CaseRange struct {
	Lo, Hi Expression
}

func (s *CaseStmt) nodeType() string { return "CaseStmt" }
func (s *CaseStmt) stmtNode()        {}
func (s *CaseStmt) NodePos() Pos     { return s.Pos }

// CallStmt is a standalone function or FB-instance call: name(args);
type CallStmt struct {
	Call *CallExpr
	Pos  Pos
}

func (s *CallStmt) nodeType() string { return "CallStmt" }
func (s *CallStmt) stmtNode()        {}
func (s *CallStmt) NodePos() Pos     { return s.Pos }

// ReturnStmt is RETURN;
type ReturnStmt struct{ Pos Pos }

func (s *ReturnStmt) nodeType() string { return "ReturnStmt" }
func (s *ReturnStmt) stmtNode()        {}
func (s *ReturnStmt) NodePos() Pos     { return s.Pos }

// ExitStmt is EXIT; (break out of the innermost loop).
type ExitStmt struct{ Pos Pos }

func (s *ExitStmt) nodeType() string { return "ExitStmt" }
func (s *ExitStmt) stmtNode()        {}
func (s *ExitStmt) NodePos() Pos     { return s.Pos }

// ContinueStmt is CONTINUE; (skip to the next loop iteration).
type ContinueStmt struct{ Pos Pos }

func (s *ContinueStmt) nodeType() string { return "ContinueStmt" }
func (s *ContinueStmt) stmtNode()        {}
func (s *ContinueStmt) NodePos() Pos     { return s.Pos }

// ─── Expressions ────────────────────────────────────────────────────────────

// Expression is the interface for all expressions.
type Expression interface {
	Node
	exprNode()
}

// NumberLit is a numeric literal. Value is the canonical decimal string —
// based literals (16#FF, 2#1010) are decoded by the lexer.
type NumberLit struct {
	Value string
	Base  int // 10, 16, 2, 8. 10 is the default for conventional literals.
	Pos   Pos
}

func (e *NumberLit) nodeType() string { return "NumberLit" }
func (e *NumberLit) exprNode()        {}
func (e *NumberLit) NodePos() Pos     { return e.Pos }

// StructInit is an initial value given member by member — IEC 61131-3's
// structured initialization, `t : TON := (PT := T#5S);` for a function
// block instance (its inputs and outputs) or `p : Point := (X := 1.0)` for
// a STRUCT. It appears only as a declaration's initial value.
type StructInit struct {
	Fields []FieldInit
	Pos    Pos
}

// FieldInit is one `Name := value` of a StructInit; Value may itself be
// a StructInit (a STRUCT member of a STRUCT) or an ArrayInit.
type FieldInit struct {
	Name  string
	Value Expression
	Pos   Pos
}

func (e *StructInit) nodeType() string { return "StructInit" }
func (e *StructInit) exprNode()        {}
func (e *StructInit) NodePos() Pos     { return e.Pos }

// ArrayInit is an array initialization, `[1, 2, 3(0)]` (IEC 61131-3):
// only a declaration's initial value is one.
type ArrayInit struct {
	Items []ArrayItem
	Pos   Pos
}

// ArrayItem is one entry of an ArrayInit: its Values once, or, written
// `n(a, b)`, Count times over.
type ArrayItem struct {
	Count  int
	Values []Expression
}

func (e *ArrayInit) nodeType() string { return "ArrayInit" }
func (e *ArrayInit) exprNode()        {}
func (e *ArrayInit) NodePos() Pos     { return e.Pos }

// StringLit is a string literal.
type StringLit struct {
	Value string
	Pos   Pos
}

func (e *StringLit) nodeType() string { return "StringLit" }
func (e *StringLit) exprNode()        {}
func (e *StringLit) NodePos() Pos     { return e.Pos }

// BoolLit is TRUE or FALSE.
type BoolLit struct {
	Value bool
	Pos   Pos
}

func (e *BoolLit) nodeType() string { return "BoolLit" }
func (e *BoolLit) exprNode()        {}
func (e *BoolLit) NodePos() Pos     { return e.Pos }

// IdentExpr is a variable reference.
type IdentExpr struct {
	Name string
	Pos  Pos
}

func (e *IdentExpr) nodeType() string { return "IdentExpr" }
func (e *IdentExpr) exprNode()        {}
func (e *IdentExpr) NodePos() Pos     { return e.Pos }

// BinaryExpr is a binary operation: left op right.
type BinaryExpr struct {
	Left  Expression
	Op    string // "+", "-", "*", "/", "=", "<>", "<", "<=", ">", ">=", "AND", "OR", "XOR", "MOD"
	Right Expression
	Pos   Pos
	// Paren: the source wrapped this expression in parentheses.
	Paren bool
}

func (e *BinaryExpr) nodeType() string { return "BinaryExpr" }
func (e *BinaryExpr) exprNode()        {}
func (e *BinaryExpr) NodePos() Pos     { return e.Pos }

// UnaryExpr is a unary operation: NOT expr, -expr.
type UnaryExpr struct {
	Op      string // "NOT", "-"
	Operand Expression
	Pos     Pos
	Paren   bool // the source wrapped this expression in parentheses
}

func (e *UnaryExpr) nodeType() string { return "UnaryExpr" }
func (e *UnaryExpr) exprNode()        {}
func (e *UnaryExpr) NodePos() Pos     { return e.Pos }

// CallExpr is a function call: func(arg1, arg2, ...) or func(IN := x, PT := T#5s).
// Args holds positional arguments in declaration order. NamedArgs holds the
// IEC-style "name := value" form used for FB instance calls. A call may use
// either form exclusively — mixing is not validated at parse time.
type CallExpr struct {
	Name           string
	Args           []Expression
	NamedArgs      []NamedArg
	OutputBindings []OutputBinding
	Pos            Pos
	// Callee is set when the call's head is not a plain name: an element
	// of an array of function-block instances, Timers[2](IN := x).
	Callee Expression
}

// NamedArg is a `name := value` argument in an FB/function call.
type NamedArg struct {
	Name  string
	Value Expression
	Pos   Pos
}

// OutputBinding is a `name => target` argument in an FB call — after the
// FB body runs, the named output slot is copied into target.
type OutputBinding struct {
	Name   string
	Target Expression
	Pos    Pos
}

func (e *CallExpr) nodeType() string { return "CallExpr" }
func (e *CallExpr) exprNode()        {}
func (e *CallExpr) NodePos() Pos     { return e.Pos }

// MemberExpr is a dotted member access: obj.field.
// Pos is where the whole chain starts (the object); MemberPos is the
// member name token after the dot, so a diagnostic about an unknown member
// can land on the member rather than the object.
type MemberExpr struct {
	Object    Expression
	Member    string
	Pos       Pos
	MemberPos Pos
}

func (e *MemberExpr) nodeType() string { return "MemberExpr" }
func (e *MemberExpr) exprNode()        {}
func (e *MemberExpr) NodePos() Pos     { return e.Pos }

// IndexExpr is an array subscript: a[i] or a[i, j].
type IndexExpr struct {
	Array   Expression
	Indices []Expression
	Pos     Pos
}

func (e *IndexExpr) nodeType() string { return "IndexExpr" }
func (e *IndexExpr) exprNode()        {}
func (e *IndexExpr) NodePos() Pos     { return e.Pos }

// TimeLit is a time literal: T#5s, T#100ms, T#1h30m.
type TimeLit struct {
	Raw string // e.g., "5s", "100ms", "1h30m"
	Pos Pos
}

func (e *TimeLit) nodeType() string { return "TimeLit" }
func (e *TimeLit) exprNode()        {}
func (e *TimeLit) NodePos() Pos     { return e.Pos }

// TypedLit is a type-prefixed literal: INT#42, REAL#3.14, BOOL#TRUE, STRING#'x'.
// TypeName is the prefix: upper-cased for an elementary type (INT#5), as
// written for a user TYPE (Mode#Run). Inner is the payload literal.
type TypedLit struct {
	TypeName string
	Inner    Expression
	Pos      Pos
}

func (e *TypedLit) nodeType() string { return "TypedLit" }
func (e *TypedLit) exprNode()        {}
func (e *TypedLit) NodePos() Pos     { return e.Pos }
