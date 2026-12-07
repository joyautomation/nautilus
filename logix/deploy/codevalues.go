package deploy

import (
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
// project's code values are compared with the controller's; any
// difference is a refusal that needs a download, never a silent success.
//
// A difference the plant made counts too (an operator tuned a preset from
// an HMI): the online edit would leave that value, and the next download
// would put the project's back. The refusal says which value, and both
// ways out: put the controller's value in the source, or download.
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
	types := newTypeRes(have)
	var out []string
	for _, v := range want {
		key := tagKey(v.Scope, v.Tag)
		if v.AOI != "" {
			key = "aoi:" + strings.ToLower(v.AOI) + "/" + strings.ToLower(v.Tag)
		}
		t := tags[key]
		if t == nil || t.TagType == "Alias" {
			continue
		}
		label := v.Tag + v.Element
		// Where the controller's value is, and the way out.
		where, keep := "on the controller", ""
		if v.AOI != "" {
			label = v.AOI + "'s local " + label
			where = "in the controller's definition"
		}
		if v.Kind == writer.SettingKind {
			if d := settingDiff(label, v, t, types); d != "" {
				out = append(out, d)
			}
			continue
		}
		if v.Kind == "MESSAGE" {
			got, ok := messageParam(t, v.Member)
			switch {
			case !ok:
				out = append(out, fmt.Sprintf("%s: the controller's export has no %s; the project's is %q. Download to set it.", label, v.Member, v.Value))
			case normMessage(got) != normMessage(v.Value):
				keep = "To keep the controller's, change the READ/WRITE call or its channel to match; to restore the project's, download."
				if v.AOI != "" {
					keep = "An Add-On Instruction's definition cannot change online; download."
				}
				out = append(out, fmt.Sprintf("%s: %s is %q %s, %q in the project. %s", label, v.Member, got, where, v.Value, keep))
			}
			continue
		}
		got, ok := presetOf(t, v.Element)
		if !ok {
			out = append(out, fmt.Sprintf("%s.PRE: the controller's export carries no value; the project's is %s. Download to set it.", label, v.Value))
			continue
		}
		if strconv.FormatInt(got, 10) == v.Value {
			continue
		}
		pin, lit := "PV", strconv.FormatInt(got, 10)
		if v.Kind == "TIMER" {
			pin, lit = "PT", iecTime(got)
		}
		keep = fmt.Sprintf("To keep the controller's value, put %s := %s in the source; to restore the project's, download.", pin, lit)
		if v.AOI != "" {
			keep = "An Add-On Instruction's definition cannot change online; download."
		}
		out = append(out, fmt.Sprintf("%s.PRE: %d %s, %s in the project. %s", label, got, where, v.Value, keep))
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
