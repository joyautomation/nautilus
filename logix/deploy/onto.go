package deploy

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/diff"
	"github.com/joyautomation/nautilus/logix/writer"
)

// Writing a project onto the controller's own export.
//
// A Logix program of several routines is never written from nothing: the
// controller holds things the project does not carry. So the project is
// compared with an upload, routine by routine (logix/diff judges), and only
// what the project changed goes onto the upload. Every other byte stays the
// controller's.
//
// What may go: routines, tags the controller does not have, and block
// settings the source states (a timer's literal preset). Anything else that
// differs (a data type, an Add-On Instruction, a module, the task, a retyped
// tag) refuses the plan by name. Nothing is ever removed: what only the
// upload has is kept, and named.
//
// Who changed a routine is the base's to say (base.go): it holds each
// routine's fingerprint as the controller and as the project had it, at the
// import and, when the controller holds just that, at the last write.
//
//	the project changed it, the controller did not    sent
//	the controller changed it, the project did not    never sent, named
//	both changed it, to different code or comments    refused
//	both hold the same                                nothing to do
//	neither changed it, yet they differ               not sent, named
//	no base for it                                    refused, unless named in Overwrite
//	it cannot be compared                             never sent, named
//	no routine, and differs as it did at the import   not sent, named
//	no routine, and either side changed it            refused
//
// What the project has and the upload lacks is new when the base says the
// controller never had it, and deleted on the controller when it had.
// Without that record a routine is refused until it is named.
//
// The tags' values are not compared: an upload of a running controller
// holds the plant's, and the write keeps them.

// Setting is a block setting one routine's source states.
type Setting struct {
	Routine string // "Program/Routine"
	writer.CodeValue
}

// OntoInput is what a plan is made of.
type OntoInput struct {
	// Upload is the controller's export, whole.
	Upload []byte
	// Pieces are the project's renders, and Options what the caller knows
	// about them (logix/diff).
	Pieces  []diff.Piece
	Options diff.Options
	// Unrendered are the project's routines the writer refused, with its
	// reason, by "Program/Routine".
	Unrendered map[string]string
	// Incomplete are the routines the import did not carry whole, or that
	// need a block it did not, by "Program/Routine". Such a routine is never
	// sent, by whatever name it is asked for: the controller's stays and is
	// named.
	Incomplete map[string]Incomplete
	Settings   []Setting
	// Base is nil for a project without one.
	Base *Base
	// Overwrite names the routines ("Program/Routine") and settings
	// ("Program.Tag.PRE") to send although the base cannot say who changed
	// them. It never sends one the controller changed.
	Overwrite []string
	// Only, when set, is the one routine ("Program/Routine") the plan may
	// send, as an online edit does. Every other difference that is a
	// routine's, a tag's or a setting's is listed in NotSent with its
	// reason, whoever made it, and refuses nothing; but for a new program
	// tag the routine names, which it may make (onlinetag.go). What differs beyond
	// them (a type, an Add-On Instruction, a module, the task) and a
	// routine that cannot be compared still refuse the plan.
	Only string
	// Online says the plan is an online edit's, which nobody looks at in
	// between: what may have been taken back on the controller goes only
	// when Overwrite names it.
	Online bool
	// OnlineNew are the types a plan for Only may make a new program tag
	// of, by "TYPE/LANGUAGE" of the routine ("DINT/ST", "TIMER/RLL"): each
	// measured on a controller (onlinetag.go).
	OnlineNew map[string]bool
}

// OntoItem is one thing a plan names, and why.
type OntoItem struct {
	Name    string
	Details []string
}

func (i OntoItem) String() string {
	if len(i.Details) == 0 {
		return i.Name
	}
	return i.Name + ": " + strings.Join(i.Details, "; ")
}

// OntoPlan is what goes onto the upload, and what does not.
type OntoPlan struct {
	Replace  []OntoItem // routines the upload has, with what differs
	Add      []OntoItem // routines it does not have
	Tags     []OntoItem // tags it does not have
	Settings []OntoItem // block settings, "from → to"
	// NotSent differ and stay as the controller has them.
	NotSent []OntoItem
	// Differing are no routines, differ, and did so at the import: neither
	// side has changed them since. The controller's stay.
	Differing []OntoItem
	// Kept is only in the upload, or could not be compared.
	Kept []OntoItem
	// Refusals are why nothing may be sent.
	Refusals []string

	in      OntoInput
	uf      *l5x.File         // the controller's export
	bodies  map[string][]byte // folded routine → its element, for Replace and Add
	sums    map[string]string // folded routine → its fingerprint in the result
	ours    map[string]string // folded routine → the project's fingerprint
	docs    struct{ up, pr map[string][]string }
	gone    struct{ routines, tags []string } // of the project's, not on the controller and not sent
	tags    map[string][]byte                 // tagKey → a new tag's element
	parked  []string                          // new tags of Only's program, for takeOnline
	made    map[string]bool                   // folded tags a refused online import made all the same
	aliases map[string]string                 // a new tag → what it is an alias for, "" for none
	patches map[string][]byte                 // tagKey → an existing tag's element, its settings changed
	want    []settingCheck
	sent    [][2]string // each setting sent: its name and value
	// carriers say which unchanged routines a download sends again, to carry
	// a setting no changed routine names (downloadPartials).
	carriers []string
	// along are the controller's alias tags a download's partials carry.
	along []string
	mine  map[string]diff.RoutineSum // what the project holds
	// What the controller holds, for TakeLoaded.
	theirs struct {
		routines map[string]diff.RoutineSum
		tags     map[string]bool   // folded, as BaseNames spells them
		settings map[string]string // folded setting → the value sent, where the controller holds it
	}
}

// NewBase is a base for what the plan was made of: the upload's controller.
func (p *OntoPlan) NewBase() *Base {
	b := NewBase()
	b.MadeFrom(p.uf)
	return b
}

// Empty says the plan changes nothing.
func (p *OntoPlan) Empty() bool {
	return len(p.Replace)+len(p.Add)+len(p.Tags)+len(p.Settings) == 0
}

// OntoRefusedError is a plan that may not be sent.
type OntoRefusedError struct {
	Reasons []string
	Online  bool // an online edit's plan
}

func (e *OntoRefusedError) Error() string {
	if e.Online {
		return fmt.Sprintf("online edit refused, nothing sent: %s", strings.Join(e.Reasons, "; "))
	}
	return fmt.Sprintf("%d reason(s) not to write this project onto the controller's export: %s", len(e.Reasons), strings.Join(e.Reasons, "; "))
}

// PieceFingerprints is the fingerprint of every routine the renders hold, by
// folded "program/routine".
func PieceFingerprints(pieces []diff.Piece) (map[string]diff.RoutineSum, error) {
	out := map[string]diff.RoutineSum{}
	for _, pc := range pieces {
		if pc.Part == diff.PartDecls {
			continue
		}
		sums, err := diff.Fingerprints(pc.XML)
		if err != nil {
			return nil, err
		}
		for k, s := range sums {
			if prev, ok := out[k]; ok && prev.Sum != s.Sum {
				s = diff.RoutineSum{Name: s.Name, Why: "two renders of the project hold it differently"}
			}
			out[k] = s
		}
	}
	return out, nil
}

// PlanOnto compares the project with the upload and says what goes onto it.
// An error is an input that does not read; a plan that may not be sent has
// Refusals.
func PlanOnto(in OntoInput) (*OntoPlan, error) {
	uf, err := l5x.Parse(in.Upload)
	if err != nil {
		return nil, fmt.Errorf("the controller's export: %w", err)
	}
	if uf.Controller == nil || uf.Partial() {
		return nil, errors.New("the controller's export is not a whole project (TargetType Controller): upload the whole controller")
	}
	opts := in.Options
	opts.IgnoreValues = true
	rep, err := diff.CompareRenders(in.Upload, in.Pieces, opts)
	if err != nil {
		return nil, err
	}
	up, err := diff.Fingerprints(in.Upload)
	if err != nil {
		return nil, fmt.Errorf("the controller's export: %w", err)
	}
	pr, err := PieceFingerprints(in.Pieces)
	if err != nil {
		return nil, err
	}
	p := &OntoPlan{in: in, mine: pr, bodies: map[string][]byte{}, sums: map[string]string{}, ours: map[string]string{}, tags: map[string][]byte{}, aliases: map[string]string{}, patches: map[string][]byte{}, made: map[string]bool{}}
	p.uf = uf
	p.theirs.routines, p.theirs.tags, p.theirs.settings = up, map[string]bool{}, map[string]string{}
	for _, t := range scopedTags(uf) {
		p.theirs.tags[strings.TrimPrefix(strings.ReplaceAll(t.key, "/", "."), ".")] = true
	}
	if p.docs.up, err = diff.Documentation(in.Upload); err != nil {
		return nil, fmt.Errorf("the controller's export: %w", err)
	}
	if p.docs.pr, err = pieceDocs(in.Pieces); err != nil {
		return nil, err
	}
	overwrite := map[string]bool{} // folded → used
	for _, n := range in.Overwrite {
		overwrite[strings.ToLower(n)] = false
	}
	held := map[string]string{} // folded routine → why its settings stay too
	for name, why := range in.Unrendered {
		p.refuse("routine %s cannot be written: %s", name, why)
		held[strings.ToLower(name)] = "refused"
	}
	for _, name := range sortedNames(in.Incomplete) {
		key := strings.ToLower(name)
		why := in.Incomplete[name].String()
		held[key] = why
		if _, named := overwrite[key]; named {
			overwrite[key] = true
			p.refuse("overwrite %s: %s, so it is never written (%s)", name, why, in.Incomplete[name].Why)
			continue
		}
		p.NotSent = append(p.NotSent, OntoItem{"routine " + name, []string{why + ", so a change in the project is not sent either: " + in.Incomplete[name].Why}})
		if _, there := up[key]; !there {
			p.gone.routines = append(p.gone.routines, name)
		}
	}
	seen := map[string]bool{}
	for _, it := range rep.Items {
		key := strings.ToLower(it.Name)
		if it.Kind == "routine" && !strings.HasPrefix(key, "aoi:") {
			seen[key] = true
			if _, bad := held[key]; bad {
				continue // unrendered or incomplete: said above
			}
			if !it.InProject {
				p.keep(it)
				continue
			}
			_, named := overwrite[key]
			if named {
				overwrite[key] = true
				if in.Only != "" && !strings.EqualFold(it.Name, in.Only) {
					p.refuse("overwrite %s: this edit sends %s only", it.Name, in.Only)
				}
			}
			if why := p.routine(it, up[key], pr[key], named); why != "" {
				held[key] = why
			}
			continue
		}
		p.other(it)
	}
	p.textOnly(rep.Items)
	for k, s := range pr {
		if !seen[k] {
			p.refuse("routine %s is in the project and was not compared", s.Name)
		}
	}
	if err := p.takeRoutines(uf); err != nil {
		return nil, err
	}
	p.takeOnline()
	if err := p.takeTags(); err != nil {
		return nil, err
	}
	p.checkGone(uf)
	if err := p.checkHiding(uf, rep.Items); err != nil {
		return nil, err
	}
	if err := p.takeSettings(uf, held, overwrite); err != nil {
		return nil, err
	}
	for _, n := range in.Overwrite {
		if !overwrite[strings.ToLower(n)] {
			p.refuse("overwrite %s: the project has no routine or stated setting of that name that the controller has too", n)
		}
	}
	return p, nil
}

// Incomplete is why a routine is not whole in the project.
type Incomplete struct {
	// Blocks are the library blocks it needs that the import did not carry
	// whole; none when it is the routine's own source.
	Blocks []string
	Why    string // the writer's refusal
}

func (i Incomplete) String() string {
	if len(i.Blocks) == 0 {
		return "the import did not carry it whole"
	}
	return "it needs " + strings.Join(i.Blocks, ", ") + ", which the import did not carry whole"
}

func (p *OntoPlan) refuse(format string, a ...any) {
	p.Refusals = append(p.Refusals, fmt.Sprintf(format, a...))
}

func (p *OntoPlan) keep(it diff.Item) {
	p.Kept = append(p.Kept, OntoItem{it.Kind + " " + it.Name, it.Details})
}

const controllerMoved = "changed on the controller since the import"

// What the last write sent and the controller does not hold: the write was
// never loaded, or somebody took it back on the controller. The two look
// the same, so the plan says it.
const (
	sentAndChanged = "the last write held it too: if that was loaded, it was changed on the controller since"
	sentAndDeleted = "the last write held it too: if that was loaded, it was deleted on the controller since"
)

// importAgain is the way out of a controller's change, for one routine.
func importAgain(name string) string {
	return "import it again (which writes every source file of the project again, with your other edits in them), or merge it by hand and accept the controller's (naut logix base --accept " + name + " --from <a fresh upload>)"
}

// routine decides one routine the project holds. The answer is why its
// settings stay on the controller too, "" when they may go.
func (p *OntoPlan) routine(it diff.Item, up, pr diff.RoutineSum, overwrite bool) string {
	if other := p.in.Only != "" && !strings.EqualFold(it.Name, p.in.Only); other {
		return p.otherRoutine(it, up, pr)
	}
	if it.Verdict == diff.Same {
		return ""
	}
	key := strings.ToLower(it.Name)
	base, known := p.in.Base.since(it.Name, up.Sum)
	var sentBefore []string
	if _, e, ok := p.in.Base.routine(it.Name); ok && e.Sent != nil && it.InUpload && e.Sent.Controller != up.Sum {
		sentBefore = []string{sentAndChanged}
	}
	ctrlMoved := known && up.Sum != base.Controller
	projMoved := known && (base.Project == "" || pr.Sum != base.Project)
	again := importAgain(it.Name)
	send := func(to *[]OntoItem, more ...string) string {
		*to = append(*to, OntoItem{it.Name, append(slices.Clone(it.Details), more...)})
		p.sums[key], p.ours[key] = pr.Sum, pr.Sum
		return ""
	}
	stay := func(why string) string {
		p.NotSent = append(p.NotSent, OntoItem{"routine " + it.Name, append([]string{why}, it.Details...)})
		if !it.InUpload {
			p.gone.routines = append(p.gone.routines, it.Name)
		}
		return why
	}
	blind := ""
	switch {
	case pr.Sum == "":
		blind = pr.Why
	case it.InUpload && up.Sum == "":
		blind = up.Why
	case it.InUpload && it.Verdict == diff.Refused:
		blind = "the comparison claims nothing about it"
	}
	if blind != "" {
		if overwrite {
			p.refuse("overwrite %s: it cannot be compared, so it is never written (%s)", it.Name, blind)
			return "refused"
		}
		stay("cannot be compared, so a change in the project is not sent either: " + blind)
		return "not compared"
	}
	if !it.InUpload {
		switch {
		case !known && (overwrite || p.in.Base.neverHad(it.Name)):
			if _, e, ok := p.in.Base.routine(it.Name); ok && e.Sent != nil {
				return send(&p.Add, sentAndDeleted)
			}
			return send(&p.Add)
		case !known:
			p.refuse("routine %s is not on the controller, and this project has no record whether the controller had it at the import, so whether it is new here or was deleted there is not known: to write it, name it: --overwrite %s", it.Name, it.Name)
			return "refused"
		case projMoved:
			p.refuse("routine %s is gone from the controller, and the project changed it: %s", it.Name, again)
			return "refused"
		case overwrite:
			p.refuse("overwrite %s: it is gone from the controller; %s", it.Name, again)
			return "refused"
		}
		return stay("gone from the controller since the import: " + again)
	}
	if overwrite && ctrlMoved {
		p.refuse("overwrite %s: it %s; %s", it.Name, controllerMoved, again)
		return "refused"
	}
	both := func() string {
		p.refuse("routine %s was changed in the project and on the controller (%s): %s", it.Name, strings.Join(it.Details, "; "), again)
		return "refused"
	}
	// takenBack is a routine an online edit would send over what may be
	// somebody's choice: the project's was sent before, and the controller
	// holds the version from before that.
	takenBack := func() string {
		p.refuse("routine %s was sent before, by a write or an online edit, and the controller holds the version from before that (%s): it never took, or somebody took it back on the controller. Find out which, then name it to send the project's: --overwrite %s", it.Name, strings.Join(it.Details, "; "), it.Name)
		return "refused"
	}
	// putBack is the mirror of it: the controller holds what was sent, and
	// the project the version from before that. Its owner took the edit back,
	// or the edit never took and somebody made the same one on the
	// controller by hand.
	putBack := func() string {
		p.refuse("routine %s is in the project as it was before the last write or online edit of it, and the controller holds what that one sent (%s). Taken back in the project: name it to send that, --overwrite %s. Made on the controller by hand: %s", it.Name, strings.Join(it.Details, "; "), it.Name, again)
		return "refused"
	}
	unasked := p.in.Online && len(sentBefore) > 0 && !overwrite
	back := p.in.Online && !overwrite && p.putBack(p.in.Base, it.Name)
	if it.Verdict == diff.EquivalentText {
		// The same code, spelled or commented differently. An edit of the
		// project's goes. Anything else stays and is named, but for what the
		// import itself left different; the code is one, so a block setting
		// the project changed may go all the same.
		switch {
		case overwrite || known && base.Project != "" && projMoved && !ctrlMoved:
			switch {
			case unasked:
				return takenBack()
			case back:
				return putBack()
			}
			return send(&p.Replace, sentBefore...)
		case !known || base.Project == "" && !ctrlMoved:
			stay("only its text differs, and this project has no record of who changed it (to send the project's: --overwrite " + it.Name + ")")
		case ctrlMoved && projMoved:
			if len(without(p.docs.pr[key], p.docs.up[key])) > 0 {
				return both()
			}
			stay("changed in the project and on the controller, to the same code; only its text differs")
		case ctrlMoved:
			stay(controllerMoved + ", only its text: " + again)
		}
		return ""
	}
	switch {
	case !known && !overwrite:
		p.refuse("routine %s differs, and this project has no record of what the controller held at the import, so whether the project or the controller changed it is not known (%s): look at the difference (naut logix diff), then name it: --overwrite %s", it.Name, strings.Join(it.Details, "; "), it.Name)
		return "refused"
	case ctrlMoved && projMoved:
		return both()
	case ctrlMoved:
		return stay(controllerMoved + ": " + again)
	case known && !projMoved && !overwrite:
		return stay("differs, though neither the project nor the controller changed it since the import (to send the project's: --overwrite " + it.Name + ")")
	case unasked:
		return takenBack()
	case back:
		return putBack()
	}
	return send(&p.Replace, sentBefore...)
}

// putBack says only the note of an earlier write makes the controller's
// routine the project's own, while the project holds the version from before
// that write. Who made the two differ is then not known.
func (p *OntoPlan) putBack(b *Base, name string) bool {
	_, e, ok := b.routine(name)
	k := strings.ToLower(name)
	return ok && e.Sent != nil && e.Sent.Controller != "" && p.theirs.routines[k].Sum == e.Sent.Controller &&
		e.Project != "" && e.Project != e.Sent.Project && p.mine[k].Sum == e.Project
}

// notThisEdit is why a routine's settings stay when the plan is for another.
const notThisEdit = "not part of this edit"

// otherRoutine lists a routine the project holds and a plan for another one
// (Only) leaves alone. What it is, the one table says (routine); whatever
// that would do or refuse, here it is only named. Nothing settles it: the
// next plan finds it as it is.
func (p *OntoPlan) otherRoutine(it diff.Item, up, pr diff.RoutineSum) string {
	q := &OntoPlan{in: p.in, sums: map[string]string{}, ours: map[string]string{}, docs: p.docs, mine: p.mine, theirs: p.theirs}
	q.in.Only = ""
	q.routine(it, up, pr, false)
	list := func(details ...string) {
		p.NotSent = append(p.NotSent, OntoItem{"routine " + it.Name, details})
	}
	for _, r := range q.Refusals {
		list(strings.TrimPrefix(r, "routine "+it.Name+" "))
	}
	for _, r := range q.Replace {
		list(append([]string{"changed in the project"}, r.Details...)...)
	}
	for _, r := range q.Add {
		list(append([]string{"new in the project, and not on the controller"}, r.Details...)...)
	}
	p.NotSent = append(p.NotSent, q.NotSent...)
	if !it.InUpload {
		p.gone.routines = append(p.gone.routines, it.Name) // a call of it would not load
	}
	return notThisEdit
}

// pieceDocs is the renders' documentation, by folded "program/routine".
func pieceDocs(pieces []diff.Piece) (map[string][]string, error) {
	out := map[string][]string{}
	for _, pc := range pieces {
		if pc.Part == diff.PartDecls {
			continue
		}
		docs, err := diff.Documentation(pc.XML)
		if err != nil {
			return nil, err
		}
		for k, d := range docs {
			if _, dup := out[k]; !dup {
				out[k] = d
			}
		}
	}
	return out, nil
}

// without is a minus b, each of b's once.
func without(a, b []string) (out []string) {
	left := map[string]int{}
	for _, s := range b {
		left[s]++
	}
	for _, s := range a {
		if left[s] > 0 {
			left[s]--
			continue
		}
		out = append(out, s)
	}
	return out
}

// textOnly names what differs in its text alone and is no program routine:
// a tag's description, an Add-On Instruction's comments. It is not written,
// whoever changed it.
func (p *OntoPlan) textOnly(items []diff.Item) {
	var aois []string
	for _, it := range items {
		aoi := strings.HasPrefix(strings.ToLower(it.Name), "aoi:")
		switch {
		case it.OnlyOff: // off either way: nothing of the project's is left out
		case it.Verdict != diff.EquivalentText || !it.InUpload || !it.InProject || it.Kind == "routine" && !aoi:
		case aoi || it.Kind == "aoi":
			name := strings.TrimPrefix(it.Name, "AOI:")
			if i := strings.IndexAny(name, "./"); i >= 0 {
				name = name[:i]
			}
			if !slices.Contains(aois, name) {
				aois = append(aois, name)
			}
		default:
			p.NotSent = append(p.NotSent, OntoItem{it.Kind + " " + it.Name, append([]string{"only its text differs, and that is changed in Studio"}, it.Details...)})
		}
	}
	if len(aois) > 0 {
		p.NotSent = append(p.NotSent, OntoItem{"Add-On Instructions", []string{"only their text differs (naut logix diff shows it), and that is changed in Studio: " + strings.Join(aois, ", ")}})
	}
}

// reWord is an identifier as it stands in logic, with what it is qualified
// by: "Tag", "Tag.Member", "\\Program.Tag", "Local:1:I.Data", "16#ff".
var reWord = regexp.MustCompile(`[A-Za-z0-9_:#$.\\]+`)

// reSTComment is a comment that begins and ends in one ST line.
var reSTComment = regexp.MustCompile(`(?s)\(\*.*?\*\)|/\*.*?\*/|//[^\n]*`)

// names are the tags and routines a routine's element names in its code,
// folded: not in its comments.
func names(el []byte) map[string]bool {
	out := map[string]bool{}
	add := func(s string) {
		for _, w := range reWord.FindAllString(s, -1) {
			w, _, _ = strings.Cut(w, ".")
			out[strings.ToLower(w)] = true
		}
	}
	dec := xml.NewDecoder(bytes.NewReader(el))
	text := 0 // within documentation
	st := false
	for {
		tok, err := dec.Token()
		if err != nil {
			return out
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "Comment", "Description", "TextBox":
				text++
			case "STContent":
				st = true
			}
			for _, a := range t.Attr {
				switch a.Name.Local {
				case "Operand", "Argument", "Routine", "AliasFor", "In", "Ret": // In, Ret: an FBD JSR's, SBR's, RET's parameters
					add(a.Value)
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "Comment", "Description", "TextBox":
				text--
			}
		case xml.CharData:
			s := string(t)
			if st {
				s = reSTComment.ReplaceAllString(s, " ")
			}
			if text == 0 {
				add(s)
			}
		}
	}
}

// checkGone refuses to send a routine, or an alias, that needs what the
// controller does not have and this plan does not add.
func (p *OntoPlan) checkGone(uf *l5x.File) {
	if len(p.gone.routines)+len(p.gone.tags) == 0 {
		return
	}
	has := map[string]bool{}
	for _, t := range scopedTags(uf) {
		has[t.key] = true
	}
	// needs refuses for each gone tag that used names, seen from scope (a
	// program, or "" for the controller's).
	needs := func(who, scope string, used map[string]bool) {
		for _, g := range p.gone.tags {
			of, tag, scoped := strings.Cut(g, ".")
			if !scoped {
				of, tag = "", g
			}
			if !used[strings.ToLower(tag)] || scoped && !strings.EqualFold(of, scope) || !scoped && scope != "" && has[tagKey(scope, tag)] {
				continue
			}
			p.refuse("%s uses tag %s, which is gone from the controller since the import: take it out of the project, or accept that it is gone (%s) and the next write adds it again", who, g, acceptTag(g))
		}
	}
	for _, list := range [][]OntoItem{p.Replace, p.Add} {
		for _, it := range list {
			prog, _, _ := strings.Cut(it.Name, "/")
			used := names(p.bodies[strings.ToLower(it.Name)])
			for _, g := range p.gone.routines {
				if of, rout, _ := strings.Cut(g, "/"); strings.EqualFold(of, prog) && used[strings.ToLower(rout)] {
					p.refuse("routine %s names routine %s, which the controller does not have and this write does not add (see what is NOT sent)", it.Name, g)
				}
			}
			needs("routine "+it.Name, prog, used)
		}
	}
	for _, it := range p.Tags {
		if to := p.aliases[it.Name]; to != "" {
			scope, _, scoped := strings.Cut(it.Name, ".")
			if !scoped {
				scope = ""
			}
			needs("tag "+it.Name+" (an alias)", scope, names([]byte(`<a AliasFor="`+to+`"/>`)))
		}
	}
}

// checkHiding refuses a new program tag of a controller tag's name while
// something of that program means the controller's: Logix looks in the program
// first. That is an alias of the program, and a routine of it as it will
// stand, unless its file declares the name itself, so that its render has the
// program's tag. Online, a routine not sent counts by its text on the
// controller, which meant the controller's tag: which one Logix gives it after
// the edit is not measured. (A file that names both is refused by the writer.) An alias
// for the name is the same text before and after, so no read-back sees it.
func (p *OntoPlan) checkHiding(uf *l5x.File, items []diff.Item) error {
	ctl := map[string]string{} // folded → the controller tag's name
	for _, t := range uf.Controller.Tags {
		ctl[strings.ToLower(t.Name)] = t.Name
	}
	type hiding struct{ it, prog, tag string }
	var hide []hiding
	for _, it := range p.Tags {
		if _, _, scoped := strings.Cut(it.Name, "."); !scoped {
			ctl[strings.ToLower(it.Name)] = it.Name
		}
	}
	for _, it := range p.Tags {
		if prog, tag, scoped := strings.Cut(it.Name, "."); scoped && ctl[strings.ToLower(tag)] != "" {
			hide = append(hide, hiding{it.Name, prog, strings.ToLower(tag)})
		}
	}
	if len(hide) == 0 {
		return nil
	}
	l, err := layoutOf(p.in.Upload)
	if err != nil {
		return fmt.Errorf("the controller's export: %w", err)
	}
	same := map[string]bool{} // folded routines the two sides hold alike
	for _, it := range items {
		if it.Kind == "routine" && it.Verdict <= diff.EquivalentText {
			same[strings.ToLower(it.Name)] = true
		}
	}
	own := map[string]map[string]bool{} // folded routine → the program tags its render has
	for _, pc := range p.in.Pieces {
		if pc.Part == diff.PartDecls {
			continue // a placeholder's
		}
		f, err := l5x.Parse(pc.XML)
		if err != nil {
			return err
		}
		if f.Controller == nil {
			continue
		}
		for _, pg := range f.Controller.Programs {
			tags := map[string]bool{}
			for _, t := range pg.Tags {
				tags[strings.ToLower(t.Name)] = true
			}
			for _, r := range pg.Routines {
				own[strings.ToLower(pg.Name+"/"+r.Name)] = tags
			}
		}
	}
	for _, h := range hide {
		var who []string
		for _, t := range scopedTags(uf) {
			if t.tag.TagType == "Alias" && strings.EqualFold(t.tag.Scope, h.prog) && names([]byte(`<a AliasFor="` + t.tag.AliasFor + `"/>`))[h.tag] {
				who = append(who, fmt.Sprintf("alias tag %s (for %s)", tagName(t.tag), t.tag.AliasFor))
			}
		}
		means := func(name string, body []byte, declares bool) {
			if !declares && names(body)[h.tag] {
				who = append(who, "routine "+name)
			}
		}
		for _, pg := range uf.Controller.Programs {
			if !strings.EqualFold(pg.Name, h.prog) {
				continue
			}
			for _, r := range pg.Routines {
				name := pg.Name + "/" + r.Name
				key := strings.ToLower(name)
				if body := p.bodies[key]; body != nil {
					means(name, body, own[key][h.tag])
				} else if s, ok := l.routines[key]; ok {
					// Online it is not sent: its text on the controller
					// meant the controller's tag, whatever its file says.
					means(name, p.in.Upload[s.start:s.end], same[key] && own[key][h.tag] && p.in.Only == "")
				}
			}
		}
		for _, it := range p.Add {
			if prog, _, _ := strings.Cut(it.Name, "/"); strings.EqualFold(prog, h.prog) {
				key := strings.ToLower(it.Name)
				means(it.Name, p.bodies[key], own[key][h.tag])
			}
		}
		if p.in.Only != "" {
			who = append(who, p.hidingOnline(uf, l, h.it, h.prog, h.tag, ctl[h.tag])...)
		}
		if len(who) > 0 {
			way := ""
			if p.in.Only != "" {
				way = ", or download"
			}
			p.refuse("new tag %s has the name of the controller's tag %s, and in program %s these mean the controller's: %s. Logix looks in the program first, so they could come to mean the new tag; give the new tag another name%s", h.it, ctl[h.tag], h.prog, strings.Join(who, ", "), way)
		}
	}
	return nil
}

func acceptTag(name string) string {
	return "naut logix base --accept " + name + " --from <a fresh upload>"
}

// other decides everything that is no program routine.
func (p *OntoPlan) other(it diff.Item) {
	if it.Kind == "udt-member" || it.Kind == "aoi-param" {
		return // its type's item says it
	}
	aoi := strings.HasPrefix(strings.ToLower(it.Name), "aoi:")
	switch {
	case !it.InProject:
		if it.Verdict != diff.Same { // also what an Add-On Instruction gained
			p.keep(it)
		}
	case !it.InUpload && it.Kind == "tag" && !aoi:
		had, known := p.in.Base.hadTag(it.Name)
		if had {
			p.gone.tags = append(p.gone.tags, it.Name)
			p.NotSent = append(p.NotSent, OntoItem{"tag " + it.Name, []string{"gone from the controller since the import (to have the next write add it again: " + acceptTag(it.Name) + ")"}})
			return
		}
		if p.in.Only != "" {
			if why, parked := p.newOnline(it.Name); !parked {
				p.NotSent = append(p.NotSent, OntoItem{"tag " + it.Name, slices.DeleteFunc([]string{"not on the controller", why}, func(s string) bool { return s == "" })})
			}
			return
		}
		t := OntoItem{Name: it.Name}
		switch {
		case p.in.Base.sentTag(it.Name):
			t.Details = []string{sentAndDeleted}
		case !known:
			t.Details = []string{"this project has no record of the controller's tags at the import: it may have been deleted on the controller"}
		}
		p.Tags = append(p.Tags, t)
	case it.Verdict == diff.Same || it.Verdict == diff.EquivalentText: // textOnly names the second
	default:
		p.differs(it)
	}
}

// differs decides an item that is no routine and is not the same: nothing
// writes it, so a change to it since the import stands in the way. The
// project's would be left out, and the controller's may be what a routine
// this plan sends does not expect. One that differed at the import, with
// both sides as they were then, is nobody's change: the import does not
// carry everything. That holds for a REFUSED item too: its fingerprints are
// of the two sides as they stand, not of the verdict.
func (p *OntoPlan) differs(it diff.Item) {
	const only = "only routines, new tags and block settings are written onto a controller's export"
	name := it.Kind + " " + it.Name
	what := strings.Join(it.Details, "; ")
	var was BaseItem
	known, looked := false, false
	newTarget := "" // what to do about an alias the project names another target for
	if slices.ContainsFunc(it.Details, func(d string) bool { return strings.HasPrefix(d, "alias target: ") }) {
		newTarget = "; for the project's target, change the alias in Studio and import the controller again"
	}
	blind := it.UploadSum == "" || it.ProjectSum == ""
	if b := p.in.Base; b != nil {
		_, was, known = find(b.Differing, name)
		known = known && !blind && was.Controller != "" && was.Project != "" // an emptied entry is no record
		looked = b.Differing != nil
	}
	// A base an older naut made recorded an ST block's body as the tree wrote
	// it: that side is unchanged too.
	ours, theirs := was.Project == it.ProjectSum || it.OlderProjectSum != "" && was.Project == it.OlderProjectSum, was.Controller == it.UploadSum
	switch {
	case known && ours && theirs:
		p.Differing = append(p.Differing, OntoItem{name, it.Details})
	case known && theirs:
		p.refuse("%s: %s; the project changed it since the import, and %s: put the project back, or change it in Studio%s", name, what, only, newTarget)
	case known && ours:
		p.refuse("%s: %s; it was %s: import the controller again", name, what, controllerMoved)
	case known:
		p.refuse("%s: %s; both the project and the controller changed it since the import, and %s: change it in Studio and import again", name, what, only)
	case blind && it.InUpload && it.InProject:
		p.refuse("%s: %s; it has no fingerprint, so nobody can tell whether it changed since the import, and %s: make the two the same, here or in Studio", name, what, only)
	case looked:
		p.refuse("%s: %s; the project or the controller changed it since the import, and %s: put the project back, or import again if it was the controller%s", name, what, only, newTarget)
	default:
		p.refuse("%s: %s; this project has no record of whether it differed at the import, and %s: import again, or put the project back%s", name, what, only, newTarget)
	}
}

// takeRoutines takes each planned routine's element out of the render the
// comparison judged.
func (p *OntoPlan) takeRoutines(uf *l5x.File) error {
	type render struct {
		el  []byte
		doc []byte // the render it stands in
		at  box
	}
	found := map[string]render{}
	fbd := map[string]bool{} // an FBD program file's, not the record's dispatcher
	for _, pc := range p.in.Pieces {
		if pc.Part == diff.PartDecls {
			continue
		}
		l, err := layoutOf(pc.XML)
		if err != nil {
			return err
		}
		for k, s := range l.routines {
			if _, dup := found[k]; !dup {
				found[k] = render{pc.XML[s.start:s.end], pc.XML, s}
				fbd[k] = pc.Part == diff.PartProgram
			}
		}
	}
	theirs, err := layoutOf(p.in.Upload)
	if err != nil {
		return fmt.Errorf("the controller's export: %w", err)
	}
	types := map[string]string{}
	spelled := map[string]string{}
	for _, pg := range uf.Controller.Programs {
		spelled[strings.ToLower(pg.Name)] = pg.Name
		for _, r := range pg.Routines {
			k := strings.ToLower(pg.Name + "/" + r.Name)
			types[k], spelled[k] = r.Type, r.Name
		}
	}
	eol := lineEnding(p.in.Upload)
	for _, list := range [][]OntoItem{p.Replace, p.Add} {
		for i, it := range list {
			k := strings.ToLower(it.Name)
			f, ok := found[k]
			if !ok {
				return fmt.Errorf("routine %s: no render of the project holds it", it.Name)
			}
			prog, rout, _ := strings.Cut(it.Name, "/")
			if _, ok := spelled[strings.ToLower(prog)]; !ok {
				p.refuse("routine %s: the controller has no program %s, and a program is not created here", it.Name, prog)
				continue
			}
			open, rest, err := openTag(f.el)
			if err != nil {
				return fmt.Errorf("routine %s: %w", it.Name, err)
			}
			if have, ok := types[k]; ok && !strings.EqualFold(have, attrOf(open, "Type")) {
				p.refuse("routine %s is %s on the controller and %s in the project: a routine's language is changed in Studio", it.Name, have, attrOf(open, "Type"))
				continue
			}
			if s, ok := spelled[k]; ok {
				rout = s // the controller's spelling
			}
			var b bytes.Buffer
			b.WriteString("<Routine")
			for _, a := range open.Attr {
				v := a.Value
				switch a.Name.Local {
				case "Use":
					continue // a partial export's
				case "Name":
					v = rout
				}
				b.WriteString(" " + a.Name.Local + `="`)
				_ = xml.EscapeText(&b, []byte(v))
				b.WriteString(`"`)
			}
			s, replaces := theirs.routines[k]
			if !replaces {
				b.Write(rest)
				p.bodies[k] = withEnding(b.Bytes(), eol)
				continue
			}
			was := p.in.Upload[s.start:s.end]
			docs := p.docs.pr[k]
			if d := descriptionOf(was); d != nil && descriptionOf(f.el) == nil && bytes.HasPrefix(rest, []byte(">")) {
				// The import does not carry a routine's description, so the
				// project has no say in it: the controller's stays.
				b.WriteString(">\n")
				b.Write(d)
				rest = rest[1:]
				for _, t := range p.docs.up[k] {
					if strings.HasPrefix(t, "description ") {
						docs = append([]string{t}, docs...)
					}
				}
				list[i].Details = slices.DeleteFunc(list[i].Details, func(s string) bool { return strings.HasPrefix(s, "description differs: ") })
			}
			b.Write(rest)
			body := b.Bytes()
			doc := slices.Concat(f.doc[:f.at.start], body, f.doc[f.at.end:])
			sums, err := diff.Fingerprints(doc)
			if err != nil {
				return fmt.Errorf("routine %s: %w", it.Name, err)
			}
			p.sums[k] = sums[k].Sum
			if fbd[k] {
				body = keepDrawing(was, body)
			}
			for _, t := range without(p.docs.up[k], docs) {
				list[i].Details = append(list[i].Details, "the controller's goes, the project does not have it: "+quoteDoc(t))
			}
			if n, some := moved(was, body); n > 0 {
				list[i].Details = append(list[i].Details, fmt.Sprintf("drawn differently on the controller, and goes to the project's places (%d): %s", n, some))
			}
			p.bodies[k] = withEnding(body, eol)
		}
	}
	return nil
}

// quoteDoc is a piece of documentation (diff.Documentation), its text in
// quotes and cut to one line's worth.
func quoteDoc(d string) string {
	for _, kind := range []string{"description", "rung comment", "ST comment", "sheet description", "text box"} {
		if t, ok := strings.CutPrefix(d, kind+" "); ok {
			if r := []rune(t); len(r) > 100 {
				t = string(r[:97]) + "..."
			}
			return kind + " " + strconv.Quote(t)
		}
	}
	return d
}

// lineEnding is what a document ends its lines with: an export of Studio's
// has CRLF.
func lineEnding(doc []byte) string {
	if i := bytes.IndexByte(doc, '\n'); i > 0 && doc[i-1] == '\r' {
		return "\r\n"
	}
	return "\n"
}

func withEnding(text []byte, eol string) []byte {
	text = bytes.ReplaceAll(text, []byte("\r\n"), []byte("\n"))
	if eol != "\n" {
		text = bytes.ReplaceAll(text, []byte("\n"), []byte(eol))
	}
	return text
}

// descriptionOf is the Description element of a routine's own, whole, nil
// when it has none.
func descriptionOf(routine []byte) []byte {
	dec := xml.NewDecoder(bytes.NewReader(routine))
	depth, start := 0, -1
	for {
		off := int(dec.InputOffset())
		tok, err := dec.Token()
		if err != nil {
			return nil
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if depth == 1 && t.Name.Local == "Description" {
				start = off
			}
			depth++
		case xml.EndElement:
			depth--
			if depth == 1 && start >= 0 {
				return routine[start:dec.InputOffset()]
			}
		}
	}
}

// moved counts the FBD elements of the controller's routine that the
// project has too and draws elsewhere, and names the first of them. The
// fingerprint does not see a placement, so nothing else says one is lost.
func moved(theirs, ours []byte) (int, string) {
	read := func(doc []byte) (keys []string, at map[string][]string) {
		at = map[string][]string{}
		dec := xml.NewDecoder(bytes.NewReader(doc))
		sheet := ""
		for {
			tok, err := dec.Token()
			if err != nil {
				return keys, at
			}
			se, ok := tok.(xml.StartElement)
			if !ok {
				continue
			}
			switch se.Name.Local {
			case "Sheet":
				sheet = attrOf(se, "Number")
			case "IRef", "ORef", "Block", "AddOnInstruction", "JSR":
				k := strings.Join(strings.Fields(strings.Join([]string{se.Name.Local, attrOf(se, "Type"), attrOf(se, "Name"), attrOf(se, "Operand"), attrOf(se, "Routine")}, " ")), " ")
				if _, dup := at[strings.ToLower(k)]; !dup {
					keys = append(keys, k)
				}
				place := fmt.Sprintf("sheet %s (%s, %s)", sheet, attrOf(se, "X"), attrOf(se, "Y"))
				if strings.EqualFold(attrOf(se, "HideDesc"), "true") {
					place += " without its description"
				}
				at[strings.ToLower(k)] = append(at[strings.ToLower(k)], place)
			}
		}
	}
	keys, a := read(theirs)
	_, b := read(ours)
	n := 0
	var some []string
	for _, k := range keys {
		was, now := a[strings.ToLower(k)], b[strings.ToLower(k)]
		from, to := without(was, now), without(now, was)
		for i := 0; i < len(from) && i < len(to); i++ {
			if n++; n <= 5 {
				some = append(some, k+" from "+from[i]+" to "+to[i])
			}
		}
	}
	if n > 5 {
		some = append(some, "...")
	}
	return n, strings.Join(some, "; ")
}

// keepDrawing gives an FBD routine what its source does not say about how it
// is drawn, from the controller's own: the sheet size, the pins shown on a
// block or instance both have, and whether a description is shown. A pin the
// project wires is shown as well. Of several references to one tag, the
// first takes the first's.
// Display only: no wire, operand or order is touched.
func keepDrawing(theirs, ours []byte) []byte {
	type el struct {
		start, end int
		se         xml.StartElement
	}
	read := func(doc []byte) []el {
		var out []el
		dec := xml.NewDecoder(bytes.NewReader(doc))
		for {
			off := int(dec.InputOffset())
			tok, err := dec.Token()
			if err != nil {
				return out
			}
			if se, ok := tok.(xml.StartElement); ok {
				switch se.Name.Local {
				case "FBDContent", "Block", "AddOnInstruction", "IRef", "ORef":
					out = append(out, el{off, int(dec.InputOffset()), se.Copy()})
				}
			}
		}
	}
	key := func(se xml.StartElement) string {
		return strings.ToLower(se.Name.Local + "|" + attrOf(se, "Type") + attrOf(se, "Name") + "|" + attrOf(se, "Operand"))
	}
	have := map[string][]xml.StartElement{}
	for _, e := range read(theirs) {
		have[key(e.se)] = append(have[key(e.se)], e.se)
	}
	var out bytes.Buffer
	at := 0
	for _, e := range read(ours) {
		k := key(e.se)
		if len(have[k]) == 0 {
			continue
		}
		t := have[k][0]
		have[k] = have[k][1:]
		tag := ours[e.start:e.end]
		for _, a := range []string{"SheetSize", "SheetOrientation", "VisiblePins", "HideDesc"} {
			v, mine := attrOf(t, a), attrOf(e.se, a)
			if a == "VisiblePins" {
				shown := strings.Fields(v)
				for _, p := range strings.Fields(mine) {
					if !slices.ContainsFunc(shown, func(s string) bool { return strings.EqualFold(s, p) }) {
						shown = append(shown, p)
					}
				}
				v = strings.Join(shown, " ")
			}
			if v == "" || v == mine {
				continue
			}
			var esc bytes.Buffer
			_ = xml.EscapeText(&esc, []byte(v))
			tag = regexp.MustCompile(`(\s`+a+`=")[^"]*(")`).ReplaceAll(tag, []byte("${1}"+strings.ReplaceAll(esc.String(), "$", "$$")+"${2}"))
		}
		out.Write(ours[at:e.start])
		out.Write(tag)
		at = e.end
	}
	out.Write(ours[at:])
	return out.Bytes()
}

// openTag is an element's start tag, read, and the bytes after it: from the
// ">" (or "/>") on.
func openTag(el []byte) (xml.StartElement, []byte, error) {
	dec := xml.NewDecoder(bytes.NewReader(el))
	tok, err := dec.Token()
	if err != nil {
		return xml.StartElement{}, nil, err
	}
	se, ok := tok.(xml.StartElement)
	if !ok {
		return xml.StartElement{}, nil, errors.New("not an element")
	}
	end := int(dec.InputOffset()) - 1
	if end > 0 && el[end-1] == '/' {
		end--
	}
	return se.Copy(), el[end:], nil
}

// takeTags takes each new tag's element, values and all, out of a render.
func (p *OntoPlan) takeTags() error {
	if len(p.Tags) == 0 {
		return nil
	}
	type src struct {
		el    []byte
		whole bool // of a whole-project render, which writes a tag's data as a first download does
		data  []dataElem
		tag   *l5x.Tag
	}
	found := map[string]src{}
	for _, pc := range p.in.Pieces {
		spans, err := tagSpans(pc.XML)
		if err != nil {
			return err
		}
		f, err := l5x.Parse(pc.XML)
		if err != nil {
			return err
		}
		tags := map[string]*l5x.Tag{}
		for _, t := range scopedTags(f) {
			tags[t.key] = t.tag
		}
		for _, s := range spans {
			inProgram := !strings.HasPrefix(s.key, "/")
			switch pc.Part {
			case diff.PartDecls:
				if inProgram {
					continue // a placeholder's
				}
			case diff.PartProgram:
				if !inProgram {
					continue // a stub
				}
			case diff.PartAll:
			default:
				continue
			}
			whole := pc.Part != diff.PartProgram
			if prev, ok := found[s.key]; !ok || whole && !prev.whole {
				found[s.key] = src{pc.XML[s.start:s.end], whole, s.data, tags[s.key]}
			}
		}
	}
	body := p.bodies[strings.ToLower(p.in.Only)]
	lang := ""
	if se, _, err := openTag(body); err == nil {
		lang = strings.ToUpper(attrOf(se, "Type"))
	}
	all := p.Tags
	p.Tags = nil
	for _, it := range all {
		scope, name := "", it.Name
		if s, n, ok := strings.Cut(it.Name, "."); ok {
			scope, name = s, n
		}
		s, ok := found[tagKey(scope, name)]
		if !ok {
			return fmt.Errorf("tag %s: no render of the project holds it", it.Name)
		}
		if p.in.Only != "" {
			if why := p.onlineWhy(s.tag, lang); why != "" {
				p.NotSent = append(p.NotSent, OntoItem{"tag " + it.Name, []string{why}})
				continue
			}
			it.Details = append(it.Details, madeLine(s.tag, body)...)
		}
		p.Tags = append(p.Tags, it)
		if !s.whole {
			if why := newTagData(s.tag, s.data); why != "" {
				p.refuse("%s", why)
				continue
			}
		}
		if s.tag != nil {
			what := shape(s.tag)
			if s.tag.TagType == "Alias" {
				what = "alias for " + s.tag.AliasFor
			}
			p.Tags[len(p.Tags)-1].Details = append([]string{what}, it.Details...)
			p.aliases[it.Name] = s.tag.AliasFor
		}
		p.tags[tagKey(scope, name)] = s.el
	}
	return nil
}

// SettingName is a setting's name in a plan and in the base:
// "Program.Tag.PRE", "Tag[3].PRE" for a controller tag's element.
func SettingName(v writer.CodeValue) string {
	n := v.Tag + v.Element + "." + v.Member
	if v.Scope != "" {
		n = v.Scope + "." + n
	}
	return n
}

// Stated says whether v is a block setting a plan handles: not a MESSAGE
// tag's parameter (the comparison reports those on the tag) and not an
// Add-On Instruction's own (its definition's).
func Stated(v writer.CodeValue) bool { return v.Kind != "MESSAGE" && v.AOI == "" }

// ControllerSetting is the controller's value of a setting: ok is false
// when it has no such tag, or the export carries no value for it.
func ControllerSetting(uf *l5x.File, v writer.CodeValue) (string, bool) {
	for _, t := range scopedTags(uf) {
		if t.key == tagKey(v.Scope, v.Tag) {
			return tagSetting(t.tag, v)
		}
	}
	return "", false
}

// SettingDiffs are the settings, as a render states them, that the upload has
// at another value or without one, each once, by name. A tag the upload does
// not have is not one of them: the comparison of the tags says that.
func SettingDiffs(uf *l5x.File, settings []Setting) []diff.SettingDiff {
	tags := map[string]*l5x.Tag{}
	for _, t := range scopedTags(uf) {
		tags[t.key] = t.tag
	}
	types, seen := newTypeRes(uf), map[string]bool{}
	var out []diff.SettingDiff
	for _, s := range settings {
		v := s.CodeValue
		name := SettingName(v)
		t := tags[tagKey(v.Scope, v.Tag)]
		if !Stated(v) || t == nil || t.TagType == "Alias" {
			continue
		}
		got, ok := tagSetting(t, v)
		if ok && sameSettingT(got, v.Value, strings.EqualFold(types.member(t.DataType, v.Member), "LREAL")) {
			continue
		}
		if !ok {
			got = ""
		}
		if k := strings.ToLower(name + "\x00" + v.Value); !seen[k] {
			seen[k] = true
			out = append(out, diff.SettingDiff{Name: name, Routine: s.Routine, Upload: got, Project: v.Value})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name || out[i].Name == out[j].Name && out[i].Routine < out[j].Routine
	})
	return out
}

func tagSetting(t *l5x.Tag, v writer.CodeValue) (string, bool) {
	if v.Kind == writer.SettingKind {
		return memberValue(t.Value, v.Member)
	}
	n, ok := presetOf(t, v.Element)
	return strconv.FormatInt(n, 10), ok
}

func (p *OntoPlan) takeSettings(uf *l5x.File, held map[string]string, overwrite map[string]bool) error {
	spans, err := tagSpans(p.in.Upload)
	if err != nil {
		return fmt.Errorf("the controller's export: %w", err)
	}
	span := map[string]tagSpan{}
	for _, s := range spans {
		span[s.key] = s
	}
	tags := map[string]*l5x.Tag{}
	for _, t := range scopedTags(uf) {
		tags[t.key] = t.tag
	}
	types := newTypeRes(uf)
	data := map[string][]dataElem{}
	first := map[string]Setting{}
	settings := p.in.Settings
	if p.in.Only != "" {
		// The routine this plan sends speaks first for a setting another
		// routine states too.
		mine := func(s Setting) bool { return strings.EqualFold(s.Routine, p.in.Only) }
		settings = slices.Clone(settings)
		sort.SliceStable(settings, func(i, j int) bool { return mine(settings[i]) && !mine(settings[j]) })
	}
	for _, s := range settings {
		v := s.CodeValue
		if !Stated(v) {
			continue
		}
		name, key := SettingName(v), tagKey(v.Scope, v.Tag)
		t := tags[key]
		if t == nil || t.TagType == "Alias" {
			if t == nil && p.tags[key] != nil {
				p.sent = append(p.sent, [2]string{name, v.Value}) // in the new tag's data
			}
			continue
		}
		lreal := strings.EqualFold(types.member(t.DataType, v.Member), "LREAL")
		if prev, dup := first[strings.ToLower(name)]; dup {
			if !sameSettingT(prev.Value, v.Value, lreal) {
				p.refuse("%s is %s in routine %s and %s in routine %s", name, prev.Value, prev.Routine, v.Value, s.Routine)
			}
			continue
		}
		first[strings.ToLower(name)] = s
		_, named := overwrite[strings.ToLower(name)]
		if named {
			overwrite[strings.ToLower(name)] = true
		}
		other := held[strings.ToLower(s.Routine)] == notThisEdit
		if named && other {
			p.refuse("overwrite %s: routine %s states it, and this edit sends %s only", name, s.Routine, p.in.Only)
			continue
		}
		got, ok := tagSetting(t, v)
		if !ok && other {
			continue
		}
		if !ok {
			p.refuse("%s: the controller's export carries no value for it; the project's is %s", name, v.Value)
			continue
		}
		if was, ok := p.in.Base.sentSetting(name); ok && sameSettingT(was, got, lreal) {
			p.theirs.settings[strings.ToLower(name)] = was
		}
		if sameSettingT(got, v.Value, lreal) {
			continue
		}
		if why := held[strings.ToLower(s.Routine)]; why != "" {
			p.NotSent = append(p.NotSent, OntoItem{name, []string{fmt.Sprintf("%s on the controller, %s in the project: it stays with routine %s, which is not sent", got, v.Value, s.Routine)}})
			continue
		}
		base, known := p.in.Base.settingSince(name, got, func(a, b string) bool { return sameSettingT(a, b, lreal) })
		switch {
		case !known && !named:
			p.refuse("%s is %s on the controller and %s in the project, and which of them changed it is not known: put the controller's in the source, or name it: --overwrite %s", name, got, v.Value, name)
			continue
		case known && !sameSettingT(got, base, lreal):
			if named {
				p.refuse("overwrite %s: it was changed on the controller, from %s to %s, since the import", name, base, got)
				continue
			}
			if sameSettingT(v.Value, base, lreal) {
				// Tuned on the plant, and the source still says what it said.
				p.NotSent = append(p.NotSent, OntoItem{name, []string{fmt.Sprintf("tuned on the controller, from %s to %s: it keeps the controller's value", base, got)}})
				continue
			}
			p.refuse("%s was changed on both sides since it was %s: %s on the controller, %s in the project; put the controller's in the source, or accept it (naut logix base --accept %s --from <a fresh upload>)", name, base, got, v.Value, name)
			continue
		}
		if p.in.Only != "" {
			// No online edit carries it: named, so the edit asks for a
			// download, whether or not one can write it.
			p.Settings = append(p.Settings, OntoItem{name, []string{got + " → " + v.Value}})
			continue
		}
		us, ok := span[key]
		if !ok || len(us.data) == 0 {
			p.refuse("%s: the controller's export carries no data for the tag", name)
			continue
		}
		if data[key] == nil {
			data[key] = append([]dataElem(nil), us.data...)
		}
		var patched []dataElem
		if v.Kind == writer.SettingKind {
			patched, err = patchSetting(t.DataType, data[key], v.Member, v.Value)
		} else {
			patched, err = patchPreset(data[key], v.Element, v.Value)
		}
		if err != nil {
			p.refuse("%s (%s → %s): %v", name, got, v.Value, err)
			continue
		}
		data[key] = patched
		details := []string{got + " → " + v.Value}
		if was, ok := p.in.Base.sentSetting(name); ok && !sameSettingT(was, got, lreal) {
			details = append(details, sentAndChanged)
		}
		p.Settings = append(p.Settings, OntoItem{name, details})
		p.sent = append(p.sent, [2]string{name, v.Value})
		p.want = append(p.want, settingCheck{key: key, label: strings.TrimSuffix(name, "."+v.Member), member: v.Member, value: v.Value})
		// The upload's element, its data replaced by the patched data.
		raw := p.in.Upload[us.start:us.end]
		a, b := us.data[0].start-us.start, us.data[len(us.data)-1].end-us.start
		el := append([]byte{}, raw[:a]...)
		for i, d := range patched {
			if i > 0 { // what stood between them, as it stood
				el = append(el, p.in.Upload[us.data[i-1].end:us.data[i].start]...)
			}
			el = append(el, d.raw...)
		}
		p.patches[key] = append(el, raw[b:]...)
	}
	return nil
}

// presetL5K is a TIMER's or COUNTER's packed data: [status, PRE, ACC].
var presetL5K = regexp.MustCompile(`^(\s*<Data[^>]*>\s*<!\[CDATA\[\s*\[\s*-?\d+\s*,\s*)(-?\d+)(\s*,\s*-?\d+\s*\]\s*\]\]>\s*</Data>\s*)$`)

// patchPreset sets a TIMER's or COUNTER's preset in a tag's data, in both
// forms.
func patchPreset(data []dataElem, element, value string) ([]dataElem, error) {
	if element != "" {
		return nil, errors.New("a preset in an array is not written here yet: set it on the controller, then put its value in the source")
	}
	if _, err := strconv.ParseInt(value, 10, 32); err != nil {
		return nil, fmt.Errorf("%q is not a preset", value)
	}
	re := memberRe("PRE")
	decorated, packed := false, false
	var out []dataElem
	for _, e := range data {
		raw := e.raw
		switch e.format {
		case "Decorated":
			if len(re.FindAllIndex(raw, -1)) != 1 {
				return nil, errors.New("the controller's Decorated data does not name PRE once")
			}
			raw, decorated = re.ReplaceAll(raw, []byte("${1}"+value+"${3}")), true
		case "L5K":
			if !presetL5K.Match(raw) {
				return nil, errors.New("the controller's L5K data is not a timer's or counter's")
			}
			raw, packed = presetL5K.ReplaceAll(raw, []byte("${1}"+value+"${3}")), true
		}
		out = append(out, dataElem{format: e.format, raw: raw})
	}
	if !decorated || !packed {
		return nil, errors.New("the controller's export does not carry the tag's data in both forms")
	}
	return out, nil
}

// Document is the upload with the plan in it: the planned routines, tags
// and settings, every other byte the controller's. A plan that changes
// nothing gives the upload back. It is compared with the upload before it
// is returned: a difference the plan does not name is an error, and no
// document.
func (p *OntoPlan) Document() ([]byte, error) {
	if len(p.Refusals) > 0 {
		return nil, &OntoRefusedError{Reasons: p.Refusals}
	}
	if p.Empty() {
		return p.in.Upload, nil
	}
	up := p.in.Upload
	l, err := layoutOf(up)
	if err != nil {
		return nil, fmt.Errorf("the controller's export: %w", err)
	}
	type edit struct {
		start, end int
		text       []byte
	}
	var edits []edit
	eol := lineEnding(up)
	into := func(b box, name string, els [][]byte) {
		text := append(bytes.Join(els, []byte("\n")), '\n')
		at := edit{b.close, b.close, text}
		if b.selfClosing {
			at = edit{b.start, b.end, []byte("<" + name + ">\n" + string(text) + "</" + name + ">")}
		}
		at.text = withEnding(at.text, eol)
		edits = append(edits, at)
	}
	for _, it := range p.Replace {
		s, ok := l.routines[strings.ToLower(it.Name)]
		if !ok {
			return nil, fmt.Errorf("routine %s is not in the controller's export", it.Name)
		}
		edits = append(edits, edit{s.start, s.end, p.bodies[strings.ToLower(it.Name)]})
	}
	added := map[string][][]byte{}
	for _, it := range p.Add {
		prog, _, _ := strings.Cut(strings.ToLower(it.Name), "/")
		added[prog] = append(added[prog], p.bodies[strings.ToLower(it.Name)])
	}
	for _, prog := range sortedNames(added) {
		b, ok := l.routineBox[prog]
		if !ok {
			return nil, fmt.Errorf("program %s has no Routines in the controller's export", prog)
		}
		into(b, "Routines", added[prog])
	}
	newTags := map[string][][]byte{}
	for _, k := range sortedNames(p.tags) {
		scope, _, _ := strings.Cut(k, "/")
		newTags[scope] = append(newTags[scope], p.tags[k])
	}
	for _, scope := range sortedNames(newTags) {
		b, ok := l.tagBox[scope]
		if !ok {
			return nil, fmt.Errorf("the controller's export has no Tags for %q", scope)
		}
		into(b, "Tags", newTags[scope])
	}
	spans, err := tagSpans(up)
	if err != nil {
		return nil, err
	}
	for _, s := range spans {
		if el, ok := p.patches[s.key]; ok {
			edits = append(edits, edit{s.start, s.end, el})
		}
	}
	sort.SliceStable(edits, func(i, j int) bool { return edits[i].start < edits[j].start })
	var out bytes.Buffer
	at := 0
	for _, e := range edits {
		if e.start < at {
			return nil, errors.New("two parts of the plan change the same place")
		}
		out.Write(up[at:e.start])
		out.Write(e.text)
		at = e.end
	}
	out.Write(up[at:])
	doc := out.Bytes()
	if err := p.check(doc); err != nil {
		return nil, err
	}
	return doc, nil
}

// TakeLoaded moves into the base's own record what a write sent and the
// controller holds exactly: that write was loaded, so this is what the two
// have in common now. Whatever the controller holds otherwise later,
// the import's version too, is then a change made there. It says whether
// there was any. An online edit leaves the note of a routine it would not
// send by that note alone (putBack): taken in, it would go the next time.
func (p *OntoPlan) TakeLoaded(b *Base) (took bool) {
	for _, name := range sortedNames(b.Routines) {
		e := b.Routines[name]
		if e.Sent != nil && e.Sent.Controller != "" && p.theirs.routines[strings.ToLower(name)].Sum == e.Sent.Controller && !(p.in.Online && p.putBack(b, name)) {
			b.SetRoutine(name, BaseRoutine{Controller: e.Sent.Controller, Project: e.Sent.Project})
			took = true
		}
	}
	for _, name := range sortedNames(b.SentSettings) {
		v := b.SentSettings[name]
		if held, ok := p.theirs.settings[strings.ToLower(name)]; !ok || held != v {
			continue
		}
		if key, _, ok := b.setting(name); ok {
			delete(b.Settings, key)
		}
		delete(b.SentSettings, name)
		b.Settings[name] = v
		took = true
	}
	for _, name := range slices.Clone(b.SentTags) {
		if b.Had == nil || !p.theirs.tags[strings.ToLower(name)] {
			continue // without the import's names the base says nothing of a tag
		}
		b.SentTags = dropName(b.SentTags, name)
		if !hasName(b.Had.Tags, name) {
			b.Had.Tags = append(b.Had.Tags, name)
		}
		took = true
	}
	return took
}

// RecordSent notes in a base what this plan's document holds for each
// routine, setting and new tag it sent: a controller that holds the same
// later holds this write (SentRoutine). What the last write sent and this
// upload holds becomes the base first. It says whether the base is another
// now. For a document that is safely written, only.
func (p *OntoPlan) RecordSent(b *Base) bool {
	took := p.TakeLoaded(b)
	for _, list := range [][]OntoItem{p.Replace, p.Add} {
		for _, it := range list {
			k := strings.ToLower(it.Name)
			key, e, ok := b.routine(it.Name)
			if !ok {
				key = it.Name
			}
			e.Sent = &SentRoutine{Controller: p.sums[k], Project: p.ours[k]}
			b.Routines[key] = e
		}
	}
	for _, it := range p.Tags {
		if !b.sentTag(it.Name) {
			b.SentTags = append(b.SentTags, it.Name)
		}
	}
	for _, s := range p.sent {
		if key, _, ok := find(b.SentSettings, s[0]); ok {
			delete(b.SentSettings, key)
		}
		b.SentSettings[s[0]] = s[1]
	}
	return took || !p.Empty()
}

// NoteSent is RecordSent for an online edit that is about to go: whatever
// becomes of it, the base then says the project's was sent. undo takes the
// note out again, for an edit the controller did not take; it leaves an
// entry another command has changed since alone.
func (p *OntoPlan) NoteSent(b *Base) (undo func(*Base)) {
	p.TakeLoaded(b)
	type entry struct {
		name  string
		was   BaseRoutine
		known bool
		sent  SentRoutine
	}
	var notes []entry
	for _, it := range p.Replace {
		k := strings.ToLower(it.Name)
		_, e, ok := b.routine(it.Name)
		notes = append(notes, entry{it.Name, e, ok, SentRoutine{Controller: p.sums[k], Project: p.ours[k]}})
	}
	var tags []string // new to the note
	for _, it := range p.Tags {
		if !b.sentTag(it.Name) {
			tags = append(tags, it.Name)
		}
	}
	p.RecordSent(b)
	return func(b *Base) {
		// A tag the controller holds stays noted, so that the next plan
		// takes it in (TakeLoaded) and a delete of it reads as one.
		for _, name := range tags {
			if !p.made[strings.ToLower(name)] {
				b.SentTags = dropName(b.SentTags, name)
			}
		}
		for _, n := range notes {
			key, e, ok := b.routine(n.name)
			switch {
			case !ok || e.Sent == nil || *e.Sent != n.sent:
			case n.known:
				e.Sent = n.was.Sent
				b.Routines[key] = e
			default:
				delete(b.Routines, key)
			}
		}
	}
}

// Settle records a verified online edit of one routine: e is what the two
// hold now. The upload the edit was planned on may prove an earlier write.
func (p *OntoPlan) Settle(b *Base, routine string, e BaseRoutine) {
	p.TakeLoaded(b)
	b.SetRoutine(routine, e)
}

// check proves a document is the upload plus the plan, values included, and
// that each planned routine reads as the project's.
func (p *OntoPlan) check(doc []byte) error {
	planned := map[string]bool{}
	for _, l := range [][]OntoItem{p.Replace, p.Add} {
		for _, it := range l {
			planned["routine "+strings.ToLower(it.Name)] = true
		}
	}
	for _, it := range p.Tags {
		planned["tag "+strings.ToLower(it.Name)] = true
	}
	for k := range p.patches {
		scope, name, _ := strings.Cut(k, "/")
		if scope != "" {
			name = scope + "." + name
		}
		planned["tag "+name] = true
	}
	rep, err := diff.CompareXML(p.in.Upload, doc, diff.Options{})
	if err != nil {
		return fmt.Errorf("the result does not read: %w", err)
	}
	// What the comparison cannot judge it refuses against itself too
	// (source-protected code): no difference.
	self, err := diff.CompareXML(p.in.Upload, p.in.Upload, diff.Options{})
	if err != nil {
		return err
	}
	blind := map[string]bool{}
	for _, it := range self.Items {
		if it.Verdict == diff.Refused {
			blind[it.Kind+" "+strings.ToLower(it.Name)] = true
		}
	}
	bad, err := p.othersMoved(doc)
	if err != nil {
		return err
	}
	for _, it := range rep.Items {
		k := it.Kind + " " + strings.ToLower(it.Name)
		if it.Verdict == diff.Same || planned[k] || it.Verdict == diff.Refused && blind[k] {
			continue
		}
		bad = append(bad, fmt.Sprintf("%s %s: %s", it.Kind, it.Name, strings.Join(it.Details, ", ")))
	}
	sums, err := diff.Fingerprints(doc)
	if err != nil {
		return err
	}
	for k, want := range p.sums {
		if got := sums[k]; got.Sum == "" || got.Sum != want {
			bad = append(bad, fmt.Sprintf("routine %s does not read as the project's", k))
		}
	}
	f, err := l5x.Parse(doc)
	if err != nil {
		return err
	}
	d := &fbdDownload{checks: p.want}
	bad = append(bad, d.verifySettings(f)...)
	if len(bad) > 0 {
		return fmt.Errorf("the result is not the controller's export plus the plan, so it is not written: %s", strings.Join(bad, "; "))
	}
	return nil
}

// othersMoved names what the plan does not send whose bytes in doc are not
// the upload's: a routine, and each part of the controller that no plan
// changes (Add-On Instructions, data types, modules, tasks). The comparison
// cannot say it of code it does not read (connectors, source protection).
func (p *OntoPlan) othersMoved(doc []byte) ([]string, error) {
	was, err := layoutOf(p.in.Upload)
	if err != nil {
		return nil, err
	}
	now, err := layoutOf(doc)
	if err != nil {
		return nil, fmt.Errorf("the result does not read: %w", err)
	}
	sent := map[string]bool{}
	for _, it := range p.Replace {
		sent[strings.ToLower(it.Name)] = true
	}
	var bad []string
	for _, k := range sortedNames(was.routines) {
		a, b := was.routines[k], now.routines[k] // no such routine: no bytes
		if !sent[k] && !bytes.Equal(p.in.Upload[a.start:a.end], doc[b.start:b.end]) {
			bad = append(bad, fmt.Sprintf("routine %s is not sent, and is not as the controller has it", k))
		}
	}
	for _, k := range sortedNames(was.fixed) {
		a, b := was.fixed[k], now.fixed[k]
		if !bytes.Equal(p.in.Upload[a.start:a.end], doc[b.start:b.end]) {
			bad = append(bad, fmt.Sprintf("%s is not as the controller has it, and no plan changes it", k))
		}
	}
	return bad, nil
}

// box is a container element (Tags, Routines): its whole extent, and where
// its end tag starts.
type box struct {
	start, end, close int
	selfClosing       bool
}

// layout is where the routines and the containers of a document are.
type layout struct {
	routines   map[string]box // folded "program/routine"
	routineBox map[string]box // folded program
	tagBox     map[string]box // folded program, "" for the controller
	fixed      map[string]box // the controller's other parts, by element name
}

// layoutOf finds the program routines of an L5X document, and the elements
// that hold routines and tags, by byte offset. An Add-On Instruction's
// routines are not among them.
func layoutOf(doc []byte) (*layout, error) {
	bom := 0
	if bytes.HasPrefix(doc, []byte("\xef\xbb\xbf")) {
		bom = 3
	}
	dec := xml.NewDecoder(bytes.NewReader(doc[bom:]))
	type frame struct {
		path  string
		name  string
		start int
	}
	l := &layout{routines: map[string]box{}, routineBox: map[string]box{}, tagBox: map[string]box{}, fixed: map[string]box{}}
	var stack []frame
	const ctrl = "/RSLogix5000Content/Controller"
	prog := ""
	for {
		off := int(dec.InputOffset()) + bom
		tok, err := dec.Token()
		if err == io.EOF {
			return l, nil
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			fr := frame{path: "/" + t.Name.Local, name: attrOf(t, "Name"), start: off}
			if len(stack) > 0 {
				fr.path = stack[len(stack)-1].path + fr.path
			}
			if fr.path == ctrl+"/Programs/Program" {
				prog = strings.ToLower(fr.name)
			}
			stack = append(stack, fr)
		case xml.EndElement:
			fr := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			end := int(dec.InputOffset()) + bom
			b := box{start: fr.start, end: end, close: off, selfClosing: end == off}
			put := func(m map[string]box, k string) error {
				if _, dup := m[k]; dup {
					return fmt.Errorf("the document holds %s %q twice", fr.path[strings.LastIndex(fr.path, "/")+1:], k)
				}
				m[k] = b
				return nil
			}
			switch fr.path {
			case ctrl + "/Tags":
				err = put(l.tagBox, "")
			case ctrl + "/Programs":
			case ctrl + "/Programs/Program/Tags":
				err = put(l.tagBox, prog)
			case ctrl + "/Programs/Program/Routines":
				err = put(l.routineBox, prog)
			case ctrl + "/Programs/Program/Routines/Routine":
				err = put(l.routines, prog+"/"+strings.ToLower(fr.name))
			default:
				if path.Dir(fr.path) == ctrl {
					k := path.Base(fr.path)
					for n := 2; l.fixed[k] != (box{}); n++ {
						k = fmt.Sprintf("%s (%d)", path.Base(fr.path), n)
					}
					l.fixed[k] = b
				}
			}
			if err != nil {
				return nil, err
			}
		}
	}
}
