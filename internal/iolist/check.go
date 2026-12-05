package iolist

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Check holds the list to its own rules (design §1, §4, §5, §6): module
// ids, groups, the shape of each row, where its at: lands, kind and type
// against the channel, two rows on one channel, the scaling forms, fail:
// values and allow:. It resolves each row's at: (Signal.Module, Channel,
// Elsewhere) as it goes; what only the manifest can say (the plant, the
// tags, the drivers, a row bound elsewhere) is left to it.
func (f *File) Check() []Problem {
	c := &checker{f: f}
	ids := map[string]int{}
	for i := range f.Modules {
		m := &f.Modules[i]
		c.module(m)
		if m.ID == "" {
			continue
		}
		key := strings.ToLower(m.ID)
		if prev, dup := ids[key]; dup {
			c.add(m.Line, "", "module %s is declared twice (line %d and line %d): a module id names one piece of hardware", m.ID, f.Modules[prev].Line, m.Line)
			continue
		}
		ids[key] = i
	}
	used := map[string]*Signal{} // module.kind.channel -> the row on it
	signals := map[string]*Signal{}
	for i := range f.Signals {
		s := &f.Signals[i]
		if s.Signal != "" {
			key := strings.ToLower(s.Signal)
			if prev, dup := signals[key]; dup {
				c.add(s.Line, "", "signal %s is listed twice (line %d and line %d): a signal is one row", s.Signal, prev.Line, s.Line)
				continue
			}
			signals[key] = s
		}
		c.signal(s, ids)
		if s.Module < 0 || s.Channel < 0 {
			continue
		}
		key := fmt.Sprintf("%d.%s.%d", s.Module, f.EffectiveKind(s), s.Channel)
		if prev, dup := used[key]; dup {
			c.add(s.Line, "IO004", "%s: channel %s is already %s (line %d): one channel, one signal", c.name(s), s.At, c.name(prev), prev.Line)
			continue
		}
		used[key] = s
	}
	return c.probs
}

type checker struct {
	f     *File
	probs []Problem
}

func (c *checker) add(line int, id, format string, a ...any) {
	c.probs = append(c.probs, Problem{File: c.f.Name, Line: line, ID: id, Msg: fmt.Sprintf(format, a...)})
}

func (c *checker) name(s *Signal) string {
	if s.Signal != "" {
		return "signal " + s.Signal
	}
	return "spare " + s.At
}

func (c *checker) module(m *Module) {
	where := "module " + m.ID
	switch {
	case m.ID == "":
		c.add(m.Line, "", "a module needs id:")
		where = fmt.Sprintf("module at line %d", m.Line)
	case !identRe.MatchString(m.ID):
		c.add(m.Line, "", "module %q: an id is a letter, then letters, digits and underscores", m.ID)
	}
	if m.Rack() {
		c.rackCard(m, where)
		return
	}
	if m.Driver == "" {
		c.add(m.Line, "", "%s needs driver: (a drivers: entry by name, or a driver type such as modbus)", where)
	}
	for _, g := range m.Groups {
		gw := where + " group " + g.Kind
		if g.Channels < 1 {
			c.add(g.Line, "", "%s needs channels: (how many channels it has, 1 or more)", gw)
		}
		if g.First < 0 {
			c.add(g.Line, "", "%s: first %d is the number of the first channel as printed, 0 or more", gw, g.First)
		}
		if g.Base < 0 {
			c.add(g.Line, "", "%s: base %d is the address of the first channel, 0 or more", gw, g.Base)
		}
		if g.Raw != nil {
			if g.Kind == DI || g.Kind == DO {
				c.add(g.Line, "IO006", "%s: raw: scales an analog channel, and %s is not one", gw, g.Kind)
			} else if g.Raw.Lo == g.Raw.Hi {
				c.add(g.Line, "IO006", "%s: raw [%g, %g] is no range", gw, g.Raw.Lo, g.Raw.Hi)
			}
		}
	}
}

func (c *checker) signal(s *Signal, ids map[string]int) {
	who := c.name(s)
	if s.Spare {
		for _, k := range s.keys {
			if !contains(spareKeys, k) {
				c.add(s.Line, "", "%s: a spare has only at, desc and doc, and %s is given: a spare has no signal, tag or address", who, k)
			}
		}
	} else {
		eq, name, ok := strings.Cut(s.Signal, ".")
		switch {
		case s.Signal == "":
			c.add(s.Line, "", "a row at line %d needs signal: (<equipment>.<name>), or spare: true", s.Line)
		case !ok || !identRe.MatchString(eq) || !identRe.MatchString(name):
			c.add(s.Line, "", "%s: a signal is <equipment>.<name>, each a letter, then letters, digits and underscores", who)
		}
	}
	// A tag is an identifier; on a row bound elsewhere it may be the
	// member path a program reads (P101.Speed, §2), known once at: is.
	defer func() {
		if s.Tag == "" || identRe.MatchString(s.Tag) || (s.Elsewhere && memberPath(s.Tag)) {
			return
		}
		c.add(s.Line, "", "%s: tag %q is a letter, then letters, digits and underscores", who, s.Tag)
	}()
	if s.At == "" {
		c.add(s.Line, "IO002", "%s needs at: (MODULE.CH, a networked MODULE, or a device's point)", who)
		return
	}
	modName, ch, hasCh := strings.Cut(s.At, ".")
	mi, isModule := ids[strings.ToLower(modName)]
	if !isModule {
		if !hasCh {
			c.add(s.Line, "IO002", "%s: at: %s names no module%s", who, s.At, c.nearModule(modName))
			return
		}
		// X.POINT: a devices: row or a wiring instance; the manifest says
		// which, and holds the row to the member (§3.3).
		s.Elsewhere = true
		if s.Spare {
			c.add(s.Line, "IO002", "%s: a spare is a module's channel, and %s names no module%s", who, modName, c.nearModule(modName))
			return
		}
		c.elsewhere(s)
		return
	}
	s.Module = mi
	m := &c.f.Modules[mi]
	if m.Rack() {
		c.rackRow(s, m, ch, hasCh)
		return
	}
	if m.Networked() {
		if hasCh {
			c.add(s.Line, "IO002", "%s: %s is a networked device, with no channels: write at: %s and give the address on the row", who, m.ID, m.ID)
			return
		}
		if s.Spare {
			c.add(s.Line, "IO002", "%s: %s is a networked device, which has no channels to leave spare", who, m.ID)
			return
		}
		if s.Kind == "" {
			c.add(s.Line, "IO003", "%s: a row on a networked device needs kind: (DI, DO, AI or AO): it cannot come from a channel", who)
		}
		c.typeFits(s, s.Kind)
		c.scaling(s, s.Kind, nil)
		c.fail(s, s.Kind)
		c.allow(s)
		return
	}
	if !hasCh {
		c.add(s.Line, "IO002", "%s: at: %s needs a channel (%s)", who, m.ID, channelsOf(m))
		return
	}
	k, n, ok := parseChannel(ch)
	g := m.Group(k)
	switch {
	case !ok:
		c.add(s.Line, "IO002", "%s: at: %s: %q is not a channel (%s)", who, s.At, ch, channelsOf(m))
		return
	case g == nil:
		c.add(s.Line, "IO002", "%s: at: %s: %s has no %s group (%s)", who, s.At, m.ID, k, channelsOf(m))
		return
	case g.Channels >= 1 && (n < g.First || n >= g.First+g.Channels):
		c.add(s.Line, "IO002", "%s: at: %s: %s's %s channels are %s", who, s.At, m.ID, k, span(g))
		return
	}
	s.Channel = n
	if len(s.Cols) > 0 {
		cols := make([]string, 0, len(s.Cols))
		for col := range s.Cols {
			cols = append(cols, col)
		}
		sort.Strings(cols)
		c.add(s.Line, "", "%s: %s on a channel row: a channel's address comes from its group (give the columns on %s's %s group)", who, strings.Join(cols, ", "), m.ID, k)
	}
	if s.Kind != "" && s.Kind != g.Kind {
		c.add(s.Line, "IO003", "%s: kind %s, and channel %s is %s", who, s.Kind, s.At, g.Kind)
	}
	if s.Spare {
		return
	}
	c.typeFits(s, g.Kind)
	c.scaling(s, g.Kind, g)
	c.fail(s, g.Kind)
	c.allow(s)
}

// rackCard holds a vendor rack card (§1.1, §3.4, §7) to its own keys: one
// kind, a channel count and the alias of channel {ch}, with no driver: no
// driver binds it, the target's writer aliases each row's tag.
func (c *checker) rackCard(m *Module, where string) {
	if m.Driver != "" {
		c.add(m.Line, "IO008", "%s: driver: %s, and a rack card (alias:) is bound by no driver: the target's writer aliases each row's tag to the card's channel. Remove driver:, or the rack keys (%s)", where, m.Driver, strings.Join(sorted(m.rack), ", "))
	}
	if len(m.Groups) > 0 {
		c.add(m.Line, "", "%s: groups: and the rack keys (%s) on one module: a rack card is one kind of channel (kind:, channels:), and groups: are a remote-I/O rack's on a driver", where, strings.Join(sorted(m.rack), ", "))
	}
	if len(m.Keys) > 0 {
		keys := make([]string, 0, len(m.Keys))
		for k := range m.Keys {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		c.add(m.Line, "IO008", "%s: %s on a rack card: a card in a controller's rack has no connection keys", where, strings.Join(keys, ", "))
	}
	if m.Kind == "" {
		c.add(m.Line, "", "%s: a rack card needs kind: (DI, DO, AI or AO), the kind of its channels", where)
	}
	if m.Channels < 1 {
		c.add(m.Line, "", "%s: a rack card needs channels: (how many channels it has, 1 or more)", where)
	}
	if m.Slot < -1 || (m.Slot == -1 && contains(m.rack, "slot")) {
		c.add(m.Line, "", "%s: slot %d is the card's slot in its chassis, 0 or more", where, m.Slot)
	}
	switch {
	case m.Alias == "":
		c.add(m.Line, "", "%s: a rack card needs alias: (the vendor address of channel {ch}, such as Local:%s:I.Data.{ch})", where, slotOr(m, "3"))
	case !strings.Contains(m.Alias, "{ch}"):
		c.add(m.Line, "IO003", "%s: alias %s has no {ch}: every channel would alias one address. Write {ch} where the channel number goes (Local:%s:I.Data.{ch}, Local:%s:I.Ch{ch}Data)", where, m.Alias, slotOr(m, "3"), slotOr(m, "5"))
	default:
		_, slot, ok := RackSlot(m.Alias)
		switch {
		case !ok:
			c.add(m.Line, "IO003", "%s: alias %s names no module's point: a rack card's alias is <chassis>:<slot>:<point> (Local:%s:I.Data.{ch}) or <module>:<point>", where, m.Alias, slotOr(m, "3"))
		case m.Slot >= 0 && slot != "" && slot != strconv.Itoa(m.Slot):
			c.add(m.Line, "IO003", "%s: slot %d, and alias %s is a point of slot %s: give them one slot", where, m.Slot, m.Alias, slot)
		case m.Slot >= 0 && slot == "":
			c.add(m.Line, "IO003", "%s: slot %d, and alias %s names a module, not a slot (<chassis>:<slot>:<point>): give the slot in the alias, or remove slot:", where, m.Slot, m.Alias)
		case m.Kind != "" && !strings.EqualFold(RackImage(m.Alias), imageOf(m.Kind)):
			c.add(m.Line, "IO003", "%s: %s %s card, and alias %s addresses the %s: an input card's channels are its input image (:I), an output card's its output image (:O). Write %s", where, an(m.Kind), m.Kind, m.Alias, imageName(RackImage(m.Alias)), fixImage(m.Alias, imageOf(m.Kind)))
		}
	}
}

// imageOf is the module image a kind's channels are in: I for an input,
// O for an output.
func imageOf(kind string) string {
	if kind == DO || kind == AO {
		return "O"
	}
	return "I"
}

func imageName(img string) string {
	switch strings.ToUpper(img) {
	case "I":
		return "input image (:I)"
	case "O":
		return "output image (:O)"
	case "C":
		return "configuration (:C)"
	}
	return fmt.Sprintf("image %q", img)
}

// fixImage is alias with its image replaced by img.
func fixImage(alias, img string) string {
	base := alias
	if i := strings.IndexAny(base, ".["); i >= 0 {
		base = base[:i]
	}
	j := strings.LastIndex(base, ":")
	if j < 0 {
		return alias
	}
	return alias[:j+1] + img + alias[len(base):]
}

func slotOr(m *Module, def string) string {
	if m.Slot >= 0 {
		return strconv.Itoa(m.Slot)
	}
	return def
}

// rackRow holds a row on a rack card: at: CARD.N with N its channel from
// 0, the card's kind, and no scaling of its own: the card's module
// configuration scales an analog channel, so range: alone is recorded as
// the engineering range.
func (c *checker) rackRow(s *Signal, m *Module, ch string, hasCh bool) {
	who := c.name(s)
	if !hasCh {
		c.add(s.Line, "IO002", "%s: at: %s needs a channel (%s.0 to %s.%d)", who, m.ID, m.ID, m.ID, max(m.Channels-1, 0))
		return
	}
	n, err := strconv.Atoi(ch)
	switch {
	case err != nil || nonDecimalRe.MatchString(ch) || strings.ContainsAny(ch, "+-"):
		hint := ""
		if k, kn, ok := parseChannel(ch); ok && k == m.Kind {
			hint = fmt.Sprintf(": a rack card's channels are numbers, write %s.%d", m.ID, kn)
		}
		c.add(s.Line, "IO002", "%s: at: %s: %q is not one of %s's channels (0 to %d)%s", who, s.At, ch, m.ID, max(m.Channels-1, 0), hint)
		return
	case m.Channels >= 1 && n >= m.Channels:
		c.add(s.Line, "IO002", "%s: at: %s: %s has %d channels, 0 to %d", who, s.At, m.ID, m.Channels, m.Channels-1)
		return
	}
	s.Channel = n
	if len(s.Cols) > 0 {
		cols := make([]string, 0, len(s.Cols))
		for col := range s.Cols {
			cols = append(cols, col)
		}
		sort.Strings(cols)
		c.add(s.Line, "", "%s: %s on a rack card's row: the card's alias is its address", who, strings.Join(cols, ", "))
	}
	if m.Kind == "" {
		return // reported with the card
	}
	if s.Kind != "" && s.Kind != m.Kind {
		c.add(s.Line, "IO003", "%s: kind %s, and %s is a %s card", who, s.Kind, m.ID, m.Kind)
	}
	if s.Spare {
		return
	}
	c.typeFits(s, m.Kind)
	switch {
	case (m.Kind == DI || m.Kind == DO) && (s.Range != nil || s.Raw != nil || s.Scale != nil || s.Offset != nil):
		c.add(s.Line, "IO006", "%s: range, raw, scale and offset scale an analog value, and %s %s is a bit", who, an(m.Kind), m.Kind)
	case s.Raw != nil || s.Scale != nil || s.Offset != nil:
		c.add(s.Line, "IO006", "%s: raw, scale and offset scale a raw count, and %s's channels are scaled by the card's module configuration (its properties in the vendor's tool): give range: alone, as the engineering range, or nothing", who, m.ID)
	case s.Range != nil && s.Range.Lo == s.Range.Hi:
		c.add(s.Line, "IO006", "%s: range [%g, %g] is no range", who, s.Range.Lo, s.Range.Hi)
	}
	c.fail(s, m.Kind)
	c.allow(s)
}

// memberPath says p is identifiers joined by dots.
func memberPath(p string) bool {
	for _, part := range strings.Split(p, ".") {
		if !identRe.MatchString(part) {
			return false
		}
	}
	return true
}

// signalTypes are the IEC elementary types a field signal may be.
var signalTypes = []string{"BOOL", "SINT", "INT", "DINT", "LINT", "USINT", "UINT", "UDINT", "ULINT", "REAL", "LREAL", "BYTE", "WORD", "DWORD", "LWORD"}

// typeFits holds a given type to the kind: a discrete is BOOL, an analog
// is not. The manifest holds it to the IEC types when it declares the tag.
func (c *checker) typeFits(s *Signal, kind string) {
	if s.Type == "" {
		return
	}
	if !contains(signalTypes, s.Type) {
		c.add(s.Line, "IO003", "%s: type %s is not an IEC elementary type a signal can have (%s)", c.name(s), s.Type, strings.Join(signalTypes, ", "))
		return
	}
	if kind == "" {
		return
	}
	switch {
	case (kind == DI || kind == DO) && s.Type != "BOOL":
		c.add(s.Line, "IO003", "%s: type %s, and %s %s is BOOL", c.name(s), s.Type, an(kind), kind)
	case (kind == AI || kind == AO) && s.Type == "BOOL":
		c.add(s.Line, "IO003", "%s: type BOOL, and %s %s is a number (read one bit of a register as a DI with format bit:N)", c.name(s), an(kind), kind)
	}
}

// scaling holds a row to one scaling form (§4): range with a raw range, or
// scale/offset. Whether no form at all is right depends on the driver
// (one that delivers engineering units needs none), so iobind says.
func (c *checker) scaling(s *Signal, kind string, g *Group) {
	who := c.name(s)
	hasRange := s.Range != nil || s.Raw != nil
	hasScale := s.Scale != nil || s.Offset != nil
	if kind == DI || kind == DO {
		if hasRange || hasScale {
			c.add(s.Line, "IO006", "%s: range, raw, scale and offset scale an analog value, and %s %s is a bit", who, an(kind), kind)
		}
		return
	}
	if hasRange && hasScale {
		c.add(s.Line, "IO006", "%s: give one scaling form, range with raw or scale/offset, not both", who)
		return
	}
	if s.Scale != nil && *s.Scale == 0 {
		c.add(s.Line, "IO006", "%s: scale 0 would read every value as offset; a driver takes 0 as 1, so give the scale itself (1 for none)", who)
		return
	}
	if s.Raw != nil && s.Range == nil {
		c.add(s.Line, "IO006", "%s: raw: needs range: (the engineering range it maps to)", who)
		return
	}
	if s.Range != nil {
		raw := s.Raw
		if raw == nil && g != nil {
			raw = g.Raw
		}
		switch {
		case raw == nil:
			c.add(s.Line, "IO006", "%s: range: needs a raw range, on the row or its group (raw: [0, 10000]), or give scale/offset instead", who)
		case raw.Lo == raw.Hi:
			c.add(s.Line, "IO006", "%s: raw [%g, %g] is no range", who, raw.Lo, raw.Hi)
		case s.Range.Lo == s.Range.Hi:
			c.add(s.Line, "IO006", "%s: range [%g, %g] is no range", who, s.Range.Lo, s.Range.Hi)
		}
	}
}

// elsewhere holds a row bound elsewhere (§3.3) to what the list alone can
// say. What binds it keeps its own address and scaling, so the row gives
// neither; range: alone is kept as the engineering range (checkout's
// expected readings). Its kind may come from the member, so the manifest
// checks fail: against the kind it derives (FailFits).
func (c *checker) elsewhere(s *Signal) {
	who := c.name(s)
	if len(s.Cols) > 0 {
		cols := make([]string, 0, len(s.Cols))
		for col := range s.Cols {
			cols = append(cols, col)
		}
		sort.Strings(cols)
		c.add(s.Line, "", "%s: %s on a row bound elsewhere: %s binds the point with its own address, so the row gives none", who, strings.Join(cols, ", "), s.At)
	}
	c.typeFits(s, s.Kind)
	switch {
	case s.Raw != nil || s.Scale != nil || s.Offset != nil:
		c.add(s.Line, "IO006", "%s: raw, scale and offset scale a raw value, and %s is scaled by what binds it (its devices: row or wiring): give range: alone, as the engineering range, or nothing", who, s.At)
	case s.Range != nil && (s.Kind == DI || s.Kind == DO):
		c.add(s.Line, "IO006", "%s: range: is an analog value's, and %s %s is a bit", who, an(s.Kind), s.Kind)
	case s.Range != nil && s.Range.Lo == s.Range.Hi:
		c.add(s.Line, "IO006", "%s: range [%g, %g] is no range", who, s.Range.Lo, s.Range.Hi)
	}
	c.fail(s, s.Kind)
	c.allow(s)
}

// fail holds a fail: value to its kind (§5). Whether it is enforced is
// the driver's to say.
func (c *checker) fail(s *Signal, kind string) {
	if msg := FailFits(s, kind); msg != "" {
		c.add(s.Line, "IO003", "%s: %s", c.name(s), msg)
	}
}

// FailFits says what is wrong with a row's fail: for kind, "" when nothing
// is (or the row has no fail:, or the kind is not known yet).
func FailFits(s *Signal, kind string) string {
	if s.Fail == nil || kind == "" {
		return ""
	}
	str, isStr := s.Fail.(string)
	_, isBool := s.Fail.(bool)
	isNum := false
	switch s.Fail.(type) {
	case int, int64, uint64, float64:
		isNum = true
	}
	switch kind {
	case DO:
		if !isStr || (str != "off" && str != "on" && str != "hold") {
			return "fail: on a DO is off, on or hold"
		}
	case AO:
		if !(isNum || (isStr && str == "hold")) {
			return "fail: on an AO is hold or a value"
		}
	case DI:
		if !isBool {
			return "fail: on a DI is the value the program should see, true or false"
		}
	case AI:
		if !isNum {
			return "fail: on an AI is the value the program should see, a number"
		}
	}
	return ""
}

func (c *checker) allow(s *Signal) {
	ids := make([]string, 0, len(s.Allow))
	for id := range s.Allow {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		switch {
		case !contains(Warnings, id) && strings.HasPrefix(id, "IO"):
			c.add(s.Line, "", "%s: allow: %s: only a warning is silenced (%s), and errors never are", c.name(s), id, strings.Join(Warnings, ", "))
		case !contains(Warnings, id):
			c.add(s.Line, "", "%s: allow: %s is not an I/O list warning (%s)", c.name(s), id, strings.Join(Warnings, ", "))
		case s.Allow[id] == "":
			c.add(s.Line, "", "%s: allow: %s needs a reason: say why the warning does not apply", c.name(s), id)
		}
	}
}

func (c *checker) nearModule(name string) string {
	ids := make([]string, 0, len(c.f.Modules))
	for _, m := range c.f.Modules {
		ids = append(ids, m.ID)
	}
	return nearest(name, ids)
}

func channelsOf(m *Module) string {
	var parts []string
	for _, g := range m.Groups {
		parts = append(parts, span(&g))
	}
	return strings.Join(parts, ", ")
}

func span(g *Group) string {
	if g.Channels < 1 {
		return g.Kind + "?"
	}
	return fmt.Sprintf("%s%d..%s%d", g.Kind, g.First, g.Kind, g.First+g.Channels-1)
}

// an is the article before a kind: "an" before AI and AO, "a" before DI
// and DO.
func an(kind string) string {
	if strings.HasPrefix(kind, "A") {
		return "an"
	}
	return "a"
}
