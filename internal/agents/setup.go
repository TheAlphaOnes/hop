package agents

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/TheAlphaOnes/hop/internal/store"
)

// Client is an agent on this computer that can use the machines, with the tools
// of `hop mcp` and with the skill. All paths begin in the home folder.
type Client struct {
	ID, Name string
	skills   string // folder

	// Some have a command to add tools:
	add func(exe string) []string
	has func(ctx context.Context, program, home string) bool
	// The others have a file:
	config string
	list   string // where its servers are, if not in mcpServers
	server func(exe string) any
}

func (c Client) servers() string { return cmp.Or(c.list, "mcpServers") }

// zedConfig is in the home folder, where Zed looks on each system.
func zedConfig() string {
	if runtime.GOOS == "windows" {
		return "AppData/Roaming/Zed/settings.json"
	}
	return ".config/zed/settings.json"
}

func knowsHop(ctx context.Context, program, _ string) bool {
	return exec.CommandContext(ctx, program, "mcp", "get", "hop").Run() == nil
}

func fileHas(expression string, paths ...string) func(context.Context, string, string) bool {
	re := regexp.MustCompile(expression)
	return func(_ context.Context, _, home string) bool {
		return slices.ContainsFunc(paths, func(p string) bool {
			b, err := os.ReadFile(filepath.Join(home, p))
			return err == nil && re.Match(b)
		})
	}
}

type stdio struct {
	Type    string   `json:"type,omitempty"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
	Tools   []string `json:"tools,omitempty"`
}

func plainServer(exe string) any { return stdio{Command: exe, Args: []string{"mcp"}} }

// Clients are those that `hop setup` knows.
var Clients = []Client{
	{ID: "claude", Name: "Claude Code", skills: ".claude/skills", has: knowsHop,
		add: func(exe string) []string { return []string{"mcp", "add", "--scope", "user", "hop", "--", exe, "mcp"} }},
	{ID: "codex", Name: "Codex", skills: ".agents/skills", has: knowsHop,
		add: func(exe string) []string { return []string{"mcp", "add", "hop", "--", exe, "mcp"} }},
	{ID: "opencode", Name: "OpenCode", skills: ".agents/skills",
		has: fileHas(`"hop"\s*:`, ".config/opencode/opencode.json", ".config/opencode/opencode.jsonc"),
		add: func(exe string) []string { return []string{"mcp", "add", "--global", "hop", "--", exe, "mcp"} }},
	{ID: "gemini", Name: "Gemini CLI", skills: ".agents/skills",
		has: fileHas(`"hop"\s*:`, ".gemini/settings.json"),
		add: func(exe string) []string { return []string{"mcp", "add", "-s", "user", "hop", exe, "mcp"} }},
	{ID: "cursor", Name: "Cursor", skills: ".cursor/skills", config: ".cursor/mcp.json", server: plainServer},
	{ID: "windsurf", Name: "Windsurf", skills: ".codeium/windsurf/skills", config: ".codeium/windsurf/mcp_config.json", server: plainServer},
	{ID: "copilot", Name: "GitHub Copilot", skills: ".copilot/skills", config: ".copilot/mcp-config.json",
		server: func(exe string) any { return stdio{"stdio", exe, []string{"mcp"}, []string{"*"}} }},
	{ID: "zed", Name: "Zed", skills: ".agents/skills", config: zedConfig(), list: "context_servers", server: plainServer},
}

func ClientIDs() []string {
	var ids []string
	for _, c := range Clients {
		ids = append(ids, c.ID)
	}
	return ids
}

func FindClient(id string) (Client, error) {
	for _, c := range Clients {
		if c.ID == id {
			return c, nil
		}
	}
	return Client{}, fmt.Errorf("hop can't set up %q; it knows %s. For others, the command of the MCP server is `hop mcp`, and `hop skill` prints the skill", id, strings.Join(ClientIDs(), ", "))
}

// Installed says whether this computer has the agent.
func (c Client) Installed() bool {
	if c.add != nil {
		_, err := exec.LookPath(c.ID)
		return err == nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	st, err := os.Stat(filepath.Dir(filepath.Join(home, c.config)))
	return err == nil && st.IsDir()
}

func (c Client) HasTools(ctx context.Context) bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	if c.add == nil {
		return hasServer(filepath.Join(home, c.config), c.servers())
	}
	program, err := exec.LookPath(c.ID)
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return c.has(ctx, program, home)
}

// AddTools lets the agent start `hop mcp` with this program.
func (c Client) AddTools(ctx context.Context, exe string) error {
	if !c.Installed() {
		return fmt.Errorf("%s is not installed here", c.Name)
	}
	if c.add == nil {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		return editConfig(filepath.Join(home, c.config), c.servers(), c.server(exe))
	}
	out, err := exec.CommandContext(ctx, c.ID, c.add(exe)...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s did not take it: %s", c.Name, cmpText(string(out), err))
	}
	return nil
}

func cmpText(out string, err error) string {
	if out = strings.TrimSpace(out); out != "" {
		return out
	}
	return err.Error()
}

func (c Client) SkillPath() (string, error) {
	home, err := os.UserHomeDir()
	return filepath.Join(home, c.skills, "hop", "SKILL.md"), err
}

// HasSkill says whether it has this very text.
func (c Client) HasSkill(skill []byte) bool {
	path, err := c.SkillPath()
	if err != nil {
		return false
	}
	b, err := os.ReadFile(path)
	return err == nil && bytes.Equal(b, skill)
}

func (c Client) InstallSkill(skill []byte) (string, error) {
	path, err := c.SkillPath()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if st, err := os.Lstat(path); err == nil && !st.Mode().IsRegular() {
		return "", errors.New(path + " is not a file of hop")
	}
	return path, store.WriteAtomic(path, skill, 0o644)
}
