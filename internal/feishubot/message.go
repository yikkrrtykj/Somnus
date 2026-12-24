package feishubot

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// Message is one group message as the bot needs it.
type Message struct {
	ID         string
	ChatID     string
	Type       string
	SenderType string
	Content    string
	CreateTime int64
	Mentions   []Mention
}

// Mention is an @ in a message: Key is the placeholder in the text
// (@_user_1).
type Mention struct {
	Key  string
	ID   string
	Name string
}

type apiMessage struct {
	ID         string `json:"message_id"`
	ChatID     string `json:"chat_id"`
	MsgType    string `json:"msg_type"`
	CreateTime string `json:"create_time"`
	Deleted    bool   `json:"deleted"`
	Sender     struct {
		SenderType string `json:"sender_type"`
	} `json:"sender"`
	Body struct {
		Content string `json:"content"`
	} `json:"body"`
	Mentions []struct {
		Key  string `json:"key"`
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"mentions"`
}

func (m apiMessage) message() Message {
	ct, _ := strconv.ParseInt(m.CreateTime, 10, 64)
	out := Message{ID: m.ID, ChatID: m.ChatID, Type: m.MsgType, SenderType: m.Sender.SenderType, Content: m.Body.Content, CreateTime: ct}
	if m.Deleted {
		out.Type = "deleted"
	}
	for _, x := range m.Mentions {
		out.Mentions = append(out.Mentions, Mention{Key: x.Key, ID: x.ID, Name: x.Name})
	}
	return out
}

// Text is the message's text ("" for other message types).
func (m Message) Text() string {
	if m.Type != "text" {
		return ""
	}
	var c struct {
		Text string `json:"text"`
	}
	if json.Unmarshal([]byte(m.Content), &c) != nil {
		return ""
	}
	return c.Text
}

// Addressed reports whether a person sent the message as text and @
// someone in it (V1 should_handle_message: ordinary group chatter, and the
// app's own replies, are ignored).
func (m Message) Addressed() bool {
	switch strings.ToLower(m.SenderType) {
	case "app", "bot":
		return false
	}
	return m.Type == "text" && len(m.Mentions) > 0
}

var placeholder = regexp.MustCompile(`@_user_\d+`)

// MaxCommand bounds the command text kept from a message.
const MaxCommand = 200

// Command is the text without its @ placeholders, whitespace collapsed
// (V1 extract_command).
func (m Message) Command() string {
	text := m.Text()
	for _, x := range m.Mentions {
		if x.Key != "" {
			text = strings.ReplaceAll(text, x.Key, " ")
		}
	}
	text = placeholder.ReplaceAllString(text, " ")
	return clip(strings.Join(strings.Fields(text), " "), MaxCommand)
}

// Route strips this event's name from the front of a command (V1
// route_event_command). The name must be the whole leading word or words,
// followed by whitespace, one of ":", "：", "-", or right away by a command
// word ("SG网络巡检"), so "SG" never matches "SG2". A command for another event answers ok=false. With no event name
// every command is this Workspace's.
func Route(command, event string) (string, bool) {
	text := strings.Join(strings.Fields(command), " ")
	event = strings.Join(strings.Fields(event), " ")
	if event == "" {
		return text, true
	}
	if len(text) < len(event) || !strings.EqualFold(text[:len(event)], event) {
		return "", false
	}
	rest := text[len(event):]
	if rest == "" {
		return "", true
	}
	r := []rune(rest)[0]
	if !unicode.IsSpace(r) && r != ':' && r != '：' && r != '-' {
		if Kind(rest) == KindUnknown {
			return "", false
		}
		return rest, true
	}
	rest = strings.TrimSpace(rest)
	for _, sep := range []string{":", "：", "-"} {
		if strings.HasPrefix(rest, sep) {
			rest = strings.TrimSpace(strings.TrimPrefix(rest, sep))
			break
		}
	}
	return rest, true
}

// Command kinds.
const (
	KindHelp    = "help"
	KindNetwork = "network"
	KindFiber   = "fiber"
	KindUplink  = "uplink"
	KindPending = "pending"
	KindUnknown = "unknown"
)

// The V1 command words (handle_bot_query), compared case-insensitively.
var commandWords = map[string]string{
	"帮助": KindHelp, "help": KindHelp, "?": KindHelp, "？": KindHelp, "命令": KindHelp,
	"网络巡检": KindNetwork, "网络状态": KindNetwork, "状态": KindNetwork, "总览": KindNetwork,
	"离线设备": KindNetwork, "离线": KindNetwork, "掉线设备": KindNetwork,
	"check_network": KindNetwork, "check network": KindNetwork,
	"光功率巡检": KindFiber, "光模块巡检": KindFiber, "全网光功率": KindFiber,
	"check_fiber": KindFiber, "check fiber": KindFiber,
	"上联冗余巡检": KindUplink, "上联巡检": KindUplink, "冗余巡检": KindUplink,
	"check_uplinks": KindUplink, "check uplinks": KindUplink,
	"待删除设备": KindPending, "待删除": KindPending, "测试删除": KindPending, "pending delete": KindPending,
}

// Kind names the command (an empty command is help).
func Kind(command string) string {
	c := strings.ToLower(strings.Join(strings.Fields(command), " "))
	if c == "" {
		return KindHelp
	}
	if k, ok := commandWords[c]; ok {
		return k
	}
	return KindUnknown
}
