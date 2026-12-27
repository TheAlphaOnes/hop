//go:build linux || darwin

package e2e

import (
	"context"
	"encoding/json"
	"os/exec"
	"runtime"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/TheAlphaOnes/hop/internal/proto"
)

func TestAMachineIsChosenByItself(t *testing.T) {
	r := fullRig(t)
	for _, selector := range []string{"@any", "@" + runtime.GOOS, "@" + runtime.GOOS + "/" + runtime.GOARCH} {
		if out := r.ok(r.agent, "run", selector, "echo hi"); out != "on box\nhi\n" {
			t.Fatal(selector, out)
		}
	}
	// The same machine twice runs the command once.
	if out := r.ok(r.agent, "run", "box,@any", "echo hi"); out != "on box\nhi\n" {
		t.Fatal(out)
	}
	if out := r.ok(r.agent, "start", "@any", "true"); !strings.HasPrefix(out, "on box\n") {
		t.Fatal(out)
	}
	r.fails("chooses no machine", r.agent, "run", "@nothing", "true")
	other := "@darwin"
	if runtime.GOOS == "darwin" {
		other = "@linux"
	}
	r.fails("box is "+runtime.GOOS+"/"+runtime.GOARCH, r.agent, "run", other, "true")
	r.fails("there is no machine", r.agent, "logs", "@any", "0123456789abcdef")

	var i proto.Info
	if err := json.Unmarshal([]byte(r.ok(r.agent, "info", "box", "--json")), &i); err != nil || i.Cores < 1 || i.Busy == nil || *i.Busy < 0 {
		t.Fatal(i, err)
	}

	// The first answer of hop api names the machine, so that a program can go on with it.
	out := r.watch(r.agent, `{"v":1,"op":"start","machine":"@any","keep":60,"command":["true"]}`)
	if f := out.next(); f.Machine != "box" || f.Session == "" {
		t.Fatalf("%+v", f)
	}

	ctx := context.Background()
	s, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, &mcp.CommandTransport{Command: exec.Command(r.bin, "--home", r.agent, "mcp")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, tool := range []string{"run_command", "start_job"} {
		res, err := s.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: map[string]any{"machine": "@any", "command": "true"}})
		if err != nil || res.IsError || !strings.HasPrefix(res.Content[0].(*mcp.TextContent).Text, "on box\n") {
			t.Fatal(tool, err, res.Content)
		}
	}

	r.ok(r.target, "mode", "read-only")
	r.fails("box is read-only", r.agent, "run", "@any", "true")
}
