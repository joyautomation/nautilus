// commandage.go: a command goes out within Config.CommandMaxAge of the moment
// the runtime handed its value over, or never. The host holds commands in
// several places (no broker session, a closed write gate, a dark site, a
// failed publish), and a value that was right then may start a pump long
// after anyone wanted it, so one age covers them all: the larger of what the
// monotonic and the wall clock say has passed.

package host

import (
	"context"
	"sort"
	"strings"
	"time"
)

// defaultCommandMaxAge is Config.CommandMaxAge when it is not set.
const defaultCommandMaxAge = 10 * time.Second

// asked is the last changed value the runtime handed over for a tag, and when.
// It is kept after it expires, and across a term move (dropEarlierTerm), so
// the same value handed over again by a leader that won its lease back is
// known for the old wish it is.
type asked struct {
	value   any
	at      time.Time // when it was handed over; holding it never restarts this
	settled bool      // the site has it, or was sent it: nothing is owed
	expired bool      // already counted and logged
}

// commandAges is the writer's bookkeeping of command age, guarded by wmu.
type commandAges struct {
	asked map[string]asked
	// expired counts expired commands per edge node, cumulatively.
	expired map[string]uint64
	// clock is time.Now, unless a test set it before Start.
	clock func() time.Time
	// wall is the wall clock now. nil reads it from clock's reading (a
	// time.Now carries both). A test sets it before Start to step the wall
	// clock alone. With that fake a hand-over's own wall reading comes
	// from clock, so a command handed over after a step looks as old as
	// the step too.
	wall func() time.Time
}

// expiredCommand is one command given up on, for the log. unknown marks
// one held with no age on record (heldAgeLocked), whose age is not known.
type expiredCommand struct {
	tag     string
	age     time.Duration
	unknown bool
}

func (d *Driver) commandNow() time.Time {
	if d.ages.clock != nil {
		return d.ages.clock()
	}
	return time.Now()
}

func (d *Driver) commandMaxAge() time.Duration {
	if d.cfg.CommandMaxAge <= 0 {
		return defaultCommandMaxAge
	}
	return d.cfg.CommandMaxAge
}

// commandAge is how old a command handed over at at is at now: the larger of
// the monotonic and the wall-clock difference. The monotonic clock stops
// while the machine is suspended, so a VM paused for ten minutes would wake
// taking its held commands for seconds old; a wall clock stepped forward only
// expires a command early, which is the safe side.
func (d *Driver) commandAge(at, now time.Time) time.Duration {
	age := now.Sub(at)
	wall := now
	if d.ages.wall != nil {
		wall = d.ages.wall()
	}
	if w := wall.Round(0).Sub(at.Round(0)); w > age && !mut("wall_ignored") {
		age = w
	}
	return age
}

// tooOld says whether a command handed over at at may no longer be sent.
func (d *Driver) tooOld(at, now time.Time) bool {
	return d.commandAge(at, now) > d.commandMaxAge() && !mut("never_expires")
}

// askLocked records a changed value as asked for now, and returns when it was
// asked for. had says the runtime's last value for the tag is known: when it
// is not (a term move forgot it), the same unsent value is the same old
// command, which keeps its time. Caller holds wmu.
func (d *Driver) askLocked(name string, v any, had bool, now time.Time) time.Time {
	if o, ok := d.ages.asked[name]; ok && !had && !o.settled && sameValue(o.value, v) && !mut("term_restamps") {
		return o.at
	}
	if d.ages.asked == nil {
		d.ages.asked = map[string]asked{}
	}
	d.ages.asked[name] = asked{value: v, at: now}
	return now
}

// askedAtLocked is when v was handed over for name; ok is false for a value
// with no age (a __Rebirth, a both: command). Caller holds wmu.
func (d *Driver) askedAtLocked(name string, v any) (at time.Time, ok bool) {
	o, ok := d.ages.asked[name]
	if !ok || !sameValue(o.value, v) {
		return time.Time{}, false
	}
	return o.at, true
}

// heldAgeLocked is when a held value v for name was handed over. aged is
// false for a value with no age: a __Rebirth, a both: command. orphan is a
// value of a plain writable tag with no age on record, which is not the
// program's latest (WriteOutputs withdraws what it replaces, so this is a
// fault): it must be dropped, never sent. Caller holds wmu.
func (d *Driver) heldAgeLocked(name string, v any) (at time.Time, aged, orphan bool) {
	if at, ok := d.askedAtLocked(name, v); ok {
		return at, true, false
	}
	b, writable := d.byName[name]
	return time.Time{}, false, writable && !b.Command && !mut("orphan_sent")
}

// settleLocked says nothing is owed for name if v is what was last asked. The
// time stays: v may yet be owed again (markWritten). Caller holds wmu.
func (d *Driver) settleLocked(name string, v any) {
	if _, ok := d.askedAtLocked(name, v); ok {
		o := d.ages.asked[name]
		o.settled = true
		d.ages.asked[name] = o
	}
}

// restampLocked is what nothing may do: start the clock again for a command
// that is only held. The mutants call it. Caller holds wmu.
func (d *Driver) restampLocked(name string) {
	if o, ok := d.ages.asked[name]; ok {
		o.at = d.commandNow()
		d.ages.asked[name] = o
	}
}

// expireLocked counts a command given up on and adds it to gone, for
// logExpired, once per command. lastOut keeps the value, so a program that
// assigns it on every scan does not command it again. Caller holds wmu and
// has taken the command out of pending or queued.
func (d *Driver) expireLocked(name string, at, now time.Time, gone map[string][]expiredCommand) {
	if at.IsZero() {
		// An orphan (heldAgeLocked): counted and logged, its record left
		// alone, as it is the program's latest value's and not this one's.
		d.countExpiredLocked(name, expiredCommand{tag: name, unknown: true}, gone)
		return
	}
	if o, ok := d.ages.asked[name]; ok && o.at.Equal(at) {
		if o.expired {
			return
		}
		o.expired, o.settled = true, false
		d.ages.asked[name] = o
	}
	if mut("expiry_rearms") {
		delete(d.lastOut, name)
		delete(d.ages.asked, name)
	}
	d.countExpiredLocked(name, expiredCommand{tag: name, age: d.commandAge(at, now)}, gone)
}

// countExpiredLocked counts c for its node and adds it to gone. Caller
// holds wmu.
func (d *Driver) countExpiredLocked(name string, c expiredCommand, gone map[string][]expiredCommand) {
	node := d.byName[name].Node
	if !mut("expiry_uncounted") {
		if d.ages.expired == nil {
			d.ages.expired = map[string]uint64{}
		}
		d.ages.expired[node]++
	}
	gone[node] = append(gone[node], c)
}

// expireCommands gives up on every held command past its age: pending ones
// (no session, a closed gate) and those parked for a dark site. A passive
// host sends no commands at all, so none of its expire.
func (d *Driver) expireCommands() {
	if !d.cfg.Primary || mut("expiry_only_at_birth") {
		return
	}
	gone := map[string][]expiredCommand{}
	d.wmu.Lock()
	now := d.commandNow()
	d.expireFromLocked(d.pending, now, gone)
	for node, q := range d.queued {
		d.expireFromLocked(q, now, gone)
		if len(q) == 0 {
			delete(d.queued, node)
		}
	}
	d.wmu.Unlock()
	d.logExpired(gone)
}

// expireFromLocked takes the commands past their age out of held. Caller
// holds wmu.
func (d *Driver) expireFromLocked(held map[string]any, now time.Time, gone map[string][]expiredCommand) {
	for name, v := range held {
		at, aged, orphan := d.heldAgeLocked(name, v)
		if orphan || aged && d.tooOld(at, now) {
			delete(held, name)
			d.expireLocked(name, at, now, gone)
		}
	}
}

// maxExpiredShown bounds the tags one log line names.
const maxExpiredShown = 10

// logExpired says what was not sent, one line per edge node. Call it with no
// lock held.
func (d *Driver) logExpired(gone map[string][]expiredCommand) {
	for node, cmds := range gone {
		sort.Slice(cmds, func(i, j int) bool { return cmds[i].tag < cmds[j].tag })
		var oldest time.Duration
		var tags []string
		for _, c := range cmds {
			if !c.unknown {
				oldest = max(oldest, c.age)
			}
			if len(tags) < maxExpiredShown {
				tags = append(tags, c.tag)
			}
		}
		if more := len(cmds) - len(tags); more > 0 {
			tags = append(tags, "...")
		}
		d.log.Warn("host: commands expired and were not sent: the host could not send them within command-max-age; write a changed value to command again",
			"node", node, "count", len(cmds), "tags", strings.Join(tags, ", "),
			"age", oldest.Round(time.Millisecond), "command-max-age", d.commandMaxAge())
	}
}

// expiredCounts is the cumulative count per edge node, for Status. Takes wmu
// alone.
func (d *Driver) expiredCounts() map[string]uint64 {
	d.wmu.Lock()
	defer d.wmu.Unlock()
	out := make(map[string]uint64, len(d.ages.expired))
	for node, n := range d.ages.expired {
		out[node] = n
	}
	return out
}

// expireLoop runs expireCommands, so an expiry shows when it happens and not
// at the site's next birth. The writer checks the age again before it sends.
func (d *Driver) expireLoop(ctx context.Context) {
	t := time.NewTicker(min(max(d.commandMaxAge()/10, 10*time.Millisecond), time.Second))
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			d.expireCommands()
		}
	}
}
