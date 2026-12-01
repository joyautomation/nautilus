// Package report builds the problem report `naut report` shows a person
// and lets them send (#1600): versions, platform, a check summary,
// refusal counts and recent error lines, with everything that could name
// a client taken out first. Nothing here sends anything; the package
// imports only the standard library and no networking (the context map
// pins both).
//
// The rule, for every string a report carries: it is either one of a
// fixed set of values (a severity, an OS, a file kind), or free text that
// has been through Scrubber.Text. Report.Scrubbed applies it field by
// field, and a test fills every string field of a Report with client
// names, addresses and paths and fails if any survive.
package report

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// MaxLine is the most a scrubbed line keeps, in bytes.
const MaxLine = 200

// Name is something the project declares, which a report never names:
// a tag, a program, a device, a user. Kind becomes the placeholder's word
// (<tag1>, <program2>).
type Name struct {
	Kind string
	Text string
}

// Scrubber replaces what could identify a client in free text. One
// Scrubber per report: a name keeps its placeholder throughout, so a
// reader can still see "the same tag" in two lines.
type Scrubber struct {
	names  []Name // longest first
	given  map[string]string
	counts map[string]int
	nameRe *regexp.Regexp
}

// NewScrubber takes the project's declared names. Names shorter than two
// characters are ignored (they would eat ordinary words); the identifier
// rule below still catches most of them.
func NewScrubber(names []Name) *Scrubber {
	s := &Scrubber{given: map[string]string{}, counts: map[string]int{}}
	seen := map[string]bool{}
	for _, n := range names {
		t := strings.TrimSpace(n.Text)
		if len(t) < 2 || seen[strings.ToLower(t)] {
			continue
		}
		seen[strings.ToLower(t)] = true
		s.names = append(s.names, Name{Kind: kindWord(n.Kind), Text: t})
	}
	sort.SliceStable(s.names, func(i, j int) bool { return len(s.names[i].Text) > len(s.names[j].Text) })
	if len(s.names) > 0 {
		alts := make([]string, len(s.names))
		for i, n := range s.names {
			alts[i] = regexp.QuoteMeta(n.Text)
		}
		// Whole words only, case-insensitively: "Pump1" in "Pump10" is not Pump1.
		s.nameRe = regexp.MustCompile(`(?i)(^|[^A-Za-z0-9_])(` + strings.Join(alts, "|") + `)($|[^A-Za-z0-9_])`)
	}
	return s
}

func kindWord(k string) string {
	k = strings.ToLower(k)
	var b strings.Builder
	for _, r := range k {
		if r >= 'a' && r <= 'z' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 || b.Len() > 12 {
		return "name"
	}
	return b.String()
}

func (s *Scrubber) placeholder(n Name) string {
	key := strings.ToLower(n.Text)
	if p, ok := s.given[key]; ok {
		return p
	}
	s.counts[n.Kind]++
	p := fmt.Sprintf("<%s%d>", n.Kind, s.counts[n.Kind])
	s.given[key] = p
	return p
}

// The patterns, in the order they run. Each replaces what it matches with a
// placeholder, held as a private-use sentinel (\ue000N\ue001, digits only)
// until the end so no later pattern matches inside one.
var (
	reURL   = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s"'<>]+`)
	reEmail = regexp.MustCompile(`(?i)\b[a-z0-9._%+-]+@[a-z0-9.-]+\.[a-z]{2,}\b`)
	reMAC   = regexp.MustCompile(`(?i)\b[0-9a-f]{2}(?:[:-][0-9a-f]{2}){5}\b`)
	// IPv6 before IPv4 (an IPv4-mapped address is both): hex groups with at
	// least two colons, "::" compression allowed (fe80::1, ::1, 2001:db8::7).
	reIPv6 = regexp.MustCompile(`(?i)\[?(?:\b[0-9a-f]{1,4}(?::[0-9a-f]{0,4}){2,7}|::[0-9a-f]{1,4}(?::[0-9a-f]{1,4}){0,6})(?:%[a-z0-9]+)?\]?(?::\d{1,5})?`)
	reIPv4 = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}(?:/\d{1,2})?(?::\d{1,5})?\b`)
	// A Windows or UNC path, anywhere; a rooted Unix one (/, ~/, ./) only
	// after a space, a quote or the line's start ("i/o" is not a path); or
	// any word with two or more separators (a/b/c).
	reWinPath  = regexp.MustCompile(`(?i)(?:\b[a-z]:\\|\\\\)[^\s"'<>]*[^\s"'<>:.,;)]`)
	reUnixPath = regexp.MustCompile(`(^|[\s"'=(\[,])((?:~|\.{1,2})?/[^\s"'<>]*[^\s"'<>:.,;)\]])`)
	reRelPath  = regexp.MustCompile(`\b[\w.-]+(?:/[\w.-]+){2,}`)
	// A host name: two or more dot-separated labels ending in letters
	// (a.b.example, plc-1.site.local), optionally with a port.
	reHost = regexp.MustCompile(`(?i)\b(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]*[a-z0-9]\b(?::\d{1,5})?`)
	// host:port without dots (plc1:502).
	reHostPort = regexp.MustCompile(`(?i)\b[a-z][a-z0-9-]*:\d{2,5}\b`)
	// Any quoted text: an identifier a message quotes is the project's,
	// declared or misspelled.
	reQuoted = regexp.MustCompile("\"[^\"]*\"|'[^']*'|`[^`]*`|“[^”]*”")
	// An identifier-looking word: one with a digit and a letter, an
	// underscore, or a lower-to-upper step (FillValve, LT101, pump_2, SN4471A).
	reIdent = regexp.MustCompile(`\b(?:[A-Za-z]+[0-9][A-Za-z0-9_]*|[0-9]+[A-Za-z][A-Za-z0-9_]*|[A-Za-z0-9]*_[A-Za-z0-9_]*|[A-Z]?[a-z]+[A-Z][A-Za-z0-9]*)\b`)
)

// fileNames that stay readable: nautilus's own files, which name no client.
var keepWords = map[string]bool{
	"nautilus.yaml": true, "naut": true,
}

// Text is s scrubbed: its first line only, every declared name a
// placeholder, every address, path, host, e-mail, URL, quoted text and
// identifier-looking word replaced, at most MaxLine bytes.
func (s *Scrubber) Text(in string) string {
	t, _, _ := strings.Cut(strings.ReplaceAll(in, "\r", "\n"), "\n")
	t = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == '\u2028' || r == '\u2029' || r == '\ue000' || r == '\ue001' {
			return ' '
		}
		return r
	}, t)
	var held []string
	put := func(p string) string {
		held = append(held, p)
		return "\ue000" + strconv.Itoa(len(held)-1) + "\ue001"
	}
	if s.nameRe != nil {
		// A name can sit right next to another (a, b): run until it holds.
		for range 4 {
			next := s.nameRe.ReplaceAllStringFunc(t, func(m string) string {
				sub := s.nameRe.FindStringSubmatch(m)
				for _, n := range s.names {
					if strings.EqualFold(n.Text, sub[2]) {
						return sub[1] + put(s.placeholder(n)) + sub[3]
					}
				}
				return m
			})
			if next == t {
				break
			}
			t = next
		}
	}
	with := func(p string) func(string) string { return func(string) string { return put(p) } }
	t = reURL.ReplaceAllStringFunc(t, with("<url>"))
	t = reEmail.ReplaceAllStringFunc(t, with("<email>"))
	t = reMAC.ReplaceAllStringFunc(t, with("<mac>"))
	t = reIPv6.ReplaceAllStringFunc(t, func(m string) string {
		// "12:30:45" is a time, not an address: IPv6 needs a hex letter or "::".
		if strings.Contains(m, "::") || strings.ContainsAny(strings.ToLower(m), "abcdef") {
			return put("<addr>")
		}
		return m
	})
	t = reIPv4.ReplaceAllStringFunc(t, with("<addr>"))
	t = reWinPath.ReplaceAllStringFunc(t, with("<path>"))
	t = reUnixPath.ReplaceAllStringFunc(t, func(m string) string {
		sub := reUnixPath.FindStringSubmatch(m)
		return sub[1] + put("<path>")
	})
	t = reRelPath.ReplaceAllStringFunc(t, with("<path>"))
	t = reHost.ReplaceAllStringFunc(t, func(m string) string {
		if keepWords[strings.ToLower(m)] {
			return m
		}
		return put("<host>")
	})
	t = reHostPort.ReplaceAllStringFunc(t, with("<addr>"))
	t = reQuoted.ReplaceAllStringFunc(t, with(`"…"`))
	t = reIdent.ReplaceAllStringFunc(t, func(m string) string {
		if keepWords[strings.ToLower(m)] {
			return m
		}
		return put("<name>")
	})
	t = reHeld.ReplaceAllStringFunc(t, func(m string) string {
		n, _ := strconv.Atoi(m[len("\ue000") : len(m)-len("\ue001")])
		return held[n]
	})
	t = strings.TrimSpace(t)
	if len(t) > MaxLine {
		cut := MaxLine
		for cut > 0 && (t[cut]&0xC0) == 0x80 { // not inside a UTF-8 sequence
			cut--
		}
		t = t[:cut] + "…"
	}
	return t
}

var reHeld = regexp.MustCompile("\ue000[0-9]+\ue001")
