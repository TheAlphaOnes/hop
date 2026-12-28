//go:build linux || darwin

package session

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/store"
)

// A job that is to start again after a restart of the machine has its request beside
// it, until it ends by itself. It is the request and not the rights, which can change.
const againFile = "again.json"

func againPath(id string) string { return filepath.Join(store.SessionPath(id), againFile) }

// SaveRequest is for right after Make. Only the user can read it: it can have variables.
func SaveRequest(id string, req proto.Request) error {
	b, err := json.Marshal(req)
	if err != nil {
		return err
	}
	return store.WriteAtomic(againPath(id), b, 0o600)
}

// SavedRequest says whether this one is to start again, and with what.
func SavedRequest(id string) (req proto.Request, ok bool) {
	b, err := os.ReadFile(againPath(id))
	return req, err == nil && json.Unmarshal(b, &req) == nil
}

// Settle notes what became of a job that was lost, so that nothing starts it once more.
// The caller holds the state lock.
func Settle(id, message string) error {
	r, err := Load(id)
	if err != nil {
		return err
	}
	r.State, r.End = proto.StateEnded, &proto.End{Reason: proto.EndLost, Code: -1, Message: message}
	if err := saveRecord(r); err != nil {
		return err
	}
	return ForgetRequest(id)
}

func ForgetRequest(id string) error { return os.Remove(againPath(id)) }
