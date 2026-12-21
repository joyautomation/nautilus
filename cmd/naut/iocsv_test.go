package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/xlsxtab"
)

const ioCommented = `# Wet-well I/O list, reviewed by Dana.
modules:
  - id: RIO
    driver: modbus
    endpoint: 192.0.2.20
    unit-id: 3
    groups:
      DI: { channels: 8, table: discrete }
      AI: { channels: 2, table: input, format: int16, raw: [0, 10000] }
      DO: { channels: 2, table: coil }
  - { id: P101, driver: modbus, endpoint: 192.0.2.11, unit-id: 1 }
signals:
  # Level transmitter, calibrated 2026-11.
  - { signal: WetWell.Level, tag: LIT101_Level, at: RIO.AI0, range: [0, 100], desc: "Wet-well level, ft" }
  - { signal: WetWell.HiHi, tag: LSHH101, at: RIO.DI0 }
  - { signal: WetWell.Horn, at: RIO.DO1, fail: off, allow: { IO020: "relay is fail-safe" } }
  - { signal: P101.SpeedCmd, kind: AO, at: P101, table: holding, address: 2101, format: int16, scale: 0.01, rewrite: 1s }
  - { at: RIO.DI6, spare: true }
`

func csvProject(t *testing.T) string {
	t.Helper()
	dir := ioTestProject(t, "io-list: io.yaml\n")
	if err := os.WriteFile(filepath.Join(dir, "io.yaml"), []byte(ioCommented), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func ioRun(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := ioMain(args, &out, &errb)
	return code, out.String(), errb.String()
}

func exportCSV(t *testing.T, dir string) string {
	t.Helper()
	code, out, errs := ioRun(t, "export", "--project", dir)
	if code != 0 {
		t.Fatalf("export exit %d: %s", code, errs)
	}
	if !strings.Contains(errs, "comments") {
		t.Errorf("export does not say comments do not survive: %q", errs)
	}
	return out
}

func writeCSV(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "io.csv")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// Export, then import of the same CSV, changes nothing and writes nothing.
func TestIOExportImportIdentity(t *testing.T) {
	dir := csvProject(t)
	csv := exportCSV(t, dir)
	for _, want := range []string{"signal,at,tag,kind,type,range", "WetWell.Level,RIO.AI0,LIT101_Level", "[0, 100]", "RIO.DI6"} {
		if !strings.Contains(csv, want) {
			t.Errorf("csv lacks %q:\n%s", want, csv)
		}
	}
	code, out, errs := ioRun(t, "import", "--project", dir, writeCSV(t, csv))
	if code != 0 {
		t.Fatalf("import exit %d: %s%s", code, out, errs)
	}
	if !strings.Contains(out, "0 added, 0 updated, 5 unchanged, 0 not in the CSV") || !strings.Contains(out, "nothing to write") {
		t.Errorf("identity import: %s", out)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "io.yaml"))
	if string(got) != ioCommented {
		t.Errorf("io.yaml changed:\n%s", got)
	}
}

// A binding change is listed old -> new and marked; -dry-run writes
// nothing; the real run writes it and keeps every comment.
func TestIOImportBindingChange(t *testing.T) {
	dir := csvProject(t)
	csv := exportCSV(t, dir)
	edited := strings.Replace(csv, "[0, 100]", "[0, 120]", 1)
	edited = strings.Replace(edited, "WetWell.HiHi,RIO.DI0", "WetWell.HiHi,RIO.DI1", 1)
	edited = strings.Replace(edited, "Wet-well level, ft", "Wet-well level (ft)", 1)
	p := writeCSV(t, edited)

	code, out, errs := ioRun(t, "import", "--project", dir, "-dry-run", p)
	if code != 0 {
		t.Fatalf("dry run exit %d: %s%s", code, out, errs)
	}
	for _, want := range []string{
		"updated  WetWell.Level",
		"range: [0, 100] -> [0, 120]   <- rescales",
		"desc: Wet-well level, ft -> Wet-well level (ft)\n",
		"updated  WetWell.HiHi",
		"at: RIO.DI0 -> RIO.DI1   <- rebinds",
		"2 change(s) rebind or rescale",
		"dry run: nothing written",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("summary lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "desc: Wet-well level, ft -> Wet-well level (ft)   <-") {
		t.Errorf("a desc change is marked as a binding change:\n%s", out)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "io.yaml")); string(got) != ioCommented {
		t.Fatalf("dry run wrote io.yaml:\n%s", got)
	}

	if code, out, errs = ioRun(t, "import", "--project", dir, p); code != 0 {
		t.Fatalf("import exit %d: %s%s", code, out, errs)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "io.yaml"))
	for _, want := range []string{
		"# Wet-well I/O list, reviewed by Dana.",
		"# Level transmitter, calibrated 2026-11.",
		"range: [0, 120]",
		"at: RIO.DI1",
		`allow: { IO020: "relay is fail-safe" }`,
		"Wet-well level (ft)",
	} {
		if !strings.Contains(string(got), want) {
			t.Errorf("io.yaml lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(string(got), "RIO.DI0") {
		t.Errorf("old binding kept:\n%s", got)
	}
	// Only the two edited rows differ, line for line: untouched rows keep
	// their bytes, so the review diff is the change.
	was, now := strings.Split(ioCommented, "\n"), strings.Split(string(got), "\n")
	if len(was) != len(now) {
		t.Fatalf("line count %d -> %d:\n%s", len(was), len(now), got)
	}
	diff := 0
	for i := range was {
		if was[i] != now[i] {
			diff++
		}
	}
	if diff != 2 {
		t.Errorf("%d lines differ, want 2:\n%s", diff, got)
	}
}

// A list written as block mappings is merged too (the document is
// re-encoded, comments kept).
func TestIOImportBlockStyle(t *testing.T) {
	dir := ioTestProject(t, "io-list: io.yaml\n")
	block := `# kept
modules:
  - id: RIO
    driver: modbus
    endpoint: 192.0.2.20
    unit-id: 3
    groups:
      DI: { channels: 8, table: discrete }
signals:
  # first
  - signal: WetWell.HiHi
    at: RIO.DI0
    desc: float
`
	if err := os.WriteFile(filepath.Join(dir, "io.yaml"), []byte(block), 0o644); err != nil {
		t.Fatal(err)
	}
	p := writeCSV(t, "signal,at,desc\nWetWell.HiHi,RIO.DI1,high-high float\nWetWell.LoLo,RIO.DI2,low\n")
	if code, out, errs := ioRun(t, "import", "--project", dir, p); code != 0 {
		t.Fatalf("exit %d: %s%s", code, out, errs)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "io.yaml"))
	for _, want := range []string{"# kept", "# first", "at: RIO.DI1", "desc: high-high float", "signal: WetWell.LoLo"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("io.yaml lacks %q:\n%s", want, got)
		}
	}
}

// New rows are added, rows the CSV lacks are listed and kept, -prune
// removes them.
func TestIOImportAddMissingPrune(t *testing.T) {
	dir := csvProject(t)
	body := "signal,at,kind,tag,range\n" +
		"WetWell.Level,RIO.AI0,,LIT101_Level,\"[0, 100]\"\n" +
		"WetWell.LoLo,RIO.DI2,DI,LSLL101,\n"
	p := writeCSV(t, body)
	code, out, errs := ioRun(t, "import", "--project", dir, p)
	if code != 0 {
		t.Fatalf("exit %d: %s%s", code, out, errs)
	}
	for _, want := range []string{
		"added    WetWell.LoLo (at RIO.DI2, tag LSLL101, kind DI)",
		"not in the CSV, kept (-prune removes them): WetWell.HiHi, WetWell.Horn, P101.SpeedCmd, at RIO.DI6",
		"1 added, 0 updated, 1 unchanged, 4 not in the CSV",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("summary lacks %q:\n%s", want, out)
		}
	}
	got, _ := os.ReadFile(filepath.Join(dir, "io.yaml"))
	for _, want := range []string{"WetWell.HiHi", "P101.SpeedCmd", "WetWell.LoLo", "# Level transmitter", "tag: LSLL101"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("io.yaml lacks %q:\n%s", want, got)
		}
	}
	// Columns the CSV lacks leave their keys alone: Level keeps its desc.
	if !strings.Contains(string(got), "Wet-well level, ft") {
		t.Errorf("an absent column removed a key:\n%s", got)
	}

	code, out, _ = ioRun(t, "import", "--project", dir, "-prune", p)
	if code != 0 || !strings.Contains(out, "removed (-prune)") {
		t.Fatalf("prune exit %d: %s", code, out)
	}
	got, _ = os.ReadFile(filepath.Join(dir, "io.yaml"))
	if strings.Contains(string(got), "WetWell.HiHi") || strings.Contains(string(got), "P101.SpeedCmd") {
		t.Errorf("-prune left rows:\n%s", got)
	}
	// The comment above the surviving first row stays; pruning a row takes
	// only the comment directly above that row.
	if !strings.Contains(string(got), "# Level transmitter") || !strings.Contains(string(got), "# Wet-well I/O list") {
		t.Errorf("-prune removed a comment of a kept row:\n%s", got)
	}
}

// An empty cell under a column removes the key; a column the CSV lacks
// does not.
func TestIOImportEmptyCellRemovesKey(t *testing.T) {
	dir := csvProject(t)
	p := writeCSV(t, "signal,at,desc\nWetWell.Level,RIO.AI0,\n")
	if code, out, errs := ioRun(t, "import", "--project", dir, p); code != 0 {
		t.Fatalf("exit %d: %s%s", code, out, errs)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "io.yaml"))
	if strings.Contains(string(got), "Wet-well level") {
		t.Errorf("the empty desc cell kept the key:\n%s", got)
	}
	if !strings.Contains(string(got), "range: [0, 100]") {
		t.Errorf("an absent range column removed the range:\n%s", got)
	}
}

// Refusals leave the file alone and say why.
func TestIOImportRefuses(t *testing.T) {
	cases := []struct {
		name, csv, want string
	}{
		{"unknown column", "signal,at,rnage\nWetWell.Level,RIO.AI0,x\n", `column "rnage" is not a key of a signal row (did you mean range?); the columns are signal, at, tag`},
		{"no such module", "signal,at\nWetWell.Level,NOPE.AI0\n", "IO002"},
		{"duplicate row", "signal,at\nWetWell.Level,RIO.AI0\nWetWell.Level,RIO.AI0\n", "appears twice"},
		{"no key", "signal,at,desc\n,,x\n", "needs a signal"},
		{"bad value", "signal,at,range\nWetWell.Level,RIO.AI0,\"[0, \"\n", "is not a value"},
		{"wrong equipment", "signal,at,kind\nGhost.Level,RIO.DI3,\n", "IO001"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := csvProject(t)
			code, out, errs := ioRun(t, "import", "--project", dir, writeCSV(t, c.csv))
			if code == 0 {
				t.Fatalf("accepted:\n%s", out)
			}
			if !strings.Contains(errs, c.want) {
				t.Errorf("stderr lacks %q:\n%s", c.want, errs)
			}
			if got, _ := os.ReadFile(filepath.Join(dir, "io.yaml")); string(got) != ioCommented {
				t.Errorf("a refused import wrote io.yaml:\n%s", got)
			}
		})
	}
}

// Quoted commas, quotes, CRLF and a BOM round trip.
func TestIOImportCSVForms(t *testing.T) {
	dir := csvProject(t)
	body := "\xef\xbb\xbfsignal,at,desc\r\nWetWell.Level,RIO.AI0,\"level, \"\"wet\"\" well\"\r\n"
	if code, out, errs := ioRun(t, "import", "--project", dir, writeCSV(t, body)); code != 0 {
		t.Fatalf("exit %d: %s%s", code, out, errs)
	}
	code, out, _ := ioRun(t, "export", "--project", dir)
	if code != 0 || !strings.Contains(out, `"level, ""wet"" well"`) {
		t.Errorf("export after import:\n%s", out)
	}
}

func TestIOExportModules(t *testing.T) {
	dir := csvProject(t)
	mp := filepath.Join(t.TempDir(), "modules.csv")
	if code, _, errs := ioRun(t, "export", "--project", dir, "-modules", mp); code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	got, _ := os.ReadFile(mp)
	for _, want := range []string{"id,driver,desc,doc,part,slot,kind,channels,alias,endpoint,unit-id,groups", "RIO,modbus", "192.0.2.20,3", "channels: 8"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("modules.csv lacks %q:\n%s", want, got)
		}
	}
}

// A cell that spells an unchanged value differently ([0,100] for
// [0, 100]) is no change; a text cell is never read as YAML ("pump: A"
// stays a string); a driver column's change is a rebind; a pruned row
// takes the comment directly above it.
func TestIOImportCellForms(t *testing.T) {
	dir := csvProject(t)
	p := writeCSV(t, "signal,at,range,desc\nWetWell.Level,RIO.AI0,\"[0,100]\",\"Wet-well level, ft\"\n")
	code, out, errs := ioRun(t, "import", "--project", dir, "-dry-run", p)
	if code != 0 || !strings.Contains(out, "0 added, 0 updated, 1 unchanged") {
		t.Fatalf("respelled value: exit %d\n%s%s", code, out, errs)
	}

	p = writeCSV(t, "signal,at,desc\nWetWell.Level,RIO.AI0,\"pump: A\"\n")
	if code, out, errs = ioRun(t, "import", "--project", dir, p); code != 0 {
		t.Fatalf("text cell: exit %d\n%s%s", code, out, errs)
	}
	_, csv, _ := ioRun(t, "export", "--project", dir)
	if !strings.Contains(csv, "pump: A") {
		t.Errorf("a text cell was read as YAML:\n%s", csv)
	}

	p = writeCSV(t, "signal,at,address\nP101.SpeedCmd,P101,2200\n")
	_, out, _ = ioRun(t, "import", "--project", dir, "-dry-run", p)
	if !strings.Contains(out, "address: 2101 -> 2200   <- rebinds") {
		t.Errorf("an address change is not marked:\n%s", out)
	}

	body := strings.Replace(ioCommented, "  - { signal: P101.SpeedCmd", "  # speed command, vendor register map p.4\n  - { signal: P101.SpeedCmd", 1)
	if err := os.WriteFile(filepath.Join(dir, "io.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	p = writeCSV(t, "signal,at\nWetWell.Level,RIO.AI0\nWetWell.HiHi,RIO.DI0\nWetWell.Horn,RIO.DO1\nP101.SpeedCmd,P101\n")
	if code, out, errs = ioRun(t, "import", "--project", dir, "-prune", p); code != 0 {
		t.Fatalf("prune: exit %d\n%s%s", code, out, errs)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "io.yaml"))
	if strings.Contains(string(got), "RIO.DI6") || strings.Contains(string(got), "# spare") {
		t.Errorf("spare kept:\n%s", got)
	}
	if !strings.Contains(string(got), "# speed command") {
		t.Errorf("the comment of a kept row was removed:\n%s", got)
	}
	p = writeCSV(t, "signal,at\nWetWell.Level,RIO.AI0\n")
	if code, out, errs = ioRun(t, "import", "--project", dir, "-prune", p); code != 0 {
		t.Fatalf("prune: exit %d\n%s%s", code, out, errs)
	}
	got, _ = os.ReadFile(filepath.Join(dir, "io.yaml"))
	if !strings.Contains(string(got), "# speed command") || strings.Contains(string(got), "P101.SpeedCmd") {
		t.Errorf("prune removed a comment, or kept the row:\n%s", got)
	}
}

// A trailing comment on a spliced row stays, even one that ends in a
// brace, and does not force the document to be re-encoded; TRUE for true
// and 0.010 for 0.01 are no change; a bare `signals:` takes rows.
func TestIOImportTrailingCommentsAndForms(t *testing.T) {
	dir := csvProject(t)
	body := strings.Replace(ioCommented, "at: RIO.DI0 }", "at: RIO.DI0 }  # keep {me}", 1)
	body = strings.Replace(body, "{ at: RIO.DI6, spare: true }", "{ at: RIO.DI6, spare: true }  # spare", 1)
	if err := os.WriteFile(filepath.Join(dir, "io.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	p := writeCSV(t, "signal,at,tag\nWetWell.HiHi,RIO.DI0,LSHH101_X\n")
	if code, out, errs := ioRun(t, "import", "--project", dir, p); code != 0 {
		t.Fatalf("exit %d\n%s%s", code, out, errs)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "io.yaml"))
	want := strings.Replace(body, "tag: LSHH101,", "tag: LSHH101_X,", 1)
	want = strings.Replace(want, "{ signal: WetWell.HiHi, tag: LSHH101, at: RIO.DI0 }", "{ signal: WetWell.HiHi, tag: LSHH101_X, at: RIO.DI0 }", 1)
	if string(got) != want {
		t.Errorf("trailing comment lost or other rows reformatted:\n%s", got)
	}

	p = writeCSV(t, "at,spare\nRIO.DI6,TRUE\n")
	code, out, errs := ioRun(t, "import", "--project", dir, "-dry-run", p)
	if code != 0 || !strings.Contains(out, "1 unchanged") {
		t.Errorf("TRUE for true: exit %d\n%s%s", code, out, errs)
	}

	bare := "modules:\n  - { id: RIO, driver: modbus, endpoint: 192.0.2.20, unit-id: 3, groups: { DI: { channels: 8, table: discrete } } }\nsignals:\n"
	if err := os.WriteFile(filepath.Join(dir, "io.yaml"), []byte(bare), 0o644); err != nil {
		t.Fatal(err)
	}
	p = writeCSV(t, "signal,at\nWetWell.HiHi,RIO.DI0\n")
	if code, out, errs = ioRun(t, "import", "--project", dir, p); code != 0 {
		t.Fatalf("bare signals: exit %d\n%s%s", code, out, errs)
	}
	got, _ = os.ReadFile(filepath.Join(dir, "io.yaml"))
	if !strings.Contains(string(got), "WetWell.HiHi") {
		t.Errorf("row not added:\n%s", got)
	}
}

// Prune never deletes a comment; a comment the merge cannot keep is
// reported by its text; a write keeps the file's mode and leaves no
// temporary file.
func TestIOImportCommentsAndWrite(t *testing.T) {
	dir := csvProject(t)
	body := strings.Replace(ioCommented, "  - { signal: P101.SpeedCmd", "  # --- Drives ---\n  - { signal: P101.SpeedCmd", 1)
	body = strings.Replace(body, "rewrite: 1s }", "rewrite: 1s }  # vendor map p.4", 1)
	path := filepath.Join(dir, "io.yaml")
	if err := os.WriteFile(path, []byte(body), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	p := writeCSV(t, "signal,at\nWetWell.Level,RIO.AI0\nWetWell.HiHi,RIO.DI0\nWetWell.Horn,RIO.DO1\n")
	code, out, errs := ioRun(t, "import", "--project", dir, "-prune", p)
	if code != 0 {
		t.Fatalf("exit %d\n%s%s", code, out, errs)
	}
	got, _ := os.ReadFile(path)
	if !strings.Contains(string(got), "# --- Drives ---") {
		t.Errorf("prune deleted the comment above the pruned row:\n%s", got)
	}
	if !strings.Contains(out, "comment lost: # vendor map p.4") {
		t.Errorf("a pruned row's own comment is not reported:\n%s", out)
	}
	if strings.Contains(out, "comment lost: # --- Drives") {
		t.Errorf("a kept comment is reported lost:\n%s", out)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o640 {
		t.Errorf("mode %v, want 0640", st.Mode().Perm())
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 4 {
		var names []string
		for _, e := range ents {
			names = append(names, e.Name())
		}
		t.Errorf("a temporary file is left: %v", names)
	}

	// The re-encode fallback (a block-style row) says what it drops.
	block := "signals:\n  - signal: WetWell.HiHi\n    at: RIO.DI0\n  # note about it\n# trailing block\n"
	mod := "modules:\n  - { id: RIO, driver: modbus, endpoint: 192.0.2.20, unit-id: 3, groups: { DI: { channels: 8, table: discrete } } }\n"
	if err := os.WriteFile(path, []byte(mod+block), 0o644); err != nil {
		t.Fatal(err)
	}
	p = writeCSV(t, "signal,at\nWetWell.LoLo,RIO.DI2\n")
	code, out, errs = ioRun(t, "import", "--project", dir, "-prune", p)
	if code != 0 {
		t.Fatalf("exit %d\n%s%s", code, out, errs)
	}
	if !strings.Contains(out, "comment lost: # note about it") {
		t.Errorf("the fallback dropped a comment without saying:\n%s", out)
	}
}

// xlsx: the same table in a workbook, through the same merge.
func TestIOXLSXRoundTrip(t *testing.T) {
	dir := csvProject(t)
	x := filepath.Join(t.TempDir(), "io-list.xlsx")
	mx := filepath.Join(t.TempDir(), "modules.xlsx")
	if code, _, errs := ioRun(t, "export", "--project", dir, "-o", x, "-modules", mx); code != 0 {
		t.Fatalf("export exit %d: %s", code, errs)
	}
	if b, _ := os.ReadFile(x); !bytes.HasPrefix(b, []byte("PK")) {
		t.Fatalf("export -o .xlsx did not write a workbook")
	}
	// export then import: the same list, nothing written
	code, out, errs := ioRun(t, "import", "--project", dir, x)
	if code != 0 || !strings.Contains(out, "nothing to write") {
		t.Fatalf("import of its own export: %d\n%s%s", code, out, errs)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "io.yaml")); string(got) != ioCommented {
		t.Errorf("io.yaml changed:\n%s", got)
	}
	// and the workbook holds the CSV's cells (trailing empty cells aside)
	want, err := xlsxtab.FromCSV([]byte(exportCSV(t, dir)))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(x)
	sh, err := xlsxtab.Read(b, "io")
	if err != nil {
		t.Fatal(err)
	}
	if len(sh.Rows) != len(want) {
		t.Fatalf("%d rows, want %d", len(sh.Rows), len(want))
	}
	for i, row := range want {
		for len(row) > 0 && row[len(row)-1] == "" {
			row = row[:len(row)-1]
		}
		if strings.Join(sh.Rows[i], "\x00") != strings.Join(row, "\x00") {
			t.Errorf("row %d: %q, want %q", i, sh.Rows[i], row)
		}
	}
}

// A sheet a person edited in LibreOffice: columns reordered, a blank row, a
// number in a text column.
func TestIOXLSXEditedByAPerson(t *testing.T) {
	dir := csvProject(t)
	src, err := os.ReadFile("../../internal/xlsxtab/testdata/libreoffice-edited.xlsx")
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "edited.xlsx")
	os.WriteFile(f, src, 0o644)
	code, out, errs := ioRun(t, "import", "--project", dir, f)
	if code != 0 {
		t.Fatalf("exit %d\n%s%s", code, out, errs)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "io.yaml"))
	if !strings.Contains(string(got), "desc: \"42\"") && !strings.Contains(string(got), "desc: '42'") && !strings.Contains(string(got), "desc: 42") {
		t.Errorf("the number in desc did not arrive as text:\n%s", got)
	}
	if !strings.Contains(string(got), "# Level transmitter, calibrated 2026-11.") {
		t.Errorf("a comment was lost:\n%s", got)
	}
}

func TestIOXLSXRefuses(t *testing.T) {
	dir := csvProject(t)
	for name, body := range map[string]string{"a csv named .xlsx": "signal,at\n"} {
		f := filepath.Join(t.TempDir(), "bad.xlsx")
		os.WriteFile(f, []byte(body), 0o644)
		code, _, errs := ioRun(t, "import", "--project", dir, f)
		if code == 0 || !strings.Contains(errs, "not an .xlsx file") {
			t.Errorf("%s: exit %d, %s", name, code, errs)
		}
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "io.yaml")); string(got) != ioCommented {
		t.Errorf("a refused import wrote io.yaml")
	}
}

// The bytes decide, not the name: a workbook called .csv is read as one, and
// an old .xls gets the save-as message rather than a CSV parse error.
func TestIOImportSniffsWorkbooks(t *testing.T) {
	dir := csvProject(t)
	src, err := os.ReadFile("../../internal/xlsxtab/testdata/libreoffice-edited.xlsx")
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "list.csv")
	os.WriteFile(f, src, 0o644)
	if code, out, errs := ioRun(t, "import", "--project", dir, f); code != 0 {
		t.Fatalf("zip named .csv: exit %d\n%s%s", code, out, errs)
	}
	os.WriteFile(f, []byte("\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1 old"), 0o644)
	code, _, errs := ioRun(t, "import", "--project", dir, f)
	if code == 0 || !strings.Contains(errs, "old .xls") {
		t.Errorf("ole: exit %d %s", code, errs)
	}
}
