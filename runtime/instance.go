package runtime

import (
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
)

// Instances: tags of a wired type (struct wiring, #1458,
// docs/design/one-struct-model.md §2). One struct tag whose members each have
// a KIND: read from a device (from), a command to one (to), a peer
// controller's own memory (both), memory the program and operators keep, or
// an expression. The store still holds whole tags; an instance's kinds decide
// who may change which member:
//
//   - A delivery lands only the from: and both: leaves, merged onto the live
//     value, so memory and commands are never touched by a driver.
//   - A write from outside the programs (the API, an OPC UA client, a
//     Sparkplug command) is refused for a from: or expr: member, or anything
//     holding one, by the one front door they all use (Tags.Write).
//   - A program's commit never lands a from: or expr: leaf, even if
//     something assigned one: the check refuses that at load (a later
//     slice), and the commit is the last line. A hot takeover's image never
//     brings in a from: or both: leaf either: like an input, the new leader
//     reads it on its first scan.
//   - Forces, substitutes and a test's given: are not outside writes: they
//     may set delivered members, which is what they are for.
//   - Quality is per member, and the root shows the worst of its delivered
//     members (the device library's rule).
//   - The to: and both: leaves go to the drivers in the output push, each
//     under its full path, by the push rules (instance_push.go).
//
// Every rule is decided on the leaves of one tree built from the type
// (knode), each carrying its effective kind: its own entry, else its
// nearest listed ancestor's, else memory. Values are matched to that tree by
// member name and position, never by StructDef identity, so a driver's own
// StructDef and a recompiled TYPE after an online edit are the same shape.
//
// Experimental: CONTRIBUTING.md, "Go API". Expressions are evaluated by the
// main task (exprstage.go). An instance is a RoleState tag, so it is seeded
// (its set: over its TYPE's initial values) and is no driver input or output
// tag. It is never retained whole: its retained memory members are, leaf by
// leaf (instance_retain.go).

// MemberKind is what one member of an instance's value comes from.
// Experimental.
type MemberKind uint8

const (
	// MemberMemory: kept by the program, operators and clients. A member an
	// InstanceDef does not name is memory.
	MemberMemory MemberKind = iota
	// MemberFrom: read from a device each poll; never written by anyone
	// else.
	MemberFrom
	// MemberTo: a command the program (or an operator) sets and a driver
	// sends.
	MemberTo
	// MemberBoth: a peer controller's own memory, read each poll and written
	// on change.
	MemberBoth
	// MemberExpr: computed each scan; never written.
	MemberExpr
)

func (k MemberKind) String() string {
	switch k {
	case MemberMemory:
		return "memory"
	case MemberFrom:
		return "from"
	case MemberTo:
		return "to"
	case MemberBoth:
		return "both"
	case MemberExpr:
		return "expr"
	}
	return "kind(" + strconv.Itoa(int(k)) + ")"
}

// delivered: a driver fills it.
func (k MemberKind) delivered() bool { return k == MemberFrom || k == MemberBoth }

// readOnly: nothing but its own source (a device, the expression) sets it.
func (k MemberKind) readOnly() bool { return k == MemberFrom || k == MemberExpr }

// carried: a takeover's image brings it. A delivered member is the new
// leader's to read, and an expression its to compute, on its first scan.
func (k MemberKind) carried() bool { return k == MemberMemory || k == MemberTo }

// MemberDef is one member's wiring, as the runtime needs it. It holds only
// values, so a copy is its own (Instances, InstanceTag): a slice, map or
// pointer field added here needs a deep copy there. Experimental.
type MemberDef struct {
	Kind MemberKind
	// Readback names the member that shows what the device did with a
	// MemberTo (a from, both or expr member).
	Readback string
	// Event marks a MemberTo that must never be sent twice: after a start,
	// a takeover or a driver asking for every output, its first value is a
	// baseline and only a later change goes out.
	Event bool
	// Expr is a MemberExpr's expression: one ST expression, its params
	// already substituted, in which a bare name is a member of the same
	// instance first ("Running AND NOT Fault"), then a project tag. The main
	// task evaluates it each scan, before its program (exprstage.go).
	Expr string
	// Initial marks a MemberMemory that is not retained (memory: initial):
	// it starts from its initial value on every restart. A memory member
	// without it, and one no entry names, is retained (instance_retain.go).
	// A struct or array entry gives it to every leaf beneath that has no
	// entry of its own.
	Initial bool
	// AcceptWithin bounds a MemberBoth's in-flight hold (instance_push.go):
	// a command the peer has not shown this long after a push handed it
	// over is refused. Zero is DefaultAcceptWithin; under MinAcceptWithin
	// is raised to it. The wiring gives three polls of the leaf's class.
	AcceptWithin time.Duration
	// Online names the companion of the connection a MemberBoth is read
	// through (a BOOL tag, "P101__Online"): when it goes FALSE to TRUE, a
	// refused leaf is re-armed once, since the write may have been lost to
	// the outage. "" for none.
	Online string
}

// InstanceDef is what makes a tag an instance. Experimental.
type InstanceDef struct {
	// Members are keyed by member path: "Speed", "Cmd.Start", "Levels[1]". A
	// member takes its own entry's kind, else its nearest listed ancestor's,
	// else MemberMemory.
	Members map[string]MemberDef
	// Online names the instance's combined companion when it reads more
	// than one connection (#1458 slice 9a-2): TRUE while every tag in
	// OnlineOf (each connection's __Online) is TRUE, FALSE otherwise,
	// a missing or non-BOOL one included, and FALSE after a read that
	// failed. It is an Input tag of type BOOL the manifest declares, with
	// no init; no driver delivers it, so it is seeded FALSE (as a Comms
	// input is) and the runtime writes it right after each delivery,
	// reading the companions as the store holds them (a force on one
	// counts). An outside write (Tags.Write, the API, the OPC UA server,
	// Sparkplug) and a substitute are refused; a force holds it, and a
	// program that assigns it, as any input, is overwritten by the next
	// delivery.
	// Experimental, as InstanceTag is.
	Online   string
	OnlineOf []string
	// Subsets are further combined companions beside Online (#1458 slice
	// 9d), each the AND of two or more, but not all, of OnlineOf: the one
	// tag an alarm on an expression over just those connections is held
	// off by, so a down connection it does not read leaves it standing.
	// Each follows Online's rules (an Input BOOL, no init, seeded FALSE,
	// written after each delivery, FALSE after a failed read or over a
	// held companion, refused to outside writes and substitutes).
	// Experimental, as InstanceTag is.
	Subsets []OnlineSubset
	// Set is the instance's set: (#1458 slice 6), the initial values of its
	// memory members, by leaf path as the TYPE spells it ("SpeedSP",
	// "Limits.Hi", "Levels[2]"), each a plain value (a number, a BOOL, a
	// text for a STRING, a TIME or an enumeration member). It is applied over
	// the TYPE's initial values when the tag is seeded; a path that is no
	// memory leaf, or a value the member cannot hold, is refused by New.
	// Experimental, as InstanceTag is.
	Set map[string]any
}

// OnlineSubset is one combined companion over some of an instance's
// connection companions (InstanceDef.Subsets). Experimental.
type OnlineSubset struct {
	Name string
	Of   []string
}

// onlineSets is d's combined companions: Online over OnlineOf first, if
// any, then each subset; each Of the caller's own.
func (d *InstanceDef) onlineSets() []OnlineSubset {
	var out []OnlineSubset
	if d.Online != "" {
		out = append(out, OnlineSubset{Name: d.Online, Of: append([]string(nil), d.OnlineOf...)})
	}
	for _, s := range d.Subsets {
		out = append(out, OnlineSubset{Name: s.Name, Of: append([]string(nil), s.Of...)})
	}
	return out
}

func copySubsets(ss []OnlineSubset) []OnlineSubset {
	if ss == nil {
		return nil
	}
	out := make([]OnlineSubset, len(ss))
	for i, s := range ss {
		out[i] = OnlineSubset{Name: s.Name, Of: append([]string(nil), s.Of...)}
	}
	return out
}

// WiredKinds is the kind of each wired member of each instance tag in defs,
// by tag name then member path ("from", "to", "both", "memory", "expr"), for
// the check-time write check (lang/st InstanceWrites). A tag that is no
// instance is left out.
func WiredKinds(defs []TagDef) map[string]map[string]string {
	var out map[string]map[string]string
	for _, d := range defs {
		if d.Instance == nil {
			continue
		}
		if out == nil {
			out = map[string]map[string]string{}
		}
		m := make(map[string]string, len(d.Instance.Members))
		for path, md := range d.Instance.Members {
			m[path] = md.Kind.String()
		}
		out[d.Name] = m
	}
	return out
}

// Instances is each instance tag's definition, by the tag's stored name (the
// spelling TagTypes and Meta key it by), as the server's /api/meta reports
// it: every member entry keyed by its path as the TYPE spells it
// ("Cmd.SpeedRef", however the definition spelled it), with its Readback
// spelled so too. A member with no entry takes its nearest listed ancestor's
// kind, else memory. The maps are the caller's own; none for a runtime with
// no instances. Experimental, as InstanceTag is.
func (r *Runtime) Instances() map[string]InstanceDef {
	if len(r.tags.instList) == 0 {
		return nil
	}
	out := make(map[string]InstanceDef, len(r.tags.instList))
	for _, in := range r.tags.instList {
		m := make(map[string]MemberDef, len(in.members))
		for p, md := range in.members {
			m[p] = md
		}
		out[in.name] = InstanceDef{Members: m, Online: in.online, OnlineOf: append([]string(nil), in.onlineOf...), Subsets: copySubsets(in.subsets), Set: copySet(in.set)}
	}
	return out
}

// InstanceTag declares a tag of a wired type. typeName is the project's TYPE
// (a STRUCT); the tag is seeded at its type's initial values, with
// InstanceDef.Set over them. Its memory members are retained unless marked
// Initial (instance_retain.go). Experimental while struct wiring (#1458)
// lands. A MemberExpr is
// computed by the main task each scan, before its program (exprstage.go).
//
// A driver delivers an instance's from: and both: members either one by one,
// under the member's full path ("P101.Speed", which mixes freely across the
// children of an io.Multi), or as the whole struct under the instance's name,
// from which only those members are taken. A type that extends another
// (STRUCT EXTENDS) may instead be delivered a value of its base under the
// instance's name: the base's members are the type's first, so they are
// matched by name to those and only they are taken (a fill, #1458 slice 12). A value of another shape, or one a
// member cannot hold, is not delivered: it is counted, and the instance's
// quality is Bad until a delivery lands. A whole value refused so makes Bad
// each member it covers (every delivered member that did not come under its
// own path in that delivery) until a whole value is taken, or the member
// comes under its own path: what those members hold is no longer the
// device's.
//
// The to: and both: members are pushed leaf by leaf, under each leaf's full
// path ("P101.Cmd.Start", "P101.Cmd.SpeedRef"; a member listed whole is split
// into its leaves), in the same WriteOutputs map as the output tags, and only
// when the push rules hand a leaf over (instance_push.go): a command once
// written in this leadership, an event: command once it changed off its
// baseline, a peer's both: member once delivered and then written.
func InstanceTag(name, typeName string, def InstanceDef, opts ...TagOpt) TagDef {
	d := newDef(name, RoleState, nil, opts)
	d.Type = typeName
	m := make(map[string]MemberDef, len(def.Members))
	for k, v := range def.Members {
		m[k] = v
	}
	d.Instance = &InstanceDef{Members: m, Online: def.Online, OnlineOf: append([]string(nil), def.OnlineOf...), Subsets: copySubsets(def.Subsets), Set: copySet(def.Set)}
	return d
}

func copySet(s map[string]any) map[string]any {
	if s == nil {
		return nil
	}
	out := make(map[string]any, len(s))
	for k, v := range s {
		out[k] = v
	}
	return out
}

// knode is one node of an instance's type, with its effective kind and what
// its subtree holds.
type knode struct {
	kind     MemberKind
	leaf     bool
	path     string      // as the type spells it ("Cmd.Start", "Levels[1]"), "" at the root
	canon    string      // path, canonical: the one key for this member
	names    []string    // a struct's member names, as declared (nil for an array)
	lo       int         // an array's lower bound
	own      *MemberKind // the kind its own InstanceDef entry gives, if any
	ownInit  bool        // its own entry is memory: initial
	initial  bool        // effective: a memory node that is not retained
	kids     []knode
	hasRO    bool // some leaf beneath is read-only
	hasDel   bool // some leaf beneath is delivered
	allDel   bool // every leaf beneath is delivered
	hasCarry bool // some leaf beneath is memory or a command (a takeover carries it)
	// extends: the root of a type declared STRUCT EXTENDS another, which a
	// fill may deliver a value of its base to (mergeBase).
	extends bool
}

// pick chooses the leaves a merge takes from its source.
type pick uint8

const (
	pickDelivered pick = iota // a delivery: the device's leaves
	pickReadOnly              // a commit: the store keeps these
	pickCarried               // a hot install: the image brings these (memory, to:)
)

func (n *knode) has(p pick) bool {
	switch p {
	case pickDelivered:
		return n.hasDel
	case pickReadOnly:
		return n.hasRO
	}
	return n.hasCarry
}

func (n *knode) takes(p pick) bool {
	switch p {
	case pickDelivered:
		return n.kind.delivered()
	case pickReadOnly:
		return n.kind.readOnly()
	}
	return n.kind.carried()
}

// instInfo is one instance as the store uses it.
type instInfo struct {
	// online is the combined companion the runtime writes after each
	// delivery, the AND of onlineOf (InstanceDef.Online); "" for none.
	online   string
	onlineOf []string
	// subsets are InstanceDef.Subsets; sets is every combined companion
	// the runtime writes, online first (InstanceDef.onlineSets).
	subsets []OnlineSubset
	sets    []OnlineSubset
	// set is the definition's Set; retained its retained memory leaves,
	// in tree order (instance_retain.go).
	set      map[string]any
	retained []retLeaf
	// members are the definition's entries, keyed by the path as the TYPE
	// spells it, each Readback spelled so too (Runtime.Instances).
	members map[string]MemberDef
	name    string // the stored spelling
	typName string // its TYPE, as the tag names it
	typ     *ir.Type
	root    knode
	// keys are the delivery keys a driver may use, one per delivered entry
	// ("P101.Speed"); got says whether each has been delivered yet.
	keys []instKey
	got  []atomic.Bool
	// dropped: the last delivery held a value this instance could not take;
	// drops counts them.
	dropped atomic.Bool
	drops   atomic.Uint64
	// The push rules' state (instance_push.go), under Tags.mu: lead says
	// whether each key has been delivered in this leadership; push are the
	// to: and both: leaves; pushLooked and pushGen are the root's generation
	// at the last look at them; now and firstNow are a delivery's scratch.
	lead       []bool
	push       []pushLeaf
	pushLooked bool
	// eventHold: this controller stepped down since a push last looked at the
	// instance, so its event: leaves' baselines are stale until the next look
	// (a takeover clears them; a resume keeps them). Under Tags.mu.
	eventHold bool
	pushGen   uint64
	now       []bool
	firstNow  []int
	sub       [][]int // per key, the keys nested beneath it
}

type instKey struct {
	key  string   // "P101.Speed", as delivered
	segs []string // the path below the root, for SetFieldTyped
	idx  []int    // the same path as positions, for valueAt
	node *knode
	// bad: the last value delivered under this key was refused.
	bad *atomic.Bool
	// cov: the last whole delivery under the instance's name was refused
	// for its shape and this key did not come under its own path in that
	// delivery, so what it holds is not the device's: Bad until a whole
	// delivery is taken.
	cov *atomic.Bool
}

// walk resolves segs in the tree; ok is false for a path the type does not
// have. Every node passed on the way is in the returned chain, the target
// last.
func (in *instInfo) walk(segs []string) ([]*knode, bool) {
	chain := []*knode{&in.root}
	n := &in.root
	for _, s := range segs {
		i, ok := n.child(s)
		if !ok {
			return chain, false
		}
		n = &n.kids[i]
		chain = append(chain, n)
	}
	return chain, true
}

// child resolves one segment below n exactly as ir resolves it: a member
// name by case folding (ir.SameName), an index as its number.
func (n *knode) child(s string) (int, bool) {
	if n.leaf {
		return 0, false
	}
	if strings.HasPrefix(s, "[") {
		if n.names != nil {
			return 0, false
		}
		v, err := strconv.Atoi(strings.TrimSpace(strings.Trim(s, "[]")))
		if err != nil {
			return 0, false
		}
		if i := v - n.lo; i >= 0 && i < len(n.kids) {
			return i, true
		}
		return 0, false
	}
	for i, name := range n.names {
		if ir.SameName(name, s) {
			return i, true
		}
	}
	return 0, false
}

// kindAt is the effective kind of the member at segs (memory for a path the
// type does not have).
func (in *instInfo) kindAt(segs []string) MemberKind {
	chain, ok := in.walk(segs)
	if !ok {
		return MemberMemory
	}
	return chain[len(chain)-1].kind
}

// newInstInfo validates an instance's definition against its type and
// builds its tree.
func newInstInfo(d TagDef, types map[string]*ir.Type) (*instInfo, error) {
	if d.Instance.Online != "" && len(d.Instance.OnlineOf) == 0 {
		return nil, fmt.Errorf("instance %s: Online %s names no connection companions (OnlineOf)", d.Name, d.Instance.Online)
	}
	for _, s := range d.Instance.Subsets {
		if d.Instance.Online == "" {
			return nil, fmt.Errorf("instance %s: subset companion %s beside no combined companion (Online): a subset is of OnlineOf", d.Name, s.Name)
		}
		if s.Name == "" || len(s.Of) < 2 || len(s.Of) >= len(d.Instance.OnlineOf) {
			return nil, fmt.Errorf("instance %s: subset companion %q reads %d of its %d connection companions: a subset is named and reads at least two, but not all (that is Online)", d.Name, s.Name, len(s.Of), len(d.Instance.OnlineOf))
		}
		for _, c := range s.Of {
			if !slices.ContainsFunc(d.Instance.OnlineOf, func(o string) bool { return ir.SameName(o, c) }) {
				return nil, fmt.Errorf("instance %s: subset companion %s reads %s, which is none of its OnlineOf", d.Name, s.Name, c)
			}
		}
	}
	if d.Type == "" {
		return nil, fmt.Errorf("instance %s: an instance needs its TYPE", d.Name)
	}
	t, err := ResolveTagType(d.Type, types)
	if err != nil {
		return nil, fmt.Errorf("instance %s: %w", d.Name, err)
	}
	if t.Kind != ir.TypeStruct || t.Struct == nil {
		return nil, fmt.Errorf("instance %s: type %s is not a STRUCT: an instance is a struct whose members are wired", d.Name, d.Type)
	}
	paths := make([]string, 0, len(d.Instance.Members))
	for p := range d.Instance.Members {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	in := &instInfo{name: d.Name, typName: d.Type, typ: t, online: d.Instance.Online, onlineOf: d.Instance.OnlineOf, subsets: copySubsets(d.Instance.Subsets), sets: d.Instance.onlineSets(), members: make(map[string]MemberDef, len(paths))}
	in.root = buildShape(t, "", "")
	in.root.extends = t.Struct.Base != ""
	declared := map[*knode]string{}
	for _, p := range paths {
		m := d.Instance.Members[p]
		segs := ir.PathSegments(p)
		if len(segs) == 0 {
			return nil, fmt.Errorf("instance %s: an empty member path", d.Name)
		}
		if m.Kind > MemberExpr {
			return nil, fmt.Errorf("instance %s: member %s: %v is not a member kind", d.Name, p, m.Kind)
		}
		chain, ok := in.walk(segs)
		if !ok {
			_, err := memberType(t, segs)
			if err == nil {
				err = fmt.Errorf("no such member")
			}
			return nil, fmt.Errorf("instance %s: member %s: %w", d.Name, p, err)
		}
		node := chain[len(chain)-1]
		if prev, dup := declared[node]; dup {
			return nil, fmt.Errorf("instance %s: member %s is listed twice (also as %s)", d.Name, p, prev)
		}
		declared[node] = p
		k := m.Kind
		node.own = &k
		if m.Initial && m.Kind != MemberMemory {
			return nil, fmt.Errorf("instance %s: member %s: Initial is for a MemberMemory, and this one is %s", d.Name, p, m.Kind)
		}
		node.ownInit = m.Initial
		if m.Event && m.Kind != MemberTo {
			return nil, fmt.Errorf("instance %s: member %s: Event is for a MemberTo, and this one is %s", d.Name, p, m.Kind)
		}
		if (m.AcceptWithin != 0 || m.Online != "") && m.Kind != MemberBoth {
			return nil, fmt.Errorf("instance %s: member %s: AcceptWithin and Online are for a MemberBoth, and this one is %s", d.Name, p, m.Kind)
		}
		if m.AcceptWithin < 0 {
			return nil, fmt.Errorf("instance %s: member %s: AcceptWithin %v is negative", d.Name, p, m.AcceptWithin)
		}
		switch {
		case m.Kind == MemberExpr && strings.TrimSpace(m.Expr) == "":
			return nil, fmt.Errorf("instance %s: member %s is an expression with no Expr: give the expression it computes", d.Name, p)
		case m.Kind != MemberExpr && m.Expr != "":
			return nil, fmt.Errorf("instance %s: member %s: Expr is for a MemberExpr, and this one is %s", d.Name, p, m.Kind)
		}
	}
	settle(&in.root, MemberMemory, false)
	for _, p := range paths {
		m := d.Instance.Members[p]
		segs := ir.PathSegments(p)
		chain, _ := in.walk(segs)
		node := chain[len(chain)-1]
		spelled := m // as the TYPE spells it, for Instances
		if m.Readback != "" {
			if m.Kind != MemberTo {
				return nil, fmt.Errorf("instance %s: member %s: Readback is for a MemberTo, and this one is %s", d.Name, p, m.Kind)
			}
			rs := ir.PathSegments(m.Readback)
			rc, ok := in.walk(rs)
			if !ok {
				_, err := memberType(t, rs)
				if err == nil {
					err = fmt.Errorf("no such member")
				}
				return nil, fmt.Errorf("instance %s: member %s: readback %s: %w", d.Name, p, m.Readback, err)
			}
			if k := rc[len(rc)-1].kind; k != MemberFrom && k != MemberBoth && k != MemberExpr {
				return nil, fmt.Errorf("instance %s: member %s: readback %s is %s: a read-back shows the device, so it is from, both or expr", d.Name, p, m.Readback, k)
			}
			spelled.Readback = rc[len(rc)-1].path
		}
		in.members[node.path] = spelled
		if m.Kind.delivered() {
			idx := make([]int, len(segs))
			n := &in.root
			for i, sg := range segs {
				idx[i], _ = n.child(sg)
				n = &n.kids[idx[i]]
			}
			in.keys = append(in.keys, instKey{key: d.Name + addrSuffix(node.path), segs: segs, idx: idx, node: node, bad: new(atomic.Bool), cov: new(atomic.Bool)})
		}
	}
	in.got = make([]atomic.Bool, len(in.keys))
	in.lead = make([]bool, len(in.keys))
	in.now = make([]bool, len(in.keys))
	in.sub = make([][]int, len(in.keys))
	for i, k := range in.keys {
		for j, n := range in.keys {
			if j != i && pathUnder(n.node.canon, k.node.canon) {
				in.sub[i] = append(in.sub[i], j)
			}
		}
	}
	in.buildPush(d)
	in.set = copySet(d.Instance.Set)
	in.buildRetained()
	return in, nil
}

// buildShape makes the node for type t, spelled path and keyed canon,
// with no kinds yet (settle gives them).
func buildShape(t *ir.Type, path, canon string) knode {
	n := knode{path: path, canon: canon}
	switch {
	case t.Kind == ir.TypeStruct && t.Struct != nil:
		for _, f := range t.Struct.Fields {
			n.names = append(n.names, f.Name)
			p, c := f.Name, ir.NameKey(f.Name)
			if path != "" {
				p, c = path+"."+p, canon+"."+c
			}
			n.kids = append(n.kids, buildShape(f.Type, p, c))
		}
	case t.Kind == ir.TypeArray && t.Elem != nil:
		n.lo = t.ArrLoBound
		for i := 0; i < t.ArrLen; i++ {
			idx := "[" + strconv.Itoa(t.ArrLoBound+i) + "]"
			n.kids = append(n.kids, buildShape(t.Elem, path+idx, canon+idx))
		}
	}
	n.leaf = len(n.kids) == 0
	return n
}

// settle gives every node its effective kind (its own entry's, else its
// parent's), whether a memory node is initial rather than retained (the
// same way), and its subtree's flags.
func settle(n *knode, inherited MemberKind, initial bool) {
	n.kind, n.initial = inherited, initial
	if n.own != nil {
		n.kind, n.initial = *n.own, n.ownInit
	}
	if n.kind != MemberMemory {
		n.initial = false
	}
	if n.leaf {
		n.hasRO = n.kind.readOnly()
		n.hasDel = n.kind.delivered()
		n.allDel = n.hasDel
		n.hasCarry = n.kind.carried()
		return
	}
	n.hasRO, n.hasDel, n.allDel, n.hasCarry = false, false, true, false
	for i := range n.kids {
		k := &n.kids[i]
		settle(k, n.kind, n.initial)
		n.hasRO = n.hasRO || k.hasRO
		n.hasDel = n.hasDel || k.hasDel
		n.allDel = n.allDel && k.allDel
		n.hasCarry = n.hasCarry || k.hasCarry
	}
}

// addrSuffix is how a member path follows its root in an address.
func addrSuffix(p string) string {
	if strings.HasPrefix(p, "[") {
		return p
	}
	return "." + p
}

// memberType walks segs into t.
func memberType(t *ir.Type, segs []string) (*ir.Type, error) {
	cur := t
	for _, s := range segs {
		switch {
		case strings.HasPrefix(s, "["):
			if cur.Kind != ir.TypeArray {
				return nil, fmt.Errorf("%s indexes something that is not an array", s)
			}
			n, err := strconv.Atoi(strings.TrimSpace(strings.Trim(s, "[]")))
			if err != nil {
				return nil, fmt.Errorf("%s is not an index", s)
			}
			if n < cur.ArrLoBound || n >= cur.ArrLoBound+cur.ArrLen {
				return nil, fmt.Errorf("index %d is outside [%d..%d]", n, cur.ArrLoBound, cur.ArrLoBound+cur.ArrLen-1)
			}
			cur = cur.Elem
		default:
			if cur.Kind != ir.TypeStruct || cur.Struct == nil {
				return nil, fmt.Errorf("%s is not a member: its parent is not a STRUCT", s)
			}
			i, ok := fieldIndex(cur.Struct, s)
			if !ok {
				return nil, fmt.Errorf("type %s has no member %s", cur.Struct.Name, s)
			}
			cur = cur.Struct.Fields[i].Type
		}
	}
	return cur, nil
}

func fieldIndex(sd *ir.StructDef, name string) (int, bool) {
	if i, ok := sd.FieldIndex[name]; ok {
		return i, true
	}
	for i, f := range sd.Fields {
		if ir.SameName(f.Name, name) {
			return i, true
		}
	}
	return 0, false
}

// mergeLeaves returns base with every leaf p picks taken from src, matched
// by member name and position, never by StructDef identity; the result
// keeps base's shapes. ok is false when src's shape differs from the tree
// anywhere a picked leaf lies (another member list, another array length, a
// leaf of another kind), and the result is then base unchanged.
func mergeLeaves(n *knode, base, src ir.Value, p pick) (ir.Value, bool) {
	if !n.has(p) {
		return base, true
	}
	if n.leaf {
		if !n.takes(p) {
			return base, true
		}
		if src.Kind != base.Kind && base.Kind != ir.TypeVoid {
			return base, false
		}
		return src, true
	}
	var elems, from []ir.Value
	switch {
	case n.names != nil:
		if base.Kind != ir.TypeStruct || src.Kind != ir.TypeStruct || len(src.Fld) != len(n.kids) || len(base.Fld) != len(n.kids) {
			return base, false
		}
		if src.Struct != nil && src.Struct != base.Struct {
			for i, f := range src.Struct.Fields {
				if i >= len(n.names) || !ir.SameName(f.Name, n.names[i]) {
					return base, false
				}
			}
		}
		elems, from = base.Fld, src.Fld
	default:
		if base.Kind != ir.TypeArray || src.Kind != ir.TypeArray || len(src.Arr) != len(n.kids) || len(base.Arr) != len(n.kids) {
			return base, false
		}
		elems, from = base.Arr, src.Arr
	}
	out := make([]ir.Value, len(elems))
	copy(out, elems)
	for i := range n.kids {
		v, ok := mergeLeaves(&n.kids[i], elems[i], from[i], p)
		if !ok {
			return base, false
		}
		out[i] = v
	}
	res := base
	if n.names != nil {
		res.Fld = out
	} else {
		res.Arr = out
	}
	return res, true
}

// mergeBase is mergeLeaves for a fill of an extended type (STRUCT EXTENDS,
// #1458 slice 12): src is a value of the base, whose members are the
// type's first members, in order (the flattening puts them first), and
// only those are merged. n is how many. ok is false when src is no struct
// shorter than the type, when its member names are not the type's first
// ones, or when a member's shape differs: then nothing is taken, as for a
// value of another shape.
func mergeBase(root *knode, base, src ir.Value) (ir.Value, int, bool) {
	n := len(src.Fld)
	if !root.extends || root.names == nil || src.Kind != ir.TypeStruct || src.Struct == nil || base.Kind != ir.TypeStruct ||
		n == 0 || n >= len(root.kids) || len(base.Fld) != len(root.kids) || len(src.Struct.Fields) != n {
		return base, 0, false
	}
	out := make([]ir.Value, len(base.Fld))
	copy(out, base.Fld)
	for i := range n {
		if !ir.SameName(src.Struct.Fields[i].Name, root.names[i]) {
			return base, 0, false
		}
		v, ok := mergeLeaves(&root.kids[i], base.Fld[i], src.Fld[i], pickDelivered)
		if !ok {
			return base, 0, false
		}
		out[i] = v
	}
	res := base
	res.Fld = out
	return res, n, true
}

// valueAt walks v along a key's positions, for the unchanged-leaf check.
func valueAt(v ir.Value, idx []int) (ir.Value, bool) {
	cur := v
	for _, i := range idx {
		switch cur.Kind {
		case ir.TypeStruct:
			if i >= len(cur.Fld) {
				return ir.Value{}, false
			}
			cur = cur.Fld[i]
		case ir.TypeArray:
			if i >= len(cur.Arr) {
				return ir.Value{}, false
			}
			cur = cur.Arr[i]
		default:
			return ir.Value{}, false
		}
	}
	return cur, true
}

// sameLeaf reports whether a delivered scalar equals what the leaf holds,
// so an unchanged reading costs no copy. Conservative: only an exact kind
// match counts.
func sameLeaf(cur ir.Value, raw any) bool {
	switch x := raw.(type) {
	case bool:
		return cur.Kind == ir.TypeBool && cur.B == x
	case float64:
		return cur.Kind == ir.TypeReal && cur.F == x
	case int64:
		return cur.Kind == ir.TypeInt && cur.I == x
	case string:
		return cur.Kind == ir.TypeString && cur.S == x
	}
	return false
}

// deliverLocked lands one driver delivery's members of this instance: the
// whole struct under its name, then each member delivered under its own
// path. Only delivered leaves are taken, also below a key whose subtree
// holds a member of another kind. It merges onto the live value
// (writeBase), so a forced or substituted member keeps its force over what
// the device says, as a whole input does. Caller holds t.mu.
func (t *Tags) deliverLocked(in *instInfo, vals map[string]any) {
	cur, name, ok := t.lookupLocked(in.name)
	if !ok {
		return
	}
	base := t.writeBase(name, cur)
	nv, changed, seen, dropped := base, false, false, false
	now := in.now
	for i := range now {
		now[i] = false
	}
	// whole: a delivery under the instance's name came; refused: it could
	// not be taken (its shape), so every key it covers is Bad (cov) until
	// one is.
	whole, refused := false, false
	if raw, ok := vals[in.name]; ok {
		seen, dropped = true, true
		whole, refused = true, true
		if v, isIR := raw.(ir.Value); isIR {
			if m, ok := mergeLeaves(&in.root, nv, v, pickDelivered); ok {
				nv, changed, dropped, refused = m, true, false, false
				for i := range in.got {
					in.got[i].Store(true)
					now[i] = true
				}
			} else if m, n, ok := mergeBase(&in.root, nv, v); ok {
				// A fill of an extended type delivers its base: only the
				// keys among the base's members came with it.
				nv, changed, dropped, refused = m, true, false, false
				for i, k := range in.keys {
					if len(k.idx) > 0 && k.idx[0] < n {
						in.got[i].Store(true)
						now[i] = true
					}
				}
			}
		}
	}
	for i, k := range in.keys {
		raw, ok := vals[k.key]
		if !ok {
			continue
		}
		seen = true
		if k.node.leaf {
			if leaf, ok := valueAt(nv, k.idx); ok && sameLeaf(leaf, raw) {
				in.got[i].Store(true)
				now[i] = true
				k.bad.Store(false)
				continue
			}
		}
		cand, err := ir.SetFieldTyped(nv, in.typ, k.segs, deliveryValue(raw), "instance "+in.name)
		if err != nil {
			dropped = true
			k.bad.Store(true)
			continue
		}
		if !k.node.leaf {
			// A struct or array under one key: take only its delivered
			// leaves, and only if it has the member's shape.
			m, ok := mergeLeaves(&in.root, nv, cand, pickDelivered)
			if !ok {
				dropped = true
				k.bad.Store(true)
				continue
			}
			cand = m
		}
		nv, changed = cand, true
		in.got[i].Store(true)
		now[i] = true
		k.bad.Store(false)
	}
	// A key nested in a delivered one came with it.
	for i, d := range now {
		if d {
			for _, j := range in.sub[i] {
				now[j] = true
				in.got[j].Store(true)
				in.keys[j].bad.Store(false)
			}
		}
	}
	// A refused whole delivery covers every key that did not come under
	// its own path this time; a taken one clears them all. A delivery
	// without a whole value clears the keys it brought under their own
	// paths (the device's fresh reading) and leaves the rest as they were.
	for i, k := range in.keys {
		switch {
		case whole:
			k.cov.Store(refused && !now[i])
		case now[i]:
			k.cov.Store(false)
		}
	}
	if len(in.push) > 0 {
		if m, adopted := t.deliveredLocked(in, now, nv); adopted {
			nv, changed = m, true
		}
	}
	if seen {
		in.dropped.Store(dropped)
		if dropped {
			in.drops.Add(1)
		}
	}
	if changed {
		t.writeLocked(name, nv)
	}
}

// Given counts the delivered (from: and both:) members of instance root at,
// under or around each of paths as delivered: what a test's given: sets
// there stands for a reading (acceptance), so an expression reading it runs
// and its quality is Good until a delivery says otherwise, as for a force or
// a substitute. Paths naming memory or commands change nothing; a root that
// is no instance is left alone. Experimental.
func (t *Tags) Given(root string, paths []string) {
	in := t.instanceOf(root)
	if in == nil {
		return
	}
	for _, p := range paths {
		n, ok := in.nodeAt(ir.PathSegments(p))
		if !ok {
			continue
		}
		for i, k := range in.keys {
			if n == &in.root || pathUnder(k.node.canon, n.canon) || pathUnder(n.canon, k.node.canon) {
				in.got[i].Store(true)
				k.bad.Store(false)
			}
		}
	}
}

// deliveryValue unwraps a scalar ir.Value for SetFieldTyped, which takes
// the plain kinds a driver delivers.
func deliveryValue(raw any) any {
	if v, ok := raw.(ir.Value); ok && v.Kind != ir.TypeStruct && v.Kind != ir.TypeArray {
		return plain(v)
	}
	return raw
}

// instanceOf returns the instance a root name is, if it is one.
func (t *Tags) instanceOf(root string) *instInfo {
	if len(t.inst) == 0 {
		return nil
	}
	return t.inst[ir.NameKey(root)]
}

// instanceWritable is the front door's kind check: nil, or an ErrReadOnly
// naming the member and why. A write that names members (an object) is
// checked member by member; any other value at a path is checked for every
// leaf it would set.
func (t *Tags) instanceWritable(path string, value any) error {
	root, segs := ir.SplitAddress(path)
	in := t.instanceOf(root)
	if in == nil {
		return nil
	}
	if m, ok := value.(map[string]any); ok {
		for _, p := range flattenWrite(m) {
			if err := in.writable(append(append([]string(nil), segs...), ir.PathSegments(p)...)); err != nil {
				return err
			}
		}
		return in.notDeliveredErr(segs, value)
	}
	if len(segs) == 0 {
		return fmt.Errorf("instance %s: write its members by name (an object), not a whole value: some are read-only: %w", in.name, ErrReadOnly)
	}
	if err := in.writable(segs); err != nil {
		return err
	}
	return in.notDeliveredErr(segs, value)
}

// writable refuses a path that is, holds or lies under a read-only member.
// A path the type does not have is left to the write's own resolution,
// which refuses it.
func (in *instInfo) writable(segs []string) error {
	chain, ok := in.walk(segs)
	for _, n := range chain[1:] {
		if n.leaf && n.kind.readOnly() {
			return in.readOnlyErr(n)
		}
	}
	if !ok {
		// A path the tree cannot resolve: refused where it would reach
		// into a read-only member, else left to the write's own resolution,
		// which refuses it.
		if stop := chain[len(chain)-1]; stop.hasRO {
			return fmt.Errorf("instance %s: %s does not name a member, and %s holds read-only members: %w", in.name, strings.Join(segs, "."), in.name+addrSuffix(stop.path), ErrReadOnly)
		}
		return nil
	}
	if n := chain[len(chain)-1]; n.hasRO {
		return in.readOnlyErr(firstRO(n))
	}
	return nil
}

func firstRO(n *knode) *knode {
	if n.leaf {
		return n
	}
	for i := range n.kids {
		if n.kids[i].hasRO {
			return firstRO(&n.kids[i])
		}
	}
	return n
}

func (in *instInfo) readOnlyErr(n *knode) error {
	what := "read from the device (from:): its driver sets it each poll"
	if n.kind == MemberExpr {
		what = "computed each scan (expr:)"
	}
	return fmt.Errorf("%s%s is %s, so nothing outside writes it: %w", in.name, addrSuffix(n.path), what, ErrReadOnly)
}

// flattenWrite lists the member paths a nested write object names.
func flattenWrite(m map[string]any) []string {
	var out []string
	var walk func(prefix string, m map[string]any)
	walk = func(prefix string, m map[string]any) {
		for k, v := range m {
			p := k
			if prefix != "" {
				p = prefix + "." + k
			}
			if sub, ok := v.(map[string]any); ok && len(sub) > 0 {
				walk(p, sub)
				continue
			}
			out = append(out, p)
		}
	}
	walk("", m)
	sort.Strings(out)
	return out
}

// stripReadOnly puts back the read-only leaves of an instance a program
// committed: whatever it assigned, from: and expr: members keep what the
// store holds. A committed value of another shape lands nothing.
func (in *instInfo) stripReadOnly(committed, stored ir.Value) ir.Value {
	if !in.root.hasRO {
		return committed
	}
	if v, ok := mergeLeaves(&in.root, committed, stored, pickReadOnly); ok {
		return v
	}
	in.drops.Add(1)
	slog.Warn("runtime: an instance's committed value has another shape; the commit lands nothing", "instance", in.name)
	return stored
}

// installCarried writes a value a pair's image carried (a hot takeover).
// An instance takes from it only its memory and command leaves: like an
// input, a from: or both: member is the new leader's to read on its first
// scan, never the old leader's last reading, and an expr: member its to
// compute (exprstage.go). Caller holds no lock.
func (t *Tags) installCarried(name string, v ir.Value) {
	in := t.instanceOf(name)
	if in == nil {
		_ = t.WriteGlobal(name, v)
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	cur, key, ok := t.lookupLocked(name)
	if !ok {
		return
	}
	if m, ok := mergeLeaves(&in.root, t.writeBase(key, cur), v, pickCarried); ok {
		t.writeLocked(key, m)
		return
	}
	in.drops.Add(1)
	slog.Warn("runtime: an instance in the takeover image has another shape; its memory and commands were not taken", "instance", in.name)
}

// memberSubstituted reports whether a substitute covers the member at segs
// of root (the whole tag, the member, or something inside it).
func (t *Tags) memberSubstituted(in *instInfo, segs []string) bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	_, key, ok := t.lookupLocked(in.name)
	if !ok {
		return false
	}
	ss := t.subs[key]
	if ss == nil {
		return false
	}
	if len(segs) == 0 {
		return len(ss.entries) > 0 // the root: any of its members
	}
	chain, ok := in.walk(segs)
	if !ok {
		return false
	}
	p := chain[len(chain)-1].canon
	for _, e := range ss.entries {
		if len(e.path) == 0 {
			return true
		}
		if ec, ok := in.walk(e.path); ok {
			if ep := ec[len(ec)-1].canon; pathUnder(p, ep) || pathUnder(ep, p) {
				return true
			}
		}
	}
	return false
}

// pathUnder reports whether path is p or lies beneath it.
func pathUnder(path, p string) bool {
	return path == p || strings.HasPrefix(path, p+".") || strings.HasPrefix(path, p+"[")
}

// instanceQuality rolls an instance's delivered members up into its root
// (the device library's rule): NotConnected while none has arrived, Bad if
// any is Bad or some have not arrived, else Stale, else Substituted.
func instanceQuality(qs []nio.Quality) (nio.Quality, bool) {
	if len(qs) == 0 {
		return nio.Good, false
	}
	notConn, stale, bad, subst := 0, false, false, false
	for _, q := range qs {
		switch q {
		case nio.Good:
		case nio.NotConnected:
			notConn++
		case nio.Stale:
			stale = true
		case nio.Substituted:
			subst = true
		default:
			bad = true
		}
	}
	switch {
	case notConn == len(qs):
		return nio.NotConnected, true
	case bad || notConn > 0:
		return nio.Bad, true
	case stale:
		return nio.Stale, true
	case subst:
		return nio.Substituted, true
	}
	return nio.Good, false
}

// instRoll is one instance's qualities: each delivered key's, and the
// root's.
type instRoll struct {
	members []nio.Quality // by key
	root    nio.Quality
	// subs is what the driver said about members below a key (#1458 slice
	// 14): a Sparkplug host filling the instance from one Template metric
	// knows each member's own quality from the edge. Non-Good ones only.
	subs []subQ
	// foreign: the names the driver said a key under in another spelling,
	// which the Quality map lists in the type's.
	foreign []string
}

// subQ is the driver's word on one member below a delivery key: the
// member's node, the key that delivers it (an index into keys) and the
// quality, already the worst of the key's and its own.
type subQ struct {
	name string // as the driver spelled it
	node *knode
	key  int
	q    nio.Quality
}

// rollInstance computes one instance's qualities from what the driver said
// (said may be nil; below is saidBelow(said)): a key the driver said
// nothing about takes the driver's verdict on the root, else Stale while
// reads fail or on a standby, else NotConnected until it has been
// delivered once. A key the driver said something about takes the worse of
// that and the root's verdict: a dark node's members are not Good because
// a member said so before it went dark.
//
// A member below a key the driver said something about (a sub) reads the
// worse of its key's quality and its own (naut-lead's ruling, 11-30): the
// key's state (the link, a refused delivery) is never hidden by a member's
// own Good, and a member's own Bad is not hidden by its key's Good. A
// name the driver spelled differently from a key but that resolves to its
// node counts as that key's. A name below no key, or that the type lacks,
// is ignored.
func (r *Runtime) rollInstance(in *instInfo, said map[string]nio.Quality, below map[string][]string, standby, readOK bool) instRoll {
	rootQ, rootSaid := said[in.name]
	roll := instRoll{members: make([]nio.Quality, len(in.keys))}
	qs := make([]nio.Quality, 0, len(in.keys)+2)
	alsoSaid, raw, foreign := in.subsSaid(said, below)
	roll.foreign = foreign
	for i, k := range in.keys {
		q, ok := said[k.key]
		if alsoSaid != nil && alsoSaid[i] != nio.Good {
			q, ok = worstQ(q, alsoSaid[i]), true
		}
		switch {
		case k.bad.Load(), k.cov.Load():
			q = nio.Bad
		case ok:
			if rootSaid && !mutRuntime("key_hides_root") {
				q = worstQ(q, rootQ)
			}
		case rootSaid:
			q = rootQ
		case standby || !readOK:
			q = nio.Stale
		case !in.got[i].Load():
			q = nio.NotConnected
		default:
			q = nio.Good
		}
		roll.members[i] = q
		qs = append(qs, q)
	}
	for _, s := range raw {
		if !mutRuntime("sub_hides_key") {
			s.q = worstQ(s.q, roll.members[s.key])
		}
		if s.q != nio.Good {
			roll.subs = append(roll.subs, s)
			qs = append(qs, s.q)
		}
	}
	if rootSaid {
		qs = append(qs, rootQ)
	} else if len(in.keys) == 0 && (standby || !readOK) {
		qs = append(qs, nio.Stale)
	}
	if in.dropped.Load() {
		qs = append(qs, nio.Bad)
	}
	roll.root, _ = instanceQuality(qs)
	return roll
}

// driverSaid is what the driver reports, with its Good and Substituted
// dropped on a standby (they do not stand there; see Quality).
func (r *Runtime) driverSaid(standby bool) map[string]nio.Quality {
	qr, ok := r.driver.(nio.QualityReporter)
	if !ok {
		return r.heldInto(nil)
	}
	// Copied, never edited: a driver may hand back its own map. Good is
	// dropped (absent means Good, as Quality reads it), and on a standby
	// Substituted too.
	var out map[string]nio.Quality
	for k, q := range qr.Quality() {
		if q == nio.Good || (standby && q == nio.Substituted) {
			continue
		}
		if out == nil {
			out = map[string]nio.Quality{}
		}
		out[k] = q
	}
	return r.heldInto(out) // a partial read's held inputs (#1502)
}

// instanceQualities adds every instance's member and root qualities to
// out, which holds what the driver said on entry. Returns out, allocated
// if it had to be.
func (r *Runtime) instanceQualities(out map[string]nio.Quality, standby, readOK bool) map[string]nio.Quality {
	set := func(k string, q nio.Quality) {
		if out == nil {
			out = make(map[string]nio.Quality)
		}
		out[k] = q
	}
	ex := r.prog.ex
	below := saidBelow(out) // before set adds the runtime's own keys
	var rolls map[*instInfo]instRoll
	if ex != nil {
		rolls = make(map[*instInfo]instRoll, len(r.tags.instList))
	}
	for _, in := range r.tags.instList {
		roll := r.rollInstance(in, out, below, standby, readOK)
		for i, k := range in.keys {
			if q := roll.members[i]; q != nio.Good {
				set(k.key, q)
			}
		}
		for _, name := range roll.foreign {
			delete(out, name) // a key in the driver's spelling: listed in the type's
		}
		for _, s := range roll.subs {
			// The worse of its key's and its own, in the type's spelling.
			spelled := in.name + addrSuffix(s.node.path)
			if s.name != spelled {
				delete(out, s.name)
			}
			set(spelled, s.q)
		}
		if rolls != nil && !mutRuntime("expr_rerolls_from_out") {
			// Every roll is kept for the expressions: one rolled again
			// from out, which now holds this loop's own verdicts, would
			// fold them back in as if the driver had said them, and
			// disagree with TagQuality (Fable's review of #1542).
			rolls[in] = roll
		}
		if rolls != nil && len(ex.byInst[in]) > 0 {
			rolls[in] = roll // its root waits for its expressions
			continue
		}
		if roll.root != nio.Good {
			set(in.name, roll.root)
		}
	}
	if ex == nil {
		return out
	}
	// The expressions, over every instance's roll-up and the plain tags'
	// qualities as said so far, then the roots they belong to.
	// A plain tag's quality as TagQuality says it: what was said so far,
	// with its substitute (applied to the map only after this).
	tagQ := func(name string) nio.Quality {
		q, ok := out[name]
		if !ok {
			q = nio.Good
		}
		if !standby {
			switch r.tags.substitutedRoot(name) {
			case subWhole:
				return nio.Substituted
			case subMember:
				if q == nio.Good {
					return nio.Substituted
				}
			}
		}
		return q
	}
	x := ex.newQual(func(in *instInfo) instRoll {
		if roll, ok := rolls[in]; ok {
			return roll
		}
		roll := r.rollInstance(in, out, below, standby, readOK)
		rolls[in] = roll
		return roll
	}, tagQ, standby)
	for _, in := range r.tags.instList {
		units := ex.byInst[in]
		if len(units) == 0 {
			continue
		}
		eq := make([]nio.Quality, 0, len(units))
		for _, i := range units {
			q := x.of(i)
			if q != nio.Good {
				set(ex.units[i].full, q)
			}
			eq = append(eq, q)
		}
		if root := rootWithExprs(rolls[in].root, in, eq); root != nio.Good {
			set(in.name, root)
		}
	}
	return out
}

// instanceTagQuality is TagQuality for an instance or one of its members.
// A member that is not delivered is Good (Stale on a standby for a command
// or an expression, which the scan refreshes); a delivered one is its key's
// quality, or the roll-up of the keys beneath it; the root is the roll-up.
// A substitute covering the address makes a Good member Substituted.
func (r *Runtime) instanceTagQuality(in *instInfo, segs []string, standby bool) nio.Quality {
	readOK := r.readOK.Load() // before driverSaid reads held (#1502)
	said := r.driverSaid(standby)
	below := saidBelow(said)
	roll := r.rollInstance(in, said, below, standby, readOK)
	q := roll.root
	// Its expressions, if it has any: over what each reads, the other
	// instances' roll-ups and the plain tags' TagQuality.
	var x *exprQual
	if ex := r.prog.ex; ex != nil && len(ex.byInst[in]) > 0 {
		rolls := map[*instInfo]instRoll{in: roll}
		x = ex.newQual(func(o *instInfo) instRoll {
			if v, ok := rolls[o]; ok {
				return v
			}
			v := r.rollInstance(o, said, below, standby, readOK)
			rolls[o] = v
			return v
		}, r.TagQuality, standby)
	}
	if len(segs) > 0 {
		return r.memberQuality(in, segs, roll, x, standby)
	}
	if x != nil {
		q = rootWithExprs(roll.root, in, x.under(in, "", nil))
	}
	if !standby && q == nio.Good && r.tags.memberSubstituted(in, segs) {
		q = nio.Substituted
	}
	return q
}

// memberQuality is instanceTagQuality for a member of in (segs its path
// below the root), given the instance's roll-up and its expressions (x,
// nil when it has none): the worst of every delivery key above or beneath
// the member and of the expressions beneath it; Good for a member none
// reaches (Stale on a standby for a command or an expression, which the
// scan refreshes); and a substitute covering it makes a Good member
// Substituted. A path the type lacks is Good.
func (r *Runtime) memberQuality(in *instInfo, segs []string, roll instRoll, x *exprQual, standby bool) nio.Quality {
	chain, ok := in.walk(segs)
	n := chain[len(chain)-1]
	if !ok {
		return nio.Good
	}
	p := n.canon
	var qs []nio.Quality
	if n.hasDel {
		for i, k := range in.keys {
			if kp := k.node.canon; pathUnder(p, kp) || pathUnder(kp, p) {
				qs = append(qs, roll.members[i])
			}
		}
	}
	if x != nil {
		qs = x.under(in, p, qs)
	}
	var q nio.Quality
	switch {
	case len(qs) > 0:
		q = roll.withSubs(p, qs)
	default:
		q = nio.Good
		if standby && (n.kind == MemberTo || n.kind == MemberExpr) {
			q = nio.Stale
		}
	}
	if !standby && q == nio.Good && r.tags.memberSubstituted(in, segs) {
		q = nio.Substituted
	}
	return q
}

// substitutableAt reports whether addr, under root, may take a substitute:
// a driver-bound input, or a member of an instance every leaf of which is
// delivered. Every gate that admits a substitute (start, validate, the
// retain load, the durable and intent paths) asks this one question, so an
// instance member's substitute survives a restart and a takeover the way an
// input's does.
func (r *Runtime) substitutableAt(addr, root string) bool {
	if r.isInput(root) {
		return true
	}
	in := r.tags.instanceOf(root)
	if in == nil {
		return false
	}
	_, segs := ir.SplitAddress(addr)
	if len(segs) == 0 {
		return false
	}
	chain, ok := in.walk(segs)
	return ok && chain[len(chain)-1].allDel
}

// substitutableRoot reports whether a substitutes: rule may name root: an
// input, or an instance with a delivered member.
func (r *Runtime) substitutableRoot(name string) (string, bool) {
	for _, in := range r.inputs {
		if ir.SameName(in, name) {
			return in, true
		}
	}
	if in := r.tags.instanceOf(name); in != nil && in.root.hasDel {
		return in.name, true
	}
	return "", false
}

// registerInstances builds the store's view of every instance in o.Tags and
// returns their names. Caller is New, before any scan.
func (t *Tags) registerInstances(o Options, types map[string]*ir.Type) ([]string, error) {
	var names []string
	flat := map[string]bool{}
	for _, n := range append(append([]string(nil), o.Inputs...), o.Outputs...) {
		flat[ir.NameKey(n)] = true
	}
	retained := map[string]bool{}
	for _, n := range o.RetainTags {
		retained[ir.NameKey(n)] = true
	}
	for _, d := range o.Tags {
		if d.Instance == nil || d.Name == "" {
			continue
		}
		if d.Role != RoleState {
			return nil, fmt.Errorf("instance %s: an instance has no role of its own (declare it with runtime.InstanceTag)", d.Name)
		}
		if d.Retain || retained[ir.NameKey(d.Name)] {
			return nil, fmt.Errorf("instance %s: an instance is never retained whole: a restart must not bring back a command or an old reading; its memory members are retained on their own (memory: retained, the default), so leave it out of the retained tags", d.Name)
		}
		if flat[ir.NameKey(d.Name)] {
			return nil, fmt.Errorf("instance %s is also a driver input or output: an instance is delivered member by member, never whole", d.Name)
		}
		in, err := newInstInfo(d, types)
		if err != nil {
			return nil, err
		}
		if t.inst == nil {
			t.inst = map[string]*instInfo{}
		}
		if _, dup := t.inst[ir.NameKey(d.Name)]; dup {
			return nil, fmt.Errorf("instance %s is declared twice", d.Name)
		}
		t.inst[ir.NameKey(d.Name)] = in
		t.instList = append(t.instList, in)
		t.instPush += len(in.push)
		names = append(names, d.Name)
	}
	return names, nil
}

// instanceSubstitutedNames lists the instance member addresses a substitute
// stands in for, as each was started ("P101.Speed").
func (t *Tags) instanceSubstitutedNames() []string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	var out []string
	for _, in := range t.instList {
		_, key, ok := t.lookupLocked(in.name)
		if !ok {
			continue
		}
		if ss := t.subs[key]; ss != nil {
			for _, e := range ss.entries {
				if len(e.path) > 0 {
					out = append(out, e.Name)
				}
			}
		}
	}
	return out
}
