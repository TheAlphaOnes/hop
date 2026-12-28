package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/TheAlphaOnes/hop/internal/client"
	"github.com/TheAlphaOnes/hop/internal/proto"
)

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

type runOptions struct {
	host, verbose, raw bool
	here               bool
	timeout, keep      time.Duration
	dir                string
	env, logins        []string
}

// follow shows a session here as if it were a local command. The first signal
// goes to the command, the second one ends hop.
func follow(t client.Target, req proto.Request, o runOptions, stdin io.Reader) error {
	out, errOut := screen(os.Stdout, o.raw), screen(os.Stderr, o.raw)
	r := client.NewRemote(t, req, func(f proto.Frame) error {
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
				r.Signal("terminate")
			} else {
				r.Signal("interrupt")
			}
		}
	}()
	if stdin != nil {
		go func() { io.Copy(r, stdin); r.CloseInput() }()
	}
	end, err := r.Run(ctx)
	if errors.Is(err, context.Canceled) {
		if req.Op == "start" && req.Agent == nil { // an agent is a job, which goes on
			stopLeft(t, r)
		}
		return exitCode(130)
	}
	if err != nil {
		return err
	}
	return ended(end)
}

// ended gives hop the exit code of what ran there.
func ended(end proto.End) error {
	switch end.Reason {
	case proto.EndExit, proto.EndSignal:
		if end.Code != 0 {
			return exitCode(end.Code)
		}
		return nil
	}
	return errors.New(end.String())
}

// stopLeft ends a command on its machine when somebody ends hop here.
func stopLeft(t client.Target, r interface{ Stop() error }) {
	if err := r.Stop(); err != nil {
		fmt.Fprintf(os.Stderr, "hop: the command may still run on %s; see `hop jobs %s`: %s\n", t.Name, t.Name, proto.Printable(err.Error()))
	}
}

// chosenName gives the machine that a selector such as @linux chooses, and says
// which one. A name stays as it is.
func chosenName(ctx context.Context, name string) (string, error) {
	if !client.IsSelector(name) {
		return name, nil
	}
	name, err := client.Pick(ctx, name)
	if err == nil {
		fmt.Fprintln(os.Stderr, "on", name)
	}
	return name, err
}

// chosenNames does the same for each selector in a list such as "pi,@linux". One
// that chooses a machine of the list adds nothing.
func chosenNames(ctx context.Context, names string) (string, error) {
	if !strings.Contains(names, "@") {
		return names, nil
	}
	var list []string
	for entry := range strings.SplitSeq(names, ",") {
		name, err := chosenName(ctx, strings.TrimSpace(entry))
		if err != nil {
			return "", err
		}
		if !slices.Contains(list, name) {
			list = append(list, name)
		}
	}
	return strings.Join(list, ","), nil
}

// chosenMachines reads "pi,mac" and "all".
func chosenMachines(names string) ([]client.Target, error) {
	list := strings.Split(names, ",")
	if names == "all" {
		all, err := client.MachineList()
		if err != nil {
			return nil, err
		}
		list = nil
		for _, m := range all {
			list = append(list, m.Name)
		}
	}
	var targets []client.Target
	for _, name := range list {
		t, err := client.FindMachine(strings.TrimSpace(name))
		if err != nil {
			return nil, err
		}
		targets = append(targets, t)
	}
	return targets, nil
}

// runOnMany runs one command on several machines at the same time. A project that
// goes along is sent to each first.
func runOnMany(ctx context.Context, targets []client.Target, req proto.Request, raw bool, here *client.Project) error {
	ctx, cancel := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	var mu sync.Mutex
	var all sync.WaitGroup
	out, errOut := screen(os.Stdout, raw), screen(os.Stderr, raw)
	results := make([]string, len(targets))
	good := make([]bool, len(targets))
	for i, t := range targets {
		all.Add(1)
		go func() {
			defer all.Done()
			o := &prefixWriter{mu: &mu, w: out, prefix: t.Name + " | "}
			e := &prefixWriter{mu: &mu, w: errOut, prefix: t.Name + " | "}
			req := req
			if here != nil {
				var err error
				if req.Dir, err = here.Send(ctx, t); err != nil {
					results[i] = err.Error()
					return
				}
			}
			r := client.NewRemote(t, req, func(f proto.Frame) error {
				o.Write(f.Out)
				e.Write(f.Err)
				return nil
			})
			end, err := r.Run(ctx)
			if ctx.Err() != nil {
				stopLeft(t, r)
			}
			o.flush()
			e.flush()
			if err != nil {
				results[i] = err.Error()
				return
			}
			results[i], good[i] = end.String(), end.Reason == proto.EndExit && end.Code == 0
		}()
	}
	all.Wait()
	fmt.Fprintln(os.Stderr)
	failed := 0
	for i, t := range targets {
		if !good[i] {
			failed++
		}
		fmt.Fprintf(os.Stderr, "%s: %s\n", t.Name, proto.Printable(results[i]))
	}
	if failed > 0 {
		return exitCode(1)
	}
	return nil
}

func jobCommands() []*cobra.Command {
	flags := func(o *runOptions, c *cobra.Command) *cobra.Command {
		c.Flags().SetInterspersed(false)
		c.Flags().BoolVar(&o.host, "host", false, "run outside the sandbox (needs approval on that machine, unless you have full rights there)")
		c.Flags().DurationVar(&o.timeout, "timeout", 0, "stop after this long (0: never)")
		c.Flags().StringVar(&o.dir, "dir", "", "folder in the shared folder to start in")
		c.Flags().StringArrayVar(&o.env, "env", nil, "variable for the command: NAME, NAME=value or a pattern such as 'APP_*'")
		c.Flags().StringSliceVar(&o.logins, "login", nil, "let the command use a login of the machine, without seeing the key: claude or codex")
		c.Flags().BoolVar(&o.raw, "raw", false, "let the output control this terminal, such as colors")
		c.Flags().BoolVar(&o.here, "here", false, hereUsage)
		return c
	}
	request := func(o runOptions, command []string) (proto.Request, error) {
		if err := hereAlone(o, ""); err != nil {
			return proto.Request{}, err
		}
		env, err := chosenEnv(o.env)
		return proto.Request{Op: "start", Command: command, Dir: o.dir, Env: env, Host: o.host, Logins: o.logins,
			Timeout: int(o.timeout.Seconds()), Keep: int(o.keep.Seconds())}, err
	}

	// Each command has options of its own, because they have other defaults.
	var ro, eo, so, lo runOptions
	var tty bool
	run := flags(&ro, &cobra.Command{Use: "run <machine>[,<machine>...]|all <command>", Short: "Run a shell command and wait for it",
		Example: "  hop run box \"npm test\"\n  hop run --dir myapp box \"make\"\n  hop run pi,mac \"uname -a\"     on several at once, or on \"all\"\n  hop run @linux \"make\"           on the least busy Linux machine\n  hop run --here box \"npm test\"  on the files here, also those not committed", Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			req, err := request(ro, proto.Shell(strings.Join(args[1:], " ")))
			if err != nil {
				return err
			}
			names, err := chosenNames(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			targets, err := chosenMachines(names)
			if err != nil {
				return err
			}
			here, err := takeHere(cmd.Context(), ro.here)
			if err != nil {
				return err
			}
			if len(targets) != 1 {
				return runOnMany(cmd.Context(), targets, req, ro.raw, here)
			}
			if err := bring(cmd.Context(), here, targets[0], &req); err != nil {
				return err
			}
			return follow(targets[0], req, ro, nil)
		}})

	execute := flags(&eo, &cobra.Command{Use: "exec <machine> -- <program> [arguments]", Short: "Run a program as if it were here, also through a lost connection",
		Example: "  hop exec box -- python3 -i\n  hop exec --tty box -- vim notes.txt\n  hop exec --dir myapp box -- claude -p --input-format stream-json --output-format stream-json --verbose\n  hop exec --here box -- python3 check.py", Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			command := args[1:]
			if command[0] == "--" {
				command = command[1:]
			}
			req, err := request(eo, command)
			if err != nil {
				return err
			}
			name, err := chosenName(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			t, err := client.FindMachine(name)
			if err != nil {
				return err
			}
			req.Input = true
			if err := takeAlong(cmd.Context(), eo.here, t, &req); err != nil {
				return err
			}
			if tty {
				req.Terminal = terminalHere()
				if inTerminal() {
					return interact(t, req)
				}
				eo.raw = true // programs in a terminal control it
			}
			return follow(t, req, eo, os.Stdin)
		}})
	run.Flags().DurationVar(&ro.keep, "keep", client.KeepLost, "how long it lives on when the connection is lost")
	execute.Flags().DurationVar(&eo.keep, "keep", client.KeepLost, "how long it lives on when the connection is lost")
	for _, c := range []*cobra.Command{run, execute} {
		c.Flags().Lookup("keep").DefValue = "a week"
	}
	execute.Flags().BoolVar(&tty, "tty", false, "give the program a terminal, as `hop terminal` does")
	execute.Flags().BoolVar(&eo.verbose, "verbose", false, "tell when the connection is lost")

	var restart bool
	start := flags(&so, &cobra.Command{Use: "start <machine> <command>", Short: "Start a job that goes on by itself",
		Example: "  hop start box \"make release\"\n  hop start @any \"make release\"   on the least busy machine\n  hop start --here box \"npm test\"\n  hop logs -f box <job>", Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			req, err := request(so, proto.Shell(strings.Join(args[1:], " ")))
			if err != nil {
				return err
			}
			name, err := chosenName(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if so.here {
				t, err := client.FindMachine(name)
				if err != nil {
					return err
				}
				if err := takeAlong(cmd.Context(), true, t, &req); err != nil {
					return err
				}
			}
			req.Restart = restart
			id, err := client.StartJob(cmd.Context(), name, req)
			if err == nil {
				fmt.Println(id)
			}
			return err
		}})

	start.Flags().BoolVar(&restart, "restart", false, "start it again when the machine restarts, so only for what may run twice")

	var asJSON bool
	jobs := &cobra.Command{Use: "jobs [<machine>[,<machine>...]]", Aliases: []string{"ps"}, Short: "List jobs and how they ended, on all machines by default", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			targets, err := chosenMachines(strings.Join(append(args, "all")[:1], ""))
			if err != nil {
				return err
			}
			var each sync.WaitGroup
			found, problems := make([][]proto.Record, len(targets)), make([]error, len(targets))
			for i, t := range targets {
				each.Go(func() { found[i], problems[i] = client.ListSessions(cmd.Context(), t.Name) })
			}
			each.Wait()
			if len(targets) == 0 && !asJSON {
				sayNoMachines()
			}
			type job struct {
				Machine string `json:"machine"`
				proto.Record
			}
			list := []job{}
			for i, t := range targets {
				for _, r := range found[i] {
					if list = append(list, job{t.Name, r}); asJSON {
						continue
					}
					line := r.String()
					if len(targets) > 1 {
						line = t.Name + "  " + line
					}
					fmt.Println(proto.Printable(line))
				}
				if problems[i] != nil {
					problems[i] = fmt.Errorf("%s: %w", t.Name, problems[i])
				}
			}
			if asJSON {
				problems = append(problems, printJSON(list))
			}
			return errors.Join(problems...)
		}}
	jsonFlag(jobs, &asJSON)

	var following bool
	logs := &cobra.Command{Use: "logs <machine> <job>", Short: "Show the output of a job", Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := client.FindMachine(args[0])
			if err != nil {
				return err
			}
			if following {
				return follow(t, proto.Request{Op: "attach", Session: args[1], Watch: true}, lo, nil)
			}
			out, errOut := screen(os.Stdout, lo.raw), screen(os.Stderr, lo.raw)
			r, _, err := client.SessionLogs(cmd.Context(), args[0], proto.Request{Session: args[1]}, func(f proto.Frame) error {
				out.Write(f.Out)
				errOut.Write(f.Err)
				return nil
			})
			if err == nil && r.End != nil {
				fmt.Fprintln(os.Stderr, "hop:", proto.Printable(r.End.String()))
			}
			return err
		}}
	logs.Flags().BoolVarP(&following, "follow", "f", false, "stay until the job is over (ctrl+c stops only looking)")
	logs.Flags().BoolVar(&lo.raw, "raw", false, "let the output control this terminal, such as colors")

	stop := &cobra.Command{Use: "stop <machine> <job>", Short: "Stop a job", Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return client.AskMachine(cmd.Context(), args[0], proto.Request{Op: "stop", Session: args[1]}, nil)
		}}
	return []*cobra.Command{run, execute, start, jobs, logs, stop, moveCommand(), fetchCommand()}
}
