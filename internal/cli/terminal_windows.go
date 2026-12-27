package cli

import (
	"context"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// followSize calls changed once a second, because Windows has no signal for it.
func followSize(ctx context.Context, changed func()) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			changed()
		}
	}
}

// controlScreen lets the output of the program control the console, and gives
// what undoes that.
func controlScreen() func() {
	out := windows.Handle(os.Stdout.Fd())
	var before uint32
	if windows.GetConsoleMode(out, &before) != nil {
		return func() {}
	}
	windows.SetConsoleMode(out, before|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING|windows.DISABLE_NEWLINE_AUTO_RETURN)
	return func() { windows.SetConsoleMode(out, before) }
}
