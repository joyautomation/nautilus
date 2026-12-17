package deploy

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"math"
	"path"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/logixd"
	"github.com/joyautomation/nautilus/logix/writer"
)

// An FBD program's download (Logix part 4, PR B).
//
// There is no whole-project FBD document: an FBD program is one routine.
// So its download is built on the controller's own project. The deploy
// uploads the controller (before.ACD), and at download time copies that
// ACD, overwrite-imports the routine into its program, saves, builds,
// and downloads the copy, through the same plan, typed confirmation and
// verify as any download.
//
// An overwrite import replaces every tag the partial names as context
// WITH the partial's data (measured on Echo, 2026-12-06: PumpRun 1 → 0).
// So each context tag the controller already has carries the upload's
// own data, L5K and Decorated, with only the stored settings the source
// states patched in (a block's initializer, a literal on a pin): every
// value is kept as of the upload except those. A tag the controller does
// not have starts at the writer's data (a new FBD_TIMER's whole data, as
// Studio writes one: writer.fbdTimerData).
//
// Before anything is sent, the built copy is read back and compared with
// the upload (fbdReadBack), and the download is refused, every
// difference listed by name, on any change outside the plan: logic
// outside the routine, a tag's data other than the planned settings, a
// new tag's setting that does not read back, a data type, Add-On
// Instruction or I/O module. After the download, the whole project is
// verified against the built copy.
//
// Refused by name, nothing sent (FBDDownloadRefusedError): a controller
// with no project (nothing to import into), --reset-values (the values
// come from the upload), a build or download without a comm path, a
// program the controller does not have, a tag the program retypes or
// names as an alias, an Add-On Instruction or data type the controller
// does not have or defines otherwise, and a setting whose place in the
// tag's packed data is not known.

// FBDDownloadRefusedError refuses an FBD download before anything is
// sent, for reasons a download of one routine cannot carry.
type FBDDownloadRefusedError struct{ Reasons []string }

func (e *FBDDownloadRefusedError) Error() string {
	return "FBD download refused, nothing sent: " + strings.Join(e.Reasons, "; ")
}

// ReadBackError refuses a download whose built project is not what the
// plan said: every difference, by name. Nothing was sent.
type ReadBackError struct{ Diffs []string }

func (e *ReadBackError) Error() string {
	return fmt.Sprintf("the project built for the download differs from the controller's outside the plan (%d difference(s)), nothing sent: %s", len(e.Diffs), strings.Join(e.Diffs, "; "))
}

// fbdDownload is an FBD download planned against the controller's upload.
type fbdDownload struct {
	// partial is the routine partial the copy imports: every context tag
	// with its data.
	partial []byte
	// token is what the plan's token covers of the project: the online
	// partial (no values), the settings the source states, and the
	// controller's value of each one on an existing tag.
	token            string
	program, routine string // as the controller names them (the source's, for a new routine)
	newRoutine       bool
	want             *l5x.RoutineLogic
	// diffs are the routine's logic differences and the new tags.
	diffs []string
	// settings are the stored settings the download changes, in words.
	settings []string
	// newTags are the tags only the program has, LogicOf key → shape.
	newTags map[string]string
	// newSettings are the settings a new tag's data must read back.
	newSettings []writer.CodeValue
	// sent are the existing tags whose data the partial changes (a
	// patched setting): key → the partial's tag.
	sent map[string]bool
	// settingValues are the settings the source states on existing tags,
	// with the controller's value of each: key, member, controller's,
	// source's. The plan's token covers them.
	settingValues [][4]string
	// checks are every setting the source states, for the verify.
	checks   []settingCheck
	sheets   int
	warnings []string
}

// planFBDDownload writes an FBD program's download partial on the
// controller's upload and checks it. Every refusal comes before anything
// is built.
func planFBDDownload(src string, wopts writer.Options, upload *l5x.File, uploadRaw []byte) (*fbdDownload, error) {
	if strings.Contains(src, incompleteMarker) {
		return nil, &IncompleteImportError{}
	}
	wopts.Upload = writer.UploadTagsOf(upload)
	online, err := onlinePartial("fbd", src, wopts)
	if err != nil {
		return nil, err
	}
	_, settings, diags, err := writer.WriteFBDOnline(src, wopts)
	if err != nil {
		return nil, err
	}
	if len(diags) > 0 {
		return nil, &DiagError{Diags: diags}
	}
	full, diags, err := writer.WriteRoutine("program.fbd", src, wopts)
	if err != nil {
		return nil, err
	}
	if len(diags) > 0 {
		return nil, &DiagError{Diags: diags}
	}
	gen, err := l5x.Parse(full)
	if err != nil {
		return nil, fmt.Errorf("generated FBD partial does not parse: %w", err)
	}
	if len(gen.Controller.Programs) != 1 || len(gen.Controller.Programs[0].Routines) != 1 {
		return nil, errors.New("generated FBD partial is not one routine")
	}
	genR := gen.Controller.Programs[0].Routines[0]
	d := &fbdDownload{newTags: map[string]string{}, sent: map[string]bool{}}
	if body, err := l5x.ParseFBD(genR); err == nil {
		n := 0
		for _, sh := range body.Sheets {
			n += len(sh.Elements)
		}
		if n == 0 {
			return nil, &FBDDownloadRefusedError{Reasons: []string{"the program draws nothing, and the download would replace every sheet of the routine with an empty one"}}
		}
		d.sheets = len(body.Sheets)
	}
	prog, rout := gen.Controller.Programs[0].Name, genR.Name
	d.program, d.routine = prog, rout
	want := l5x.LogicOf(gen)
	have := l5x.LogicOf(upload)
	d.want = want.Routines[prog+"/"+rout]
	d.want.Type = "FBD"

	var refused []string
	var ctlProg *l5x.Program
	for _, p := range upload.Controller.Programs {
		if strings.EqualFold(p.Name, prog) {
			ctlProg, d.program = p, p.Name
		}
	}
	if ctlProg == nil {
		return nil, &FBDDownloadRefusedError{Reasons: []string{fmt.Sprintf("the controller has no program %s: a download of one FBD routine goes into a program the controller has, and never creates one", prog)}}
	}
	var running *l5x.RoutineLogic
	for k, r := range have.Routines {
		p, n, _ := strings.Cut(k, "/")
		if strings.EqualFold(p, prog) && strings.EqualFold(n, rout) {
			running, d.routine = r, n
		}
	}
	switch {
	case running == nil:
		d.newRoutine = true
		d.diffs = append(d.diffs, fmt.Sprintf("routine %s/%s: new, %d sheet(s)", d.program, rout, d.sheets))
	case running.Type != "FBD":
		refused = append(refused, fmt.Sprintf("%s/%s is a %s routine on the controller, not FBD: a download of one routine never changes its language", d.program, d.routine, running.Type))
	default:
		d.diffs = append(d.diffs, routineDiff(d.program+"/"+d.routine, running, d.want)...)
	}

	// Tags: never a retype, never an alias; a new one is planned.
	haveTags := map[string]string{}
	for k, v := range have.Tags {
		haveTags[strings.ToLower(k)] = v
	}
	keys := make([]string, 0, len(want.Tags))
	for k := range want.Tags {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		shape := want.Tags[k]
		scope, name, _ := strings.Cut(k, "/")
		label := name
		if scope != "" {
			label = scope + "." + name
		}
		got, ok := haveTags[strings.ToLower(k)]
		switch {
		case !ok:
			// LogicOf keys the program's tags by its own spelling of the
			// program: the controller's, for the read-back.
			if scope != "" {
				k = d.program + "/" + name
			}
			d.newTags[k] = shape
			d.diffs = append(d.diffs, fmt.Sprintf("tag %s (%s): new", label, shape)+keptUnsentFBD(wopts.Definitions, label))
		case strings.HasPrefix(got, "alias of "):
			refused = append(refused, fmt.Sprintf("tag %s is an alias (%s) on the controller; an FBD routine names only base tags", label, got))
		case !strings.EqualFold(got, shape):
			refused = append(refused, fmt.Sprintf("tag %s: %s on the controller, %s in the program; a download of one FBD routine never retypes a tag the controller's other logic may use", label, got, shape))
		}
	}
	// Definitions: the routine's partial carries the Add-On Instructions
	// and data types it uses as context, which an overwrite import would
	// put over the controller's.
	for _, a := range gen.Controller.AOIs {
		if c := aoiOf(upload, a.Name); c == nil {
			refused = append(refused, fmt.Sprintf("Add-On Instruction %s is not on the controller: a download of one FBD routine never adds a definition", a.Name))
		} else if typeSig(upload, a.Name, nil) != typeSig(gen, a.Name, nil) {
			refused = append(refused, fmt.Sprintf("Add-On Instruction %s is defined otherwise on the controller: a download of one FBD routine never changes a definition", a.Name))
		}
	}
	for _, dt := range gen.Controller.DataTypes {
		if len(dt.Members) == 0 {
			continue // a product-defined type, named as context only
		}
		found := false
		for _, c := range upload.Controller.DataTypes {
			found = found || strings.EqualFold(c.Name, dt.Name)
		}
		if !found {
			refused = append(refused, fmt.Sprintf("data type %s is not on the controller: a download of one FBD routine never adds a definition", dt.Name))
		} else if typeSig(upload, dt.Name, nil) != typeSig(gen, dt.Name, nil) {
			refused = append(refused, fmt.Sprintf("data type %s is defined otherwise on the controller: a download of one FBD routine never changes a definition", dt.Name))
		}
	}
	// A controller tag the program also has as its own, and a backing tag
	// another routine's block uses, as for an online edit.
	_, progTags := routineOf(upload, prog, rout)
	for _, k := range keys {
		if scope, name, _ := strings.Cut(k, "/"); scope == "" && hasTag(progTags, name) {
			refused = append(refused, fmt.Sprintf("the program names controller tag %s, but program %s has a tag %s of its own, which Logix would bind the routine to instead: rename one of them", name, prog, name))
		}
	}
	refused = append(refused, sharedBackingTags(upload, prog, rout, genR)...)

	// A setting on a parameter the Add-On Instruction's own logic writes
	// cannot hold, and would leave the plan unconfirmable (#1762 b).
	tagTypes := map[string]string{}
	for _, t := range scopedTags(gen) {
		tagTypes[t.key] = t.tag.DataType
	}
	refused = append(refused, aoiSettingRefusals(settings, tagTypes, upload)...)

	// Data: the upload's, each setting the source states over it.
	partial, why, err := d.withData(full, upload, uploadRaw, settings)
	if err != nil {
		return nil, err
	}
	refused = append(refused, why...)
	if len(refused) > 0 {
		return nil, &FBDDownloadRefusedError{Reasons: refused}
	}
	d.partial = partial
	tok, _ := jsonString(settings)
	vals, _ := jsonString(d.settingValues)
	d.token = string(online) + "\x00" + tok + "\x00" + vals
	d.warnings = staleTimers(upload, d.program, d.routine, genR)
	return d, nil
}

// withData puts each existing context tag into the partial as the
// upload has it, whole: its attributes (TagType, ExternalAccess,
// Constant, Usage), its description and member comments, its
// produce/consume information and every <Data>, with the source's
// settings patched into the data. It records, for the plan's token,
// every setting the source states on an existing tag with the
// controller's value of it, and lists the settings it changes. why are
// refusals by name.
func (d *fbdDownload) withData(partial []byte, upload *l5x.File, uploadRaw []byte, settings []writer.CodeValue) ([]byte, []string, error) {
	upSpans, err := tagSpans(uploadRaw)
	if err != nil {
		return nil, nil, fmt.Errorf("the controller's export: %w", err)
	}
	upSpan := map[string]tagSpan{}
	for _, s := range upSpans {
		upSpan[s.key] = s
	}
	upTags := map[string]*l5x.Tag{}
	for _, t := range scopedTags(upload) {
		upTags[t.key] = t.tag
	}
	spans, err := tagSpans(partial)
	if err != nil {
		return nil, nil, err
	}
	genTags := map[string]*l5x.Tag{}
	if gf, err := l5x.Parse(partial); err == nil {
		for _, t := range scopedTags(gf) {
			genTags[t.key] = t.tag
		}
	}
	var why []string
	elems := map[string][]byte{}
	for _, s := range spans {
		ut := upTags[s.key]
		if ut == nil {
			if r := newTagData(genTags[s.key], s.data); r != "" {
				why = append(why, r)
			}
			for _, v := range settings {
				if tagKey(v.Scope, v.Tag) == s.key && v.Kind == writer.SettingKind {
					d.newSettings = append(d.newSettings, v)
				}
			}
			continue
		}
		label := tagName(ut)
		us := upSpan[s.key]
		if len(us.data) == 0 {
			why = append(why, fmt.Sprintf("tag %s: the controller's export carries no data for it, and the import would reset it", label))
			continue
		}
		patched := append([]dataElem(nil), us.data...)
		for _, v := range settings {
			if v.Kind != writer.SettingKind || tagKey(v.Scope, v.Tag) != s.key {
				continue
			}
			got, ok := memberValue(ut.Value, v.Member)
			// The token covers every setting the source states with the
			// controller's value of it, kept or changed: a write to one
			// between the plan and its confirmation stales the plan.
			d.settingValues = append(d.settingValues, [4]string{s.key, strings.ToLower(v.Member), got, v.Value})
			d.checks = append(d.checks, settingCheck{key: s.key, label: label, member: v.Member, value: v.Value})
			if ok && sameSetting(got, v.Value) {
				continue
			}
			if !ok {
				why = append(why, fmt.Sprintf("%s.%s: the controller's export carries no value for it", label, v.Member))
				continue
			}
			p, err := patchSetting(ut.DataType, patched, v.Member, v.Value)
			if err != nil {
				why = append(why, fmt.Sprintf("%s.%s (%s → %s): %v", label, v.Member, got, v.Value, err))
				continue
			}
			patched = p
			d.sent[s.key] = true
			d.settings = append(d.settings, fmt.Sprintf("%s.%s: %s on the controller → %s (the source's %s)", label, v.Member, got, v.Value, v.Pin))
		}
		// The upload's element, its data region replaced by the patched data.
		raw := uploadRaw[us.start:us.end]
		a, b := us.data[0].start-us.start, us.data[len(us.data)-1].end-us.start
		el := append([]byte{}, raw[:a]...)
		el = append(el, joinData(patched)...)
		elems[s.key] = append(el, raw[b:]...)
	}
	for _, v := range settings {
		if v.Kind == writer.SettingKind && upTags[tagKey(v.Scope, v.Tag)] == nil {
			label := v.Tag
			if v.Scope != "" {
				label = v.Scope + "." + v.Tag
			}
			d.checks = append(d.checks, settingCheck{key: tagKey(v.Scope, v.Tag), label: label, member: v.Member, value: v.Value})
		}
	}
	return spliceTags(partial, spans, elems), why, nil
}

// settingCheck is one setting the source states, which the controller
// must hold after the download (the verify).
type settingCheck struct{ key, label, member, value string }

// spliceTags replaces each named tag's whole element in doc.
func spliceTags(doc []byte, spans []tagSpan, elems map[string][]byte) []byte {
	var out bytes.Buffer
	at := 0
	for _, s := range spans {
		el, ok := elems[s.key]
		if !ok {
			continue
		}
		out.Write(doc[at:s.start])
		out.Write(el)
		at = s.end
	}
	out.Write(doc[at:])
	return out.Bytes()
}

// measuredNew are the types whose data a NEW tag takes from the
// partial's Decorated form alone, measured on Echo (2026-12-06, an
// overwrite import into a copy of the controller's project). A new
// FBD_TIMER needs its whole data, L5K included (writer.fbdTimerData).
var measuredNew = map[string]bool{
	"BOOL": true, "REAL": true, "FBD_MATH": true, "FBD_COMPARE": true, "SELECT": true,
	"FBD_BOOLEAN_AND": true, "FBD_BOOLEAN_OR": true, "FBD_BOOLEAN_XOR": true, "FBD_BOOLEAN_NOT": true,
	"FBD_ONESHOT": true, "DOMINANT_SET": true, "DOMINANT_RESET": true,
}

// newTagData refuses, by name, the data of a new tag whose type was not
// measured: Studio may ignore a partial member list (it does for an
// FBD_TIMER) and start the tag at zero. A new tag with no data starts at
// Studio's own default, which states nothing.
func newTagData(t *l5x.Tag, data []dataElem) string {
	if t == nil || len(data) == 0 {
		return ""
	}
	typ := strings.ToUpper(t.DataType)
	label := tagName(t)
	if t.Scope == "" && label == "" {
		label = t.Name
	}
	if typ == "FBD_TIMER" {
		for _, d := range data {
			if d.format == "L5K" {
				return ""
			}
		}
		return fmt.Sprintf("new tag %s (FBD_TIMER): its data sets a member besides the preset, and only the preset's place in a new timer's packed data is known", label)
	}
	if !measuredNew[typ] || strings.TrimSpace(t.Dimensions) != "" {
		return fmt.Sprintf("new tag %s (%s): what a download makes of a new tag of this type's data is not measured yet, so its stated values are refused rather than risk starting it at zero; declare it on the controller first, or state no values for it", label, shape(t))
	}
	return ""
}

// l5kWord is where a setting sits in a backing tag's packed (L5K) data,
// as Studio exports it (v38, Echo 2026-12-06). A BOOL member is packed
// into a bit word whose layout is not pinned: not here, so refused.
var l5kWord = map[string]map[string]int{
	"FBD_TIMER":   {"PRE": 2},
	"FBD_MATH":    {"SourceA": 1, "SourceB": 2},
	"FBD_COMPARE": {"SourceA": 1, "SourceB": 2},
	"SELECT":      {"In1": 1, "In2": 2},
}

// patchSetting sets one member in a tag's data, in both forms.
func patchSetting(dataType string, data []dataElem, member, value string) ([]dataElem, error) {
	word, ok := l5kWord[strings.ToUpper(dataType)][member]
	if !ok {
		for typ, ms := range l5kWord {
			if strings.EqualFold(typ, dataType) {
				for m, w := range ms {
					if strings.EqualFold(m, member) {
						word, ok = w, true
					}
				}
			}
		}
	}
	if !ok {
		return nil, fmt.Errorf("a download cannot change it yet: where %s's %s sits in the packed data is not known (put the controller's value in the source to keep it)", dataType, member)
	}
	out := make([]dataElem, 0, len(data))
	decorated, packed := false, false
	for _, e := range data {
		raw := e.raw
		switch e.format {
		case "Decorated":
			re := memberRe(member)
			if len(re.FindAllIndex(raw, -1)) != 1 {
				return nil, fmt.Errorf("the controller's Decorated data does not name %s once", member)
			}
			var esc bytes.Buffer
			_ = xml.EscapeText(&esc, []byte(value))
			raw = re.ReplaceAll(raw, []byte("${1}"+strings.ReplaceAll(esc.String(), "$", "$$")+"${3}"))
			decorated = true
		case "L5K":
			p, err := patchL5K(raw, word, value)
			if err != nil {
				return nil, err
			}
			raw, packed = p, true
		}
		out = append(out, dataElem{format: e.format, raw: raw})
	}
	if !decorated || !packed {
		return nil, errors.New("the controller's export does not carry the tag's data in both forms")
	}
	return out, nil
}

func memberRe(member string) *regexp.Regexp {
	return regexp.MustCompile(`(<DataValueMember\s+Name="` + regexp.QuoteMeta(member) + `"[^>]*?\sValue=")([^"]*)(")`)
}

// patchL5K sets word i of an L5K structure [a,b,c,...], spelled as
// Studio spells it: a REAL as 1.50000000e+000, a DINT as an integer.
func patchL5K(raw []byte, i int, value string) ([]byte, error) {
	open := bytes.Index(raw, []byte("[["))
	if open < 0 {
		return nil, errors.New("the controller's L5K data is not a structure")
	}
	close := bytes.Index(raw[open:], []byte("]"))
	if close < 0 {
		return nil, errors.New("the controller's L5K data is not a structure")
	}
	inner := string(raw[open+2 : open+close])
	words := strings.Split(inner, ",")
	if i >= len(words) {
		return nil, fmt.Errorf("the controller's L5K data has %d words, not %d", len(words), i+1)
	}
	w := strings.TrimSpace(words[i])
	var lit string
	if strings.ContainsAny(w, ".eE") {
		f, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return nil, fmt.Errorf("%q is not a REAL", value)
		}
		lit = l5kReal(f)
	} else {
		n, err := strconv.ParseInt(value, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("%q is not a DINT", value)
		}
		lit = strconv.FormatInt(n, 10)
	}
	words[i] = lit
	out := append([]byte{}, raw[:open+2]...)
	out = append(out, strings.Join(words, ",")...)
	return append(out, raw[open+close:]...), nil
}

// l5kReal spells a REAL as Studio's L5K does: 7.25000000e+000.
func l5kReal(f float64) string {
	s := strconv.FormatFloat(f, 'e', 8, 64)
	mant, exp, _ := strings.Cut(s, "e")
	sign := exp[:1]
	n, _ := strconv.Atoi(exp[1:])
	return fmt.Sprintf("%se%s%03d", mant, sign, n)
}

// fbdReadBack compares the built copy with the upload it was made from:
// nil when the only changes are the plan's, else every difference.
func fbdReadBack(before *l5x.File, beforeRaw, built []byte, d *fbdDownload) error {
	after, err := l5x.Parse(built)
	if err != nil {
		return fmt.Errorf("the built project's export does not parse: %w", err)
	}
	var diffs []string
	// Logic: the controller's, with the routine replaced and the new tags.
	exp := l5x.LogicOf(before)
	for k := range exp.Routines {
		if strings.EqualFold(k, d.program+"/"+d.routine) {
			delete(exp.Routines, k)
		}
	}
	exp.Routines[d.program+"/"+d.routine] = d.want
	for k, v := range d.newTags {
		exp.Tags[k] = v
	}
	got := l5x.LogicOf(after)
	for k, r := range got.Routines {
		if strings.EqualFold(k, d.program+"/"+d.routine) && r.Type == "" {
			r.Type = "FBD"
		}
	}
	diffs = append(diffs, l5x.LogicDiff(exp, got)...)
	// Definitions and I/O.
	tb, ta := logicForToken(before), logicForToken(after)
	diffs = append(diffs, defDiffs("data type", tb.Types, ta.Types)...)
	diffs = append(diffs, defDiffs("Add-On Instruction", tb.AOIs, ta.AOIs)...)
	mb, ma := ioModules(before), ioModules(after)
	for _, k := range sortedKeys(mb, ma) {
		x, y := mb[k], ma[k]
		switch {
		case y == nil:
			diffs = append(diffs, "I/O module "+moduleLabel(x)+": gone")
		case x == nil:
			diffs = append(diffs, "I/O module "+moduleLabel(y)+": added")
		case moduleKey(x) != moduleKey(y):
			diffs = append(diffs, "I/O module "+moduleLabel(x)+": now "+moduleLabel(y))
		}
	}
	// Data: every tag the upload has, as the upload has it, except the
	// ones the partial patched, which are as the partial has them.
	sentTags := map[string]*l5x.Tag{}
	if pf, err := l5x.Parse(d.partial); err == nil {
		for _, t := range scopedTags(pf) {
			sentTags[t.key] = t.tag
		}
	}
	bt, at := map[string]*l5x.Tag{}, map[string]*l5x.Tag{}
	for _, t := range scopedTags(before) {
		bt[t.key] = t.tag
	}
	for _, t := range scopedTags(after) {
		at[t.key] = t.tag
	}
	bp, err := l5kOf(beforeRaw)
	if err != nil {
		return err
	}
	ap, err := l5kOf(built)
	if err != nil {
		return err
	}
	sp, _ := l5kOf(d.partial)
	bs, err := tagShells(beforeRaw)
	if err != nil {
		return err
	}
	as, err := tagShells(built)
	if err != nil {
		return err
	}
	types := newTypeRes(before, after)
	keys := sortedKeys(bt, at)
	for _, k := range keys {
		b, a := bt[k], at[k]
		switch {
		case a == nil:
			diffs = append(diffs, "tag "+tagName(b)+": gone")
			continue
		case b == nil:
			if _, planned := d.newTags[logicKey(a)]; !planned {
				diffs = append(diffs, "tag "+tagName(a)+": new, not in the plan")
			} else if st := sentTags[k]; st != nil && st.Value != nil && !valueCovers(st.Value, a.Value, a.DataType, types) {
				// A new tag starts at the partial's data, every member it states.
				diffs = append(diffs, fmt.Sprintf("new tag %s: does not read back as the project states it (%s)", tagName(a), coverDiff(st.Value, a.Value, a.DataType, types)))
			}
			continue
		}
		// Its attributes, description, comments and data in any other
		// format (a MESSAGE's, an alarm's), as the upload has them.
		diffs = append(diffs, shellDiff(tagName(b), bs[k], as[k])...)
		wantV, wantP := b.Value, bp[k]
		if d.sent[k] && sentTags[k] != nil {
			wantV, wantP = sentTags[k].Value, sp[k]
		}
		if !sameValueT(wantV, a.Value, b.DataType, types) {
			diffs = append(diffs, fmt.Sprintf("tag %s: its data changed (%s)", tagName(b), valueDiff(wantV, a.Value)))
		} else if !sameWords(wantP, ap[k]) {
			diffs = append(diffs, fmt.Sprintf("tag %s: its packed data changed (%s → %s)", tagName(b), wantP, ap[k]))
		}
	}
	// A new tag's settings, as the source states them.
	for _, v := range d.newSettings {
		t := at[tagKey(v.Scope, v.Tag)]
		label := v.Tag
		if v.Scope != "" {
			label = v.Scope + "." + v.Tag
		}
		if t == nil {
			continue // the logic diff names a missing tag
		}
		if got, ok := memberValue(t.Value, v.Member); !ok || !sameSetting(got, v.Value) {
			diffs = append(diffs, fmt.Sprintf("new tag %s.%s: reads back %q, the source states %s", label, v.Member, got, v.Value))
		}
	}
	if len(diffs) > 0 {
		return &ReadBackError{Diffs: diffs}
	}
	return nil
}

// logicKey is a tag's key as LogicOf spells it.
func logicKey(t *l5x.Tag) string { return t.Scope + "/" + t.Name }

// defDiffs names each definition that differs between two sides.
func defDiffs(what string, a, b map[string][]string) []string {
	var out []string
	for _, k := range sortedKeys(a, b) {
		x, xok := a[k]
		y, yok := b[k]
		switch {
		case !yok:
			out = append(out, what+" "+k+": gone")
		case !xok:
			out = append(out, what+" "+k+": added")
		case !reflect.DeepEqual(x, y):
			out = append(out, what+" "+k+": its definition changed")
		}
	}
	return out
}

func sortedKeys[V any](a, b map[string]V) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range []map[string]V{a, b} {
		for k := range m {
			if !seen[k] {
				seen[k] = true
				out = append(out, k)
			}
		}
	}
	sort.Strings(out)
	return out
}

// l5kOf is each tag's L5K data, by key, whitespace dropped.
func l5kOf(doc []byte) (map[string]string, error) {
	spans, err := tagSpans(doc)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, s := range spans {
		for _, e := range s.data {
			if e.format != "L5K" {
				continue
			}
			raw := e.raw
			if i := bytes.Index(raw, []byte("<![CDATA[")); i >= 0 {
				raw = raw[i+9:]
				if j := bytes.Index(raw, []byte("]]>")); j >= 0 {
					raw = raw[:j]
				}
			}
			out[s.key] = strings.Join(strings.Fields(string(raw)), "")
		}
	}
	return out, nil
}

// sameWords compares two L5K spellings word by word, numbers by value.
func sameWords(a, b string) bool {
	if a == b {
		return true
	}
	split := func(s string) []string {
		return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == '[' || r == ']' })
	}
	x, y := split(a), split(b)
	if len(x) != len(y) {
		return false
	}
	for i := range x {
		if !sameSetting(x[i], y[i]) {
			return false
		}
	}
	return true
}

// sameValue compares two decoded Decorated values, numbers by value.
func sameValue(a, b any) bool { return sameValueT(a, b, "", nil) }

// sameValueT is sameValue for a value of the declared type typ (a decoded
// value carries none): an LREAL compares as the 64-bit float it is, a
// structure's or Add-On Instruction's member by the type r finds for it.
func sameValueT(a, b any, typ string, r *typeRes) bool {
	switch x := a.(type) {
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for k, v := range x {
			w, ok := y[k]
			if !ok || !sameValueT(v, w, r.member(typ, k), r) {
				return false
			}
		}
		return true
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !sameValueT(x[i], y[i], typ, r) {
				return false
			}
		}
		return true
	}
	return sameScalarT(a, b, strings.EqualFold(typ, "LREAL"))
}

// typeRes finds the declared type of a structure's member from the
// data types and Add-On Instructions of the exports it is built from.
type typeRes struct {
	dts  map[string]*l5x.DataType
	aois map[string]*l5x.AddOnInstruction
}

func newTypeRes(files ...*l5x.File) *typeRes {
	r := &typeRes{dts: map[string]*l5x.DataType{}, aois: map[string]*l5x.AddOnInstruction{}}
	for _, f := range files {
		if f == nil || f.Controller == nil {
			continue
		}
		for _, d := range f.Controller.DataTypes {
			r.dts[strings.ToLower(d.Name)] = d
		}
		for _, a := range f.Controller.AOIs {
			r.aois[strings.ToLower(a.Name)] = a
		}
	}
	return r
}

// member is the declared type of member name of type parent, "" when
// unknown (a nil r knows none).
func (r *typeRes) member(parent, name string) string {
	if r == nil {
		return ""
	}
	key := strings.ToLower(parent)
	if d := r.dts[key]; d != nil {
		for _, m := range d.Members {
			if strings.EqualFold(m.Name, name) {
				return m.DataType
			}
		}
	}
	if a := r.aois[key]; a != nil {
		for _, p := range a.Parameters {
			if strings.EqualFold(p.Name, name) {
				return p.DataType
			}
		}
		for _, t := range a.LocalTags {
			if strings.EqualFold(t.Name, name) {
				return t.DataType
			}
		}
	}
	return ""
}

// sameScalar compares two decoded scalars by type: an integer (DINT,
// INT, SINT, LINT, BOOL) exactly, a REAL as the 32-bit float the
// controller stores (two NaNs are the same NaN-valued tag), a string
// exactly.
func sameScalar(a, b any) bool { return sameScalarT(a, b, false) }

// sameScalarT is sameScalar, the float as an LREAL's 64 bits when lreal.
func sameScalarT(a, b any, lreal bool) bool {
	same := sameReal
	if lreal {
		same = sameLReal
	}
	asInt := func(v any) (int64, bool) {
		switch x := v.(type) {
		case int64:
			return x, true
		case bool:
			if x {
				return 1, true
			}
			return 0, true
		}
		return 0, false
	}
	if x, ok := asInt(a); ok {
		if y, ok := asInt(b); ok {
			return x == y
		}
	}
	x, xok := a.(float64)
	y, yok := b.(float64)
	switch {
	case xok && yok:
		return same(x, y)
	case xok || yok:
		// A REAL and an integer: one side changed type, or the export
		// spelled a whole REAL as an integer; the stored values decide.
		if i, ok := asInt(a); ok && yok {
			return same(float64(i), y)
		}
		if i, ok := asInt(b); ok && xok {
			return same(x, float64(i))
		}
		return false
	}
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	xs, xok := a.(string)
	ys, yok := b.(string)
	if xok && yok {
		return xs == ys
	}
	return reflect.DeepEqual(a, b)
}

// sameReal compares two REALs as the controller stores them.
func sameReal(x, y float64) bool {
	if math.IsNaN(x) || math.IsNaN(y) {
		return math.IsNaN(x) && math.IsNaN(y)
	}
	return float32(x) == float32(y)
}

// sameLReal compares two LREALs as the controller stores them.
func sameLReal(x, y float64) bool {
	if math.IsNaN(x) || math.IsNaN(y) {
		return math.IsNaN(x) && math.IsNaN(y)
	}
	return x == y
}

func scalarText(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case bool:
		if x {
			return "1"
		}
		return "0"
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		if math.IsInf(x, 0) || math.IsNaN(x) {
			return fmt.Sprint(x)
		}
		return strconv.FormatFloat(x, 'g', -1, 64)
	case string:
		return x
	}
	return fmt.Sprint(v)
}

// valueDiff names the members two decoded values differ in.
func valueDiff(a, b any) string {
	x, xok := a.(map[string]any)
	y, yok := b.(map[string]any)
	if !xok || !yok {
		return fmt.Sprintf("%s → %s", scalarText(a), scalarText(b))
	}
	var out []string
	for _, k := range sortedKeys(x, y) {
		if !sameValue(x[k], y[k]) {
			out = append(out, fmt.Sprintf("%s %s → %s", k, scalarText(x[k]), scalarText(y[k])))
		}
	}
	return strings.Join(out, ", ")
}

// runFBDDownload is Run for an FBD program's download or build.
func runFBDDownload(ctx context.Context, src string, o Options, wopts writer.Options, rep *Report, done func(error) (*Report, error)) (*Report, error) {
	logf := o.Log
	if logf == nil {
		logf = func(string, ...any) {}
	}
	keep := o.Keep
	if keep == nil {
		keep = func(string, []byte) {}
	}
	t, c := o.Target, o.Client
	if t.CommPath == "" {
		return done(&FBDDownloadRefusedError{Reasons: []string{"an FBD program is built on the controller's own project, uploaded first: a " + o.Mode.String() + " needs target.logix.comm-path"}})
	}
	if o.ResetValues {
		return done(&FBDDownloadRefusedError{Reasons: []string{"--reset-values: an FBD download keeps every value as of the controller's upload, except the settings the source states; there is no project of the program's own to reset to"}})
	}
	runID := "deploy-" + time.Now().UTC().Format("20060102-150405.000")
	rel := func(name string) string { return path.Join(runID, name) }
	upload := uploader(c, t.CommPath, rel, keep)
	if o.Mode == Download {
		rep.readSignal(ctx, o)
	}
	before, beforeRaw, err := upload(ctx, "before")
	if err != nil {
		if controllerEmpty(err) {
			return done(&FBDDownloadRefusedError{Reasons: []string{fmt.Sprintf("the controller at %s holds no project: an FBD program is downloaded into the controller's own project, so download a whole project to it first", t.CommPath)}})
		}
		return done(err)
	}
	rep.ModeBefore = controllerMode(ctx, c, rel("before.ACD"), t.CommPath)
	if o.Mode == Download && !o.ProgramMode && inRun(rep.ModeBefore) {
		logf("the controller at %s is in %s mode; a download needs Program mode", t.CommPath, rep.ModeBefore)
		return done(&StartStateError{Mode: rep.ModeBefore})
	}
	d, err := planFBDDownload(src, wopts, before, beforeRaw)
	if err != nil {
		return done(err)
	}
	rep.Controller, rep.Program, rep.Routine = before.Controller.Name, d.program, d.routine
	rep.RoutineMissing = d.newRoutine
	rep.Diffs = d.diffs
	rep.TagsChanged = len(d.newTags) > 0
	rep.Same = len(d.diffs) == 0 && len(d.settings) == 0
	// The values, said as a download's are (the editor's "N kept"): every
	// tag the controller has is kept, but for the settings the source
	// states, which take the project's value.
	vp := &ValuePlan{Reset: append([]string{}, d.settings...)}
	for _, st := range scopedTags(before) {
		if st.tag.TagType != "Alias" && !d.sent[st.key] {
			vp.Kept = append(vp.Kept, tagName(st.tag))
		}
	}
	for k := range d.newTags {
		vp.New = append(vp.New, strings.TrimPrefix(strings.Replace(k, "/", ".", 1), "."))
	}
	sort.Strings(vp.Kept)
	sort.Strings(vp.New)
	rep.Values = vp
	keep(rep.Controller+".routine.L5X", d.partial)
	logf("wrote %s: program %s, FBD routine %s, %d sheet(s), on the controller's project", rep.Controller, rep.Program, rep.Routine, d.sheets)
	for _, w := range d.warnings {
		logf("WARNING: %s", w)
	}

	// The plan. The project is the controller's own: its name, processor
	// and revision are the target's, its I/O the controller's.
	major, minor, _ := strings.Cut(t.Revision, ".")
	gen := &l5x.File{Controller: &l5x.Controller{Name: wopts.Controller, ProcessorType: t.Processor, MajorRev: major, MinorRev: minor, Modules: before.Controller.Modules}}
	if gen.Controller.Name == "" {
		gen.Controller.Name = t.Controller
	}
	dp := planFor(ctx, o, d.token, gen, before, nil, nil, nil, false, rep, rel("before.ACD"))
	dp.FBD, dp.Settings = true, d.settings
	dp.Diffs = append([]string{}, d.diffs...)
	if err := dp.check(o); err != nil {
		if o.Mode != BuildOnly {
			for _, l := range dp.Lines() {
				logf("%s", l)
			}
			return done(err)
		}
		dp.Refused = err.Error()
	}
	if o.Mode == Download {
		for _, l := range dp.Lines() {
			logf("%s", l)
		}
		if err := dp.confirm(o); err != nil {
			return done(err)
		}
	}
	if err := ctx.Err(); err != nil {
		return done(err)
	}

	// The copy, made now: the import, the build, the read-back.
	acdRel := rel(rep.Controller + ".ACD")
	partialRel := rel(rep.Controller + ".routine.L5X")
	acd, err := c.GetFile(ctx, rel("before.ACD"))
	if err != nil {
		return done(err)
	}
	if err := c.PutFile(ctx, acdRel, acd); err != nil {
		return done(err)
	}
	if err := c.PutFile(ctx, partialRel, d.partial); err != nil {
		return done(err)
	}
	t0 := time.Now()
	s, err := c.Open(ctx, acdRel)
	if err != nil {
		return done(err)
	}
	const step = "SDK import (FBD routine, overwrite)"
	evs, err := s.PartialImport(ctx, logixd.ProgramPath(d.program), partialRel, logixd.Overwrite, false)
	if err != nil {
		_ = s.Close(context.Background())
		return done(importFailed(step, err, evs))
	}
	if err := checkImport(step, evs); err != nil {
		_ = s.Close(context.Background())
		return done(err)
	}
	if _, err := s.Save(ctx, "", false); err != nil {
		_ = s.Close(context.Background())
		return done(err)
	}
	res, evs, err := s.Build(ctx, logixd.BuildDefault)
	_ = s.Close(context.Background())
	if err != nil {
		return done(withEvents("build", err, evs))
	}
	rep.Build = time.Duration(res.ElapsedMs) * time.Millisecond
	rep.ImportBuild = time.Since(t0)
	logf("imported into a copy of the controller's project and built in %s (build %s)", rep.ImportBuild.Round(time.Millisecond), rep.Build)
	builtRel := rel(rep.Controller + ".built.L5X")
	if _, evs, err := c.Convert(ctx, acdRel, builtRel, false); err != nil {
		return done(withEvents("convert (read-back)", err, evs))
	}
	builtRaw, err := c.GetFile(ctx, builtRel)
	if err != nil {
		return done(err)
	}
	keep(rep.Controller+".built.L5X", builtRaw)
	if err := fbdReadBack(before, beforeRaw, builtRaw, d); err != nil {
		var rb *ReadBackError
		if o.Mode == BuildOnly && errors.As(err, &rb) {
			if dp.Refused == "" {
				dp.Refused = err.Error()
			}
			logf("%s", err)
			return done(nil)
		}
		return done(err)
	}
	logf("read back: the built project is the controller's, but for the plan")
	if o.Mode == BuildOnly {
		return done(nil)
	}
	built, err := l5x.Parse(builtRaw)
	if err != nil {
		return done(err)
	}
	return downloadBuilt(ctx, o, rep, rel, acdRel, true, l5x.LogicOf(built), d.verifySettings, upload, logf, done, nil)
}

// verifySettings names each setting the source states that the
// controller, uploaded after the download, does not hold.
func (d *fbdDownload) verifySettings(after *l5x.File) []string {
	tags := map[string]*l5x.Tag{}
	for _, t := range scopedTags(after) {
		tags[t.key] = t.tag
	}
	var out []string
	for _, c := range d.checks {
		t := tags[c.key]
		if t == nil {
			out = append(out, fmt.Sprintf("%s.%s: the controller has no tag %s", c.label, c.member, c.label))
			continue
		}
		if got, ok := memberValue(t.Value, c.member); !ok || !sameSetting(got, c.value) {
			out = append(out, fmt.Sprintf("%s.%s: the controller holds %q, the download sent %s", c.label, c.member, got, c.value))
		}
	}
	return out
}

// jsonString is v as JSON, for a token.
func jsonString(v any) (string, error) {
	raw, err := json.Marshal(v)
	return string(raw), err
}

// tagShell is a tag's element apart from its L5K and Decorated data:
// the attributes of its <Tag>, and each other child (Description,
// Comments, ProduceInfo, ConsumeInfo, a <Data> of another format) raw,
// whitespace collapsed.
type tagShell struct {
	attrs    map[string]string
	children []string // "Name: raw"
}

// tagShells is every controller- and program-scope tag's shell in doc.
func tagShells(doc []byte) (map[string]tagShell, error) {
	spans, err := tagSpans(doc)
	if err != nil {
		return nil, err
	}
	out := map[string]tagShell{}
	for _, s := range spans {
		raw := doc[s.start:s.end]
		dec := xml.NewDecoder(bytes.NewReader(raw))
		sh := tagShell{attrs: map[string]string{}}
		depth, childAt := 0, 0
		var child string
		for {
			off := int(dec.InputOffset())
			tok, err := dec.RawToken()
			if err != nil {
				break
			}
			switch t := tok.(type) {
			case xml.StartElement:
				depth++
				if depth == 1 {
					for _, a := range t.Attr {
						sh.attrs[a.Name.Local] = a.Value
					}
				}
				if depth == 2 {
					child, childAt = t.Name.Local, off
					if child == "Data" {
						for _, a := range t.Attr {
							if a.Name.Local == "Format" && (a.Value == "L5K" || a.Value == "Decorated") {
								child = "" // the values, compared by sameValue and sameWords
							}
						}
					}
				}
			case xml.EndElement:
				if depth == 2 && child != "" {
					body := strings.Join(strings.Fields(string(raw[childAt:int(dec.InputOffset())])), " ")
					sh.children = append(sh.children, child+": "+body)
				}
				depth--
			}
		}
		sort.Strings(sh.children)
		out[s.key] = sh
	}
	return out, nil
}

// shellDiff names how a tag's shell changed between two exports.
func shellDiff(label string, a, b tagShell) []string {
	var out []string
	for _, k := range sortedKeys(a.attrs, b.attrs) {
		x, xok := a.attrs[k]
		y, yok := b.attrs[k]
		switch {
		case !yok:
			out = append(out, fmt.Sprintf("tag %s: its %s (%s) is gone", label, k, x))
		case !xok:
			out = append(out, fmt.Sprintf("tag %s: it has a %s (%s) it did not have", label, k, y))
		case x != y:
			out = append(out, fmt.Sprintf("tag %s: its %s changed (%s → %s)", label, k, x, y))
		}
	}
	if !reflect.DeepEqual(a.children, b.children) {
		names := map[string]bool{}
		x := map[string]bool{}
		for _, c := range a.children {
			x[c] = true
		}
		y := map[string]bool{}
		for _, c := range b.children {
			y[c] = true
		}
		for c := range x {
			if !y[c] {
				n, _, _ := strings.Cut(c, ":")
				names[n] = true
			}
		}
		for c := range y {
			if !x[c] {
				n, _, _ := strings.Cut(c, ":")
				names[n] = true
			}
		}
		var ns []string
		for n := range names {
			ns = append(ns, n)
		}
		sort.Strings(ns)
		out = append(out, fmt.Sprintf("tag %s: its %s changed", label, strings.Join(ns, ", ")))
	}
	return out
}

// valueCovers says every member want states is in got, the same, for a
// value of the declared type typ (as sameValueT: an LREAL compares as the
// 64-bit float it is, a member by the type r finds for it).
func valueCovers(want, got any, typ string, r *typeRes) bool {
	switch x := want.(type) {
	case map[string]any:
		y, ok := got.(map[string]any)
		if !ok {
			return false
		}
		for k, v := range x {
			w, ok := y[k]
			if !ok {
				for gk, gv := range y {
					if strings.EqualFold(gk, k) {
						w, ok = gv, true
					}
				}
			}
			if !ok || !valueCovers(v, w, r.member(typ, k), r) {
				return false
			}
		}
		return true
	case []any:
		y, ok := got.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !valueCovers(x[i], y[i], typ, r) {
				return false
			}
		}
		return true
	}
	return sameValueT(want, got, typ, r)
}

// coverDiff names the members of want got does not hold: "PRE 5000 →
// 0", the project's value first.
func coverDiff(want, got any, typ string, r *typeRes) string {
	x, xok := want.(map[string]any)
	y, yok := got.(map[string]any)
	if !xok || !yok {
		return fmt.Sprintf("%s → %s", scalarText(want), scalarText(got))
	}
	var out []string
	for _, k := range sortedKeys(x, x) {
		var w any
		for gk, gv := range y {
			if strings.EqualFold(gk, k) {
				w = gv
			}
		}
		if !valueCovers(x[k], w, r.member(typ, k), r) {
			out = append(out, fmt.Sprintf("%s %s → %s", k, scalarText(x[k]), scalarText(w)))
		}
	}
	return strings.Join(out, ", ")
}
