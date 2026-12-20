package ir

// Stmt is the interface implemented by all statement nodes.
type Stmt interface{ stmtNode() }

// Expr is the interface implemented by all expression nodes.
// Every expression carries its resolved type (set by the lowering pass).
type Expr interface {
	ExprType() *Type
	exprNode()
}

// LValue is an expression that can appear on the left of an assignment.
type LValue interface {
	Expr
	lvalueNode()
}

// ─── Statements ─────────────────────────────────────────────────────────────

type Assign struct {
	Target LValue
	Value  Expr
	// Wrap, when set, is the declared integer width the stored value is
	// cut to (#782): its low bits, read signed or unsigned as the target's
	// type is. Inline in the VM, so a wrapped store costs a mask, not a
	// call.
	Wrap *Wrap
	// Real, when set, stores an integer output into the REAL or LREAL target
	// as the REAL an assignment of it stores (CV => r, r a REAL), not as the
	// integer the slot holds.
	Real bool
}

// Wrap is a declared integer width a store keeps: Bits (8, 16, 32) and
// whether the type is signed. NewWrap builds one from a type.
type Wrap struct {
	Bits   uint8
	Signed bool
}

// Apply cuts v to the width.
func (w *Wrap) Apply(v int64) int64 {
	mask := uint64(1)<<w.Bits - 1
	u := uint64(v) & mask
	if w.Signed && u&(uint64(1)<<(w.Bits-1)) != 0 {
		return int64(u | ^mask)
	}
	return int64(u)
}

func (*Assign) stmtNode() {}

type If struct {
	Cond Expr
	Then []Stmt
	Else []Stmt // nil if absent
}

func (*If) stmtNode() {}

// For is ST FOR (#1427, "do what most PLCs do"): the start, end and step
// are evaluated once, at 64 bits; the counter starts at start and is
// tested before each pass; each pass stores the counter into the loop
// variable and runs the body, then the counter steps. A pass whose counter
// the variable's type cannot hold faults the scan, as an index out of
// bounds does. After the loop the variable holds the counter's exit value,
// the first value that failed the test (end + step when the step lands on
// end, start when no pass ran), wrapped to the type as TIA's own FOR
// leaves it. EXIT and RETURN leave the variable as the pass left it. A
// body that writes the variable does not steer the loop.
type For struct {
	Slot       int // loop variable slot (always TypeInt in phase 1)
	Start, End Expr
	Step       Expr // nil ⇒ 1
	Body       []Stmt
	// Var and Type name the loop variable for the fault message.
	Var, Type string
	// Ranged is set for a declared integer narrower than 64 bits, whose
	// values are Lo..Hi; Wrap is its width (nil for a 64-bit variable).
	Ranged bool
	Lo, Hi int64
	Wrap   *Wrap
}

func (*For) stmtNode() {}

type While struct {
	Cond Expr
	Body []Stmt
}

func (*While) stmtNode() {}

type Repeat struct {
	Body []Stmt
	Cond Expr // exit when Cond is true
}

func (*Repeat) stmtNode() {}

// Case models ST CASE ... OF. Each clause matches when the expression equals any listed value.
type Case struct {
	Expr    Expr
	Clauses []CaseClause
	Else    []Stmt
}

func (*Case) stmtNode() {}

type CaseClause struct {
	Values []Expr
	Ranges []CaseRange // inclusive lo..hi labels
	Body   []Stmt
}

// CaseRange is an inclusive `lo..hi` CASE label.
type CaseRange struct {
	Lo, Hi Expr
}

type Return struct{}

func (*Return) stmtNode() {}

// Break / Continue / ExprStmt are reserved for later phases; omitting until needed.

// ─── Expressions ────────────────────────────────────────────────────────────

type Lit struct {
	V Value
	T *Type
}

func (l *Lit) ExprType() *Type { return l.T }
func (l *Lit) exprNode()       {}

// SlotRef reads or writes a local/input/output slot.
type SlotRef struct {
	Slot int
	T    *Type
}

func (s *SlotRef) ExprType() *Type { return s.T }
func (s *SlotRef) exprNode()       {}
func (s *SlotRef) lvalueNode()     {}

// GlobalRef reads or writes a PLC-wide variable through the Host.
type GlobalRef struct {
	Name string
	T    *Type
}

func (g *GlobalRef) ExprType() *Type { return g.T }
func (g *GlobalRef) exprNode()       {}
func (g *GlobalRef) lvalueNode()     {}

// BinKind enumerates the binary operators the VM understands.
type BinKind uint8

const (
	OpAdd BinKind = iota
	OpSub
	OpMul
	OpDiv
	OpMod
	OpEq
	OpNeq
	OpLt
	OpLte
	OpGt
	OpGte
	OpAnd
	OpOr
	OpXor
)

type BinOp struct {
	Op   BinKind
	L, R Expr
	T    *Type // result type
}

func (b *BinOp) ExprType() *Type { return b.T }
func (b *BinOp) exprNode()       {}

type UnKind uint8

const (
	OpNeg UnKind = iota
	OpNot
)

type UnOp struct {
	Op UnKind
	X  Expr
	T  *Type
}

func (u *UnOp) ExprType() *Type { return u.T }
func (u *UnOp) exprNode()       {}

// IndexRef reads or writes an element of an array value.
// Index is 0-based after lowering has subtracted the array's lower bound.
type IndexRef struct {
	Array Expr
	Index Expr
	T     *Type // element type
}

func (i *IndexRef) ExprType() *Type { return i.T }
func (i *IndexRef) exprNode()       {}
func (i *IndexRef) lvalueNode()     {}

// MemberRef reads or writes a UDT field. FieldIdx is the pre-resolved slot
// into the struct's Fld slice, matching StructDef.Fields order.
type MemberRef struct {
	Object   Expr
	FieldIdx int
	T        *Type
}

func (m *MemberRef) ExprType() *Type { return m.T }
func (m *MemberRef) exprNode()       {}
func (m *MemberRef) lvalueNode()     {}

// BitRef is one bit of an integer, addressable as a BOOL: Word.3 reads
// bit 3; Word.3 := TRUE sets it (a read-modify-write of the word). The
// Logix spelling, which IEC 61131-3 ed. 3 writes Word.%X3.
//
// With Width > 1 it is the IEC partial access to a wider part of the
// integer: w.%B1 is the 8 bits starting at bit 8 (Bit = 8, Width = 8, T =
// BYTE), w.%W0 the low 16. It reads as an unsigned integer of that width
// and writes back only those bits.
type BitRef struct {
	Object LValue // the integer, addressable so the bit can be written
	Bit    int    // the lowest bit addressed
	Width  int    // 0 or 1: a single bit (BOOL); else the part's width in bits
	T      *Type  // Width > 1: the part's type (BYTE, WORD, DWORD)
	// Sign is Object's sign bit when Object is a signed integer narrower
	// than 64 bits (Type.SignBit: SINT 7, INT 15, DINT 31), else 0. A
	// write that covers it sign-extends the word, so INT.15 := TRUE is
	// -32768 rather than 32768 (#611).
	Sign int
}

// mask is the part's value mask, unshifted.
func (b *BitRef) mask() int64 {
	if b.Width <= 1 {
		return 1
	}
	if b.Width >= 64 {
		return -1
	}
	return int64(1)<<uint(b.Width) - 1
}

func (b *BitRef) ExprType() *Type {
	if b.Width > 1 && b.T != nil {
		return b.T
	}
	return BoolT
}
func (b *BitRef) exprNode()   {}
func (b *BitRef) lvalueNode() {}

// Call invokes a built-in stateless function. Fn is resolved at
// lowering time (so the VM doesn't pay for a map lookup per scan)
// and given the evaluated arg values directly.
type Call struct {
	Name   string
	Args   []Expr
	Fn     BuiltinFn
	HostFn HostFn // set instead of Fn for a function the host answers
	T      *Type
}

func (c *Call) ExprType() *Type { return c.T }
func (c *Call) exprNode()       {}

// UserCall invokes a user-defined FUNCTION. The lowering pass binds
// each positional argument to an input-slot index on the FuncDef. The
// VM allocates a fresh per-call frame, evaluates args into the input
// slots, runs the body, and returns the value left in ReturnSlot.
type UserCall struct {
	Def  *FuncDef
	Args []Expr // positional, aligned with Def.Inputs order
	T    *Type
}

func (u *UserCall) ExprType() *Type { return u.T }
func (u *UserCall) exprNode()       {}

// FBCall invokes a function block instance. The lowering pass binds
// each named arg to an input-slot index on the FB type so the VM can
// evaluate args, write them into the instance's input slots, and run
// Step in a fixed order.
type FBCall struct {
	InstanceSlot int // slot in Frame.Slots holding the FBInstance
	// Instance, when set, locates the instance instead of InstanceSlot: an
	// element of an array of instances (Timers[2]).
	Instance LValue
	Def      *FBDef     // resolved FB type
	Inputs   []FBInput  // bindings for this invocation, in source order
	Outputs  []FBOutput // post-step copies from FB output slots to caller lvalues
	// Refs bind VAR_IN_OUT pins of a block type by reference: for this
	// call only, the pin is the caller's instance (FBRef).
	Refs []FBRef
}

// FBRef binds a VAR_IN_OUT pin of a function-block type (IEC 61131-3
// ed.3; a Logix AOI InOut of another AOI's type) to the caller's instance
// Target. For the call, the callee's slot SlotIdx holds the caller's
// *FBInstance itself, so calls and member reads and writes through the pin
// act on it; after the call the slot holds its own placeholder instance
// again. No reference outlives the call: a frame between calls never holds
// one (an image, a retain save, an online edit read frames only then).
type FBRef struct {
	SlotIdx int
	Target  LValue
}

func (*FBCall) stmtNode() {}

// FBInput pairs an input-slot index on the FB with the expression
// providing its value at the call site.
type FBInput struct {
	SlotIdx int
	Value   Expr
}

// FBOutput pairs an output-slot index on the FB with a caller lvalue.
// After Step, the VM copies inst.Slots[SlotIdx] into Target.
type FBOutput struct {
	SlotIdx int
	Target  LValue
	// Wrap, when set, cuts an integer output to the target's declared
	// width, as an assignment of it does (#782): a builtin's output has no
	// width of its own (LOCAL_TIME's YEAR, a counter's CV), so `YEAR => s`
	// into a SINT stores what `s := lt.YEAR` does, not 2026.
	Wrap *Wrap
	// Real, when set, stores an integer output into a REAL or LREAL target
	// as the REAL an assignment of it stores (`CV => r`), not as the integer
	// the slot holds.
	Real bool
}

// Exit and Continue — loop control.
type Exit struct{}

func (*Exit) stmtNode() {}

type Continue struct{}

func (*Continue) stmtNode() {}

// ExprStmt evaluates X for its side effects and discards the result.
// Currently produced only for user-FUNCTION calls used as statements.
type ExprStmt struct {
	X Expr
}

func (*ExprStmt) stmtNode() {}
