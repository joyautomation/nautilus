package deploy

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/logix/logixd"
	"github.com/joyautomation/nautilus/logix/writer"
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
//   - an online edit carries no data at all (OnlineDataError), and reads
//     the import's log after it all the same.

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

// importFailed is an import the SDK answered with an error, carrying
// Logix's own reason for it: the import log's summary and each error and
// warning it lists, in its words. Never the log's Collision list, which
// names every item the partial carried whether it changed or not. The
// agent's other error and warning events follow, as withEvents gives them.
func importFailed(step string, err error, evs []logixd.Event) error {
	var log, other []logixd.Event
	for _, e := range evs {
		switch {
		case strings.HasPrefix(strings.TrimSpace(e.Message), "ImportLog"):
			log = append(log, e)
		case e.Kind == "error" || e.Kind == "warning":
			other = append(other, e)
		}
	}
	if reason := importReason(log); reason != "" {
		err = fmt.Errorf("%w; Logix's import log: %s", err, reason)
	}
	return withEvents(step, err, other)
}

// importReason is what an import's log says against it: its summary, then
// each exception, "" when it holds neither.
func importReason(evs []logixd.Event) string {
	var b strings.Builder
	for _, e := range evs {
		b.WriteString(strings.TrimPrefix(strings.TrimSpace(e.Message), "ImportLog"))
		b.WriteByte('\n')
	}
	log := b.String()
	var parts []string
	if m := summaryAttrsRe.FindStringSubmatch(log); m != nil {
		w, e := attrIn(m[1], "Warnings"), attrIn(m[1], "Errors")
		parts = append(parts, fmt.Sprintf("%s error(s), %s warning(s)", orQ(e), orQ(w)))
	}
	for _, m := range exceptionRe.FindAllStringSubmatch(log, -1) {
		attrs, body := m[1], m[2]
		sev := strings.ToLower(attrIn(attrs, "Severity"))
		if sev == "" {
			sev = "exception"
		}
		code := attrIn(attrs, "Mnemonic")
		text := ""
		if c := cdataRe.FindStringSubmatch(body); c != nil {
			text = strings.Join(strings.Fields(c[1]), " ")
		}
		switch {
		case text != "" && code != "":
			parts = append(parts, fmt.Sprintf("%s: %s (%s)", sev, text, code))
		case text != "":
			parts = append(parts, sev+": "+text)
		case code != "":
			parts = append(parts, sev+": "+code)
		}
	}
	return strings.Join(parts, "; ")
}

var summaryAttrsRe = regexp.MustCompile(`<Summary\b([^>]*?)/?>`)

// attrIn is one attribute's value in an element's attribute text, quoted
// either way, "" when it is not there.
func attrIn(attrs, name string) string {
	m := regexp.MustCompile(`\b` + name + `\s*=\s*(?:"([^"]*)"|'([^']*)')`).FindStringSubmatch(attrs)
	if m == nil {
		return ""
	}
	return m[1] + m[2]
}

func orQ(s string) string {
	if s == "" {
		return "?"
	}
	return s
}

// CheckImport is checkImport for the commands that import outside a
// deploy (`naut logix push`): an *ImportLogError when the import's own
// log says it dropped a tag's data or hit an error, else nil.
func CheckImport(step string, evs []logixd.Event) error { return checkImport(step, evs) }

// checkImport is importLog as the error a step returns, nil for a clean
// import.
func checkImport(step string, evs []logixd.Event) error {
	dropped, problems := importLog(evs)
	if len(dropped) == 0 && len(problems) == 0 {
		return nil
	}
	return &ImportLogError{Step: step, Dropped: dropped, Problems: problems}
}

// OnlineDataError is an online edit refused before anything reaches the
// controller: the partial it would send carries a tag's data. An online
// edit never writes a value. The tags it names are on the controller
// already (a tag change needs a download), and the values there are the
// plant's. The writer's online partials carry no data (logix/writer
// onlineTags), and Studio ignores a context tag's data on an online
// import (measured on Echo, 2026-12-02); this guards the bytes that are
// sent, whatever wrote them.
type OnlineDataError struct {
	Tags []string // the tags whose data the partial carries, sorted
}

func (e *OnlineDataError) Error() string {
	return fmt.Sprintf("online edit would send tag data for %s; refused: an online edit never changes a value on the controller",
		strings.Join(e.Tags, ", "))
}

var (
	dataRe    = regexp.MustCompile(`<\w*Data[\s/>]`) // <Data, <DefaultData, <ForceData; not <DataType or <DataValue
	tagOpenRe = regexp.MustCompile(`<Tag\s[^>]*>`)
	tagNameRe = regexp.MustCompile(`\bName="([^"]*)"`)
)

// onlinePartial is what an online edit sends: ladder as a rung import,
// an ST routine as a whole-routine import (which the SDK also takes
// online), an FBD routine as one too (fbd.go). Both paths, Session.Edit
// and Run in Online mode, build it here
// and put it through checkOnlineData; a test swaps it for one that
// carries data.
var onlinePartial = func(language, src string, o writer.Options) ([]byte, error) {
	var p []byte
	var diags []writer.Diag
	var err error
	switch language {
	case "st":
		p, diags, err = writer.WriteRoutine("program.st", src, o)
	case "fbd":
		p, _, diags, err = writer.WriteFBDOnline(src, o)
	default:
		p, diags, err = writer.WriteRungs(src, o)
	}
	if err != nil {
		return nil, err
	}
	if len(diags) > 0 {
		return nil, &DiagError{Diags: diags}
	}
	return p, nil
}

// checkOnlineData refuses an online partial that is empty, or that
// carries data anywhere: <Data>, and <DefaultData> or <ForceData> too
// (rung text, ST lines and descriptions aside: CDATA is not looked in).
// It fails closed: data outside any tag is refused too.
func checkOnlineData(doc []byte) error {
	if len(strings.TrimSpace(string(doc))) == 0 {
		// Never reached through the writer (the program was lowered
		// before); an empty rung import would replace every running rung
		// with none.
		return errors.New("online edit would send an empty partial; refused")
	}
	s := cdataRe.ReplaceAllString(string(doc), "")
	seen := map[string]bool{}
	var tags []string
	for _, loc := range dataRe.FindAllStringIndex(s, -1) {
		name := "(data outside a tag)"
		if opens := tagOpenRe.FindAllStringIndex(s[:loc[0]], -1); len(opens) > 0 {
			last := opens[len(opens)-1]
			open := s[last[0]:last[1]]
			if m := tagNameRe.FindStringSubmatch(open); m != nil && !strings.HasSuffix(open, "/>") && !strings.Contains(s[last[1]:loc[0]], "</Tag>") {
				name = m[1]
			}
		}
		if !seen[name] {
			seen[name] = true
			tags = append(tags, name)
		}
	}
	if len(tags) == 0 {
		return nil
	}
	sort.Strings(tags)
	return &OnlineDataError{Tags: tags}
}
