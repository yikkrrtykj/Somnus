package feishubot

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"strconv"
	"sync"
	"time"
)

// Inspection paging (V1 feishu_bridge/inspection_pagination.py): a
// multi-page inspection answer is one card with previous and next buttons
// instead of a run of cards. The pages are the rendered cards of that one
// answer, kept in memory for PageTTL; a press only shows another stored
// page and never reads monitoring data again.

// ActionPage is the value of a page button.
const ActionPage = "inspection_page"

// Paging bounds. A session holds at most MaxCards pages; when the store is
// full the answer falls back to separate cards, so nothing is lost.
const (
	PageTTL         = 20 * time.Minute
	maxPageSessions = 128
	maxPageBytes    = 16 << 20
)

type pageSession struct {
	ws, chat string
	pages    [][]byte // the cards as JSON
	size     int
	expires  time.Time
}

// Pager stores the pages of recent inspection answers.
type Pager struct {
	now func() time.Time

	mu       sync.Mutex
	sessions map[string]*pageSession
	total    int
}

// NewPager returns an empty store; now is the clock (nil: time.Now).
func NewPager(now func() time.Time) *Pager {
	if now == nil {
		now = time.Now
	}
	return &Pager{now: now, sessions: map[string]*pageSession{}}
}

type pagerTexts struct{ prev, next, expired, invalid string }

var pagerZH = pagerTexts{prev: "上一页", next: "下一页",
	expired: "这次巡检结果已过期，请重新发送命令。", invalid: "无法确认这张巡检卡片，请重新发送命令。"}

var pagerEN = pagerTexts{prev: "Previous", next: "Next",
	expired: "This inspection has expired. Send the command again.", invalid: "This inspection card cannot be verified. Send the command again."}

// Paginate returns what to send for one inspection answer in chat: a
// single card is returned as it is; several become the first page with
// page buttons, unless the store is full or a card cannot be encoded.
func (p *Pager) Paginate(ws, chat, lang string, cards []map[string]any) []map[string]any {
	if p == nil || len(cards) < 2 {
		return cards
	}
	pages := make([][]byte, len(cards))
	size := 0
	for i, c := range cards {
		b, err := json.Marshal(c)
		if err != nil {
			return cards
		}
		pages[i], size = b, size+len(b)
	}
	id, ok := p.store(&pageSession{ws: ws, chat: chat, pages: pages, size: size})
	if !ok {
		return cards
	}
	first, err := withPageButtons(pages[0], ws, id, 1, len(pages), lang)
	if err != nil {
		return cards
	}
	return []map[string]any{first}
}

func (p *Pager) store(s *pageSession) (string, bool) {
	var raw [24]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", false
	}
	id := base64.RawURLEncoding.EncodeToString(raw[:])
	now := p.now()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.purgeLocked(now)
	if len(p.sessions) >= maxPageSessions || p.total+s.size > maxPageBytes {
		return "", false
	}
	s.expires = now.Add(PageTTL)
	p.sessions[id] = s
	p.total += s.size
	return id, true
}

func (p *Pager) purgeLocked(now time.Time) {
	for id, s := range p.sessions {
		if !now.Before(s.expires) {
			p.total -= s.size
			delete(p.sessions, id)
		}
	}
}

// PageRefused is the answer to a page press that is not this app's.
func PageRefused(lang string) map[string]any {
	return pageToast(pick(lang, pagerZH, pagerEN).invalid)
}

func pageToast(msg string) map[string]any {
	return map[string]any{"toast": map[string]any{"type": "error", "content": msg}}
}

// Page answers a page button press with the requested page (and its
// buttons) in place of the card, or an error toast. The press must come
// from the chat the answer was sent to, for the same Workspace.
func (p *Pager) Page(a CardAction, lang string) map[string]any {
	t := pick(lang, pagerZH, pagerEN)
	fail := pageToast
	if p == nil {
		return fail(t.expired)
	}
	page, err := strconv.Atoi(a.Value["page"])
	if err != nil || page < 1 {
		return fail(t.invalid)
	}
	p.mu.Lock()
	p.purgeLocked(p.now())
	s := p.sessions[a.Value["session"]]
	p.mu.Unlock()
	switch {
	case s == nil:
		return fail(t.expired)
	case s.ws != a.Value["ws"], a.ChatID != "" && s.chat != "" && a.ChatID != s.chat, page > len(s.pages):
		return fail(t.invalid)
	}
	c, err := withPageButtons(s.pages[page-1], s.ws, a.Value["session"], page, len(s.pages), lang)
	if err != nil {
		return fail(t.invalid)
	}
	return map[string]any{"card": map[string]any{"type": "raw", "data": c}}
}

// withPageButtons decodes a stored card (a fresh copy every time) and adds
// the previous / next buttons that the page has.
func withPageButtons(raw []byte, ws, session string, page, pages int, lang string) (map[string]any, error) {
	var c map[string]any
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, err
	}
	t := pick(lang, pagerZH, pagerEN)
	button := func(text string, to int) map[string]any {
		return map[string]any{"tag": "column", "width": "auto", "elements": []any{map[string]any{
			"tag": "button", "text": map[string]any{"tag": "plain_text", "content": text},
			"type": "default", "width": "default", "margin": "8px 8px 0px 0px",
			"behaviors": []any{map[string]any{"type": "callback", "value": map[string]any{
				"action": ActionPage, "ws": ws, "session": session, "page": strconv.Itoa(to),
			}}},
		}}}
	}
	var cols []any
	if page > 1 {
		cols = append(cols, button(t.prev, page-1))
	}
	if page < pages {
		cols = append(cols, button(t.next, page+1))
	}
	body, _ := c["body"].(map[string]any)
	if body == nil || len(cols) == 0 {
		return c, nil
	}
	elems, _ := body["elements"].([]any)
	body["elements"] = append(elems, map[string]any{
		"tag": "column_set", "flex_mode": "none", "horizontal_spacing": "default", "columns": cols,
	})
	return c, nil
}
