package client

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/TheAlphaOnes/hop/internal/agents"
	"github.com/TheAlphaOnes/hop/internal/proto"
)

const defaultTask = "Go on with the work where it stopped, and finish it."

// Move is an agent that goes on elsewhere: with its chat, the project of a folder
// here, and what it is to do next.
type Move struct {
	Agent proto.Agent // Name can be empty: the agent of the newest chat
	Chat  string      // id, or empty for the newest one of the folder
}

const takeChat = `umask 077; mkdir -p -- "${1%/*}" && cat > "$1"`

// Start sends all of it to a machine, and starts the job. The text says what went along.
func (m Move) Start(ctx context.Context, t Target, folder string) (id, text string, err error) {
	chat, err := agents.FindChat(m.Agent.Name, m.Chat, folder)
	if err != nil {
		return "", "", err
	}
	data, err := chat.Read()
	if err != nil {
		return "", "", err
	}
	p, err := TakeProject(ctx, folder)
	if err != nil {
		return "", "", err
	}
	a := m.Agent
	if a.Task == "" {
		a.Task = defaultTask
	}
	a.Name, a.Branch = chat.Agent, true
	req := proto.Request{Op: "start", ID: proto.LongID(), Agent: &a}
	a.Chat = ".hop-chats/" + req.ID + "/" + filepath.Base(chat.Path)
	// Ask before anything is sent: a chat is private, and must not stay on a
	// machine that can't use it.
	if err := NewRemote(t, req, nil).checkAgent(ctx); err != nil {
		return "", "", err
	}
	if req.Dir, err = p.Send(ctx, t); err != nil {
		return "", "", err
	}
	if _, err := onMachineWith(ctx, t, data, takeChat, a.Chat); err != nil {
		return "", "", fmt.Errorf("could not send the chat to %s: %w", t.Name, err)
	}
	if id, err = p.StartAgent(ctx, t, req); err != nil {
		onMachine(context.WithoutCancel(ctx), t, `rm -f -- "$1"; rmdir -- "${1%/*}"`, a.Chat)
		return "", "", err
	}
	return id, fmt.Sprintf("%s, and the chat %s of %s", p, chat.ID, chat.Agent), nil
}

// fetchChat brings the talk of a job to this computer, so that a person can go on with it.
func fetchChat(ctx context.Context, t Target, rec proto.Record, folder string) (string, error) {
	if agents.ChatID("claude", rec.Talk+".jsonl") == "" && rec.Talk != "" {
		return "", fmt.Errorf("%s gave a chat with a strange name", t.Name)
	}
	where := `"cwd":"` + rec.Dir + `"`
	if rec.Branch != "" {
		where = "." + strings.ReplaceAll(rec.Branch, "/", "-") // its copy of the repository
	}
	out, err := onMachine(ctx, t, agents.PrintChat, rec.Agent, rec.Talk, where)
	if err != nil {
		return "", fmt.Errorf("could not get the chat from %s: %w", t.Name, err)
	}
	name, data, _ := strings.Cut(out, "\n")
	if id := agents.ChatID(rec.Agent, name); rec.Talk != "" && id != rec.Talk {
		return "", errors.New("the machine gave another chat")
	}
	chat, err := agents.SaveChat(rec.Agent, name, folder, []byte(data))
	if err != nil {
		return "", err
	}
	return "its chat is here too; go on with it in this folder:  " + chat.GoOn() + "\n", nil
}
