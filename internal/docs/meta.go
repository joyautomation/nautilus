package docs

import (
	"html"
	"html/template"
	"regexp"
	"strings"
)

// Meta is what a project adds of its own to one document (docs: in the
// manifest): a header and an introduction written by hand. Every field is
// optional; the zero Meta leaves the document byte for byte as it was before
// the key existed. The CLI resolves the shared values and the per-document
// ones into this before rendering, so the package knows no manifest.
type Meta struct {
	Company, Customer string
	// Number is printed as given: the CLI has already put a suffix on a
	// shared number, and left a per-document one alone.
	Number, Revision, Date string
	// Title replaces the project's name in the title.
	Title string
	// Intro is the introduction's Markdown, read from the project.
	Intro string
}

func (p Project) name() string {
	if p.Meta.Title != "" {
		return p.Meta.Title
	}
	return p.Name
}

// pairs are the header's rows in print order, empty values left out.
func (m Meta) pairs() [][2]string {
	var out [][2]string
	for _, kv := range [][2]string{{"Company", m.Company}, {"Customer", m.Customer}, {"Document no.", m.Number}, {"Revision", m.Revision}, {"Date", m.Date}} {
		if strings.TrimSpace(kv[1]) != "" {
			out = append(out, [2]string{kv[0], oneLine(kv[1])})
		}
	}
	return out
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// mdFront is the Markdown header and introduction, placed under the title.
// Nothing at all when the project set neither.
func mdFront(m Meta) string {
	var b strings.Builder
	if ps := m.pairs(); len(ps) > 0 {
		for _, kv := range ps {
			// A header value is free text: the characters that would turn
			// it into Markdown structure are escaped.
			b.WriteString("- " + kv[0] + ": " + mdEscape(kv[1]) + "\n")
		}
		b.WriteString("\n")
	}
	if strings.TrimSpace(m.Intro) != "" {
		b.WriteString(demote(strings.TrimRight(m.Intro, "\r\n \t"), 3) + "\n\n")
	}
	return b.String()
}

func mdEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, "`", "\\`", "*", `\*`, "_", `\_`, "|", `\|`, "<", `\<`, "[", `\[`).Replace(s)
}

func fenceOf(line string) string {
	t := strings.TrimLeft(line, " ")
	if len(line)-len(t) > 3 {
		return ""
	}
	for _, f := range []string{"```", "~~~"} {
		if strings.HasPrefix(t, f) {
			return f
		}
	}
	return ""
}

var headRe = regexp.MustCompile(`^ {0,3}(#{1,6})[ \t]+(.*)$`)

// demote shifts the introduction's headings so its shallowest one is at
// level `to` (### by default), so none can outrank or collide with the
// generated "##" sections. Lines inside a fenced code block are never
// headings and stay as written.
func demote(text string, to int) string {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	min := 7
	scan(lines, func(i int, l string, st int) {
		if m := headRe.FindStringSubmatch(l); st == fenceNone && m != nil && len(m[1]) < min {
			min = len(m[1])
		}
	})
	if min == 7 {
		return strings.Join(lines, "\n")
	}
	out := make([]string, len(lines))
	copy(out, lines)
	scan(lines, func(i int, l string, st int) {
		if m := headRe.FindStringSubmatch(l); st == fenceNone && m != nil {
			n := len(m[1]) - min + to
			if n > 6 {
				n = 6
			}
			out[i] = strings.Repeat("#", n) + " " + m[2]
		}
	})
	return strings.Join(out, "\n")
}

// scan calls f for each line with its place relative to fenced code blocks.
func scan(lines []string, f func(i int, line string, st int)) {
	open := ""
	for i, l := range lines {
		fe := fenceOf(l)
		switch {
		case open != "":
			if fe == open {
				open = ""
				f(i, l, fenceClose)
			} else {
				f(i, l, fenceBody)
			}
		case fe != "":
			open = fe
			f(i, l, fenceOpen)
		default:
			f(i, l, fenceNone)
		}
	}
}

const (
	fenceNone = iota
	fenceOpen
	fenceBody
	fenceClose
)

// Issue is a part of an introduction the printable page cannot render.
type Issue struct {
	Line int // 1-based, within the introduction file
	Msg  string
}

var (
	tableSepRe = regexp.MustCompile(`^\s*\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?\s*$`)
	rawHTMLRe  = regexp.MustCompile(`</?[A-Za-z][A-Za-z0-9-]*(\s[^>]*)?/?>|<!--`)
	imageRe    = regexp.MustCompile(`!\[[^\]]*\]\([^)]*\)`)
	linkRe     = regexp.MustCompile(`\[([^\]]*)\]\(([^)\s]*)\)`)
	codeSpanRe = regexp.MustCompile("`[^`]*`")
)

// IntroIssues lists what the HTML rendering of an introduction leaves out:
// tables, images and raw HTML (printed as the text they are, escaped), and
// links to anything but http, https and mailto. The Markdown output keeps
// them all as written.
func IntroIssues(text string) []Issue {
	var out []Issue
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	scan(lines, func(i int, l string, st int) {
		if st != fenceNone {
			return
		}
		add := func(msg string) { out = append(out, Issue{i + 1, msg}) }
		if i > 0 && tableSepRe.MatchString(l) && strings.Contains(l, "|") && strings.Contains(lines[i-1], "|") {
			add("a table is not rendered in the HTML document (it prints as plain text); use a list")
			return
		}
		s := codeSpanRe.ReplaceAllString(l, "")
		switch {
		case imageRe.MatchString(s):
			add("an image is not rendered in the HTML document")
		case rawHTMLRe.MatchString(s):
			add("raw HTML is not rendered in the HTML document (it prints as text)")
		default:
			for _, m := range linkRe.FindAllStringSubmatch(s, -1) {
				if !safeURL(m[2]) {
					add("a link must start with http://, https:// or mailto: to be rendered; " + m[2] + " is printed as text")
				}
			}
		}
	})
	return out
}

func safeURL(u string) bool {
	l := strings.ToLower(u)
	return strings.HasPrefix(l, "http://") || strings.HasPrefix(l, "https://") || strings.HasPrefix(l, "mailto:")
}

var (
	olRe = regexp.MustCompile(`^\s{0,3}\d+[.)]\s+(.*)$`)
	ulRe = regexp.MustCompile(`^\s{0,3}[-*+]\s+(.*)$`)
)

// introHTML renders an introduction for the printable page. It supports
// paragraphs, headings, bullet and numbered lists, fenced code, and inline
// bold, italic, code and http(s)/mailto links. Everything else, raw HTML
// included, is escaped text. The output is built here, so it is safe to
// mark as trusted: every character of the input reaches it escaped.
func introHTML(text string) template.HTML {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if strings.TrimSpace(text) == "" {
		return ""
	}
	lines := strings.Split(text, "\n")
	min := 7
	scan(lines, func(i int, l string, st int) {
		if m := headRe.FindStringSubmatch(l); st == fenceNone && m != nil && len(m[1]) < min {
			min = len(m[1])
		}
	})
	var b strings.Builder
	var para []string
	list := "" // "ul", "ol" or ""
	var code []string
	inCode := false
	flushPara := func() {
		if len(para) > 0 {
			b.WriteString("<p>" + inline(strings.Join(para, " ")) + "</p>\n")
			para = nil
		}
	}
	closeList := func() {
		if list != "" {
			b.WriteString("</" + list + ">\n")
			list = ""
		}
	}
	scan(lines, func(i int, l string, st int) {
		switch st {
		case fenceOpen:
			flushPara()
			closeList()
			inCode = true
			return
		case fenceBody:
			code = append(code, l)
			return
		case fenceClose:
			b.WriteString("<pre><code>" + html.EscapeString(strings.Join(code, "\n")) + "</code></pre>\n")
			code, inCode = nil, false
			return
		}
		if m := headRe.FindStringSubmatch(l); m != nil {
			flushPara()
			closeList()
			n := len(m[1]) - min + 3
			if n > 6 {
				n = 6
			}
			b.WriteString("<h" + string(rune('0'+n)) + ">" + inline(strings.TrimSpace(strings.TrimRight(m[2], "# "))) + "</h" + string(rune('0'+n)) + ">\n")
			return
		}
		kind, item := "", ""
		if m := ulRe.FindStringSubmatch(l); m != nil {
			kind, item = "ul", m[1]
		} else if m := olRe.FindStringSubmatch(l); m != nil {
			kind, item = "ol", m[1]
		}
		switch {
		case kind != "":
			flushPara()
			if list != kind {
				closeList()
				b.WriteString("<" + kind + ">")
				list = kind
			}
			b.WriteString("<li>" + inline(item) + "</li>")
		case strings.TrimSpace(l) == "":
			flushPara()
			closeList()
		default:
			if list != "" && strings.HasPrefix(l, " ") {
				// a continuation of the last item is written as text
				b.WriteString(" " + inline(strings.TrimSpace(l)))
				return
			}
			closeList()
			para = append(para, strings.TrimSpace(l))
		}
	})
	if inCode {
		b.WriteString("<pre><code>" + html.EscapeString(strings.Join(code, "\n")) + "</code></pre>\n")
	}
	flushPara()
	closeList()
	return template.HTML(b.String())
}

// inline renders one run of text: code spans, **bold**, *italic*, links.
// The input is raw text and the output is HTML with every text character
// escaped.
func inline(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		rest := s[i:]
		switch {
		case rest[0] == '`':
			if j := strings.IndexByte(rest[1:], '`'); j > 0 {
				b.WriteString("<code>" + html.EscapeString(rest[1:1+j]) + "</code>")
				i += j + 2
				continue
			}
		case strings.HasPrefix(rest, "**"):
			if j := strings.Index(rest[2:], "**"); j > 0 {
				b.WriteString("<strong>" + inline(rest[2:2+j]) + "</strong>")
				i += j + 4
				continue
			}
		case rest[0] == '*' && len(rest) > 1 && rest[1] != ' ':
			if j := strings.IndexByte(rest[1:], '*'); j > 0 {
				b.WriteString("<em>" + inline(rest[1:1+j]) + "</em>")
				i += j + 2
				continue
			}
		case rest[0] == '[':
			if m := linkRe.FindStringSubmatchIndex(rest); m != nil && m[0] == 0 {
				url := rest[m[4]:m[5]]
				if safeURL(url) {
					b.WriteString(`<a href="` + html.EscapeString(url) + `">` + inline(rest[m[2]:m[3]]) + "</a>")
					i += m[1]
					continue
				}
			}
		}
		b.WriteString(html.EscapeString(rest[:1]))
		i++
	}
	return b.String()
}
