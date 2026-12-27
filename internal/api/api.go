// Package api is the way in for the SDKs: one request in JSON lines.
package api

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"time"

	"github.com/TheAlphaOnes/hop/internal/client"
	"github.com/TheAlphaOnes/hop/internal/proto"
)

const leaveTime = time.Second

// Serve is the way in for the SDKs: one request, then the frames of the
// protocol. hop keeps the connection, the keys and the positions of input to
// itself, so an SDK is small and has nothing to get wrong.
func Serve(ctx context.Context, stdin io.Reader, stdout io.Writer) {
	in, out := bufio.NewReaderSize(stdin, 64<<10), &proto.Lines{W: stdout}
	if err := api(ctx, in, out); err != nil {
		out.Send(proto.Frame{Error: proto.AsProblem(err)})
	}
}

func api(ctx context.Context, in *bufio.Reader, out *proto.Lines) error {
	var req proto.Request
	if err := proto.ReadJSON(in, &req); err != nil {
		return proto.NewProblem(proto.BadRequest, "the first line must be a request: %v", err)
	}
	if req.V != proto.Version {
		p := proto.NewProblem(proto.WrongVersion, "hop %s does not speak version %d of the protocol", proto.Hop, req.V)
		p.Supported = []int{proto.Version}
		return p
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	switch req.Op {
	case "version":
		return proto.SendOK(out, map[string]any{"version": proto.Hop, "protocol": []int{proto.Version}})
	case "machines":
		list, err := client.MachineList()
		if err != nil {
			return err
		}
		return proto.SendOK(out, map[string]any{"machines": list})
	case "add":
		name, err := client.AddMachine(ctx, req.Code, req.Name)
		if err != nil {
			return err
		}
		return proto.SendOK(out, map[string]any{"name": name})
	case "remove":
		if err := client.RemoveMachine(ctx, req.Machine, false); err != nil {
			return err
		}
		return proto.SendOK(out, struct{}{})
	case "watch":
		return watch(ctx, cancel, req, in, out)
	case "pair", "unpair":
		return proto.NewProblem(proto.BadRequest, "use add and remove")
	}
	chosen := "" // the machine, when a selector asked for one
	if req.Op == "start" && client.IsSelector(req.Machine) {
		name, err := client.Pick(ctx, req.Machine)
		if err != nil {
			return err
		}
		req.Machine, chosen = name, name
	}
	t, err := client.FindMachine(req.Machine)
	if err != nil {
		return err
	}
	if req.Op != "start" && req.Op != "attach" {
		go func() { io.Copy(io.Discard, in); cancel() }() // the program is gone
		answer, err := client.Ask(ctx, t, req, func(f proto.Frame) error { return out.Send(ours(f)) })
		if err != nil {
			return err
		}
		return out.Send(proto.Frame{OK: answer})
	}

	r := client.NewRemote(t, req, func(f proto.Frame) error {
		if f = ours(f); f.Session != "" {
			f.Machine = chosen
		}
		return out.Send(f)
	})
	wrong := make(chan error, 1)
	go func() {
		defer cancel()
		for {
			line, err := proto.ReadLine(in)
			if err != nil {
				// The program left. The session stays as long as it may, and gets
				// what the program wrote before.
				r.Drain(leaveTime)
				return
			}
			var f proto.InputFrame
			if json.Unmarshal(line, &f) != nil {
				wrong <- proto.NewProblem(proto.BadRequest, "not understood")
				return
			}
			if f.Signal != "" {
				r.Signal(f.Signal)
			}
			if f.Size != nil {
				r.Resize(*f.Size)
			}
			if len(f.In) > 0 {
				if _, err := r.Write(f.In); err != nil {
					io.Copy(io.Discard, in)
					return
				}
			}
			if f.EOF {
				r.CloseInput()
			}
		}
	}()
	end, err := r.Run(ctx)
	if err != nil {
		select {
		case err = <-wrong:
		default:
		}
		if chosen != "" { // such as an approval, which is only for that machine
			p := proto.AsProblem(err)
			p.Message = "on " + chosen + ": " + p.Message
			return p
		}
		return err
	}
	return out.Send(proto.Frame{End: &end, Pos: r.Pos})
}

// ours takes away what only hop may say, because a machine may lie.
func ours(f proto.Frame) proto.Frame {
	f.Machine, f.Event = "", nil
	return f
}

// watch goes on until the program closes its input, or nothing is left to watch.
func watch(ctx context.Context, cancel context.CancelFunc, req proto.Request, in io.Reader, out *proto.Lines) error {
	machines := req.Machines
	if req.Machine != "" {
		machines = append(machines, req.Machine)
	}
	go func() { io.Copy(io.Discard, in); cancel() }() // the program is gone
	err := client.Watch(ctx, machines, func(n client.News) error { return out.Send(n) })
	if ctx.Err() != nil {
		return proto.SendOK(out, struct{}{})
	}
	return err
}
