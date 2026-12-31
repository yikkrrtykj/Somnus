// Package fastping keeps the figures of the dense pings: several a second to
// every address, where Prometheus asks once every two seconds. somnus-probe
// (the program in probe/, whose README.md is the contract) sends them; this
// side says to what addresses and how often, and keeps what it answers. The
// probes of Prometheus are some of these pings. Whether a device is up, and
// every alert, keeps to the probes; only how much is lost is read here. When
// the program does not answer there is no figure, and loss is that of the
// probes, which it does not answer either then: unknown, not down.
package fastping

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// round is how often the list goes out and the figures come back.
	round = time.Second
	// fresh: figures older than this are none.
	fresh = 3 * time.Second
	// keep: an address its owner did not ask for in one round (a reading in
	// between failed) goes on for so long.
	keep = 30 * time.Second
	// MinEvery and MaxEvery bound the spacing of one address's pings.
	MinEvery = 100 * time.Millisecond
	MaxEvery = 10 * time.Second
	// maxAnswer bounds what is read of an answer.
	maxAnswer = 4 << 20
)

// Loss is what the pings of the last seconds say.
type Loss struct {
	// Fraction lost over the last ten seconds, 0..1.
	Fraction float64
	// Clean: nothing was lost in them, and there are ten.
	Clean bool
	// Row is how many of the newest pings were lost, up to the last answer.
	Row int
	// Most is the most lost in a row, of the rows that reach into those ten
	// seconds: it stays when the answers are back. Shown only. 0 also of a
	// program before 2.3.3, which does not tell.
	Most int
}

// wish is what one owner asked for, last at seen.
type wish struct {
	every time.Duration
	seen  time.Time
}

// figures are one line of the answer. Seconds covered and lost add up since
// the address was first listed, or the program started.
type figures struct {
	addr          netip.Addr
	seconds, lost float64
	loss          Loss
	// known: there are results of the last ten seconds.
	known bool
}

// Pinger has every wanted address pinged.
type Pinger struct {
	Logger *slog.Logger
	url    string
	client *http.Client

	mu      sync.Mutex
	wanted  map[netip.Addr]map[string]wish
	figures map[netip.Addr]figures
	order   []netip.Addr
	at      time.Time
}

// New returns a pinger that asks for nothing yet. address is where
// somnus-probe listens (host:port).
func New(address string, logger *slog.Logger) *Pinger {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	// A connection of its own: no proxy of the environment stands between.
	return &Pinger{Logger: logger, url: "http://" + address + "/v1/pings", wanted: map[netip.Addr]map[string]wish{},
		client: &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{MaxIdleConns: 1, IdleConnTimeout: time.Minute}}}
}

// Want replaces the addresses owner asks for with the spacing of their
// pings. An address wanted by several is pinged once, at the denser rate.
// With nothing wanted the owner is gone and so are its addresses, at once.
func (p *Pinger) Want(owner string, want map[netip.Addr]time.Duration) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	for a, every := range want {
		if !a.Is4() || every <= 0 {
			continue
		}
		if p.wanted[a] == nil {
			p.wanted[a] = map[string]wish{}
		}
		p.wanted[a][owner] = wish{min(max(every, MinEvery), MaxEvery), now}
	}
	for a, owners := range p.wanted {
		if len(want) == 0 || now.Sub(owners[owner].seen) > keep {
			delete(owners, owner)
		}
		if len(owners) == 0 {
			delete(p.wanted, a)
			delete(p.figures, a)
		}
	}
}

// Loss returns the loss of an address, false while there is none to tell.
func (p *Pinger) Loss(address string) (Loss, bool) {
	if p == nil {
		return Loss{}, false
	}
	a, err := netip.ParseAddr(address)
	if err != nil {
		return Loss{}, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	f := p.figures[a]
	if !f.known || time.Since(p.at) > fresh {
		return Loss{}, false
	}
	return f.loss, true
}

// Run sends the list and reads the figures until ctx ends. The program drops
// a list that is not repeated for half a minute.
func (p *Pinger) Run(ctx context.Context) {
	tk := time.NewTicker(round)
	defer tk.Stop()
	down := false
	for {
		err := p.exchange(ctx)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil && !down:
			p.Logger.Warn("somnus-probe does not answer: no pings, latency and loss are unknown", "error", err)
		case err == nil && down:
			p.Logger.Info("somnus-probe answers again")
		}
		down = err != nil
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
		}
	}
}

// list is the body of the request: "ADDRESS MILLISECONDS" to a line.
func (p *Pinger) list() []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	var b bytes.Buffer
	for a, owners := range p.wanted {
		every := MaxEvery
		for _, w := range owners {
			every = min(every, w.every)
		}
		fmt.Fprintf(&b, "%s %d\n", a, every.Milliseconds())
	}
	return b.Bytes()
}

func (p *Pinger) exchange(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.url, bytes.NewReader(p.list()))
	if err != nil {
		return err
	}
	res, err := p.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		why, _ := io.ReadAll(io.LimitReader(res.Body, 200))
		return fmt.Errorf("%s: %s", res.Status, bytes.TrimSpace(why))
	}
	all, err := parse(io.LimitReader(res.Body, maxAnswer))
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.at, p.order, p.figures = time.Now(), p.order[:0], make(map[netip.Addr]figures, len(all))
	for _, f := range all {
		// Nobody may want it any more since the list went out.
		if p.wanted[f.addr] != nil {
			p.order = append(p.order, f.addr)
			p.figures[f.addr] = f
		}
	}
	return nil
}

// parse reads the answer: "ADDRESS COVERED LOST RECENT CLEAN ROW MOST" to a
// line, RECENT being "-" while there are too few results. A program before
// 2.3.3 has no MOST; further fields are of a newer one and left alone. A line that cannot be read spoils the answer:
// half of the figures would look like all of them.
func parse(r io.Reader) ([]figures, error) {
	var out []figures
	for s := bufio.NewScanner(r); ; {
		if !s.Scan() {
			return out, s.Err()
		}
		bad := fmt.Errorf("cannot read %q", s.Text())
		w := strings.Fields(s.Text())
		if len(w) < 6 {
			return nil, bad
		}
		var f figures
		var errs [6]error
		f.addr, errs[0] = netip.ParseAddr(w[0])
		f.seconds, errs[1] = strconv.ParseFloat(w[1], 64)
		f.lost, errs[2] = strconv.ParseFloat(w[2], 64)
		if f.known = w[3] != "-"; f.known {
			f.loss.Fraction, errs[3] = strconv.ParseFloat(w[3], 64)
		}
		f.loss.Clean = w[4] == "1"
		f.loss.Row, errs[4] = strconv.Atoi(w[5])
		if len(w) > 6 {
			f.loss.Most, errs[5] = strconv.Atoi(w[6])
		}
		if errors.Join(errs[:]...) != nil || !(f.seconds >= 0 && f.lost >= 0 && f.loss.Fraction >= 0 && f.loss.Fraction <= 1 && f.loss.Row >= 0 && f.loss.Most >= 0) {
			return nil, bad
		}
		out = append(out, f)
	}
}

// The totals Prometheus keeps, so the charts have the loss of any time.
const (
	MetricSeconds     = "somnus_ping_seconds_total"
	MetricLostSeconds = "somnus_ping_lost_seconds_total"
	// JobName of the scrape.
	JobName = "somnus-ping"
	// LabelProbes is on totals that hold the pings of the probes as well.
	// Before 2.2.9 those were sent beside the dense ones and not in them.
	LabelProbes = "probes"
)

// ServeHTTP writes the totals of every address in the Prometheus text format.
// Prometheus reads them here and not from the program itself: that this
// answers is also the record of when the monitor ran.
func (p *Pinger) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	p.write(w)
}

func (p *Pinger) write(w io.Writer) {
	p.mu.Lock()
	rows := make([]figures, 0, len(p.order))
	if time.Since(p.at) <= fresh {
		for _, a := range p.order {
			if f := p.figures[a]; f.seconds > 0 {
				rows = append(rows, f)
			}
		}
	}
	p.mu.Unlock()
	fmt.Fprintf(w, "# HELP %s Time covered by the dense pings to a target.\n# TYPE %[1]s counter\n", MetricSeconds)
	for _, r := range rows {
		fmt.Fprintf(w, "%s{target_ip=%q,%s=\"in\"} %g\n", MetricSeconds, r.addr, LabelProbes, r.seconds)
	}
	fmt.Fprintf(w, "# HELP %s The part of it whose pings were lost.\n# TYPE %[1]s counter\n", MetricLostSeconds)
	for _, r := range rows {
		fmt.Fprintf(w, "%s{target_ip=%q,%s=\"in\"} %g\n", MetricLostSeconds, r.addr, LabelProbes, r.lost)
	}
}
