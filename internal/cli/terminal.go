package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/TheAlphaOnes/hop/internal/client"
	"github.com/TheAlphaOnes/hop/internal/proto"
)

// attachTail is enough to draw the screen again, and not days of output.
const attachTail = 64 << 10

func terminalCommand() *cobra.Command {
	var dir, attach string
	c := &cobra.Command{Use: "terminal <machine> [-- <program> [arguments]]", Short: "A real terminal on a machine, for vim, top, sudo and all the rest", Args: cobra.MinimumNArgs(1),
		Long: "A real terminal on a machine: your shell there, or one program. All keys go to it, also ctrl+c.\n" +
			"End it as usual, such as with exit. To leave and keep it running, press enter and then ~. as in ssh.",
		Example: "  hop terminal box\n  hop terminal box -- claude\n  hop terminal --attach <job> box",
		RunE: func(cmd *cobra.Command, args []string) error {
			if !inTerminal() {
				return errors.New("hop terminal needs a terminal here; for scripts and harnesses use `hop run` or `hop exec`")
			}
			command := args[1:]
			if len(command) > 0 && command[0] == "--" {
				command = command[1:]
			}
			req := proto.Request{Op: "start", Command: command, Dir: dir, Terminal: terminalHere(), Keep: int(client.KeepLost.Seconds())}
			if attach != "" {
				if len(command) > 0 || dir != "" {
					return errors.New("--attach goes back to a terminal that runs, so it takes no program and no --dir")
				}
				req = proto.Request{Op: "attach", Session: attach, Tail: attachTail, Terminal: req.Terminal}
			}
			name := args[0]
			if attach == "" { // a selector is only for what starts
				var err error
				if name, err = chosenName(cmd.Context(), name); err != nil {
					return err
				}
			}
			t, err := client.FindMachine(name)
			if err != nil {
				return err
			}
			return interact(t, req)
		}}
	c.Flags().SetInterspersed(false)
	c.Flags().StringVar(&dir, "dir", "", "folder in the shared folder to start in")
	c.Flags().StringVar(&attach, "attach", "", "go back to a terminal that runs, by its job from `hop jobs`")
	return c
}

// terminalHere describes the terminal of this computer, or a usual one.
func terminalHere() *proto.Terminal {
	t := &proto.Terminal{Size: sizeHere(), Name: os.Getenv("TERM")}
	if !proto.TermRe.MatchString(t.Name) {
		t.Name = "xterm-256color"
	}
	return t
}

func sizeHere() proto.Size {
	cols, rows, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil || cols < 1 || rows < 1 {
		return proto.Size{Cols: 80, Rows: 24}
	}
	return proto.Size{Cols: min(cols, 1000), Rows: min(rows, 1000)}
}

// restoreScreen undoes what a program that was cut off may have left: the other
// screen, a hidden cursor, colors, the mouse and bracketed paste.
const restoreScreen = "\x1b[?1047l\x1b[?25h\x1b[0m\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l\x1b[?2004l"

// interact makes this terminal the one of the session, until it ends or the
// user leaves it.
func interact(t client.Target, req proto.Request) error {
	left, end, job, err := connectTerminal(t, req)
	switch {
	case left:
		if job != "" {
			fmt.Fprintf(os.Stderr, "hop: it goes on. Come back with: hop terminal --attach %s %s\n", job, t.Name)
		}
		return nil
	case errors.Is(err, context.Canceled): // this terminal was closed
		return exitCode(130)
	case err != nil:
		return err
	}
	return ended(end)
}

// connectTerminal has the terminal in raw mode, and gives it back as it was
// however it ends.
func connectTerminal(t client.Target, req proto.Request) (left bool, end proto.End, job string, err error) {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	ctx, leave := context.WithCancelCause(ctx)
	defer leave(nil)
	before, err := term.MakeRaw(int(os.Stdin.Fd()))
	if err != nil {
		return false, end, "", err
	}
	defer term.Restore(int(os.Stdin.Fd()), before)
	defer controlScreen()()

	r := client.NewRemote(t, req, func(f proto.Frame) error {
		switch f.Link {
		case "lost":
			fmt.Printf("\r\nhop: the connection to %s was lost; waiting for it. To leave, press enter and ~.\r\n", t.Name)
		case "back":
			fmt.Print("\r\nhop: connected again\r\n")
		}
		_, err := os.Stdout.Write(f.Out)
		return err
	})
	errLeft := errors.New("left")
	go func() {
		keys, buf := newEscape(), make([]byte, proto.ChunkSize)
		for {
			n, err := os.Stdin.Read(buf)
			send, quit := keys.take(buf[:n])
			if _, gone := r.Write(send); gone != nil {
				return
			}
			if quit {
				r.Drain(time.Second)
				leave(errLeft)
				return
			}
			if errors.Is(err, io.EOF) {
				r.CloseInput()
			}
			if err != nil {
				return
			}
		}
	}()
	go followSize(ctx, func() { r.Resize(sizeHere()) })

	end, err = r.Run(ctx)
	fmt.Print(restoreScreen + "\r\n")
	return context.Cause(ctx) == errLeft, end, r.Session, err
}

// escape finds Enter ~. in what is typed, as ssh has it. ~~ is one ~.
type escape struct {
	lineStart bool
	tilde     bool // one was typed at the start of a line, and is held back
}

func newEscape() *escape { return &escape{lineStart: true} }

// take gives what goes on to the program, and whether the user wants to leave.
func (e *escape) take(p []byte) (send []byte, leave bool) {
	for _, b := range p {
		if e.tilde {
			e.tilde = false
			switch b {
			case '.':
				return send, true
			case '~':
				send, e.lineStart = append(send, '~'), false
				continue
			}
			send = append(send, '~')
		} else if e.lineStart && b == '~' {
			e.tilde = true
			continue
		}
		send = append(send, b)
		e.lineStart = b == '\r' || b == '\n'
	}
	return send, false
}
