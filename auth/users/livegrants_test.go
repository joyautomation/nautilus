package users

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The live grants file round-trips, writes a revoked name's list as []
// (not null), and is refused when others may read it or when it names
// something odd; an absent one is empty.
func TestLiveGrantsFile(t *testing.T) {
	dir := t.TempDir()
	os.Chmod(dir, 0o700)
	path := LiveGrantsPath(filepath.Join(dir, FileName))
	f, err := LoadLiveGrants(path)
	if err != nil || len(f.Users) != 0 || len(f.OIDC) != 0 {
		t.Fatalf("an absent file: %+v %v", f, err)
	}
	f.Users["jsmith"] = LiveEntry{Base: []LiveGrant{{Role: "operator", Areas: []string{"sp"}}}, By: "token"}
	f.OIDC["pat@corp.example"] = LiveEntry{Grants: []LiveGrant{{Role: "viewer"}}}
	if err := SaveLiveGrants(path, f); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), `"grants": []`) {
		t.Errorf("a revoked name's list is not []: %s", b)
	}
	g, err := LoadLiveGrants(path)
	if err != nil || len(g.Users["jsmith"].Grants) != 0 || g.Users["jsmith"].Base[0].Areas[0] != "sp" || g.OIDC["pat@corp.example"].Grants[0].Role != "viewer" {
		t.Fatalf("round trip: %+v %v", g, err)
	}
	if runtime.GOOS != "windows" { // there the ACL decides, and the mode says nothing (CheckMode)
		os.Chmod(path, 0o644)
		if _, err := LoadLiveGrants(path); err == nil {
			t.Error("a file others may read was taken")
		}
	}
	os.Chmod(path, 0o600)
	os.WriteFile(path, []byte(`{"version":1,"users":{"Bad Name":{"grants":[],"base":[],"by":"","at":"0001-01-01T00:00:00Z"}},"oidc":{}}`), 0o600)
	if _, err := LoadLiveGrants(path); err == nil {
		t.Error("an odd name was taken")
	}
}
