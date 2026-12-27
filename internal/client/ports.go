package client

import (
	"context"

	"github.com/TheAlphaOnes/hop/internal/proto"
)

// ListPorts gives the TCP ports on which programs of a machine listen.
func ListPorts(ctx context.Context, machine string) ([]proto.Port, error) {
	var answer struct{ Ports []proto.Port }
	err := AskMachine(ctx, machine, proto.Request{Op: "ports"}, &answer)
	if err != nil {
		// A machine with an older hop does not know the request.
		if p := proto.AsProblem(err); p.Code == proto.BadRequest && p.Message == "unknown request" {
			return nil, tooOld(machine)
		}
		return nil, err
	}
	for i := range answer.Ports {
		p := &answer.Ports[i]
		p.Address, p.Program = proto.Printable(p.Address), proto.Printable(p.Program)
	}
	return answer.Ports, nil
}

func tooOld(machine string) error {
	return proto.NewProblem(proto.Unavailable, "hop on %s is too old for this; update it with `hop update %s`", machine, machine)
}
