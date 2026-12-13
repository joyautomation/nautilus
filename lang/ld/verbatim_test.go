package ld

import (
	"math/rand"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/joyautomation/nautilus/lang/fbcatalog"
)

// The texts a verbatim value must survive: comment delimiters of both
// forms, IEC escapes, quotes, line breaks, another pragma's marker.
var verbatimSeeds = []string{
	"COP(Src[0],Dst[0],10);",
	"XIC(A)[OTE(B),OTE(C)];",
	"(* nested *) and *) and (* and (*) and (**)",
	"/* c */ // line",
	"$ $$ $' $N ' '' \" $2A",
	"line one\nline two\r\nthree\ttab",
	"@allow LD001: not a pragma, @logix verbatim text: 'x'",
	"CPT(Out,A*B/(C*)",
	"(*",
	"*)",
	"*",
	"(",
	")",
	"ü – unicode ✓",
	"\x01\x7f control",
}

func verbatimRoundTrip(t *testing.T, text, comment, reason string, operands ...string) {
	t.Helper()
	v := Verbatim{Vendor: "logix", Text: text, Comment: comment, Reason: reason, Operands: operands}
	p := v.Pragma()
	if strings.ContainsAny(p, "\n\r") {
		t.Fatalf("pragma spans lines: %q", p)
	}
	for _, bad := range []string{"(*", "*)", "@allow", "//"} {
		if bad != "//" && strings.Contains(p, bad) {
			t.Fatalf("pragma holds %q: %q", bad, p)
		}
	}
	got, ok, err := ParseVerbatim(p)
	if !ok || err != nil {
		t.Fatalf("ParseVerbatim(%q) = ok %v, err %v", p, ok, err)
	}
	if !reflect.DeepEqual(got, v) {
		t.Fatalf("round trip:\n got %+v\nwant %+v\npragma %q", got, v, p)
	}
	// In a file, every comment scanner sees the pragma as one comment on
	// the header line: the header reads it back whole, the rung after it
	// is still a rung, and nothing of it is left as code.
	src := "PROGRAM p\nVAR_EXTERNAL A : BOOL; B : BOOL; END_VAR\nLD\n  RUNG r (* " + p + " *)\n  RUNG s\n    A ( B )\nEND_LD\nEND_PROGRAM\n"
	lines := strings.Split(src, "\n")
	hdr, err := parseRungHeader(lines, 3)
	if err != nil {
		t.Fatalf("header: %v", err)
	}
	if hdr.comment != p || hdr.endLine != 3 || hdr.tail != "" {
		t.Fatalf("header read %q (end line %d, tail %q), want the pragma on its own line", hdr.comment, hdr.endLine, hdr.tail)
	}
	stripped := strings.Split(fbcatalog.StripComments(src), "\n")
	if strings.TrimSpace(stripped[3]) != "RUNG r" || strings.TrimSpace(stripped[4]) != "RUNG s" {
		t.Fatalf("comment-stripped lines: %q / %q", stripped[3], stripped[4])
	}
}

func TestVerbatimRoundTrip(t *testing.T) {
	for _, s := range verbatimSeeds {
		verbatimRoundTrip(t, s, s, "reason: "+s)
		verbatimRoundTrip(t, s, "", "kept", "Src", "Dst", "_x1")
	}
	// Random runs of the characters that matter.
	alphabet := []rune("()*/$'\"@\n\r\t aZ;,:[]ü")
	r := rand.New(rand.NewSource(1))
	for range 5000 {
		var b strings.Builder
		for range r.Intn(24) + 1 {
			b.WriteRune(alphabet[r.Intn(len(alphabet))])
		}
		if strings.TrimSpace(b.String()) == "" {
			continue // a rung has text
		}
		verbatimRoundTrip(t, b.String(), "", "r")
	}
}

func FuzzVerbatimRoundTrip(f *testing.F) {
	for _, s := range verbatimSeeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if !utf8.ValidString(s) || strings.TrimSpace(s) == "" {
			return // Logix text comes from XML: valid UTF-8, and a rung has text
		}
		verbatimRoundTrip(t, s, s, s)
	})
}

func TestParseVerbatimRefuses(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"@logix verbatim", "needs text"},
		{"@logix verbatim text: 'A'", "needs reason"},
		{"@logix verbatim text: '', reason: 'r'", "needs text"},
		{"@logix verbatim text: 'A', reason: ' '", "needs reason"},
		{"@logix verbatim text: A, reason: 'r'", "must be a '…' string"},
		{"@logix verbatim text: 'A, reason: 'r'", "expected a comma"},
		{"@logix verbatim text: 'A", "no closing quote"},
		{"@logix verbatim text: 'A' reason: 'r'", "expected a comma"},
		{"@logix verbatim text: 'A', reason: 'r',", "trailing comma"},
		{"@logix verbatim text: 'A', text: 'B', reason: 'r'", "given twice"},
		{"@logix verbatim text: 'A', reason: 'r', rung: '3'", "unknown key"},
		{"@logix verbatim 'A'", "not key"},
		{"@logix verbatim text: 'A', operands: 'Src, Dst[0]', reason: 'r'", "is not a name"},
		{"@logix verbatim text: 'A', operands: 'Src,', reason: 'r'", "is not a name"},
		{"@logix verbatim text: 'A', operands: 'Src, src', reason: 'r'", "listed twice"},
	} {
		_, ok, err := ParseVerbatim(c.in)
		if !ok || err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("ParseVerbatim(%q) = ok %v, err %v; want an error with %q", c.in, ok, err, c.want)
		}
	}
	for _, notOne := range []string{"", "motor seal-in", "@allow LD005: kept", "@logix COP", "@logix verbatimly", "verbatim text: 'A'",
		"@siemens verbatim text: 'A', reason: 'r'", "@todo verbatim copy of the old rung"} {
		if _, ok, err := ParseVerbatim(notOne); ok || err != nil {
			t.Errorf("ParseVerbatim(%q) = ok %v, err %v; want not a verbatim pragma", notOne, ok, err)
		}
	}
	v, ok, err := ParseVerbatim("  @Logix VERBATIM text: 'XIC(A)OTE(B);' , operands:' A ,B', reason:'r'  ")
	if !ok || err != nil || v.Text != "XIC(A)OTE(B);" || v.Reason != "r" || !reflect.DeepEqual(v.Operands, []string{"A", "B"}) {
		t.Errorf("spacing and case: %+v ok %v err %v", v, ok, err)
	}
}
