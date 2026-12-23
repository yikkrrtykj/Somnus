package feishubot

import (
	"context"
	"errors"
	"sort"
	"strings"
)

// Chat resolution errors (the group is configured by name).
var (
	ErrChatNotFound  = errors.New("feishu_chat_not_found")
	ErrChatAmbiguous = errors.New("feishu_chat_ambiguous")
)

// Request is a command for this Workspace.
type Request struct {
	MessageID string
	Command   string
	Kind      string
}

// MaxSeen bounds the remembered message ids.
const MaxSeen = 10000

// Poller turns a group's recent messages into this Workspace's commands.
// The first successful read only remembers what is already there, so a
// restart never replays an old command (V1 process_polled_messages).
type Poller struct {
	API   API
	Chat  string // group name or chat id
	Event string // the Workspace's event name

	chatID string
	ready  bool
	seen   map[string]bool
	order  []string
}

// ChatID is the resolved group ("" until resolved).
func (p *Poller) ChatID() string { return p.chatID }

func (p *Poller) resolve(ctx context.Context) error {
	if p.chatID != "" {
		return nil
	}
	id, err := ResolveChat(ctx, p.API, p.Chat)
	if err == nil {
		p.chatID = id
	}
	return err
}

// ResolveChat returns the oc_ id of chat, an id or the exact name of one
// group the app is in.
func ResolveChat(ctx context.Context, api API, chat string) (string, error) {
	if IsChatID(chat) {
		return chat, nil
	}
	chats, err := api.Chats(ctx)
	if err != nil {
		return "", err
	}
	want := strings.TrimSpace(chat)
	var match []Chat
	for _, c := range chats {
		if c.ID != "" && strings.EqualFold(strings.TrimSpace(c.Name), want) {
			match = append(match, c)
		}
	}
	switch len(match) {
	case 0:
		return "", ErrChatNotFound
	case 1:
		return match[0].ID, nil
	}
	return "", ErrChatAmbiguous
}

func (p *Poller) reserve(id string) bool {
	if p.seen == nil {
		p.seen = map[string]bool{}
	}
	if p.seen[id] {
		return false
	}
	p.seen[id] = true
	p.order = append(p.order, id)
	for len(p.order) > MaxSeen {
		delete(p.seen, p.order[0])
		p.order = p.order[1:]
	}
	return true
}

// Poll reads the group once and returns the new commands for this
// Workspace, oldest first. A failed read forgets the resolved group, so a
// renamed or re-created group is found again.
func (p *Poller) Poll(ctx context.Context) ([]Request, error) {
	if err := p.resolve(ctx); err != nil {
		return nil, err
	}
	msgs, err := p.API.Messages(ctx, p.chatID)
	if err != nil {
		if !IsChatID(p.Chat) {
			p.chatID = ""
		}
		return nil, err
	}
	sort.SliceStable(msgs, func(i, j int) bool { return msgs[i].CreateTime < msgs[j].CreateTime })
	var out []Request
	for _, m := range msgs {
		if m.ID == "" {
			continue
		}
		if !p.ready {
			p.reserve(m.ID)
			continue
		}
		if !m.Addressed() || !p.reserve(m.ID) {
			continue
		}
		cmd, ok := Route(m.Command(), p.Event)
		if !ok {
			continue
		}
		out = append(out, Request{MessageID: m.ID, Command: cmd, Kind: Kind(cmd)})
	}
	p.ready = true
	return out, nil
}
