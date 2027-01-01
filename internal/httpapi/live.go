package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yikkrrtykj/somnus/internal/apperr"
	"github.com/yikkrrtykj/somnus/internal/auth"
	"github.com/yikkrrtykj/somnus/internal/live"
	"github.com/yikkrrtykj/somnus/internal/timefmt"
	"github.com/yikkrrtykj/somnus/internal/wsconfig"
)

// SSEOptions bound the event streams (config sse_*).
type SSEOptions struct {
	MaxConnections   int
	MaxPerPrincipal  int
	MaxPerWorkspace  int
	MaxEventBytes    int
	Heartbeat        time.Duration
	Revalidate       time.Duration
	QueueSize        int
	WriteTimeout     time.Duration
	RetryMillis      int
	MaxStreamSeconds int // 0: no limit
}

func (o SSEOptions) withDefaults() SSEOptions {
	if o.MaxConnections <= 0 {
		o.MaxConnections = 256
	}
	if o.MaxPerPrincipal <= 0 {
		o.MaxPerPrincipal = 8
	}
	if o.MaxPerWorkspace <= 0 {
		o.MaxPerWorkspace = 64
	}
	if o.MaxEventBytes <= 0 {
		o.MaxEventBytes = 2 << 20
	}
	if o.Heartbeat <= 0 {
		o.Heartbeat = 15 * time.Second
	}
	if o.Revalidate <= 0 {
		o.Revalidate = 5 * time.Second
	}
	if o.QueueSize <= 0 {
		o.QueueSize = 64
	}
	if o.WriteTimeout <= 0 {
		o.WriteTimeout = 10 * time.Second
	}
	if o.RetryMillis <= 0 {
		o.RetryMillis = 5000
	}
	return o
}

// visitorPrefix marks the stream counts of an address without a session
// (principal ids never contain a space).
const visitorPrefix = "visitor "

// visitorShare is what visitors may hold of n places.
func visitorShare(n int) int { return max(1, n*3/4) }

// sseLimiter counts open streams globally, per principal, and per workspace.
type sseLimiter struct {
	mu    sync.Mutex
	total int
	per   map[string]int
	perWS map[string]int
	// visitors and visitorsWS are the part of total and perWS held by who
	// is not signed in.
	visitors   int
	visitorsWS map[string]int
	// Counters for System Health.
	opened, rejected, revoked, resyncs, slowClosed, oversized atomic.Int64
	lastDeliveryNs, maxDeliveryNs                             atomic.Int64
}

func (l *sseLimiter) acquire(principal, ws string, o SSEOptions) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.per == nil {
		l.per = map[string]int{}
	}
	if l.perWS == nil {
		l.perWS = map[string]int{}
	}
	if l.total >= o.MaxConnections || l.per[principal] >= o.MaxPerPrincipal || l.perWS[ws] >= o.MaxPerWorkspace {
		l.rejected.Add(1)
		return false
	}
	if strings.HasPrefix(principal, visitorPrefix) {
		if l.visitors >= visitorShare(o.MaxConnections) || l.visitorsWS[ws] >= visitorShare(o.MaxPerWorkspace) {
			l.rejected.Add(1)
			return false
		}
		if l.visitorsWS == nil {
			l.visitorsWS = map[string]int{}
		}
		l.visitors++
		l.visitorsWS[ws]++
	}
	l.total++
	l.per[principal]++
	l.perWS[ws]++
	l.opened.Add(1)
	return true
}

func (l *sseLimiter) release(principal, ws string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.total--
	if strings.HasPrefix(principal, visitorPrefix) {
		l.visitors--
		if l.visitorsWS[ws]--; l.visitorsWS[ws] <= 0 {
			delete(l.visitorsWS, ws)
		}
	}
	if l.per[principal]--; l.per[principal] <= 0 {
		delete(l.per, principal)
	}
	if l.perWS[ws]--; l.perWS[ws] <= 0 {
		delete(l.perWS, ws)
	}
}

func (l *sseLimiter) delivered(d time.Duration) {
	n := d.Nanoseconds()
	l.lastDeliveryNs.Store(n)
	for {
		m := l.maxDeliveryNs.Load()
		if n <= m || l.maxDeliveryNs.CompareAndSwap(m, n) {
			return
		}
	}
}

// SSEStats are the stream counters (System Health).
type SSEStats struct {
	Open             int      `json:"open"`
	Opened           int64    `json:"opened"`
	Rejected         int64    `json:"rejected"`
	Revoked          int64    `json:"revoked"`
	Resyncs          int64    `json:"resyncs"`
	SlowClosed       int64    `json:"slow_closed"`
	OversizedResyncs int64    `json:"oversized_resyncs"`
	LastDeliveryMs   *float64 `json:"last_delivery_ms"`
	MaxDeliveryMs    *float64 `json:"max_delivery_ms"`
	MaxConnections   int      `json:"max_connections"`
	MaxPerPrincipal  int      `json:"max_per_principal"`
	MaxPerWorkspace  int      `json:"max_per_workspace"`
	MaxEventBytes    int      `json:"max_event_bytes"`
}

// SSEStats returns the stream counters.
// errStreamRevoked ends a stream whose session or rights changed; it is
// already counted as revoked and is not a slow client.
var errStreamRevoked = errors.New("revoked")

func (s *Server) countSlowClose(err error) {
	if slowWrite(err) {
		s.sse.slowClosed.Add(1)
	}
}

// slowWrite reports whether a failed stream write means the client did not
// read in time: the write deadline passed. A client that went away (closed
// the connection, reset it, cancelled the request) is not slow, and a
// revoked stream is counted as revoked.
func slowWrite(err error) bool {
	if err == nil || errors.Is(err, errStreamRevoked) {
		return false
	}
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

func (s *Server) SSEStats() SSEStats {
	o := s.deps.SSE.withDefaults()
	s.sse.mu.Lock()
	open := s.sse.total
	s.sse.mu.Unlock()
	st := SSEStats{
		Open: open, Opened: s.sse.opened.Load(), Rejected: s.sse.rejected.Load(), Revoked: s.sse.revoked.Load(),
		Resyncs: s.sse.resyncs.Load(), SlowClosed: s.sse.slowClosed.Load(), OversizedResyncs: s.sse.oversized.Load(),
		MaxConnections: o.MaxConnections, MaxPerPrincipal: o.MaxPerPrincipal, MaxPerWorkspace: o.MaxPerWorkspace, MaxEventBytes: o.MaxEventBytes,
	}
	if s.sse.opened.Load() > 0 && s.sse.maxDeliveryNs.Load() > 0 {
		l, m := float64(s.sse.lastDeliveryNs.Load())/1e6, float64(s.sse.maxDeliveryNs.Load())/1e6
		st.LastDeliveryMs, st.MaxDeliveryMs = &l, &m
	}
	return st
}

// readsDomain reports whether rc may read domain d of its Workspace and
// asked for it.
func readsDomain(rc *requestContext, d string) bool {
	return (rc.domains == nil || rc.domains[d]) && rc.principal.Can(domainAction[d], rc.ws)
}

// askedDomains reads the only query parameter of the snapshot and its
// stream, domains=a,b: a big screen takes the few it draws, not the whole
// snapshot many times over.
func askedDomains(r *http.Request) (map[string]bool, error) {
	if r.URL.RawQuery == "" {
		return nil, nil
	}
	q := r.URL.Query()
	list := q["domains"]
	if len(q) != 1 || len(list) != 1 {
		return nil, apperr.New(apperr.CodeBadRequest, "domains is the only query parameter")
	}
	out := map[string]bool{}
	for _, d := range strings.Split(list[0], ",") {
		if !slices.Contains(live.AllDomains, d) {
			return nil, apperr.New(apperr.CodeBadRequest, "unknown domain")
		}
		out[d] = true
	}
	return out, nil
}

// domainAction is the right a user needs for a domain of the unified
// snapshot.
var domainAction = map[string]auth.Action{
	live.DomainInventory: auth.ActionSnapshotRead, live.DomainInfra: auth.ActionSnapshotRead, live.DomainPing: auth.ActionSnapshotRead,
	live.DomainPlayers: auth.ActionSnapshotRead, live.DomainTopology: auth.ActionSnapshotRead, live.DomainHealth: auth.ActionSnapshotRead,
	live.DomainTournament: auth.ActionProjectionRead, live.DomainEventWAN: auth.ActionProjectionRead,
	live.DomainStage: auth.ActionProjectionRead,
}

func liveRoutes(s *Server) []Route {
	return []Route{
		{Method: "GET", Path: "/api/workspaces/{ws}/live", Scope: ScopeWorkspace, Action: auth.ActionProjectionRead, Open: true, Handler: s.liveSnapshot},
		{Method: "GET", Path: "/api/workspaces/{ws}/stream", Scope: ScopeWorkspace, Action: auth.ActionProjectionRead, Open: true, Handler: s.liveStream, Stream: true},
	}
}

type liveDomain struct {
	live.DomainRef
	Expired bool            `json:"expired"`
	Body    json.RawMessage `json:"body,omitempty"`
}

type liveBody struct {
	Workspace  string                `json:"workspace_id"`
	Seq        int64                 `json:"seq"`
	EventID    string                `json:"event_id"`
	ComposedAt string                `json:"composed_at"`
	Domains    map[string]liveDomain `json:"domains"`
}

// render is the reader's view of a unified snapshot: only the domains it
// may read, bodies redacted without identity values, expiry compared with
// now (never renewed).
func (s *Server) render(u *live.Unified, rc *requestContext, only string) liveBody {
	identity := rc.principal.Can(auth.ActionIdentityValuesRead, rc.ws)
	now := s.now()
	out := liveBody{Workspace: u.Workspace, Seq: u.Seq, EventID: u.EventID, ComposedAt: u.ComposedAt, Domains: map[string]liveDomain{}}
	for _, d := range live.AllDomains {
		if only != "" && d != only || !readsDomain(rc, d) {
			continue
		}
		ld := liveDomain{DomainRef: u.Domains[d]}
		if st, ok := u.State(d); ok {
			ld.Expired = !now.Before(st.ValidUntil)
			ld.Body = st.Redacted
			if identity {
				ld.Body = st.Full
			}
		}
		out.Domains[d] = ld
	}
	return out
}

func (s *Server) liveSnapshot(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	if s.deps.Live == nil {
		return apperr.New(apperr.CodeUnavailable, "live snapshot is not enabled")
	}
	var err error
	if rc.domains, err = askedDomains(r); err != nil {
		return err
	}
	u, ok := s.deps.Live.Get(rc.ws)
	if !ok {
		return s.liveUnavailable(r.Context(), rc.ws, "live snapshot not yet available")
	}
	writeJSON(w, http.StatusOK, envelope{Data: s.render(u, rc, "")})
	return nil
}

// ReasonWorkspaceUnconfigured marks a live snapshot that is missing because
// the Workspace has never published a monitoring configuration (UX-09):
// the UI shows a neutral "configure first" state instead of a source
// failure.
const ReasonWorkspaceUnconfigured = "workspace_unconfigured"

// liveUnavailable is the 503 of a Workspace without a live snapshot. A
// Workspace that is not composed and whose active revision carries no
// monitoring section says so (reason workspace_unconfigured); anything
// else (just published, composer not yet run, store unreadable) stays a
// plain unavailable.
func (s *Server) liveUnavailable(ctx context.Context, ws, msg string) error {
	if s.deps.Store != nil && !s.deps.Live.WorkspaceActive(ws) {
		if managed, err := wsconfig.MonitorManaged(ctx, s.deps.Store.Reader(), ws); err == nil && !managed {
			return apperr.Reasoned(apperr.CodeUnavailable, ReasonWorkspaceUnconfigured, "workspace has no published monitoring configuration", nil)
		}
	}
	return apperr.New(apperr.CodeUnavailable, msg)
}

// sseWriter writes events with a per-write deadline (a slow client is
// closed, never allowed to hold the composer or a goroutine forever).
type sseWriter struct {
	w        io.Writer
	rc       *http.ResponseController
	max      time.Duration
	maxBytes int
	zip      *gzipStream // nil: as it is
}

// sendRevoked tells the client its session or rights changed (the stream
// then ends).
func (sw sseWriter) sendRevoked() error {
	return sw.send("", "revoked", map[string]string{"reason": "session_or_rights_changed"})
}

func (sw sseWriter) send(id, event string, data any) error {
	var b []byte
	if data != nil {
		var err error
		if b, err = json.Marshal(data); err != nil {
			return err
		}
	}
	return sw.writeFrame(id, event, b, nil)
}

// sendPreencoded sends data; packed returns pack(data) where that may be
// there already (nil: it is not).
func (sw sseWriter) sendPreencoded(id, event string, data []byte, packed func() []byte) (oversized bool, err error) {
	if sw.maxBytes > 0 && len(data) > sw.maxBytes {
		return true, nil
	}
	return false, sw.writeFrame(id, event, data, packed)
}

// frameBufs holds the buffers frames are assembled in: a domain event of a
// site is about a megabyte, and building each frame as strings copied it
// three times (and allocated as much) per subscriber and event.
var frameBufs = sync.Pool{New: func() any { b := make([]byte, 0, 4096); return &b }}

// maxPooledFrame bounds the buffers kept for reuse.
const maxPooledFrame = 4 << 20

func (sw sseWriter) writeFrame(id, event string, b []byte, packed func() []byte) error {
	_ = sw.rc.SetWriteDeadline(time.Now().Add(sw.max))
	bp := frameBufs.Get().(*[]byte)
	msg := (*bp)[:0]
	if id != "" {
		msg = append(append(append(msg, "id: "...), id...), '\n')
	}
	if event != "" {
		msg = append(append(append(msg, "event: "...), event...), '\n')
	}
	switch {
	case b == nil:
		msg = append(msg, '\n')
		if sw.zip != nil {
			msg = sw.zip.frame(nil, msg, nil, nil, nil)
		}
	case sw.zip != nil:
		if packed == nil {
			packed = func() []byte { return pack(b) }
		}
		head := append([]byte(nil), append(msg, "data: "...)...)
		msg = sw.zip.frame(msg[:0], head, b, packed(), []byte("\n\n"))
	default:
		msg = append(append(append(msg, "data: "...), b...), '\n', '\n')
	}
	// One write of the whole frame, as before: the same bytes reach the
	// connection in the same writes.
	_, err := sw.w.Write(msg)
	if cap(msg) <= maxPooledFrame {
		*bp = msg
		frameBufs.Put(bp)
	}
	if err != nil {
		return err
	}
	return sw.rc.Flush()
}

func (sw sseWriter) comment(text string) error {
	_ = sw.rc.SetWriteDeadline(time.Now().Add(sw.max))
	if err := sw.text(": " + text + "\n\n"); err != nil {
		return err
	}
	return sw.rc.Flush()
}

func (sw sseWriter) text(s string) error {
	b := []byte(s)
	if sw.zip != nil {
		b = sw.zip.frame(nil, b, nil, nil, nil)
	}
	_, err := sw.w.Write(b)
	return err
}

// recheckStream verifies session, role/permission validity, and active workspace
// in short read transactions BEFORE any SSE write (never holding a DB txn open).
func (s *Server) recheckStream(ctx context.Context, rc *requestContext) bool {
	if !s.deps.Live.WorkspaceActive(rc.ws) {
		return false
	}
	if s.deps.Auth != nil {
		ok, err := s.deps.Auth.StillAuthorized(ctx, rc.principal)
		if err != nil || !ok {
			return false
		}
	}
	if s.deps.Workspaces != nil {
		ws, err := s.deps.Workspaces.Get(ctx, rc.ws)
		if err != nil || ws.Status != "active" {
			return false
		}
	}
	return true
}

// liveStream streams the unified snapshot of a Workspace (SSE). Credentials
// come only from the session cookie or Authorization header, never the
// URL; authentication and workspace activity are revalidated on intervals AND
// immediately before every business frame without holding any DB transaction
// during network writes. Event ids are "<epoch>-<wsDigest>-<wsGen>-<seq>".
func (s *Server) liveStream(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	if s.deps.Live == nil {
		return apperr.New(apperr.CodeUnavailable, "live events are not enabled")
	}
	var err error
	if rc.domains, err = askedDomains(r); err != nil {
		return err
	}
	o := s.deps.SSE.withDefaults()
	who := rc.principal.ID
	if rc.principal.IsVisitor() {
		who = visitorPrefix + rc.client
	}
	if !s.sse.acquire(who, rc.ws, o) {
		return apperr.New(apperr.CodeRateLimited, "too many event streams")
	}
	defer s.sse.release(who, rc.ws)
	sub, initSnap, initGen, upTo, err := s.deps.Live.SubscribeWithSnapshot(rc.ws, o.QueueSize)
	if err != nil {
		return s.liveUnavailable(r.Context(), rc.ws, "live events not yet available")
	}
	defer s.deps.Live.Unsubscribe(sub)

	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	h.Add("Vary", "Accept-Encoding")
	sw := sseWriter{w: w, rc: http.NewResponseController(w), max: o.WriteTimeout, maxBytes: o.MaxEventBytes}
	if acceptsGzip(r.Header.Values("Accept-Encoding")) {
		h.Set("Content-Encoding", "gzip")
		sw.zip = &gzipStream{}
	}
	w.WriteHeader(http.StatusOK)
	if sw.zip != nil {
		if _, err := w.Write(gzipHeader); err != nil {
			return nil
		}
		defer func() { _, _ = w.Write(sw.zip.end()) }()
	}
	ctx := r.Context()
	if err := sw.text(fmt.Sprintf("retry: %d\n\n", o.RetryMillis)); err != nil {
		return nil
	}
	if !s.recheckStream(ctx, rc) {
		s.sse.revoked.Add(1)
		_ = sw.sendRevoked()
		return nil
	}

	identity := rc.principal.Can(auth.ActionIdentityValuesRead, rc.ws)
	lastSent := upTo

	sendOversizedResync := func() error {
		s.sse.oversized.Add(1)
		s.sse.resyncs.Add(1)
		return sw.send("", "resync", map[string]string{"reason": "event_too_large"})
	}

	sendEvent := func(e live.Event, liveDelivery bool) error {
		if !readsDomain(rc, e.Domain) {
			return nil
		}
		if !s.recheckStream(ctx, rc) {
			s.sse.revoked.Add(1)
			_ = sw.sendRevoked()
			return errStreamRevoked
		}
		payload := e.RedactedData
		if identity {
			payload = e.FullData
		}
		packed := func() []byte { return e.Packed(identity, pack) }
		// If pre-encoded payload missed a real-time expiration transition or is empty,
		// re-render the single domain cleanly before checking size.
		if len(payload) == 0 || (e.Available && !e.ValidUntil.IsZero() && !s.now().Before(e.ValidUntil)) {
			packed = nil
			if u, _, _, ok := s.deps.Live.SnapshotAndSeq(rc.ws); ok {
				body := s.render(u, rc, e.Domain)
				payload, _ = json.Marshal(map[string]any{"domain": e.Domain, "seq": u.Seq, "state": body.Domains[e.Domain]})
			} else {
				payload, _ = json.Marshal(map[string]any{"domain": e.Domain, "seq": e.Seq, "state": liveDomain{DomainRef: live.DomainRef{Available: false}}})
			}
		}
		id := s.deps.Live.FormatWorkspaceID(rc.ws, e.WorkspaceGen, e.N)
		oversized, err := sw.sendPreencoded(id, "domain", payload, packed)
		if err != nil {
			return err
		}
		if oversized {
			return sendOversizedResync()
		}
		if liveDelivery && !e.At.IsZero() {
			s.sse.delivered(time.Since(e.At))
		}
		return nil
	}

	sendSnapshot := func(event string, u *live.Unified) error {
		if !s.recheckStream(ctx, rc) {
			s.sse.revoked.Add(1)
			_ = sw.sendRevoked()
			return errStreamRevoked
		}
		if u == nil {
			return sw.send("", event, map[string]any{"available": false})
		}
		b, merr := json.Marshal(s.render(u, rc, ""))
		if merr != nil {
			return merr
		}
		oversized, err := sw.sendPreencoded(u.EventID, event, b, nil)
		if err != nil {
			return err
		}
		if oversized {
			return sendOversizedResync()
		}
		return nil
	}

	replayed := false
	if lei := r.Header.Get("Last-Event-ID"); lei != "" {
		if n, ok := s.deps.Live.ParseWorkspaceID(rc.ws, lei); ok {
			if evs, ok := s.deps.Live.Replay(rc.ws, n, upTo); ok {
				replayed = true
				for _, e := range evs {
					if e.WorkspaceGen == 0 {
						e.WorkspaceGen = initGen
					}
					if err := sendEvent(e, false); err != nil {
						return nil
					}
				}
			}
		}
		if !replayed {
			s.sse.resyncs.Add(1)
			if err := sw.send("", "resync", map[string]string{"reason": "last_event_id_not_replayable"}); err != nil {
				return nil
			}
		}
	}
	if !replayed {
		if err := sendSnapshot("snapshot", initSnap); err != nil {
			return nil
		}
	}

	hb := time.NewTicker(o.Heartbeat)
	defer hb.Stop()
	rv := time.NewTicker(o.Revalidate)
	defer rv.Stop()
	touched := s.now()
	var deadline <-chan time.Time
	if o.MaxStreamSeconds > 0 {
		t := time.NewTimer(time.Duration(o.MaxStreamSeconds) * time.Second)
		defer t.Stop()
		deadline = t.C
	}
	for {
		if sub.Overflowed() {
			s.sse.resyncs.Add(1)
			for len(sub.C) > 0 {
				<-sub.C
			}
			if !s.recheckStream(ctx, rc) {
				s.sse.revoked.Add(1)
				_ = sw.sendRevoked()
				return nil
			}
			if err := sw.send("", "resync", map[string]string{"reason": "queue_overflow"}); err != nil {
				s.countSlowClose(err)
				return nil
			}
			u, _, upToNow, ok := s.deps.Live.SnapshotAndSeq(rc.ws)
			if !ok {
				u = nil
			}
			if err := sendSnapshot("snapshot", u); err != nil {
				s.countSlowClose(err)
				return nil
			}
			lastSent = upToNow
		}
		select {
		case <-ctx.Done():
			return nil
		case <-sub.Done():
			_ = sw.send("", "close", map[string]string{"reason": "server_stopping_or_workspace_removed"})
			return nil
		case <-deadline:
			return nil
		case e := <-sub.C:
			if e.N <= lastSent {
				continue
			}
			if err := sendEvent(e, true); err != nil {
				s.countSlowClose(err)
				return nil
			}
			lastSent = e.N
		case <-hb.C:
			if err := sw.comment("keep-alive " + timefmt.Format(s.now())); err != nil {
				return nil
			}
		case <-rv.C:
			if !s.recheckStream(ctx, rc) {
				s.sse.revoked.Add(1)
				_ = sw.sendRevoked()
				return nil
			}
			// An open stream is use of the session: a background tab makes
			// no other request.
			if now := s.now(); s.deps.Auth != nil && now.Sub(touched) >= time.Minute {
				touched = now
				if err := s.deps.Auth.Touch(ctx, rc.principal); err != nil {
					s.deps.Logger.Warn("session activity not recorded", "error", err.Error())
				}
			}
		}
	}
}
