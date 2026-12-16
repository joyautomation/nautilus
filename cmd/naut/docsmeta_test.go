package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// docsProject writes a project whose manifest is "name: p" plus extra, and
// the given files (path -> text).
func docsProject(t *testing.T, extra string, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	files = mergeFiles(map[string]string{"nautilus.yaml": "name: p\n" + extra}, files)
	for name, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func mergeFiles(a, b map[string]string) map[string]string {
	for k, v := range b {
		a[k] = v
	}
	return a
}

const metaYAML = `docs:
  company: Harbor Works Ltd
  customer: "A|B <x>"
  number: HW-1042
  revision: B
  date: 2026-12-16
  title: Lift station 3
  intro: docs/intro.md
  fat:
    number: HW-1042-TEST
    revision: C
    intro: docs/fat-intro.md
`

const introMD = "# Purpose\n\nThis is **bold**, *italic*, `code` and [a link](https://example.com/x).\n\n1. first\n2. second\n\n```\n# not a heading\n```\n\n## Scope\n\n<script>alert(1)</script> and [bad](javascript:alert(1)).\n"

func metaProject(t *testing.T) string {
	return docsProject(t, metaYAML, map[string]string{
		"docs/intro.md":     introMD,
		"docs/fat-intro.md": "Only for the FAT.\n",
	})
}

func TestDocsHeaderAndIntroMarkdown(t *testing.T) {
	dir := metaProject(t)
	io := renderDocs(t, "--project", dir, "io")
	for _, want := range []string{
		"# I/O list: Lift station 3\n",
		"- Company: Harbor Works Ltd\n",
		`- Customer: A\|B \<x>` + "\n", // table-breaking and tag characters escaped
		"- Document no.: HW-1042-IO\n", // the shared number gets the document's suffix
		"- Revision: B\n", "- Date: 2026-12-16\n",
		"### Purpose\n", "#### Scope\n", // demoted below the generated ## sections
		"```\n# not a heading\n```", // a fence's content is not a heading
	} {
		if !strings.Contains(io, want) {
			t.Errorf("io-list lacks %q:\n%s", want, head(io, 30))
		}
	}
	if strings.Index(io, "### Purpose") > strings.Index(io, "None in this project.") {
		t.Error("the introduction is not above the generated part")
	}
	fat := renderDocs(t, "--project", dir, "fat")
	for _, want := range []string{"- Document no.: HW-1042-TEST\n", "- Revision: C\n", "Only for the FAT."} {
		if !strings.Contains(fat, want) {
			t.Errorf("fat lacks %q:\n%s", want, head(fat, 20))
		}
	}
	if strings.Contains(fat, "Purpose") || strings.Contains(fat, "HW-1042-FAT") {
		t.Errorf("fat took the shared intro or a suffixed number:\n%s", head(fat, 20))
	}
}

func TestDocsHeaderAndIntroHTML(t *testing.T) {
	got := renderDocs(t, "--project", metaProject(t), "--format", "html", "spec")
	for _, want := range []string{
		"<strong>bold</strong>", "<em>italic</em>", "<code>code</code>",
		`<a href="https://example.com/x">a link</a>`, "<ol><li>first</li><li>second</li></ol>",
		"<h3>Purpose</h3>", "<h4>Scope</h4>",
		"<pre><code># not a heading</code></pre>",
		"<th>Customer</th><td>A|B &lt;x&gt;</td>", "HW-1042-FS", "&lt;script&gt;alert(1)&lt;/script&gt;",
		"Lift station 3 · HW-1042-FS rev B",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("spec html lacks %q", want)
		}
	}
	if strings.Contains(got, "<script") || strings.Contains(got, "href=\"javascript") {
		t.Error("the introduction put a script or a javascript: link into the page")
	}
	// The generated part is where it was: Plant is still the first ## section.
	if !strings.Contains(got, "<h2>Plant</h2>") {
		t.Error("generated headings changed")
	}
}

// A mistake in docs: is refused by every reader of the manifest, naming the key.
func TestDocsKeyRefusals(t *testing.T) {
	for _, c := range []struct{ name, yaml, want string }{
		{"unknown key", "docs:\n  compnay: x\n", "compnay"},
		{"unknown per-document key", "docs:\n  io:\n    company: x\n", "company"},
		{"missing file", "docs:\n  intro: docs/nope.md\n", "docs.intro: docs/nope.md: file not found"},
		{"empty value", "docs:\n  company: \"\"\n", "docs.company: is empty"},
		{"blank intro", "docs:\n  spec:\n    intro: \"  \"\n", "docs.spec.intro: is empty"},
		{"outside the project", "docs:\n  intro: ../secret.md\n", "outside the project"},
		{"empty file", "docs:\n  intro: docs/e.md\n", "is empty"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := docsProject(t, c.yaml, map[string]string{"docs/e.md": "\n"})
			var out, errb strings.Builder
			_ = out
			code := docsMainStr([]string{"--project", dir, "io"}, &errb)
			if code != 1 || !strings.Contains(errb.String(), c.want) {
				t.Errorf("exit %d, %q; want a refusal containing %q", code, errb.String(), c.want)
			}
		})
	}
}

func TestDocsIntroSymlinkOutIsRefused(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "secret.md")
	os.WriteFile(outside, []byte("secret\n"), 0o644)
	dir := docsProject(t, "docs:\n  intro: intro.md\n", nil)
	if err := os.Symlink(outside, filepath.Join(dir, "intro.md")); err != nil {
		t.Skip(err)
	}
	var errb strings.Builder
	if code := docsMainStr([]string{"--project", dir, "io"}, &errb); code != 1 || !strings.Contains(errb.String(), "symbolic link") {
		t.Errorf("exit %d, %q", code, errb.String())
	}
}

// naut check warns, with the line, of what the HTML page leaves out.
func TestCheckWarnsOfUnrenderedIntro(t *testing.T) {
	intro := "Fine.\n\n| a | b |\n| - | - |\n| 1 | 2 |\n\n![pic](x.png)\n\n<div>raw</div>\n\n[x](ftp://h)\n\n```\n| in | code |\n|---|---|\n```\n"
	dir := docsProject(t, "tasks:\n  - {name: main, program: main.st, scan: 100ms}\ndocs:\n  intro: intro.md\n", map[string]string{"intro.md": intro, "main.st": "PROGRAM main\nEND_PROGRAM\n"})
	out, _, err := runCheckCaptured(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"intro.md:4", "intro.md:7", "intro.md:9", "intro.md:11"} {
		if !strings.Contains(out, want) {
			t.Errorf("check output lacks %s:\n%s", want, out)
		}
	}
	if n := strings.Count(out, "docs/intro-not-rendered"); n != 0 && n != 4 {
		t.Logf("ids shown %d times", n)
	}
	if strings.Contains(out, "intro.md:14") || strings.Contains(out, "intro.md:15") {
		t.Errorf("a table inside a code fence was warned of:\n%s", out)
	}
}

// docsMainStr runs naut docs, returning its exit code and keeping stderr.
func docsMainStr(args []string, errb *strings.Builder) int {
	var out strings.Builder
	return docsMain(args, &out, errb)
}

func TestDocsIntroLimitsAndEncoding(t *testing.T) {
	for _, c := range []struct {
		name, text, want string
	}{
		{"too large", strings.Repeat("x", 256<<10+1), "is larger than"},
		{"not utf-8", "ok \xff\xfe\n", "not UTF-8"},
	} {
		dir := docsProject(t, "docs:\n  intro: i.md\n", map[string]string{"i.md": c.text})
		var errb strings.Builder
		if code := docsMainStr([]string{"--project", dir, "io"}, &errb); code != 1 || !strings.Contains(errb.String(), c.want) {
			t.Errorf("%s: exit %d, %q", c.name, code, errb.String())
		}
	}
}

// A byte-order mark and CRLF line endings do not hide a heading.
func TestDocsIntroBOMAndCRLF(t *testing.T) {
	dir := docsProject(t, "docs:\n  intro: i.md\n", map[string]string{"i.md": "\uFEFF# Bom\r\n\r\nline\r\n```\r\n# in\r\n```\r\n"})
	md := renderDocs(t, "--project", dir, "io")
	if !strings.Contains(md, "### Bom") || strings.Contains(md, "\uFEFF") || strings.Contains(md, "\r") && !strings.Contains(md, "# in") {
		t.Errorf("md:\n%q", md)
	}
	h := renderDocs(t, "--project", dir, "--format", "html", "io")
	if !strings.Contains(h, "<h3>Bom</h3>") || !strings.Contains(h, "<pre><code># in</code></pre>") {
		t.Errorf("html lacks the heading or the fence")
	}
}

// -o into the folder an introduction lives in must not overwrite it.
func TestDocsRefusesToOverwriteTheIntro(t *testing.T) {
	dir := docsProject(t, "docs:\n  intro: o/io-list.md\n", map[string]string{"o/io-list.md": "mine\n"})
	var errb strings.Builder
	code := docsMainStr([]string{"--project", dir, "-o", filepath.Join(dir, "o"), "all"}, &errb)
	raw, _ := os.ReadFile(filepath.Join(dir, "o", "io-list.md"))
	if code != 1 || !strings.Contains(errb.String(), "would overwrite the introduction o/io-list.md") || string(raw) != "mine\n" {
		t.Errorf("exit %d, %q, file %q", code, errb.String(), raw)
	}
	if _, err := os.Stat(filepath.Join(dir, "o", "functional-spec.md")); err == nil {
		t.Error("something was written before the refusal")
	}
}

// check.disable takes the rule; with it on, check says it with the ID.
func TestCheckDocsIntroWarningCanBeSilenced(t *testing.T) {
	task := "tasks:\n  - {name: main, program: main.st, scan: 100ms}\n"
	files := map[string]string{"intro.md": "| a | b |\n|---|---|\n", "main.st": "PROGRAM main\nEND_PROGRAM\n"}
	on, _, _ := runCheckCaptured(docsProject(t, task+"docs:\n  intro: intro.md\n", files))
	if !strings.Contains(on, "[docs/intro-not-rendered]") {
		t.Fatalf("no warning with its ID:\n%s", on)
	}
	off, code, _ := runCheckCaptured(docsProject(t, task+"docs:\n  intro: intro.md\ncheck:\n  disable: [docs/intro-not-rendered]\n", files))
	if strings.Contains(off, "intro.md") || code != 0 {
		t.Errorf("still warned, or refused (exit %d):\n%s", code, off)
	}
}
