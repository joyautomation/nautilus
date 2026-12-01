package auth

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

// Live is the layer of role grants changed on the running controller
// (#1568: naut auth grant and revoke apply at once): a local user's or an
// OIDC name's whole grant list, set over the manifest's auth.users or
// auth.oidc.users. Build one with CompileLive; SetLive puts it in service.
//
// It changes only grants. Roles, areas, anonymous, the token's role,
// service tokens, certificates, OIDC groups, session and elevation stay
// as the manifest had them at start.
type Live struct {
	users  map[string]LiveEntry // by lowercased user name
	oidc   map[string]LiveEntry // by lowercased OIDC name
	broken bool
}

// LiveEntry is one name's grants on the live layer. Grants may be empty:
// a revoke leaves the name with nothing, whatever the manifest says.
//
// Both is set when the manifest has changed since the live edit (a deploy
// carried a git change the live edit did not see): then the lesser of the
// two applies, an action allowed only when the live grants and the
// manifest's both allow it.
type LiveEntry struct {
	Grants []Grant
	Both   bool
}

// BrokenLive is the layer of a controller whose live grants file cannot
// be read: no local user and no OIDC name holds anything by name (OIDC
// groups still do), rather than falling back to the manifest, which may
// hold a grant revoked live.
func BrokenLive() *Live { return &Live{broken: true} }

// CompileLive checks a live layer against the policy: every name valid,
// every role and area one the manifest declares. A name's grants may be
// empty (revoked).
func (p *Policy) CompileLive(users, oidc map[string]LiveEntry) (*Live, error) {
	l := &Live{users: map[string]LiveEntry{}, oidc: map[string]LiveEntry{}}
	userName := func(n string) error { return validName("user", n) }
	oidcName := func(n string) error {
		if err := ValidOIDCName(n); err != nil {
			return fmt.Errorf("auth: live oidc grant: %v", err)
		}
		return nil
	}
	for _, set := range []struct {
		what  string
		valid func(string) error
		in    map[string]LiveEntry
		out   map[string]LiveEntry
	}{{"user", userName, users, l.users}, {"oidc user", oidcName, oidc, l.oidc}} {
		for name, e := range set.in {
			key := lower(name)
			if err := set.valid(key); err != nil {
				return nil, err
			}
			if _, dup := set.out[key]; dup {
				return nil, fmt.Errorf("auth: live %s %q is given twice", set.what, name)
			}
			gs, err := p.checkGrants(set.what, name, e.Grants)
			if err != nil {
				return nil, err
			}
			set.out[key] = LiveEntry{Grants: gs, Both: e.Both}
		}
	}
	if len(l.oidc) > 0 && !p.oidc {
		return nil, fmt.Errorf("auth: live OIDC grants without an OIDC provider")
	}
	return l, nil
}

// checkGrants checks one name's grants as compileGrants does, lowercased;
// none is allowed.
func (p *Policy) checkGrants(what, name string, grants []Grant) ([]Grant, error) {
	gs := []Grant{}
	for _, g := range grants {
		role := lower(g.Role)
		if p.roles[role] == nil {
			return nil, fmt.Errorf("auth: %s %q: a grant's role is not a role: %s", what, name, p.roleList())
		}
		if g.Areas != nil && len(g.Areas) == 0 {
			return nil, fmt.Errorf("auth: %s %q: a grant with areas: [] covers nothing; leave areas out for the whole controller", what, name)
		}
		ng := Grant{Role: role}
		for _, a := range g.Areas {
			if p.areas[lower(a)] == nil {
				return nil, fmt.Errorf("auth: %s %q: no area %q", what, name, a)
			}
			ng.Areas = append(ng.Areas, lower(a))
		}
		gs = append(gs, ng)
	}
	return gs, nil
}

// SetLive puts l in service: every question asked after it returns is
// answered with it. Nil is the manifest alone.
func (p *Policy) SetLive(l *Live) { p.live.Store(l) }

// LiveBroken reports whether the live layer in service is BrokenLive's.
func (p *Policy) LiveBroken() bool {
	l := p.live.Load()
	return l != nil && l.broken
}

// ManifestGrants are the grants the manifest gives a local user (oidc
// false) or an OIDC name, by name only: nil for none.
func (p *Policy) ManifestGrants(oidc bool, name string) []Grant {
	if oidc {
		return slices.Clone(p.oidcUsers[lower(name)])
	}
	return slices.Clone(p.users[lower(name)])
}

// nameGrants are the grants a local user's or an OIDC name's own entry
// gives it now: also is the manifest's list a Both entry must agree with
// (constrained).
func (p *Policy) nameGrants(l *Live, oidc bool, name string) (gs, also []Grant, constrained bool) {
	manifest := p.users
	if oidc {
		manifest = p.oidcUsers
	}
	key := lower(name)
	if l == nil {
		return manifest[key], nil, false
	}
	if l.broken {
		return nil, nil, false
	}
	set := l.users
	if oidc {
		set = l.oidc
	}
	e, ok := set[key]
	if !ok {
		return manifest[key], nil, false
	}
	if e.Both {
		return e.Grants, manifest[key], true
	}
	return e.Grants, nil, false
}

// SameGrants reports whether a and b grant the same: the same roles over
// the same areas, whatever the order, case or repeats.
func SameGrants(a, b []Grant) bool { return slices.Equal(grantKeys(a), grantKeys(b)) }

func grantKeys(gs []Grant) []string {
	out := make([]string, 0, len(gs))
	for _, g := range gs {
		as := make([]string, len(g.Areas))
		for i, a := range g.Areas {
			as[i] = lower(a)
		}
		sort.Strings(as)
		out = append(out, lower(g.Role)+"\x00"+strings.Join(slices.Compact(as), "\x00"))
	}
	sort.Strings(out)
	return slices.Compact(out)
}

// GrantsText is grants as naut prints them: [operator, engineer on
// receiving]; "none" for none.
func GrantsText(gs []Grant) string {
	if len(gs) == 0 {
		return "none"
	}
	parts := make([]string, len(gs))
	for i, g := range gs {
		parts[i] = g.Role
		if len(g.Areas) > 0 {
			parts[i] += " on " + strings.Join(g.Areas, ", ")
		}
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// Lost reports whether after allows less than before anywhere: a
// permission before held on the whole controller that after holds only in
// areas or not at all, or one before held in an area that after holds
// neither there nor on the whole controller. Roles are not compared, only
// what they allow.
func Lost(before, after Me) bool {
	has := func(m Me, scope, perm string) bool {
		return slices.Contains(m.Permissions[All], perm) || scope != All && slices.Contains(m.Permissions[scope], perm)
	}
	for scope, perms := range before.Permissions {
		for _, perm := range perms {
			if !has(after, scope, perm) {
				return true
			}
		}
	}
	return false
}

// RolePermissions are the permissions role allows, in /api/me's order;
// nil for no role.
func (p *Policy) RolePermissions(role string) []string {
	set := p.roles[lower(role)]
	if set == nil {
		return nil
	}
	var out []string
	for _, perm := range Permissions {
		if set[perm] {
			out = append(out, perm)
		}
	}
	return out
}

// NamesHolding are the local users and OIDC names (oidc:<name>) that hold
// perm by name under the live layer l (the manifest's names and l's), and
// whether an OIDC group's grant holds it: who could still use perm.
func (p *Policy) NamesHolding(l *Live, perm string) (names []string, group bool) {
	seen := map[string]bool{}
	check := func(oidc bool, name string) {
		pr, key := User(name), "user:"+name
		if oidc {
			pr, key = OIDC(name, nil), "oidc:"+name
		}
		if !seen[key] && p.HoldsWith(l, pr, perm) {
			names = append(names, key)
		}
		seen[key] = true
	}
	for n := range p.users {
		check(false, n)
	}
	if p.oidc {
		for n := range p.oidcUsers {
			check(true, n)
		}
	}
	if l != nil {
		for n := range l.users {
			check(false, n)
		}
		if p.oidc {
			for n := range l.oidc {
				check(true, n)
			}
		}
	}
	if p.oidc {
		for _, gs := range p.oidcGroup {
			if p.holds(gs, perm) {
				group = true
			}
		}
	}
	sort.Strings(names)
	return names, group
}
