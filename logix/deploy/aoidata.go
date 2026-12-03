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
// import a deploy makes is read for it:
//
//   - a download fails before anything goes to the controller (the
//     imports build a scratch project first);
//   - an online edit refuses before the import when the data it carries
//     does not follow the controller's own Add-On Instruction (the
//     definition there is the one Studio checks against), and reads the
//     import's log after it all the same.

// DataDroppedError is an import whose log says Studio dropped some tags'
// data.
type DataDroppedError struct {
	Step string   // the import: "SDK import (program)", …
	Tags []string // the tags whose data did not go in, as the log names them
}

func (e *DataDroppedError) Error() string {
	return fmt.Sprintf("%s: Studio did not take the data of %s (its members are not in the order and names of the type's definition), so it would start at the type's defaults; nothing was written with it. "+
		"Check the block's parameters against the controller's Add-On Instruction", e.Step, strings.Join(e.Tags, ", "))
}

var droppedRe = regexp.MustCompile(`(?i)\bdata for '([^']+)' (?:will|could) not be imported`)

// droppedData names the tags an import's log says Studio dropped the
// data of, in the order the log gives them, once each.
func droppedData(evs []logixd.Event) []string {
	var out []string
	seen := map[string]bool{}
	for _, e := range evs {
		for _, m := range droppedRe.FindAllStringSubmatch(e.Message, -1) {
			if !seen[m[1]] {
				seen[m[1]] = true
				out = append(out, m[1])
			}
		}
	}
	return out
}

// checkDropped is droppedData as the error a step returns, nil for none.
func checkDropped(step string, evs []logixd.Event) error {
	if tags := droppedData(evs); len(tags) > 0 {
		return &DataDroppedError{Step: step, Tags: tags}
	}
	return nil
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
