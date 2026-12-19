package importer

import (
	"slices"
	"strings"

	"github.com/joyautomation/nautilus/lang/fbcatalog"
	"github.com/joyautomation/nautilus/lang/st"
)

// addLib puts a file in the project's lib/ and returns its path.
func (im *importer) addLib(name string, src []byte) string {
	path := "lib/" + name
	im.proj.Files[path] = src
	im.libs = nil
	return path
}

// librarySet is the project's library files so far, read once for all the
// rungs the import asks the writer and the compiler about (pulseBack): a
// large project has thousands of such rungs, and its libraries are most of
// the work.
type librarySet struct {
	proj   *Project
	all    []*library
	byName map[string]*library // by each type and block it declares, lower-cased
}

// library is one file of lib/.
type library struct {
	src  string
	uses []string // every name in it, lower-cased
	// text is src as ST for librarySet.compiles alone, or err why it is
	// none, once compiled: a rung kept as Logix text is not in it as what
	// it does (ld.AnalysisSource), so nothing else may read it.
	text     string
	err      error
	compiled bool
}

// librarySet is the set as of now.
func (im *importer) librarySet() *librarySet {
	if im.libs != nil {
		return im.libs
	}
	im.proj.libReads++
	set := &librarySet{proj: im.proj, byName: map[string]*library{}}
	for _, src := range im.libSources() {
		l := &library{src: src, uses: namesIn(fbcatalog.StripComments(src))}
		set.all = append(set.all, l)
		for _, sig := range fbcatalog.ScanSigs(src) {
			set.byName[strings.ToLower(sig.Name)] = l
		}
		if prog, err := st.Parse(src); err == nil { // the types file
			for _, td := range prog.TypeDecls {
				set.byName[strings.ToLower(td.Name)] = l
			}
		}
	}
	im.libs = set
	return set
}

// named is the libraries that names reach, themselves or through another
// library, in the set's order.
func (s *librarySet) named(names []string) []*library {
	in := map[*library]bool{}
	var reach func([]string)
	reach = func(names []string) {
		for _, n := range names {
			if l := s.byName[n]; l != nil && !in[l] {
				in[l] = true
				reach(l.uses)
			}
		}
	}
	reach(names)
	if len(in) == 0 {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(s.all), func(l *library) bool { return !in[l] })
}

// sourcesOf is the libraries' sources.
func sourcesOf(libs []*library) []string {
	var srcs []string
	for _, l := range libs {
		srcs = append(srcs, l.src)
	}
	return srcs
}

// namesIn is every name text has (no member or bit of one), lower-cased,
// each once.
func namesIn(text string) []string {
	var names []string
	for _, m := range identRe.FindAllStringSubmatch(strings.ToLower(text), -1) {
		names = append(names, m[1])
	}
	slices.Sort(names)
	return slices.Compact(names)
}
