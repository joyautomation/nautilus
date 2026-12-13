package diff

import (
	"strings"
	"testing"
)

// A main routine of unwired JSRs runs them sheet by sheet, each sheet left
// to right by X and, at one X, top to bottom by Y (both measured on
// Echo). Their order is compared: the same calls in another order is
// CHANGED, the same order drawn elsewhere is
// EQUIVALENT-TEXT (a dispatcher's drawing is display only), and
// two calls at one X and Y on one sheet are REFUSED (which runs first is
// not measured).
func TestFBDUnwiredJSRsAreOrderedByPlace(t *testing.T) {
	jsr := func(id, x, y, routine string) string {
		return `<JSR ID="` + id + `" X="` + x + `" Y="` + y + `" Routine="` + routine + `"/>`
	}
	sheet := func(n, body string) string { return `<Sheet Number="` + n + `">` + body + `</Sheet>` }
	base := sheet("1", jsr("0", "80", "40", "A")+jsr("1", "300", "40", "B")) + sheet("2", jsr("2", "80", "40", "C"))

	want(t, fbdVerdict(t, base, base), Same)

	// IDs renumbered, the same places: SAME.
	renumbered := sheet("1", jsr("7", "80", "40", "A")+jsr("5", "300", "40", "B")) + sheet("2", jsr("3", "80", "40", "C"))
	want(t, fbdVerdict(t, base, renumbered), Same)

	// Drawn elsewhere, the same order: EQUIVALENT-TEXT, naming the places.
	moved := sheet("1", jsr("7", "10", "900", "A")+jsr("5", "20", "5", "B")) + sheet("2", jsr("3", "600", "40", "C"))
	got := fbdVerdict(t, base, moved)
	want(t, got, EquivalentText)
	if !strings.Contains(strings.Join(got.Details, "\n"), "jsr a at sheet 1 (10, 900)") {
		t.Errorf("the moved call should be named: %v", got.Details)
	}
	// A third, empty sheet: EQUIVALENT-TEXT too.
	want(t, fbdVerdict(t, base, base+sheet("3", "")), EquivalentText)

	// A and B swapped by X: the calls run in another order.
	swapped := sheet("1", jsr("0", "300", "40", "A")+jsr("1", "80", "40", "B")) + sheet("2", jsr("2", "80", "40", "C"))
	got = fbdVerdict(t, base, swapped)
	want(t, got, Changed)
	if !strings.Contains(strings.Join(got.Details, "\n"), "another order") {
		t.Errorf("the swap should be named as an order change: %v", got.Details)
	}

	// The sheet decides before X: C moved to sheet 1, left of A.
	sheetFirst := sheet("1", jsr("2", "10", "40", "C")+jsr("0", "80", "40", "A")+jsr("1", "300", "40", "B")) + sheet("2", "")
	want(t, fbdVerdict(t, base, sheetFirst), Changed)

	// At one X the lower Y runs first (measured on Echo): A above B is
	// A then B; B moved above A at the same X is another order.
	column := sheet("1", jsr("0", "80", "40", "A")+jsr("1", "80", "140", "B")) + sheet("2", jsr("2", "80", "40", "C"))
	want(t, fbdVerdict(t, column, column), Same)
	flipped := sheet("1", jsr("0", "80", "140", "A")+jsr("1", "80", "40", "B")) + sheet("2", jsr("2", "80", "40", "C"))
	got = fbdVerdict(t, column, flipped)
	want(t, got, Changed)
	if !strings.Contains(strings.Join(got.Details, "\n"), "another order") {
		t.Errorf("the Y flip should be an order change: %v", got.Details)
	}

	// Two calls at one X and Y on one sheet: not ordered (an identical
	// filing on both sides is no difference, #1871; renumbered, REFUSED).
	tie := sheet("1", jsr("0", "80", "40", "A")+jsr("1", "80", "40", "B")) + sheet("2", jsr("2", "80", "40", "C"))
	retie := sheet("1", jsr("5", "80", "40", "A")+jsr("4", "80", "40", "B")) + sheet("2", jsr("3", "80", "40", "C"))
	got = fbdVerdict(t, tie, retie)
	want(t, got, Refused)
	if !strings.Contains(strings.Join(got.Details, "\n"), "same X and Y") {
		t.Errorf("the tie should be named: %v", got.Details)
	}
}

// With a schedule piece, an upload item no piece carries is REFUSED with the
// Unrendered cause, even where the writer would otherwise say it does not
// carry it (NOT-CARRIED): the piece that was not rendered might have. The
// schedule alone speaks for the task and the program's main routine.
func TestUnrenderedRefusesWhatNoPieceCarries(t *testing.T) {
	aoi := `<AddOnInstructionDefinition Name="Blk" Revision="1.0"><Parameters/><LocalTags/><Routines/></AddOnInstructionDefinition>`
	up := sections{aois: aoi}.xml()
	// A whole-document piece: program P's routine R, as the upload has it,
	// and a task and main routine that are not the schedule's (ignored).
	prog := sections{programs: `<Program Name="P" MainRoutineName="Wrong"><Tags/><Routines><Routine Name="R" Type="RLL"><RLLContent>` +
		`<Rung Number="0" Type="N"><Text>XIC(a)OTE(b);</Text></Rung></RLLContent></Routine></Routines></Program>`,
		tasks: `<Task Name="T" Type="CONTINUOUS"><ScheduledPrograms><ScheduledProgram Name="Q"/></ScheduledPrograms></Task>`}.xml()
	sched := []byte(`<RSLogix5000Content SchemaRevision="1.0" TargetName="C" TargetType="Controller"><Controller Name="C">` +
		`<Programs><Program Name="P" MainRoutineName="R"/></Programs>` +
		`<Tasks><Task Name="T" Type="PERIODIC" Rate="10" Priority="10" Watchdog="500" InhibitTask="false" DisableUpdateOutputs="false"><ScheduledPrograms><ScheduledProgram Name="P"/></ScheduledPrograms></Task></Tasks>` +
		`</Controller></RSLogix5000Content>`)
	o := Options{
		NotCarried: func(kind, _ string) string {
			if kind == "aoi" {
				return "the writer sends an Add-On Instruction only when a program uses it"
			}
			return ""
		},
		Unrendered: "not rendered: routine P/Q was refused",
	}
	rep, err := CompareRenders(up, []Piece{{XML: prog, Part: PartAll}, {XML: sched, Part: PartSchedule}}, o)
	if err != nil {
		t.Fatal(err)
	}
	got := verdictOf(t, rep, "aoi", "Blk")
	want(t, got, Refused)
	if len(got.Details) == 0 || got.Details[0] != o.Unrendered {
		t.Errorf("the AOI should be refused with the Unrendered cause: %v", got.Details)
	}
	want(t, verdictOf(t, rep, "task", "T"), Same)
	want(t, verdictOf(t, rep, "program", "P"), Same)
}
