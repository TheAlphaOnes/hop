package proto

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
)

func SendOK(out *Lines, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return out.Send(Frame{OK: b})
}

// Lines writes one JSON object per line. Many goroutines may use it.
type Lines struct {
	mu sync.Mutex
	W  io.Writer
}

var ErrLongLine = errors.New("line is too long")

// ReadLine never keeps more than maxLine in memory.
func ReadLine(r *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		part, err := r.ReadSlice('\n')
		if len(line)+len(part) > maxLine {
			return nil, ErrLongLine
		}
		line = append(line, part...)
		if err == nil {
			return line, nil
		}
		if err != bufio.ErrBufferFull {
			return nil, err
		}
	}
}

func ReadJSON(r *bufio.Reader, v any) error {
	line, err := ReadLine(r)
	if err != nil {
		return err
	}
	return json.Unmarshal(line, v)
}

// Printable takes away what could control a terminal. Machines choose the text
// of their errors, and agents choose names and commands.
func Printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r < 0x20 || (r >= 0x7f && r < 0xa0) || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) {
			return '\uFFFD'
		}
		return r
	}, s)
}
