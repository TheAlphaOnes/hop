//go:build linux || darwin

package machine

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/TheAlphaOnes/hop/internal/agents"
	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/sandbox"
	"github.com/TheAlphaOnes/hop/internal/store"
)

// findAgent fails now, and not in the output of a job that seems to run.
func (c *visit) findAgent(req proto.Request) error {
	if req.Agent == nil {
		return nil
	}
	if _, own := req.Env["PATH"]; own || sandbox.HasProgram(req.Agent.Name, c.grant.Read, c.grant.Mode == ModeFull) {
		return nil
	}
	return proto.NewProblem(proto.Unavailable, "%s is not on this machine, or hop can't find it; its owner can install it, and then run `hop allow %s` there", req.Agent.Name, req.Agent.Name)
}

// useAgent turns what was asked into a command, and fills in the record.
func (c *visit) useAgent(req *proto.Request, rec *proto.Record, folder string) error {
	a := *req.Agent
	h, known := agents.All[a.Name]
	switch {
	case !known:
		return proto.NewProblem(proto.BadRequest, "hop %s can start %s, but not %q; use a command for other agents", proto.Hop, strings.Join(agents.Names(), " and "), a.Name)
	case strings.TrimSpace(a.Task) == "" || strings.ContainsRune(a.Task+a.Model, 0):
		return proto.NewProblem(proto.BadRequest, "the agent needs a task")
	case strings.HasPrefix(a.Model, "-"):
		return proto.NewProblem(proto.BadRequest, "bad model %q", a.Model)
	case a.Budget < 0 || a.Budget > 0 && a.Name != "claude":
		return proto.NewProblem(proto.BadRequest, "only claude can keep to a budget")
	case req.Host && c.grant.Mode != ModeFull:
		return proto.NewProblem(proto.Forbidden, "agents only work in the sandbox")
	case len(req.Command) > 0:
		return proto.NewProblem(proto.BadRequest, "an agent or a command, not both")
	}
	rec.Agent, rec.Task, rec.Thread, rec.Talk = a.Name, a.Task, req.ID, agents.TalkID(a.Name, req.ID)
	if a.Chat != "" {
		if err := c.findChat(&a, rec, folder); err != nil {
			return err
		}
	}
	if a.Continue != "" {
		old, err := c.mine(a.Continue)
		switch {
		case err != nil:
			return err
		case old.Agent != a.Name:
			return proto.NewProblem(proto.BadRequest, "%s was not a job of %s", a.Continue, a.Name)
		case old.Lives():
			return proto.NewProblem(proto.BadRequest, "%s still works on it", a.Continue)
		}
		rec.Thread, rec.Branch, req.Dir = old.Thread, old.Branch, old.Dir
		rec.Talk = old.Talk
		if rec.Talk == "" { // a job from before hop 0.7
			rec.Talk = agents.TalkID(a.Name, old.Thread)
		}
		if old.Branch != "" { // the copy of the repository, if git made it
			if c.grant.Mode == ModeFull {
				folder = "/"
			}
			if top, prefix, ok := repositoryOf(old.Dir, folder); ok {
				copied := filepath.Join(top+"."+strings.ReplaceAll(old.Branch, "/", "-"), prefix)
				if st, err := os.Stat(copied); err == nil && st.IsDir() {
					req.Dir = copied
				}
			}
		}
	} else if a.Branch {
		if req.Dir == "" || req.Dir == "." || req.Dir == folder {
			return proto.NewProblem(proto.BadRequest, "a branch needs a repository in a folder of the shared folder; name it with dir")
		}
		rec.Branch = proto.BranchOf(req.ID)
	}
	base := ""
	brought := slices.ContainsFunc(h.Keys, func(k string) bool { _, own := req.Env[k]; return own })
	// With full rights, it can also use what the user of the machine is logged in with.
	if !brought && (c.grant.Mode != ModeFull || c.checkLogins([]string{a.Name}) == nil) {
		if !slices.Contains(req.Logins, a.Name) {
			req.Logins = append(req.Logins, a.Name)
		}
		base = "http://" + sandbox.ProxyLater + "/" + a.Name
	}
	req.Command = h.Command(a, *rec, base)
	if a.Chat != "" {
		req.Command = agents.WithChat(a.Name, a.Chat, req.Command)
	}
	if rec.Branch != "" {
		req.Command = append(append(proto.Shell(agents.OnBranch), "sh", rec.Branch, a.Name), req.Command...)
	}
	return nil
}

// findChat checks the talk that an agent is to go on with, and names it by its whole path.
func (c *visit) findChat(a *proto.Agent, rec *proto.Record, folder string) error {
	id := agents.ChatID(a.Name, filepath.Base(a.Chat))
	switch {
	case a.Continue != "":
		return proto.NewProblem(proto.BadRequest, "an agent goes on with a job or with a chat, not both")
	case id == "" || !filepath.IsLocal(a.Chat):
		return proto.NewProblem(proto.BadRequest, "%q is not the name of a chat of %s in the shared folder", a.Chat, a.Name)
	}
	root, err := os.OpenRoot(folder)
	if err != nil {
		return err
	}
	defer root.Close()
	if st, err := root.Lstat(a.Chat); err != nil || !st.Mode().IsRegular() {
		return proto.NewProblem(proto.NotFound, "there is no chat %q in the shared folder", a.Chat)
	}
	a.Chat, a.Task = filepath.Join(folder, a.Chat), agents.Moved+a.Task
	if a.Name != "claude" { // which gives the talk a new id
		rec.Talk = id
	}
	return nil
}

// repositoryOf looks for the top of a repository, without starting git: its
// files belong to agents, and git would run what they put there.
func repositoryOf(dir, folder string) (top, prefix string, ok bool) {
	for top = dir; store.Inside(folder, top) && top != folder; top = filepath.Dir(top) {
		if _, err := os.Lstat(filepath.Join(top, ".git")); err == nil {
			prefix, err = filepath.Rel(top, dir)
			return top, prefix, err == nil
		}
	}
	return "", "", false
}

func (c *visit) checkLogins(names []string) error {
	for _, n := range names {
		if _, known := agents.All[n]; !known {
			return proto.NewProblem(proto.BadRequest, "there is no login for %q", n)
		}
		if _, ok := agents.LoadLogin(n); !ok || !slices.Contains(c.grant.Logins, n) {
			return proto.NewProblem(proto.Forbidden, "%s has no login on this machine; its owner can run `hop login %s` there", n, n)
		}
	}
	return nil
}
