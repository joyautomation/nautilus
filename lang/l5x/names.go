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

// LogixMemberName is the controller's name for a type's member: LogixName,
// but for every word. A member takes any name on Logix, the operators
// (And, Or, Not, Xor, Mod) included, so and_ goes out as And. TRUE and FALSE
// stay refused as they are for every other name.
func LogixMemberName(name string) string {
	if word, ok := strings.CutSuffix(name, "_"); ok && st.IsKeyword(word) && !literalNames[strings.ToUpper(word)] {
		return word
	}
	return name
}

// literalNames are the words no name may be made of, a member's included.
var literalNames = map[string]bool{"TRUE": true, "FALSE": true}

// MemberOperatorName is OperatorName for a type's member, which takes every
// word but the literals.
func MemberOperatorName(name string) (word string, ok bool) {
	word, ok = OperatorName(name)
	if ok && !literalNames[word] {
		return "", false
	}
	return word, ok
}

// reservedWords are the 25 words Logix refuses as the name of a tag, a type,
// a block, a block's parameter or local (measured on a controller, v38):
// the control words of its structured text, RETURN and the operators. Every
// other word of IEC 61131-3 is a name there.
var reservedWords = map[string]bool{
	"IF": true, "THEN": true, "ELSIF": true, "ELSE": true, "END_IF": true,
	"FOR": true, "TO": true, "BY": true, "DO": true, "END_FOR": true,
	"WHILE": true, "END_WHILE": true, "REPEAT": true, "UNTIL": true, "END_REPEAT": true,
	"CASE": true, "OF": true, "END_CASE": true, "RETURN": true, "EXIT": true,
	"AND": true, "OR": true, "NOT": true, "XOR": true, "MOD": true,
}

// ReservedWord says whether a name as the controller has it (LogixName's
// result) is one of the words Logix refuses for every name but a member's.
func ReservedWord(logixName string) bool { return reservedWords[strings.ToUpper(logixName)] }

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
	return mapIdents(text, st, true, func(word string, member bool) string {
		if member {
			return LogixMemberName(word)
		}
		return LogixName(word)
	})
}

// EachIdent calls f with each identifier of Logix rung or ST text that is
// not in a string literal or a comment, and whether it is a member.
func EachIdent(text string, st bool, f func(word string, member bool)) {
	mapIdents(text, st, true, func(word string, member bool) string {
		f(word, member)
		return word
	})
}
