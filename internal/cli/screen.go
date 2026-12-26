package cli

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"sync"

	"golang.org/x/term"
)

// safeWriter keeps a machine from controlling this terminal.
type safeWriter struct {
	w  io.Writer
	c2 bool // the last byte was the first half of a control character
}

func (s *safeWriter) Write(p []byte) (int, error) {
	clean := make([]byte, 0, len(p))
	for _, b := range p {
		control := b < 0x20 && b != '\n' && b != '\t' && b != '\r' || b == 0x7f || s.c2 && b < 0xa0
		s.c2 = b == 0xc2
		if control {
			b = '?'
		}
		clean = append(clean, b)
	}
	_, err := s.w.Write(clean)
	return len(p), err
}

func screen(f *os.File, raw bool) io.Writer {
	if raw || !term.IsTerminal(int(f.Fd())) {
		return f
	}
	return &safeWriter{w: f}
}

// prefixWriter puts the name of a machine before each line.
type prefixWriter struct {
	mu     *sync.Mutex // one for all machines, so lines stay whole
	w      io.Writer
	prefix string
	line   []byte
}

func (p *prefixWriter) Write(b []byte) (int, error) {
	p.line = append(p.line, b...)
	for {
		i := bytes.IndexByte(p.line, '\n')
		if i < 0 && len(p.line) < 64<<10 {
			return len(b), nil
		}
		if i < 0 {
			i = len(p.line) - 1
		}
		p.put(p.line[:i+1])
		p.line = p.line[i+1:]
	}
}

func (p *prefixWriter) put(line []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	fmt.Fprintf(p.w, "%s%s\n", p.prefix, bytes.TrimRight(line, "\r\n"))
}

func (p *prefixWriter) flush() {
	if len(p.line) > 0 {
		p.put(p.line)
		p.line = nil
	}
}
