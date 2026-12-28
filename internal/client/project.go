package client

// Taking a project along: a snapshot of the repository here goes to a folder of
// its own on a machine, with git and normal sessions. work.go brings it back.

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"

	"github.com/TheAlphaOnes/hop/internal/keys"
	"github.com/TheAlphaOnes/hop/internal/proto"
	"github.com/TheAlphaOnes/hop/internal/store"
)

// GitHelper is the name under which git starts hop for hop:// addresses.
const GitHelper = "git-remote-hop"

// LinkGitHelper gives this program the name of the helper, in a folder. git finds
// it there when the folder is in PATH.
func LinkGitHelper(folder string) (link string, err error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	link = filepath.Join(folder, GitHelper)
	if runtime.GOOS == "windows" {
		// Links to a name need special rights there. This one is to the
		// file, so it is made again after an update of hop.
		link += ".exe"
		if err := os.Remove(link); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		err = os.Link(exe, link)
	} else {
		err = os.Symlink(exe, link)
	}
	if errors.Is(err, os.ErrExist) {
		err = nil
	}
	return link, err
}

// withHelper gives git a way to hop:// addresses for one command, also when the
// user never ran `hop git`, and tells the helper which --home this is.
func withHelper() (done func(), env []string, err error) {
	// Under the home of hop, because Windows can't link to a file on another drive.
	folder, err := os.MkdirTemp(store.Home, "git-")
	if err != nil {
		return nil, nil, err
	}
	done = func() { os.RemoveAll(folder) }
	if _, err := LinkGitHelper(folder); err != nil {
		done()
		return nil, nil, err
	}
	return done, []string{"PATH=" + folder + string(os.PathListSeparator) + os.Getenv("PATH"), "HOP_HOME=" + store.Home}, nil
}

// repository is the git repository here that has a folder.
type repository struct{ top, prefix string }

func findRepository(ctx context.Context, folder string) (repository, error) {
	if _, err := exec.LookPath("git"); err != nil {
		return repository{}, errors.New("git is not on this computer; install it first")
	}
	out, err := git(ctx, folder, nil, "rev-parse", "--show-toplevel", "--show-prefix")
	if err != nil {
		return repository{}, fmt.Errorf("%s is not in a git repository; run `git init` there first\n%w", absolute(folder), err)
	}
	top, prefix, _ := strings.Cut(out, "\n")
	return repository{top, strings.TrimSuffix(prefix, "\n")}, nil
}

func absolute(folder string) string {
	if abs, err := filepath.Abs(folder); err == nil {
		return abs
	}
	return folder
}

// git runs git here, and gives what it printed. The error has what git said.
func git(ctx context.Context, folder string, env []string, args ...string) (string, error) {
	return gitWith(ctx, folder, env, nil, args...)
}

func gitWith(ctx context.Context, folder string, env []string, input []byte, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", folder}, args...)...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdin = bytes.NewReader(input)
	var out, complaints bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &complaints
	if err := cmd.Run(); err != nil {
		why := strings.TrimSpace(complaints.String())
		if why == "" {
			why = err.Error()
		}
		return out.String(), errors.New(why)
	}
	return out.String(), nil
}

// line is git for an answer of one line.
func line(ctx context.Context, folder string, env []string, args ...string) (string, error) {
	out, err := git(ctx, folder, env, args...)
	return strings.TrimSuffix(out, "\n"), err
}

// RepositoryName gives the name of the repository of a folder, if there is one.
func RepositoryName(ctx context.Context, folder string) (string, bool) {
	r, err := findRepository(ctx, folder)
	return filepath.Base(r.top), err == nil
}

// Project is a repository here as it is now, ready to be sent.
type Project struct {
	repository
	Name    string
	commit  string
	changed int  // files that are not committed
	born    bool // there is a commit
}

// TakeProject makes a commit of all that is not ignored in the repository of a
// folder, also what is not committed. The index, the files and the branches of the
// user stay as they are.
func TakeProject(ctx context.Context, folder string) (*Project, error) {
	r, err := findRepository(ctx, folder)
	if err != nil {
		return nil, err
	}
	p := &Project{repository: r, Name: filepath.Base(r.top)}
	tmp, err := os.MkdirTemp("", "hop-index-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	index, err := line(ctx, r.top, nil, "rev-parse", "--git-path", "index")
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(index) {
		index = filepath.Join(r.top, index)
	}
	own := filepath.Join(tmp, "index")
	if err := copyIndex(index, own); err != nil {
		return nil, err
	}
	env := []string{"GIT_INDEX_FILE=" + own}
	if _, err := git(ctx, r.top, env, "add", "-A"); err != nil {
		return nil, fmt.Errorf("could not take %s along: %w", p.Name, err)
	}
	tree, err := line(ctx, r.top, env, "write-tree")
	if err != nil {
		return nil, fmt.Errorf("could not take %s along: %w", p.Name, err)
	}

	env = []string{"GIT_AUTHOR_NAME=hop", "GIT_AUTHOR_EMAIL=hop@hop.invalid", "GIT_COMMITTER_NAME=hop", "GIT_COMMITTER_EMAIL=hop@hop.invalid"}
	commit := []string{"commit-tree", "--no-gpg-sign", "-m", "Files of " + p.Name + ", as hop sent them", tree}
	list := []string{"ls-tree", "-r", "-z", "--name-only", tree}
	head, err := line(ctx, r.top, nil, "rev-parse", "-q", "--verify", "HEAD^{commit}")
	if p.born = err == nil; p.born {
		headTree, err := line(ctx, r.top, nil, "rev-parse", head+"^{tree}")
		if err != nil {
			return nil, err
		}
		if tree == headTree {
			p.commit = head
			return p, nil
		}
		// With the date of HEAD, the same files give the same commit again.
		date, err := line(ctx, r.top, nil, "log", "-1", "--no-show-signature", "--format=@%ct +0000", head)
		if err != nil {
			return nil, err
		}
		env = append(env, "GIT_AUTHOR_DATE="+date, "GIT_COMMITTER_DATE="+date)
		commit = append(commit, "-p", head)
		list = []string{"diff-tree", "-r", "-z", "--name-only", headTree, tree}
	}
	names, err := git(ctx, r.top, nil, list...)
	if err != nil {
		return nil, err
	}
	p.changed = strings.Count(names, "\x00")
	p.commit, err = line(ctx, r.top, env, commit...)
	return p, err
}

// copyIndex keeps the time of the index. With a newer one, git would take a file
// that changed in the same moment for one that did not.
func copyIndex(from, to string) error {
	st, err := os.Stat(from)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	data, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	if err := os.WriteFile(to, data, 0o600); err != nil {
		return err
	}
	return os.Chtimes(to, st.ModTime(), st.ModTime())
}

// String says what goes along.
func (p *Project) String() string {
	s := "took " + p.Name + " along"
	if p.changed == 0 {
		return s
	}
	kind, files, are := "changed ", "files", "are"
	if !p.born {
		kind = ""
	}
	if p.changed == 1 {
		files, are = "file", "is"
	}
	return fmt.Sprintf("%s, with %d %s%s that %s not committed", s, p.changed, kind, files, are)
}

var notInName = regexp.MustCompile(`[^A-Za-z0-9._-]`)

// folder is where a project lives on a machine. It is the same each time, so that
// ignored files such as node_modules stay, and another for each computer.
func (p *Project) folder(t Target) (string, error) {
	key, err := keys.ReadPrivateKey(t.key)
	if err != nil {
		return "", err
	}
	name := strings.TrimLeft(notInName.ReplaceAllString(p.Name, "-"), "-.")
	if name == "" {
		name = "project"
	}
	sum := sha256.Sum256(append([]byte(key.Public().(ed25519.PublicKey)), p.top...))
	return fmt.Sprintf("here/%s-%x", name[:min(len(name), 40)], sum[:4]), nil
}

// checkOut brings the folder on the machine to what was sent. Ignored files stay.
// Agents can write there, so it must be the real folder and no link that leads
// elsewhere, and git is told where the files are, not asked.
const checkOut = `top=$(pwd -P)/$1
cd -- "$1" && [ "$(pwd -P)" = "$top" ] && [ -d .git ] && [ ! -L .git ] || { echo "$1 is not a folder that hop made" >&2; exit 1; }
git --git-dir=.git --work-tree=. checkout -q --force --detach "$2" &&
git --git-dir=.git --work-tree=. clean -fdq && mkdir -p -- "./$3"`

// sending keeps two that go to the same folder at once from disturbing each
// other, such as two agents that an MCP client starts together.
var sending sync.Map

// Send brings the project to a machine, and gives the folder to start in there.
func (p *Project) Send(ctx context.Context, t Target) (string, error) {
	folder, err := p.folder(t)
	if err != nil {
		return "", err
	}
	done, env, err := withHelper()
	if err != nil {
		return "", err
	}
	defer done()
	lock, _ := sending.LoadOrStore(t.Name+"/"+folder, &sync.Mutex{})
	lock.(*sync.Mutex).Lock()
	defer lock.(*sync.Mutex).Unlock()
	_, err = git(ctx, p.top, env, "-c", "push.pushOption=", "push", "--quiet", "--no-verify", "--no-signed", "--no-follow-tags", "--no-recurse-submodules",
		"hop://"+t.Name+"/"+folder, "+"+p.commit+":refs/hop/sent")
	if err == nil {
		_, err = onMachine(ctx, t, checkOut, folder, p.commit, p.prefix)
	}
	if err != nil {
		return "", fmt.Errorf("could not send %s to %s:\n%w", p.Name, t.Name, err)
	}
	return path.Join(folder, p.prefix), nil
}

// onMachine runs a short script in the shared folder of a machine.
func onMachine(ctx context.Context, t Target, script string, args ...string) (string, error) {
	return onMachineWith(ctx, t, nil, script, args...)
}

// onMachineWith also gives the script something to read.
func onMachineWith(ctx context.Context, t Target, input []byte, script string, args ...string) (string, error) {
	var out, complaints strings.Builder
	req := proto.Request{Op: "start", Command: append(append(proto.Shell(script), "sh"), args...), Aside: true, Keep: int(KeepLost.Seconds()), Input: input != nil}
	r := NewRemote(t, req, func(f proto.Frame) error {
		out.Write(f.Out)
		complaints.Write(f.Err)
		return nil
	})
	if input != nil {
		go func() {
			if _, err := r.Write(input); err == nil {
				r.CloseInput()
			}
		}()
	}
	end, err := r.Run(ctx)
	switch {
	case ctx.Err() != nil:
		r.Stop()
		return "", ctx.Err()
	case err != nil:
		return "", err
	case end.Reason != proto.EndExit || end.Code != 0:
		return "", errors.New(proto.Printable(strings.TrimSpace(complaints.String() + "\n" + end.String())))
	}
	return out.String(), nil
}

// sentRef is where this computer keeps what a branch of an agent started from.
func sentRef(branch string) string { return "refs/hop/sent/" + strings.TrimPrefix(branch, "hop/") }

// Remember keeps what was sent for a job of an agent, so that git does not delete
// it, and `hop fetch --apply` knows where the agent began. It is called before the
// agent starts, and also says when it could not start in this folder.
func (p *Project) Remember(ctx context.Context, job string) error {
	// An agent on a branch gets only what is committed, so its folder must be in it.
	if _, err := git(ctx, p.top, nil, "rev-parse", "-q", "--verify", p.commit+":"+strings.TrimSuffix(p.prefix, "/")); p.prefix != "" && err != nil {
		return errors.New("no file in this folder goes along, so an agent can't start here; start it from another folder")
	}
	_, err := git(ctx, p.top, nil, "update-ref", sentRef(proto.BranchOf(job)), p.commit)
	return err
}

const awaitBranch = `cd -- "$1" || exit
n=0
until git rev-parse -q --verify "refs/heads/$2" >/dev/null || [ $n -ge 100 ]; do sleep 0.1; n=$((n+1)); done`

// StartAgent starts an agent on the project that was sent, and returns once it has
// its branch: what is sent next can't be taken for what this one got.
func (p *Project) StartAgent(ctx context.Context, t Target, req proto.Request) (string, error) {
	if err := p.Remember(ctx, req.ID); err != nil {
		return "", err
	}
	id, err := StartJob(ctx, t.Name, req)
	if err == nil {
		onMachine(ctx, t, awaitBranch, req.Dir, proto.BranchOf(id)) // the job runs, with or without this
	}
	return id, err
}
