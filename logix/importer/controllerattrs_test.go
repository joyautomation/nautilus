package importer

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// naut logix import writes target.logix.controller-attributes only where
// the export differs from the writer's default for the processor family:
// Logix Designer's own export of an L85E at its defaults gives its
// DataExchangeId alone; set AutoDiagsEnabled and
// InhibitAutomaticFirmwareUpdate off their defaults and they are written
// too; an L16ER, whose family has no AutoDiagsEnabled, the same.
func TestImportWritesControllerAttributesThatDiffer(t *testing.T) {
	attrs := func(t *testing.T, doc string) string {
		t.Helper()
		p := mustImport(t, []byte(doc))
		m := regexp.MustCompile(`(?m)^    controller-attributes:\n((?:      .*\n)*)`).FindStringSubmatch(string(p.Files["nautilus.yaml"]))
		if m == nil {
			return ""
		}
		return m[1]
	}
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join("..", "writer", "testdata", "local", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	id := regexp.MustCompile(`<Controller [^>]*?DataExchangeId="([^"]*)"`)
	l85 := read("1756-L85E.L5X")
	m := id.FindStringSubmatch(l85)
	if m == nil {
		t.Fatal("the L85E export has no controller DataExchangeId")
	}
	if got, want := attrs(t, l85), `      DataExchangeId: "`+m[1]+`"`+"\n"; got != want {
		t.Errorf("an L85E at its defaults:\n%s\nwant\n%s", got, want)
	}
	off := strings.Replace(strings.Replace(l85, `AutoDiagsEnabled="true"`, `AutoDiagsEnabled="false"`, 1), `InhibitAutomaticFirmwareUpdate="0"`, `InhibitAutomaticFirmwareUpdate="1"`, 1)
	if got, want := attrs(t, off), `      AutoDiagsEnabled: "false"`+"\n"+`      DataExchangeId: "`+m[1]+`"`+"\n"+`      InhibitAutomaticFirmwareUpdate: "1"`+"\n"; got != want {
		t.Errorf("an L85E off its defaults:\n%s\nwant\n%s", got, want)
	}
	l16 := strings.Replace(read("1769-L16ER-BB1B.L5X"), `InhibitAutomaticFirmwareUpdate="0"`, `InhibitAutomaticFirmwareUpdate="1"`, 1)
	m16 := id.FindStringSubmatch(l16)
	if m16 == nil {
		t.Fatal("the L16ER export has no controller DataExchangeId")
	}
	if got, want := attrs(t, l16), `      DataExchangeId: "`+m16[1]+`"`+"\n"+`      InhibitAutomaticFirmwareUpdate: "1"`+"\n"; got != want {
		t.Errorf("an L16ER:\n%s\nwant\n%s", got, want)
	}
}
