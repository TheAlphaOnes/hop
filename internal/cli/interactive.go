package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/TheAlphaOnes/hop/internal/client"
	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/store"
)

// lines asks for one line after another. In a terminal, it has a history and the
// arrow keys. ctrl+d gives io.EOF, and ctrl+c errCancelled, which is one too.
type lines struct {
	cancelled bool           // the last key was ctrl+c
	screen    *term.Terminal // nil when the input is a file or a pipe
	in        *bufio.Reader
}

func newLines() *lines {
	if !inTerminal() {
		return &lines{in: bufio.NewReader(os.Stdin)}
	}
	l := &lines{}
	l.clear()
	return l
}

var errCancelled = fmt.Errorf("cancelled: %w", io.EOF)

// clear begins with an empty line, and keeps the history.
func (l *lines) clear() {
	fresh := term.NewTerminal(l, "")
	if l.screen != nil {
		fresh.History = l.screen.History
	}
	l.screen = fresh
}

// Read and Write are for the terminal, which does not tell ctrl+c from ctrl+d.
func (l *lines) Read(p []byte) (int, error) {
	n, err := os.Stdin.Read(p)
	l.cancelled = bytes.IndexByte(p[:n], 3) >= 0
	return n, err
}

func (l *lines) Write(p []byte) (int, error) { return os.Stdout.Write(p) }

func inTerminal() bool {
	return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
}

// ask changes the terminal only while it waits, so that commands find it as usual.
func (l *lines) ask(prompt string) (string, error) {
	if l.screen == nil {
		line, err := l.in.ReadString('\n')
		if line != "" { // the last one may have no end
			err = nil
		}
		return strings.TrimSpace(line), err
	}
	fd := int(os.Stdin.Fd())
	before, err := term.MakeRaw(fd)
	if err != nil {
		return "", err
	}
	defer term.Restore(fd, before)
	ended, answered := make(chan os.Signal, 1), make(chan struct{})
	signal.Notify(ended, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(ended)
	defer close(answered)
	go func() {
		select {
		case <-ended:
			term.Restore(fd, before)
			os.Exit(1)
		case <-answered:
		}
	}()
	if width, height, err := term.GetSize(fd); err == nil && width > 0 {
		l.screen.SetSize(width, height)
	}
	l.screen.SetPrompt(prompt)
	line, err := l.screen.ReadLine()
	if errors.Is(err, term.ErrPasteIndicator) {
		err = nil
	}
	if err != nil {
		fmt.Print("\r\n")
		if l.cancelled {
			err = errCancelled
			l.clear()
		}
	}
	return strings.TrimSpace(line), err
}

// hop runs another command of hop, and shows what went wrong.
func hop(args ...string) {
	home := store.Home // a new root begins without it
	root := rootCommand()
	root.SetArgs(append([]string{"--home", home}, args...))
	tell(root.Execute())
}

func tell(err error) {
	var code exitCode
	switch {
	case errors.As(err, &code):
		fmt.Fprintf(os.Stderr, "(%v)\n", code)
	case err != nil:
		fmt.Fprintln(os.Stderr, "hop:", proto.Printable(err.Error()))
	}
}

// choose shows options with numbers, and gives the index of one. Enter takes the
// usual one.
func (l *lines) choose(question string, usual int, options ...string) (int, error) {
	fmt.Printf("\n%s\n\n", question)
	for i, o := range options {
		fmt.Printf("  %d  %s\n", i+1, o)
	}
	fmt.Println()
	for {
		answer, err := l.ask(fmt.Sprintf("[%d] > ", usual+1))
		if err != nil || answer == "" {
			return usual, err
		}
		if n, err := strconv.Atoi(answer); err == nil && n >= 1 && n <= len(options) {
			return n - 1, nil
		}
		fmt.Printf("Type a number from 1 to %d.\n", len(options))
	}
}

// yes asks for a yes or no. Enter is yes.
func (l *lines) yes(question string) (bool, error) {
	answer, err := l.ask(question + " [Y/n] ")
	return answer == "" || strings.HasPrefix(strings.ToLower(answer), "y"), err
}

// menu is what `hop` alone shows in a terminal: both sides, as far as this
// computer has them.
func menu(ctx context.Context) error {
	l := newLines()
	fmt.Println("hop", proto.Hop)
	for {
		machines, err := client.MachineList()
		if err != nil {
			return err
		}
		here := accessHere()
		if len(machines) == 0 && here == "" {
			done, err := begin(ctx, l)
			if err != nil || done {
				return leaving(err)
			}
			continue
		}
		fmt.Println()
		w := tabwriter.NewWriter(os.Stdout, 0, 4, 3, ' ', 0)
		for i, m := range machines {
			fmt.Fprintf(w, "  %d\t%s\t%s@%s\n", i+1, m.Name, m.User, m.Address)
		}
		if len(machines) > 0 {
			w.Flush()
			fmt.Println()
			fmt.Fprintln(w, "  jobs\twhat runs on them")
			fmt.Fprintln(w, "  agents\tlet Claude Code or Codex use them")
		}
		fmt.Fprintln(w, "  add\tconnect a machine")
		fmt.Fprintln(w, "  share\tlet another computer work on this one")
		if here != "" {
			fmt.Fprintf(w, "  this\t%s\n", here)
		}
		fmt.Fprintln(w, "  help\tall commands")
		fmt.Fprintln(w, "  quit")
		w.Flush()
		fmt.Println()

		choice, err := l.ask("> ")
		if err != nil {
			return leaving(err)
		}
		// Somebody may paste the whole line that `hop share` printed.
		choice = strings.TrimPrefix(choice, "hop ")
		if strings.Contains(choice, "hop_") {
			tell(connect(ctx, l, choice))
			continue
		}
		switch choice {
		case "":
		case "quit", "exit", "q":
			return nil
		case "help", "jobs":
			hop(choice)
		case "agents":
			tell(leaving(offerAgents(ctx, l)))
		case "add":
			tell(leaving(guidedAdd(ctx, l)))
		case "share":
			tell(leaving(guidedShare(ctx, l)))
		case "this":
			tell(leaving(manageHere(ctx, l)))
		default:
			name := choice
			if n, err := strconv.Atoi(choice); err == nil && n >= 1 && n <= len(machines) {
				name = machines[n-1].Name
			}
			tell(workOn(ctx, l, name))
		}
	}
}

// leaving makes ctrl+c and ctrl+d at a question no error.
func leaving(err error) error {
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

// begin is for a computer that knows nobody yet. It says whether to end there: a
// server has nothing more to do, and its owner goes on at the other computer.
func begin(ctx context.Context, l *lines) (bool, error) {
	n, err := l.choose("What is this computer?", 0,
		"The one with my agents. Connect it to a machine to work on",
		"A server, container or other machine that agents will work on")
	if err != nil {
		return true, err
	}
	if n == 1 {
		return true, guidedShare(ctx, l)
	}
	if err := guidedAdd(ctx, l); err != nil {
		return true, err
	}
	machines, err := client.MachineList()
	return len(machines) == 0, err
}

// guidedAdd asks for a code until there is a good one. An empty line gives up.
func guidedAdd(ctx context.Context, l *lines) error {
	fmt.Print("\nOn the machine to connect, run `hop share`. Then paste here what it prints.\n\n")
	for {
		text, err := l.ask("Code: ")
		if err != nil || text == "" {
			return err
		}
		if err := connect(ctx, l, text); err == nil || errors.Is(err, io.EOF) {
			return err
		} else {
			tell(err)
		}
	}
}

// connect takes a code, or the whole line with it.
func connect(ctx context.Context, l *lines, text string) error {
	_, code, found := strings.Cut(text, "hop_")
	if !found {
		return errors.New("a code begins with hop_")
	}
	code = "hop_" + strings.ReplaceAll(code, " ", "")
	name, err := askName(l, code)
	if err != nil {
		return err
	}
	fmt.Println("Connecting ...")
	if name, err = client.AddMachine(ctx, code, name); err != nil {
		return err
	}
	fmt.Printf("Connected to %s. It stays connected; you never need this code again.\n\n", name)
	return offerAgents(ctx, l)
}

// offerAgents gives the tools and the skill of hop to the agents that are installed here, if the user wants.
func offerAgents(ctx context.Context, l *lines) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	found := false
	for _, a := range []struct {
		name, program string
		add           []string
	}{
		{"Claude Code", "claude", []string{"mcp", "add", "--scope", "user", "hop", "--", exe, "mcp"}},
		{"Codex", "codex", []string{"mcp", "add", "hop", "--", exe, "mcp"}},
	} {
		program, err := exec.LookPath(a.program)
		if err != nil {
			continue
		}
		found = true
		hasTools := exec.CommandContext(ctx, program, "mcp", "get", "hop").Run() == nil
		if hasTools && hasSkill(a.program) {
			fmt.Printf("%s can use your machines.\n", a.name)
			continue
		}
		if yes, err := l.yes("Let " + a.name + " use your machines?"); err != nil {
			return err
		} else if !yes {
			continue
		}
		if _, err := installSkill(a.program); err != nil {
			return err
		}
		if hasTools {
			fmt.Printf("%s has the new skill from its next start.\n", a.name)
			continue
		}
		if out, err := exec.CommandContext(ctx, program, a.add...).CombinedOutput(); err != nil {
			fmt.Printf("%s did not take it: %s\n", a.name, proto.Printable(strings.TrimSpace(string(out))))
			continue
		}
		fmt.Printf("%s has it from its next start.\n", a.name)
	}
	if !found {
		fmt.Println("For an agent with MCP, the command is `hop mcp`. `hop skill` prints how to use hop.")
	}
	return nil
}

const shellHelp = `Type a command, and it runs there. cd works; programs that need a terminal, such as vim, don't.

  :start <command>          run it in the background
  :agent claude <task>      hand a task to an agent, or to codex
  :jobs                     what runs, and how it ended
  :logs <job>               watch a job
  :stop <job>
  :info                     how the machine is doing
  :back                     or ctrl+d
`

// workOn runs one line after another on a machine. Between them it keeps only the
// folder: each line is a command of its own, as with `hop run`.
func workOn(ctx context.Context, l *lines, name string) error {
	t, err := client.FindMachine(name)
	if err != nil {
		return err
	}
	var i proto.Info
	if err := client.AskMachine(ctx, name, proto.Request{Op: "info"}, &i); err != nil {
		return err
	}
	if l.screen != nil {
		fmt.Printf("\n%s, %s/%s, %s. Type a command, :help or :back.\n\n", name, proto.Printable(i.System), proto.Printable(i.Arch), proto.Printable(i.Mode))
	}
	dir := i.Folder
	for {
		line, err := l.ask(name + " " + proto.Printable(path.Base(dir)) + " $ ")
		if errors.Is(err, errCancelled) {
			continue
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		word, rest, _ := strings.Cut(line, " ")
		if word == "cd" && strings.ContainsAny(rest, "&|;") {
			word = line // more than a cd, so its output counts
		}
		rest = strings.TrimSpace(rest)
		switch word {
		case "":
		case ":back", ":quit", "exit":
			return nil
		case ":help":
			fmt.Print(shellHelp)
		case ":jobs", ":info":
			hop(word[1:], name)
		case ":logs":
			hop("logs", "-f", name, rest)
		case ":stop":
			hop("stop", name, rest)
		case ":start":
			hop("start", name, inFolder(dir, rest))
		case ":agent":
			agent, task, _ := strings.Cut(rest, " ")
			// The folder of an agent is told as one in the shared folder.
			folder := strings.TrimPrefix(strings.TrimPrefix(dir, i.Folder), "/")
			if dir != i.Folder && !strings.HasPrefix(dir, i.Folder+"/") {
				folder = dir
			}
			hop("agent", "--dir", folder, name, agent, task)
		case "cd":
			if to, err := folderAfter(ctx, t, dir, line); err != nil {
				tell(err)
			} else {
				dir = to
			}
		default:
			if strings.HasPrefix(word, ":") {
				fmt.Print(shellHelp)
				continue
			}
			req := proto.Request{Op: "start", Command: proto.Shell(inFolder(dir, line)), Keep: int(client.KeepLost.Seconds())}
			tell(follow(t, req, runOptions{}, nil))
		}
	}
}

func inFolder(dir, line string) string {
	return "cd '" + strings.ReplaceAll(dir, "'", `'\''`) + "' || exit\n" + line
}

// folderAfter lets the machine say where a cd leads.
func folderAfter(ctx context.Context, t client.Target, dir, cd string) (string, error) {
	var out, problem strings.Builder
	req := proto.Request{Op: "start", Command: proto.Shell(inFolder(dir, cd+" >/dev/null && pwd"))}
	end, err := client.NewRemote(t, req, func(f proto.Frame) error {
		out.Write(f.Out)
		problem.Write(f.Err)
		return nil
	}).Run(ctx)
	if err != nil {
		return "", err
	}
	to := strings.TrimSuffix(out.String(), "\n")
	if end.Code != 0 || !strings.HasPrefix(to, "/") {
		return "", errors.New(strings.TrimSpace(problem.String() + " " + end.Message))
	}
	return to, nil
}

func shellCommand() *cobra.Command {
	return &cobra.Command{Use: "shell <machine>", Short: "Type commands on a machine, one after another", Args: cobra.ExactArgs(1),
		Long:    shellHelp,
		Example: "  hop shell box",
		RunE:    func(cmd *cobra.Command, args []string) error { return workOn(cmd.Context(), newLines(), args[0]) }}
}
