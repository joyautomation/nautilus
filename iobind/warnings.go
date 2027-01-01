package iobind

import (
	"fmt"
	"math"
	"strings"

	"github.com/joyautomation/nautilus/internal/iolist"
)

// Verdict is what a driver does with a row's fail: when the row's I/O is
// lost (docs/design/io-list.md §5).
type Verdict int

const (
	// Recorded: the driver does nothing with it; the device's or module's
	// own configuration decides. IO020.
	Recorded Verdict = iota
	// Enforced: the driver itself puts the output in that state.
	Enforced
	// Contradicted: the driver puts the output in another state. IO021.
	Contradicted
)

// FailCase is one row's fail: as its driver sees it.
type FailCase struct {
	// Driver is the module's driver type, or the type of the driver behind
	// a row bound elsewhere; "" with bindings off.
	Driver string
	Kind   string
	Fail   any
	// RawZero is the engineering value of a raw 0 (an AO's offset).
	RawZero float64
	// Rack is a vendor rack card's channel (§3.4): no driver binds it, and
	// the card's own configuration in the controller decides.
	Rack string
}

// failRules is what each driver does on loss of its I/O. A driver not
// here enforces nothing, so every fail: on it is Recorded. Today a list
// binds Modbus modules only, and Modbus writes nothing on loss, so no row
// a list binds can be Enforced or Contradicted until PLCnext modules join
// the list (#1706 slice 5).
var failRules = map[string]func(FailCase) (Verdict, string){
	// The PLCnext output watchdog zeroes the output frame (plcnext/driver.go):
	// a DO goes off, and an AO goes to its raw zero.
	"plcnext": func(c FailCase) (Verdict, string) {
		switch c.Kind {
		case iolist.DO:
			if c.Fail == "off" {
				return Enforced, ""
			}
			return Contradicted, "the PLCnext output watchdog turns the output off when the I/O is lost"
		case iolist.AO:
			if v, ok := number(c.Fail); ok && near(v, c.RawZero) {
				return Enforced, ""
			}
			return Contradicted, fmt.Sprintf("the PLCnext output watchdog drives the output to its raw zero (%g here) when the I/O is lost", c.RawZero)
		}
		return Recorded, ""
	},
}

// FailCase is row i's fail: as its driver sees it. On a module the driver
// is "" with bindings off, and every module a list binds is a Modbus
// module (module()). A row bound elsewhere is against the driver behind
// its member, with bindings on or off: the list does not bind it, so its
// bind: does not change what does (§3.3, §5). RawZero is the engineering
// value of a raw 0, from either scaling form.
func (s *Set) FailCase(i int) FailCase {
	f := s.File
	sig := &f.Signals[i]
	c := FailCase{Kind: s.kind[i], Fail: sig.Fail}
	if f.RackRow(sig) {
		// No driver of nautilus's: Recorded, with bindings on or off, since
		// the card's configuration decides in the field either way.
		c.Rack = f.Modules[sig.Module].ID
		return c
	}
	switch b := s.bound[i]; {
	case b != nil:
		c.Driver = b.Driver
	case s.Bind && sig.Module >= 0 && s.Drivers[sig.Module] != "":
		c.Driver = "modbus"
	}
	_, c.RawZero = scaling(sig, f.ChannelGroup(sig))
	return c
}

// scaling is a row's scale and offset (§4): from range and raw (the row's
// raw, else its group's), or as given.
func scaling(sig *iolist.Signal, g *iolist.Group) (scale, offset float64) {
	if sig.Range != nil {
		raw := sig.Raw
		if raw == nil && g != nil {
			raw = g.Raw
		}
		if raw == nil || raw.Hi == raw.Lo {
			return 0, 0 // iolist refused it
		}
		scale = (sig.Range.Hi - sig.Range.Lo) / (raw.Hi - raw.Lo)
		return scale, sig.Range.Lo - raw.Lo*scale
	}
	if sig.Scale != nil {
		scale = *sig.Scale
	}
	if sig.Offset != nil {
		offset = *sig.Offset
	}
	return scale, offset
}

// FailVerdict is what c's driver does with its fail:, and for a
// contradiction, why. A rack card's channel is Recorded: nautilus drives
// no card, so it neither enforces nor contradicts (§5).
func FailVerdict(c FailCase) (Verdict, string) {
	if c.Rack != "" {
		return Recorded, ""
	}
	if rule := failRules[strings.ToLower(c.Driver)]; rule != nil {
		return rule(c)
	}
	return Recorded, ""
}

// near compares two engineering values to the precision a range form's
// division leaves ((hi-lo)/(rhi-rlo) need not divide evenly).
func near(a, b float64) bool {
	return math.Abs(a-b) <= 1e-9*math.Max(1, math.Max(math.Abs(a), math.Abs(b)))
}

func number(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint64:
		return float64(n), true
	case float64:
		return n, true
	}
	return 0, false
}

// The warnings check.disable may switch off project-wide (iolist.Rules).
// IO020 is not among them: it is silenced on its row, with a reason saying
// where the fail state is enforced (§5, §6).
var Disableable = iolist.Disableable

// Checks holds the rows to the rules naut check runs after load (§6):
// IO010 (a hardwired input nothing references), IO012 (an unverified row),
// IO020 (a fail: recorded, not enforced) and IO021 (a fail: the driver
// contradicts). referenced says whether anything names a tag: a program,
// an alarm, a screen or an asset type. disabled holds the check.disable
// IDs (upper case). A row's allow: silences a warning with its reason;
// errors are never silenced.
func (s *Set) Checks(referenced func(tag string) bool, disabled map[string]bool) (errs, warns []iolist.Problem) {
	return s.ChecksAll(referenced, disabled, nil)
}

// ChecksAll is Checks that also gives silenced, when set, each warning a
// row's allow: or disabled switched off, with the row's reason.
func (s *Set) ChecksAll(referenced func(tag string) bool, disabled map[string]bool, silenced func(p iolist.Problem, reason string)) (errs, warns []iolist.Problem) {
	f := s.File
	for i := range f.Signals {
		sig := &f.Signals[i]
		tag := s.tag[i]
		if sig.Spare || tag == "" {
			continue
		}
		warn := func(id, format string, a ...any) {
			p := iolist.Problem{File: f.Name, Line: sig.Line, ID: id, Msg: fmt.Sprintf(format, a...)}
			reason, ok := sig.Allow[id]
			if ok || disabled[id] && contains(Disableable, id) {
				if silenced != nil {
					silenced(p, reason)
				}
				return
			}
			warns = append(warns, p)
		}
		kind := s.kind[i]

		// IO010: only a hardwired input. A networked device's inputs are
		// telemetry; an output no program writes has its own warning.
		if sig.Module >= 0 && sig.Channel >= 0 && (kind == iolist.DI || kind == iolist.AI) && !sig.Monitor && !referenced(tag) {
			warn("IO010", "signal %s (%s, at %s) is wired and nothing reads it: no program, alarm, screen or asset type names %s. Use it, give the row monitor: true when only people read it, or make the channel a spare", sig.Signal, tag, sig.At, tag)
		}
		if sig.Unverified {
			warn("IO012", "signal %s is unverified: true: check the row against the drawing or the device's document, then give it doc: in place of unverified", sig.Signal)
		}
		if sig.Fail != nil {
			c := s.FailCase(i)
			switch v, why := FailVerdict(c); v {
			case Contradicted:
				errs = append(errs, iolist.Problem{File: f.Name, Line: sig.Line, ID: "IO021", Msg: fmt.Sprintf("signal %s: fail: %v is contradicted: %s. Give the fail: the driver delivers, or configure the output's loss behaviour so it matches", sig.Signal, sig.Fail, why)})
			case Recorded:
				if c.Rack != "" {
					warn("IO020", "signal %s: fail: %v is recorded, not enforced by nautilus: rack card %s is the controller's, and its module configuration decides what happens when the I/O is lost (an output card's fault and program mode states). Once you have set it there, say where with allow: { IO020: \"<where it is enforced>\" }", sig.Signal, sig.Fail, c.Rack)
					break
				}
				by := "by " + c.Driver
				switch {
				case s.bound[i] != nil && c.Driver == "":
					by = "by the " + s.bound[i].What
				case c.Driver == "":
					by = "here (bindings off: this build binds nothing)"
				}
				warn("IO020", "signal %s: fail: %v is recorded, not enforced %s: the device's or module's own configuration decides what happens when the I/O is lost. Once you have set it there, say where with allow: { IO020: \"<where it is enforced>\" }", sig.Signal, sig.Fail, by)
			}
		}
	}
	return errs, warns
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
