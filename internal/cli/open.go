package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/TheAlphaOnes/hop/internal/client"
	"github.com/TheAlphaOnes/hop/internal/proto"
)

// listenHere takes the same port as on the machine if it is free, because some
// pages have it in their addresses. A port that the user chose must be free.
func listenHere(port, wanted int) (net.Listener, error) {
	at := func(n int) (net.Listener, error) {
		return net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(n)))
	}
	if wanted != 0 {
		return at(wanted)
	}
	if l, err := at(port); err == nil {
		return l, nil
	}
	return at(0)
}

func openBrowser(url string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", url).Run()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Run()
	case "android":
		return exec.Command("termux-open-url", url).Run()
	}
	return exec.Command("xdg-open", url).Run()
}

func openCommand() *cobra.Command {
	var here int
	var quiet bool
	c := &cobra.Command{Use: "open <machine>[:<port>]", Short: "See a web app of a machine in your browser, as if it ran here", Args: cobra.ExactArgs(1),
		Long:    "See a web app of a machine in your browser, as if it ran here. It works for every\nprogram that listens on the machine, such as a database: only this computer can use it,\nand only until you press ctrl+c.\nWithout a port, hop asks which one.",
		Example: "  hop open box\n  hop open box:3000\n  hop open --no-browser --port 15432 box:5432",
		RunE: func(cmd *cobra.Command, args []string) error {
			name, text, found := strings.Cut(args[0], ":")
			port, err := strconv.Atoi(text)
			if !found {
				if port, err = choosePort(cmd, name); err != nil {
					return leaving(err)
				}
			} else if err != nil || port < 1 || port > 65535 {
				return errors.New("say which port, such as hop open box:3000")
			}
			t, err := client.FindMachine(name)
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
			defer stop()
			listening := true
			first, err := client.Connect(ctx, t, port) // to tell now what will not work
			if err == nil {
				first.Close()
			} else if p := proto.AsProblem(err); p.Code == proto.Unavailable {
				listening = false
			} else {
				return err
			}
			l, err := listenHere(port, here)
			if err != nil {
				return err
			}
			defer l.Close()
			context.AfterFunc(ctx, func() { l.Close() })
			url := fmt.Sprintf("http://localhost:%d", l.Addr().(*net.TCPAddr).Port)
			fmt.Println(url)
			fmt.Fprintf(os.Stderr, "This is port %d of %s, until you press ctrl+c.\n", port, name)
			if !listening {
				fmt.Fprintf(os.Stderr, "Nothing listens there yet. Start it, and load the page again.\n")
			} else if !quiet && inTerminal() {
				if err := openBrowser(url); err != nil {
					fmt.Fprintln(os.Stderr, "Open it in your browser.")
				}
			}
			for {
				c, err := l.Accept()
				if err != nil {
					if ctx.Err() != nil {
						return nil
					}
					return err
				}
				go func() {
					there, err := client.Connect(ctx, t, port)
					if err != nil {
						c.Close()
						if ctx.Err() == nil {
							fmt.Fprintln(os.Stderr, "hop:", proto.Printable(err.Error()))
						}
						return
					}
					client.Join(c, there)
				}()
			}
		}}
	c.Flags().IntVar(&here, "port", 0, "port on this computer (default the same, or a free one)")
	c.Flags().BoolVar(&quiet, "no-browser", false, "only print the address")
	return c
}
