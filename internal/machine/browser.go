//go:build linux || darwin

package machine

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"

	"github.com/TheAlphaOnes/hop/internal/agents"
	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/sandbox"
	"github.com/TheAlphaOnes/hop/internal/store"
)

// useBrowser prepares the browser of an agent. It runs in the session of the
// agent, so it has the same walls and the same end.
func (c *visit) useBrowser(req *proto.Request) error {
	if req.Agent == nil || !req.Agent.Browser {
		return nil
	}
	full := c.grant.Mode == ModeFull
	if !full && runtime.GOOS == "darwin" {
		return proto.NewProblem(proto.Unavailable, "the sandbox of a Mac has no browser yet; an agent gets one on Linux, or with full rights")
	}
	if _, own := req.Env["PATH"]; !own && !sandbox.HasProgram(agents.Browser, c.grant.Read, full) {
		return proto.NewProblem(proto.Unavailable, "%s is not on this machine, or hop can't find it; its owner can run `npm install -g %[1]s && %[1]s install --with-deps` and then `hop allow %[1]s` there", agents.Browser)
	}
	// Two agents of one user must not share a browser.
	env := map[string]string{"AGENT_BROWSER_SESSION": "hop-" + req.ID[:12]}
	if !full {
		chrome, found := chromeInside(c.grant.Read)
		if !found {
			return proto.NewProblem(proto.Unavailable, "the sandbox finds no Chrome on this machine; its owner can run `%s install --with-deps` and then `hop allow %[1]s` there", agents.Browser)
		}
		if chrome != "" {
			env["AGENT_BROWSER_EXECUTABLE_PATH"] = chrome
		}
		// Chrome can't build its own sandbox in that of hop, which holds it already.
		env["AGENT_BROWSER_ARGS"] = "--no-sandbox,--disable-dev-shm-usage"
		// Both make sockets, and the path of one must be short. /tmp belongs to
		// the session in each sandbox.
		env["AGENT_BROWSER_SOCKET_DIR"], env["TMPDIR"] = "/tmp/browser", "/tmp"
		env["AGENT_BROWSER_NO_VERSION_CHECK"] = "1" // it would ask Google
	}
	for name, value := range req.Env {
		env[name] = value
	}
	req.Env = env
	return nil
}

// browsersFolder is where agent-browser keeps the Chrome that it downloads.
func browsersFolder() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".agent-browser", "browsers")
}

// chromeInside finds a Chrome that the sandbox can read. The path is empty for one
// of the system, which agent-browser finds by itself.
func chromeInside(read []string) (path string, found bool) {
	var all []string
	for _, pattern := range []string{"chrome-*/chrome", "chrome-*/*/chrome"} {
		some, _ := filepath.Glob(filepath.Join(browsersFolder(), pattern))
		all = append(all, some...)
	}
	slices.Sort(all)
	for _, p := range slices.Backward(all) { // the newest first
		real, err := store.RealPath(p)
		if err == nil && slices.ContainsFunc(read, func(dir string) bool { return store.Inside(dir, real) }) {
			return real, true
		}
	}
	// Not chromium-browser: on Ubuntu that only tells to install a snap.
	return "", slices.ContainsFunc([]string{"google-chrome", "google-chrome-stable", "chromium"}, func(name string) bool {
		return sandbox.HasProgram(name, read, false)
	})
}
