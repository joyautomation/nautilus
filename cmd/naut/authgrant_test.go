package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/auth"
	"github.com/joyautomation/nautilus/internal/project"
)

// grantManifest is a manifest with an auth: block, comments and a custom
// role and area, as a person keeps one.
const grantManifest = `name: line1   # the line
tasks:
  - program: main.st
    scan: 100ms

# who may do what
auth:
  users:                     # viewer < operator < ...
    akhan: [engineer]        # the integrator
      # (a note under akhan)
    jsmith:
      - operator
      - {role: lead, areas: [receiving]}
      # (a note under jsmith)
  areas:
    receiving: { tags: [RCV_*] }
  roles:
    lead: { inherits: operator, allow: [shelve] }
  # session: 12h
`

func policyOf(t *testing.T, dir string) *auth.Policy {
	t.Helper()
	m, err := project.ReadManifest(os.DirFS(dir), "")
	if err != nil {
		t.Fatal(err)
	}
	return m.AuthPolicy()
}

func readManifestText(t *testing.T, dir string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "nautilus.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// naut auth grant and revoke (#1574): a new user's grant, a second role on
// an existing user (a block sequence rewritten as one line), an area
// grant, revoking one role and then the last; every other line and comment
// stays, and each step says what it changed.
func TestAuthGrantAndRevoke(t *testing.T) {
	dir := authProject(t, grantManifest)
	before := readManifestText(t, dir)

	code, _, errs := nautAuth("grant", "carol", "supervisor", "--project", dir)
	if code != 0 || !strings.Contains(errs, "auth.users.carol = [supervisor] (was none)") || !strings.Contains(errs, "naut users add carol") || !strings.Contains(errs, restartNote) {
		t.Fatalf("grant carol: %d %s", code, errs)
	}
	after := readManifestText(t, dir)
	if got := removeLines(after, before); got != "" {
		t.Errorf("granting a new user changed other lines (left: %q):\n%s", got, after)
	}
	if p := policyOf(t, dir); !p.Can(auth.User("carol"), auth.Shelve, "X").Allowed || p.Can(auth.User("carol"), auth.Force, "X").Allowed {
		t.Error("carol is not exactly a supervisor")
	}

	// a second role, on an area, for a user written as a block sequence
	if code, _, errs := nautAuth("grant", "--area", "receiving", "jsmith", "engineer", "--project", dir); code != 0 || !strings.Contains(errs, "auth.users.jsmith = [operator, {role: lead, areas: [receiving]}, {role: engineer, areas: [receiving]}]") {
		t.Fatalf("grant jsmith engineer@receiving: %d %s", code, errs)
	}
	p := policyOf(t, dir)
	if !p.Can(auth.User("jsmith"), auth.Force, "RCV_1").Allowed || p.Can(auth.User("jsmith"), auth.Force, "TANK_1").Allowed {
		t.Error("jsmith's engineer grant is not on receiving only")
	}
	// carol's line comment survives her next grant
	s := readManifestText(t, dir)
	os.WriteFile(filepath.Join(dir, "nautilus.yaml"), []byte(strings.Replace(s, "carol: [supervisor]", "carol: [supervisor] # oncall", 1)), 0o644)
	if code, _, errs := nautAuth("grant", "carol", "viewer", "--project", dir); code != 0 || !strings.Contains(readManifestText(t, dir), "carol: [supervisor, viewer]  # oncall") {
		t.Errorf("a grant lost the user's line comment: %d %s\n%s", code, errs, readManifestText(t, dir))
	}
	nautAuth("revoke", "carol", "viewer", "--project", dir)
	text := readManifestText(t, dir)
	for _, keep := range []string{"      # (a note under akhan)", "      # (a note under jsmith)", "name: line1   # the line", "# who may do what", "users:                     # viewer < operator < ...", "akhan: [engineer]        # the integrator", "  # session: 12h"} {
		if !strings.Contains(text, keep) {
			t.Errorf("lost %q:\n%s", keep, text)
		}
	}

	// the same grant again: nothing changes
	if code, _, errs := nautAuth("grant", "jsmith", "operator", "--project", dir); code != 0 || !strings.Contains(errs, "holds [operator, {role: lead") || !strings.Contains(errs, "nothing changed") {
		t.Errorf("a grant held already: %d %s", code, errs)
	}
	if readManifestText(t, dir) != text {
		t.Error("a grant held already changed the file")
	}

	// revoke one role, then the last: the user is gone, the others stay
	if code, _, errs := nautAuth("revoke", "akhan", "engineer", "--project", dir); code != 0 || !strings.Contains(errs, "removed akhan from auth.users (held [engineer])") {
		t.Fatalf("revoke akhan: %d %s", code, errs)
	}
	if p := policyOf(t, dir); p.HasUser("akhan") || !p.HasUser("carol") || !p.HasUser("jsmith") {
		t.Error("revoking akhan's only role did not remove just akhan")
	}
	if code, _, errs := nautAuth("revoke", "jsmith", "engineer", "--project", dir); code != 0 || !strings.Contains(errs, "auth.users.jsmith = [operator, {role: lead, areas: [receiving]}]") {
		t.Fatalf("revoke jsmith engineer: %d %s", code, errs)
	}
	for _, n := range []string{"carol", "jsmith"} {
		nautAuth("revoke", n, map[string]string{"carol": "supervisor", "jsmith": "operator"}[n], "--project", dir)
	}
	nautAuth("revoke", "jsmith", "lead", "--project", dir)
	m, err := project.ReadManifest(os.DirFS(dir), "")
	if err != nil {
		t.Fatalf("after revoking every user: %v\n%s", err, readManifestText(t, dir))
	}
	if len(m.Auth.Users) != 0 || !strings.Contains(readManifestText(t, dir), "users: {}") {
		t.Errorf("after revoking every user: %v\n%s", m.Auth.Users, readManifestText(t, dir))
	}
	// and a grant into users: {} again
	if code, _, errs := nautAuth("grant", "dana", "viewer", "--project", dir); code != 0 || !policyOf(t, dir).HasUser("dana") {
		t.Errorf("a grant into users: {}: %d %s\n%s", code, errs, readManifestText(t, dir))
	}
}

// naut auth init's starter block with no users is users: {}: a grant
// fills it in.
func TestAuthGrantAfterInitWithNoUsers(t *testing.T) {
	isolateState(t)
	dir := authProject(t, plainManifest)
	if code, _, errs := nautAuth("init", "--no-tls", "--project", dir); code != 0 {
		t.Fatalf("init: %d %s", code, errs)
	}
	if code, _, errs := nautAuth("grant", "Alice", "operator", "--project", dir); code != 0 {
		t.Fatalf("grant: %d %s\n%s", code, errs, readManifestText(t, dir))
	}
	if p := policyOf(t, dir); !p.HasUser("alice") || !p.Can(auth.User("alice"), auth.Write, "X").Allowed {
		t.Errorf("alice is not an operator:\n%s", readManifestText(t, dir))
	}
}

// What grant and revoke refuse, leaving the file as it was; each refusal
// names the fix.
func TestAuthGrantRefuses(t *testing.T) {
	for _, tc := range []struct {
		name     string
		manifest string
		args     []string
		want     string
	}{
		{"no auth: block", plainManifest, []string{"grant", "alice", "operator"}, "naut auth init --user alice:operator"},
		{"an unknown role", grantManifest, []string{"grant", "alice", "boss"}, `no role "boss": the roles are viewer, operator, supervisor, engineer, administrator, lead`},
		{"an unknown area", grantManifest, []string{"grant", "alice", "operator", "--area", "yard"}, `no area "yard": the areas are receiving`},
		{"a name naut users refuses", grantManifest, []string{"grant", "al ice", "operator"}, "al ice"},
		{"a role that is not a plain name", grantManifest, []string{"grant", "alice", "op: x"}, "not a plain name"},
		{"a role the user does not hold", grantManifest, []string{"revoke", "akhan", "operator"}, "akhan holds no operator grant to revoke in auth.users (holds: [engineer])"},
		{"inline users", "name: line1\ntasks:\n  - program: main.st\n    scan: 100ms\nauth:\n  users: {akhan: [engineer]}\n", []string{"grant", "alice", "operator"}, "write it that way and run again"},
		{"no role given", grantManifest, []string{"grant", "alice"}, "takes a user's name and a role"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := authProject(t, tc.manifest)
			code, _, errs := nautAuth(append(tc.args, "--project", dir)...)
			if code == 0 || !strings.Contains(errs, tc.want) {
				t.Errorf("%d %s, want %q", code, errs, tc.want)
			}
			if got := readManifestText(t, dir); got != tc.manifest {
				t.Errorf("a refusal changed the file:\n%s", got)
			}
		})
	}
}

// naut users add --role (#1574): the password and the grant in one step;
// a bad role is refused before the password is asked for, and nothing
// changes.
func TestUsersAddWithARole(t *testing.T) {
	cheapHashes(t)
	dir, _ := usersProject(t)
	code, _, errs := nautUsers(t, dir, "hunter22\n", "add", "carol", "--role", "supervisor")
	if code != 0 || !strings.Contains(errs, "add carol") || !strings.Contains(errs, "auth.users.carol = [supervisor] (was none)") || !strings.Contains(errs, restartNote) {
		t.Fatalf("add --role: %d %s", code, errs)
	}
	if p := policyOf(t, dir); !p.Can(auth.User("carol"), auth.Shelve, "X").Allowed {
		t.Error("carol is not a supervisor")
	}
	before := readManifestText(t, dir)
	code, _, errs = nautUsers(t, dir, "hunter22\n", "add", "dana", "--role", "boss")
	if code == 0 || !strings.Contains(errs, `no role "boss"`) {
		t.Errorf("add --role boss: %d %s", code, errs)
	}
	if code, out, _ := nautUsers(t, dir, "", "list"); code != 0 || strings.Contains(out, "dana") {
		t.Errorf("a refused add --role added the user anyway:\n%s", out)
	}
	if readManifestText(t, dir) != before {
		t.Error("a refused add --role changed the manifest")
	}
	if code, _, errs := nautUsers(t, dir, "", "passwd", "carol", "--role", "viewer"); code != 2 || !strings.Contains(errs, "naut auth grant") {
		t.Errorf("--role on passwd: %d %s", code, errs)
	}
}

// A built controller's naut users has no project to edit: --role is
// refused, naming the way.
func TestUsersAddWithARoleOnABuiltController(t *testing.T) {
	cheapHashes(t)
	dir, state := usersProject(t)
	m, err := project.ReadManifest(os.DirFS(dir), "")
	if err != nil {
		t.Fatal(err)
	}
	var out, errb strings.Builder
	code := usersMain([]string{"--state-dir", state, "add", "carol", "--role", "viewer"}, func(string) (*project.Manifest, string, error) { return m, "", nil },
		false, func(string) string { return "" }, strings.NewReader("hunter22\n"), &out, &errb)
	if code != 1 || !strings.Contains(errb.String(), "give --host <controller> too") {
		t.Errorf("--role on a built controller: %d %s", code, errb.String())
	}
}
