package deploy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

func TestBaseKeepsItsControllerAndOldOnesHaveNone(t *testing.T) {
	dir := t.TempDir()
	b := NewBase()
	b.MadeFrom(&l5x.File{Controller: &l5x.Controller{Name: "Tank", ProcessorType: "1756-L85E"}})
	if err := b.Write(dir); err != nil {
		t.Fatal(err)
	}
	got, err := ReadBase(dir)
	if err != nil || got.Controller != "Tank" || got.Processor != "1756-L85E" {
		t.Fatalf("read back: %v %+v", err, got)
	}
	// Names compare folded; the processor type is only said.
	same := &l5x.File{Controller: &l5x.Controller{Name: "TANK", ProcessorType: "1789-L10"}}
	if err := got.CheckController(same); err != nil {
		t.Errorf("same controller: %v", err)
	}
	err = got.CheckController(&l5x.File{Controller: &l5x.Controller{Name: "Press", ProcessorType: "1756-L83E"}})
	if err == nil || !strings.Contains(err.Error(), `"Tank" (1756-L85E)`) || !strings.Contains(err.Error(), `"Press" (1756-L83E)`) {
		t.Errorf("another controller: %v", err)
	}
	// A base from before names none, and writes none.
	old := NewBase()
	if err := old.Write(dir); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, BaseName))
	if strings.Contains(string(raw), "controller\"") && strings.Contains(string(raw), `"controller": "`) {
		t.Errorf("an unnamed base wrote a controller:\n%s", raw)
	}
	b2, err := ReadBase(dir)
	if err != nil || b2.CheckController(same) != nil {
		t.Errorf("an unnamed base: %v", err)
	}
}
