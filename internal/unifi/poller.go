package unifi

import (
	"context"
	"maps"
	"reflect"
	"slices"
	"sync"
	"time"
)

const (
	// A new AP is reported soon after the controller lists it (V1 read it
	// every 10 seconds). It costs the controller two small requests on a
	// session that is open.
	pollEvery = 5 * time.Second
	// A refused login is tried again slowly: the account must not be locked
	// while somebody corrects the password. New settings are tried at once.
	loginPause = 5 * time.Minute
	limitPause = 2 * time.Minute
)

// Reading is the last answer of a controller.
type Reading struct {
	Controller string // Host of its address
	APs        []AP   // of the last good read
	// Stations are the devices on the WiFi; StationsOK: they were listed.
	Stations   []Station
	StationsOK bool
	Sites      []string  // every site of the controller
	At         time.Time // of the last good read
	// Err is the code of the read that failed after it, at ErrAt.
	Err   string
	ErrAt time.Time
}

// Poller reads the controller of every configured Workspace.
type Poller struct {
	// OnChange runs after a read that lists other APs than the one before,
	// or an AP under another name, address or state (nil: nothing does).
	OnChange func()
	// Journal keeps what happened to the APs (nil: nothing is kept).
	Journal *Journal

	mu   sync.Mutex
	jobs map[string]*job
	wake chan struct{}
}

type job struct {
	ws     string
	was    map[string]*apWas // by MAC; only its poll uses it
	set    Settings
	client *Client
	next   time.Time
	busy   bool
	last   Reading
}

// NewPoller returns an idle poller.
func NewPoller() *Poller {
	return &Poller{jobs: map[string]*job{}, wake: make(chan struct{}, 1)}
}

// Apply sets the controllers to read; unchanged ones keep their session.
func (p *Poller) Apply(sets map[string]Settings) {
	p.mu.Lock()
	defer p.mu.Unlock()
	maps.DeleteFunc(p.jobs, func(ws string, j *job) bool {
		if s, ok := sets[ws]; ok && reflect.DeepEqual(s, j.set) {
			return false
		}
		j.client.Close()
		return true
	})
	for ws, s := range sets {
		if p.jobs[ws] == nil {
			p.jobs[ws] = &job{ws: ws, was: map[string]*apWas{}, set: s, client: New(s)}
		}
	}
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// Get returns the last reading of ws; ok is false without a controller.
func (p *Poller) Get(ws string) (Reading, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	j := p.jobs[ws]
	if j == nil {
		return Reading{}, false
	}
	r := j.last
	r.Controller = Host(j.set.URL)
	return r, true
}

// Run polls until ctx ends.
func (p *Poller) Run(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		now := time.Now()
		p.mu.Lock()
		for _, j := range p.jobs {
			if j.busy || now.Before(j.next) {
				continue
			}
			j.busy = true
			wg.Go(func() { p.poll(ctx, j) })
		}
		p.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-p.wake:
		}
	}
}

func (p *Poller) poll(ctx context.Context, j *job) {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	aps, sites, err := j.client.Read(ctx)
	stations, listed := j.client.Stations()
	now := time.Now()
	if err == nil {
		// Not saved now, it is with the next one.
		_ = p.Journal.add(j.ws, compare(j.was, aps, now), now)
	}
	changed := false
	p.mu.Lock()
	j.busy = false
	j.next = now.Add(pollEvery)
	switch code := CodeOf(err); code {
	case "":
		changed = !slices.EqualFunc(aps, j.last.APs, func(a, b AP) bool {
			return a.MAC == b.MAC && a.IP == b.IP && a.Name == b.Name && a.Online == b.Online
		})
		j.last = Reading{APs: aps, Stations: stations, StationsOK: listed, Sites: sites, At: now}
	case ErrLogin, ErrTwoFactor:
		j.last.Err, j.last.ErrAt, j.next = code, now, now.Add(loginPause)
	case ErrRateLimited:
		j.last.Err, j.last.ErrAt, j.next = code, now, now.Add(limitPause)
	default:
		j.last.Err, j.last.ErrAt = code, now
	}
	p.mu.Unlock()
	if changed && p.OnChange != nil {
		p.OnChange()
	}
}
