package deploy

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

// Code values on an online edit (#1696).
//
// A timer's or counter's literal preset and a MESSAGE tag's parameters
// are decided by the program, yet live only in tag data (writer.CodeValue),
// and an online edit never writes tag data (aoidata.go). So a change to
// one cannot go online, and the logic diff does not see it: the rung
// reads TON(d,?,?) or MSG(rd) either way. Before an online edit, the
// project's code values are compared with the controller's; a difference
// is a refusal that needs a download, never a silent success. It says
// which value, and both ways out: put the controller's value in the
// source, or download.
//
// One exception: a timer's or counter's preset tuned on the controller
// (an HMI), with the source still at the value the project's base
// records, is kept, and the edit says so in one line (judgeCodeValues,
// ruling-1696). Without a base entry, a tune is refused like any other
// difference: who changed it is not known.
//
// The one-shot deploy compares with its upload just before. A session
// compares with its upload at open, and re-reads the controller first
// when logic on it may have written one of the presets since (a MOVE to
// its PRE, which an earlier edit can add or remove), and before it
// refuses, so a refusal never rests on a stale value. A value an operator
// changes during the session is seen when the session reopens.

// codeValueDiffs lists, one sentence each, the project's code values that
// the controller does not hold. A tag or Add-On Instruction the controller
// does not have is the logic diff's (a tag change), not this.
func codeValueDiffs(want []writer.CodeValue, have *l5x.File) []string {
	c := newCodeValueCmp(have)
	var out []string
	for _, v := range want {
		if d := c.diff(v); d != "" {
			out = append(out, d)
		}
	}
	return out
}

// codeValueCmp compares code values with one export of the controller.
type codeValueCmp struct {
	tags  map[string]*l5x.Tag
	types *typeRes
}

// newCodeValueCmp is a comparer of code values with have; nil, which
// finds no difference, for an export without a controller.
func newCodeValueCmp(have *l5x.File) *codeValueCmp {
	if have == nil || have.Controller == nil {
		return nil
	}
	tags := map[string]*l5x.Tag{}
	for _, t := range scopedTags(have) {
		tags[t.key] = t.tag
	}
	for _, a := range have.Controller.AOIs {
		for _, t := range a.LocalTags {
			tags["aoi:"+strings.ToLower(a.Name)+"/"+strings.ToLower(t.Name)] = t
		}
	}
	return &codeValueCmp{tags: tags, types: newTypeRes(have)}
}

// tag is the controller's tag v names, nil when it has none (or only an
// alias of that name).
func (c *codeValueCmp) tag(v writer.CodeValue) *l5x.Tag {
	if c == nil {
		return nil
	}
	key := tagKey(v.Scope, v.Tag)
	if v.AOI != "" {
		key = "aoi:" + strings.ToLower(v.AOI) + "/" + strings.ToLower(v.Tag)
	}
	t := c.tags[key]
	if t == nil || t.TagType == "Alias" {
		return nil
	}
	return t
}

// preset is the controller's value of the preset v names; ok is false
// when it has no such tag or its export carries no value.
func (c *codeValueCmp) preset(v writer.CodeValue) (got int64, ok bool) {
	t := c.tag(v)
	if t == nil {
		return 0, false
	}
	return presetOf(t, v.Element)
}

// diff is the one sentence of a code value the controller does not hold,
// "" when it does (or has no such tag).
func (c *codeValueCmp) diff(v writer.CodeValue) string {
	t := c.tag(v)
	if t == nil {
		return ""
	}
	label := v.Tag + v.Element
	// Where the controller's value is, and the way out.
	where, keep := "on the controller", ""
	if v.AOI != "" {
		label = v.AOI + "'s local " + label
		where = "in the controller's definition"
	}
	if v.Kind == writer.SettingKind {
		return settingDiff(label, v, t, c.types)
	}
	if v.Kind == "MESSAGE" {
		got, ok := messageParam(t, v.Member)
		switch {
		case !ok:
			return fmt.Sprintf("%s: the controller's export has no %s; the project's is %q. Download to set it.", label, v.Member, v.Value)
		case normMessage(got) != normMessage(v.Value):
			keep = "To keep the controller's, change the READ/WRITE call or its channel to match; to restore the project's, download."
			if v.AOI != "" {
				keep = "An Add-On Instruction's definition cannot change online; download."
			}
			return fmt.Sprintf("%s: %s is %q %s, %q in the project. %s", label, v.Member, got, where, v.Value, keep)
		}
		return ""
	}
	got, ok := presetOf(t, v.Element)
	if !ok {
		return fmt.Sprintf("%s.PRE: the controller's export carries no value; the project's is %s. Download to set it.", label, v.Value)
	}
	if strconv.FormatInt(got, 10) == v.Value {
		return ""
	}
	keep = presetWayOut(v, got)
	if v.AOI != "" {
		keep = "An Add-On Instruction's definition cannot change online; download."
	}
	return fmt.Sprintf("%s.PRE: %d %s, %s in the project. %s", label, got, where, v.Value, keep)
}

// presetWayOut is how to settle a preset the controller holds at got:
// keep it in the source, or download the project's.
func presetWayOut(v writer.CodeValue, got int64) string {
	pin, lit := "PV", strconv.FormatInt(got, 10)
	if v.Kind == "TIMER" {
		pin, lit = "PT", iecTime(got)
	}
	return fmt.Sprintf("To keep the controller's value, put %s := %s in the source; to restore the project's, download.", pin, lit)
}

// A preset tuned on the controller (ruling-1696).
//
// The plant's values are the source of truth. A one-routine project's
// base (logix-base.json "settings") holds the value of each timer's and
// counter's preset that a verified download or online edit left on the
// controller at the project's value. An online edit judges a preset the
// two sides differ on by it, as a recorded project's plan does
// (OntoPlan.takeSettings):
//   - the project still at the base, the controller not: tuned on the
//     controller (an HMI). The edit goes, leaves it, and says so in one
//     line.
//   - the controller at the base, the project not: changed in the source,
//     which an online edit cannot carry: a download.
//   - both moved from the base: refused, naming both values.
//   - no base, or no entry for it: who changed it is not known: refused,
//     as before.
// A MESSAGE's parameters, an Add-On Instruction's own presets and an FBD
// block's settings are not judged by the base: any difference refuses.
//
// After a verified transfer the base's presets are replaced, as a whole,
// by the presets the controller holds at the project's value, and each
// kept tune at the value the base held for it: a kept tune never becomes
// the base (the next edit would read the unchanged source as changed in
// it), and an entry for a preset the source no longer states as a literal
// goes (logic, a MOVE, may set that preset now). A transfer in doubt
// clears them (naut's holdPresets): the controller may run such logic
// now, and an entry left from before would keep its value as a tune.

// presetCode says v is a timer's or counter's preset of a program or
// controller tag: what the base of a one-routine project records.
func presetCode(v writer.CodeValue) bool {
	return (v.Kind == "TIMER" || v.Kind == "COUNTER") && v.AOI == ""
}

// samePreset compares two presets as numbers.
func samePreset(a, b string) bool {
	x, err1 := strconv.ParseInt(strings.TrimSpace(a), 10, 64)
	y, err2 := strconv.ParseInt(strings.TrimSpace(b), 10, 64)
	return err1 == nil && err2 == nil && x == y
}

// presetJudgement is an online edit's comparison of the project's code
// values with the controller's, by the project's base.
type presetJudgement struct {
	// diffs refuse the edit: a download is needed (codeValueDiffs).
	diffs []string
	// kept are the presets tuned on the controller that the edit leaves,
	// one line each.
	kept []string
	// held is what the base holds once the edit is verified, by
	// SettingName: each preset the controller holds at the project's
	// value, and each kept tune at the base's value.
	held map[string]string
	// notes are said once, whatever the judgement: a base that is not
	// believed (believedBase).
	notes []string
}

// believedBase is the base to judge presets by: the base itself, or none
// with a line that says why, when it was made from another controller than
// the one just read. A preset record is the controller's own fact ("it still
// holds what it held"), and another controller's is not believed. A base that
// names no controller (an older one) is believed as before.
func believedBase(base *Base, have *l5x.File) (*Base, string) {
	err := base.CheckController(have)
	var mm *ControllerMismatch
	if !errors.As(err, &mm) || len(base.Settings) == 0 {
		// A record with no entries holds nothing to believe: no line, and the
		// next verified transfer stamps it.
		return base, ""
	}
	return nil, fmt.Sprintf("%s records presets of controller %q, and this is controller %q: they are not believed, so a preset the project and the controller differ on is refused; a verified download or online edit records them for this one, and if the controller was only renamed, `naut logix base --controller %s --from UPLOAD.L5X` takes this one as the file's own", BaseName, mm.Base, mm.Upload, mm.Upload)
}

// judgeCodeValues compares the project's code values with the
// controller's (have), a preset by the base too. A nil base judges as
// codeValueDiffs does.
func judgeCodeValues(want []writer.CodeValue, have *l5x.File, base *Base) presetJudgement {
	j := presetJudgement{held: map[string]string{}}
	base, note := believedBase(base, have)
	if note != "" {
		j.notes = append(j.notes, note)
	}
	c := newCodeValueCmp(have)
	for _, v := range want {
		d := c.diff(v)
		if !presetCode(v) {
			if d != "" {
				j.diffs = append(j.diffs, d)
			}
			continue
		}
		name := SettingName(v)
		got, ok := c.preset(v)
		if !ok {
			if d != "" {
				j.diffs = append(j.diffs, d)
			}
			continue
		}
		now := strconv.FormatInt(got, 10)
		if samePreset(now, v.Value) {
			j.held[name] = v.Value
			continue
		}
		_, was, known := base.setting(name)
		label := v.Tag + v.Element + ".PRE"
		switch {
		case known && samePreset(v.Value, was):
			j.kept = append(j.kept, fmt.Sprintf("%s: tuned on the controller, from %s to %s: the online edit keeps the controller's value", label, was, now))
			j.held[name] = was
		case known && !samePreset(now, was):
			j.diffs = append(j.diffs, fmt.Sprintf("%s: changed on both sides since it was %s: %s on the controller, %s in the project. %s", label, was, now, v.Value, presetWayOut(v, got)))
		default:
			// Changed in the source (the controller at the base), or no
			// base to tell: as before.
			j.diffs = append(j.diffs, d)
		}
	}
	return j
}

// heldPresets is what the base holds after a verified download, by the
// controller's export after it (after): the project's value of each
// preset the controller holds at it. One it holds at another value has
// no entry.
func heldPresets(presets []writer.CodeValue, after *l5x.File) map[string]string {
	c := newCodeValueCmp(after)
	out := map[string]string{}
	for _, v := range presets {
		if got, ok := c.preset(v); ok && samePreset(strconv.FormatInt(got, 10), v.Value) {
			out[SettingName(v)] = v.Value
		}
	}
	return out
}

// HeldPresets is what a one-routine project's base holds once its program
// is the controller's own (a pull): of the project's code values, each
// preset the controller holds at the project's value.
func HeldPresets(code []writer.CodeValue, have *l5x.File) map[string]string {
	return heldPresets(presetsOf(code), have)
}

// PresetsWritten is the blocks whose preset some routine's logic writes, by
// lower-cased tag name: a preset of theirs moves as the controller runs.
func PresetsWritten(f *l5x.File) map[string]bool { return preWrites(l5x.LogicOf(f).Routines) }

// presetsOf is the presets among a project's code values.
func presetsOf(code []writer.CodeValue) []writer.CodeValue {
	var out []writer.CodeValue
	for _, v := range code {
		if presetCode(v) {
			out = append(out, v)
		}
	}
	return out
}

var (
	// preMoveRe and preAssignRe find logic that writes a block's preset:
	// a ladder MOVE into .PRE, an ST assignment to it.
	preMoveRe   = regexp.MustCompile(`(?i)\bMOVE?\([^,()]*,\s*([A-Za-z_]\w*)(?:\[[^\]]*\])?\.PRE\s*\)`)
	preAssignRe = regexp.MustCompile(`(?i)\b([A-Za-z_]\w*)(?:\[[^\]]*\])?\.PRE\s*:=`)
)

// preWrites is the blocks whose preset some routine's logic writes, by
// lower-cased tag name: what a running controller may have changed since
// its upload.
func preWrites(routines map[string]*l5x.RoutineLogic) map[string]bool {
	out := map[string]bool{}
	add := func(text string) {
		for _, re := range []*regexp.Regexp{preMoveRe, preAssignRe} {
			for _, m := range re.FindAllStringSubmatch(text, -1) {
				out[strings.ToLower(m[1])] = true
			}
		}
	}
	for _, r := range routines {
		if r == nil {
			continue
		}
		for _, g := range r.Rungs {
			add(g.Text)
		}
		add(r.Text)
	}
	return out
}

// presetOf is a TIMER's or COUNTER's PRE as the controller exported it,
// of the whole tag or of the element ("[3]").
func presetOf(t *l5x.Tag, element string) (int64, bool) {
	pres, ok := presets(t.Value)
	if !ok {
		return 0, false
	}
	i := 0
	if element != "" {
		n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(element, "["), "]"))
		if err != nil {
			return 0, false
		}
		i = n
	} else if _, scalar := t.Value.(map[string]any); !scalar {
		return 0, false
	}
	if i < 0 || i >= len(pres) {
		return 0, false
	}
	return pres[i], true
}

// messageParam is one MessageParameters attribute of a MESSAGE tag.
func messageParam(t *l5x.Tag, name string) (string, bool) {
	for _, a := range t.Message {
		if strings.EqualFold(a.Name.Local, name) {
			return a.Value, true
		}
	}
	return "", false
}

// normMessage is a message parameter as compared: the controller exports
// a path as "2, 10.0.0.5" and may space or case it otherwise; tag names
// and message types are not case-sensitive in Logix.
func normMessage(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), ""))
}

// iecTime writes milliseconds as an IEC TIME literal: T#7S, T#1M30S,
// T#1S500MS.
func iecTime(ms int64) string {
	if ms <= 0 {
		return "T#0MS"
	}
	var b strings.Builder
	b.WriteString("T#")
	for _, u := range []struct {
		n    int64
		unit string
	}{{86400000, "D"}, {3600000, "H"}, {60000, "M"}, {1000, "S"}, {1, "MS"}} {
		if q := ms / u.n; q > 0 {
			fmt.Fprintf(&b, "%d%s", q, u.unit)
			ms -= q * u.n
		}
	}
	return b.String()
}
