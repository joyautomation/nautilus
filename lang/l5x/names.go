package l5x

import (
	"strings"

	"github.com/joyautomation/nautilus/lang/st"
)

// The way back from Ident. A Logix tag called Retain is retain_ in
// nautilus, where RETAIN is a word of the language; LogixName gives the
// controller its own name again. Logix takes no name that ends in an
// underscore, so a name of that form is always one nautilus respelled.

// notLogixNames are the keywords that stay as they are, so that a name made
// of one is refused: Logix reads them as an operator or a literal.
var notLogixNames = map[string]bool{"AND": true, "OR": true, "NOT": true, "XOR": true, "MOD": true, "TRUE": true, "FALSE": true}

// LogixName is the controller's name for a nautilus name: Ident's inverse.
// A keyword with one underscore after it (retain_) loses the underscore;
// every other name comes back unchanged.
func LogixName(name string) string {
	if word, ok := strings.CutSuffix(name, "_"); ok && st.IsKeyword(word) && !notLogixNames[strings.ToUpper(word)] {
		return word
	}
	return name
}

// OperatorName says whether a nautilus name (mod_) can only stand for a word
// Logix has as an operator or a literal, and which: LogixName leaves it, and
// no Logix name is made of it.
func OperatorName(name string) (word string, ok bool) {
	word, ok = strings.CutSuffix(name, "_")
	word = strings.ToUpper(word)
	if !ok || !notLogixNames[word] {
		return "", false
	}
	return word, true
}

// ProgramTagName is the Logix program's own tag that a nautilus tag named
// <Program>_<Tag> stands for, as the controller has it; false when the name
// does not start with the program's and an underscore. A program called like
// a keyword (Retain) is written Retain_ by the import, so its tags are
// Retain__<Tag>; Retain_<Tag>, written by hand, is taken too.
func ProgramTagName(name, program string) (string, bool) {
	for _, pre := range []string{Ident(program) + "_", program + "_"} {
		if len(name) > len(pre) && strings.EqualFold(name[:len(pre)], pre) {
			return LogixName(name[len(pre):]), true
		}
	}
	return "", false
}

// SameName is why two tags of a project cannot both be written: the
// controller has one name for them, logix.
func SameName(a, b, logix string) string {
	if b < a {
		a, b = b, a
	}
	return "tags " + a + " and " + b + " are both the controller's " + logix + ": rename one of them, or remove it"
}

// LogixNames is Logix rung or ST text with every name in it, a member's
// too, as the controller has it (LogixName). String literals and, in ST,
// comments stay as they are.
func LogixNames(text string, st bool) string {
	if !strings.Contains(text, "_") {
		return text
	}
	return mapIdents(text, st, true, func(word string, _ bool) string { return LogixName(word) })
}

// EachIdent calls f with each identifier of Logix rung or ST text that is
// not in a string literal or a comment, and whether it is a member.
func EachIdent(text string, st bool, f func(word string, member bool)) {
	mapIdents(text, st, true, func(word string, member bool) string {
		f(word, member)
		return word
	})
}
