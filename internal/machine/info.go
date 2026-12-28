//go:build linux || darwin

package machine

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/TheAlphaOnes/hop/internal/procs"
	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/sandbox"
	"github.com/TheAlphaOnes/hop/internal/session"
)

func (c *visit) info(req proto.Request) error {
	host, _ := os.Hostname()
	i := proto.Info{Name: host, System: runtime.GOOS, Arch: runtime.GOARCH, Hop: proto.Hop, Can: c.can(),
		Mode: c.grant.Mode, Network: c.grant.Network, Folder: c.state.Workspace, Read: c.grant.Read, Hosts: c.grant.Hosts, Logins: c.grant.Logins}
	if err := sandbox.Ready(); err != nil {
		i.Sandbox = err.Error()
	}
	mine, err := session.All(c.peer)
	if err != nil {
		return err
	}
	for _, r := range mine {
		if r.Lives() {
			i.Sessions++
		}
	}
	i.Limits.Sessions, i.Limits.Seconds, i.Limits.Output = c.grant.Limits.Sessions, int(c.grant.Limits.MaxTime().Seconds()), c.grant.Limits.MaxOutput()
	i.Cores = runtime.NumCPU()
	now := procs.Now()
	if _, known := procs.Load(); known {
		i.Busy = &now.Busy
	}
	i.Memory, i.Free, i.Overload = now.Memory, now.Free, now.Overloaded("")
	i.Limits.Memory, i.Limits.Processes = c.grant.Limits.MaxMemory(now.Memory), c.grant.Limits.Processes
	if req.Quick {
		return proto.SendOK(c.out, i)
	}
	// Names of programs only. Their arguments can hold secrets.
	top, disk := "ps -Ao pid,pcpu,pmem,comm -r | head -11", `df -h / "$1" | awk '!seen[$0]++'`
	if runtime.GOOS == "android" {
		disk = `df -h "$1"` // the system has a small one of its own, which is always full
	}
	if runtime.GOOS != "darwin" {
		top = "free -h; echo; ps -eo pid,pcpu,pmem,comm --sort=-pcpu | head -11"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "uptime; echo; "+disk+"; echo; "+top, "sh", c.state.Workspace)
	cmd.Env = append(os.Environ(), "PATH="+sandbox.SystemPath())
	cmd.WaitDelay = time.Second
	load, _ := cmd.CombinedOutput()
	i.Load = strings.TrimSpace(strings.ToValidUTF8(string(load), "?"))
	return proto.SendOK(c.out, i)
}
