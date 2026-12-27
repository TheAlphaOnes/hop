//go:build linux || darwin

package session

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"os"

	"github.com/TheAlphaOnes/hop/internal/proto"
)

// SendOutput sends the saved output from a position on, and at most about max
// bytes if max is not 0. It gives the position behind the last piece.
func SendOutput(id string, from, max int64, send func(any) error) (int64, error) {
	f, err := os.Open(outputPath(id))
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil // it never started
	}
	if err != nil {
		return from, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return from, err
	}
	for pos := from; ; {
		if pos >= st.Size() || max > 0 && pos-from >= max {
			return pos, nil
		}
		fr, err := readOutput(f, pos, st.Size())
		if errors.Is(err, errPartial) {
			return pos, nil // the keeper is writing it right now
		}
		if err != nil {
			return pos, err
		}
		if err := send(fr); err != nil {
			return pos, err
		}
		pos = fr.Pos
	}
}

// LastOutput gives the position from which about the last n bytes begin.
func LastOutput(id string, n int64) (int64, error) {
	f, err := os.Open(outputPath(id))
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil // it never started
	}
	if err != nil {
		return 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return 0, err
	}
	// From the beginning, because only a piece says where the next one is.
	pos, all := int64(0), bufio.NewReader(io.NewSectionReader(f, 0, st.Size()))
	for st.Size()-pos > n {
		var h [pieceHead]byte
		if _, err := io.ReadFull(all, h[:]); err != nil {
			break
		}
		length := int(binary.BigEndian.Uint32(h[1:]))
		if _, err := all.Discard(length); err != nil {
			break
		}
		pos += pieceHead + int64(length)
	}
	return pos, nil
}

// Output is saved in pieces: one byte for the kind, four for the length, and
// the data. A position is the place of a piece in the file.
const pieceHead = 5

func writeOutput(f io.WriterAt, pos int64, kind byte, data []byte) (int64, error) {
	b := make([]byte, pieceHead, pieceHead+len(data))
	b[0] = kind
	binary.BigEndian.PutUint32(b[1:], uint32(len(data)))
	n, err := f.WriteAt(append(b, data...), pos)
	return pos + int64(n), err
}

var errPartial = errors.New("only half of this piece is there")

func readOutput(f io.ReaderAt, pos, size int64) (proto.Frame, error) {
	var h [pieceHead]byte
	bad := proto.NewProblem(proto.BadRequest, "%d is not a position in the output", pos)
	if pos < 0 || pos > size {
		return proto.Frame{}, bad
	}
	if pos+pieceHead > size {
		return proto.Frame{}, errPartial
	}
	if _, err := f.ReadAt(h[:], pos); err != nil {
		return proto.Frame{}, err
	}
	n := int64(binary.BigEndian.Uint32(h[1:]))
	if n > proto.ChunkSize || h[0] != 'o' && h[0] != 'e' {
		return proto.Frame{}, bad
	}
	if pos+pieceHead+n > size {
		return proto.Frame{}, errPartial
	}
	data := make([]byte, n)
	if _, err := f.ReadAt(data, pos+pieceHead); err != nil {
		return proto.Frame{}, err
	}
	fr := proto.Frame{Pos: pos + pieceHead + n}
	if h[0] == 'o' {
		fr.Out = data
	} else {
		fr.Err = data
	}
	return fr, nil
}
