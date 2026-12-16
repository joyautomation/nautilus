package project

import (
	"fmt"
	"io/fs"
	"strings"
	"unicode/utf8"
)

// DocsConfig is the manifest's docs: key: the header and introduction
// `naut docs` puts on the generated documents (docs/design/docs.md). Every
// field is optional. The shared values apply to all three documents; io:,
// spec: and fat: set a document's own number, revision, date, title and
// introduction, which win over the shared ones. Values are pointers so an
// empty one (company: "") is told from an absent one and refused.
type DocsConfig struct {
	Company   *string `yaml:"company"`
	Customer  *string `yaml:"customer"`
	DocFields `yaml:",inline"`
	IO        *DocFields `yaml:"io"`
	Spec      *DocFields `yaml:"spec"`
	FAT       *DocFields `yaml:"fat"`
}

// DocFields are the values a single document can carry itself.
type DocFields struct {
	Number   *string `yaml:"number"`
	Revision *string `yaml:"revision"`
	Date     *string `yaml:"date"`
	Title    *string `yaml:"title"`
	// Intro names a Markdown file in the project.
	Intro *string `yaml:"intro"`
}

// DocMeta is one document's resolved header and introduction.
type DocMeta struct {
	Company, Customer, Number, Revision, Date, Title string
	// IntroFile is the introduction's path in the project, "" for none;
	// Intro is its text.
	IntroFile, Intro string
}

// DocsIntroRule is the check rule that warns of what the printable page
// cannot render in an introduction; check.disable takes it.
const DocsIntroRule = "docs/intro-not-rendered"

// DocsIntroDisabled: check.disable lists DocsIntroRule.
func (c *CheckConfig) DocsIntroDisabled() bool {
	if c == nil {
		return false
	}
	for _, id := range c.Disable {
		if strings.TrimSpace(id) == DocsIntroRule {
			return true
		}
	}
	return false
}

// maxIntro bounds an introduction file: it is read whole into a document.
const maxIntro = 256 << 10

var docKinds = map[string]string{"io": "-IO", "spec": "-FS", "fat": "-FAT"}

func (f *DocFields) list() []struct {
	name string
	v    *string
} {
	return []struct {
		name string
		v    *string
	}{{"number", f.Number}, {"revision", f.Revision}, {"date", f.Date}, {"title", f.Title}, {"intro", f.Intro}}
}

// validateDocs refuses an empty value, and an introduction that is outside
// the project, missing, a link, empty or too large. It runs as the manifest
// is read, so naut check, naut docs and every other reader say the same.
func validateDocs(fsys fs.FS, c *DocsConfig) error {
	if c == nil {
		return nil
	}
	for _, s := range []struct {
		name string
		v    *string
	}{{"company", c.Company}, {"customer", c.Customer}} {
		if s.v != nil && strings.TrimSpace(*s.v) == "" {
			return fmt.Errorf("docs.%s: is empty; give it a value or drop the key", s.name)
		}
	}
	check := func(prefix string, f *DocFields) error {
		for _, kv := range f.list() {
			if kv.v == nil {
				continue
			}
			if strings.TrimSpace(*kv.v) == "" {
				if kv.name == "intro" {
					return fmt.Errorf("%s.intro: is empty; name a Markdown file in the project or drop the key", prefix)
				}
				return fmt.Errorf("%s.%s: is empty; give it a value or drop the key", prefix, kv.name)
			}
		}
		if f.Intro != nil {
			if _, err := readIntro(fsys, *f.Intro); err != nil {
				return fmt.Errorf("%s.intro: %w", prefix, err)
			}
		}
		return nil
	}
	if err := check("docs", &c.DocFields); err != nil {
		return err
	}
	for _, d := range []struct {
		name string
		f    *DocFields
	}{{"io", c.IO}, {"spec", c.Spec}, {"fat", c.FAT}} {
		if d.f != nil {
			if err := check("docs."+d.name, d.f); err != nil {
				return err
			}
		}
	}
	return nil
}

// readIntro returns the cleaned path and text of an introduction file.
func readIntro(fsys fs.FS, name string) (string, error) {
	p, err := projectPath(strings.TrimSpace(name))
	if err != nil {
		return "", err
	}
	info, err := fs.Stat(fsys, p)
	if err != nil {
		return "", fmt.Errorf("%s: file not found in the project", p)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s: is not a file", p)
	}
	if introViaSymlink(fsys, p) {
		return "", fmt.Errorf("%s: is, or sits under, a symbolic link; the introduction must be a file inside the project", p)
	}
	if info.Size() > maxIntro {
		return "", fmt.Errorf("%s: is larger than %d KB", p, maxIntro>>10)
	}
	raw, err := fs.ReadFile(fsys, p)
	if err != nil {
		return "", err
	}
	if !utf8.Valid(raw) {
		return "", fmt.Errorf("%s: is not UTF-8 text", p)
	}
	if strings.TrimSpace(string(raw)) == "" {
		return "", fmt.Errorf("%s: is empty", p)
	}
	return p, nil
}

// Meta resolves the header and introduction of one document: "io",
// "spec" or "fat". A project with no docs: gets the zero DocMeta. A number
// shared by all three gets the document's suffix (-IO, -FS, -FAT); a number
// set for the document is printed as written.
func (c *DocsConfig) Meta(fsys fs.FS, doc string) (DocMeta, error) {
	var out DocMeta
	if c == nil {
		return out, nil
	}
	val := func(p *string) string {
		if p == nil {
			return ""
		}
		return strings.TrimSpace(*p)
	}
	own := map[string]*DocFields{"io": c.IO, "spec": c.Spec, "fat": c.FAT}[doc]
	out.Company, out.Customer = val(c.Company), val(c.Customer)
	pick := func(shared, specific *string) string {
		if v := val(specific); v != "" {
			return v
		}
		return val(shared)
	}
	var sp = func(f func(*DocFields) *string) *string {
		if own == nil {
			return nil
		}
		return f(own)
	}
	out.Revision = pick(c.Revision, sp(func(f *DocFields) *string { return f.Revision }))
	out.Date = pick(c.Date, sp(func(f *DocFields) *string { return f.Date }))
	out.Title = pick(c.Title, sp(func(f *DocFields) *string { return f.Title }))
	if v := sp(func(f *DocFields) *string { return f.Number }); val(v) != "" {
		out.Number = val(v)
	} else if n := val(c.Number); n != "" {
		out.Number = n + docKinds[doc]
	}
	if name := pick(c.Intro, sp(func(f *DocFields) *string { return f.Intro })); name != "" {
		p, err := readIntro(fsys, name)
		if err != nil {
			return out, fmt.Errorf("docs.intro: %w", err)
		}
		raw, err := fs.ReadFile(fsys, p)
		if err != nil {
			return out, err
		}
		out.IntroFile, out.Intro = p, strings.TrimPrefix(string(raw), "\uFEFF")
	}
	return out, nil
}
