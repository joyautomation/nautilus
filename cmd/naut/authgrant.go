package main

// naut auth grant / revoke and naut users add --role (#1574): give a local
// user a role, or take it away, in the manifest's auth.users, without a
// hand edit. The manifest keeps its comments and layout; only the user's
// own entry is written.

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/joyautomation/nautilus/auth"
	"github.com/joyautomation/nautilus/auth/users"
	"github.com/joyautomation/nautilus/internal/project"
)

// userGrantEdit is a planned change to one user's auth.users entry: the
// edited text is in e, checked by save.
type userGrantEdit struct {
	e         *manifestEdit
	name      string
	was, want []project.AuthGrant
	noop      bool // the user holds exactly this already (grant) or nothing to take (never: revoke refuses)
}

// planUserGrant plans granting (revoke false) or taking away (revoke true)
// role, on areas (none: the whole controller; on revoke, none means every
// grant of the role), for the local user name in the manifest at dir.
func planUserGrant(dir, manifest, name, role string, areas []string, revoke bool) (*userGrantEdit, error) {
	name = strings.ToLower(name)
	if err := users.ValidName(name); err != nil {
		return nil, err
	}
	for _, p := range append([]string{role}, areas...) {
		if !plainName(p) {
			return nil, fmt.Errorf("%q is not a plain name (letters, digits, '-', '_' and '.')", p)
		}
	}
	e, err := openManifestEdit(dir, manifest)
	if err != nil {
		return nil, err
	}
	authK, authV := child(e.root, "auth")
	if authK == nil || e.m.Auth == nil {
		return nil, fmt.Errorf("%s has no auth: block, so there is no role to grant yet: turn auth on first with naut auth init --user %s:%s", e.path, name, role)
	}
	if !knownRole(e.m.Auth, role) {
		return nil, fmt.Errorf("no role %q: the roles are %s (or add a custom one under auth.roles)", role, strings.Join(roleNames(e.m.Auth), ", "))
	}
	for _, a := range areas {
		if _, ok := e.m.Auth.Areas[a]; !ok {
			names := make([]string, 0, len(e.m.Auth.Areas))
			for n := range e.m.Auth.Areas {
				names = append(names, n)
			}
			sort.Strings(names)
			have := "none are declared (add one under auth.areas)"
			if len(names) > 0 {
				have = "the areas are " + strings.Join(names, ", ")
			}
			return nil, fmt.Errorf("no area %q: %s", a, have)
		}
	}
	p := &userGrantEdit{e: e, name: name}
	key := name
	for k, gs := range e.m.Auth.Users {
		if strings.EqualFold(k, name) {
			key, p.was = k, gs
		}
	}
	g := project.AuthGrant{Role: role, Areas: areas}
	if revoke {
		for _, h := range p.was {
			if strings.EqualFold(h.Role, role) && (len(areas) == 0 || sameAreas(h.Areas, areas)) {
				continue
			}
			p.want = append(p.want, h)
		}
		if len(p.want) == len(p.was) {
			return nil, fmt.Errorf("%s holds no %s grant%s to revoke (holds: %s)", name, role, onAreas(areas), grantsText(p.was))
		}
	} else {
		for _, h := range p.was {
			if strings.EqualFold(h.Role, role) && sameAreas(h.Areas, areas) {
				p.noop = true
			}
		}
		p.want = append(slices.Clone(p.was), g)
		if p.noop {
			return p, nil
		}
	}
	if err := p.write(authK, authV, key); err != nil {
		return nil, err
	}
	return p, nil
}

// save writes the planned edit, only when the result loads and says
// exactly what was meant: this user's grants are want, the rest of the
// manifest as it was.
func (p *userGrantEdit) save() error {
	if p.noop {
		return nil
	}
	pre := p.e.m
	_, err := p.e.save(func(post *project.Manifest) bool {
		if post.Auth == nil || post.AuthPolicy() == nil {
			return false
		}
		var got []project.AuthGrant
		for k, gs := range post.Auth.Users {
			if strings.EqualFold(k, p.name) {
				got = gs
			}
		}
		clear := func(m *project.Manifest) {
			if m.Auth == nil {
				return
			}
			a := *m.Auth
			a.Users = map[string][]project.AuthGrant{}
			for k, gs := range m.Auth.Users {
				if !strings.EqualFold(k, p.name) {
					a.Users[k] = gs
				}
			}
			m.Auth = &a
		}
		return grantsEqual(got, p.want) && sameBut(pre, post, clear)
	})
	return err
}

// write puts the user's entry, as want, into the text.
func (p *userGrantEdit) write(authK, authV *yaml.Node, key string) error {
	e := p.e
	if authV == nil || authV.Kind != yaml.MappingNode || authV.Style&yaml.FlowStyle != 0 {
		return fmt.Errorf("%s: auth: (line %d) is not written as a block (one key per line), so a command cannot edit it: write it that way and run again", e.path, authK.Line)
	}
	entry := key + ": " + grantsText(p.want)
	usersK, usersV := child(authV, "users")
	switch {
	case usersK == nil:
		return e.insertUnder(authK, authV, []string{"users:", "  " + entry})
	case usersV.Kind == yaml.MappingNode && usersV.Style&yaml.FlowStyle != 0 && len(usersV.Content) == 0:
		// users: {} (naut auth init's starter with no users): the {} goes,
		// the entry comes under it.
		if err := e.replaceOnLine(usersK.Line, "{}", ""); err != nil {
			return err
		}
		return e.insertAfterLine(usersK.Line, strings.Repeat(" ", usersK.Column+1)+entry+e.nl)
	case !blockMapping(usersV):
		return fmt.Errorf("%s: auth.users (line %d) is not written as a block (one user per line), so a command cannot edit it: write it that way and run again", e.path, usersK.Line)
	}
	nameK, nameV := child(usersV, key)
	if nameK == nil {
		return e.insertUnder(usersK, usersV, []string{entry})
	}
	from, to := nameK.Line, e.entryEnd(nameK)
	if len(p.want) == 0 {
		if err := e.replaceLines(from, to, ""); err != nil {
			return err
		}
		if len(usersV.Content) == 2 { // the only user: users: {} is left
			return e.replaceOnLine(usersK.Line, usersK.Value+":", usersK.Value+": {}")
		}
		return nil
	}
	return e.replaceLines(from, to, strings.Repeat(" ", nameK.Column-1)+entry+e.lineComment(nameK, nameV)+e.nl)
}

// lineComment is the " # ..." a key's own line ends in (its user's note,
// kept when the entry is rewritten), "" when none. Only a value that ends
// on the key's line carries one there; a "#" inside a quoted key is not
// taken for one.
func (e *manifestEdit) lineComment(k, v *yaml.Node) string {
	lines := bytes.SplitAfter(e.raw, []byte("\n"))
	if k.Line < 1 || k.Line > len(lines) {
		return ""
	}
	l := strings.TrimRight(string(lines[k.Line-1]), "\r\n")
	for _, c := range []string{k.LineComment, v.LineComment} {
		if c != "" && strings.HasPrefix(c, "#") && strings.HasSuffix(l, c) {
			return "  " + c
		}
	}
	return ""
}

// entryEnd is the last line of the mapping entry whose key is k: its own
// line and any more-indented lines after it (a block value), not the
// blank lines after those.
func (e *manifestEdit) entryEnd(k *yaml.Node) int {
	lines := bytes.SplitAfter(e.raw, []byte("\n"))
	end := k.Line
	for i := k.Line; i < len(lines); i++ { // lines[i] is line i+1
		l := strings.TrimRight(string(lines[i]), "\r\n")
		if strings.TrimSpace(l) == "" {
			continue
		}
		if len(l)-len(strings.TrimLeft(l, " ")) <= k.Column-1 {
			break
		}
		if strings.HasPrefix(strings.TrimSpace(l), "#") {
			continue // a comment line is kept unless more of the entry follows it
		}
		end = i + 1
	}
	return end
}

// replaceLines puts text (whole lines with their endings, or "") in place
// of lines from..to (1-based, inclusive).
func (e *manifestEdit) replaceLines(from, to int, text string) error {
	lines := bytes.SplitAfter(e.raw, []byte("\n"))
	if from < 1 || to < from || to > len(lines) {
		return fmt.Errorf("%s has no lines %d to %d", e.name, from, to)
	}
	var b bytes.Buffer
	for _, l := range lines[:from-1] {
		b.Write(l)
	}
	b.WriteString(text)
	for _, l := range lines[to:] {
		b.Write(l)
	}
	e.raw = b.Bytes()
	return nil
}

// replaceOnLine replaces the first old on line n (1-based) with new.
func (e *manifestEdit) replaceOnLine(n int, old, new string) error {
	lines := bytes.SplitAfter(e.raw, []byte("\n"))
	if n < 1 || n > len(lines) || !bytes.Contains(lines[n-1], []byte(old)) {
		return fmt.Errorf("%s: line %d is not as expected", e.name, n)
	}
	lines[n-1] = bytes.Replace(lines[n-1], []byte(old), []byte(new), 1)
	e.raw = bytes.Join(lines, nil)
	return nil
}

func knownRole(a *project.AuthConfig, role string) bool {
	for _, r := range roleNames(a) {
		if strings.EqualFold(r, role) {
			return true
		}
	}
	return false
}

// roleNames are the built-in roles, lowest first, then the custom ones.
func roleNames(a *project.AuthConfig) []string {
	names := []string{auth.Viewer, auth.Operator, auth.Supervisor, auth.Engineer, auth.Administrator}
	var custom []string
	for n := range a.Roles {
		custom = append(custom, n)
	}
	sort.Strings(custom)
	return append(names, custom...)
}

func sameAreas(a, b []string) bool {
	x, y := slices.Clone(a), slices.Clone(b)
	sort.Strings(x)
	sort.Strings(y)
	return slices.Equal(x, y)
}

func grantsEqual(a, b []project.AuthGrant) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !strings.EqualFold(a[i].Role, b[i].Role) || !reflect.DeepEqual(nilIfEmpty(a[i].Areas), nilIfEmpty(b[i].Areas)) {
			return false
		}
	}
	return true
}

func nilIfEmpty(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	return s
}

// grantsText is a user's grants as one flow sequence: [operator], or
// [operator, {role: engineer, areas: [receiving]}]; "none" for none.
func grantsText(gs []project.AuthGrant) string {
	if len(gs) == 0 {
		return "none"
	}
	parts := make([]string, len(gs))
	for i, g := range gs {
		parts[i] = grantSpec{role: g.Role, areas: g.Areas}.yaml()
		parts[i] = strings.TrimSuffix(strings.TrimPrefix(parts[i], "["), "]")
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func onAreas(areas []string) string {
	if len(areas) == 0 {
		return ""
	}
	return " on " + strings.Join(areas, ", ")
}

// errNoProject is naut users add --role where no project's manifest is at
// hand (a built controller's embedded one).
var errNoProject = errors.New("--role edits the project's nautilus.yaml, and there is none here, so nothing changed: on the box add the password without --role; in the project's checkout run naut auth grant <name> <role>, then deploy it")
