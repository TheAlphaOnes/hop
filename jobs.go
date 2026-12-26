package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"
)

const defaultTimeout = 10 * time.Minute

const forever = 365 * 24 * 3600 // the machine shortens it to what it allows

// startJob returns when the machine has started the command.
func startJob(ctx context.Context, machine string, req Request) (string, error) {
	t, err := findMachine(machine)
	if err != nil {
		return "", err
	}
	req.Op, req.Keep = "start", forever
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	errStarted := errors.New("started")
	r := newRemote(t, req, func(Frame) error { return errStarted })
	if end, err := r.run(ctx); err != nil && !errors.Is(err, errStarted) {
		return "", err
	} else if err == nil && end.Reason == endFailed {
		return "", errors.New(end.String())
	}
	return r.session, nil
}

func listSessions(ctx context.Context, machine string) ([]Record, error) {
	var answer struct{ Sessions []Record }
	err := askMachine(ctx, machine, Request{Op: "sessions"}, &answer)
	return answer.Sessions, err
}

func sessionLogs(ctx context.Context, machine string, req Request, show func(Frame) error) (Record, int64, error) {
	var answer struct {
		Session Record
		Pos     int64
	}
	t, err := findMachine(machine)
	if err != nil {
		return answer.Session, 0, err
	}
	req.Op = "logs"
	b, err := ask(ctx, t, req, show)
	if err == nil {
		err = json.Unmarshal(b, &answer)
	}
	return answer.Session, answer.Pos, err
}

func removeMachine(ctx context.Context, name string, force bool) error {
	if err := askMachine(ctx, name, Request{Op: "unpair"}, nil); err != nil && !force {
		return fmt.Errorf("%w\nto remove it only here, use --force, and then `hop revoke` on that machine", err)
	}
	return forgetMachine(name)
}

// chosenEnv takes NAME=value, NAME (its value here) and patterns such as APP_*.
func chosenEnv(args []string) (map[string]string, error) {
	env := map[string]string{}
	for _, a := range args {
		if name, value, given := strings.Cut(a, "="); given {
			env[name] = value
			continue
		}
		found := false
		for _, pair := range os.Environ() {
			name, value, _ := strings.Cut(pair, "=")
			if ok, err := path.Match(a, name); err != nil {
				return nil, err
			} else if ok {
				env[name], found = value, true
			}
		}
		if !found && !strings.ContainsAny(a, "*?[") {
			return nil, fmt.Errorf("the variable %s is not set here", a)
		}
	}
	return env, nil
}

// safeWriter keeps a machine from controlling this terminal.
type safeWriter struct {
	w  io.Writer
	c2 bool // the last byte was the first half of a control character
}

func (s *safeWriter) Write(p []byte) (int, error) {
	clean := make([]byte, 0, len(p))
	for _, b := range p {
		control := b < 0x20 && b != '\n' && b != '\t' && b != '\r' || b == 0x7f || s.c2 && b < 0xa0
		s.c2 = b == 0xc2
		if control {
			b = '?'
		}
		clean = append(clean, b)
	}
	_, err := s.w.Write(clean)
	return len(p), err
}

func screen(f *os.File, raw bool) io.Writer {
	if raw || !term.IsTerminal(int(f.Fd())) {
		return f
	}
	return &safeWriter{w: f}
}

type runOptions struct {
	host, verbose, raw bool
	timeout, keep      time.Duration
	dir                string
	env, logins        []string
}

// follow shows a session here as if it were a local command. The first signal
// goes to the command, the second one ends hop.
func follow(t target, req Request, o runOptions, stdin io.Reader) error {
	out, errOut := screen(os.Stdout, o.raw), screen(os.Stderr, o.raw)
	r := newRemote(t, req, func(f Frame) error {
		if f.Link != "" && o.verbose {
			fmt.Fprintf(os.Stderr, "hop: connection %s\n", f.Link)
		}
		if _, err := out.Write(f.Out); err != nil {
			return err
		}
		_, err := errOut.Write(f.Err)
		return err
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(signals)
	go func() {
		for n := 0; ; n++ {
			s := <-signals
			if n > 0 || s == syscall.SIGHUP || req.Watch {
				cancel()
				return
			}
			if s == syscall.SIGTERM {
				r.signal("terminate")
			} else {
				r.signal("interrupt")
			}
		}
	}()
	if stdin != nil {
		go func() { io.Copy(r, stdin); r.closeInput() }()
	}
	end, err := r.run(ctx)
	if errors.Is(err, context.Canceled) {
		return exitCode(130)
	}
	if err != nil {
		return err
	}
	switch end.Reason {
	case endExit, endSignal:
		if end.Code != 0 {
			return exitCode(end.Code)
		}
		return nil
	}
	return errors.New(end.String())
}

// prefixWriter puts the name of a machine before each line.
type prefixWriter struct {
	mu     *sync.Mutex // one for all machines, so lines stay whole
	w      io.Writer
	prefix string
	line   []byte
}

func (p *prefixWriter) Write(b []byte) (int, error) {
	p.line = append(p.line, b...)
	for {
		i := bytes.IndexByte(p.line, '\n')
		if i < 0 && len(p.line) < 64<<10 {
			return len(b), nil
		}
		if i < 0 {
			i = len(p.line) - 1
		}
		p.put(p.line[:i+1])
		p.line = p.line[i+1:]
	}
}

func (p *prefixWriter) put(line []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	fmt.Fprintf(p.w, "%s%s\n", p.prefix, bytes.TrimRight(line, "\r\n"))
}

func (p *prefixWriter) flush() {
	if len(p.line) > 0 {
		p.put(p.line)
		p.line = nil
	}
}

// chosenMachines reads "pi,mac" and "all".
func chosenMachines(names string) ([]target, error) {
	list := strings.Split(names, ",")
	if names == "all" {
		all, err := machineList()
		if err != nil {
			return nil, err
		}
		list = nil
		for _, m := range all {
			list = append(list, m.Name)
		}
	}
	var targets []target
	for _, name := range list {
		t, err := findMachine(strings.TrimSpace(name))
		if err != nil {
			return nil, err
		}
		targets = append(targets, t)
	}
	return targets, nil
}

// runOnMany runs one command on several machines at the same time.
func runOnMany(ctx context.Context, targets []target, req Request, raw bool) error {
	var mu sync.Mutex
	var all sync.WaitGroup
	out, errOut := screen(os.Stdout, raw), screen(os.Stderr, raw)
	results := make([]string, len(targets))
	good := make([]bool, len(targets))
	for i, t := range targets {
		all.Add(1)
		go func() {
			defer all.Done()
			o := &prefixWriter{mu: &mu, w: out, prefix: t.name + " | "}
			e := &prefixWriter{mu: &mu, w: errOut, prefix: t.name + " | "}
			end, err := newRemote(t, req, func(f Frame) error {
				o.Write(f.Out)
				e.Write(f.Err)
				return nil
			}).run(ctx)
			o.flush()
			e.flush()
			if err != nil {
				results[i] = err.Error()
				return
			}
			results[i], good[i] = end.String(), end.Reason == endExit && end.Code == 0
		}()
	}
	all.Wait()
	fmt.Fprintln(os.Stderr)
	failed := 0
	for i, t := range targets {
		if !good[i] {
			failed++
		}
		fmt.Fprintf(os.Stderr, "%s: %s\n", t.name, printable(results[i]))
	}
	if failed > 0 {
		return exitCode(1)
	}
	return nil
}

func jobCommands() []*cobra.Command {
	flags := func(o *runOptions, timeout time.Duration, c *cobra.Command) *cobra.Command {
		c.Flags().SetInterspersed(false)
		c.Flags().BoolVar(&o.host, "host", false, "run outside the sandbox (needs approval on that machine)")
		c.Flags().DurationVar(&o.timeout, "timeout", timeout, "stop after this long (0: as long as the machine allows)")
		c.Flags().StringVar(&o.dir, "dir", "", "folder in the shared folder to start in")
		c.Flags().StringArrayVar(&o.env, "env", nil, "variable for the command: NAME, NAME=value or a pattern such as 'APP_*'")
		c.Flags().StringSliceVar(&o.logins, "login", nil, "let the command use a login of the machine, without seeing the key: claude or codex")
		c.Flags().BoolVar(&o.raw, "raw", false, "let the output control this terminal, such as colors")
		return c
	}
	request := func(o runOptions, command []string) (Request, error) {
		env, err := chosenEnv(o.env)
		return Request{Op: "start", Command: command, Dir: o.dir, Env: env, Host: o.host, Logins: o.logins,
			Timeout: int(o.timeout.Seconds()), Keep: int(o.keep.Seconds())}, err
	}

	// Each command has options of its own, because they have other defaults.
	var ro, eo, so, lo runOptions
	run := flags(&ro, defaultTimeout, &cobra.Command{Use: "run <machine>[,<machine>...]|all <command>", Short: "Run a shell command and wait for it", Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			req, err := request(ro, shell(strings.Join(args[1:], " ")))
			if err != nil {
				return err
			}
			targets, err := chosenMachines(args[0])
			if err != nil {
				return err
			}
			if len(targets) != 1 {
				return runOnMany(cmd.Context(), targets, req, ro.raw)
			}
			return follow(targets[0], req, ro, nil)
		}})

	execute := flags(&eo, 0, &cobra.Command{Use: "exec <machine> -- <program> [arguments]", Short: "Run a program as if it were here, also through a lost connection", Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := findMachine(args[0])
			if err != nil {
				return err
			}
			command := args[1:]
			if command[0] == "--" {
				command = command[1:]
			}
			req, err := request(eo, command)
			if err != nil {
				return err
			}
			req.Input = true
			return follow(t, req, eo, os.Stdin)
		}})
	execute.Flags().DurationVar(&eo.keep, "keep", 10*time.Minute, "how long it lives on without a connection")
	execute.Flags().BoolVar(&eo.verbose, "verbose", false, "tell when the connection is lost")

	start := flags(&so, 0, &cobra.Command{Use: "start <machine> <command>", Short: "Start a job that goes on by itself", Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			req, err := request(so, shell(strings.Join(args[1:], " ")))
			if err != nil {
				return err
			}
			id, err := startJob(cmd.Context(), args[0], req)
			if err == nil {
				fmt.Println(id)
			}
			return err
		}})

	jobs := &cobra.Command{Use: "jobs [<machine>[,<machine>...]]", Short: "List jobs and how they ended, on all machines by default", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			targets, err := chosenMachines(strings.Join(append(args, "all")[:1], ""))
			if err != nil {
				return err
			}
			var each sync.WaitGroup
			found, problems := make([][]Record, len(targets)), make([]error, len(targets))
			for i, t := range targets {
				each.Go(func() { found[i], problems[i] = listSessions(cmd.Context(), t.name) })
			}
			each.Wait()
			for i, t := range targets {
				for _, r := range found[i] {
					line := r.String()
					if len(targets) > 1 {
						line = t.name + "  " + line
					}
					fmt.Println(printable(line))
				}
				if problems[i] != nil {
					problems[i] = fmt.Errorf("%s: %w", t.name, problems[i])
				}
			}
			return errors.Join(problems...)
		}}

	var following bool
	logs := &cobra.Command{Use: "logs <machine> <job>", Short: "Show the output of a job", Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := findMachine(args[0])
			if err != nil {
				return err
			}
			if following {
				return follow(t, Request{Op: "attach", Session: args[1], Watch: true}, lo, nil)
			}
			out, errOut := screen(os.Stdout, lo.raw), screen(os.Stderr, lo.raw)
			r, _, err := sessionLogs(cmd.Context(), args[0], Request{Session: args[1]}, func(f Frame) error {
				out.Write(f.Out)
				errOut.Write(f.Err)
				return nil
			})
			if err == nil && r.End != nil {
				fmt.Fprintln(os.Stderr, "hop:", printable(r.End.String()))
			}
			return err
		}}
	logs.Flags().BoolVarP(&following, "follow", "f", false, "stay until the job is over (ctrl+c stops only looking)")
	logs.Flags().BoolVar(&lo.raw, "raw", false, "let the output control this terminal, such as colors")

	stop := &cobra.Command{Use: "stop <machine> <job>", Short: "Stop a job", Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return askMachine(cmd.Context(), args[0], Request{Op: "stop", Session: args[1]}, nil)
		}}
	return []*cobra.Command{run, execute, start, jobs, logs, stop}
}
