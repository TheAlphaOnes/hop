// Package agents knows the coding agents that hop can start by itself, and keeps
// the keys that the owner gave for them.
package agents

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/store"
)

// harness is a coding agent that hop can start by itself, without a person.
type harness struct {
	api  string
	May  func(method, path string) bool
	Keys []string // variables with which a client brings a key of its own
	// Env sends the program to the proxy, with a token in place of the key.
	Env     func(base, token, key string) map[string]string
	Command func(a proto.Agent, r proto.Record, base string) []string
}

// Browser is the program that gives an agent a browser, as an MCP server.
const Browser = "agent-browser"

// browserVariables are those that Codex must pass on, because it gives an MCP
// server only what it is told to. Claude Code gives all.
const browserVariables = `["AGENT_BROWSER_SESSION","AGENT_BROWSER_EXECUTABLE_PATH","AGENT_BROWSER_ARGS","AGENT_BROWSER_SOCKET_DIR",` +
	`"AGENT_BROWSER_NO_VERSION_CHECK","TMPDIR","HTTP_PROXY","HTTPS_PROXY","NO_PROXY","http_proxy","https_proxy","no_proxy"]`

// server is an MCP server that hop gives to an agent, started with "mcp".
type server struct {
	name, program string
	variables     string // for Codex, as above
	patience      string // seconds that Codex waits for an answer
}

func servers(a proto.Agent) (all []server) {
	if a.Browser {
		all = append(all, server{name: "browser", program: Browser, variables: browserVariables})
	}
	if a.Machines { // wait_for_job takes up to half an hour
		all = append(all, server{name: "hop", program: store.Program(), variables: `["HOP_HOME","` + proto.DepthVariable + `"]`, patience: "1900"})
	}
	return all
}

func under(path, folder string) bool { return path == folder || strings.HasPrefix(path, folder+"/") }

var All = map[string]harness{
	"claude": {
		api: "https://api.anthropic.com",
		May: func(method, path string) bool {
			return method == "POST" && (path == "/v1/messages" || path == "/v1/messages/count_tokens") ||
				method == "GET" && under(path, "/v1/models") && !strings.Contains(path, "..")
		},
		Keys: []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"},
		Env: func(base, token, key string) map[string]string {
			env := map[string]string{"ANTHROPIC_BASE_URL": base, "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1"}
			if strings.HasPrefix(key, "sk-ant-oat") { // of `claude setup-token`
				env["CLAUDE_CODE_OAUTH_TOKEN"] = token
			} else {
				env["ANTHROPIC_API_KEY"] = token
			}
			return env
		},
		// The sandbox of hop is what holds it, and nobody is there to answer.
		Command: func(a proto.Agent, r proto.Record, _ string) []string {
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
			if own := servers(a); len(own) > 0 {
				all := make([]string, len(own))
				for i, s := range own {
					all[i] = `"` + s.name + `":{"command":` + strconv.Quote(s.program) + `,"args":["mcp"]}`
				}
				c = append(c, "--mcp-config", `{"mcpServers":{`+strings.Join(all, ",")+`}}`)
			}
			switch {
			case a.Continue != "":
				c = append(c, "--resume", r.Talk)
			case a.Chat != "": // the one that was sent stays as it is, and this is a new one
				c = append(c, "--resume", a.Chat, "--fork-session", "--session-id", r.Talk)
			default:
				c = append(c, "--session-id", r.Talk)
			}
			return append(c, "--", a.Task)
		},
	},
	"codex": {
		api: "https://api.openai.com",
		May: func(method, path string) bool {
			return method == "POST" && (path == "/v1/responses" || path == "/v1/responses/compact") ||
				method == "GET" && (path == "/v1/responses" || path == "/v1/models") // the first is a WebSocket
		},
		Keys: []string{"CODEX_API_KEY", "OPENAI_API_KEY"},
		Env: func(base, token, _ string) map[string]string {
			return map[string]string{"OPENAI_BASE_URL": base + "/v1", "OPENAI_API_KEY": token, "CODEX_API_KEY": token}
		},
		Command: func(a proto.Agent, r proto.Record, base string) []string {
			c := []string{"codex", "exec"}
			switch {
			case r.Talk != "":
				c = append(c, "resume", r.Talk)
			case a.Continue != "":
				c = append(c, "resume", "--last") // of the folder that it works in
			}
			c = append(c, "--dangerously-bypass-approvals-and-sandbox", "--skip-git-repo-check")
			if a.Model != "" {
				c = append(c, "-m", a.Model)
			}
			if a.JSON {
				c = append(c, "--json")
			}
			for _, s := range servers(a) {
				is := "mcp_servers." + s.name + "."
				c = append(c, "-c", is+"command="+strconv.Quote(s.program), "-c", is+`args=["mcp"]`, "-c", is+"env_vars="+s.variables)
				if s.patience != "" {
					c = append(c, "-c", is+"tool_timeout_sec="+s.patience)
				}
			}
			if base != "" {
				c = append(c, "-c", `openai_base_url="`+base+`/v1"`)
			}
			return append(c, "--", a.Task)
		},
	},
}

func Names() []string {
	var names []string
	for n := range All {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

// threadID makes the UUID that Claude Code wants from the id of a session.
func threadID(session string) string {
	h := sha256.Sum256([]byte("hop " + session))
	h[6], h[8] = h[6]&0x0f|0x80, h[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", h[:4], h[4:6], h[6:8], h[8:10], h[10:16])
}

// OnBranch gives an agent a copy of the repository beside it, with a branch. The
// branch is in the repository too, so git fetch finds it there. What the agent
// did not commit is committed at the end. All of it runs in the sandbox.
const OnBranch = `branch=$1 name=$2; shift 2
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
