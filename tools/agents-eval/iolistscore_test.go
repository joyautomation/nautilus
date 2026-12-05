package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const hiddenList = `modules:
  - id: R
    driver: modbus
    endpoint: 192.0.2.30
    unit-id: 1
    groups:
      DI: { channels: 4, table: discrete }
      AI: { channels: 2, table: input, format: int16, raw: [0, 10000] }
signals:
  - { signal: Tank.Level, tag: LIT1, at: R.AI0, range: [0, 100] }
  - { signal: Tank.Hi, tag: LSH1, at: R.DI0 }
  - { signal: Tank.Lo, tag: LSL1, at: R.DI1 }
`

func listProject(t *testing.T, manifest, list string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{"nautilus.yaml": manifest, "io.yaml": list} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestScoreIOList(t *testing.T) {
	const man = "name: x\nio-list: { file: io.yaml, bind: false }\n"
	mod := hiddenList[:strings.Index(hiddenList, "signals:")]
	cases := []struct {
		name, list string
		want       IOListScore
	}{
		{"exact", hiddenList, IOListScore{Found: true, Hidden: 3, Agent: 3, At: 3, Kind: 3, Range: 3, Tag: 3, Full: 3}},
		// The agent picks the signal names and spells tags in any case:
		// only the channel, kind, range and tag count.
		{"other signal names, tag case", mod + `signals:
  - { signal: Plant.A, tag: lit1, at: R.AI0, range: [0, 100] }
  - { signal: Plant.B, tag: LSH1, at: r.di0 }
  - { signal: Plant.C, tag: LSL1, at: R.DI1 }
`, IOListScore{Found: true, Hidden: 3, Agent: 3, At: 3, Kind: 3, Range: 3, Tag: 3, Full: 3}},
		// The default tag is <equipment>_<name>.
		{"default tag", mod + `signals:
  - { signal: Tank.Level, tag: LIT1, at: R.AI0, range: [0, 100] }
  - { signal: Tank.Hi, tag: LSH1, at: R.DI0 }
  - { signal: Tank_Lo, at: R.DI1 }
`, IOListScore{Found: true, Hidden: 3, Agent: 3, At: 3, Kind: 3, Range: 3, Tag: 2, Full: 2}},
		{"wrong range, wrong tag, one missing, one extra", mod + `signals:
  - { signal: Tank.Level, tag: LIT1, at: R.AI0, range: [0, 120] }
  - { signal: Tank.Hi, tag: HIGH, at: R.DI0 }
  - { signal: Tank.Extra, tag: X, at: R.DI3 }
`, IOListScore{Found: true, Hidden: 3, Agent: 3, At: 2, Kind: 2, Range: 1, Tag: 0 + 1, Full: 0}},
		{"spares are not rows", mod + `signals:
  - { signal: Tank.Level, tag: LIT1, at: R.AI0, range: [0, 100] }
  - { at: R.DI3, spare: true }
`, IOListScore{Found: true, Hidden: 3, Agent: 1, At: 1, Kind: 1, Range: 1, Tag: 1, Full: 1}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ScoreIOList(listProject(t, man, c.list), []byte(hiddenList))
			if *got != c.want {
				t.Errorf("got %+v\nwant %+v", *got, c.want)
			}
		})
	}

	// The kind of a channel row is the channel's, given or not; a hidden row
	// with no tag: has the default <equipment>_<name>.
	t.Run("kind from the channel, default tag", func(t *testing.T) {
		hidden := mod + "signals:\n  - { signal: Tank.Lo, at: R.DI1 }\n"
		agent := mod + "signals:\n  - { signal: Plant.Lo, tag: Tank_Lo, kind: DI, at: R.DI1 }\n"
		got := ScoreIOList(listProject(t, man, agent), []byte(hidden))
		if got.Kind != 1 || got.Tag != 1 || got.Full != 1 {
			t.Errorf("%+v", *got)
		}
	})
	t.Run("no io-list", func(t *testing.T) {
		got := ScoreIOList(listProject(t, "name: x\n", hiddenList), []byte(hiddenList))
		if got.Found || got.Hidden != 3 || !strings.Contains(got.Error, "no io-list") {
			t.Errorf("%+v", *got)
		}
	})
	t.Run("string form", func(t *testing.T) {
		got := ScoreIOList(listProject(t, "name: x\nio-list: io.yaml\n", hiddenList), []byte(hiddenList))
		if got.Full != 3 {
			t.Errorf("%+v", *got)
		}
	})
	t.Run("a list that does not decode", func(t *testing.T) {
		got := ScoreIOList(listProject(t, man, "signals:\n  - { signal: A.B, atx: R.DI0 }\n"), []byte(hiddenList))
		if got.Found || got.Error == "" {
			t.Errorf("%+v", *got)
		}
	})
}

// The drawing task shares booster-station's hidden tests: one behaviour,
// two ways of being told the I/O. The hidden list covers every signal of the
// original CSV, and the report reads the scores.
func TestDrawingTaskSharesHiddenTests(t *testing.T) {
	a, err := os.ReadFile("tasks/booster-station/hidden_test.yaml")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile("tasks/booster-station-drawing/hidden_test.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, b) {
		t.Error("booster-station-drawing/hidden_test.yaml differs from booster-station's")
	}
	task, err := LoadTask("tasks/booster-station-drawing")
	if err != nil {
		t.Fatal(err)
	}
	rows, n, err := ioRows("hidden", task.HiddenIO)
	if err != nil || n != 19 || len(rows) != 19 {
		t.Errorf("hidden list: %d rows (%d by channel), %v; the CSV has 19", n, len(rows), err)
	}
	ref, err := os.ReadFile("tasks/booster-station-drawing/reference/io.yaml")
	if err != nil {
		t.Fatal(err)
	}
	_ = ref
	if sc := ScoreIOList("tasks/booster-station-drawing/reference", task.HiddenIO); sc.Full != 19 || sc.Agent != 19 {
		t.Errorf("the reference's list scores %+v", *sc)
	}
}

func TestWriteIOListReport(t *testing.T) {
	rows := []Row{
		{Task: "t", Condition: "with", IOList: &IOListScore{Found: true, Hidden: 19, Agent: 20, At: 19, Kind: 19, Range: 18, Tag: 17, Full: 16}},
		{Task: "t", Condition: "with", IOList: &IOListScore{Hidden: 19}},
		{Task: "t", Condition: "without"},
	}
	var b bytes.Buffer
	writeIOList(&b, rows, []string{"t", "other"}, []string{"with", "without"})
	got := b.String()
	for _, want := range []string{"## I/O list: t", "| with | 2 | 1 | 19/38 | 19/19 | 18/19 | 17/19 | 42% | 80% |"} {
		if !strings.Contains(got, want) {
			t.Errorf("report lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "other") || strings.Contains(got, "| without") {
		t.Errorf("a task or condition with no list scores is shown:\n%s", got)
	}
}
