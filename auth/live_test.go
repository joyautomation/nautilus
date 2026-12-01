package auth

import (
	"slices"
	"strings"
	"testing"
)

func liveTestPolicy(t *testing.T) *Policy {
	t.Helper()
	p, err := Compile(Settings{
		Areas: map[string][]string{"sp": {"SP"}, "rcv": {"RCV_*"}},
		Users: map[string][]Grant{"jsmith": {{Role: Supervisor}}},
		OIDC:  true, OIDCUsers: map[string][]Grant{"pat@corp.example": {{Role: Operator}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// A live layer is checked against the manifest's roles and areas, and a
// name may hold nothing (revoked).
func TestCompileLiveChecks(t *testing.T) {
	p := liveTestPolicy(t)
	for _, c := range []struct {
		g    []Grant
		want string
	}{
		{[]Grant{{Role: "wizard"}}, "not a role"},
		{[]Grant{{Role: Viewer, Areas: []string{"nowhere"}}}, `no area "nowhere"`},
		{[]Grant{{Role: Viewer, Areas: []string{}}}, "covers nothing"},
	} {
		if _, err := p.CompileLive(map[string]LiveEntry{"alice": {Grants: c.g}}, nil); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: %v, want %q", c.g, err, c.want)
		}
	}
	if _, err := p.CompileLive(map[string]LiveEntry{"al ice": {}}, nil); err == nil {
		t.Error("a bad name was taken")
	}
	l, err := p.CompileLive(map[string]LiveEntry{"JSmith": {}}, map[string]LiveEntry{"pat@corp.example": {Grants: []Grant{{Role: Viewer}}}})
	if err != nil {
		t.Fatal(err)
	}
	p.SetLive(l)
	if p.HasUser("jsmith") || p.Holds(User("jsmith"), Read) {
		t.Error("a revoked user holds something")
	}
	if p.Holds(OIDC("pat@corp.example", nil), Write) || !p.Holds(OIDC("pat@corp.example", nil), Read) {
		t.Error("the OIDC name's live grants do not apply")
	}
	if got := p.ManifestGrants(false, "jsmith"); !SameGrants(got, []Grant{{Role: Supervisor}}) {
		t.Errorf("the manifest's grants: %v", got)
	}
}

// A Both entry is the lesser of the live grants and the manifest's: an
// action both allow, permissions both hold, in the areas both cover.
func TestBothIsTheLesser(t *testing.T) {
	p := liveTestPolicy(t)
	l, err := p.CompileLive(map[string]LiveEntry{"jsmith": {Grants: []Grant{{Role: Engineer, Areas: []string{"sp"}}}, Both: true}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	p.SetLive(l)
	j := User("jsmith")
	for _, c := range []struct {
		perm, target string
		want         bool
	}{
		{Shelve, "SP", true},     // supervisor (whole) and engineer (sp) both
		{Shelve, "RCV_1", false}, // engineer only on sp
		{Force, "SP", false},     // the manifest's supervisor cannot force
		{Audit, "", true},        // both hold it, whole controller
		{Write, All, false},      // every tag: only sp in the live grants
	} {
		if got := p.Can(j, c.perm, c.target); got.Allowed != c.want {
			t.Errorf("%s %s: %v, want %v", c.perm, c.target, got, c.want)
		} else if !got.Allowed && c.perm == Force && !strings.Contains(got.Reason, "lesser") {
			t.Errorf("the refusal does not say why: %s", got.Reason)
		}
	}
	if p.Holds(j, Force) || !p.Holds(j, Shelve) {
		t.Error("Holds is not the lesser")
	}
	me := p.Describe(j)
	if slices.Contains(me.Permissions[All], Force) || !slices.Contains(me.Permissions["sp"], Shelve) || slices.Contains(me.Permissions[All], Shelve) {
		t.Errorf("Describe is not the lesser: %+v", me.Permissions)
	}
}

// A broken layer leaves every local user and OIDC name with nothing, not
// the manifest's grants; OIDC groups and other principals keep theirs.
func TestBrokenLiveFailsClosed(t *testing.T) {
	p := liveTestPolicy(t)
	p.SetLive(BrokenLive())
	if p.HasUser("jsmith") || p.HasGrants(OIDC("pat@corp.example", nil)) || !p.LiveBroken() {
		t.Error("a broken live layer falls back to the manifest")
	}
	if !p.Holds(Token, Users) {
		t.Error("the token lost its role")
	}
}

// Lost is any permission held before that after does not hold as widely;
// a grant that only adds loses nothing.
func TestLost(t *testing.T) {
	me := func(perms map[string][]string) Me { return Me{Permissions: perms} }
	for _, c := range []struct {
		before, after map[string][]string
		want          bool
	}{
		{map[string][]string{All: {Read}}, map[string][]string{All: {Read, Write}}, false},
		{map[string][]string{All: {Read, Write}}, map[string][]string{All: {Read}}, true},
		{map[string][]string{All: {Write}}, map[string][]string{"sp": {Write}}, true},
		{map[string][]string{"sp": {Write}}, map[string][]string{All: {Write}}, false},
		{map[string][]string{"sp": {Write}}, map[string][]string{"rcv": {Write}}, true},
	} {
		if got := Lost(me(c.before), me(c.after)); got != c.want {
			t.Errorf("%v -> %v: %v, want %v", c.before, c.after, got, c.want)
		}
	}
	if !SameGrants([]Grant{{Role: "Viewer"}, {Role: Operator, Areas: []string{"b", "a"}}}, []Grant{{Role: Operator, Areas: []string{"A", "B"}}, {Role: Viewer}}) {
		t.Error("SameGrants depends on order or case")
	}
}
