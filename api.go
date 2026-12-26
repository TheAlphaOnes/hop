package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"slices"
	"time"
)

const leaveTime = time.Second

// serveAPI is the way in for the SDKs: one request, then the frames of the
// protocol. hop keeps the connection, the keys and the positions of input to
// itself, so an SDK is small and has nothing to get wrong.
func serveAPI(ctx context.Context, stdin io.Reader, stdout io.Writer) {
	in, out := bufio.NewReaderSize(stdin, 64<<10), &lines{w: stdout}
	if err := api(ctx, in, out); err != nil {
		out.send(Frame{Error: asProblem(err)})
	}
}

// MachineEntry is a machine in a list.
type MachineEntry struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	Port    int    `json:"port"`
	User    string `json:"user"`
}

func machineList() ([]MachineEntry, error) {
	all, err := loadMachines()
	list := []MachineEntry{}
	for name, m := range all {
		list = append(list, MachineEntry{name, m.Address, m.Port, m.User})
	}
	slices.SortFunc(list, func(a, b MachineEntry) int {
		if a.Name < b.Name {
			return -1
		}
		return 1
	})
	return list, err
}

func api(ctx context.Context, in *bufio.Reader, out *lines) error {
	var req Request
	if err := readJSON(in, &req); err != nil {
		return problem(badRequest, "the first line must be a request: %v", err)
	}
	if req.V != protocolVersion {
		p := problem(wrongVersion, "hop %s does not speak version %d of the protocol", version, req.V)
		p.Supported = []int{protocolVersion}
		return p
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	switch req.Op {
	case "version":
		return ok(out, map[string]any{"version": version, "protocol": []int{protocolVersion}})
	case "machines":
		list, err := machineList()
		if err != nil {
			return err
		}
		return ok(out, map[string]any{"machines": list})
	case "add":
		name, err := addMachine(ctx, req.Code, req.Name)
		if err != nil {
			return err
		}
		return ok(out, map[string]any{"name": name})
	case "remove":
		if err := removeMachine(ctx, req.Machine, false); err != nil {
			return err
		}
		return ok(out, struct{}{})
	case "pair", "unpair":
		return problem(badRequest, "use add and remove")
	}
	t, err := findMachine(req.Machine)
	if err != nil {
		return err
	}
	if req.Op != "start" && req.Op != "attach" {
		go func() { io.Copy(io.Discard, in); cancel() }() // the program is gone
		answer, err := ask(ctx, t, req, func(f Frame) error { return out.send(f) })
		if err != nil {
			return err
		}
		return out.send(Frame{OK: answer})
	}

	r := newRemote(t, req, func(f Frame) error { return out.send(f) })
	wrong := make(chan error, 1)
	go func() {
		defer cancel()
		for {
			line, err := readLine(in)
			if err != nil {
				// The program left. The session stays as long as it may, and gets
				// what the program wrote before.
				r.drain(leaveTime)
				return
			}
			var f InputFrame
			if json.Unmarshal(line, &f) != nil {
				wrong <- problem(badRequest, "not understood")
				return
			}
			if f.Signal != "" {
				r.signal(f.Signal)
			}
			if len(f.In) > 0 {
				if _, err := r.Write(f.In); err != nil {
					io.Copy(io.Discard, in)
					return
				}
			}
			if f.EOF {
				r.closeInput()
			}
		}
	}()
	end, err := r.run(ctx)
	if err != nil {
		select {
		case err = <-wrong:
		default:
		}
		return err
	}
	return out.send(Frame{End: &end, Pos: r.pos})
}
