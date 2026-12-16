package docs

import (
	"html"
	"html/template"
	"regexp"
	"strconv"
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
	// IntroFile is where Intro was read from, in the project ("" for none).
	IntroFile string
}

// name is the project's name in a title: the manifest's title: when set,
// on one line.
func (p Project) name() string {
	if t := oneLine(p.Meta.Title); t != "" {
		return t
	}
	return p.Name
}

// mdName is name for a Markdown heading: a title typed by the user has its
// Markdown characters escaped, the project's own name stays as it always was.
func (p Project) mdName() string {
	if t := oneLine(p.Meta.Title); t != "" {
		return mdEscape(t)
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
		intro := strings.TrimRight(m.Intro, "\r\n \t")
		b.WriteString(demote(intro, 3) + "\n")
		if f, _, open := unclosed(intro); open {
			// An opener nobody closed would swallow the generated document.
			b.WriteString(strings.Repeat(string(f.ch), f.n) + "\n")
		}
		b.WriteString("\n")
	}
	return b.String()
}

func mdEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, "`", "\\`", "*", `\*`, "_", `\_`, "|", `\|`, "<", `\<`, "[", `\[`).Replace(s)
}

// fence is an opening code fence: its character and length.
type fence struct {
	ch byte
	n  int
}

// openFence reads a line as a fence opener: up to three spaces, then three
// or more backticks or tildes (an info string may follow; a backtick fence's
// may not hold a backtick).
func openFence(line string) (fence, bool) {
	t := strings.TrimLeft(line, " ")
	if len(line)-len(t) > 3 || len(t) < 3 || (t[0] != '`' && t[0] != '~') {
		return fence{}, false
	}
	n := 0
	for n < len(t) && t[n] == t[0] {
		n++
	}
	if n < 3 || (t[0] == '`' && strings.Contains(t[n:], "`")) {
		return fence{}, false
	}
	return fence{t[0], n}, true
}

// closes reports whether line closes f: the same character, at least as
// many, and nothing after but spaces.
func (f fence) closes(line string) bool {
	t := strings.TrimLeft(line, " ")
	if len(line)-len(t) > 3 {
		return false
	}
	n := 0
	for n < len(t) && t[n] == f.ch {
		n++
	}
	return n >= f.n && strings.TrimSpace(t[n:]) == ""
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

// unclosed finds a fence the text opens and never closes: the fence and the
// 1-based line of its opener.
func unclosed(text string) (f fence, line int, ok bool) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	scan(lines, func(i int, l string, st int) {
		switch st {
		case fenceOpen:
			f, line, ok = mustFence(l), i+1, true
		case fenceClose:
			ok = false
		}
	})
	return
}

func mustFence(l string) fence { f, _ := openFence(l); return f }

// scan calls f for each line with its place relative to fenced code blocks.
// It is the one place that decides what is inside a fence: the demotion, the
// HTML and the check all go through it.
func scan(lines []string, f func(i int, line string, st int)) {
	var open fence
	in := false
	for i, l := range lines {
		switch {
		case in:
			if open.closes(l) {
				in = false
				f(i, l, fenceClose)
			} else {
				f(i, l, fenceBody)
			}
		default:
			if fo, ok := openFence(l); ok {
				open, in = fo, true
				f(i, l, fenceOpen)
			} else {
				f(i, l, fenceNone)
			}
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
	codeSpanRe = regexp.MustCompile("`[^`]*`")
	setextRe   = regexp.MustCompile(`^ {0,3}(=+|-+)\s*$`)
	nestedRe   = regexp.MustCompile(`^ {2,}([-*+]|\d+[.)])\s`)
)

// Bounds that keep a link match linear on a hostile file: a link's text and
// target are short, and a longer one is not read as a link.
const (
	maxLinkText = 500
	maxLinkURL  = 1000
)

// parseLink reads [text](target) at the start of s. The target holds no
// white space and may hold balanced parentheses.
func parseLink(s string) (text, target string, end int, ok bool) {
	if s == "" || s[0] != '[' {
		return
	}
	lim := len(s)
	if lim > maxLinkText {
		lim = maxLinkText
	}
	j := strings.IndexByte(s[1:lim], ']')
	if j < 0 {
		return
	}
	j++ // index of the ]
	if j+1 >= len(s) || s[j+1] != '(' {
		return
	}
	k, depth := j+2, 0
	stop := k + maxLinkURL
	if stop > len(s) {
		stop = len(s)
	}
	for ; k < stop; k++ {
		c := s[k]
		if c == ' ' || c == '\t' || c == '\n' {
			return
		}
		if c == '(' {
			depth++
		} else if c == ')' {
			if depth == 0 {
				return s[1:j], s[j+2 : k], k + 1, true
			}
			depth--
		}
	}
	return
}

// IntroIssues lists what the HTML rendering of an introduction leaves out:
// tables, images, raw HTML, nested lists, headings underlined with = or -,
// and links to anything but http, https and mailto. The HTML prints them as
// the text they are; the Markdown output keeps them all as written. What
// the page cannot show right is warned of, not drawn.
func IntroIssues(text string) []Issue {
	var out []Issue
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if _, line, open := unclosed(text); open {
		out = append(out, Issue{line, "a code fence is opened here and never closed; close it with a matching fence (the document closes it at the end of the introduction)"})
	}
	scan(lines, func(i int, l string, st int) {
		if st != fenceNone {
			return
		}
		add := func(msg string) { out = append(out, Issue{i + 1, msg}) }
		if i > 0 && tableSepRe.MatchString(l) && strings.Contains(l, "|") && strings.Contains(lines[i-1], "|") {
			add("a table is not rendered in the HTML document (it prints as plain text); use a list")
			return
		}
		if i > 0 && setextRe.MatchString(l) && setextText(lines[i-1]) {
			add("a heading underlined with = or - is not recognised; write it with # (it prints as plain text)")
			return
		}
		if nestedRe.MatchString(l) {
			add("a nested list is not rendered as nested (it prints as one level); write one level")
		}
		s := codeSpanRe.ReplaceAllString(l, "")
		if strings.Contains(s, "![") {
			for at := 0; ; {
				j := strings.Index(s[at:], "![")
				if j < 0 {
					break
				}
				at += j + 2
				if _, _, _, ok := parseLink(s[at-1:]); ok {
					add("an image is not rendered in the HTML document")
					return
				}
			}
		}
		if rawHTMLRe.MatchString(s) {
			add("raw HTML is not rendered in the HTML document (it prints as text)")
			return
		}
		for at := 0; at < len(s); at++ {
			j := strings.IndexByte(s[at:], '[')
			if j < 0 {
				break
			}
			at += j
			if _, target, _, ok := parseLink(s[at:]); ok && !safeURL(target) {
				add("a link must start with http://, https:// or mailto: to be rendered; " + target + " is printed as text")
			}
		}
	})
	return out
}

// setextText: a line an underline of = or - would make a heading of.
func setextText(prev string) bool {
	t := strings.TrimSpace(prev)
	return t != "" && !strings.Contains(t, "|") && !headRe.MatchString(prev) && !ulRe.MatchString(prev) && !olRe.MatchString(prev) && openFenceNot(prev)
}

func openFenceNot(l string) bool { _, ok := openFence(l); return !ok }

func safeURL(u string) bool {
	l := strings.ToLower(u)
	return strings.HasPrefix(l, "http://") || strings.HasPrefix(l, "https://") || strings.HasPrefix(l, "mailto:")
}

var (
	olRe = regexp.MustCompile(`^\s{0,3}(\d{1,9})[.)]\s+(.*)$`)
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
		kind, item, startAt := "", "", ""
		if m := ulRe.FindStringSubmatch(l); m != nil {
			kind, item = "ul", m[1]
		} else if m := olRe.FindStringSubmatch(l); m != nil {
			kind, item = "ol", m[2]
			if n, err := strconv.Atoi(m[1]); err == nil && n != 1 {
				startAt = ` start="` + strconv.Itoa(n) + `"`
			}
		}
		switch {
		case kind != "":
			flushPara()
			if list != kind {
				closeList()
				b.WriteString("<" + kind + startAt + ">")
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
// escaped. A star with no partner stays a star.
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
			b.WriteString("**") // both stars are text: the second must not open an <em>
			i += 2
			continue
		case rest[0] == '*' && len(rest) > 1 && rest[1] != ' ':
			if j := strings.IndexByte(rest[1:], '*'); j > 0 && rest[j] != ' ' {
				b.WriteString("<em>" + inline(rest[1:1+j]) + "</em>")
				i += j + 2
				continue
			}
		case rest[0] == '[':
			if text, target, end, ok := parseLink(rest); ok && safeURL(target) {
				b.WriteString(`<a href="` + html.EscapeString(target) + `">` + inline(text) + "</a>")
				i += end
				continue
			}
		}
		b.WriteString(html.EscapeString(rest[:1]))
		i++
	}
	return b.String()
}
