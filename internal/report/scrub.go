// Package report builds the problem report `naut report` shows a person
// and lets them send (#1600): versions, platform, a check summary,
// refusal counts and recent error lines, with what could name a client
// taken out first. Nothing here sends anything; the package imports only
// the standard library and no networking (the context map pins both).
//
// The rule, for every string a report carries: it is either one of a
// fixed set of values (a severity, an OS, a file kind), or free text that
// has been through Scrubber.Text. Report.Scrubbed applies it field by
// field, and a test fills every string field of a Report with client
// names, addresses and paths and fails if any survive.
//
// Scrubber.Text is an ALLOWLIST at its last step: after the rules that
// give readable placeholders (declared names, addresses, paths, hosts,
// quoted text, identifiers, long numbers), every remaining word must be in
// vocab.txt, the words nautilus's own messages and the libraries' errors
// use, or it is replaced. It is still best effort: a client named in
// ordinary words ("Oak Street") can pass, which is why a person reads the
// report, every replaced span marked, before anything is sent.
package report

import (
	_ "embed"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// MaxLine is the most a scrubbed line keeps, in bytes.
const MaxLine = 200

//go:generate go test -run TestVocabulary -update-vocab .

//go:embed vocab.txt
var vocabFile string

// vocab is the words a scrubbed line may keep, lowercased.
var vocab = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Split(vocabFile, "\n") {
		if w != "" && !strings.HasPrefix(w, "#") {
			m[w] = true
		}
	}
	return m
}()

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
	// The words of the declared names: never kept by the vocabulary, so a
	// tag called Pump_1 is not "pump 1" in a message either.
	declared map[string]bool
}

// A name's separators match any separator, or none: Pump_1 is also
// Pump-1, PUMP.1, "pump 1" and Pump1.
var nameSep = regexp.MustCompile(`[\s_.\-]+`)

// NewScrubber takes the project's declared names (the manifest's, and the
// host name, OS user and auth areas the CLI adds). Names shorter than two
// characters are ignored; the other rules still catch most of them.
func NewScrubber(names []Name) *Scrubber {
	s := &Scrubber{given: map[string]string{}, counts: map[string]int{}, declared: map[string]bool{}}
	seen := map[string]bool{}
	for _, n := range names {
		t := strings.TrimSpace(n.Text)
		key := nameKey(t)
		if len(t) < 2 || key == "" || seen[key] {
			continue
		}
		seen[key] = true
		s.names = append(s.names, Name{Kind: kindWord(n.Kind), Text: t})
		for _, w := range nameParts(t) {
			if len(w) >= 2 && !isDigits(w) {
				s.declared[strings.ToLower(w)] = true
			}
		}
	}
	sort.SliceStable(s.names, func(i, j int) bool { return len(s.names[i].Text) > len(s.names[j].Text) })
	if len(s.names) > 0 {
		alts := make([]string, len(s.names))
		for i, n := range s.names {
			parts := nameParts(n.Text)
			for j := range parts {
				parts[j] = regexp.QuoteMeta(parts[j])
			}
			alts[i] = strings.Join(parts, `[\s_.\-]*`)
		}
		// Whole words only, case-insensitively: "Pump1" in "Pump10" is not Pump1.
		s.nameRe = regexp.MustCompile(`(?i)(^|[^\pL\pN_])(` + strings.Join(alts, "|") + `)($|[^\pL\pN_])`)
	}
	return s
}

// nameKey is a name as the matcher sees it: lowercased, separators gone.
func nameKey(t string) string { return strings.ToLower(nameSep.ReplaceAllString(t, "")) }

// nameParts splits a name where a person might put a separator: at its
// own separators, between letters and digits, and at a lower-to-upper
// step. LT101 is LT 101 and LT-101; FillValve is Fill Valve.
func nameParts(t string) []string {
	var out []string
	for _, p := range nameSep.Split(t, -1) {
		start := 0
		rs := []rune(p)
		for i := 1; i < len(rs); i++ {
			a, b := rs[i-1], rs[i]
			if unicode.IsLetter(a) != unicode.IsLetter(b) || (unicode.IsLower(a) && unicode.IsUpper(b)) {
				out = append(out, string(rs[start:i]))
				start = i
			}
		}
		if start < len(rs) {
			out = append(out, string(rs[start:]))
		}
	}
	return out
}

func isDigits(w string) bool {
	for _, r := range w {
		if r < '0' || r > '9' {
			return false
		}
	}
	return w != ""
}

// known says every word of v is one the vocabulary keeps (and none is a
// declared name's): for a value that must look like ours, a verb, a flag,
// a rule code, an audit action or class.
func (s *Scrubber) known(v string) bool {
	for _, w := range reLetters.FindAllString(v, -1) {
		l := strings.ToLower(w)
		if !keepWords[l] && !(len(w) == 1 && w[0] < 0x80) && (!vocab[l] || s.declared[l]) {
			return false
		}
	}
	return true
}

func (s *Scrubber) knownOr(v, other string) string {
	if s.known(v) {
		return v
	}
	return other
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
	key := nameKey(n.Text)
	if p, ok := s.given[key]; ok {
		return p
	}
	s.counts[n.Kind]++
	p := fmt.Sprintf("<%s%d>", n.Kind, s.counts[n.Kind])
	s.given[key] = p
	return p
}

// The patterns, in the order they run. Each replaces what it matches with a
// placeholder, held as a private-use sentinel (N, digits only)
// until the end so no later pattern matches inside one.
var (
	reURL   = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s"'<>]+`)
	reEmail = regexp.MustCompile(`(?i)[a-z0-9._%+-]+@[a-z0-9.-]+(?:\.[a-z]{2,})?\b`)
	// MACs: 00:1b:…, 00-1b-…, Cisco's 0011.2233.4455, and 12 bare hex
	// digits (with at least one digit, so no English word).
	reMAC = regexp.MustCompile(`(?i)\b[0-9a-f]{2}(?:[:-][0-9a-f]{2}){5}\b|\b[0-9a-f]{4}\.[0-9a-f]{4}\.[0-9a-f]{4}\b|\b[0-9a-f]*[0-9][0-9a-f]*\b`)
	// IPv4 BEFORE IPv6, so an IPv4-mapped address loses its dotted half
	// too. No word boundary: ip10.0.0.1 and 10.0.0.1x are addresses, and so
	// is a run of more groups (10.0.0.1.5) or four-digit octets.
	reIPv4 = regexp.MustCompile(`\d{1,4}(?:\.\d{1,4}){3,}(?:/\d{1,2})?(?::\d{1,5})?`)
	// IPv6: hex groups with at least two colons, "::" compression allowed
	// (fe80::1, ::1, 2001:db8::7, ::ffff:).
	reIPv6 = regexp.MustCompile(`(?i)\[?(?:\b[0-9a-f]{1,4}(?::[0-9a-f]{0,4}){2,7}|::[0-9a-f]{0,4}(?::[0-9a-f]{0,4}){0,6})(?:%[a-z0-9]+)?\]?(?::\d{1,5})?`)
	// A Windows or UNC path (either slash), an environment-variable path,
	// anywhere; a rooted Unix one (/, ~/, ~user/, ./) only after a space, a
	// quote or the line's start ("i/o" is not a path); or any word with two
	// or more separators (a/b/c).
	reWinPath  = regexp.MustCompile(`(?i)(?:\b[a-z]:[\\/]|\\\\|[$%][a-z_][a-z0-9_]*%?[\\/])[^\s"'<>]*`)
	reUnixPath = regexp.MustCompile(`(^|[\s"'=(\[,])((?:~[\w.-]*|\.{1,2})?/[^\s"'<>]*[^\s"'<>:.,;)\]])`)
	reRelPath  = regexp.MustCompile(`\b[\w.-]+(?:/[\w.-]+){2,}`)
	// A host name: two or more dot-separated labels ending in letters
	// (a.b.example, plc-1.site.local), optionally with a port.
	reHost = regexp.MustCompile(`(?i)\b(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]*[a-z0-9]\b(?::\d{1,5})?`)
	// host:port without dots (plc1:502).
	reHostPort = regexp.MustCompile(`(?i)\b[a-z][a-z0-9-]*:\d{2,5}\b`)
	// Any quoted text: an identifier a message quotes is the project's,
	// declared or misspelled.
	reQuoted = regexp.MustCompile("\"[^\"]*\"|'[^']*'|`[^`]*`|“[^”]*”|‘[^’]*’")
	// An identifier-looking word: one with a digit and a letter, an
	// underscore, or a lower-to-upper step (FillValve, LT101, pump_2, SN4471A).
	reIdent = regexp.MustCompile(`\b(?:[A-Za-z]+[0-9][A-Za-z0-9_]*|[0-9]+[A-Za-z][A-Za-z0-9_]*|[A-Za-z0-9]*_[A-Za-z0-9_]*|[A-Z]?[a-z]+[A-Z][A-Za-z0-9]*)\b`)
	// Numbers that identify rather than measure: six or more digits in a
	// row (a serial, a phone number), or three or more groups joined by
	// . - or : (a phone number, a date, an address in some other spelling),
	// but not a time of day.
	reLongNum = regexp.MustCompile(`\d{5,}|\d+(?:[.:\-]\d+){2,}`)
	// Phone numbers: (972) 555-1234, +1 972 555 1234, 555-1234.
	rePhone = regexp.MustCompile(`(?:\+\d{1,3}[\s.-]?)?(?:\(\d{3}\)|\b\d{3})[\s.-]?\d{3}[\s.-]\d{4}\b|\b\d{3}-\d{4}\b`)
	// A timestamp names no one: kept whole, before the number rules.
	reStamp = regexp.MustCompile(`\b(?:19|20)\d{2}-(?:0[1-9]|1[0-2])-(?:0[1-9]|[12]\d|3[01])(?:[T ]\d{2}:\d{2}(?::\d{2}(?:\.\d+)?)?(?:Z|[+-]\d{2}:?\d{2})?)?\b`)
	// What follows these is a name whatever words it is made of: the host a
	// lookup asked for, a certificate's subject values, a namespace, a
	// client id.
	reLookup = regexp.MustCompile(`(?i)\b(lookup|resolve|resolving)\s+([^\s:]+)`)
	reRDN    = regexp.MustCompile(`\b(CN|OU|O|L|ST|C|DC|UID|E|emailAddress)=([^,/+]+)`)
	reKeyed  = regexp.MustCompile(`(?i)\b(namespace|client[ _-]?id)([ =:]+)(\S+)`)
	// Where the lookup rule's verb is ordinary prose: "cannot resolve type
	// of …", "both resolve to the tag prefix". Never "lookup".
	reNotLookup = regexp.MustCompile(`(?i)^(resolve|resolving)\s+(type of|to the)\b`)
	// What may follow "namespace" or "client id" without being one: our own
	// phrasings. Anything else is taken as the name.
	reNotKeyed = regexp.MustCompile(`(?i)^[ =:]+(?:is (?:empty|required|missing)|not (?:found|on|in|one)|array|index)(?:\s|$)`)
	// A namespace index. Never a client id: a number there is the site's.
	reKeyedIndex = regexp.MustCompile(`^[ =:]+\d{1,4}(?:[:;,.)]?(?:\s|$))`)
	// A line that may carry a certificate name: a key only one uses, a word
	// for one or for the connection that shows it, or a second KEY= after a
	// separator. There every RDN is scrubbed.
	reRDNLine = regexp.MustCompile(`(?i)\b(?:CN|OU|DC|UID|emailAddress)=|\b(?:subject|issuer|cert\w*|tls|peer|DN)\b|x509|[,/+]\s*[a-z]+=`)
	// Elsewhere "L=10" or "ST=running" is a value: a short number or a
	// state, alone or before one of our own phrasings.
	reRDNValue  = regexp.MustCompile(`^(?:\d{1,4}|running|stopped|true|false|on|off|ok|idle|open|closed)(?: (?:failed|rejected|timed out|is running))?[:;.)\]]?\s*$`)
	reTimeOfDay = regexp.MustCompile(`^\d{1,2}:\d{2}:\d{2}(?:\.\d+)?$`)
	// Shapes that are no one's name, though the rules below would take them:
	// a duration (30s, 1h30m), a release's version (v0.23.1), a date written
	// with slashes. Each is kept only as a whole token (reToken): a longer
	// number with a unit, or an address after a v, stays with the rules.
	// A version's first part is one digit, so v10.… and v192.… are not one.
	reToken        = regexp.MustCompile(`[A-Za-z0-9_]+(?:[.:\-][A-Za-z0-9_]+)*`)
	reDuration     = regexp.MustCompile(`^\d{1,4}(?:\.\d{1,3})?(?:ns|us|ms|s|m|h|d)(?:\d{1,3}(?:ns|us|ms|s|m|h|d)){0,2}$`)
	reShownVersion = regexp.MustCompile(`^v\d\.\d{1,2}\.\d{1,2}$`)
	// What precedes a token that may be the tail of a number: 555 1234s.
	reAfterNumber = regexp.MustCompile(`\d[\s.:\-+()]*$`)
	reSlashDay    = regexp.MustCompile(`^(?:19|20)\d{2}/(?:0[1-9]|1[0-2])/(?:0[1-9]|[12]\d|3[01])$`)
	// A word, for the vocabulary: a run of letters, any script.
	reLetters = regexp.MustCompile(`\pL+`)
)

// The words a report keeps whatever the vocabulary says: nautilus's own.
var keepWords = map[string]bool{"nautilus.yaml": true, "naut": true, "nautilus": true,
	// Our own config keys that read as host names.
	"oidc.client-id": true, "auth.oidc.client-id": true}

// Text is s scrubbed: its first line only; every declared name, address,
// path, host, e-mail, URL, quoted text, identifier-looking word and long
// number a marked placeholder; then every word not in the vocabulary
// <word>; at most MaxLine bytes.
func (s *Scrubber) Text(in string) string {
	t, _, _ := strings.Cut(strings.ReplaceAll(in, "\r", "\n"), "\n")
	var b strings.Builder
	for _, r := range t {
		switch {
		case r >= 0xff01 && r <= 0xff5e:
			// Fullwidth forms (１０.１.２.３, Ｐump) are ASCII in disguise.
			b.WriteRune(r - 0xfee0)
		case r == 0xe000 || r == 0xe001:
			b.WriteRune(' ')
		case unicode.Is(unicode.Mn, r):
			// Combining marks: a decomposed Zürich is Zurich to the rules.
		case unicode.Is(unicode.So, r) || unicode.Is(unicode.No, r) || unicode.Is(unicode.Co, r):
			// Symbols that read as letters or digits (circled letters, ①): not text of ours.
			b.WriteRune('?')
		case unicode.Is(unicode.Cf, r):
			// Format characters (zero-width joiners, bidi overrides) split
			// a name in two or reorder what is shown: dropped.
		case unicode.IsControl(r) || r == ' ' || r == ' ':
			b.WriteRune(' ')
		default:
			b.WriteRune(r)
		}
	}
	t = b.String()
	var held []string
	put := func(p string) string {
		held = append(held, p)
		return "" + strconv.Itoa(len(held)-1) + ""
	}
	if s.nameRe != nil {
		// A name can sit right next to another (a, b): run until it holds.
		for range 4 {
			next := s.nameRe.ReplaceAllStringFunc(t, func(m string) string {
				sub := s.nameRe.FindStringSubmatch(m)
				for _, n := range s.names {
					if nameKey(n.Text) == nameKey(sub[2]) {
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
	// Read before the rules below can take the cue away.
	certName := reRDNLine.MatchString(t)
	t = reStamp.ReplaceAllStringFunc(t, put)
	t = replaceAt(reLookup, t, func(at int, m string) string {
		sub := reLookup.FindStringSubmatch(m)
		if reNotLookup.MatchString(t[at:]) {
			return m
		}
		return sub[1] + " " + put("<host>")
	})
	t = reRDN.ReplaceAllStringFunc(t, func(m string) string {
		sub := reRDN.FindStringSubmatch(m)
		if !certName && reRDNValue.MatchString(sub[2]) {
			return m
		}
		return sub[1] + "=" + put("<name>")
	})
	t = replaceAt(reKeyed, t, func(at int, m string) string {
		sub := reKeyed.FindStringSubmatch(m)
		rest := t[at+len(sub[1]):]
		if reNotKeyed.MatchString(rest) || (strings.EqualFold(sub[1], "namespace") && reKeyedIndex.MatchString(rest)) {
			return m
		}
		return sub[1] + sub[2] + put("<name>")
	})
	t = reURL.ReplaceAllStringFunc(t, with("<url>"))
	t = reEmail.ReplaceAllStringFunc(t, with("<email>"))
	t = reIPv4.ReplaceAllStringFunc(t, with("<addr>"))
	t = reMAC.ReplaceAllStringFunc(t, func(m string) string {
		// Bare hex runs: only twelve digits make a MAC; a shorter number is
		// left to the number rule.
		if strings.ContainsAny(m, ":-.") || len(m) == 12 {
			return put("<mac>")
		}
		return m
	})
	t = reIPv6.ReplaceAllStringFunc(t, func(m string) string {
		// "12:30:45" is a time, not an address: IPv6 needs a hex letter or "::".
		if strings.Contains(m, "::") || strings.ContainsAny(strings.ToLower(m), "abcdef") {
			return put("<addr>")
		}
		return m
	})
	t = reWinPath.ReplaceAllStringFunc(t, with("<path>"))
	t = reUnixPath.ReplaceAllStringFunc(t, func(m string) string {
		sub := reUnixPath.FindStringSubmatch(m)
		return sub[1] + put("<path>")
	})
	t = reRelPath.ReplaceAllStringFunc(t, func(m string) string {
		if reSlashDay.MatchString(m) {
			return put(m)
		}
		return put("<path>")
	})
	t = reHost.ReplaceAllStringFunc(t, func(m string) string {
		if keepWords[strings.ToLower(m)] {
			return m
		}
		return put("<host>")
	})
	t = reHostPort.ReplaceAllStringFunc(t, with("<addr>"))
	t = reQuoted.ReplaceAllStringFunc(t, with(`"…"`))
	// After the path and host rules, so neither shape splits one of those.
	t = keepShapes(t, put)
	t = reIdent.ReplaceAllStringFunc(t, func(m string) string {
		if keepWords[strings.ToLower(m)] {
			return m
		}
		return put("<name>")
	})
	t = rePhone.ReplaceAllStringFunc(t, with("<num>"))
	t = reLongNum.ReplaceAllStringFunc(t, func(m string) string {
		if reTimeOfDay.MatchString(m) {
			return m
		}
		return put("<num>")
	})
	// The allowlist: a word nautilus or its libraries could have written
	// stays; any other is the client's until shown otherwise.
	t = reLetters.ReplaceAllStringFunc(t, func(w string) string {
		l := strings.ToLower(w)
		if keepWords[l] || (len(w) == 1 && w[0] < 0x80) || (vocab[l] && !s.declared[l]) {
			return w
		}
		return put("<word>")
	})
	t = reHeld.ReplaceAllStringFunc(t, func(m string) string {
		n, _ := strconv.Atoi(m[len("") : len(m)-len("")])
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

// keepShapes holds the durations and versions of t back from the rules below.
func keepShapes(t string, put func(string) string) string {
	var b strings.Builder
	last := 0
	for _, at := range reToken.FindAllStringIndex(t, -1) {
		m := t[at[0]:at[1]]
		if (reDuration.MatchString(m) || reShownVersion.MatchString(m)) && !reAfterNumber.MatchString(t[:at[0]]) {
			b.WriteString(t[last:at[0]])
			b.WriteString(put(m))
			last = at[1]
		}
	}
	b.WriteString(t[last:])
	return b.String()
}

// replaceAt is ReplaceAllStringFunc with where each match starts, so repl
// can read past the match's end.
func replaceAt(re *regexp.Regexp, t string, repl func(at int, m string) string) string {
	var b strings.Builder
	last := 0
	for _, loc := range re.FindAllStringIndex(t, -1) {
		b.WriteString(t[last:loc[0]])
		b.WriteString(repl(loc[0], t[loc[0]:loc[1]]))
		last = loc[1]
	}
	b.WriteString(t[last:])
	return b.String()
}

var reHeld = regexp.MustCompile("[0-9]+")
