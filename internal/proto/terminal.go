package proto

import "regexp"

// Size of a terminal, in characters.
type Size struct {
	Cols int `json:"cols"`
	Rows int `json:"rows"`
}

func (s Size) Valid() bool { return s.Cols >= 1 && s.Cols <= 1000 && s.Rows >= 1 && s.Rows <= 1000 }

// Terminal asks for a session with a terminal of its own.
type Terminal struct {
	Size
	Name string `json:"name"` // such as xterm-256color, for TERM
}

var TermRe = regexp.MustCompile(`^[A-Za-z0-9._+-]{1,64}$`)
