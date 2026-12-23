package main

import (
	"bytes"
	"fmt"
	"io"
	"log"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/joyautomation/nautilus/internal/project"
)

// In sim-only the names in a project are somebody else's text, and naut prints
// them: a driver's in the list of what is replaced, the project's own in the
// banner. A control character in one is an instruction to the terminal (hide
// the rest of the line, fill the clipboard), so none reaches it.

// plainText hands text on without its control characters (C0, DEL and C1, as
// characters: a byte of another one stays), but for the line end and the tab.
// What is not UTF-8 becomes U+FFFD: alone, such a byte can be a C1.
type plainText struct {
	w    io.Writer
	rest []byte // the start of a character whose end is not written yet
}

func (p *plainText) Write(b []byte) (int, error) {
	in := append(p.rest, b...)
	out := make([]byte, 0, len(in))
	for utf8.FullRune(in) {
		r, n := utf8.DecodeRune(in)
		if r == '\n' || r == '\t' || !unicode.IsControl(r) {
			out = utf8.AppendRune(out, r)
		}
		in = in[n:]
	}
	p.rest = bytes.Clone(in)
	if _, err := p.w.Write(out); err != nil {
		return 0, err
	}
	return len(b), nil
}

// The filter cannot tell a line end of the project's from one of naut's. So
// where naut prints, what it prints of the project is escaped as strconv.Quote
// does it, and nothing in the project makes a line of its own. These are
// fmt's own outside sim-only.

func fprintln(w io.Writer, a ...any) { fmt.Fprintln(w, simArgs(a)...) }

func fprintf(w io.Writer, format string, a ...any) { fmt.Fprintf(w, format, simArgs(a)...) }

func simArgs(a []any) []any {
	if !project.SimOnly() {
		return a
	}
	a = slices.Clone(a)
	for i, v := range a {
		switch v := v.(type) {
		case error, fmt.Stringer:
			a[i] = escaped(fmt.Sprint(v))
		default:
			if k := reflect.ValueOf(v).Kind(); k >= reflect.Array { // not a number: a string, a list
				a[i] = escaped(fmt.Sprint(v))
			}
		}
	}
	return a
}

// inSim is s as one line in sim-only, and s outside it.
func inSim(s string) string {
	if !project.SimOnly() {
		return s
	}
	return escaped(s)
}

// quotedInSim is s in quotes in sim-only, and s outside it.
func quotedInSim(s string) string {
	if !project.SimOnly() {
		return s
	}
	return strconv.Quote(s)
}

// escaped is s with what does not print escaped as strconv.Quote escapes it:
// control characters, line ends, marks that turn the text around, bytes that
// are not UTF-8. Quotes and backslashes stay.
func escaped(s string) string {
	var b strings.Builder
	for len(s) > 0 {
		r, n := utf8.DecodeRuneInString(s)
		if strconv.IsPrint(r) && (r != utf8.RuneError || n > 1) {
			b.WriteString(s[:n])
		} else {
			q := strconv.Quote(s[:n])
			b.WriteString(q[1 : len(q)-1])
		}
		s = s[n:]
	}
	return b.String()
}

// plainLog is where the log package writes in sim-only, one record at a time.
type plainLog struct{}

func (plainLog) Write(b []byte) (int, error) {
	_, err := os.Stderr.WriteString(escaped(strings.TrimSuffix(string(b), "\n")) + "\n")
	return len(b), err
}

// plainJSON hands JSON on with what does not print as \u escapes, which a
// reader turns back into the same text. encoding/json escapes only C0.
type plainJSON struct{ w io.Writer }

func (p plainJSON) Write(b []byte) (int, error) {
	out := make([]byte, 0, len(b))
	for _, r := range string(b) {
		if r == '\n' || strconv.IsPrint(r) {
			out = utf8.AppendRune(out, r)
			continue
		}
		for _, u := range utf16.AppendRune(nil, r) {
			out = fmt.Appendf(out, `\u%04x`, u)
		}
	}
	_, err := p.w.Write(out)
	return len(b), err
}

// plainStream is one of naut's two streams while plainOutput is on.
type plainStream struct {
	real, pipe *os.File // where it goes, and what stands in for it
	ack, done  chan struct{}
}

var plainStreams []*plainStream

// plainOutput puts a plainText before the standard output and the standard
// error of this process, for good. end hands on what is still on its way;
// what is written after it is lost, and never goes around the filter.
func plainOutput() (end func(), err error) {
	for _, f := range []**os.File{&os.Stdout, &os.Stderr} {
		r, w, err := os.Pipe()
		if err != nil {
			return nil, err
		}
		s := &plainStream{real: *f, pipe: w, ack: make(chan struct{}, 1), done: make(chan struct{})}
		plainStreams = append(plainStreams, s)
		*f = w
		go s.copy(r)
	}
	log.SetOutput(plainLog{}) // it has the old stderr since before main
	return func() {
		for _, s := range plainStreams {
			s.pipe.Close()
			<-s.done
		}
	}, nil
}

func (s *plainStream) copy(from *os.File) {
	defer close(s.done)
	to, buf := &plainText{w: s.real}, make([]byte, 32<<10)
	for {
		n, err := from.Read(buf)
		if n > 0 {
			_, _ = to.Write(buf[:n]) // a reader that is gone must not stop the writers
		}
		if bytes.IndexByte(buf[:n], 0) >= 0 {
			select {
			case s.ack <- struct{}{}:
			default:
			}
		}
		if err != nil {
			return
		}
	}
}

// flushPlain waits until what is written so far is handed on, so that the two
// streams keep their order where it counts. The NUL it writes is dropped.
func flushPlain() {
	for _, s := range plainStreams {
		select {
		case <-s.ack: // from a NUL of somebody else's
		default:
		}
		if _, err := s.pipe.Write([]byte{0}); err == nil {
			<-s.ack
		}
	}
}

// realStream is the stream f stands in for, or f.
func realStream(f *os.File) *os.File {
	for _, s := range plainStreams {
		if s.pipe == f {
			return s.real
		}
	}
	return f
}
