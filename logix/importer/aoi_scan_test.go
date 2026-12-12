package importer

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/writer"
)

// An Add-On Instruction's scan hooks (Prescan, Postscan, EnableInFalse) run
// on the controller only when the definition turns them on, and the import
// carries the Logic routine alone. Dropping one silently would put an AOI
// on the controller without logic it had: the import marks the AOI NOT
// deployable (the writer refuses it), naming the hook, whether the flag is
// on, a routine is there, or both.
func TestAOIScanHooksAreNotCarriedAndRefused(t *testing.T) {
	const extra = `<Routine Name="Prescan" Type="RLL"><RLLContent><Rung Number="0" Type="N"><Text><![CDATA[OTL(Q);]]></Text></Rung></RLLContent></Routine>`
	base := strings.NewReplacer("@GAIN@", "", "@COUNT@", "").Replace(gainAOI)
	for _, c := range []struct {
		name, doc, want string
	}{
		{"flag only, ST-free", strings.Replace(base, `ExecutePostscan="false"`, `ExecutePostscan="true"`, 1), "Postscan is turned on"},
		{"enable-in-false flag", strings.Replace(base, `ExecuteEnableInFalse="false"`, `ExecuteEnableInFalse="true"`, 1), "EnableInFalse is turned on"},
		{"routine only", strings.Replace(base, "</Routines>\n</AddOnInstructionDefinition>", extra+"</Routines>\n</AddOnInstructionDefinition>", 1), "routine Prescan is not imported"},
		{"both", strings.Replace(strings.Replace(base, `ExecutePrescan="false"`, `ExecutePrescan="true"`, 1), "</Routines>\n</AddOnInstructionDefinition>", extra+"</Routines>\n</AddOnInstructionDefinition>", 1), "Prescan is turned on, routine Prescan is not imported"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.doc == base {
				t.Fatal("the fixture was not edited")
			}
			p := mustImport(t, []byte(c.doc))
			src := string(p.Files["lib/Gainer.ld"])
			if !strings.Contains(src, c.want) || !strings.Contains(src, "NOT deployable") {
				t.Fatalf("want %q and NOT deployable in\n%s", c.want, src)
			}
			if writer.IncompleteImport(src) == nil {
				t.Fatalf("the writer would take it:\n%s", src)
			}
			found := false
			for _, n := range p.Notes {
				found = found || (n.Reason == "aoi-scan" && strings.Contains(n.Text, c.want))
			}
			if !found {
				t.Fatalf("no aoi-scan note: %+v", p.Notes)
			}
		})
	}
	// Flags off and Logic alone: carried whole.
	p := mustImport(t, []byte(base))
	if src := string(p.Files["lib/Gainer.ld"]); strings.Contains(src, "NOT deployable") {
		t.Fatalf("a plain AOI is incomplete:\n%s", src)
	}
}
