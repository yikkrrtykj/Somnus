package feishubot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/websocket"
)

// The long connection (V1 feishu-ws-client.py, lark.ws.Client): Feishu
// pushes card button callbacks over an outbound websocket, so the server
// needs no public address. The app must choose "使用长连接接收" for events
// and callbacks and subscribe card.action.trigger in the Feishu console,
// as V1 required.

// CardAction is one card button press.
type CardAction struct {
	AppID     string
	Operator  string // open_id of who pressed
	MessageID string // the card's message
	ChatID    string
	Value     map[string]string
}

// CardHandler answers a press with the callback response (a toast and/or
// a replacement card), or nil for an empty answer.
type CardHandler func(ctx context.Context, a CardAction) map[string]any

// Long connection timings (the SDK defaults; the server may change the
// ping interval in its pong).
const (
	defaultPingInterval = 2 * time.Minute
	longConnMinBackoff  = 5 * time.Second
	longConnMaxBackoff  = 2 * time.Minute
	longConnDialTimeout = 15 * time.Second
	maxFramePayload     = 1 << 20
	maxFrameParts       = 16
	// pongGrace is added to two ping intervals: Feishu answers every ping,
	// so a longer silence means the connection is dead even though TCP has
	// not noticed (NAT entry gone, line switched).
	pongGrace = 30 * time.Second
)

// LongConn keeps one app's long connection open until its context ends.
type LongConn struct {
	Lark          bool
	AppID, Secret string
	Handle        CardHandler
	// Warn logs a state change once (never the secret).
	Warn func(msg string, args ...any)

	base  string // tests
	grace time.Duration
	http  *http.Client
	dial  func(ctx context.Context, wsURL string) (frameConn, error)
}

// frameConn is a websocket that carries binary frames (tests replace it).
type frameConn interface {
	Read() ([]byte, error)
	Write([]byte) error
	Close() error
	SetReadDeadline(time.Time) error
}

type wsConn struct{ c *websocket.Conn }

func (w wsConn) Read() ([]byte, error) {
	var b []byte
	err := websocket.Message.Receive(w.c, &b)
	return b, err
}
func (w wsConn) Write(b []byte) error { return websocket.Message.Send(w.c, b) }
func (w wsConn) Close() error         { return w.c.Close() }

func (w wsConn) SetReadDeadline(t time.Time) error { return w.c.SetReadDeadline(t) }

func dialWS(ctx context.Context, wsURL string) (frameConn, error) {
	cfg, err := websocket.NewConfig(wsURL, "https://open.feishu.cn")
	if err != nil {
		return nil, err
	}
	c, err := cfg.DialContext(ctx)
	if err != nil {
		return nil, err
	}
	c.MaxPayloadBytes = maxFramePayload
	return wsConn{c}, nil
}

func (l *LongConn) warn(msg string, args ...any) {
	if l.Warn != nil {
		l.Warn(msg, args...)
	}
}

// Run connects, serves and reconnects until ctx ends.
func (l *LongConn) Run(ctx context.Context) {
	back := longConnMinBackoff
	lastErr := ""
	for ctx.Err() == nil {
		started := time.Now()
		err := l.serve(ctx)
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) > 5*time.Minute {
			back = longConnMinBackoff
		}
		msg := "closed"
		if err != nil {
			msg = err.Error()
		}
		if msg != lastErr {
			lastErr = msg
			l.warn("feishu bot: long connection lost, reconnecting", "app_id", l.AppID, "error", msg)
		}
		wait := back + time.Duration(rand.Int64N(int64(back/2)+1))
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		back = min(back*2, longConnMaxBackoff)
	}
}

type endpointResp struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data struct {
		URL          string       `json:"URL"`
		ClientConfig clientConfig `json:"ClientConfig"`
	} `json:"data"`
}

type clientConfig struct {
	PingInterval int `json:"PingInterval"`
}

// endpoint asks Feishu for a connection address.
func (l *LongConn) endpoint(ctx context.Context) (string, time.Duration, error) {
	base := l.base
	if base == "" {
		base = HostFeishu
		if l.Lark {
			base = HostLark
		}
	}
	hc := l.http
	if hc == nil {
		hc = &http.Client{Timeout: longConnDialTimeout}
	}
	raw, _ := json.Marshal(map[string]string{"AppID": l.AppID, "AppSecret": l.Secret})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/callback/ws/endpoint", bytes.NewReader(raw))
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("locale", "zh")
	resp, err := hc.Do(req)
	if err != nil {
		return "", 0, &Error{Op: "ws_endpoint", Msg: "request failed"}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponse))
	if err != nil {
		return "", 0, &Error{Op: "ws_endpoint", HTTP: resp.StatusCode, Msg: "response unreadable"}
	}
	var e endpointResp
	if err := json.Unmarshal(body, &e); err != nil {
		return "", 0, &Error{Op: "ws_endpoint", HTTP: resp.StatusCode, Msg: "response not JSON"}
	}
	if resp.StatusCode != http.StatusOK || e.Code != 0 || e.Data.URL == "" {
		return "", 0, &Error{Op: "ws_endpoint", HTTP: resp.StatusCode, Code: e.Code, Msg: clip(e.Msg, 200)}
	}
	u, err := url.Parse(e.Data.URL)
	if err != nil || (u.Scheme != "wss" && !(l.base != "" && u.Scheme == "ws")) {
		return "", 0, &Error{Op: "ws_endpoint", Msg: "unexpected connection address"}
	}
	ping := defaultPingInterval
	if e.Data.ClientConfig.PingInterval > 0 {
		ping = time.Duration(e.Data.ClientConfig.PingInterval) * time.Second
	}
	return e.Data.URL, ping, nil
}

// serve runs one connection until it fails or ctx ends.
func (l *LongConn) serve(ctx context.Context) error {
	wsURL, ping, err := l.endpoint(ctx)
	if err != nil {
		return err
	}
	u, _ := url.Parse(wsURL)
	service, _ := strconv.ParseInt(u.Query().Get("service_id"), 10, 32)
	dial := l.dial
	if dial == nil {
		dial = dialWS
	}
	dctx, cancel := context.WithTimeout(ctx, longConnDialTimeout)
	conn, err := dial(dctx, wsURL)
	cancel()
	if err != nil {
		return &Error{Op: "ws_connect", Msg: "connection failed"}
	}
	cctx, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		<-cctx.Done()
		_ = conn.Close()
	}()
	var wmu sync.Mutex
	write := func(f *Frame) error {
		wmu.Lock()
		defer wmu.Unlock()
		return conn.Write(f.Marshal())
	}
	pingEvery := make(chan time.Duration, 1)
	go func() {
		t := time.NewTimer(0)
		defer t.Stop()
		d := ping
		for {
			select {
			case <-cctx.Done():
				return
			case nd := <-pingEvery:
				d = nd
			case <-t.C:
				f := &Frame{Service: int32(service), Method: frameControl, Headers: []FrameHeader{{hdrType, "ping"}}}
				if write(f) != nil {
					stop()
					return
				}
				t.Reset(d)
			}
		}
	}()
	parts := map[string][][]byte{}
	interval := ping
	grace := pongGrace
	if l.grace > 0 {
		grace = l.grace
	}
	for {
		_ = conn.SetReadDeadline(time.Now().Add(2*interval + grace))
		raw, err := conn.Read()
		if err != nil {
			if cctx.Err() != nil && ctx.Err() == nil {
				return errors.New("ping failed")
			}
			return &Error{Op: "ws_read", Msg: "connection closed"}
		}
		f, err := UnmarshalFrame(raw)
		if err != nil {
			continue
		}
		switch f.Method {
		case frameControl:
			if f.Header(hdrType) == "pong" && len(f.Payload) > 0 {
				var cc clientConfig
				if json.Unmarshal(f.Payload, &cc) == nil && cc.PingInterval > 0 {
					// Until the timer picks the new interval up, the
					// previous one may still be running.
					interval = max(interval, time.Duration(cc.PingInterval)*time.Second)
					select {
					case pingEvery <- time.Duration(cc.PingInterval) * time.Second:
					default:
					}
				}
			}
		case frameData:
			payload := f.Payload
			if sum := f.headerInt(hdrSum); sum > 1 {
				payload = combine(parts, f.Header(hdrMessageID), sum, f.headerInt(hdrSeq), f.Payload)
				if payload == nil {
					continue
				}
			}
			go l.answer(cctx, write, f, payload)
		}
	}
}

// combine collects the parts of a split message; it returns the whole
// payload once every part arrived.
func combine(parts map[string][][]byte, id string, sum, seq int, p []byte) []byte {
	if id == "" || sum > maxFrameParts || seq < 0 || seq >= sum {
		return nil
	}
	if len(parts) > 64 {
		clear(parts)
	}
	cur := parts[id]
	if len(cur) != sum {
		cur = make([][]byte, sum)
	}
	cur[seq] = append([]byte(nil), p...)
	parts[id] = cur
	total := 0
	for _, c := range cur {
		if c == nil {
			return nil
		}
		total += len(c)
	}
	delete(parts, id)
	if total > maxFramePayload {
		return nil
	}
	return bytes.Join(cur, nil)
}

type frameResponse struct {
	Code    int               `json:"code"`
	Headers map[string]string `json:"headers"`
	Data    []byte            `json:"data,omitempty"`
}

// answer handles one data frame and writes the response frame back.
func (l *LongConn) answer(ctx context.Context, write func(*Frame) error, f *Frame, payload []byte) {
	start := time.Now()
	var data []byte
	if a, ok := parseCardAction(f.Header(hdrType), payload); ok && l.Handle != nil {
		if rsp := l.Handle(ctx, a); rsp != nil {
			data, _ = json.Marshal(rsp)
		}
	}
	out := *f
	out.Headers = append([]FrameHeader(nil), f.Headers...)
	out.SetHeader(hdrBizRt, strconv.FormatInt(time.Since(start).Milliseconds(), 10))
	out.Payload, _ = json.Marshal(frameResponse{Code: http.StatusOK, Headers: map[string]string{}, Data: data})
	_ = write(&out)
}

// parseCardAction reads a card.action.trigger callback (schema 2.0) or an
// older card callback.
func parseCardAction(typ string, payload []byte) (CardAction, bool) {
	var p struct {
		Schema string `json:"schema"`
		Header struct {
			EventType string `json:"event_type"`
			AppID     string `json:"app_id"`
		} `json:"header"`
		Event struct {
			Operator struct {
				OpenID string `json:"open_id"`
			} `json:"operator"`
			Action struct {
				Value json.RawMessage `json:"value"`
			} `json:"action"`
			Context struct {
				MessageID string `json:"open_message_id"`
				ChatID    string `json:"open_chat_id"`
			} `json:"context"`
		} `json:"event"`
		// Older card callbacks put these at the top level.
		AppID     string `json:"app_id"`
		OpenID    string `json:"open_id"`
		MessageID string `json:"open_message_id"`
		ChatID    string `json:"open_chat_id"`
		Action    struct {
			Value json.RawMessage `json:"value"`
		} `json:"action"`
	}
	if json.Unmarshal(payload, &p) != nil {
		return CardAction{}, false
	}
	var a CardAction
	var value json.RawMessage
	switch {
	case p.Schema == "2.0" && p.Header.EventType == "card.action.trigger":
		a = CardAction{AppID: p.Header.AppID, Operator: p.Event.Operator.OpenID, MessageID: p.Event.Context.MessageID, ChatID: p.Event.Context.ChatID}
		value = p.Event.Action.Value
	case typ == "card" && len(p.Action.Value) > 0:
		a = CardAction{AppID: p.AppID, Operator: p.OpenID, MessageID: p.MessageID, ChatID: p.ChatID}
		value = p.Action.Value
	default:
		return CardAction{}, false
	}
	var raw map[string]any
	if json.Unmarshal(value, &raw) != nil {
		return CardAction{}, false
	}
	a.Value = map[string]string{}
	for k, v := range raw {
		if s, ok := v.(string); ok && len(k) <= 32 && len(s) <= 256 {
			a.Value[k] = strings.TrimSpace(s)
		}
	}
	return a, true
}
