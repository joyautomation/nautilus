package deploy

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A base written before structured text went out with its own comments and
// parentheses holds project fingerprints of the old text. Read as it
// stands, every ST routine would count as changed in the project. It reads
// as no base, and says why, by name.
func TestOlderWriterBaseIsNoBaseAndSaysWhy(t *testing.T) {
	dir := t.TempDir()
	b := NewBase()
	b.SetRoutine("Line/Calc", BaseRoutine{Controller: "c", Project: "p"})
	if err := b.Write(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, BaseName)
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), `"format": "1.1.st2"`) {
		t.Fatalf("a new base should carry the writer's mark:\n%s", raw)
	}
	if got, err := ReadBase(dir); err != nil || got == nil {
		t.Fatalf("a new base reads: %v", err)
	}
	old := strings.Replace(string(raw), `"format": "1.1.st2"`, `"format": "1.1"`, 1)
	if err := os.WriteFile(path, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := ReadBase(dir)
	var bad *BaseUnreadableError
	if got != nil || !errors.As(err, &bad) {
		t.Fatalf("an older base should be unreadable: %v %v", got, err)
	}
	for _, want := range []string{"older naut", "comments and parentheses", "naut logix base --accept"} {
		if !strings.Contains(bad.Why, want) {
			t.Errorf("the reason lacks %q: %s", want, bad.Why)
		}
	}
}
