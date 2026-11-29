package acceptance

// Skipping a test (#1507): `skip: "<reason>"` on a test, or on the file for
// every test in it, switches it off and says so. The report counts a
// skipped test apart from the passed and the failed, lists it with its
// reason and place, and never counts it as passed anywhere: the alternative
// people reached for (commenting the test out) left no trace at all.
//
// `skip-until: 2027-01-31` is the guard against forgetting: the skip holds
// through that day, and after it the test runs again, fails if it still
// fails, and `naut check` warns. The key is `skip-until`, not `until`,
// because a test's own `until:` is already the settling time of its single
// step.

import (
	"fmt"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const dateLayout = "2006-01-02"

// Date is a calendar day, `2027-01-31`.
type Date string

func (d *Date) UnmarshalYAML(node *yaml.Node) error {
	if _, err := time.Parse(dateLayout, node.Value); err != nil {
		return fmt.Errorf("line %d: bad date %q (want a day like 2027-01-31)", node.Line, node.Value)
	}
	*d = Date(node.Value)
	return nil
}

// validateSkip refuses a skip with no reason, and an expiry with nothing to
// expire. where is the file (and line) the message starts with.
func validateSkip(where string, skip *string, until *Date) error {
	if skip != nil && strings.TrimSpace(*skip) == "" {
		return fmt.Errorf(`%s: skip: needs a reason, so the report can say why the test is off (skip: "waiting for the new sensor")`, where)
	}
	if skip == nil && until != nil {
		return fmt.Errorf(`%s: skip-until: has nothing to expire; add skip: "<reason>" beside it`, where)
	}
	return nil
}

func (s *Suite) validateSkip() error { return validateSkip(s.Path, s.Skip, s.SkipUntil) }

// SkipInfo is the skip that applies to one test.
type SkipInfo struct {
	Reason string
	// Until is the last day the skip holds; empty when it has no expiry.
	Until string
	// Expired is true when Until is before today: the skip no longer
	// switches the test off.
	Expired bool
}

// SkipOf is the skip that applies to t on the day today: the test's own,
// else the file's. Nil when the test is not marked.
func (s *Suite) SkipOf(t *Test, today time.Time) *SkipInfo {
	reason, until := s.Skip, s.SkipUntil
	if t.Skip != nil {
		reason, until = t.Skip, t.SkipUntil
	}
	if reason == nil {
		return nil
	}
	info := &SkipInfo{Reason: strings.TrimSpace(*reason)}
	if until != nil {
		info.Until = string(*until)
		info.Expired = today.Format(dateLayout) > info.Until
	}
	return info
}

// Skipped reports whether t is switched off on the day today.
func (s *Suite) Skipped(t *Test, today time.Time) bool {
	i := s.SkipOf(t, today)
	return i != nil && !i.Expired
}

// ExpiredSkip is a skip whose day has passed, for `naut check`.
type ExpiredSkip struct {
	Suite  string
	Line   int // the test's line (1 for a file-level skip)
	Test   string
	Reason string
	Until  string
}

// ExpiredSkips lists the tests of s whose skip has expired as of today.
func ExpiredSkips(s *Suite, today time.Time) []ExpiredSkip {
	var out []ExpiredSkip
	for _, t := range s.Tests {
		if i := s.SkipOf(t, today); i != nil && i.Expired {
			out = append(out, ExpiredSkip{s.Path, t.Line, t.Name, i.Reason, i.Until})
		}
	}
	return out
}

// skipResult is the result of a test that is switched off, or nil when it
// should run. A skipped result is not Passed.
func skipResult(s *Suite, t *Test, cfg runOptions) *Result {
	if cfg.runSkipped {
		return nil
	}
	if i := s.SkipOf(t, cfg.today()); i != nil && !i.Expired {
		return &Result{Suite: s.Path, Name: t.Name, Line: t.Line, Skipped: true, SkipReason: i.Reason, SkipUntil: i.Until}
	}
	return nil
}

// noteExpired marks a result that ran because its skip ran out.
func noteExpired(s *Suite, t *Test, cfg runOptions, r *Result) {
	if i := s.SkipOf(t, cfg.today()); i != nil && i.Expired {
		r.SkipExpired, r.SkipReason, r.SkipUntil = i.Until, i.Reason, i.Until
	}
}

// WithToday fixes the day a skip's expiry is judged against (the clock's
// today by default).
func WithToday(day time.Time) Option { return func(o *runOptions) { o.now = day } }

// WithRunSkipped runs the tests marked `skip:` anyway (`naut test -no-skip`).
func WithRunSkipped() Option { return func(o *runOptions) { o.runSkipped = true } }

func (o runOptions) today() time.Time {
	if o.now.IsZero() {
		return time.Now()
	}
	return o.now
}
