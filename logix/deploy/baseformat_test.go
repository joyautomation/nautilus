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
	// A project with no structured text keeps its older base: nothing in it
	// is of text the writer now sends otherwise.
	if got, err := ReadBase(dir); err != nil || got == nil || got.Routines["Line/Calc"].Project != "p" {
		t.Fatalf("a project without ST keeps its base: %v %v", got, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Line_Calc.st"), []byte("PROGRAM Calc\nEND_PROGRAM\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := ReadBase(dir)
	var bad *BaseUnreadableError
	if got != nil || !errors.As(err, &bad) {
		t.Fatalf("an older base should be unreadable: %v %v", got, err)
	}
	if !bad.OlderWriter {
		t.Error("the error should say the file is the older writer's")
	}
	// What the way out keeps and drops.
	b2 := NewBase()
	b2.SetRoutine("Line/Calc", BaseRoutine{Controller: "c", Project: "p"})
	b2.SetRoutine("Line/Lad", BaseRoutine{Controller: "c2", Project: "p2"})
	b2.Settings["Line.T.PRE"] = "5"
	if err := b2.Write(dir); err != nil {
		t.Fatal(err)
	}
	raw2, _ := os.ReadFile(path)
	if err := os.WriteFile(path, []byte(strings.Replace(string(raw2), `"format": "1.1.st2"`, `"format": "1.1"`, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	kept, dropped, err := ReadOlderBase(dir, func(k string) bool { return k == "Line/Calc" })
	if err != nil || dropped != 1 || len(kept.Routines) != 1 || kept.Routines["Line/Lad"].Project != "p2" || kept.Settings["Line.T.PRE"] != "5" {
		t.Errorf("the older base keeps all but the ST routine's entry: %+v dropped %d %v", kept, dropped, err)
	}
	// Two ST routines and a ladder one: both ST entries go, so each is
	// refused by name until it is accepted itself; the ladder one stays.
	b2.SetRoutine("Line/Calc2", BaseRoutine{Controller: "c3", Project: "p3"})
	if err := b2.Write(dir); err != nil {
		t.Fatal(err)
	}
	raw2, _ = os.ReadFile(path)
	_ = os.WriteFile(path, []byte(strings.Replace(string(raw2), `"format": "1.1.st2"`, `"format": "1.1"`, 1)), 0o644)
	two, dropped2, err := ReadOlderBase(dir, func(k string) bool { return strings.HasPrefix(k, "Line/Calc") })
	if err != nil || dropped2 != 2 || len(two.Routines) != 1 || !two.older["line/calc"] || !two.older["line/calc2"] || two.older["line/lad"] {
		t.Errorf("both ST entries go, the ladder one stays: %+v dropped %d %v", two, dropped2, err)
	}
	for _, want := range []string{"one accept brings back the entries of the ladder routines", "older naut", "comments and parentheses", "naut logix base --accept", "deleting it by hand also drops"} {
		if !strings.Contains(bad.Why, want) {
			t.Errorf("the reason lacks %q: %s", want, bad.Why)
		}
	}
}
