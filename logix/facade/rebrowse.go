package facade

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/joyautomation/nautilus/eip"
	"github.com/joyautomation/nautilus/eip/codegen"
	"github.com/joyautomation/nautilus/eip/logix"
)

// After a deploy through serve, and when the watch of the controller's code
// (codewatch.go) sees any other, the facade browses the controller again. A
// deploy can add a tag (a first download brings them all), take one away or
// change its type, and what serves the tags is fixed when it is built. So
// when they changed, a new set is built and put in the old one's place
// (tagset.go), and nobody has to restart serve.
//
// Only what the controller holds for certain is bound: a browse that read
// every program scope and every type, confirmed by an equal one a little
// later. None is started while a deploy runs, and nothing is bound when one
// began since: the controller is browsed again once it ends. Until then the
// old set is served. A browse that fails is tried again, and the gateway's
// status says so meanwhile.
//
// Nothing here writes to the controller: a browse and a poll only read.

// browseController dials the controller, browses it and hangs up.
func browseController(ctx context.Context, o Options) (*logix.BrowseResult, error) {
	ctrl, err := dial(ctx, o)
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", o.Host, err)
	}
	defer func() { _ = ctrl.Close() }()
	br, err := ctrl.Browse(ctx)
	if err != nil {
		return nil, fmt.Errorf("browse %s: %w", o.Host, err)
	}
	return br, nil
}

// rebrowseTimeout bounds one browse after a deploy: what naut logix serve
// gives the first one.
const rebrowseTimeout = 5 * time.Minute

// Refresh asks Run to browse the controller again and bind its tags if
// they changed. It never blocks; asked during a browse, it asks for one
// more.
func (f *Facade) Refresh() {
	select {
	case f.kick <- struct{}{}:
	default:
	}
}

// rebind browses the controller until it is known whether its tags are the
// ones bound, and binds them if not. It returns once the set served is the
// controller's, or ctx ends.
func (f *Facade) rebind(ctx context.Context) {
	var found *codegen.Output // what the last browse found, to be confirmed
	wait := min(f.settle, f.retry)
	var missed missedError // what the last browse could not read
	misses := 0            // how many in a row could not read just that
	for {
		deploys, ok := f.noDeploy(ctx)
		if !ok {
			return
		}
		out, err := f.readTags(ctx)
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			bound := f.current().manifest
			drift := tagDrift(bound, out.Manifest)
			if drift == "" {
				f.setNote("")
				return
			}
			if found == nil || tagDrift(found.Manifest, out.Manifest) != "" {
				found = &out
				if !sleep(ctx, f.settle) {
					return
				}
				continue
			}
			if err = f.swap(ctx, out, deploys); err == nil {
				f.log.Info("logix serve: "+drift+"; bound them", "tags", f.Tags())
				for _, s := range out.Skipped {
					f.log.Info("logix serve: skipped " + s)
				}
				return
			}
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, errDeployBegan) {
				found = nil // it may be changing the tags: look again after it
				continue
			}
			err = fmt.Errorf("%s, and they could not be bound: %w", drift, err)
		}
		found = nil
		var m missedError
		if errors.As(err, &m) && m == missed {
			misses++
		} else {
			missed, misses = m, 1
		}
		tick, next := time.After(wait), "Serve keeps trying; if this stays, restart `naut logix serve`"
		if m != "" && misses >= maxMisses {
			// It will not read by itself: a browse of a large controller
			// every 30 s for ever is no use to anyone.
			if f.codeState().Watch == watching {
				tick, next = nil, "Serve stopped trying; it looks again after a deploy or when the controller's code changes, or restart `naut logix serve`"
			} else {
				tick, next = time.After(f.slow), "Serve now tries only every 10 minutes and after a deploy, or restart `naut logix serve`"
			}
		}
		f.setNote(err.Error() + ". " + next)
		select {
		case <-ctx.Done():
			return
		case <-f.kick: // another deploy: look now
			wait, misses = min(f.settle, f.retry), 0
		case <-tick:
			wait = min(2*wait, f.retry)
		}
	}
}

// maxMisses is how many browses in a row may miss the same program scopes or
// types before serve stops retrying.
const maxMisses = 5

// missedError is a browse that could not read all the controller has.
type missedError string

func (e missedError) Error() string {
	return "the controller's tags may have changed: " + string(e) + " could not be read"
}

// readTags browses the controller for the tags to bind. A browse that
// could not read a program scope, or a type, is an error: the tags of
// either are missing from it and would look gone.
func (f *Facade) readTags(ctx context.Context) (codegen.Output, error) {
	ctx, cancel := context.WithTimeout(ctx, rebrowseTimeout)
	defer cancel()
	br, err := f.browse(ctx)
	if err != nil {
		return codegen.Output{}, fmt.Errorf("the controller's tags may have changed, and they could not be read again: %w", err)
	}
	if len(br.SkippedScopes) > 0 {
		return codegen.Output{}, missedError("the tag list of " + strings.Join(br.SkippedScopes, ", "))
	}
	if unread := br.UnreadTypes(); len(unread) > 0 {
		return codegen.Output{}, missedError("the type of " + listSome(unread))
	}
	out, err := codegen.Generate(br, codegen.Options{Patterns: f.opts.Tags, Host: f.opts.Host, Slot: f.opts.Slot})
	if errors.Is(err, codegen.ErrNoTagsMatched) {
		// The project downloaded has no tags (#2160): nothing to bind.
		return codegen.Output{}, nil
	}
	if err != nil {
		return codegen.Output{}, fmt.Errorf("the controller's tags may have changed, and they could not be bound: %w", err)
	}
	return out, nil
}

// noDeploy waits until no deploy runs on the program plane, and says how
// many have begun so far; false when ctx ended.
func (f *Facade) noDeploy(ctx context.Context) (deploys int, ok bool) {
	for f.prog != nil {
		now, n := f.prog.deploying()
		if !now {
			deploys = n
			break
		}
		if !sleep(ctx, min(f.settle, 100*time.Millisecond)) {
			return 0, false
		}
	}
	return deploys, ctx.Err() == nil
}

// errDeployBegan: a deploy began after the tags to bind were read.
var errDeployBegan = errors.New("a deploy began meanwhile")

// deployBegan says whether a deploy began since noDeploy counted deploys.
func (f *Facade) deployBegan(deploys int) bool {
	if f.prog == nil {
		return false
	}
	_, n := f.prog.deploying()
	return n != deploys
}

// setNote sets what the gateway says about the tags bound; "" is nothing.
func (f *Facade) setNote(s string) {
	f.mu.Lock()
	was := f.note
	f.note = s
	f.mu.Unlock()
	if s != "" && s != was {
		f.log.Warn("logix serve: " + s)
	}
}

func (f *Facade) tagsNote() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.note
}

// tagDrift says how the controller's tags (now) differ from the ones
// bound, or "" when they do not: tags new, gone, or changed (another
// type or array length, or a struct type whose members changed).
func tagDrift(bound, now eip.Manifest) string {
	types := func(m eip.Manifest) map[string]eip.TypeDef {
		out := map[string]eip.TypeDef{}
		for _, t := range m.Types {
			out[t.Name] = t
		}
		return out
	}
	bt, nt := types(bound), types(now)
	nowTags := map[string]eip.TagBinding{}
	for _, b := range now.Tags {
		nowTags[b.Name] = b
	}
	var added, gone, changed []string
	seen := map[string]bool{}
	for _, b := range bound.Tags {
		seen[b.Name] = true
		n, ok := nowTags[b.Name]
		switch {
		case !ok:
			gone = append(gone, b.Name)
		case n.Device != b.Device || n.Type != b.Type || n.ArrayLen != b.ArrayLen ||
			!sameType(bt, nt, b.Type, map[string]bool{}):
			changed = append(changed, b.Name)
		}
	}
	for _, n := range now.Tags {
		if !seen[n.Name] {
			added = append(added, n.Name)
		}
	}
	if len(added)+len(gone)+len(changed) == 0 {
		return ""
	}
	var parts []string
	for _, p := range []struct {
		what  string
		names []string
	}{{"new", added}, {"gone", gone}, {"changed", changed}} {
		if len(p.names) > 0 {
			parts = append(parts, fmt.Sprintf("%d %s (%s)", len(p.names), p.what, listSome(p.names)))
		}
	}
	return "the controller's tags changed: " + strings.Join(parts, ", ")
}

// sameType says whether the type named name, and every type its members
// use, is the same in both sets. Elementary types are not in either set.
func sameType(a, b map[string]eip.TypeDef, name string, done map[string]bool) bool {
	if done[name] {
		return true
	}
	done[name] = true
	ta, okA := a[name]
	tb, okB := b[name]
	if okA != okB {
		return false
	}
	if !okA {
		return true
	}
	if !reflect.DeepEqual(ta, tb) {
		return false
	}
	for _, f := range ta.Fields {
		if !sameType(a, b, f.Type, done) {
			return false
		}
	}
	return true
}

// listSome names at most five, sorted, and how many more there are.
func listSome(names []string) string {
	s := append([]string(nil), names...)
	sort.Strings(s)
	if len(s) <= 5 {
		return strings.Join(s, ", ")
	}
	return strings.Join(s[:5], ", ") + fmt.Sprintf(", … (+%d)", len(s)-5)
}
