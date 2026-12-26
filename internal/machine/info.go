package machine

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/sandbox"
	"github.com/TheAlphaOnes/hop/internal/session"
)

func (c *visit) info(proto.Request) error {
	host, _ := os.Hostname()
	i := proto.Info{Name: host, System: runtime.GOOS, Arch: runtime.GOARCH, Hop: proto.Hop,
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
	i.Limits.Sessions, i.Limits.Seconds, i.Limits.Output = c.grant.Limits.MaxSessions(), int(c.grant.Limits.MaxTime().Seconds()), c.grant.Limits.MaxOutput()
	// Names of programs only. Their arguments can hold secrets.
	top := "ps -Ao pid,pcpu,pmem,comm -r | head -11"
	if runtime.GOOS == "linux" {
		top = "free -h; echo; ps -eo pid,pcpu,pmem,comm --sort=-pcpu | head -11"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "uptime; echo; df -h /; echo; "+top)
	cmd.Env = append(os.Environ(), "PATH="+sandbox.CleanPath)
	cmd.WaitDelay = time.Second
	load, _ := cmd.CombinedOutput()
	i.Load = strings.TrimSpace(strings.ToValidUTF8(string(load), "?"))
	return proto.SendOK(c.out, i)
}
