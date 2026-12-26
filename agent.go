package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// harness is a coding agent that hop can start by itself, without a person.
type harness struct {
	api  string
	may  func(method, path string) bool
	keys []string // variables with which a client brings a key of its own
	// env sends the program to the proxy, with a token in place of the key.
	env     func(base, token, key string) map[string]string
	command func(a Agent, thread, base string) []string
}

func under(path, folder string) bool { return path == folder || strings.HasPrefix(path, folder+"/") }

var harnesses = map[string]harness{
	"claude": {
		api: "https://api.anthropic.com",
		may: func(method, path string) bool {
			return method == "POST" && (path == "/v1/messages" || path == "/v1/messages/count_tokens") ||
				method == "GET" && under(path, "/v1/models") && !strings.Contains(path, "..")
		},
		keys: []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"},
		env: func(base, token, key string) map[string]string {
			env := map[string]string{"ANTHROPIC_BASE_URL": base, "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1"}
			if strings.HasPrefix(key, "sk-ant-oat") { // of `claude setup-token`
				env["CLAUDE_CODE_OAUTH_TOKEN"] = token
			} else {
				env["ANTHROPIC_API_KEY"] = token
			}
			return env
		},
		// The sandbox of hop is what holds it, and nobody is there to answer.
		command: func(a Agent, thread, _ string) []string {
			c := []string{"claude", "-p", "--dangerously-skip-permissions"}
			if a.Model != "" {
				c = append(c, "--model", a.Model)
			}
			if a.Budget > 0 {
				c = append(c, "--max-budget-usd", strconv.FormatFloat(a.Budget, 'f', -1, 64))
			}
			if a.JSON {
				c = append(c, "--output-format", "stream-json", "--verbose")
			}
			if a.Continue != "" {
				c = append(c, "--resume", threadID(thread))
			} else {
				c = append(c, "--session-id", threadID(thread))
			}
			return append(c, "--", a.Task)
		},
	},
	"codex": {
		api: "https://api.openai.com",
		may: func(method, path string) bool {
			return method == "POST" && (path == "/v1/responses" || path == "/v1/responses/compact") ||
				method == "GET" && (path == "/v1/responses" || path == "/v1/models") // the first is a WebSocket
		},
		keys: []string{"CODEX_API_KEY", "OPENAI_API_KEY"},
		env: func(base, token, _ string) map[string]string {
			return map[string]string{"OPENAI_BASE_URL": base + "/v1", "OPENAI_API_KEY": token, "CODEX_API_KEY": token}
		},
		command: func(a Agent, _, base string) []string {
			c := []string{"codex", "exec"}
			if a.Continue != "" {
				c = append(c, "resume", "--last")
			}
			c = append(c, "--dangerously-bypass-approvals-and-sandbox", "--skip-git-repo-check")
			if a.Model != "" {
				c = append(c, "-m", a.Model)
			}
			if a.JSON {
				c = append(c, "--json")
			}
			if base != "" {
				c = append(c, "-c", `openai_base_url="`+base+`/v1"`)
			}
			return append(c, "--", a.Task)
		},
	},
}

func harnessNames() []string {
	var names []string
	for n := range harnesses {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

// Agent asks for a coding agent in place of a command. The machine knows how to
// start it, so its log says what was asked and not how.
type Agent struct {
	Name     string  `json:"name"`
	Task     string  `json:"task"`
	Model    string  `json:"model,omitempty"`
	Branch   bool    `json:"branch,omitempty"`   // work on a git branch of its own
	Continue string  `json:"continue,omitempty"` // session of an agent that ended
	Budget   float64 `json:"budget,omitempty"`   // US dollars
	JSON     bool    `json:"json,omitempty"`     // its own events in place of text
}

// threadID makes the UUID that Claude Code wants from the id of a session.
func threadID(session string) string {
	h := sha256.Sum256([]byte("hop " + session))
	h[6], h[8] = h[6]&0x0f|0x80, h[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", h[:4], h[4:6], h[6:8], h[8:10], h[10:16])
}

func branchOf(session string) string { return "hop/" + session[:min(len(session), 12)] }

// onBranch gives an agent a copy of the repository beside it, with a branch. The
// branch is in the repository too, so git fetch finds it there. What the agent
// did not commit is committed at the end. All of it runs in the sandbox.
const onBranch = `branch=$1 name=$2; shift 2
top=$(git rev-parse --show-toplevel) || exit
if [ "$(git symbolic-ref -q --short HEAD)" != "$branch" ]; then
  work=$top.$(echo "$branch" | tr / -)
  git worktree add -q -b "$branch" "$work" && cd "$work/$(git rev-parse --show-prefix)" || exit
fi
trap : INT TERM
"$@"
code=$?
cd "$(git rev-parse --show-toplevel)" && git add -A && { git diff --cached --quiet ||
  git -c user.name="$name" -c user.email="$name@hop.invalid" commit -q --no-verify -m "Work of $name in hop" ; } >&2 || code=1
exit $code`

// useAgent turns what was asked into a command, and fills in the record.
func (c *visit) useAgent(req *Request, rec *Record, folder string) error {
	a := *req.Agent
	h, known := harnesses[a.Name]
	switch {
	case !known:
		return problem(badRequest, "hop %s can start %s, but not %q; use a command for other agents", version, strings.Join(harnessNames(), " and "), a.Name)
	case strings.TrimSpace(a.Task) == "" || strings.ContainsRune(a.Task+a.Model, 0):
		return problem(badRequest, "the agent needs a task")
	case strings.HasPrefix(a.Model, "-"):
		return problem(badRequest, "bad model %q", a.Model)
	case a.Budget < 0 || a.Budget > 0 && a.Name != "claude":
		return problem(badRequest, "only claude can keep to a budget")
	case req.Host:
		return problem(forbidden, "agents only work in the sandbox")
	case len(req.Command) > 0:
		return problem(badRequest, "an agent or a command, not both")
	}
	rec.Agent, rec.Task, rec.Thread = a.Name, a.Task, req.ID
	if a.Continue != "" {
		old, err := c.mine(a.Continue)
		switch {
		case err != nil:
			return err
		case old.Agent != a.Name:
			return problem(badRequest, "%s was not a job of %s", a.Continue, a.Name)
		case old.lives():
			return problem(badRequest, "%s still works on it", a.Continue)
		}
		rec.Thread, rec.Branch, req.Dir = old.Thread, old.Branch, old.Dir
		if old.Branch != "" { // the copy of the repository, if git made it
			if top, prefix, ok := repositoryOf(old.Dir, folder); ok {
				copied := filepath.Join(top+"."+strings.ReplaceAll(old.Branch, "/", "-"), prefix)
				if st, err := os.Stat(copied); err == nil && st.IsDir() {
					req.Dir = copied
				}
			}
		}
	} else if a.Branch {
		if req.Dir == "" || req.Dir == "." || req.Dir == folder {
			return problem(badRequest, "a branch needs a repository in a folder of the shared folder; name it with dir")
		}
		rec.Branch = branchOf(req.ID)
	}
	base := ""
	if !slices.ContainsFunc(h.keys, func(k string) bool { _, own := req.Env[k]; return own }) {
		if !slices.Contains(req.Logins, a.Name) {
			req.Logins = append(req.Logins, a.Name)
		}
		base = "http://" + proxyLater + "/" + a.Name
	}
	req.Command = h.command(a, rec.Thread, base)
	if rec.Branch != "" {
		req.Command = append(append(shell(onBranch), "sh", rec.Branch, a.Name), req.Command...)
	}
	return nil
}

// repositoryOf looks for the top of a repository, without starting git: its
// files belong to agents, and git would run what they put there.
func repositoryOf(dir, folder string) (top, prefix string, ok bool) {
	for top = dir; inside(folder, top) && top != folder; top = filepath.Dir(top) {
		if _, err := os.Lstat(filepath.Join(top, ".git")); err == nil {
			prefix, err = filepath.Rel(top, dir)
			return top, prefix, err == nil
		}
	}
	return "", "", false
}

func (c *visit) checkLogins(names []string) error {
	for _, n := range names {
		if _, known := harnesses[n]; !known {
			return problem(badRequest, "there is no login for %q", n)
		}
		if _, ok := loadLogin(n); !ok || !slices.Contains(c.grant.Logins, n) {
			return problem(forbidden, "%s has no login on this machine; its owner can run `hop login %s` there", n, n)
		}
	}
	return nil
}

func agentCommand() *cobra.Command {
	var o runOptions
	var a Agent
	var detach bool
	c := &cobra.Command{Use: "agent <machine> <claude|codex> <task>", Short: "Give a task to a coding agent on a machine", Args: cobra.MinimumNArgs(3),
		Long: "Give a task to a coding agent that runs on a machine, in the sandbox, without questions.\nThe owner prepares it there once with `hop login claude`.",
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := findMachine(args[0])
			if err != nil {
				return err
			}
			env, err := chosenEnv(o.env)
			if err != nil {
				return err
			}
			a.Name, a.Task = args[1], strings.Join(args[2:], " ")
			req := Request{Op: "start", ID: longID(), Agent: &a, Dir: o.dir, Env: env, Timeout: int(o.timeout.Seconds()), Keep: forever}
			if detach {
				id, err := startJob(cmd.Context(), args[0], req)
				if err == nil {
					fmt.Println(id)
					fmt.Fprintf(os.Stderr, "It works on its own now. Watch it: hop logs -f %s %s\n", t.name, id)
				}
				return err
			}
			fmt.Fprintf(os.Stderr, "hop: job %s; it goes on when the connection is lost\n", req.ID)
			err = follow(t, req, o, nil)
			var code exitCode
			if a.Branch && (err == nil || errors.As(err, &code)) {
				fmt.Fprintf(os.Stderr, "hop: get its work with: git fetch hop://%s/%s %s\n", t.name, strings.Trim(o.dir, "/"), branchOf(req.ID))
			}
			return err
		}}
	c.Flags().SetInterspersed(false)
	c.Flags().BoolVarP(&detach, "detach", "d", false, "don't wait for it, only print its id")
	c.Flags().StringVar(&o.dir, "dir", "", "folder in the shared folder to work in")
	c.Flags().BoolVar(&a.Branch, "branch", false, "work on a git branch of its own, and commit there at the end")
	c.Flags().StringVar(&a.Continue, "continue", "", "go on with the talk of an earlier job, by its id")
	c.Flags().StringVar(&a.Model, "model", "", "model for the agent")
	c.Flags().Float64Var(&a.Budget, "budget", 0, "most that it may spend, in US dollars (only claude)")
	c.Flags().BoolVar(&a.JSON, "json", false, "show the events of the agent as JSON lines, for programs")
	c.Flags().DurationVar(&o.timeout, "timeout", 0, "stop after this long (0: as long as the machine allows)")
	c.Flags().StringArrayVar(&o.env, "env", nil, "variable for the agent: NAME, NAME=value or a pattern such as 'APP_*'")
	c.Flags().BoolVar(&o.raw, "raw", false, "let the output control this terminal, such as colors")
	return c
}

// readSecret asks without showing it, or takes it from a pipe.
func readSecret(ask string) (string, error) {
	var b []byte
	var err error
	if term.IsTerminal(int(os.Stdin.Fd())) {
		fmt.Fprint(os.Stderr, ask)
		b, err = term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
	} else {
		b, err = io.ReadAll(io.LimitReader(os.Stdin, 16<<10))
	}
	key := strings.TrimSpace(string(b))
	if err == nil && (key == "" || strings.ContainsFunc(key, func(r rune) bool { return r <= ' ' || r > '~' })) {
		err = errors.New("this is not a key")
	}
	return key, err
}

func loginCommands() []*cobra.Command {
	var peer, gateway string
	login := &cobra.Command{Use: "login <claude|codex>", Short: "Let agents here use your key, without seeing it", Args: cobra.ExactArgs(1),
		Long: "Keeps a key for a coding agent on this machine, and lets the sandbox start that agent.\nThe agent never sees the key: hop adds it outside of the sandbox, and only for requests to its model.",
		RunE: func(_ *cobra.Command, args []string) error {
			name := args[0]
			if _, known := harnesses[name]; !known {
				return fmt.Errorf("hop knows %s", strings.Join(harnessNames(), " and "))
			}
			folders, err := programFolders(name)
			if err != nil {
				return err
			}
			if gateway != "" && !strings.HasPrefix(gateway, "https://") && !strings.HasPrefix(gateway, "http://") {
				return errors.New("the address must begin with https://")
			}
			ask := "API key: "
			if name == "claude" {
				ask = "API key, or the token of `claude setup-token`: "
			}
			key, err := readSecret(ask)
			if err != nil {
				return err
			}
			if err := updateLogins(func(all map[string]Login) { all[name] = Login{Key: key, URL: gateway} }); err != nil {
				return err
			}
			if _, err := changeGrant(peer, func(g *Grant) error {
				g.Logins, g.Read = with(g.Logins, name), with(g.Read, folders...)
				return nil
			}); err != nil {
				return err
			}
			fmt.Printf("Agents can use %s now, and can't see the key. They can spend with it, so set a limit at the provider.\n", name)
			return nil
		}}
	login.Flags().StringVar(&peer, "for", "", "only for one computer, by its id from `hop peers`")
	login.Flags().StringVar(&gateway, "url", "", "address of a gateway to use in place of the provider")
	logout := &cobra.Command{Use: "logout <claude|codex>", Short: "Delete a key of hop login", Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if err := updateLogins(func(all map[string]Login) { delete(all, args[0]) }); err != nil {
				return err
			}
			// Also the right to it, so that a new login is not for everybody again.
			_, err := changeGrant("", dropLogin(args[0]), dropLogin(args[0]))
			return err
		}}

	var stay bool
	var netPeer string
	network := &cobra.Command{Use: "network [off|all|<host>...]", Short: "Show or change what the sandbox can reach",
		Long: "Without network, a sandbox reaches nothing, except the model of an agent with a login.\n\n  hop network github.com '*.npmjs.org'    only these, on the ports 80 and 443\n  hop network 192.168.1.20:8080           an address at home needs its number\n  hop network all                         everything, also your home network\n  hop network off",
		RunE: func(_ *cobra.Command, args []string) error {
			lower := false
			g, err := changeGrant(netPeer, func(g *Grant) error {
				if len(args) == 0 {
					return nil
				}
				all, hosts := false, []string(nil)
				switch args[0] {
				case "all":
					all = true
				case "off":
				default:
					for _, a := range args {
						h, err := cleanHost(a)
						if err != nil {
							return err
						}
						hosts = with(hosts, h)
					}
				}
				if (all || args[0] == "off") && len(args) > 1 {
					return fmt.Errorf("%q stands alone", args[0])
				}
				gone := slices.ContainsFunc(g.Hosts, func(h string) bool { return !slices.Contains(hosts, h) })
				lower = !all && (g.Network || gone)
				g.Network, g.Hosts = all, hosts
				return nil
			}, func(g *Grant) error {
				if len(args) == 1 && args[0] == "off" {
					lower = lower || g.Network || len(g.Hosts) > 0
					g.Network, g.Hosts = false, nil
				}
				return nil
			})
			if err != nil {
				return err
			}
			fmt.Println("network:", describeNetwork(g.Network, g.Hosts))
			tellOwn(netPeer)
			if !lower || stay {
				return nil
			}
			return stopAll(netPeer)
		}}
	network.Flags().StringVar(&netPeer, "for", "", "only for one computer, by its id from `hop peers`")
	network.Flags().BoolVar(&stay, "keep-running", false, "don't stop what runs already when you take rights away")
	return []*cobra.Command{login, logout, network}
}

// with adds what is not there yet, and leaves the first list as it was.
func with(list []string, more ...string) []string {
	list = slices.Clone(list)
	for _, m := range more {
		if !slices.Contains(list, m) {
			list = append(list, m)
		}
	}
	return list
}

func dropLogin(name string) func(*Grant) error {
	return func(g *Grant) error {
		g.Logins = slices.DeleteFunc(slices.Clone(g.Logins), func(l string) bool { return l == name })
		return nil
	}
}

const longestWait = 30 * time.Minute
