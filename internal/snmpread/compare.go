package snmpread

import (
	"context"
	"errors"
	"io"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/prom"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
)

// Target is a device read for one job: one of Prometheus, or one of Somnus
// itself (JobInventory and the others of devices.go), which has no Module.
type Target struct {
	Job, Module, Address, Name, Auth string
	// ReadAs is a fingerprint of what it is read for and with: another one is
	// another question, although it has the same name.
	ReadAs string
	// Label holds the address in the stored series.
	Label string
	Every time.Duration
}

type targetKey struct{ job, address string }

// Stored are the samples of the program in use (prom.Client).
type Stored interface {
	QueryRawSamples(ctx context.Context, promql string, at time.Time) ([]prom.RawSeries, error)
}

// MaxRun ends a comparison nobody ended: every device answers a second
// program as long as it runs.
const MaxRun = 24 * time.Hour

const (
	// answerTime is what Prometheus gives a read (its global timeout).
	answerTime = 10 * time.Second
	// slow jobs are compared with the stored read before only: the next one
	// is ten minutes away, and what they read does not change in between
	// but by the clock.
	slow = 5 * time.Minute
	// again is how soon a slow job is asked once more when it did not agree.
	again = 30 * time.Second
	// maxShown bounds the differences listed for one device.
	maxShown = 20
)

// enough says how many reads of a job have to agree.
func enough(every time.Duration) int {
	return max(1, min(20, int(5*time.Minute/every)))
}

// Comparison runs until its context ends, MaxRun is over or Stop is called.
type Comparison struct {
	stored Stored
	client *http.Client
	other  string // host:port of the program that is not in use
	// dial is how that one reads what Somnus itself reads.
	dial snmp.Dialer
	now  func() time.Time
	// unit is one second; tests have shorter ones.
	unit time.Duration

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu       sync.Mutex
	from, to time.Time
	targets  map[targetKey]*follower
	// Of devices.go, by address: what the other program knows of a device, and
	// whether it is asking it now.
	memos  map[string]*snmp.Memo
	asking map[string]bool
}

type follower struct {
	t      Target
	cancel context.CancelFunc

	// Under Comparison.mu.
	reads   int // compared
	values  int
	odd     int                   // values that did not fit, all reads
	missed  int                   // reads the other program failed while the one in use had its own
	misses  int                   // of these, how many in a row now
	silent  int                   // reads neither of them had, in a row
	alone   int                   // reads only the other program had, in a row
	why     string                // the last failure of the other program
	strikes map[string]int        // values that did not fit last time: how often in a row
	last    map[string]Difference // and what they were
	// Of devices.go: not asked again before, and a read that waits for the
	// next run of the program in use.
	due     time.Time
	hurried time.Time // Wanted named it
	pending *asked
}

// Start compares what stands at other (host:port) with what is stored, and
// what dial reads with what Watch sees.
func Start(ctx context.Context, stored Stored, other string, dial snmp.Dialer, targets []Target) *Comparison {
	return start(ctx, stored, other, dial, targets, time.Second)
}

func start(ctx context.Context, stored Stored, other string, dial snmp.Dialer, targets []Target, unit time.Duration) *Comparison {
	c := &Comparison{stored: stored, other: other, dial: dial, memos: map[string]*snmp.Memo{}, asking: map[string]bool{}, now: time.Now, unit: unit, targets: map[targetKey]*follower{},
		client: &http.Client{Timeout: answerTime + 2*time.Second, Transport: &http.Transport{Proxy: nil, MaxIdleConnsPerHost: 64, IdleConnTimeout: time.Minute}}}
	c.from = c.now()
	c.ctx, c.cancel = context.WithTimeout(ctx, MaxRun)
	context.AfterFunc(c.ctx, c.ended)
	c.Follow(targets)
	return c
}

func (c *Comparison) ended() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.to.IsZero() {
		c.to = c.now()
	}
}

// Follow takes the targets there are now: new ones are compared too, those
// gone are dropped with their results.
func (c *Comparison) Follow(targets []Target) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ctx.Err() != nil {
		return
	}
	keep := map[targetKey]bool{}
	for _, t := range targets {
		k := targetKey{t.Job, t.Address}
		keep[k] = true
		if f := c.targets[k]; f != nil {
			if f.t == t {
				continue
			}
			f.cancel()
		}
		f := &follower{t: t, strikes: map[string]int{}}
		ctx, cancel := context.WithCancel(c.ctx)
		f.cancel = cancel
		c.targets[k] = f
		if deviceJob(t.Job) {
			f.hurried = c.now().Add(rand.N(max(c.span(deviceRest), 1)) - c.span(deviceRest)) // not all at once
		} else {
			c.wg.Go(func() { c.follow(ctx, f) })
		}
	}
	for k, f := range c.targets {
		if !keep[k] {
			f.cancel()
			delete(c.targets, k)
		}
	}
}

// Stop ends the comparison and waits for it. The results stay.
func (c *Comparison) Stop() {
	c.cancel()
	c.wg.Wait()
	c.ended()
	c.client.CloseIdleConnections()
}

// Running reports whether it still asks the devices.
func (c *Comparison) Running() bool { return c.ctx.Err() == nil }

func (c *Comparison) sleepUntil(ctx context.Context, at time.Time) bool {
	t := time.NewTimer(max(0, at.Sub(c.now())))
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return ctx.Err() == nil
	}
}

func (c *Comparison) every(t Target) time.Duration { return c.span(t.Every) }

func (c *Comparison) span(d time.Duration) time.Duration {
	return time.Duration(d.Seconds() * float64(c.unit))
}

func (c *Comparison) slow(every time.Duration) bool { return every >= slow/time.Second*c.unit }

// follow asks for one target again and again.
func (c *Comparison) follow(ctx context.Context, f *follower) {
	every := c.every(f.t)
	// Not every device in the same second.
	next := c.now().Add(rand.N(max(min(every/2, 10*c.unit), 1)))
	for c.sleepUntil(ctx, next) {
		have, err := c.read(ctx, f.t)
		if err != nil || len(have) == 0 {
			next = c.now().Add(min(every, 10*c.unit)) // nothing stored yet
			continue
		}
		if t := between(have[len(have)-1].at, c.now(), every, c.unit); t.After(c.now()) && !c.sleepUntil(ctx, t) {
			return
		}
		at := c.now()
		got, err := c.ask(ctx, f.t)
		c.judge(ctx, f, at, c.now(), got, err)
		next = at.Add(every * 3 / 4)
		if c.slow(every) && c.doubtful(f) {
			next = at.Add(time.Duration(again.Seconds()) * c.unit)
		}
	}
}

// between is the next moment halfway between two reads of the program in
// use, so that no device answers both at once. A slow job only keeps away
// from the reads: half of its interval would be long to wait.
func between(last, now time.Time, every, unit time.Duration) time.Time {
	since := now.Sub(last) % every
	if every >= slow/time.Second*unit {
		if room := 15 * unit; since < room {
			return now.Add(room - since)
		} else if every-since < room {
			return now.Add(every - since + room)
		}
		return now
	}
	half := every / 2
	if since <= half {
		return now.Add(half - since)
	}
	return now.Add(every - since + half)
}

func (c *Comparison) doubtful(f *follower) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(f.strikes) > 0 || f.misses+f.silent+f.alone > 0
}

// read returns the reads of the last intervals the program in use made.
func (c *Comparison) read(ctx context.Context, t Target) ([]scrape, error) {
	names := append(slices.Sorted(maps.Keys(metrics[t.Module])), "up", "scrape_duration_seconds")
	window := 3*c.every(t) + 15*c.unit
	raw, err := c.stored.QueryRawSamples(ctx, `{__name__=~"`+strings.Join(names, "|")+`",job=`+strconv.Quote(t.Job)+`,`+t.Label+`=`+strconv.Quote(t.Address)+`}[`+
		strconv.FormatInt(window.Milliseconds(), 10)+`ms]`, c.now())
	if err != nil {
		return nil, err
	}
	return scrapesOf(raw), nil
}

// ask has the other program read the target, as Prometheus would.
func (c *Comparison) ask(ctx context.Context, t Target) (Values, error) {
	auth := t.Auth
	if auth == "" {
		auth = "global"
	}
	q := url.Values{"module": {t.Module}, "auth": {auth}, "target": {t.Address}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+c.other+"/snmp?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Prometheus-Scrape-Timeout-Seconds", strconv.Itoa(int(answerTime.Seconds())))
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, errors.New("unavailable")
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, errors.New("unavailable")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New(failure(resp.StatusCode, string(body)))
	}
	got, err := parsePage(string(body), t.Module)
	if err != nil {
		return nil, errors.New("refused")
	}
	return got, nil
}

// failure names what an answer other than 200 says went wrong. Both programs
// answer 500 when the device did not, somnus-snmp with "snmp timeout", the SNMP
// Exporter with "request timeout" or "(possible timeout)" after its preamble.
// The word alone says nothing: what a device calls itself or its ports, and
// the name of an auth, stand in answers as well.
func failure(status int, body string) string {
	switch {
	case status == http.StatusServiceUnavailable:
		return "no_community"
	case status == http.StatusInternalServerError && (strings.HasPrefix(body, "snmp timeout") ||
		strings.Contains(body, "request timeout") || strings.Contains(body, "possible timeout")):
		return "timeout"
	}
	return "refused"
}

// judge waits for the stored read after the one made from begun to ended,
// compares, and keeps the result.
func (c *Comparison) judge(ctx context.Context, f *follower, begun, ended time.Time, got Values, failed error) {
	every := c.every(f.t)
	oneSided := c.slow(every)
	give := ended.Add(every + time.Duration(answerTime.Seconds()+2)*c.unit)
	for {
		have, err := c.read(ctx, f.t)
		if err == nil {
			var before, after *scrape
			for i := range have {
				s := &have[i]
				if !s.at.Add(s.took).After(begun) {
					before = s
				} else if after == nil && !s.at.Before(ended) {
					after = s
				}
			}
			if before != nil && (after != nil || oneSided) {
				if oneSided {
					after = nil
				}
				c.keep(f, begun, got, failed, before, after)
				return
			}
		}
		if ctx.Err() != nil || c.now().After(give) {
			return // Prometheus has nothing to compare with: not a result
		}
		wait := c.unit
		if len(have) > 0 {
			// The stored read after this one, and a little for it to be there.
			if t := have[len(have)-1].at.Add(every + c.unit*3/2); t.After(c.now()) {
				wait = max(wait, t.Sub(c.now()))
			}
		}
		if !c.sleepUntil(ctx, c.now().Add(wait)) {
			return
		}
	}
}

func (c *Comparison) keep(f *follower, at time.Time, got Values, failed error, before, after *scrape) {
	if failed == nil {
		// The SNMP Exporter leaves out every counter when the packet with
		// the states was lost, and still says that the read went well. That
		// is a read that failed, not a difference.
		half := got.half()
		whole := func(s *scrape) *scrape {
			if s == nil || !s.ok || half || !s.got.half() {
				return s
			}
			return &scrape{at: s.at, took: s.took}
		}
		if half && (before.ok && !before.got.half() || after != nil && after.ok && !after.got.half()) {
			failed = errors.New("timeout")
		}
		before, after = whole(before), whole(after)
	}
	stored := before.ok && (after == nil || after.ok)
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case failed == nil && stored:
		n, wrong := compare(f.t.Module, got, at, *before, after)
		f.agreed(n, wrong)
	case failed != nil && stored:
		f.missed++
		f.misses++
		f.silent, f.alone, f.why = 0, 0, failed.Error()
	case !before.ok && (after == nil || !after.ok):
		if f.misses, f.strikes, f.last = 0, map[string]int{}, nil; failed != nil {
			f.silent, f.alone = f.silent+1, 0
		} else {
			f.silent, f.alone = 0, f.alone+1
		}
	}
	// Else the device came or went just now: nothing to compare.
}

// States of a device, and of the whole.
const (
	Waiting = "waiting" // not enough reads yet
	Same    = "same"
	Differs = "differs"
	Unread  = "unread" // the other program does not get an answer, the one in use does
	Alone   = "alone"  // the program in use gets no answer, the other one does
	Silent  = "silent" // neither gets one
	None    = "none"   // no device answers at all
)

func (f *follower) state() string {
	if f.misses >= 2 {
		return Unread
	}
	for _, n := range f.strikes {
		if n >= 2 {
			return Differs
		}
	}
	in := 2
	if f.t.Every >= slow {
		in = 1
	}
	switch {
	case f.silent >= in:
		return Silent
	case f.alone >= in:
		return Alone
	case f.reads >= enough(f.t.Every) && len(f.strikes) == 0 && f.misses == 0:
		return Same
	}
	return Waiting
}

// Device is the result for one address.
type Device struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	State   string `json:"state"`
	Reads   int    `json:"reads"`
	Values  int    `json:"values"`
	// Once counts the values that did not fit in some read, Missed the reads
	// that failed. State says whether it stayed so.
	Once        int          `json:"once"`
	Missed      int          `json:"missed"`
	Why         string       `json:"why,omitempty"`
	Differences []Difference `json:"differences,omitempty"`
}

// Report is the result so far.
type Report struct {
	Running bool       `json:"running"`
	From    time.Time  `json:"from"`
	To      *time.Time `json:"to,omitempty"`
	// Verdict: waiting, same, differs (a device differs or is unread), none.
	Verdict string `json:"verdict"`
	// Progress is the part of the reads a verdict takes, 0..100.
	Progress int      `json:"progress"`
	Reads    int      `json:"reads"`
	Values   int      `json:"values"`
	Once     int      `json:"once"`
	Missed   int      `json:"missed"`
	Devices  []Device `json:"devices"`
}

// worst orders the states of the jobs of one device; the first there is wins.
// Silent stands before Same: a device that went away after one of its jobs
// was compared did not agree.
var worst = []string{Differs, Unread, Waiting, Alone, Silent, Same}

// Report sums up by device: what needs a look first.
func (c *Comparison) Report() Report {
	r, _ := c.Result()
	return r
}

// Result is the report and the targets it is of, both of the same moment.
func (c *Comparison) Result() (Report, []Target) {
	c.mu.Lock()
	defer c.mu.Unlock()
	targets := make([]Target, 0, len(c.targets))
	for _, f := range c.targets {
		targets = append(targets, f.t)
	}
	return c.report(), targets
}

// report under mu.
func (c *Comparison) report() Report {
	r := Report{Running: c.ctx.Err() == nil, From: c.from.UTC(), Devices: []Device{}}
	if !r.Running && !c.to.IsZero() {
		to := c.to.UTC()
		r.To = &to
	}
	at := map[string]int{}
	had, need := 0, 0
	keys := slices.SortedFunc(maps.Keys(c.targets), func(a, b targetKey) int {
		return strings.Compare(a.address+a.job, b.address+b.job)
	})
	for _, k := range keys {
		f := c.targets[k]
		i, ok := at[k.address]
		if !ok {
			i = len(r.Devices)
			at[k.address] = i
			r.Devices = append(r.Devices, Device{Name: f.t.Name, Address: k.address, State: Same})
		}
		d := &r.Devices[i]
		st := f.state()
		if want := enough(f.t.Every); st == Waiting {
			had, need = had+min(f.reads, want-1), need+want
		} else {
			had, need = had+want, need+want
		}
		if slices.Index(worst, st) < slices.Index(worst, d.State) {
			d.State = st
		}
		d.Reads += f.reads
		d.Values += f.values
		d.Once += f.odd
		d.Missed += f.missed
		if st == Unread {
			d.Why = f.why
		}
		if st == Differs {
			for _, key := range slices.Sorted(maps.Keys(f.last)) {
				if f.strikes[key] >= 2 && len(d.Differences) < maxShown {
					d.Differences = append(d.Differences, f.last[key])
				}
			}
		}
	}
	if need > 0 {
		r.Progress = 100 * had / need
	}
	n := map[string]int{}
	for _, d := range r.Devices {
		n[d.State]++
		r.Reads += d.Reads
		r.Values += d.Values
		r.Once += d.Once
		r.Missed += d.Missed
	}
	switch {
	case n[Differs]+n[Unread] > 0:
		r.Verdict = Differs
	case n[Waiting] > 0:
		r.Verdict = Waiting
	case n[Same]+n[Alone] > 0:
		r.Verdict = Same
	default:
		r.Verdict = None
	}
	sort.SliceStable(r.Devices, func(i, j int) bool {
		a, b := r.Devices[i], r.Devices[j]
		if x, y := slices.Index(worst, a.State), slices.Index(worst, b.State); x != y {
			return x < y
		}
		return a.Name < b.Name
	})
	return r
}
