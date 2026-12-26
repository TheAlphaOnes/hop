// Package audit writes the log of what agents did on this machine.
package audit

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/TheAlphaOnes/hop/internal/store"
)

type Entry struct {
	Time    time.Time `json:"time"`
	Peer    string    `json:"peer"`
	Op      string    `json:"op"`
	Detail  string    `json:"detail,omitempty"`
	Outcome string    `json:"outcome"`
}

const maxLogText = 4 << 10

func Shorten(s string) string {
	if len(s) <= maxLogText {
		return s
	}
	return strings.ToValidUTF8(s[:maxLogText], "") + fmt.Sprintf(" [... %d bytes, sha256 %x]", len(s), sha256.Sum256([]byte(s)))
}

func LogPath() string { return filepath.Join(store.Home, "log.jsonl") }

func Note(peer, op, detail, outcome string) error {
	b, err := json.Marshal(Entry{time.Now().UTC(), peer, op, Shorten(detail), Shorten(outcome)})
	if err != nil {
		return err
	}
	f, err := os.OpenFile(LogPath(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(b, '\n'))
	return err
}
