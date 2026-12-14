package writer

import (
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// A MESSAGE tag nautilus has no READ/WRITE form for (a CIP Generic message,
// or any message no MSG sends) is carried in the tag file as
// logix: { message: '<MessageParameters …/>' } and written back byte for
// byte. The writer re-reads the text first: only canonical text, the one
// `naut logix import` writes, goes out, so what is written is what was
// carried. Anything else is refused by tag name, never written partly.
// Like every tag no program names, it is written under all-tags only.

// declareCarriedMessages makes a controller tag of every carried message.
func (lw *lowered) declareCarriedMessages() {
	if !lw.opts.AllTags {
		return
	}
	names := make([]string, 0, len(lw.opts.LogixAttrs))
	for name, a := range lw.opts.LogixAttrs {
		if a.Message != "" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		a := lw.opts.LogixAttrs[name]
		if _, declared := lw.vars[strings.ToLower(name)]; declared {
			lw.diag(ruleMessage, 0, "", "%s: the tag file carries it as a MESSAGE with its own parameters (logix: message:), and the program declares it too; a message the import has no READ/WRITE form for is written as carried, so the program may not name it", name)
			continue
		}
		if _, err := l5x.ParseMessageParameters(a.Message); err != nil {
			lw.diag(ruleMessage, 0, "", "%s: logix: message: cannot be written back exactly: %v", name, err)
			continue
		}
		lw.addTag(tagDef{Name: name, DataType: "MESSAGE", Message: &msgParams{Raw: a.Message}})
	}
}

// checkCarriedMessages refuses a program that names a carried message in
// its logic: nautilus has no form for what that message does, so the call
// would mean something it cannot say. Run once the rungs are lowered, before
// program tags are renamed.
func (lw *lowered) checkCarriedMessages() {
	for _, t := range lw.ctrlTags {
		if t.Message != nil && t.Message.Raw != "" && lw.namesTag(t.Name) {
			lw.diag(ruleMessage, t.Line, "", "%s: a message the tag file carries as it was (logix: message:) has no READ or WRITE form, so a nautilus program may not name it", t.Name)
		}
	}
}
