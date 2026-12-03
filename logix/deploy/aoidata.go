package deploy

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/logixd"
)

// A tag's data that Studio drops on import (#1661, logix/writer/aoidata.go).
//
// Studio takes a structure's or Add-On Instruction instance's Decorated
// data only with every member in the type's order and by its name. Any
// other data it drops with a WARNING, and the import still succeeds: the
// tag starts at the type's defaults ("The data for 's2' will not be
// imported (Data doesn't match the name of the member as defined in the
// containing data type ...)", measured on Echo, 2026-12-02). A tuned
// value lost that way is a wrong value on a running plant, so every
// import a deploy makes has its log read: for dropped data, for any data
// warning (XMLSrv_W_DD_*) and for any error (Severity Error, a non-zero
// error count; the imports run with continueOnErrors):
//
//   - a download fails before anything goes to the controller (the
//     imports build a scratch project first);
//   - an online edit refuses before the import when the data it carries
//     does not follow the controller's own Add-On Instruction (the
//     definition there is the one Studio checks against), and reads the
//     import's log after it all the same.

// ImportLogError is an import the SDK reported done whose log says it
// did not take everything: Studio dropped some tags' data, or logged an
// error (an import runs with continueOnErrors, so an error there does not
// fail the call).
type ImportLogError struct {
	Step     string   // the import: "SDK import (program)", …
	Dropped  []string // the tags whose data did not go in, as the log names them
	Problems []string // the log's other errors and data warnings, as it words them
}

func (e *ImportLogError) Error() string {
	var parts []string
	if len(e.Dropped) > 0 {
		parts = append(parts, "Studio did not take the data of "+strings.Join(e.Dropped, ", ")+
			" (its members are not in the order and names of the type's definition), so it would start at the type's defaults")
	}
	if len(e.Problems) > 0 {
		parts = append(parts, "the import log reports: "+strings.Join(e.Problems, "; "))
	}
	return e.Step + ": " + strings.Join(parts, "; and ") + ". Nothing was written with it; check the block's parameters against the controller's Add-On Instruction"
}

var (
	droppedRe   = regexp.MustCompile(`(?i)\bdata for '([^']+)' (?:will|could) not be imported`)
	exceptionRe = regexp.MustCompile(`(?s)<Exception\b([^>]*)>(.*?)</Exception>`)
	severityRe  = regexp.MustCompile(`(?i)\bSeverity=['"]Error['"]`)
	ddRe        = regexp.MustCompile(`\bXMLSrv_W_DD_\w*|\bXMLSrv_E_INCORRECT_NAME_OF_MEM_FOUND\b`)
	cdataRe     = regexp.MustCompile(`(?s)<!\[CDATA\[(.*?)\]\]>`)
	summaryRe   = regexp.MustCompile(`<Summary\b[^>]*\bErrors="(\d+)"`)
)

// importLog reads an import's log out of its events: the tags whose data
// Studio dropped, and its other errors and data warnings.
func importLog(evs []logixd.Event) (dropped, problems []string) {
	var b strings.Builder
	for _, e := range evs {
		b.WriteString(strings.TrimPrefix(strings.TrimSpace(e.Message), "ImportLog"))
		b.WriteByte('\n')
	}
	log := b.String()
	seen := map[string]bool{}
	drop := func(tag string) {
		if !seen["t:"+tag] {
			seen["t:"+tag] = true
			dropped = append(dropped, tag)
		}
	}
	problem := func(text string) {
		text = strings.Join(strings.Fields(text), " ")
		if !seen["p:"+text] {
			seen["p:"+text] = true
			problems = append(problems, text)
		}
	}
	for _, m := range droppedRe.FindAllStringSubmatch(log, -1) {
		drop(m[1])
	}
	for _, m := range exceptionRe.FindAllStringSubmatch(log, -1) {
		attrs, body := m[1], m[2]
		if droppedRe.MatchString(body) {
			continue // named above
		}
		if severityRe.MatchString(attrs) || ddRe.MatchString(attrs) {
			text := ddRe.FindString(attrs)
			if c := cdataRe.FindStringSubmatch(body); c != nil {
				text = c[1]
			}
			if text == "" {
				text = strings.TrimSpace(attrs)
			}
			problem(text)
		}
	}
	if len(problems) == 0 {
		for _, m := range summaryRe.FindAllStringSubmatch(log, -1) {
			if m[1] != "0" {
				problem("the summary counts " + m[1] + " error(s)")
			}
		}
	}
	return dropped, problems
}

// checkImport is importLog as the error a step returns, nil for a clean
// import.
func checkImport(step string, evs []logixd.Event) error {
	dropped, problems := importLog(evs)
	if len(dropped) == 0 && len(problems) == 0 {
		return nil
	}
	return &ImportLogError{Step: step, Dropped: dropped, Problems: problems}
}

// AOIOrderError is an online edit refused before the import: the data it
// carries for an Add-On Instruction instance does not follow the
// controller's definition of the block, so Studio would drop it.
type AOIOrderError struct {
	Tag, AOI  string
	Want, Got []string // the members, the controller's order and the edit's
}

func (e *AOIOrderError) Error() string {
	return fmt.Sprintf("tag %s: its data lists %s's members as %s, but the controller's Add-On Instruction %s has %s; Studio would drop the data and start the tag at the defaults. "+
		"Declare the block's parameters in the controller's order (or download the project, which writes the block too)",
		e.Tag, e.AOI, strings.Join(e.Got, ", "), e.AOI, strings.Join(e.Want, ", "))
}

// aoiOrders is each Add-On Instruction's data members, by lower-case
// name: its Input and Output parameters (EnableIn and EnableOut among
// them) in definition order. An InOut parameter is a reference and has
// none.
func aoiOrders(f *l5x.File) map[string][]string {
	out := map[string][]string{}
	if f == nil || f.Controller == nil {
		return out
	}
	for _, a := range f.Controller.AOIs {
		var ms []string
		for _, p := range a.Parameters {
			if !strings.EqualFold(p.Usage, "InOut") {
				ms = append(ms, p.Name)
			}
		}
		out[strings.ToLower(a.Name)] = ms
	}
	return out
}

var (
	tagOpenRe = regexp.MustCompile(`<Tag Name="([^"]+)"[^>]*\bDataType="([^"]+)"[^>]*>`)
	memberRe  = regexp.MustCompile(`<DataValueMember Name="([^"]+)"`)
)

// checkAOIOrder refuses a document that carries an Add-On Instruction
// instance's Decorated data whose members are not the controller's
// definition's, in its order. A tag of a type the controller has no
// Add-On Instruction of is not this check's (the import's own log is).
func checkAOIOrder(doc []byte, orders map[string][]string) error {
	s := string(doc)
	locs := tagOpenRe.FindAllStringSubmatchIndex(s, -1)
	var errs []*AOIOrderError
	for _, l := range locs {
		name, typ := s[l[2]:l[3]], s[l[4]:l[5]]
		want, ok := orders[strings.ToLower(typ)]
		if !ok || strings.HasSuffix(s[l[0]:l[1]], "/>") {
			continue
		}
		body := s[l[1]:]
		end := strings.Index(body, "</Tag>")
		if end < 0 {
			continue
		}
		body = body[:end]
		i := strings.Index(body, `<Structure DataType="`)
		if i < 0 {
			continue // no data: the controller's values stand
		}
		var got []string
		for _, m := range memberRe.FindAllStringSubmatch(body[i:], -1) {
			got = append(got, m[1])
		}
		if !sameNames(want, got) {
			errs = append(errs, &AOIOrderError{Tag: name, AOI: typ, Want: want, Got: got})
		}
	}
	if len(errs) == 0 {
		return nil
	}
	sort.SliceStable(errs, func(i, j int) bool { return errs[i].Tag < errs[j].Tag })
	return errs[0]
}

func sameNames(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !strings.EqualFold(a[i], b[i]) {
			return false
		}
	}
	return true
}
