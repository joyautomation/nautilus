// Package iobind derives what an I/O list means (#1706,
// docs/design/io-list.md §3): the tag each row declares and, with bindings
// on, the binding each row adds to its module's driver.
//
// It is handed resolved inputs, never the manifest: the list, the names
// other parts of the project already declare, how a module's driver: and a
// row bound elsewhere resolve, the plant's ids and the field drivers the
// project configures. The tag half (this file) has no build tag, so the
// playground derives a bench's tags under js; the driver-manifest half
// (modbus.go) is !js, as devbind's and wirebind's are.
package iobind

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/internal/iolist"
	"github.com/joyautomation/nautilus/lang/ir"
)

// The Modbus columns a list may carry, spelled as a wiring member spells
// them (wirebind's modbusSourceKeys and modbusMemberKeys; a !js test pins
// the two together). A group takes the address columns but address, since
// its channels' addresses come from base.
var (
	modbusModuleKeys = []string{"endpoint", "serial", "baud", "parity", "stop-bits", "unit-id", "word-order", "byte-order", "timeout", "max-block"}
	modbusRowKeys    = []string{"table", "address", "format", "scan-class", "rewrite"}
	modbusGroupKeys  = []string{"table", "format", "scan-class", "rewrite"}
)

// Vocab is the driver columns iolist.Decode accepts: the union over the
// drivers a list binds (Modbus in slice 1a).
func Vocab() iolist.Vocab {
	return iolist.Vocab{Module: modbusModuleKeys, Group: modbusGroupKeys, Row: modbusRowKeys}
}

// Env is what the list cannot know by itself.
type Env struct {
	// Bind: the list's rows are bound (io-list: file), else bindings are
	// off (io-list: {file, bind: false}).
	Bind bool
	// Plant says whether an equipment id is in plant.yaml; nil when the
	// manifest names no plant:.
	Plant func(id string) bool
	// Declared names who else declares a tag, by ir.NameKey: tags:, a tag
	// file, a devices: row, a wiring instance.
	Declared map[string]string
	// Elsewhere says what X is when it is a devices: row or a wiring
	// instance ("devices: row P101"), for an at: X.POINT and a module id.
	Elsewhere func(x string) (what string, ok bool)
	// Driver resolves a module's driver: to a driver type, as a wiring
	// source's driver: resolves. Called only with bindings on.
	Driver func(name string) (typ string, ok bool)
	// FieldDrivers are the types of the drivers the project configures
	// other than memory, for IO009.
	FieldDrivers []string
	// Aliased names the tag that already aliases each point, by
	// iolist.AliasKey: the manifest's alias: on tags: and tag files. A rack
	// row's alias on one of them is two tags on one point (IO004).
	Aliased map[string]string
	// Logix: the project names target.logix, whose writer writes a rack
	// card's rows as alias tags (§3.4). A bound rack row needs it (IO009).
	Logix bool
	// Member resolves a row bound elsewhere, at: X.PATH (§3.3): ok is
	// false when X is no devices: row or wiring instance; a Bound with no
	// Member when X has no member at PATH.
	Member func(x, path string) (b Bound, ok bool)
}

// Bound is a point of a devices: row or a member of a wiring instance, as
// a row bound elsewhere sees it (§3.3). What binds it keeps the binding:
// the row lists the signal and is held to the member.
type Bound struct {
	// What X is: "devices: row P101", "wiring instance Line1".
	What string
	// Member is the member's full path as declared (P101.Speed); "" when
	// X has none at the path.
	Member string
	// Read is the tag a program reads the point by (the member, or a
	// writable point's read-back); "" when nothing is read from the field
	// (a wiring to: member).
	Read string
	// Command is the tag a program writes the point through: a device's
	// command tag (P101_Speed, or P101.Cmd.Speed in members mode), a wiring
	// to: or both: member; "" when the point is not written.
	Command string
	// Type is the member's IEC type; "" when it is not elementary.
	Type string
	// Driver is the type of the driver behind it (modbus, opcua, ...), for
	// what fail: is against.
	Driver string
	// NotIO says why the member is not field I/O (a memory or expr member,
	// a derived point); "" for a point or a from/to/both member.
	NotIO string
	// Members are X's member paths, for a did-you-mean.
	Members []string
}

// Tag is a tag a row declares.
type Tag struct {
	Name, Role, Type, Unit, Desc string
	Init                         any
	// Alias is a rack card's row's vendor address (Local:3:I.Data.2) with
	// bindings on, for the target's writer (§3.4); "" on every other row.
	Alias string
	// Signal is the row's signal; Line its line in the list.
	Signal string
	Line   int
}

// Set is a list resolved: its tags and, with bindings on, which driver
// each module is bound to.
type Set struct {
	File *iolist.File
	Bind bool
	Tags []Tag
	// Drivers is each module's driver: as written, by module index; ""
	// when bindings are off.
	Drivers []string
	// tag is each row's tag name, by signal index ("" on a spare).
	tag []string
	// at is each tagged row's place on its module, by signal index.
	at []place
	// kind is each tagged row's kind, by signal index: the channel's, the
	// row's, or for a row bound elsewhere the member's.
	kind []string
	// bound is what binds each row bound elsewhere, by signal index; nil
	// on every other row.
	bound []*Bound
}

// Kind is row i's kind (DI, DO, AI, AO), "" on a spare or a refused row.
func (s *Set) Kind(i int) string { return s.kind[i] }

// RackCards is how many rack cards carry a tagged row (§3.4).
func (s *Set) RackCards() int {
	cards := map[int]bool{}
	for i := range s.File.Signals {
		if sig := &s.File.Signals[i]; s.tag[i] != "" && s.File.RackRow(sig) {
			cards[sig.Module] = true
		}
	}
	return len(cards)
}

// BoundBy is what binds row i when it is bound elsewhere (§3.3), else nil.
func (s *Set) BoundBy(i int) *Bound { return s.bound[i] }

// place is where a row lands on its module: the table, the first
// address, the format and its width in registers (1 on a bit table).
type place struct {
	table  string
	addr   int
	format string
	width  int
	bit    int // a bit:N row's N, else -1
	writes bool
}

func (p place) last() int { return p.addr + p.width - 1 }

// overlaps is wirebind.Overlap over two places (a !js test pins the two
// together): one table, a common address, and the same bit or a whole word.
func (p place) overlaps(q place) bool {
	if p.table != q.table || p.last() < q.addr || q.last() < p.addr {
		return false
	}
	return p.bit < 0 || q.bit < 0 || p.bit == q.bit
}

// TagOf is the tag row i declares, "" for a spare.
func (s *Set) TagOf(i int) string { return s.tag[i] }

// Signalled are the plant ids the list gives at least one signal: the
// equipment that may have neither tag nor device (design §9).
func (s *Set) Signalled() map[string]bool {
	out := map[string]bool{}
	if s == nil {
		return out
	}
	for _, sig := range s.File.Signals {
		if !sig.Spare && sig.Signal != "" {
			out[strings.ToLower(sig.Equipment())] = true
		}
	}
	return out
}

// Resolve derives a checked list's tags and holds it to what only the
// project can say: IO001 (the plant), IO002 (a row on no module or
// member), IO003 (kind and type against the driver's columns or the
// member), IO004 (two rows on one member), IO005 (a tag declared twice),
// IO006 (an analog with no scaling form), IO007 (a row bound elsewhere
// whose tag: is not the member's), IO008 (a module's id and driver) and
// IO009 (bindings off in a field build). A row bound elsewhere declares no
// tag and adds no binding (§3.3).
func Resolve(f *iolist.File, env Env) (*Set, []iolist.Problem) {
	n := len(f.Signals)
	r := &resolver{f: f, env: env, set: &Set{File: f, Bind: env.Bind, Drivers: make([]string, len(f.Modules)), tag: make([]string, n), at: make([]place, n), kind: make([]string, n), bound: make([]*Bound, n)}}
	if !env.Bind && len(env.FieldDrivers) > 0 {
		types := append([]string(nil), env.FieldDrivers...)
		sort.Strings(types)
		r.add(0, "IO009", "io-list: bind: false, and the project configures a field driver (%s): bindings off is for a bench on the memory driver, and a field build binds its list. Remove bind: false, or the field driver", strings.Join(types, ", "))
	}
	r.rackTarget()
	for i := range f.Modules {
		r.module(i)
	}
	seen := map[string]int{}
	onMember := map[string]int{}
	onPoint := map[string]int{} // a rack row's alias key -> its row
	for i := range f.Signals {
		s := &f.Signals[i]
		if s.Spare {
			continue
		}
		if s.Elsewhere {
			b, ok := r.elsewhere(s, i)
			if !ok {
				continue
			}
			key := ir.NameKey(b.Member)
			if prev, dup := onMember[key]; dup {
				o := &f.Signals[prev]
				r.add(s.Line, "IO004", "signal %s and signal %s (line %d) are both on %s: a signal is one row, and a writable point's read-back is its command's signal, not a second one", s.Signal, o.Signal, o.Line, b.Member)
				continue
			}
			onMember[key] = i
			continue
		}
		t, ok := r.signal(s)
		if !ok {
			continue
		}
		key := ir.NameKey(t.Name)
		if who, dup := env.Declared[key]; dup {
			r.add(s.Line, "IO005", "signal %s declares the tag %s, which %s declares too: a tag is declared once (give the row tag: another name, or remove the other)", s.Signal, t.Name, who)
			continue
		}
		if prev, dup := seen[key]; dup {
			r.add(s.Line, "IO005", "signal %s declares the tag %s, which signal %s (line %d) declares too: give one of them tag:", s.Signal, t.Name, f.Signals[prev].Signal, f.Signals[prev].Line)
			continue
		}
		if t.Alias != "" {
			// Two tags on one point: two outputs would drive it, and an input
			// read twice is one signal listed twice (§3.4).
			ak := iolist.AliasKey(t.Alias)
			if who, dup := env.Aliased[ak]; dup {
				r.add(s.Line, "IO004", "signal %s is %s, which the tag %s already aliases: one point, one tag. Remove the row or the other tag's alias:, or move the row to its own channel", s.Signal, t.Alias, who)
				continue
			}
			if prev, dup := onPoint[ak]; dup {
				o := &f.Signals[prev]
				r.add(s.Line, "IO004", "signal %s and signal %s (line %d) are both %s: their cards' aliases name one point. Give each card its own slot in alias:", s.Signal, o.Signal, o.Line, t.Alias)
				continue
			}
			onPoint[ak] = i
		}
		seen[key] = i
		r.set.tag[i] = t.Name
		r.set.Tags = append(r.set.Tags, t)
	}
	r.overlaps()
	return r.set, r.probs
}

// overlaps is IO004 over each module (design §6): two rows on one (table,
// address, bit) where either one writes, and two of a module's groups on
// one address. Reads may share a word (a status word and its bit:N flags).
// It runs with bindings off too, so a bench check refuses what the field
// build would.
func (r *resolver) overlaps() {
	for mi := range r.f.Modules {
		m := &r.f.Modules[mi]
		for a := 0; a < len(m.Groups); a++ {
			for b := a + 1; b < len(m.Groups); b++ {
				ga, gb := groupPlace(&m.Groups[a]), groupPlace(&m.Groups[b])
				if ga.width > 0 && gb.width > 0 && ga.overlaps(gb) {
					r.add(m.Groups[b].Line, "IO004", "module %s: groups %s and %s both use %s %d..%d: each channel needs its own address (move one group's base)", m.ID, m.Groups[a].Kind, m.Groups[b].Kind, ga.table, max(ga.addr, gb.addr), min(ga.last(), gb.last()))
				}
			}
		}
		var rows []int
		for i := range r.f.Signals {
			sig := &r.f.Signals[i]
			if sig.Module != mi || r.set.tag[i] == "" || r.f.ChannelGroup(sig) != nil {
				continue // a channel row's place is its group's; iolist holds one row to a channel
			}
			p := r.set.at[i]
			for _, j := range rows {
				q := r.set.at[j]
				if (p.writes || q.writes) && p.overlaps(q) {
					o := &r.f.Signals[j]
					r.add(sig.Line, "IO004", "signal %s and signal %s (line %d) are both on %s %s %d, and one of them writes: a register a command writes is that command's alone", sig.Signal, o.Signal, o.Line, m.ID, p.table, max(p.addr, q.addr))
				}
			}
			rows = append(rows, i)
		}
	}
}

// groupPlace is the block of addresses a group's channels take; width 0
// when the group's columns were refused.
func groupPlace(g *iolist.Group) place {
	table, _ := g.Cols["table"].(string)
	format := fmt.Sprint(valueOr(g.Cols["format"], ""))
	w := formatWidth(table, format)
	if table == "" || g.Channels < 1 {
		return place{}
	}
	return place{table: table, addr: g.Base, width: g.Channels * w, bit: -1}
}

type resolver struct {
	f     *iolist.File
	env   Env
	set   *Set
	probs []iolist.Problem
}

func (r *resolver) add(line int, id, format string, a ...any) {
	r.probs = append(r.probs, iolist.Problem{File: r.f.Name, Line: line, ID: id, Msg: fmt.Sprintf(format, a...)})
}

// rackTarget is IO009's target half (§3.4, §3.5): no driver binds a rack
// card, so a bound rack row needs target.logix, whose writer aliases its
// tag; and bindings off drops the aliases, so a Logix build with rack rows
// must bind them. Bindings off with no target.logix is a bench sharing
// the field's list: its rack rows are plain tags, which is right there.
func (r *resolver) rackTarget() {
	cards := map[int]bool{}
	var first *iolist.Signal
	for i := range r.f.Signals {
		s := &r.f.Signals[i]
		if s.Spare || !r.f.RackRow(s) {
			continue
		}
		if first == nil {
			first = s
		}
		cards[s.Module] = true
	}
	switch {
	case first == nil:
	case !r.env.Bind && r.env.Logix:
		r.add(0, "IO009", "io-list: bind: false, and the project names target.logix and its list has rack rows (signal %s, line %d): bindings off drops the aliases, so the Logix build would write each rack row's tag as a plain tag that no card fills. Bind the list on the Logix build, and keep bind: false for the bench's manifest", first.Signal, first.Line)
	case r.env.Bind && !r.env.Logix:
		for mi := range r.f.Modules {
			if m := &r.f.Modules[mi]; cards[mi] {
				r.add(m.Line, "IO009", "module %s is a rack card (alias: %s), and the project names no target.logix: no driver binds a rack card, only the Logix writer's alias tags do. Add target: logix, or bind: false for a bench that runs the list on memory", m.ID, m.Alias)
			}
		}
	}
}

func (r *resolver) module(i int) {
	m := &r.f.Modules[i]
	if m.ID == "" {
		return // refused by iolist
	}
	if r.env.Elsewhere != nil {
		if what, ok := r.env.Elsewhere(m.ID); ok {
			r.add(m.Line, "IO008", "module %s has the name of the %s: a module, a devices: row and a wiring instance share at:'s names, so rename one", m.ID, what)
		}
	}
	if m.Rack() {
		return // no driver binds a card: its rows' tags are aliases (§3.4)
	}
	set := func(k string) bool { v, ok := m.Keys[k]; return ok && fmt.Sprint(v) != "" }
	if !set("endpoint") && !set("serial") {
		r.add(m.Line, "IO008", "module %s needs endpoint: (host or host:port) or serial: (a serial port): a Modbus module is one device", m.ID)
	}
	for _, g := range m.Groups {
		r.groupCols(m, &g)
	}
	if !r.env.Bind {
		return // a bench need not have the driver (§3.5)
	}
	typ, ok := "", false
	if r.env.Driver != nil {
		typ, ok = r.env.Driver(m.Driver)
	}
	switch {
	case !ok:
		r.add(m.Line, "IO008", "module %s: driver %s is neither a drivers: entry nor a driver type", m.ID, m.Driver)
	case typ != "modbus":
		r.add(m.Line, "IO008", "module %s: driver %s is %s %s driver, and an I/O list binds Modbus modules only for now (#1706 slice 5 adds the others)", m.ID, m.Driver, an(typ), typ)
	default:
		r.set.Drivers[i] = m.Driver
	}
}

// groupCols holds a group's columns to Modbus's: a table that fits the
// kind, a format that fits the table.
func (r *resolver) groupCols(m *iolist.Module, g *iolist.Group) {
	where := fmt.Sprintf("module %s group %s", m.ID, g.Kind)
	table, _ := g.Cols["table"].(string)
	if table == "" {
		r.add(g.Line, "IO003", "%s needs table: (%s)", where, tablesFor(g.Kind))
		return
	}
	if msg := kindTable(g.Kind, table); msg != "" {
		r.add(g.Line, "IO003", "%s: %s", where, msg)
		return
	}
	f := fmt.Sprint(valueOr(g.Cols["format"], ""))
	derived, err := formatType(table, f)
	switch {
	case err != nil:
		r.add(g.Line, "IO003", "%s: %v", where, err)
	case strings.HasPrefix(f, "bit:"):
		r.add(g.Line, "IO003", "%s: format %s reads one bit, and a group's channels each need their own: packed bits are written one networked row each (format bit:N)", where, f)
	case (g.Kind == iolist.DI || g.Kind == iolist.DO) != (derived == "BOOL"):
		r.add(g.Line, "IO003", "%s: %s %s, and %s (format %s) delivers %s", where, an(g.Kind), g.Kind, table, valueOr(g.Cols["format"], "bool"), derived)
	}
	if _, ok := g.Cols["rewrite"]; ok && (g.Kind == iolist.DI || g.Kind == iolist.AI) {
		r.add(g.Line, "IO003", "%s: rewrite: re-asserts a command, and %s %s is read", where, an(g.Kind), g.Kind)
	}
}

// inPlant is IO001: the signal's equipment is a plant id.
func (r *resolver) inPlant(s *iolist.Signal) bool {
	if r.env.Plant == nil {
		r.add(s.Line, "IO001", "signal %s: the manifest names no plant:, and every signal hangs off a plant.yaml equipment id", s.Signal)
		return false
	}
	if !r.env.Plant(s.Equipment()) {
		r.add(s.Line, "IO001", "signal %s: %s is not an equipment id in the plant", s.Signal, s.Equipment())
		return false
	}
	return true
}

func (r *resolver) signal(s *iolist.Signal) (Tag, bool) {
	ok := r.inPlant(s)
	if s.Module < 0 {
		return Tag{}, false // iolist reported it
	}
	kind := r.f.EffectiveKind(s)
	if kind == "" {
		return Tag{}, false // IO003 from iolist
	}
	typ, good := r.rowType(s, kind)
	if !good || !ok {
		return Tag{}, false
	}
	r.set.at[r.index(s)] = r.place(s, kind)
	r.set.kind[r.index(s)] = kind
	t := Tag{Name: s.Tag, Type: typ, Unit: s.Unit, Desc: s.Desc, Init: s.Init, Signal: s.Signal, Line: s.Line}
	if t.Name == "" {
		t.Name = s.Equipment() + "_" + s.Name()
	}
	if r.env.Bind && r.f.RackRow(s) {
		t.Alias = r.f.Modules[s.Module].AliasOf(s.Channel)
	}
	switch kind {
	case iolist.DI, iolist.AI:
		t.Role = "input"
		if !r.env.Bind {
			// naut test holds a given input on every scan, so a bench
			// simulation that writes it needs state (§3.5).
			t.Role = "state"
		}
	default:
		t.Role = "output"
	}
	if t.Init == nil {
		switch {
		case typ == "BOOL":
			t.Init = false
		case fraction(typ):
			t.Init = 0.0
		default:
			t.Init = 0
		}
	}
	return t, true
}

func (r *resolver) index(s *iolist.Signal) int {
	for i := range r.f.Signals {
		if &r.f.Signals[i] == s {
			return i
		}
	}
	return -1
}

// place is where a checked row lands (§3.1): a channel at base + (ch -
// first) times its format's width, a networked row at its own columns.
func (r *resolver) place(s *iolist.Signal, kind string) place {
	p := place{bit: -1, writes: kind == iolist.DO || kind == iolist.AO}
	if r.f.RackRow(s) {
		// A card's channel is its alias, not a register: no width, so it
		// overlaps nothing (iolist holds one row to a channel).
		return p
	}
	cols := s.Cols
	if g := r.f.ChannelGroup(s); g != nil {
		cols = g.Cols
	}
	p.table, _ = cols["table"].(string)
	if v, ok := cols["format"]; ok {
		p.format = fmt.Sprint(v)
	}
	p.width = formatWidth(p.table, p.format)
	if n, ok := strings.CutPrefix(p.format, "bit:"); ok {
		p.bit, _ = strconv.Atoi(n)
	}
	if g := r.f.ChannelGroup(s); g != nil {
		p.addr = g.Base + (s.Channel-g.First)*p.width
	} else {
		p.addr, _ = strconv.Atoi(fmt.Sprint(s.Cols["address"]))
	}
	return p
}

// formatWidth is how many addresses one value of format takes on table:
// one on a bit table (a coil or a discrete), else its registers, as
// modbus.Format.Words says (pinned by a !js test).
func formatWidth(table, format string) int {
	if table == "coil" || table == "discrete" {
		return 1
	}
	switch format {
	case "int32", "uint32", "float32":
		return 2
	case "float64":
		return 4
	}
	return 1
}

// rowType is the row's IEC type, given or derived (§1.2), held to the
// driver's columns: on a channel BOOL for DI/DO and REAL for AI/AO; on a
// networked row the format's.
func (r *resolver) rowType(s *iolist.Signal, kind string) (string, bool) {
	if r.f.RackRow(s) {
		// The card's module configuration scales an analog channel: REAL
		// unless the row gives its type (INT for raw counts); iolist held a
		// given type to the kind.
		switch {
		case s.Type != "":
			return s.Type, true
		case kind == iolist.DI || kind == iolist.DO:
			return "BOOL", true
		}
		return "REAL", true
	}
	g := r.f.ChannelGroup(s)
	if g != nil {
		if (kind == iolist.AI || kind == iolist.AO) && s.Range == nil && s.Scale == nil && s.Offset == nil {
			r.add(s.Line, "IO006", "signal %s: a Modbus channel delivers its raw count: give range: (with raw: on the row or the group) or scale/offset", s.Signal)
			return "", false
		}
		if s.Type != "" {
			if (kind == iolist.AI || kind == iolist.AO) && !fraction(s.Type) {
				r.add(s.Line, "IO003", "signal %s: type %s, and a scaled %s channel delivers REAL: a reading would lose its fraction", s.Signal, s.Type, kind)
				return "", false
			}
			return s.Type, true
		}
		if kind == iolist.DI || kind == iolist.DO {
			return "BOOL", true
		}
		return "REAL", true
	}
	// A networked row: its own columns.
	table, _ := s.Cols["table"].(string)
	if table == "" {
		r.add(s.Line, "IO003", "signal %s needs table: (%s)", s.Signal, tablesFor(kind))
		return "", false
	}
	if msg := kindTable(kind, table); msg != "" {
		r.add(s.Line, "IO003", "signal %s: %s", s.Signal, msg)
		return "", false
	}
	addr, has := s.Cols["address"]
	if n, err := strconv.Atoi(fmt.Sprint(addr)); !has || err != nil || n < 0 || n > 65535 {
		r.add(s.Line, "IO003", "signal %s needs address: (the 0-based register or coil number, 0..65535)", s.Signal)
		return "", false
	}
	if _, ok := s.Cols["rewrite"]; ok && (kind == iolist.DI || kind == iolist.AI) {
		r.add(s.Line, "IO003", "signal %s: rewrite: re-asserts a command, and %s %s is read", s.Signal, an(kind), kind)
		return "", false
	}
	derived, err := formatType(table, fmt.Sprint(valueOr(s.Cols["format"], "")))
	if err != nil {
		r.add(s.Line, "IO003", "signal %s: %v", s.Signal, err)
		return "", false
	}
	scaled := (s.Scale != nil && *s.Scale != 1 && *s.Scale != 0) || (s.Offset != nil && *s.Offset != 0) || s.Range != nil
	if scaled && derived != "BOOL" && derived != "LREAL" {
		derived = "REAL"
	}
	if (kind == iolist.DI || kind == iolist.DO) != (derived == "BOOL") {
		r.add(s.Line, "IO003", "signal %s: %s %s, and %s (format %s) delivers %s", s.Signal, an(kind), kind, table, valueOr(s.Cols["format"], "bool"), derived)
		return "", false
	}
	if s.Type == "" {
		return derived, true
	}
	if fraction(derived) && !fraction(s.Type) {
		r.add(s.Line, "IO003", "signal %s: type %s, and %s (format %s, scaled or a float) delivers %s: a reading would lose its fraction", s.Signal, s.Type, table, valueOr(s.Cols["format"], "bool"), derived)
		return "", false
	}
	return s.Type, true
}

// fraction says an IEC type holds a fraction.
func fraction(t string) bool { return t == "REAL" || t == "LREAL" }

// formatType is the IEC type a Modbus format delivers unscaled, as
// modbus.TagBinding.IECType says (pinned by a !js test): the modbus
// package is not linked into the playground, so the tag half keeps its
// own table.
func formatType(table, format string) (string, error) {
	bitTable := table == "coil" || table == "discrete"
	if bitTable {
		if format == "" || format == "bool" {
			return "BOOL", nil
		}
		return "", fmt.Errorf("format %q does not fit table %s, which holds bits (bool, or no format)", format, table)
	}
	if n, ok := strings.CutPrefix(format, "bit:"); ok {
		if b, err := strconv.Atoi(n); err == nil && b >= 0 && b <= 15 {
			return "BOOL", nil
		}
		return "", fmt.Errorf("format %q: bit number must be 0..15", format)
	}
	switch format {
	case "int16":
		return "INT", nil
	case "uint16":
		return "UINT", nil
	case "int32":
		return "DINT", nil
	case "uint32":
		return "UDINT", nil
	case "float32":
		return "REAL", nil
	case "float64":
		return "LREAL", nil
	case "bool":
		return "BOOL", nil // the register is not zero
	case "":
		return "", fmt.Errorf("table %s needs format: (int16, uint16, int32, uint32, float32, float64, bool or bit:N)", table)
	}
	return "", fmt.Errorf("format %q is int16, uint16, int32, uint32, float32, float64, bool or bit:N", format)
}

// kindTable says what is wrong with a kind on a table, "" when it fits:
// an output is written, so it needs a writable table.
func kindTable(kind, table string) string {
	switch table {
	case "holding", "coil":
		return ""
	case "input", "discrete":
		if kind == iolist.DO || kind == iolist.AO {
			return fmt.Sprintf("%s %s is written, and table %s is read-only: outputs go to holding or coil", an(kind), kind, table)
		}
		return ""
	}
	return fmt.Sprintf("table %q is holding, input, coil or discrete", table)
}

func tablesFor(kind string) string {
	switch kind {
	case iolist.DI:
		return "discrete, coil, or a holding/input bit"
	case iolist.DO:
		return "coil, or a holding bit"
	case iolist.AO:
		return "holding"
	}
	return "input or holding"
}

func valueOr(v any, def string) any {
	if v == nil {
		return def
	}
	return v
}

// an is the article before word: "an" before a vowel (AI, AO,
// opcua-client), else "a" (DI, DO, modbus).
func an(word string) string {
	if word != "" && strings.ContainsRune("AEIOUaeiou", rune(word[0])) {
		return "an"
	}
	return "a"
}
