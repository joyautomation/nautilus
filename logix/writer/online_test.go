package writer

import (
	"strings"
	"testing"
)

const onlineTypes = `TYPE
  LineStatus : STRUCT
    Mode  : DINT;
    Alarm : BOOL;
  END_STRUCT;
END_TYPE
`

const onlineLD = `PROGRAM Main
VAR_EXTERNAL Go : BOOL; X : DINT; Y : BOOL; END_VAR
VAR
    rd  : READ;
    n   : DINT := 7;
    arr : ARRAY [0..2] OF DINT;
    d   : TON;
    ls  : LineStatus;
END_VAR
LD
  RUNG r0
    Go rd:READ(ID := 'LINE2', VAR_1 := 'R', RD_1 := X) ( Y )
  RUNG r1
    Go d:TON(PT := T#2S) ( Y )
  RUNG r2
    EQ(n, arr[1]) EQ(ls.Mode, 1) ( ls.Alarm )
END_LD
END_PROGRAM
`

const onlineST = `PROGRAM Main
VAR_EXTERNAL Go : BOOL; X : DINT; Y : BOOL; END_VAR
VAR
    n   : DINT := 7;
    arr : ARRAY [0..2] OF DINT;
    ls  : LineStatus;
END_VAR
ls.Alarm := Go AND (n = arr[1]) AND (ls.Mode = 1);
Y := ls.Alarm;
X := n;
END_PROGRAM
`

// An online edit's partial names every tag it uses and carries none of
// their data: an online edit never writes a value (onlineTags). A
// download carries the same tags with their data.
func TestOnlinePartialsCarryNoTagData(t *testing.T) {
	opts := Options{Controller: "C", Channels: line2, Libs: []string{onlineTypes}}
	for _, c := range []struct {
		path, src string
		tags      []string
	}{
		{"p.ld", onlineLD, []string{"rd", "n", "arr", "d", "ls", "Go", "X"}},
		{"p.st", onlineST, []string{"n", "arr", "ls", "Go", "X"}},
	} {
		full, diags, err := WriteProgram(c.path, c.src, opts)
		if err != nil || len(diags) > 0 {
			t.Fatalf("%s: %v %v", c.path, err, diags)
		}
		for _, name := range c.tags {
			if !strings.Contains(tagXML(string(full), name), "<Data ") {
				t.Fatalf("%s: the download's tag %s has no data, so this test shows nothing:\n%s", c.path, name, tagXML(string(full), name))
			}
		}
		online := map[string][]byte{}
		online["WriteRoutine"], diags, err = WriteRoutine(c.path, c.src, opts)
		if err != nil || len(diags) > 0 {
			t.Fatalf("%s WriteRoutine: %v %v", c.path, err, diags)
		}
		if c.path == "p.ld" {
			online["WriteRungs"], diags, err = WriteRungs(c.src, opts)
			if err != nil || len(diags) > 0 {
				t.Fatalf("%s WriteRungs: %v %v", c.path, err, diags)
			}
		}
		for name, doc := range online {
			for _, tag := range c.tags {
				got := tagXML(string(doc), tag)
				if got == "" || strings.Contains(got, "<Data ") {
					t.Errorf("%s %s: tag %s =\n%s\nwant the tag with no data", c.path, name, tag, got)
				}
			}
			if strings.Contains(string(doc), "<Data ") {
				t.Errorf("%s %s: the partial carries data", c.path, name)
			}
		}
	}
}
