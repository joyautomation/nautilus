package docs

import (
	"strings"
	"testing"
	"time"
)

// A fence closes on the same character, at least as long, with nothing after
// it: a shorter fence, another character or an info string inside is content.
func TestFenceRule(t *testing.T) {
	in := "# Real\n\n~~~~\n# a\n~~~\n# b\n```\n# c\n~~~~ x\n# d\n~~~~\n\n````\n# e\n```\n# f\n```go\n# g\n````\n\n## After\n"
	got := demote(in, 3)
	for _, keep := range []string{"# a", "# b", "# c", "# d", "# e", "# f", "# g"} {
		if !strings.Contains(got, "\n"+keep+"\n") {
			t.Errorf("%q inside a fence was changed:\n%s", keep, got)
		}
	}
	if !strings.HasPrefix(got, "### Real\n") || !strings.Contains(got, "\n#### After\n") {
		t.Errorf("headings outside the fences were not demoted:\n%s", got)
	}
	// The HTML and the check use the same rule.
	h := string(introHTML(in))
	if strings.Contains(h, "<h3>a") || strings.Contains(h, "<h3>f") || !strings.Contains(h, "<h3>Real</h3>") || !strings.Contains(h, "<h4>After</h4>") {
		t.Errorf("html fences differ:\n%s", h)
	}
	if is := IntroIssues("~~~~\n| a | b |\n|---|---|\n~~~\n| c | d |\n|---|---|\n~~~~\n"); len(is) != 0 {
		t.Errorf("a table inside a fence was warned of: %v", is)
	}
}

// Headings are never deeper than level 6, however nested the file.
func TestDemoteCapsAtLevelSix(t *testing.T) {
	got := demote("# a\n###### b\n", 3)
	if got != "### a\n###### b\n" {
		t.Errorf("got %q", got)
	}
}

func TestIntroRendererSmallThingsRight(t *testing.T) {
	h := string(introHTML("3. three\n4. four\n\n**unbal *x\n\n[ok](https://x.y/a_(b)) and 2 x 3\n\n* a\n* b\n"))
	for _, want := range []string{`<ol start="3"><li>three</li><li>four</li></ol>`, "**unbal *x", `<a href="https://x.y/a_(b)">ok</a>`, "<ul><li>a</li><li>b</li></ul>"} {
		if !strings.Contains(h, want) {
			t.Errorf("lacks %q:\n%s", want, h)
		}
	}
	if strings.Contains(h, "<em>") {
		t.Errorf("a lone star opened an em:\n%s", h)
	}
}

func TestIntroIssuesNewKinds(t *testing.T) {
	is := IntroIssues("Title\n=====\n\ntext\n\n- a\n  - nested\n\n[x](https://h/a_(b)) [y](ftp://z)\n")
	lines := map[int]bool{}
	for _, i := range is {
		lines[i.Line] = true
	}
	for _, want := range []int{2, 7, 9} {
		if !lines[want] {
			t.Errorf("no warning on line %d: %v", want, is)
		}
	}
	if len(is) != 3 {
		t.Errorf("want 3 warnings, got %v", is)
	}
	if is := IntroIssues("- a\n---\n"); len(is) != 0 {
		t.Errorf("a rule after a list item is not a setext heading: %v", is)
	}
}

// A hostile file the size of the limit renders and checks in well under a
// second, not minutes (the link match was quadratic).
func TestIntroIsLinear(t *testing.T) {
	for _, unit := range []string{"[a](", "[", "*", "**", "`", "![", "[a]("} {
		text := strings.Repeat(unit, (256<<10)/len(unit))
		start := time.Now()
		introHTML(text)
		IntroIssues(text)
		demote(text, 3)
		if d := time.Since(start); d > 3*time.Second {
			t.Errorf("%q x N took %v", unit, d)
		}
	}
}

func TestTitleIsOneLineAndEscaped(t *testing.T) {
	p := Project{Name: "p", Meta: Meta{Title: "T|\nitle *x*"}}
	md := IOList(p)
	if !strings.HasPrefix(md, "# I/O list: T\\| itle \\*x\\*\n") {
		t.Errorf("heading: %q", head(md))
	}
	if h, _ := IOListHTML(p); !strings.Contains(h, "<title>I/O list: T| itle *x*</title>") {
		t.Errorf("html title")
	}
}

func head(s string) string { return strings.SplitN(s, "\n\n", 2)[0] }

// A fence the introduction never closes is closed at the end of the
// introduction, so the generated sections stay outside it; check says where.
func TestUnclosedFenceIsClosedAndWarned(t *testing.T) {
	p := Project{Name: "p", Meta: Meta{Intro: "Text\n\n````sh\ncode\n"}}
	md := IOList(p)
	if !strings.Contains(md, "````sh\ncode\n````\n\n## ") && !strings.Contains(md, "````sh\ncode\n````\n\nNone in this project.") {
		t.Errorf("fence not closed before the generated part:\n%s", md)
	}
	if h, _ := IOListHTML(p); strings.Contains(h, "<pre><code>code\nNone") {
		t.Error("html swallowed the document")
	}
	is := IntroIssues(p.Meta.Intro)
	if len(is) != 1 || is[0].Line != 3 {
		t.Errorf("want one warning on line 3, got %v", is)
	}
	if IntroIssues("```\nx\n```\n") != nil {
		t.Error("a closed fence was warned of")
	}
}
