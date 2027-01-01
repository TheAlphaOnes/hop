package client

import (
	"context"
	"errors"
)

// On Windows each hop connects by itself, as it does with ssh.
func viaHold(context.Context, Target, string) (wired, bool, error) { return nil, false, errNoHold }

func Hold(ctx context.Context, name, address, path string) error {
	return errors.New("there is no hop hold on Windows")
}
