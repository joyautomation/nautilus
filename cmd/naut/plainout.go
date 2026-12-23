package main

import (
	"bytes"
	"io"
	"log"
	"os"
	"unicode"
	"unicode/utf8"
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
	log.SetOutput(os.Stderr) // it has the old one since before main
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
