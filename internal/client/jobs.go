package client

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/TheAlphaOnes/hop/internal/proto"
)

const DefaultTimeout = 10 * time.Minute

const Forever = 365 * 24 * 3600 // the machine shortens it to what it allows

// StartJob returns when the machine has started the command.
func StartJob(ctx context.Context, machine string, req proto.Request) (string, error) {
	t, err := FindMachine(machine)
	if err != nil {
		return "", err
	}
	req.Op, req.Keep = "start", Forever
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	errStarted := errors.New("started")
	r := NewRemote(t, req, func(proto.Frame) error { return errStarted })
	if end, err := r.Run(ctx); err != nil && !errors.Is(err, errStarted) {
		return "", err
	} else if err == nil && end.Reason == proto.EndFailed {
		return "", errors.New(end.String())
	}
	return r.Session, nil
}

func ListSessions(ctx context.Context, machine string) ([]proto.Record, error) {
	var answer struct{ Sessions []proto.Record }
	err := AskMachine(ctx, machine, proto.Request{Op: "sessions"}, &answer)
	return answer.Sessions, err
}

func SessionLogs(ctx context.Context, machine string, req proto.Request, show func(proto.Frame) error) (proto.Record, int64, error) {
	var answer struct {
		Session proto.Record
		Pos     int64
	}
	t, err := FindMachine(machine)
	if err != nil {
		return answer.Session, 0, err
	}
	req.Op = "logs"
	b, err := Ask(ctx, t, req, show)
	if err == nil {
		err = json.Unmarshal(b, &answer)
	}
	return answer.Session, answer.Pos, err
}
