// Package feishubot is the Feishu self-built app that answers commands in
// the alert group (V1 feishu-ws-client.py and the bridge's
// handle_bot_query; #235): it reads the group's recent messages, picks the
// ones that @ the bot with this event's name, and replies with inspection
// cards.
package feishubot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Hosts. The request host is always one of these constants, so a
// configured value can never point the server at another address (SSRF).
const (
	HostFeishu = "https://open.feishu.cn"
	HostLark   = "https://open.larksuite.com"
)

var (
	appIDPattern     = regexp.MustCompile(`^cli_[A-Za-z0-9]{8,64}$`)
	appSecretPattern = regexp.MustCompile(`^[A-Za-z0-9]{16,128}$`)
	chatIDPattern    = regexp.MustCompile(`^oc_[A-Za-z0-9]{8,64}$`)
	messageIDPattern = regexp.MustCompile(`^om_[A-Za-z0-9_-]{8,128}$`)
)

// ValidAppID reports whether s looks like a self-built app id (cli_...).
func ValidAppID(s string) bool { return appIDPattern.MatchString(s) }

// ValidateAppSecret rejects a malformed app secret before it is sealed.
func ValidateAppSecret(s string) error {
	if !appSecretPattern.MatchString(strings.TrimSpace(s)) {
		return errors.New("feishu app secret must be 16-128 letters or digits")
	}
	return nil
}

// IsChatID reports whether s is a group's chat id (oc_...) rather than its
// name.
func IsChatID(s string) bool { return chatIDPattern.MatchString(s) }

// API is what the bot needs from Feishu.
type API interface {
	Chats(ctx context.Context) ([]Chat, error)
	Messages(ctx context.Context, chatID string) ([]Message, error)
	Reply(ctx context.Context, messageID string, card map[string]any) error
	// Send posts card to a group. Feishu posts requests with the same id
	// (up to 50 characters) once within an hour.
	Send(ctx context.Context, chatID, id string, card map[string]any) error
}

// Chat is a group the app is in.
type Chat struct {
	ID   string `json:"chat_id"`
	Name string `json:"name"`
}

// Error is a refused or failed Feishu call. It carries Feishu's code and
// message, never a token or secret.
type Error struct {
	Op   string
	HTTP int
	Code int
	Msg  string
	// Cause is the transport error when there was no answer. It may name
	// the address, so it is for errors.As only and never printed.
	Cause error
	// Unsent: the request never left this host.
	Unsent bool
}

func (e *Error) Unwrap() error { return e.Cause }

func (e *Error) Error() string {
	if e.HTTP != 0 && e.HTTP != http.StatusOK {
		return fmt.Sprintf("feishu %s: HTTP %d code %d %s", e.Op, e.HTTP, e.Code, e.Msg)
	}
	return fmt.Sprintf("feishu %s: code %d %s", e.Op, e.Code, e.Msg)
}

// Client calls the Feishu open API as the app (tenant access token).
type Client struct {
	base      string
	appID     string
	appSecret string
	// http reads; post sends each request over a connection of its own: one
	// kept open is dead once the site changes over to another Internet
	// line, and what is sent on it is lost.
	http, post *http.Client
	now        func() time.Time

	mu      sync.Mutex
	token   string
	expires time.Time
}

// MaxResponse bounds a Feishu response body.
const MaxResponse = 4 << 20

// New returns a client for Feishu (lark false) or Lark.
func New(lark bool, appID, appSecret string, timeout time.Duration) *Client {
	base := HostFeishu
	if lark {
		base = HostLark
	}
	return newClient(base, appID, appSecret, timeout)
}

func newClient(base, appID, appSecret string, timeout time.Duration) *Client {
	client := func(reuse bool) *http.Client {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.MaxResponseHeaderBytes = 16 << 10
		tr.DisableKeepAlives = !reuse
		return &http.Client{Timeout: timeout, Transport: tr,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	return &Client{base: base, appID: appID, appSecret: strings.TrimSpace(appSecret), now: time.Now, http: client(true), post: client(false)}
}

type envelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
	// tenant_access_token answers at the top level.
	Token  string `json:"tenant_access_token"`
	Expire int    `json:"expire"`
}

func (c *Client) call(ctx context.Context, op, method, path string, body any, auth bool) (envelope, error) {
	var env envelope
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return env, err
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return env, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	if auth {
		tok, err := c.Token(ctx)
		if err != nil {
			return env, err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	hc := c.http
	if method == http.MethodPost {
		hc = c.post
	}
	var sent atomic.Bool
	req = req.WithContext(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { sent.Store(true) }}))
	resp, err := hc.Do(req)
	if err != nil {
		// The next read starts on a new connection.
		hc.CloseIdleConnections()
		return env, &Error{Op: op, Msg: "request failed", Cause: err, Unsent: !sent.Load()}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponse+1))
	if err != nil || len(raw) > MaxResponse {
		return env, &Error{Op: op, HTTP: resp.StatusCode, Msg: "response unreadable"}
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return env, &Error{Op: op, HTTP: resp.StatusCode, Msg: "response not JSON"}
	}
	if resp.StatusCode != http.StatusOK || env.Code != 0 {
		if auth && (env.Code == 99991663 || env.Code == 99991668 || resp.StatusCode == http.StatusUnauthorized) {
			c.mu.Lock()
			c.token = ""
			c.mu.Unlock()
		}
		return env, &Error{Op: op, HTTP: resp.StatusCode, Code: env.Code, Msg: clip(env.Msg, 200)}
	}
	return env, nil
}

// Token returns a cached tenant access token, renewed two minutes before it
// expires.
func (c *Client) Token(ctx context.Context) (string, error) {
	c.mu.Lock()
	if c.token != "" && c.now().Before(c.expires) {
		t := c.token
		c.mu.Unlock()
		return t, nil
	}
	c.mu.Unlock()
	env, err := c.call(ctx, "token", http.MethodPost, "/open-apis/auth/v3/tenant_access_token/internal",
		map[string]string{"app_id": c.appID, "app_secret": c.appSecret}, false)
	if err != nil {
		return "", err
	}
	if env.Token == "" {
		return "", &Error{Op: "token", Msg: "no token in response"}
	}
	life := time.Duration(env.Expire) * time.Second
	if life <= 0 {
		life = time.Hour
	}
	c.mu.Lock()
	c.token, c.expires = env.Token, c.now().Add(life-2*time.Minute)
	c.mu.Unlock()
	return env.Token, nil
}

// MaxChatPages bounds the group listing.
const MaxChatPages = 20

// Chats lists the groups the app is in.
func (c *Client) Chats(ctx context.Context) ([]Chat, error) {
	var out []Chat
	page := ""
	for i := 0; i < MaxChatPages; i++ {
		q := url.Values{"page_size": {"100"}}
		if page != "" {
			q.Set("page_token", page)
		}
		env, err := c.call(ctx, "chats", http.MethodGet, "/open-apis/im/v1/chats?"+q.Encode(), nil, true)
		if err != nil {
			return nil, err
		}
		var d struct {
			Items     []Chat `json:"items"`
			HasMore   bool   `json:"has_more"`
			PageToken string `json:"page_token"`
		}
		if err := json.Unmarshal(env.Data, &d); err != nil {
			return nil, &Error{Op: "chats", Msg: "unexpected data"}
		}
		out = append(out, d.Items...)
		if !d.HasMore || d.PageToken == "" {
			break
		}
		page = d.PageToken
	}
	return out, nil
}

// PageSize is how many recent messages one poll reads (V1: 50).
const PageSize = 50

// Messages returns the group's newest messages.
func (c *Client) Messages(ctx context.Context, chatID string) ([]Message, error) {
	q := url.Values{"container_id_type": {"chat"}, "container_id": {chatID},
		"sort_type": {"ByCreateTimeDesc"}, "page_size": {strconv.Itoa(PageSize)}}
	env, err := c.call(ctx, "messages", http.MethodGet, "/open-apis/im/v1/messages?"+q.Encode(), nil, true)
	if err != nil {
		return nil, err
	}
	var d struct {
		Items []apiMessage `json:"items"`
	}
	if err := json.Unmarshal(env.Data, &d); err != nil {
		return nil, &Error{Op: "messages", Msg: "unexpected data"}
	}
	out := make([]Message, 0, len(d.Items))
	for _, m := range d.Items {
		out = append(out, m.message())
	}
	return out, nil
}

// Reply answers messageID with an interactive card.
func (c *Client) Reply(ctx context.Context, messageID string, card map[string]any) error {
	if !messageIDPattern.MatchString(messageID) {
		return &Error{Op: "reply", Msg: "invalid message id"}
	}
	content, err := json.Marshal(card)
	if err != nil {
		return err
	}
	_, err = c.call(ctx, "reply", http.MethodPost, "/open-apis/im/v1/messages/"+url.PathEscape(messageID)+"/reply",
		map[string]string{"msg_type": "interactive", "content": string(content)}, true)
	return err
}

// Send posts an interactive card to the group chatID (oc_ id).
func (c *Client) Send(ctx context.Context, chatID, id string, card map[string]any) error {
	if !IsChatID(chatID) {
		return &Error{Op: "send", Msg: "invalid chat id"}
	}
	content, err := json.Marshal(card)
	if err != nil {
		return err
	}
	body := map[string]string{"receive_id": chatID, "msg_type": "interactive", "content": string(content)}
	if id != "" {
		body["uuid"] = id
	}
	_, err = c.call(ctx, "send", http.MethodPost, "/open-apis/im/v1/messages?receive_id_type=chat_id", body, true)
	return err
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}
