package writer

import (
	"fmt"
	"regexp"
	"strings"
)

// An import that did not carry everything (#1844). `naut logix import`
// keeps what it could not carry as comments in the program ("// not
// imported (TND: ...): <rung text>"), and says in the header that the
// program is NOT deployable until they are rewritten. A write that sends
// such a routine to a controller would silently leave that logic out, so
// every writer entry that produces something for a controller refuses it,
// with no override: fix or delete the rungs.
//
// The refusal looks at the comment form itself, not only the header, so
// deleting the header while a not-imported rung remains does not get past
// it; the header alone also refuses (an ST routine the import left
// incomplete has no comment, only the header), so a user who has fixed the
// routine deletes the header lines too.

// IncompleteImportError is a write refused because the source still holds
// logic the import could not carry.
type IncompleteImportError struct {
	// Routine is the PROGRAM or FUNCTION_BLOCK, "" when the source names none.
	Routine string
	// Omitted lists each rung or network left as a comment, "rung 3 TND".
	Omitted []string
	// Header is set when the NOT deployable header is present.
	Header bool
}

func (e *IncompleteImportError) Error() string {
	name := e.Routine
	if name == "" {
		name = "this program"
	}
	what := "its header says NOT deployable"
	if len(e.Omitted) > 0 {
		what = "not carried: " + strings.Join(e.Omitted, ", ")
	}
	return fmt.Sprintf("%s is an import that did not carry every rung or statement (%s): writing it would leave that logic off the controller. Rewrite it in nautilus or delete it, and delete the header's NOT deployable lines; this is never overridden", name, what)
}

var (
	notImportedRe = regexp.MustCompile(`^\s*//\s*not imported \(([A-Za-z0-9_]+)`)
	routineRe     = regexp.MustCompile(`(?m)^\s*(?:PROGRAM|FUNCTION_BLOCK|FUNCTION)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	unitRe        = regexp.MustCompile(`^\s*(RUNG|NETWORK)\b`)
	spaceRe       = regexp.MustCompile(`\s+`)
)

// IncompleteImport reports the logic src still holds as not-imported
// comments, or nil when it is whole.
func IncompleteImport(src string) *IncompleteImportError {
	e := &IncompleteImportError{Header: strings.Contains(spaceRe.ReplaceAllString(src, " "), "NOT deployable until")}
	unit, networks := 0, strings.Contains(src, "\n  NETWORK")
	pending := false // a NETWORK line is open and has not been charged a comment yet
	for _, line := range strings.Split(src, "\n") {
		if unitRe.MatchString(line) {
			unit++
			pending = true
			continue
		}
		m := notImportedRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		n := unit
		if networks && pending {
			n = unit - 1 // the comment sits under its NETWORK line
		} else if !networks {
			n = unit // a ladder rung kept as a comment is a rung of its own
			unit++
		}
		pending = false
		e.Omitted = append(e.Omitted, fmt.Sprintf("rung %d %s", n, m[1]))
	}
	if networks {
		for i, o := range e.Omitted {
			e.Omitted[i] = strings.Replace(o, "rung", "network", 1)
		}
	}
	if len(e.Omitted) == 0 && !e.Header {
		return nil
	}
	if m := routineRe.FindStringSubmatch(src); m != nil {
		e.Routine = m[1]
	}
	return e
}

// refuseIncomplete is the guard a writing entry runs on its source and,
// for a whole-program download, on the libraries it carries.
func refuseIncomplete(src string, libs ...string) error {
	if e := IncompleteImport(src); e != nil {
		return e
	}
	for _, l := range libs {
		if e := IncompleteImport(l); e != nil {
			return e
		}
	}
	return nil
}
