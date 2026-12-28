package client

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strings"

	"github.com/TheAlphaOnes/hop/internal/proto"
)

var branchRe = regexp.MustCompile(`^hop/[0-9a-f]{12}$`)

// goodBranch and goodFolder check what a machine says before git gets it here.
// The machine may lie, and no name may become an option or lead elsewhere.
func goodBranch(s string) bool { return branchRe.MatchString(s) }

func goodFolder(s string) bool {
	return fs.ValidPath(s) && s != "." && !strings.HasPrefix(s, "-") && proto.Printable(s) == s && !strings.ContainsAny(s, "\n\t")
}

// repositoryThere finds the repository of a job, as a folder in the shared one.
const repositoryThere = `base=$(pwd -P) dir=$1
while [ ! -d "$dir" ] && [ "$dir" != "${dir%/*}" ]; do dir=${dir%/*}; done # a later send may have removed it
cd -- "$dir" || exit
top=$(git rev-parse --show-toplevel) || exit
case $top in
"$base"/*) printf %s "${top#"$base"/}" ;;
*) echo "the job worked outside of the shared folder, where hop can't fetch from" >&2; exit 1 ;;
esac`

// FetchWork brings the branch of a job into the repository of a folder here, and
// with apply also changes the files there as the job did. It gives text for people.
// The chat only comes along when it is wanted.
func FetchWork(ctx context.Context, machine, job, folder string, apply, chat bool) (string, error) {
	here, err := findRepository(ctx, folder)
	if err != nil {
		return "", err
	}
	t, err := FindMachine(machine)
	if err != nil {
		return "", err
	}
	all, err := ListSessions(ctx, machine)
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(all, func(r proto.Record) bool { return r.ID == job })
	if i < 0 {
		return "", proto.NewProblem(proto.NotFound, "there is no job %q on %s; see `hop jobs %s`", job, machine, machine)
	}
	rec := all[i]
	switch {
	case rec.Branch == "":
		return "", fmt.Errorf("job %s has no branch of its own, so there is nothing to fetch; agents get one with --here or --branch", job)
	case !goodBranch(rec.Branch):
		return "", fmt.Errorf("%s gave a branch with a strange name", machine)
	}
	there, err := onMachine(ctx, t, repositoryThere, rec.Dir)
	if err != nil {
		return "", fmt.Errorf("could not find the repository of job %s on %s: %w", job, machine, err)
	}
	if !goodFolder(there) {
		return "", fmt.Errorf("%s gave a folder with a strange name", machine)
	}
	note := ""
	if rec.Lives() {
		note = "the job still works; this is only what it committed so far\n"
	}
	if err := fetchBranch(ctx, here.top, machine, there, rec.Branch); err != nil {
		return "", fmt.Errorf("%scould not fetch %s:\n%w", note, rec.Branch, err)
	}
	text, err := report(ctx, here.top, machine, job, rec.Branch, apply)
	if err == nil && chat {
		var said string
		said, err = fetchChat(ctx, t, rec, folder)
		text += said
	}
	return proto.Printable(note + text), err
}

// fetchBranch takes only the branch, and nothing that could run code or go
// elsewhere. git refuses when the branch is checked out, or has commits of its own.
func fetchBranch(ctx context.Context, top, machine, there, branch string) error {
	helper, env, err := withHelper()
	if err != nil {
		return err
	}
	defer helper()
	ref := "refs/heads/" + branch
	_, err = git(ctx, top, env, "-c", "fetch.fsckObjects=true", "fetch", "--no-tags", "--no-prune", "--no-recurse-submodules", "--no-write-fetch-head",
		"--", "hop://"+machine+"/"+there, ref+":"+ref)
	return err
}

// appliedRef is where this computer keeps how far the files here have a branch.
func appliedRef(branch string) string {
	return "refs/hop/applied/" + strings.TrimPrefix(branch, "hop/")
}

// afterApplied leaves out what the files here got before, when the agent went on
// since then. Without anything new, all of it can be applied once more.
func afterApplied(ctx context.Context, top, base, ref, branch string) string {
	applied, err := line(ctx, top, nil, "rev-parse", "-q", "--verify", appliedRef(branch)+"^{commit}")
	if err != nil {
		return base
	}
	if tip, err := line(ctx, top, nil, "rev-parse", ref); err != nil || tip == applied {
		return base
	}
	return applied
}

// report tells what the branch changed since the agent began, and applies it.
func report(ctx context.Context, top, machine, job, branch string, apply bool) (string, error) {
	ref := "refs/heads/" + branch
	sent := true
	base, err := line(ctx, top, nil, "rev-parse", "-q", "--verify", sentRef(branch)+"^{commit}")
	if err == nil {
		base = afterApplied(ctx, top, base, ref, branch)
	} else {
		sent = false
		if base, err = line(ctx, top, nil, "merge-base", "HEAD", ref); err != nil {
			return "", fmt.Errorf("fetched %s, but it has nothing in common with this repository", branch)
		}
	}
	stat, err := git(ctx, top, nil, "diff", "--stat", "--no-color", "--no-ext-diff", base, ref, "--")
	if err != nil {
		return "", err
	}
	switch {
	case stat == "" && apply:
		return fmt.Sprintf("%s changed nothing, so nothing was changed here\n", branch), nil
	case stat == "":
		return fmt.Sprintf("its work is on the branch %s here; it changed nothing\n", branch), nil
	case !apply:
		return fmt.Sprintf("its work is on the branch %s here:\n%ssee it:   git diff %s..%s\ntake it:  hop fetch --apply %s %s\n",
			branch, stat, base[:12], branch, machine, job), nil
	}
	byHand := fmt.Sprintf("so nothing was changed; merge the branch %s by hand", branch)
	if _, err := git(ctx, top, nil, "merge-base", "--is-ancestor", base, ref); err != nil && sent {
		return "", errors.New("the job did not begin with what was sent for it, " + byHand)
	}
	// diff-tree is not changed by the settings of the user, such as colors.
	patch, err := git(ctx, top, nil, "diff-tree", "-p", "-r", "--binary", "--full-index", base, ref)
	if err != nil {
		return "", err
	}
	if _, err := gitWith(ctx, top, nil, []byte(patch), "apply", "--whitespace=nowarn", "-"); err != nil {
		return "", fmt.Errorf("the changes of %s don't fit the files here, %s\n%w", branch, byHand, err)
	}
	if _, err := git(ctx, top, nil, "update-ref", appliedRef(branch), ref); err != nil {
		return "", err
	}
	return fmt.Sprintf("changed the files here as %s did; nothing is committed:\n%s", branch, stat), nil
}
