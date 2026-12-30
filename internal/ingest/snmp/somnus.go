package snmp

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Somnus has somnus-snmp read the devices (POST /v1/device, probe/snmp). It
// decides in which order a device is asked, what need not be asked again and
// what each make does its own way; what comes back is a Report.
type Somnus struct {
	url    string
	client *http.Client
}

// NewSomnus takes the address somnus-snmp listens at.
func NewSomnus(listen string) *Somnus {
	return &Somnus{url: "http://" + listen + "/v1/device", client: &http.Client{Transport: &http.Transport{Proxy: nil,
		MaxIdleConns: 64, MaxIdleConnsPerHost: 64, IdleConnTimeout: time.Minute}}}
}

const (
	// somnusBack is how long a question waits for a program that does not
	// answer: the service manager starts it again after a second.
	somnusBack  = 4 * time.Second
	somnusRetry = 250 * time.Millisecond
	// somnusPatience bounds a question whose context has no end.
	somnusPatience = 5 * time.Minute
	// maxSomnusAnswer holds the largest forwarding table with room to spare.
	maxSomnusAnswer = 32 << 20
)

// Dial is a Dialer.
func (p *Somnus) Dial(_ context.Context, target netip.AddrPort, cred Credentials, lim Limits) (Device, error) {
	if err := cred.Validate(); err != nil {
		return nil, &Error{ErrProtocol, err.Error()}
	}
	if err := lim.Validate(); err != nil {
		return nil, &Error{ErrProtocol, err.Error()}
	}
	if !target.IsValid() || target.Port() == 0 {
		return nil, &Error{ErrProtocol, "invalid target"}
	}
	return &somnusDevice{p: p, target: target, cred: cred, lim: lim}, nil
}

type somnusDevice struct {
	p      *Somnus
	target netip.AddrPort
	cred   Credentials
	lim    Limits
	spare  time.Duration
	used   Usage
}

func (d *somnusDevice) Space(total time.Duration) { d.spare = total }
func (d *somnusDevice) Usage() Usage              { return d.used }
func (d *somnusDevice) Close() error              { return nil }

// memoNames name the memories of this process; somnus-snmp drops those it
// is not asked for any more.
var (
	memoProcess = rand.Text()
	memoCount   atomic.Int64
)

// nameLocked is what somnus-snmp keeps the memory of this agent under.
func (m *Memo) nameLocked() string {
	if m.name == "" {
		m.name = memoProcess + "-" + strconv.FormatInt(memoCount.Add(1), 10)
	}
	return m.name
}

type question struct{ strings.Builder }

func (q *question) line(key, value string) { q.WriteString(key + " " + value + "\n") }
func (q *question) num(key string, n int64) {
	if n > 0 {
		q.line(key, strconv.FormatInt(n, 10))
	}
}
func (q *question) nums(key string, list []int) {
	if len(list) > 0 {
		s := make([]string, len(list))
		for i, n := range list {
			s[i] = strconv.Itoa(n)
		}
		q.line(key, strings.Join(s, ","))
	}
}

// ask puts a question and decodes the answer. at is when the answer came.
func (d *somnusDevice) ask(ctx context.Context, do string, more func(*question), into any) (at time.Time, _ *Error) {
	patience := somnusPatience
	if end, ok := ctx.Deadline(); ok {
		// What it has read by then is worth more than a broken connection.
		left := time.Until(end)
		patience = min(patience, left-min(left/10, 300*time.Millisecond))
	}
	if ctx.Err() != nil || patience < time.Millisecond {
		return time.Now(), classify(ctx, context.DeadlineExceeded)
	}
	giveUp := time.Now().Add(min(somnusBack, patience))
	for {
		var q question
		q.line("do", do)
		q.line("address", d.target.Addr().Unmap().String())
		q.num("port", int64(d.target.Port()))
		q.line("community", url.QueryEscape(d.cred.Community))
		q.num("patience", patience.Milliseconds())
		q.num("space", d.spare.Milliseconds())
		q.num("timeout", d.lim.RequestTimeout.Milliseconds())
		q.num("tries", int64(d.lim.Retries)+1)
		q.num("repetitions", int64(d.lim.MaxRepetitions))
		q.num("objects", int64(d.lim.MaxOIDsPerGet))
		q.num("rows", int64(d.lim.MaxRowsPerWalk))
		q.num("steps", int64(d.lim.MaxStepsPerWalk))
		q.num("requests", int64(d.lim.MaxRequests))
		q.num("bytes", d.lim.MaxResponseBytes)
		if more != nil {
			more(&q)
		}
		began := time.Now()
		at, body, err := d.p.post(ctx, q.String())
		if err == nil {
			if json.Unmarshal(body, into) != nil {
				return at, &Error{ErrTransport, "somnus-snmp gave an answer that cannot be read"}
			}
			return at, nil
		}
		if ctx.Err() != nil {
			return time.Now(), classify(ctx, ctx.Err())
		}
		if errors.Is(err, errRefusedQuestion) || time.Now().After(giveUp) {
			return time.Now(), &Error{ErrTransport, "somnus-snmp does not answer"}
		}
		// It is being started again. Nothing was read, or nothing is known of
		// it: asked anew, with the time that is left.
		t := time.NewTimer(somnusRetry)
		select {
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
		}
		patience = max(patience-time.Since(began), time.Millisecond)
	}
}

var errRefusedQuestion = errors.New("refused")

func (p *Somnus) post(ctx context.Context, body string) (time.Time, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.url, strings.NewReader(body))
	if err != nil {
		return time.Now(), nil, err
	}
	resp, err := p.client.Do(req)
	at := time.Now()
	if err != nil {
		return at, nil, err
	}
	defer resp.Body.Close()
	var b bytes.Buffer
	b.Grow(int(max(0, min(resp.ContentLength, maxSomnusAnswer))))
	if _, err := io.Copy(&b, io.LimitReader(resp.Body, maxSomnusAnswer)); err != nil {
		return at, nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return at, nil, errRefusedQuestion
	}
	return at, b.Bytes(), nil
}

func (d *somnusDevice) spent(u Usage) {
	d.used.Requests += u.Requests
	d.used.BytesSent += u.BytesSent
	d.used.BytesReceived += u.BytesReceived
}

// somnusReport is a Report as somnus-snmp writes it: with what a Report
// keeps out of its own encoding, and ages in place of times.
type somnusReport struct {
	Report
	BegunAgo  int64          `json:"begun_ago"`
	SystemAgo int64          `json:"system_ago"`
	StackRing int            `json:"stack_ring"`
	Optics    []OpticReading `json:"optics"`
	Hardware  *struct {
		Temperatures, Fans, Supplies []EnvPart
		PoE                          []PoEBudget
		Ports                        []PoEPort
	} `json:"hardware"`
	Anew bool `json:"anew"`
}

func (d *somnusDevice) Collect(ctx context.Context, c Collector, caps map[string]bool) Report {
	name := ""
	if c.Memo != nil {
		c.Memo.mu.Lock()
		defer c.Memo.mu.Unlock()
		name = c.Memo.nameLocked()
	}
	started := time.Now()
	var got somnusReport
	at, err := d.ask(ctx, "read", func(q *question) {
		var parts []string
		for p, on := range caps {
			if on && p != CapSystem {
				parts = append(parts, p)
			}
		}
		slices.Sort(parts)
		q.line("parts", strings.Join(parts, ","))
		if name != "" {
			q.line("memo", name)
		}
		q.num("fdb_rows", int64(c.MaxFDBRows))
		q.num("neighbours", int64(c.MaxNeighbors))
		q.num("arp_rows", int64(c.MaxARPRows))
		switch {
		case c.HardwareNow:
			q.line("hardware", "now")
		case c.Hardware:
			q.line("hardware", "due")
		}
		if c.Serial {
			q.line("serial", "yes")
		}
		q.nums("seats", c.Seats)
		q.nums("vlans", c.VLANs)
		if len(c.APs) > 0 {
			q.line("aps", strings.Join(c.APs, ","))
		}
		q.nums("ap_vlans", c.APVLANs)
		q.nums("arp_vlans", c.ARPVLANs)
	}, &got)
	if err != nil {
		return Report{Started: started, Finished: at, Sections: map[string]Section{CapSystem: failedSection(err, 0)}, Error: err.Category}
	}
	r := got.Report
	r.Started, r.Finished = at.Add(-time.Duration(got.BegunAgo)), at
	if r.SystemOK {
		r.SystemAt = at.Add(-time.Duration(got.SystemAgo))
	}
	r.StackRing, r.Optics = got.StackRing, got.Optics
	if h := got.Hardware; h != nil {
		r.Hardware = &Hardware{At: r.SystemAt, Temperatures: h.Temperatures, Fans: h.Fans, Supplies: h.Supplies, PoE: h.PoE, Ports: h.Ports}
	}
	if r.SystemOK {
		r.Model = model(r)
	}
	if got.Anew && c.Memo != nil {
		c.Memo.remembered = remembered{} // another device, or started again
	}
	d.spent(r.Usage)
	return r
}

func (d *somnusDevice) LateModel(ctx context.Context, memo *Memo, r Report) string {
	return lateModel(ctx, memo, r, func(ctx context.Context) []EntityRow {
		var got struct {
			Entities []EntityRow `json:"entities"`
			Usage    Usage       `json:"usage"`
		}
		_, _ = d.ask(ctx, "model", func(q *question) { q.line("memo", memo.nameLocked()) }, &got)
		d.spent(got.Usage)
		return got.Entities
	})
}

// somnusError is the failure an answer tells of.
func somnusError(category string) error {
	if category == "" {
		return nil
	}
	return &Error{category, "read by somnus-snmp"}
}

func (d *somnusDevice) Identity(ctx context.Context) (SystemIdentity, error) {
	var got struct {
		Descr    string `json:"descr"`
		ObjectID string `json:"object_id"`
		Name     string `json:"name"`
		Services int64  `json:"services"`
		Error    string `json:"error"`
		Usage    Usage  `json:"usage"`
	}
	if _, err := d.ask(ctx, "identity", nil, &got); err != nil {
		return SystemIdentity{}, err
	}
	d.spent(got.Usage)
	return SystemIdentity{SysDescr: got.Descr, SysObjectID: got.ObjectID, SysName: got.Name, SysServices: got.Services}, somnusError(got.Error)
}

// somnusPorts is an answer about ports, by name or by ifIndex.
type somnusPorts struct {
	Ports []struct {
		Name       string            `json:"name"`
		IfIndex    int               `json:"if_index"`
		Status     int               `json:"status"`
		In         uint64            `json:"in"`
		Out        uint64            `json:"out"`
		Kinds      map[string]uint64 `json:"kinds"`
		SpeedMbps  int               `json:"speed_mbps"`
		HalfDuplex bool              `json:"half_duplex"`
	} `json:"ports"`
	Error string `json:"error"`
	Usage Usage  `json:"usage"`
}

func (d *somnusDevice) ports(ctx context.Context, do string, ports []int) (somnusPorts, error) {
	var got somnusPorts
	if _, err := d.ask(ctx, do, func(q *question) { q.nums("ports", ports) }, &got); err != nil {
		return got, err
	}
	d.spent(got.Usage)
	return got, somnusError(got.Error)
}

func (d *somnusDevice) PortStates(ctx context.Context) (map[string]int, error) {
	got, err := d.ports(ctx, "ports", nil)
	if got.Error == "incomplete" {
		return nil, ErrPortStateIncomplete
	}
	if err != nil {
		return nil, err
	}
	out := make(map[string]int, len(got.Ports))
	for _, p := range got.Ports {
		out[p.Name] = p.Status
	}
	return out, nil
}

func (d *somnusDevice) PortErrors(ctx context.Context, ports []int) (map[int]PortErrors, error) {
	out := map[int]PortErrors{}
	if len(ports) == 0 {
		return out, nil
	}
	got, err := d.ports(ctx, "errors", ports)
	for _, p := range got.Ports {
		if p.Kinds == nil {
			p.Kinds = map[string]uint64{}
		}
		out[p.IfIndex] = PortErrors{In: p.In, Out: p.Out, Kinds: p.Kinds}
	}
	return out, err
}

func (d *somnusDevice) OperStatus(ctx context.Context, ports []int) map[int]int {
	out := map[int]int{}
	if len(ports) == 0 {
		return out
	}
	got, _ := d.ports(ctx, "oper", ports)
	for _, p := range got.Ports {
		out[p.IfIndex] = p.Status
	}
	return out
}

func (d *somnusDevice) Links(ctx context.Context, ports []int) map[int]Link {
	out := map[int]Link{}
	if len(ports) == 0 {
		return out
	}
	got, _ := d.ports(ctx, "links", ports)
	for _, p := range got.Ports {
		out[p.IfIndex] = Link{p.SpeedMbps, p.HalfDuplex}
	}
	return out
}
