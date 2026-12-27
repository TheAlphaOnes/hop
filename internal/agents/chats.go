package agents

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/TheAlphaOnes/hop/internal/store"
)

// Chat is a talk with an agent. Each agent keeps one in a file of JSON lines.
type Chat struct {
	Agent string
	ID    string // of the agent, not of hop
	Path  string
	when  time.Time
}

// Moved is what an agent reads first on the machine, because its chat is full of
// paths of the computer where it began.
const Moved = "hop moved this conversation to another computer. The project is in the folder that you are in now, with everything that was not committed. " +
	"Older paths, running programs and files that git ignores are not here. Nobody can answer questions, so decide by yourself and say at the end what you did.\n\n"

const uuid = `[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`

// The names of the files. That of Codex has the day, which is also its folder.
var chatNames = map[string]*regexp.Regexp{
	"claude": regexp.MustCompile(`^(` + uuid + `)\.jsonl$`),
	"codex":  regexp.MustCompile(`^rollout-(\d{4})-(\d\d)-(\d\d)T[0-9-]+-(` + uuid + `)\.jsonl$`),
}

// ChatID gives the id of a talk from the name of its file, and "" for another file.
func ChatID(agent, name string) string {
	re := chatNames[agent]
	if re == nil {
		return ""
	}
	if m := re.FindStringSubmatch(name); m != nil {
		return m[len(m)-1]
	}
	return ""
}

// codexDay is the folder of a chat of Codex, in its folder with all of them.
func codexDay(name string) string {
	m := chatNames["codex"].FindStringSubmatch(name)
	return filepath.Join("sessions", m[1], m[2], m[3])
}

func homeOf(variable, folder string) string {
	if dir := os.Getenv(variable); dir != "" {
		return dir
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, folder)
}

func claudeHome() string { return homeOf("CLAUDE_CONFIG_DIR", ".claude") }
func codexHome() string  { return homeOf("CODEX_HOME", ".codex") }

var notInProject = regexp.MustCompile(`[^A-Za-z0-9]`)

// claudeProject is where Claude Code keeps the chats of a folder.
func claudeProject(folder string) string {
	return filepath.Join(claudeHome(), "projects", notInProject.ReplaceAllString(folder, "-"))
}

// FindChat gives the newest chat of a folder on this computer, or the one with this id
// from any folder. An empty agent means all that hop knows.
func FindChat(agent, id, folder string) (Chat, error) {
	folder, err := store.RealPath(folder)
	if err != nil {
		return Chat{}, err
	}
	var all []Chat
	for name := range chatNames {
		if agent != "" && agent != name {
			continue
		}
		pattern := filepath.Join(codexHome(), "sessions", "*", "*", "*", "rollout-*.jsonl")
		if name == "claude" {
			pattern = filepath.Join(claudeProject(folder), "*.jsonl")
			if id != "" {
				pattern = filepath.Join(claudeHome(), "projects", "*", "*.jsonl")
			}
		}
		files, _ := filepath.Glob(pattern)
		for _, f := range files {
			c := Chat{Agent: name, ID: ChatID(name, filepath.Base(f)), Path: f}
			st, err := os.Stat(f)
			if err != nil || c.ID == "" || id != "" && c.ID != id {
				continue
			}
			c.when = st.ModTime()
			all = append(all, c)
		}
	}
	slices.SortFunc(all, func(a, b Chat) int { return b.when.Compare(a.when) })
	for _, c := range all {
		if id != "" || c.Agent == "claude" || codexFolder(c.Path) == folder {
			return c, nil
		}
	}
	switch {
	case agent != "" && chatNames[agent] == nil:
		return Chat{}, fmt.Errorf("hop can move chats of %s, and not of %q", strings.Join(Names(), " and "), agent)
	case id != "":
		return Chat{}, fmt.Errorf("there is no chat %q on this computer", id)
	}
	return Chat{}, fmt.Errorf("no chat with an agent began in %s; go to the folder where it did, or name it with --chat <id>", folder)
}

// codexFolder reads where a chat of Codex began. Nothing for that of a helper,
// which Codex started by itself.
func codexFolder(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	first, err := bufio.NewReader(f).ReadBytes('\n')
	if err != nil {
		return ""
	}
	var meta struct {
		Payload struct {
			Cwd    string
			Source any
		}
	}
	if json.Unmarshal(first, &meta) != nil {
		return ""
	}
	if _, plain := meta.Payload.Source.(string); !plain && meta.Payload.Source != nil {
		return ""
	}
	return meta.Payload.Cwd
}

// Read gives the chat up to its last whole line, because the agent may write just now.
func (c Chat) Read() ([]byte, error) {
	b, err := os.ReadFile(c.Path)
	if err != nil {
		return nil, err
	}
	b = b[:bytes.LastIndexByte(b, '\n')+1]
	if len(b) == 0 {
		return nil, errors.New("the chat is empty")
	}
	return b, nil
}

// SaveChat keeps a chat that comes from a machine, where the agent here finds it from
// this folder. The machine may lie about all of it. One that is here already
// is only replaced by a longer one that begins with it.
func SaveChat(agent, name, folder string, data []byte) (Chat, error) {
	c := Chat{Agent: agent, ID: ChatID(agent, name)}
	if c.ID == "" {
		return c, errors.New("the machine gave a chat with a strange name")
	}
	if len(data) == 0 || data[len(data)-1] != '\n' {
		return c, errors.New("the machine gave a chat that is not whole")
	}
	for line := range bytes.Lines(data) {
		if !json.Valid(line) {
			return c, errors.New("the machine gave something that is not a chat")
		}
	}
	dir := ""
	if agent == "claude" {
		folder, err := store.RealPath(folder)
		if err != nil {
			return c, err
		}
		dir = claudeProject(folder)
	} else {
		dir = filepath.Join(codexHome(), codexDay(name))
	}
	c.Path = filepath.Join(dir, name)
	old, err := os.ReadFile(c.Path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return c, err
	case !bytes.HasPrefix(data, old[:bytes.LastIndexByte(old, '\n')+1]): // as Read, without a half last line
		return c, fmt.Errorf("this chat went on here too, so hop leaves it as it is: %s", c.Path)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return c, err
	}
	return c, store.WriteAtomic(c.Path, data, 0o600)
}

// GoOn is the command with which a person goes on with the chat.
func (c Chat) GoOn() string {
	if c.Agent == "codex" {
		return "codex resume " + c.ID
	}
	return "claude --resume " + c.ID
}

// TalkID is the id that Claude Code gets for the first job of a talk.
func TalkID(agent, thread string) string {
	if agent != "claude" {
		return "" // Codex chooses by itself
	}
	return threadID(thread)
}

// WithChat puts a chat that was sent where the agent looks for it, and takes the copy
// away in the end. For Codex, one there that went on differently is kept beside it.
func WithChat(agent, chat string, command []string) []string {
	if agent == "codex" {
		return append([]string{"/bin/sh", "-c", `chat=$1 dir=${CODEX_HOME:-$HOME/.codex}/$2; shift 2
to=$dir/${chat##*/}
mkdir -p "$dir" || exit
if [ -f "$to" ] && ! head -c "$(wc -c <"$to")" "$chat" | cmp -s - "$to"; then mv -f "$to" "$to.old"; fi
mv -f "$chat" "$to" && rmdir "${chat%/*}" || exit
exec "$@"`, "sh", chat, filepath.ToSlash(codexDay(filepath.Base(chat)))}, command...)
	}
	return append([]string{"/bin/sh", "-c", `chat=$1; shift
trap : INT TERM
"$@"
code=$?
rm -f "$chat"; rmdir "${chat%/*}"
exit $code`, "sh", chat}, command...)
}

// PrintChat prints the name of the file of a chat and then the chat, on the machine
// where the agent worked. Its arguments are the agent, the id or nothing, and a
// text that is in the folder in which it began.
const PrintChat = `show() { printf '%s\n' "${1##*/}"; cat -- "$1"; exit; }
if [ "$1" = claude ]; then
  for f in "${CLAUDE_CONFIG_DIR:-$HOME/.claude}"/projects/*/"$2".jsonl; do [ -f "$f" ] && show "$f"; done
else
  cd "${CODEX_HOME:-$HOME/.codex}/sessions" 2>/dev/null &&
  for f in $(ls -t */*/*/rollout-*"$2".jsonl 2>/dev/null); do
    [ -n "$2" ] || head -n 1 "$f" | grep -qF -- "$3" && show "$f"
  done
fi
echo "the chat of this job is not there" >&2; exit 1`
