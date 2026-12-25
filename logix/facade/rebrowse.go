package facade

import (
	"cmp"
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

// After a deploy through serve, the facade browses the controller again.
// The tags it serves were bound from the browse at start: the runtime's
// tag set, the driver's manifest and the writer's bindings are all fixed
// then. A deploy can add a tag (an online edit creates the tags a new rung
// uses), take one away or change its type. Serve cannot rebind in place,
// so it says so, loudly: the gateway's status turns degraded, names what
// changed, and says to restart serve, instead of a Live Values panel that
// silently lacks the new tags (or a driver that, after a reconnect, keeps
// failing with a message about `naut eip import`).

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

// rebrowseTimeout bounds one browse after a deploy.
const rebrowseTimeout = time.Minute

// rebrowse browses the controller again and records whether its tags
// still match the ones bound: the verdict of the last browse stands, so a
// later deploy that puts things back clears it. Browses run one at a time,
// in deploy order. A browse that fails leaves the verdict as it was.
func (f *Facade) rebrowse(ctx context.Context) {
	f.rebrowseMu.Lock()
	defer f.rebrowseMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, rebrowseTimeout)
	defer cancel()
	br, err := f.browse(ctx)
	if err != nil {
		f.log.Warn("logix serve: browsing the controller after a deploy failed; its tags may have changed", "error", err)
		return
	}
	if len(br.SkippedScopes) > 0 {
		// Those scopes' tags are missing from this browse, so it would
		// report them gone.
		unread := "after a deploy, the tag list of " + strings.Join(br.SkippedScopes, ", ") +
			" could not be read; its tags may have changed. Restart `naut logix serve` to read them"
		f.driftMu.Lock()
		f.unread = unread
		f.driftMu.Unlock()
		f.log.Warn("logix serve: " + unread)
		return
	}
	gen, err := codegen.Generate(br, codegen.Options{Patterns: f.opts.Tags, Host: f.opts.Host, Slot: f.opts.Slot})
	if errors.Is(err, codegen.ErrNoTagsMatched) {
		// The project downloaded has no tags (#2160): nothing to bind.
		gen, err = codegen.Output{}, nil
	}
	if err != nil {
		f.log.Warn("logix serve: the controller's tags after a deploy could not be bound; they may have changed", "error", err)
		return
	}
	drift := tagDrift(f.manifest, gen.Manifest)
	f.driftMu.Lock()
	f.drift, f.unread = drift, ""
	f.driftMu.Unlock()
	if drift != "" {
		f.log.Warn("logix serve: " + drift)
	}
}

// tagsChanged is what the gateway says after a re-browse: how the
// controller's tags differ from the ones bound, else that a scope of them
// could not be read, else "".
func (f *Facade) tagsChanged() string {
	f.driftMu.Lock()
	defer f.driftMu.Unlock()
	return cmp.Or(f.drift, f.unread)
}

// tagDrift says how the controller's tags (now) differ from the ones bound
// at start, or "" when they do not: tags new, gone, or changed (another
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
	return "the controller's tags changed since this serve started: " + strings.Join(parts, ", ") +
		". Restart `naut logix serve` to read them"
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
