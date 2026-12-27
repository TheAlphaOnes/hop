package procs

import (
	"context"
	"errors"
	"os/exec"
	"time"

	"github.com/TheAlphaOnes/hop/internal/proto"
)

// Listening gives the TCP ports on which programs wait. macOS has no small way to
// find them without cgo, so lsof does. It shows those of this user only.
func Listening() ([]proto.Port, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/sbin/lsof", "-w", "-nP", "-iTCP", "-sTCP:LISTEN", "-F", "pctn")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	var exit *exec.ExitError // lsof says 1 when there is nothing to show
	if err != nil && len(out) == 0 && !(errors.As(err, &exit) && exit.ExitCode() == 1) {
		return nil, proto.NewProblem(proto.Unavailable, "can't find the ports that listen: %v", err)
	}
	return onePerPort(parseLsof(string(out))), nil
}
