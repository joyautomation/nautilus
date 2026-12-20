// Package diff compares two parsed L5X documents the way a person who
// wants "nothing to change" would: the Logix upload of a controller, and
// the L5X nautilus's writer would send in its place.
//
// It judges the Logix side only. It imports lang/l5x and the standard
// library: no writer, no importer, so a mistake in either cannot hide
// itself here. The caller (the CLI) runs the writer and hands over the
// result; what the writer refuses is passed in through Options, because
// only the caller knows it.
//
// Every item (a tag, a UDT member, a rung-by-rung routine, a task...)
// gets one verdict:
//
//	SAME             identical, byte for byte where bytes are compared
//	EQUIVALENT-TEXT  the same behaviour, written differently: a comment,
//	                 a description, whitespace, letter case of a name,
//	                 16#FF for 255. Never dropped: the report shows it.
//	CHANGED          behaviour differs, or an item is on one side only
//	REFUSED          the writer would not send this item, or it cannot
//	                 be compared; nothing is claimed about it
//	NOT-CARRIED      the writer does not carry this kind of item at all
package diff

import (
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// Verdict is the outcome for one item, ordered from best to worst only
// within SAME < EQUIVALENT-TEXT < CHANGED; Refused and NotCarried are
// not comparable outcomes and decide the exit code on their own.
type Verdict int

const (
	Same Verdict = iota
	EquivalentText
	Changed
	Refused
	NotCarried
)

func (v Verdict) String() string {
	switch v {
	case Same:
		return "SAME"
	case EquivalentText:
		return "EQUIVALENT-TEXT"
	case Changed:
		return "CHANGED"
	case Refused:
		return "REFUSED"
	case NotCarried:
		return "NOT-CARRIED"
	}
	return fmt.Sprintf("Verdict(%d)", int(v))
}

// Item is one compared thing and what was found.
type Item struct {
	Kind    string // controller, module, task, program, tag, udt, udt-member, aoi, aoi-param, routine
	Name    string // its scoped name: "Prog/Routine", "Prog.Tag", "Udt.Member"
	Verdict Verdict
	// Details say what differs, one line each; empty for SAME.
	Details []string
	// InUpload and InProject say which side holds the item. Neither is set
	// for a comparison without a project render, for the caller's own Extra
	// items, or for a udt-member or aoi-param (its type's item says it).
	InUpload, InProject bool
	// OnlyOff says the two sides differ in nothing but attributes that are
	// off without them too and that Logix Designer writes (studioOff).
	OnlyOff bool
	// UploadSum and ProjectSum are the fingerprints of the item's two sides,
	// set by a comparison without values (Options.IgnoreValues) for an item
	// both sides hold that is no program routine (Fingerprints has those).
	// For a module only the project holds, UploadSum is AbsentSum. "" when
	// nothing can be claimed about a side.
	UploadSum, ProjectSum string
	// OlderProjectSum is ProjectSum of an ST Add-On Instruction body as an
	// older naut wrote it (Piece.Older): what such a naut recorded in a base.
	// "" when the project's body went out the same then.
	OlderProjectSum string
}

// Report is every item compared, in a stable order.
type Report struct {
	Items []Item
	// ValuesIgnored says the tags' values were not compared
	// (Options.IgnoreValues), and ValuesOnly how many tags read otherwise
	// only because of that (WithoutValues).
	ValuesIgnored bool
	ValuesOnly    int
	// Settings are the block settings the project's source states that the
	// upload has at another value, when the values were not compared: a
	// value too, but one that is the program's (the caller's to fill in).
	// They change no verdict and no exit code: a preset tuned on the
	// controller is one. SettingsUnread says, one line each, where they do
	// not read.
	Settings       []SettingDiff
	SettingsUnread []string
}

// SettingDiff is one block setting (a timer's preset, a literal on an FBD
// pin) at two values.
type SettingDiff struct {
	Name    string // "Program.Tag.PRE"
	Routine string // the "Program/Routine" whose source states it
	Upload  string // "" when the upload carries no value for it
	Project string
}

// WithoutValues marks r, a comparison made without values, as one, and
// counts the tags whose difference it leaves out: not the same in with, the
// comparison of the same two sides with their values, and the same in r.
func (r *Report) WithoutValues(with *Report) {
	same := func(v Verdict) bool { return v == Same || v == EquivalentText }
	here := map[string]bool{}
	for _, it := range r.Items {
		if it.Kind == "tag" && same(it.Verdict) {
			here[it.Name] = true
		}
	}
	r.ValuesIgnored, r.ValuesOnly = true, 0
	for _, it := range with.Items {
		if it.Kind == "tag" && !same(it.Verdict) && here[it.Name] {
			r.ValuesOnly++
		}
	}
}

// Options carry what only the caller knows.
type Options struct {
	// RefuseAll marks every item of the UPLOAD REFUSED with this reason:
	// the writer would send nothing (it refused the project).
	RefuseAll string
	// Refuse names an upload item the writer refuses: "kind name" → reason.
	Refuse map[string]string
	// NotCarried, when it returns a reason for an item that is in the
	// upload and not in the project, makes that item NOT-CARRIED rather
	// than CHANGED (the writer has no way to carry it).
	NotCarried func(kind, name string) string
	// Partial is set when the project was rendered in pieces (one render
	// per task) or not at all, so that an upload item no piece carries is
	// not "one-sided": it is REFUSED with this project-wide cause, named
	// per item. Task and program scheduling are REFUSED with it too and
	// never built from the pieces.
	Partial string
	// Unrendered is set when some of the project could not be rendered
	// (a piece the writer refused, or declarations no piece renders), while
	// the schedule was (a PartSchedule piece): an upload item no piece
	// carries is REFUSED with this cause, never CHANGED or NOT-CARRIED.
	// Unlike Partial, the task and the programs' attributes are compared.
	Unrendered string
	// UnrenderedTypes is Unrendered for the data types and Add-On
	// Instructions alone: a piece that renders a program without the
	// types it uses (an FBD routine offline). It also covers a controller
	// tag such a piece names only as context, which no piece declares.
	// Other upload-only items are judged as usual.
	UnrenderedTypes string
	// IgnoreValues leaves the tags' values out on both sides: an upload of a
	// running controller holds the plant's values, which are nobody's edit.
	// A MESSAGE tag's parameters are its configuration and stay compared.
	IgnoreValues bool
	// Extra items are added as they are (the caller's own findings: a task
	// file no upload routine matches).
	Extra []Item

	disagree map[string]bool // "kind name" (folded): pieces that carry it differently
	// older is each ST Add-On Instruction routine's text as the tree writes
	// it (Piece.Older), by "AOI:Block/Routine" folded.
	older map[string]string
	// stubs are the controller tags a PartProgram piece names only as
	// context (folded): one no piece declares reads REFUSED with
	// UnrenderedTypes, the piece's cause, never CHANGED.
	stubs map[string]bool
}

// Exit codes, the CLI's: 2 (usage or parse error) is the caller's.
const (
	ExitSame    = 0
	ExitChanged = 1
	ExitRefused = 3
)

// ExitCode is 3 when anything is REFUSED or NOT-CARRIED (the comparison
// is incomplete, so "nothing changed" is not claimed), else 1 when anything
// is CHANGED, else 0. EQUIVALENT-TEXT exits 0 and is still listed.
func (r *Report) ExitCode() int {
	code := ExitSame
	for _, it := range r.Items {
		switch it.Verdict {
		case Refused, NotCarried:
			return ExitRefused
		case Changed:
			code = ExitChanged
		}
	}
	return code
}

// Counts is the number of items per verdict.
func (r *Report) Counts() map[Verdict]int {
	m := map[Verdict]int{}
	for _, it := range r.Items {
		m[it.Verdict]++
	}
	return m
}

// Write prints the report: every item that is not SAME with its verdict
// and what differs, then one line of counts. all adds the SAME items.
func (r *Report) Write(w io.Writer, all bool) {
	for _, it := range r.Items {
		if it.Verdict == Same && !all && len(it.Details) == 0 {
			continue // a SAME with a word to say (a kept tag's) is shown
		}
		fmt.Fprintf(w, "%-15s %s %s\n", it.Verdict, it.Kind, it.Name)
		for _, d := range it.Details {
			fmt.Fprintf(w, "    %s\n", d)
		}
	}
	c := r.Counts()
	fmt.Fprintf(w, "%d items: %d SAME, %d EQUIVALENT-TEXT, %d CHANGED, %d REFUSED, %d NOT-CARRIED\n",
		len(r.Items), c[Same], c[EquivalentText], c[Changed], c[Refused], c[NotCarried])
	if n := c[EquivalentText]; n > 0 {
		tail := ""
		if r.ExitCode() == ExitSame {
			tail = ". Exit 0 does not mean nothing to send: naut logix deploy sends a changed comment"
		}
		fmt.Fprintf(w, "%s only in text (a comment, spacing or spelling), listed above with what differs%s\n", differOnly(n), tail)
	}
	if r.ValuesIgnored {
		n := fmt.Sprintf("%d tags differ or cannot be compared in their values alone", r.ValuesOnly)
		if r.ValuesOnly == 1 {
			n = "1 tag differs or cannot be compared in its values alone"
		}
		fmt.Fprintf(w, "tag values were NOT compared (--ignore-values): %s. That fits before an online edit, which sends no value; it is NOT enough before a download\n", n)
		for _, s := range r.Settings {
			up := s.Upload
			if up == "" {
				up = "(no value)"
			}
			fmt.Fprintf(w, "  %s: upload %s, project %s (routine %s)\n", s.Name, up, s.Project, s.Routine)
		}
		if n := len(r.Settings); n > 0 {
			fmt.Fprintf(w, "%s the source states, at another value than the upload's (above): naut logix write --onto may send such a value and its plan says which, and a download sends it. They do not change the exit code, since a value tuned on the controller is one too\n", countSettings(n))
		}
		for _, why := range r.SettingsUnread {
			fmt.Fprintf(w, "block settings not compared: %s\n", why)
		}
	}
}

func differOnly(n int) string {
	if n == 1 {
		return "1 item differs"
	}
	return fmt.Sprintf("%d items differ", n)
}

func countSettings(n int) string {
	if n == 1 {
		return "1 block setting"
	}
	return fmt.Sprintf("%d block settings", n)
}

// rank orders the comparable verdicts for combining details.
func worse(a, b Verdict) Verdict {
	if b > a {
		return b
	}
	return a
}

// acc collects what is found about one item.
type acc struct {
	v       Verdict
	details []string
}

func (a *acc) add(v Verdict, format string, args ...any) {
	a.v = worse(a.v, v)
	a.details = append(a.details, fmt.Sprintf(format, args...))
}

func (a *acc) item(kind, name string) Item {
	return Item{Kind: kind, Name: name, Verdict: a.v, Details: a.details}
}

// fold is the key a Logix name is matched by: Logix names are
// case-insensitive.
func fold(s string) string { return strings.ToLower(s) }

// nameCase notes a name that matches only by folding case.
func (a *acc) nameCase(what, up, pr string) {
	if up != pr {
		a.add(EquivalentText, "%s spelled %q in the upload, %q here", what, up, pr)
	}
}

// text compares free text (a description, a comment): different is
// EQUIVALENT-TEXT, never silently dropped.
func (a *acc) text(what, up, pr string) {
	if up != pr {
		a.add(EquivalentText, "%s differs: upload %q, project %q", what, clip(up), clip(pr))
	}
}

// radix compares how a value is displayed. It never changes the value, but it
// is how Logix shows a value, but it is an attribute the project
// carries (the @logix radix key, the tag's logix: radix), so a lost or
// changed one is CHANGED, like any other carried attribute. An unstated radix
// and the type's own default are one.
func (a *acc) radix(dataType, up, pr string) {
	norm := func(r string) string {
		if r == "" || r == "NullType" {
			return l5x.DefaultRadix(dataType)
		}
		return r
	}
	if norm(up) != norm(pr) {
		a.add(Changed, "radix: upload %q, project %q", up, pr)
	}
}

// field compares a behaviour-bearing string: different is CHANGED.
func (a *acc) field(what, up, pr string) {
	if up != pr {
		a.add(Changed, "%s: upload %q, project %q", what, up, pr)
	}
}

// valueText is an initial value as a detail line shows it: a string quoted
// (a difference in spaces is seen), anything else clipped.
func valueText(v any) string {
	if s, ok := v.(string); ok {
		if len(s) > 57 {
			s = s[:57] + "..."
		}
		return strconv.Quote(s)
	}
	return clip(fmt.Sprint(v))
}

func clip(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 60 {
		return s[:57] + "..."
	}
	return s
}

// sortItems puts the report in a stable order.
func sortItems(items []Item) {
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Kind != items[j].Kind {
			return items[i].Kind < items[j].Kind
		}
		return items[i].Name < items[j].Name
	})
}
