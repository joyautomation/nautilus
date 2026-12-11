package st

import (
	"errors"
	"fmt"
	"sort"

	"github.com/joyautomation/nautilus/lang/ir"
)

// MaxLowerErrors caps how many lowering errors one file reports; the rest
// are counted in LowerErrors.More.
const MaxLowerErrors = 50

// LowerErrors is what LowerWithOpts returns when more than one thing in a
// file failed to lower (#1843). Error() and the first LowerError found by
// errors.As / AsLowerError are the FIRST error, so a caller that reports
// one error sees exactly what it saw when lowering stopped there. Use
// AllLowerErrors for the list. A file with a single error returns that
// error bare, not wrapped.
type LowerErrors struct {
	Errs []error // in source order, at most MaxLowerErrors
	More int     // errors past the cap, not kept
}

func (e *LowerErrors) Error() string { return e.Errs[0].Error() }

// Unwrap lets errors.Is / errors.As reach every kept error, first first.
func (e *LowerErrors) Unwrap() []error { return e.Errs }

// AllLowerErrors returns every positioned lowering error in err, in source
// order, and the count not shown past the cap. An error that is not a
// lowering error at all yields nil.
func AllLowerErrors(err error) (errs []*LowerError, more int) {
	var multi *LowerErrors
	if errors.As(err, &multi) {
		for _, e := range multi.Errs {
			if le, ok := AsLowerError(e); ok {
				errs = append(errs, le)
			} else {
				errs = append(errs, &LowerError{Err: e})
			}
		}
		return errs, multi.More
	}
	if le, ok := AsLowerError(err); ok {
		return []*LowerError{le}, 0
	}
	return nil, 0
}

// errSink collects a file's lowering errors across its POUs.
type errSink struct {
	errs []error
}

func (s *errSink) count() int { return len(s.errs) }
func (s *errSink) add(err error) {
	if err != nil {
		s.errs = append(s.errs, err)
	}
}

// result is nil when nothing failed, the lone error when one did, and a
// *LowerErrors (sorted, capped) when several did.
func (s *errSink) result() error {
	switch len(s.errs) {
	case 0:
		return nil
	case 1:
		return s.errs[0]
	}
	errs := append([]error(nil), s.errs...)
	pos := func(e error) Pos {
		if le, ok := AsLowerError(e); ok {
			return le.Pos
		}
		return Pos{}
	}
	sort.SliceStable(errs, func(i, j int) bool {
		a, b := pos(errs[i]), pos(errs[j])
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Col < b.Col
	})
	out := &LowerErrors{Errs: errs}
	if len(errs) > MaxLowerErrors {
		out.More = len(errs) - MaxLowerErrors
		out.Errs = errs[:MaxLowerErrors]
	}
	return out
}

// record files a failed statement's error and lets lowering go on. An
// undeclared name is reported once per POU: its other uses are the same
// mistake, not new ones.
func (l *lowerer) record(pos Pos, err error) {
	var u *undeclaredError
	if errors.As(err, &u) {
		if l.undeclSeen[u.key] {
			return
		}
		if l.undeclSeen == nil {
			l.undeclSeen = map[string]bool{}
		}
		l.undeclSeen[u.key] = true
	}
	err = errAt(pos, err)
	if l.prefix != "" {
		err = fmt.Errorf("%s: %w", l.prefix, err)
	}
	l.sink.add(err)
}

// undeclaredError marks an error as "this name is not declared", so record
// reports each such name once per POU. It adds no text.
type undeclaredError struct {
	key string
	err error
}

func (e *undeclaredError) Error() string { return e.err.Error() }
func (e *undeclaredError) Unwrap() error { return e.err }

func undeclared(name string, err error) error {
	return &undeclaredError{key: ir.NameKey(name), err: err}
}

// guard runs one POU's body lowering. Continuing past a failed statement
// can leave state half-built; if that makes a later statement panic and
// errors were already recorded (count > before), the panic is the
// consequence of those errors, so it is reported as such and the recorded
// errors still lead. A panic with no earlier error is a real bug and is
// not hidden.
func (l *lowerer) guard(before int, f func()) {
	defer func() {
		if r := recover(); r != nil {
			if l.sink.count() == before {
				panic(r)
			}
			l.sink.add(fmt.Errorf("internal: lowering stopped after earlier errors"))
		}
	}()
	f()
}
