//go:build !windows

package cli

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

// followSize calls changed each time the window has another size.
func followSize(ctx context.Context, changed func()) {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGWINCH)
	defer signal.Stop(signals)
	for {
		changed() // also for one that came before we listened
		select {
		case <-ctx.Done():
			return
		case <-signals:
		}
	}
}

// controlScreen is needed on Windows only.
func controlScreen() func() { return func() {} }
