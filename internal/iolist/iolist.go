// Package iolist is the I/O list (#1706, docs/design/io-list.md): io.yaml,
// one row per field signal, saying what it is and where it lands, and the
// modules those rows are wired to.
//
// A published language like internal/plant: it reads and checks its own file
// and knows no plant, tag, device or driver. A row's equipment, its tag and
// its module's driver are resolved by the manifest (internal/project), and
// what a row becomes (a tag, a driver binding) is derived by iobind. The
// driver columns a module, group or row may carry are handed in (Vocab), so
// an invented column is refused here without this package knowing a driver.
package iolist

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// The signal kinds.
const (
	DI = "DI"
	DO = "DO"
	AI = "AI"
	AO = "AO"
)

// Kinds are the signal kinds, in the order a module's groups are listed.
var Kinds = []string{DI, DO, AI, AO}

// File is an io.yaml.
type File struct {
	// Name is the file's path in the project, for positions.
	Name    string
	Modules []Module
	Signals []Signal
}

// Module is what a row is wired to: a remote-I/O rack with channel groups,
// or a networked device (no groups), whose rows give their own address.
type Module struct {
	// ID names the hardware; it is also its driver source's id.
	ID string
	// Driver is a drivers: entry by name, or a driver type.
	Driver string
	Desc   string
	Doc    string
	// Keys are the driver's connection keys (endpoint, unit-id, …), as
	// given: the driver's binder reads them.
	Keys map[string]any
	// Groups are the channel groups, one per kind at most, in Kinds order.
	Groups []Group
	// A vendor rack card (§3.4, §7): one kind of channel, numbered from 0,
	// and the vendor address of channel {ch}. No driver binds it: the
	// target's writer writes each row's tag as an alias of that address.
	// Part names the card (free text until a catalog checks it); Slot is
	// its slot, -1 when not given.
	Part, Kind, Alias string
	Slot, Channels    int
	// rack names the rack-card keys given, so a card given half is
	// reported as one, not as a networked device.
	rack []string
	Line int
}

// Rack says the module is a vendor rack card: it was given part, slot,
// kind, channels or alias.
func (m *Module) Rack() bool { return len(m.rack) > 0 }

// Networked says the module is a networked device: its rows carry their
// own address columns.
func (m *Module) Networked() bool { return len(m.Groups) == 0 && !m.Rack() }

// AliasOf is a rack card's vendor address of channel ch: its alias with
// {ch} filled in (§7).
func (m *Module) AliasOf(ch int) string {
	return strings.ReplaceAll(m.Alias, "{ch}", strconv.Itoa(ch))
}

// Group finds the module's group of kind k.
func (m *Module) Group(k string) *Group {
	for i := range m.Groups {
		if m.Groups[i].Kind == k {
			return &m.Groups[i]
		}
	}
	return nil
}

// Group is a module's channels of one kind.
type Group struct {
	Kind string
	// Channels is the count; First the number of the first channel as
	// printed on the module; Base the address of the first channel.
	Channels, First, Base int
	// Raw is the group's raw range at the channel (AI/AO), nil when none.
	Raw *Range
	// Cols are the driver's own address columns (table, format, …).
	Cols map[string]any
	Line int
}

// Range is a [lo, hi] pair.
type Range struct{ Lo, Hi float64 }

// Signal is one row.
type Signal struct {
	// Signal is <equipment>.<name>; "" on a spare.
	Signal string
	// At is MODULE.CH, MODULE, or X.POINT (a row bound elsewhere).
	At         string
	Tag        string
	Kind       string
	Type       string
	Range, Raw *Range
	Unit       string
	Scale      *float64
	Offset     *float64
	Init       any
	Fail       any
	Monitor    bool
	Instrument string
	Desc       string
	Doc        string
	Unverified bool
	Spare      bool
	// Allow silences one warning on this row: ID -> reason.
	Allow map[string]string
	// Cols are the driver's own address columns on a networked row.
	Cols map[string]any
	Line int

	// Resolved by Check:
	// Module is the index of the module At names, -1 when it names none
	// (a row bound elsewhere, or a mistake the manifest reports).
	Module int
	// Channel is the channel number on a grouped module, -1 on a
	// networked device.
	Channel int
	// Elsewhere: At's first part names no module, so the manifest
	// resolves it (a devices: row or a wiring instance).
	Elsewhere bool

	keys []string // the keys given, for the spare rule
}

// Equipment is the signal's equipment id (before the first dot).
func (s *Signal) Equipment() string {
	eq, _, _ := strings.Cut(s.Signal, ".")
	return eq
}

// Name is the signal's name within its equipment (after the first dot).
func (s *Signal) Name() string {
	_, n, _ := strings.Cut(s.Signal, ".")
	return n
}

// EffectiveKind is the row's kind: the channel's on a channel row (its
// group's, or its rack card's), else the given kind.
func (f *File) EffectiveKind(s *Signal) string {
	if s.Module >= 0 && s.Channel >= 0 {
		if m := &f.Modules[s.Module]; m.Rack() {
			return m.Kind
		}
		if g := f.channelGroup(s); g != nil {
			return g.Kind
		}
	}
	return s.Kind
}

// RackRow says row s is a channel of a vendor rack card (§3.4).
func (f *File) RackRow(s *Signal) bool {
	return s.Module >= 0 && s.Channel >= 0 && f.Modules[s.Module].Rack()
}

// ChannelGroup is the group a channel row lands on, nil on any other row.
func (f *File) ChannelGroup(s *Signal) *Group { return f.channelGroup(s) }

func (f *File) channelGroup(s *Signal) *Group {
	if s.Module < 0 || s.Channel < 0 {
		return nil
	}
	m := &f.Modules[s.Module]
	_, ch, _ := strings.Cut(s.At, ".")
	k, _, ok := parseChannel(ch)
	if !ok {
		return nil
	}
	return m.Group(k)
}

// Vocab is the driver columns a list may carry beside its own keys: the
// connection keys of a module, the address columns of a group and of a
// networked row. iobind hands the union over the drivers it binds.
type Vocab struct {
	Module, Group, Row []string
}

// Problem is one thing wrong, with where and, for a rule of the design's
// table (§6), its ID.
type Problem struct {
	File string
	Line int
	ID   string
	Msg  string
}

func (p Problem) Error() string {
	var b strings.Builder
	if p.File != "" {
		b.WriteString(p.File)
		if p.Line > 0 {
			fmt.Fprintf(&b, ":%d", p.Line)
		}
		b.WriteString(": ")
	}
	if p.ID != "" {
		b.WriteString(p.ID)
		b.WriteString(": ")
	}
	b.WriteString(p.Msg)
	return b.String()
}

// Err joins problems into one error, or nil.
func Err(ps []Problem) error {
	if len(ps) == 0 {
		return nil
	}
	errs := make([]error, len(ps))
	for i, p := range ps {
		errs[i] = p
	}
	return errors.Join(errs...)
}

// The list's own keys.
var (
	fileKeys   = []string{"modules", "signals"}
	moduleKeys = []string{"id", "driver", "desc", "doc", "groups"}
	rackKeys   = []string{"part", "slot", "kind", "channels", "alias"}
	groupKeys  = []string{"channels", "first", "base", "raw"}
	signalKeys = []string{"signal", "at", "tag", "kind", "type", "range", "unit", "raw", "scale", "offset",
		"init", "fail", "monitor", "instrument", "desc", "doc", "unverified", "spare", "allow"}
	spareKeys = []string{"at", "desc", "doc", "spare"}
)

// Keys are the list's own keys by where they go (file, module, rack, group,
// signal, spare), copied, for the editor's schema test.
func Keys() map[string][]string {
	out := map[string][]string{}
	for k, v := range map[string][]string{"file": fileKeys, "module": moduleKeys, "rack": rackKeys, "group": groupKeys, "signal": signalKeys, "spare": spareKeys} {
		out[k] = append([]string(nil), v...)
	}
	return out
}

// Rule is one of the list's rule IDs (design §6).
type Rule struct {
	ID string
	// Warning: a row's allow: may silence it, with a reason. Every other ID
	// is an error, and an error is never silenced.
	Warning bool
	// Disable: check.disable may switch it off project-wide. IO020 may
	// not: it is silenced on its row, saying where the fail state is
	// enforced (§5).
	Disable bool
	Rule    string
}

// Rules are the I/O list's rule IDs: the one table naut check's pinned ID
// list, allow:, check.disable and the editor's schema read.
var Rules = []Rule{
	{ID: "IO001", Rule: "the signal's equipment is not a plant id, or no plant: is named"},
	{ID: "IO002", Rule: "at: names no module, channel, device point or wiring member"},
	{ID: "IO003", Rule: "kind, type, fail: or a number does not fit the channel, the card, the member or decimal"},
	{ID: "IO004", Rule: "two rows on one channel, member or written register"},
	{ID: "IO005", Rule: "a tag declared twice"},
	{ID: "IO006", Rule: "an analog's scaling forms: none where one is needed, two, or one where the card or the binder scales"},
	{ID: "IO007", Rule: "a row bound elsewhere whose tag: is not the member's"},
	{ID: "IO008", Rule: "a module key, id or driver: that does not fit"},
	{ID: "IO009", Rule: "bindings off in a field build or on a Logix build with rack rows; a bound rack row with no target.logix"},
	{ID: "IO010", Warning: true, Disable: true, Rule: "a hardwired input nothing references"},
	{ID: "IO012", Warning: true, Disable: true, Rule: "an unverified row"},
	{ID: "IO020", Warning: true, Rule: "fail: recorded, not enforced"},
	{ID: "IO021", Rule: "fail: contradicted by the driver"},
}

// Warnings are the warning IDs a row's allow: may silence (§6), from
// Rules. Every other IO ID is an error, and an error is never silenced.
var Warnings = ruleIDs(func(r Rule) bool { return r.Warning })

// Disableable are the warning IDs check.disable may switch off, from Rules.
var Disableable = ruleIDs(func(r Rule) bool { return r.Disable })

func ruleIDs(keep func(Rule) bool) []string {
	var out []string
	for _, r := range Rules {
		if keep(r) {
			out = append(out, r.ID)
		}
	}
	return out
}

// Decode reads an io.yaml. Every problem of the file's shape (an unknown
// key, a value of the wrong kind) is reported, with its line, as one error;
// Check then holds the rows to the list's own rules.
func Decode(name string, raw []byte, v Vocab) (*File, error) {
	f := &File{Name: name}
	d := &decoder{file: name, v: v}
	var root yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&root); err != nil {
		if errors.Is(err, io.EOF) {
			return f, nil
		}
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	doc := &root
	if doc.Kind == yaml.DocumentNode && len(doc.Content) > 0 {
		doc = doc.Content[0]
	}
	if doc.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s:%d: an I/O list is a mapping with modules: and signals:", name, doc.Line)
	}
	d.mapping(doc, "the file", fileKeys, nil, func(k string, n *yaml.Node) {
		if n.Kind != yaml.SequenceNode {
			if !(n.Kind == yaml.ScalarNode && n.Tag == "!!null") {
				d.add(n.Line, "", "%s: is a list", k)
			}
			return
		}
		for _, item := range n.Content {
			switch k {
			case "modules":
				f.Modules = append(f.Modules, d.module(item))
			case "signals":
				f.Signals = append(f.Signals, d.signal(item))
			}
		}
	})
	if err := Err(d.probs); err != nil {
		return nil, err
	}
	return f, nil
}

type decoder struct {
	file  string
	v     Vocab
	probs []Problem
}

func (d *decoder) add(line int, id, format string, a ...any) {
	d.probs = append(d.probs, Problem{File: d.file, Line: line, ID: id, Msg: fmt.Sprintf(format, a...)})
}

// mapping walks a mapping node: each own key goes to on, each driver
// column to cols, and anything else is an unknown key with a did-you-mean.
func (d *decoder) mapping(n *yaml.Node, where string, own, cols []string, on func(k string, v *yaml.Node)) map[string]any {
	if n.Kind != yaml.MappingNode {
		d.add(n.Line, "", "%s is a mapping of keys", where)
		return nil
	}
	var out map[string]any
	seen := map[string]bool{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		kn, vn := n.Content[i], n.Content[i+1]
		k := kn.Value
		if seen[k] {
			d.add(kn.Line, "", "%s: %s is given twice", where, k)
			continue
		}
		seen[k] = true
		switch {
		case contains(own, k):
			on(k, vn)
		case contains(cols, k):
			if !d.decimal(vn, where, k) {
				continue
			}
			var v any
			if err := vn.Decode(&v); err != nil {
				d.add(vn.Line, "", "%s: %s: %v", where, k, err)
				continue
			}
			if out == nil {
				out = map[string]any{}
			}
			out[k] = v
		default:
			all := append(append([]string(nil), own...), cols...)
			d.add(kn.Line, "", "%s: unknown key %q%s (it takes %s)", where, k, nearest(k, all), strings.Join(sorted(all), ", "))
		}
	}
	return out
}

func (d *decoder) module(n *yaml.Node) Module {
	m := Module{Line: n.Line, Slot: -1}
	where := fmt.Sprintf("module at line %d", n.Line)
	if id := field(n, "id"); id != "" {
		where = "module " + id
	}
	own := append(append([]string(nil), moduleKeys...), rackKeys...)
	m.Keys = d.mapping(n, where, own, d.v.Module, func(k string, v *yaml.Node) {
		switch k {
		case "id":
			m.ID = d.str(v, where, k)
		case "driver":
			m.Driver = d.str(v, where, k)
		case "desc":
			m.Desc = d.str(v, where, k)
		case "doc":
			m.Doc = d.str(v, where, k)
		case "groups":
			m.Groups = d.groups(v, where)
		default: // a rack-card key
			m.rack = append(m.rack, k)
			switch k {
			case "part":
				m.Part = d.str(v, where, k)
			case "slot":
				m.Slot = d.int(v, where, k)
			case "kind":
				m.Kind = strings.ToUpper(d.str(v, where, k))
				if !contains(Kinds, m.Kind) {
					d.add(v.Line, "", "%s: kind %q is DI, DO, AI or AO", where, v.Value)
				}
			case "channels":
				m.Channels = d.int(v, where, k)
			case "alias":
				m.Alias = d.str(v, where, k)
			}
		}
	})
	return m
}

func (d *decoder) groups(n *yaml.Node, where string) []Group {
	if n.Kind != yaml.MappingNode {
		d.add(n.Line, "", "%s: groups: is a mapping of kind (DI, DO, AI, AO) to group", where)
		return nil
	}
	byKind := map[string]Group{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		kn, vn := n.Content[i], n.Content[i+1]
		k := strings.ToUpper(kn.Value)
		if !contains(Kinds, k) {
			d.add(kn.Line, "", "%s: group %q is not a kind (DI, DO, AI or AO)", where, kn.Value)
			continue
		}
		if _, dup := byKind[k]; dup {
			d.add(kn.Line, "", "%s: group %s is given twice", where, k)
			continue
		}
		g := Group{Kind: k, Line: kn.Line, Channels: -1}
		gw := where + " group " + k
		g.Cols = d.mapping(vn, gw, groupKeys, d.v.Group, func(key string, v *yaml.Node) {
			switch key {
			case "channels":
				g.Channels = d.int(v, gw, key)
			case "first":
				g.First = d.int(v, gw, key)
			case "base":
				g.Base = d.int(v, gw, key)
			case "raw":
				g.Raw = d.pair(v, gw, key)
			}
		})
		byKind[k] = g
	}
	var out []Group
	for _, k := range Kinds {
		if g, ok := byKind[k]; ok {
			out = append(out, g)
		}
	}
	return out
}

func (d *decoder) signal(n *yaml.Node) Signal {
	s := Signal{Line: n.Line, Module: -1, Channel: -1}
	where := fmt.Sprintf("row at line %d", n.Line)
	if sig := field(n, "signal"); sig != "" {
		where = "signal " + sig
	} else if at := field(n, "at"); at != "" {
		where = "row at " + at
	}
	s.Cols = d.mapping(n, where, signalKeys, d.v.Row, func(k string, v *yaml.Node) {
		s.keys = append(s.keys, k)
		switch k {
		case "signal":
			s.Signal = d.str(v, where, k)
		case "at":
			s.At = d.str(v, where, k)
		case "tag":
			s.Tag = d.str(v, where, k)
		case "kind":
			s.Kind = strings.ToUpper(d.str(v, where, k))
			if !contains(Kinds, s.Kind) {
				d.add(v.Line, "", "%s: kind %q is DI, DO, AI or AO", where, v.Value)
			}
		case "type":
			s.Type = strings.ToUpper(d.str(v, where, k))
		case "range":
			s.Range = d.pair(v, where, k)
		case "raw":
			s.Raw = d.pair(v, where, k)
		case "unit":
			s.Unit = d.str(v, where, k)
		case "scale":
			x := d.float(v, where, k)
			s.Scale = &x
		case "offset":
			x := d.float(v, where, k)
			s.Offset = &x
		case "init":
			s.Init = d.any(v, where, k)
		case "fail":
			s.Fail = d.any(v, where, k)
		case "monitor":
			s.Monitor = d.bool(v, where, k)
		case "instrument":
			s.Instrument = d.str(v, where, k)
		case "desc":
			s.Desc = d.str(v, where, k)
		case "doc":
			s.Doc = d.str(v, where, k)
		case "unverified":
			s.Unverified = d.bool(v, where, k)
		case "spare":
			s.Spare = d.bool(v, where, k)
		case "allow":
			s.Allow = d.allow(v, where)
		}
	})
	for k := range s.Cols {
		s.keys = append(s.keys, k)
	}
	sort.Strings(s.keys)
	return s
}

func (d *decoder) allow(n *yaml.Node, where string) map[string]string {
	if n.Kind != yaml.MappingNode {
		d.add(n.Line, "", "%s: allow: is a mapping of a warning ID to the reason it does not apply", where)
		return nil
	}
	out := map[string]string{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		// A reason is text: a null (IO020:, ~, null) or a list is no reason,
		// and Check refuses it as one, as it refuses "".
		reason := ""
		if v := n.Content[i+1]; v.Kind == yaml.ScalarNode && v.Tag != "!!null" {
			reason = strings.TrimSpace(v.Value)
		}
		out[strings.ToUpper(n.Content[i].Value)] = reason
	}
	return out
}

func (d *decoder) str(n *yaml.Node, where, k string) string {
	if n.Kind != yaml.ScalarNode || n.Tag == "!!null" {
		d.add(n.Line, "", "%s: %s is a single value", where, k)
		return ""
	}
	return strings.TrimSpace(n.Value)
}

// decimal refuses a number not written in decimal (§1): YAML reads 010 as
// octal 8 and 0x10 as 16, and an address or a unit id that is not what it
// looks like moves an output to another coil. A leading zero, a 0x, 0o or
// 0b prefix and an underscore are refused, in every numeric column alike.
func (d *decoder) decimal(n *yaml.Node, where, k string) bool {
	if n.Kind == yaml.ScalarNode && nonDecimalRe.MatchString(strings.TrimSpace(n.Value)) {
		d.add(n.Line, "IO003", "%s: %s %s is not written in decimal: give it with no leading zero, 0x, 0o, 0b or underscore (YAML would read 010 as 8)", where, k, n.Value)
		return false
	}
	return true
}

func (d *decoder) int(n *yaml.Node, where, k string) int {
	if !d.decimal(n, where, k) {
		return 0
	}
	if n.Kind == yaml.ScalarNode {
		if x, err := strconv.Atoi(strings.TrimSpace(n.Value)); err == nil {
			return x
		}
	}
	d.add(n.Line, "", "%s: %s %q is not a whole number", where, k, n.Value)
	return 0
}

func (d *decoder) float(n *yaml.Node, where, k string) float64 {
	if !d.decimal(n, where, k) {
		return 0
	}
	if n.Kind == yaml.ScalarNode && n.Tag != "!!bool" {
		if x, err := strconv.ParseFloat(strings.TrimSpace(n.Value), 64); err == nil {
			return x
		}
	}
	d.add(n.Line, "", "%s: %s %q is not a number", where, k, n.Value)
	return 0
}

func (d *decoder) bool(n *yaml.Node, where, k string) bool {
	if n.Kind == yaml.ScalarNode && n.Tag == "!!bool" {
		var b bool
		if n.Decode(&b) == nil {
			return b
		}
	}
	d.add(n.Line, "", "%s: %s %q is true or false", where, k, n.Value)
	return false
}

func (d *decoder) pair(n *yaml.Node, where, k string) *Range {
	if n.Kind == yaml.SequenceNode && len(n.Content) == 2 {
		var r [2]float64
		ok := true
		for i, c := range n.Content {
			if !d.decimal(c, where, k) {
				return nil
			}
			x, err := strconv.ParseFloat(strings.TrimSpace(c.Value), 64)
			if c.Kind != yaml.ScalarNode || c.Tag == "!!bool" || err != nil {
				ok = false
				break
			}
			r[i] = x
		}
		if ok {
			return &Range{Lo: r[0], Hi: r[1]}
		}
	}
	d.add(n.Line, "", "%s: %s is two numbers, [low, high]", where, k)
	return nil
}

func (d *decoder) any(n *yaml.Node, where, k string) any {
	var v any
	if n.Kind != yaml.ScalarNode || n.Decode(&v) != nil {
		d.add(n.Line, "", "%s: %s is a single value", where, k)
	}
	return v
}

// field is a mapping node's scalar value for key, "" when absent.
func field(n *yaml.Node, key string) string {
	if n.Kind != yaml.MappingNode {
		return ""
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key && n.Content[i+1].Kind == yaml.ScalarNode {
			return n.Content[i+1].Value
		}
	}
	return ""
}

var (
	identRe   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	channelRe = regexp.MustCompile(`^(?i)(DI|DO|AI|AO)([0-9]+)$`)
	// nonDecimalRe is a number YAML or Go would not read as the decimal it
	// looks like: 010, 0x10, 0o10, 0b10, 1_000.
	nonDecimalRe = regexp.MustCompile(`^[+-]?(0[0-9]|0[xXoObB]|[0-9]+_)`)
)

// RackSlot splits a rack card's alias into the module it names, as the
// Logix writer's RackPoint does (a cmd/naut test pins the two together;
// this package imports no writer): Local:3:I.Data.{ch} is slot "3" under
// Local, Remote1:2:O.Data.{ch} slot "2" under Remote1, Drive1:I.Ch{ch} the
// module Drive1 itself (slot ""). ok is false for an alias of a tag.
func RackSlot(alias string) (parent, slot string, ok bool) {
	base := alias
	if i := strings.IndexAny(base, ".["); i >= 0 {
		base = base[:i]
	}
	parts := strings.Split(base, ":")
	switch {
	case len(parts) == 3 && parts[0] != "" && parts[1] != "" && strings.Trim(parts[1], "0123456789") == "":
		return parts[0], parts[1], true
	case len(parts) == 2 && parts[0] != "" && !strings.EqualFold(parts[0], "Program"):
		return parts[0], "", true
	}
	return "", "", false
}

// RackImage is the module image a rack point's alias addresses: "I" in
// Local:3:I.Data.{ch} and Drive1:I.Ch{ch}, "O" in Local:4:O.Data.{ch};
// "" when the alias names no module's point.
func RackImage(alias string) string {
	if _, _, ok := RackSlot(alias); !ok {
		return ""
	}
	base := alias
	if i := strings.IndexAny(base, ".["); i >= 0 {
		base = base[:i]
	}
	return base[strings.LastIndex(base, ":")+1:]
}

// AliasKey is an alias target as Logix compares it: names are not case
// sensitive. Two tags with one key are two tags on one point.
func AliasKey(alias string) string { return strings.ToLower(strings.TrimSpace(alias)) }

// parseChannel reads a grouped module's channel, "AI0" or "di12".
func parseChannel(s string) (kind string, n int, ok bool) {
	m := channelRe.FindStringSubmatch(s)
	if m == nil {
		return "", 0, false
	}
	n, err := strconv.Atoi(m[2])
	if err != nil {
		return "", 0, false
	}
	return strings.ToUpper(m[1]), n, true
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

func sorted(s []string) []string {
	out := append([]string(nil), s...)
	sort.Strings(out)
	return out
}

// nearest is " (did you mean X?)" for the known key one or two edits from
// k, or "".
func nearest(k string, known []string) string {
	best, bestD := "", 3
	for _, c := range known {
		if dist := editDistance(strings.ToLower(k), strings.ToLower(c)); dist < bestD {
			best, bestD = c, dist
		}
	}
	if best == "" {
		return ""
	}
	return " (did you mean " + best + "?)"
}

// Nearest is nearest for the manifest's names (a member of a devices: row
// or a wiring instance).
func Nearest(k string, known []string) string { return nearest(k, known) }

func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}
