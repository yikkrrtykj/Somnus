package feishubot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRouteFollowsV1EventScope(t *testing.T) {
	cases := []struct {
		text, event, want string
		ok                bool
	}{
		{"SG 网络巡检", "SG", "网络巡检", true},
		{"sg：网络巡检", "SG", "网络巡检", true},
		{"SG - 网络巡检", "SG", "网络巡检", true},
		{"SG2 网络巡检", "SG", "", false},
		{"SG2网络巡检", "SG", "", false},
		{"SG网络巡检", "SG", "网络巡检", true},
		{"微博之夜光功率巡检", "微博之夜", "光功率巡检", true},
		{"微博之夜 光功率巡检", "微博之夜", "光功率巡检", true},
		{"微博之夜决赛光功率巡检", "微博之夜", "", false},
		{"微博之夜光功率", "微博之夜", "", false},
		{"IEM  Chengdu 光功率巡检", "IEM Chengdu", "光功率巡检", true},
		{"SG", "SG", "", true},
		{"网络巡检", "SG", "", false},
		{"网络巡检", "", "网络巡检", true},
	}
	for _, c := range cases {
		got, ok := Route(c.text, c.event)
		if got != c.want || ok != c.ok {
			t.Errorf("Route(%q, %q) = %q %v", c.text, c.event, got, ok)
		}
	}
}

func TestKindKnowsTheV1Words(t *testing.T) {
	for in, want := range map[string]string{
		"": KindHelp, "帮助": KindHelp, "HELP": KindHelp, "网络巡检": KindNetwork, "离线": KindNetwork,
		"Check  Network": KindNetwork, "光功率巡检": KindFiber, "上联巡检": KindUplink, "待删除设备": KindPending,
		"重启交换机": KindUnknown,
	} {
		if got := Kind(in); got != want {
			t.Errorf("Kind(%q) = %q, want %q", in, got, want)
		}
	}
}

func textMsg(id string, at int64, text string, mentions ...string) Message {
	raw, _ := json.Marshal(map[string]string{"text": text})
	m := Message{ID: id, Type: "text", SenderType: "user", Content: string(raw), CreateTime: at}
	for _, k := range mentions {
		m.Mentions = append(m.Mentions, Mention{Key: k})
	}
	return m
}

func TestMessageCommandStripsMentions(t *testing.T) {
	m := textMsg("om_1", 1, "@_user_1  SG   网络巡检 @_user_2", "@_user_1")
	if got := m.Command(); got != "SG 网络巡检" {
		t.Fatalf("command = %q", got)
	}
	if !m.Addressed() {
		t.Fatal("an @ text message is addressed")
	}
	m.SenderType = "app"
	if m.Addressed() {
		t.Fatal("the app's own message is not a command")
	}
	plain := textMsg("om_2", 1, "SG 网络巡检")
	if plain.Addressed() {
		t.Fatal("a message without an @ is ordinary chatter")
	}
}

type fakeAPI struct {
	chats    []Chat
	msgs     []Message
	err      error
	chatHits int
	replies  []string
}

func (f *fakeAPI) Chats(context.Context) ([]Chat, error) { f.chatHits++; return f.chats, nil }
func (f *fakeAPI) Messages(context.Context, string) ([]Message, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.msgs, nil
}
func (f *fakeAPI) Reply(_ context.Context, id string, _ map[string]any) error {
	f.replies = append(f.replies, id)
	return nil
}
func (f *fakeAPI) Send(_ context.Context, chat, _ string, _ map[string]any) error {
	f.replies = append(f.replies, "send:"+chat)
	return nil
}

func TestPollerSkipsHistoryThenRoutesNewCommands(t *testing.T) {
	api := &fakeAPI{chats: []Chat{{ID: "oc_aaaaaaaaaa", Name: "告警群"}, {ID: "oc_bbbbbbbbbb", Name: "别的群"}}}
	api.msgs = []Message{textMsg("om_old", 1, "@_user_1 SG 网络巡检", "@_user_1")}
	p := &Poller{API: api, Chat: " 告警群 ", Event: "SG"}
	got, err := p.Poll(context.Background())
	if err != nil || len(got) != 0 || p.ChatID() != "oc_aaaaaaaaaa" || !p.ready {
		t.Fatalf("first poll: %v %v %q", got, err, p.ChatID())
	}
	api.msgs = []Message{
		textMsg("om_c", 4, "@_user_1 SG 帮助", "@_user_1"),
		textMsg("om_old", 1, "@_user_1 SG 网络巡检", "@_user_1"),
		textMsg("om_b", 3, "@_user_1 SG2 网络巡检", "@_user_1"),
		textMsg("om_a", 2, "@_user_1 SG：光功率巡检", "@_user_1"),
		textMsg("om_d", 5, "SG 网络巡检"),
	}
	got, err = p.Poll(context.Background())
	if err != nil || len(got) != 2 || got[0].MessageID != "om_a" || got[0].Kind != KindFiber || got[1].Kind != KindHelp {
		t.Fatalf("second poll: %+v %v", got, err)
	}
	if got, _ := p.Poll(context.Background()); len(got) != 0 {
		t.Fatalf("a command is answered once: %+v", got)
	}
	if api.chatHits != 1 {
		t.Fatalf("the group is resolved once, got %d", api.chatHits)
	}
}

func TestPollerChatResolution(t *testing.T) {
	api := &fakeAPI{chats: []Chat{{ID: "oc_aaaaaaaaaa", Name: "群"}, {ID: "oc_bbbbbbbbbb", Name: "群"}}}
	if _, err := (&Poller{API: api, Chat: "群"}).Poll(context.Background()); !errors.Is(err, ErrChatAmbiguous) {
		t.Fatalf("two groups with the name: %v", err)
	}
	if _, err := (&Poller{API: api, Chat: "没有"}).Poll(context.Background()); !errors.Is(err, ErrChatNotFound) {
		t.Fatalf("no group: %v", err)
	}
	p := &Poller{API: api, Chat: "oc_cccccccccc"}
	if _, err := p.Poll(context.Background()); err != nil || api.chatHits != 2 || p.ChatID() != "oc_cccccccccc" {
		t.Fatalf("a chat id needs no listing: %v hits=%d", err, api.chatHits)
	}
	// A failed read forgets a group found by name, so it is looked up again.
	api.chats = []Chat{{ID: "oc_dddddddddd", Name: "新群"}}
	q := &Poller{API: api, Chat: "新群"}
	_, _ = q.Poll(context.Background())
	api.err = errors.New("boom")
	if _, err := q.Poll(context.Background()); err == nil || q.ChatID() != "" {
		t.Fatalf("failed read keeps chat %q", q.ChatID())
	}
}

func TestPollerForgetsOldestSeen(t *testing.T) {
	p := &Poller{}
	for i := 0; i < MaxSeen+3; i++ {
		p.reserve(fmt.Sprint(i))
	}
	if len(p.seen) != MaxSeen || p.seen["0"] || !p.seen[fmt.Sprint(MaxSeen+2)] {
		t.Fatalf("seen = %d", len(p.seen))
	}
}

func TestClientTokenMessagesAndReply(t *testing.T) {
	var tokens atomic.Int32
	var replyBody map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal":
			var in map[string]string
			_ = json.NewDecoder(r.Body).Decode(&in)
			if in["app_id"] != "cli_a1b2c3d4e5" || in["app_secret"] != "s3cretS3cretS3cret" {
				_, _ = io.WriteString(w, `{"code":10014,"msg":"app secret invalid"}`)
				return
			}
			tokens.Add(1)
			_, _ = io.WriteString(w, `{"code":0,"msg":"ok","tenant_access_token":"t-1","expire":7200}`)
		case r.Header.Get("Authorization") != "Bearer t-1":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"code":99991663,"msg":"token invalid"}`)
		case r.URL.Path == "/open-apis/im/v1/chats":
			_, _ = io.WriteString(w, `{"code":0,"data":{"items":[{"chat_id":"oc_aaaaaaaaaa","name":"告警群"}],"has_more":false}}`)
		case r.URL.Path == "/open-apis/im/v1/messages":
			if r.URL.Query().Get("container_id") != "oc_aaaaaaaaaa" || r.URL.Query().Get("sort_type") != "ByCreateTimeDesc" {
				t.Errorf("query %s", r.URL.RawQuery)
			}
			_, _ = io.WriteString(w, `{"code":0,"data":{"items":[{"message_id":"om_aaaaaaaaaa","msg_type":"text","create_time":"1700000000000",
				"sender":{"sender_type":"user"},"body":{"content":"{\"text\":\"@_user_1 SG 网络巡检\"}"},
				"mentions":[{"key":"@_user_1","id":"ou_x","name":"机器人"}]}]}}`)
		case r.URL.Path == "/open-apis/im/v1/messages/om_aaaaaaaaaa/reply":
			_ = json.NewDecoder(r.Body).Decode(&replyBody)
			_, _ = io.WriteString(w, `{"code":0,"data":{"message_id":"om_reply"}}`)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()
	c := newClient(srv.URL, "cli_a1b2c3d4e5", "s3cretS3cretS3cret", 5*time.Second)
	ctx := context.Background()
	chats, err := c.Chats(ctx)
	if err != nil || len(chats) != 1 || chats[0].Name != "告警群" {
		t.Fatalf("chats %+v %v", chats, err)
	}
	msgs, err := c.Messages(ctx, "oc_aaaaaaaaaa")
	if err != nil || len(msgs) != 1 || msgs[0].Command() != "SG 网络巡检" || msgs[0].CreateTime != 1700000000000 {
		t.Fatalf("messages %+v %v", msgs, err)
	}
	if err := c.Reply(ctx, "om_aaaaaaaaaa", HelpCard("zh-CN", "SG", Available, "")); err != nil {
		t.Fatal(err)
	}
	if replyBody["msg_type"] != "interactive" || !strings.Contains(replyBody["content"], "SG 网络巡检") {
		t.Fatalf("reply %+v", replyBody)
	}
	if tokens.Load() != 1 {
		t.Fatalf("token fetched %d times", tokens.Load())
	}
	if err := c.Reply(ctx, "../../x", nil); err == nil {
		t.Fatal("a malformed message id is refused")
	}
	bad := newClient(srv.URL, "cli_a1b2c3d4e5", "wrongwrongwrongwrong", 5*time.Second)
	_, err = bad.Chats(ctx)
	var fe *Error
	if !errors.As(err, &fe) || fe.Code != 10014 || strings.Contains(err.Error(), "wrongwrong") {
		t.Fatalf("refused token: %v", err)
	}
}

func TestValidators(t *testing.T) {
	if !ValidAppID("cli_a1b2c3d4e5f6") || ValidAppID("a1b2c3") || ValidAppID("cli_短") {
		t.Fatal("app id")
	}
	if ValidateAppSecret("abcDEF1234567890xyz") != nil || ValidateAppSecret("short") == nil || ValidateAppSecret("has space in it 1234") == nil {
		t.Fatal("app secret")
	}
	if !IsChatID("oc_a1b2c3d4e5") || IsChatID("告警群") {
		t.Fatal("chat id")
	}
}

func TestStackHealthFollowsV1(t *testing.T) {
	ok := Stack{Name: "core", Address: "10.0.0.1", Ring: 1, Members: []StackMember{{1, 1, 4}, {2, 4, 4}, {3, 2, 4}}}
	if !ok.IsStack() || !ok.Healthy() {
		t.Fatal("a ready stack is healthy")
	}
	if line := ok.line(zh); !strings.Contains(line, "3 成员") || !strings.Contains(line, "主控 1 / 备用 1 / 成员 1") || !strings.Contains(line, "环路冗余正常") {
		t.Fatalf("line %q", line)
	}
	single := Stack{Members: []StackMember{{1, 1, 4}}}
	if single.IsStack() {
		t.Fatal("a standalone switch is not a stack")
	}
	lost := Stack{Members: []StackMember{{1, 1, 4}}, Expected: 2}
	if !lost.IsStack() || lost.Healthy() || !strings.Contains(lost.line(zh), "成员数量由 2 变为 1") {
		t.Fatalf("a stack that lost a member: %q", lost.line(zh))
	}
	stale := ok
	stale.StaleFor = 7 * time.Minute
	if stale.Healthy() || stale.line(zh) != "• ⚪ **core (10.0.0.1)**：堆叠数据已超时 7 分钟没有更新，状态未知" {
		t.Fatalf("a stale read is not healthy: %q", stale.line(zh))
	}
	bad := Stack{Ring: 2, Members: []StackMember{{1, 2, 4}, {2, 2, 9}, {2, 3, 4}}}
	line := bad.line(zh)
	for _, want := range []string{"重复成员编号", "成员 2：已配置但未在线", "成员 2：角色非成员", "主控角色异常（当前 0 个）", "堆叠环不冗余"} {
		if !strings.Contains(line, want) {
			t.Errorf("missing %q in %q", want, line)
		}
	}
}

func cardBody(c map[string]any) (string, string) {
	h := c["header"].(map[string]any)
	b := c["body"].(map[string]any)["elements"].([]any)[0].(map[string]any)
	return h["title"].(map[string]any)["content"].(string), b["content"].(string)
}

func TestNetworkCardsSummaryOrderAndPages(t *testing.T) {
	n := Network{At: time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC), Devices: []Device{
		{Name: "b-sw", Address: "10.0.0.2", State: StateUp},
		{Name: "a-sw", Address: "10.0.0.1", State: StateDown},
		{Name: "c-sw", Address: "10.0.0.3", State: StateUnknown},
	}, Stacks: []Stack{{Name: "core", Address: "10.0.0.9", Members: []StackMember{{1, 1, 4}, {2, 2, 4}}}, {Name: "edge", Members: []StackMember{{1, 1, 4}}}}}
	cards := NetworkCards(n, "zh-CN", "SG", time.UTC)
	if len(cards) != 1 {
		t.Fatalf("%d cards", len(cards))
	}
	title, body := cardBody(cards[0])
	if title != "【SG】 网络巡检" || cards[0]["header"].(map[string]any)["template"] != "orange" {
		t.Fatalf("title %q", title)
	}
	for _, want := range []string{"巡检时间：2026-12-18 10:00:00", "网络可达：**1 台**", "网络离线：**1 台**", "状态未知：**1 台**", "设备合计：**3 台**", "思科堆叠：**1 组**（异常 0 组）"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	if a, c, b := strings.Index(body, "a-sw"), strings.Index(body, "c-sw"), strings.Index(body, "b-sw"); !(a < c && c < b) {
		t.Fatalf("offline first, then unknown, then up:\n%s", body)
	}
	var many Network
	for i := 0; i < LinesPerCard*MaxCards+5; i++ {
		many.Devices = append(many.Devices, Device{Name: fmt.Sprintf("sw-%03d", i), State: StateUp})
	}
	cards = NetworkCards(many, "en-US", "", time.UTC)
	if len(cards) != MaxCards {
		t.Fatalf("%d cards", len(cards))
	}
	title, body = cardBody(cards[MaxCards-1])
	if title != fmt.Sprintf("Network inspection (%d/%d)", MaxCards, MaxCards) || !strings.Contains(body, "5 more not shown.") {
		t.Fatalf("last card %q %q", title, body)
	}
	if _, body := cardBody(NetworkCards(Network{}, "zh-CN", "", time.UTC)[0]); !strings.Contains(body, "暂无已监控的设备") {
		t.Fatalf("empty: %q", body)
	}
}

func TestHelpCardNamesTheEvent(t *testing.T) {
	_, body := cardBody(HelpCard("zh-CN", "SG", []string{KindNetwork}, Unknown("zh-CN")))
	if !strings.HasPrefix(body, "未识别这条命令") || !strings.Contains(body, "@机器人 SG 网络巡检 — 查看网络设备状态和堆叠健康") || strings.Contains(body, "光功率") {
		t.Fatalf("help %q", body)
	}
}
