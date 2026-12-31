package feishubot

import (
	"context"
	"encoding/json"
	"errors"
	"golang.org/x/net/websocket"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestFrameRoundTrip(t *testing.T) {
	f := &Frame{SeqID: 7, LogID: 9, Service: 33, Method: frameData,
		Headers: []FrameHeader{{hdrType, "event"}, {hdrMessageID, "m1"}}, PayloadType: "json", Payload: []byte(`{"a":1}`), LogIDNew: "x"}
	g, err := UnmarshalFrame(f.Marshal())
	if err != nil || g.SeqID != 7 || g.LogID != 9 || g.Service != 33 || g.Method != frameData ||
		g.Header(hdrType) != "event" || g.Header(hdrMessageID) != "m1" || string(g.Payload) != `{"a":1}` || g.LogIDNew != "x" || g.PayloadType != "json" {
		t.Fatalf("round trip: %+v %v", g, err)
	}
	// An unknown field is skipped; a truncated frame is refused.
	extra := append(f.Marshal(), appendBytes(nil, 15, []byte("future"))...)
	if g, err := UnmarshalFrame(extra); err != nil || g.Header(hdrType) != "event" {
		t.Fatalf("unknown field: %v", err)
	}
	raw := f.Marshal()
	if _, err := UnmarshalFrame(raw[:len(raw)-1]); err == nil {
		t.Fatal("a truncated frame was accepted")
	}
}

func TestCombineSplitPayload(t *testing.T) {
	parts := map[string][][]byte{}
	if p := combine(parts, "m", 2, 1, []byte("world")); p != nil {
		t.Fatal("whole before every part arrived")
	}
	if p := combine(parts, "m", 2, 0, []byte("hello ")); string(p) != "hello world" || len(parts) != 0 {
		t.Fatalf("combined %q", p)
	}
	if combine(parts, "m", 2, 5, []byte("x")) != nil || combine(parts, "", 2, 0, []byte("x")) != nil {
		t.Fatal("a bad part was accepted")
	}
}

func TestParseCardAction(t *testing.T) {
	second := `{"schema":"2.0","header":{"event_type":"card.action.trigger","app_id":"cli_a1"},"event":{"operator":{"open_id":"ou_1"},
		"action":{"value":{"action":"retire_keep","ws":"ev","key":"infra:k","token":"t","n":3},"tag":"button"},
		"context":{"open_message_id":"om_1","open_chat_id":"oc_1"}}}`
	a, ok := parseCardAction("event", []byte(second))
	if !ok || a.AppID != "cli_a1" || a.Operator != "ou_1" || a.MessageID != "om_1" || a.ChatID != "oc_1" ||
		a.Value["action"] != ActionKeep || a.Value["ws"] != "ev" || a.Value["n"] != "" {
		t.Fatalf("second: %+v %v", a, ok)
	}
	old := `{"app_id":"cli_a1","open_id":"ou_2","open_message_id":"om_2","open_chat_id":"oc_2","action":{"value":{"action":"retire_delete"}}}`
	if a, ok := parseCardAction("card", []byte(old)); !ok || a.Operator != "ou_2" || a.Value["action"] != ActionDelete {
		t.Fatalf("old: %+v %v", a, ok)
	}
	if _, ok := parseCardAction("event", []byte(`{"schema":"2.0","header":{"event_type":"im.message.receive_v1"}}`)); ok {
		t.Fatal("a message event read as a card press")
	}
}

// fakeConn is the websocket side of a test: frames the server pushes and
// frames the client writes.
type fakeConn struct {
	in     chan []byte
	out    chan []byte
	closed chan struct{}
}

func (c *fakeConn) Read() ([]byte, error) {
	select {
	case b := <-c.in:
		return b, nil
	case <-c.closed:
		return nil, errors.New("closed")
	}
}
func (c *fakeConn) Write(b []byte) error {
	select {
	case c.out <- b:
		return nil
	case <-c.closed:
		return errors.New("closed")
	}
}
func (c *fakeConn) SetReadDeadline(time.Time) error { return nil }
func (c *fakeConn) Close() error {
	select {
	case <-c.closed:
	default:
		close(c.closed)
	}
	return nil
}

// The client asks for an address with the app's credentials, pings, and
// answers a card press with the handler's response wrapped as Feishu
// expects (the request frame with biz_rt and a {code, data} payload).
func TestLongConnServesCardPress(t *testing.T) {
	var gotApp string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotApp = body["AppID"]
		if r.URL.Path != "/callback/ws/endpoint" || body["AppSecret"] != "sec" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"data":{"URL":"ws://feishu.test/ws?device_id=d&service_id=42","ClientConfig":{"PingInterval":60}}}`))
	}))
	defer srv.Close()
	conn := &fakeConn{in: make(chan []byte, 4), out: make(chan []byte, 4), closed: make(chan struct{})}
	var pressed CardAction
	l := &LongConn{AppID: "cli_a1", Secret: "sec", base: srv.URL, http: srv.Client(),
		dial: func(context.Context, string) (frameConn, error) { return conn, nil },
		Handle: func(_ context.Context, a CardAction) map[string]any {
			pressed = a
			return map[string]any{"toast": map[string]any{"type": "success", "content": "ok"}}
		}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = l.serve(ctx) }()

	read := func() *Frame {
		select {
		case b := <-conn.out:
			f, err := UnmarshalFrame(b)
			if err != nil {
				t.Fatal(err)
			}
			return f
		case <-time.After(5 * time.Second):
			t.Fatal("no frame from the client")
		}
		return nil
	}
	ping := read()
	if ping.Method != frameControl || ping.Header(hdrType) != "ping" || ping.Service != 42 || gotApp != "cli_a1" {
		t.Fatalf("ping: %+v app %q", ping, gotApp)
	}
	press := &Frame{SeqID: 5, Service: 42, Method: frameData, Headers: []FrameHeader{{hdrType, "event"}, {hdrMessageID, "msg1"}},
		Payload: []byte(`{"schema":"2.0","header":{"event_type":"card.action.trigger","app_id":"cli_a1"},"event":{"operator":{"open_id":"ou_9"},"action":{"value":{"action":"retire_keep"}}}}`)}
	conn.in <- press.Marshal()
	resp := read()
	if resp.SeqID != 5 || resp.Header(hdrMessageID) != "msg1" || resp.Header(hdrBizRt) == "" || pressed.Operator != "ou_9" {
		t.Fatalf("response frame: %+v pressed %+v", resp, pressed)
	}
	var fr frameResponse
	if err := json.Unmarshal(resp.Payload, &fr); err != nil || fr.Code != 200 || !strings.Contains(string(fr.Data), `"toast"`) {
		t.Fatalf("response payload: %s %v", resp.Payload, err)
	}
	// Any other event is acknowledged with no data.
	conn.in <- (&Frame{SeqID: 6, Service: 42, Method: frameData, Headers: []FrameHeader{{hdrType, "event"}},
		Payload: []byte(`{"schema":"2.0","header":{"event_type":"im.message.receive_v1"}}`)}).Marshal()
	other := read()
	fr = frameResponse{}
	_ = json.Unmarshal(other.Payload, &fr)
	if other.SeqID != 6 || fr.Code != 200 || len(fr.Data) != 0 {
		t.Fatalf("other event: %s", other.Payload)
	}
}

func TestLongConnEndpointRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"code":1000040343,"msg":"app not enabled for long connection"}`))
	}))
	defer srv.Close()
	l := &LongConn{AppID: "cli_a1", Secret: "sec", base: srv.URL, http: srv.Client()}
	err := l.serve(context.Background())
	var fe *Error
	if !errors.As(err, &fe) || fe.Code != 1000040343 || strings.Contains(err.Error(), "sec") {
		t.Fatalf("refusal: %v", err)
	}
}

// A connection that died without a word (no pong any more) is given up
// instead of waiting for TCP to notice.
func TestLongConnGivesUpASilentConnection(t *testing.T) {
	ws := httptest.NewServer(websocket.Handler(func(c *websocket.Conn) {
		var b []byte
		for websocket.Message.Receive(c, &b) == nil {
		}
	}))
	defer ws.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"code":0,"data":{"URL":"ws` + strings.TrimPrefix(ws.URL, "http") + `/?service_id=1","ClientConfig":{"PingInterval":1}}}`))
	}))
	defer srv.Close()
	l := &LongConn{AppID: "a", Secret: "s", base: srv.URL, http: srv.Client(), grace: 100 * time.Millisecond}
	done := make(chan error, 1)
	go func() { done <- l.serve(context.Background()) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("no error")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a silent connection is still held")
	}
}
