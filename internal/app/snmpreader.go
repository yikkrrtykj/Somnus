package app

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/prom"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/snmpread"
)

// Two programs can read the switches and firewalls for Prometheus: the SNMP
// Exporter and somnus-snmp (probe/snmp). Both are installed and run; the
// target lists say which one Prometheus asks, so changing over, and back,
// takes a click on the System health page and no file of the server. Before
// that the other one is asked beside the one in use and compared with it
// (package snmpread).

const (
	readerExporter = "exporter"
	readerSomnus   = "somnus"
)

// Reasons the API gives.
const (
	reasonReaderDown    = "snmp_reader_down"
	reasonNotCompared   = "snmp_reader_not_compared"
	reasonReaderUnknown = "snmp_reader_unknown"
)

// ownNews is how often somnus-snmp is told the communities: it keeps them in
// memory only.
const ownNews = 2 * time.Second

// comparisonResult is what stays of a comparison that ended.
type comparisonResult struct {
	Reader  string    `json:"reader"` // the program that was compared
	From    time.Time `json:"from"`
	To      time.Time `json:"to"`
	Verdict string    `json:"verdict"`
	Devices int       `json:"devices"`
	Values  int       `json:"values"`
	Once    int       `json:"once"`
	Missed  int       `json:"missed"`
}

// readerFile is DATA/snmp/reader.json. No file: the SNMP Exporter reads.
type readerFile struct {
	Reader string            `json:"reader"`
	Since  *time.Time        `json:"since,omitempty"`
	Last   *comparisonResult `json:"last,omitempty"`
	// Compared are the targets Last is of, "job address" to how they were
	// read (snmpread.Target.ReadAs). Missing in the file of 2.3.0.
	Compared map[string]string `json:"compared,omitempty"`
}

type snmpReader struct {
	path     string
	key      []byte            // of the fingerprints in Compared
	programs map[string]string // host:port
	authFile string            // the exporter's own auth.yml
	stored   snmpread.Stored
	logger   *slog.Logger
	client   *http.Client
	now      func() time.Time
	// publish writes the target lists again.
	publish func(context.Context)

	op sync.Mutex // one change at a time

	mu          sync.Mutex
	run         context.Context // of the service; comparisons end with it
	file        readerFile
	targets     []infra.SNMPTarget
	communities map[string]string // by the name of the auth
	auths       []byte            // for somnus-snmp; nil until the configuration is read
	told        []byte            // what it last confirmed
	quiet       bool              // it did not answer last time
	compared    string            // the program cmp asks
	cmp         *snmpread.Comparison
}

func newSNMPReader(dataDir, exporter, somnus, authFile string, key []byte, stored snmpread.Stored, logger *slog.Logger) *snmpReader {
	r := &snmpReader{path: filepath.Join(dataDir, "snmp", "reader.json"), key: key, programs: map[string]string{readerExporter: exporter, readerSomnus: somnus},
		authFile: authFile, stored: stored, logger: logger, now: time.Now, run: context.Background(),
		client: &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: nil, MaxIdleConns: 2, IdleConnTimeout: time.Minute}}}
	raw, err := os.ReadFile(r.path)
	if err == nil {
		err = json.Unmarshal(raw, &r.file)
	}
	if r.programs[r.file.Reader] == "" {
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			logger.Warn("the choice of the SNMP reader cannot be read; the SNMP Exporter reads", "error", err.Error())
		}
		r.file.Reader = readerExporter
	}
	return r
}

func otherReader(name string) string {
	if name == readerSomnus {
		return readerExporter
	}
	return readerSomnus
}

func (r *snmpReader) current() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.file.Reader
}

// label is the value of infra.SNMPReaderLabel for the program in use.
func (r *snmpReader) label() string {
	if r == nil || r.current() == readerExporter {
		return ""
	}
	return readerSomnus
}

// configure takes the communities and targets of an applied configuration.
// It reports whether somnus-snmp has the communities.
func (r *snmpReader) configure(ctx context.Context, auths map[string]exporterAuth, targets []infra.SNMPTarget) bool {
	lines, communities := make([]string, 0, len(auths)+1), map[string]string{}
	add := func(name string, community string) {
		if community != "" {
			communities[name] = community
			lines = append(lines, url.QueryEscape(name)+" "+url.QueryEscape(community)+"\n")
		}
	}
	for name, a := range auths {
		add(name, a.Community)
	}
	if raw, err := os.ReadFile(r.authFile); err == nil {
		add("global", exporterCommunity(raw, "global"))
	} else if r.authFile != "" && !errors.Is(err, os.ErrNotExist) {
		r.logger.Warn("the SNMP Exporter's own community cannot be read", "error", err.Error())
	}
	slices.Sort(lines)
	r.mu.Lock()
	r.auths, r.communities, r.targets = []byte(strings.Join(lines, "")), communities, targets
	cmp, compared := r.cmp, r.compareTargets()
	r.mu.Unlock()
	ok := r.tell(ctx)
	if cmp != nil {
		cmp.Follow(compared)
	}
	return ok
}

// tell gives somnus-snmp the communities.
func (r *snmpReader) tell(ctx context.Context) bool {
	r.mu.Lock()
	body := r.auths
	r.mu.Unlock()
	if body == nil {
		return false
	}
	err := r.post(ctx, body)
	r.mu.Lock()
	defer r.mu.Unlock()
	if quiet := err != nil; quiet != r.quiet && ctx.Err() == nil {
		if r.quiet = quiet; quiet {
			r.logger.Warn("somnus-snmp does not answer", "error", err.Error())
		} else {
			r.logger.Info("somnus-snmp answers again")
		}
	}
	if err == nil {
		r.told = body
	}
	return bytes.Equal(r.told, r.auths)
}

func (r *snmpReader) post(ctx context.Context, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+r.programs[readerSomnus]+"/v1/auths", bytes.NewReader(body))
	if err != nil {
		return err
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return errors.New("no connection") // never the body
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return nil
}

// Run keeps somnus-snmp told until ctx ends, and ends the comparison then.
func (r *snmpReader) Run(ctx context.Context) {
	r.mu.Lock()
	r.run = ctx
	r.mu.Unlock()
	tick := time.NewTicker(ownNews)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			r.op.Lock()
			defer r.op.Unlock()
			r.finish()
			return
		case <-tick.C:
			r.tell(ctx)
			r.op.Lock()
			if r.mu.Lock(); r.cmp != nil && !r.cmp.Running() {
				r.mu.Unlock()
				r.finish() // its time is over
			} else {
				r.mu.Unlock()
			}
			r.op.Unlock()
		}
	}
}

// compareTargets are the targets there are now, for a comparison. Under mu.
func (r *snmpReader) compareTargets() []snmpread.Target {
	out := make([]snmpread.Target, 0, len(r.targets))
	for _, t := range r.targets {
		j := infra.SNMPJobs[t.Job]
		// A fingerprint, as the configuration has of its secrets: the
		// community itself goes into no file of ours.
		mac := hmac.New(sha256.New, r.key)
		mac.Write([]byte(j.Module + "\x00" + r.communities[cmp.Or(t.Auth, "global")]))
		out = append(out, snmpread.Target{Job: t.Job, Module: j.Module, Address: t.Address, Name: t.Name, Auth: t.Auth, ReadAs: hex.EncodeToString(mac.Sum(nil)[:16]), Label: j.Label, Every: j.Every})
	}
	return out
}

func comparedOf(targets []snmpread.Target) map[string]string {
	out := make(map[string]string, len(targets))
	for _, t := range targets {
		out[t.Job+" "+t.Address] = t.ReadAs
	}
	return out
}

// finish ends the comparison, if one runs, and keeps its result. Under op.
func (r *snmpReader) finish() {
	r.mu.Lock()
	run, reader := r.cmp, r.compared
	r.mu.Unlock()
	if run == nil {
		return
	}
	run.Stop()
	res, compared := r.resultOf(run, reader)
	r.mu.Lock()
	if r.file.Last != nil && r.file.Last.From.Equal(res.From) {
		r.mu.Unlock()
		return
	}
	r.file.Last, r.file.Compared = res, compared
	file := r.file
	r.mu.Unlock()
	if err := r.save(file); err != nil {
		r.logger.Warn("the result of the SNMP comparison cannot be kept", "error", err.Error())
	}
}

// resultOf is the result of a comparison so far and what it is of.
func (r *snmpReader) resultOf(run *snmpread.Comparison, reader string) (*comparisonResult, map[string]string) {
	rep, of := run.Result()
	res := &comparisonResult{Reader: reader, From: rep.From, To: r.now().UTC(), Verdict: rep.Verdict, Devices: len(rep.Devices), Values: rep.Values, Once: rep.Once, Missed: rep.Missed}
	if rep.To != nil {
		res.To = *rep.To
	}
	return res, comparedOf(of)
}

func (r *snmpReader) save(f readerFile) error {
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return writePrivate(r.path, append(raw, '\n'))
}

// healthy asks a program whether it runs.
func (r *snmpReader) healthy(ctx context.Context, name string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+r.programs[name]+"/-/healthy", nil)
	if err != nil {
		return false
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return resp.StatusCode == http.StatusOK
}

func readerDown() error {
	return apperr.Reasoned(apperr.CodeUnavailable, reasonReaderDown, "the program does not answer", nil)
}

// Compare starts or ends the comparison of the program not in use.
func (r *snmpReader) Compare(ctx context.Context, on bool) error {
	r.op.Lock()
	defer r.op.Unlock()
	if !on {
		r.finish()
		return nil
	}
	r.mu.Lock()
	running := r.cmp != nil && r.cmp.Running()
	other, run, targets := otherReader(r.file.Reader), r.run, r.compareTargets()
	r.mu.Unlock()
	if running {
		return nil
	}
	if !r.healthy(ctx, other) {
		return readerDown()
	}
	r.finish()
	started := snmpread.Start(run, r.stored, r.programs[other], targets)
	r.mu.Lock()
	r.cmp, r.compared = started, other
	targets = r.compareTargets()
	r.mu.Unlock()
	started.Follow(targets) // a configuration applied meanwhile
	return nil
}

// lastCounts is how long the result of a comparison that ended stands.
const lastCounts = 48 * time.Hour

// Why a comparison that agreed no longer counts.
const (
	staleChanged = "changed" // a device came since, or is read with or for something else
	staleOld     = "old"
	staleUnknown = "unknown" // 2.3.0 did not note what was compared
)

// Stale is a result that agreed and does not count any more.
type Stale struct {
	Reason string `json:"reason"`
	// Devices are what was not compared (changed).
	Devices []infra.NameAddr `json:"devices,omitempty"`
}

// agreed reports whether somnus-snmp read what the exporter read, in the
// comparison there is or, when the service restarted since, in the last one.
// It has to have been asked for every target there is now, and with the same
// community. What the devices are called does not matter, nor do those that
// are gone. A result that only fails that is told as stale.
func (r *snmpReader) agreed() (bool, *Stale) {
	r.mu.Lock()
	run, reader, res, compared := r.cmp, r.compared, r.file.Last, r.file.Compared
	r.mu.Unlock()
	if run != nil {
		res, compared = r.resultOf(run, reader)
	}
	// After the result: a target configured meanwhile is not in it.
	r.mu.Lock()
	now := r.compareTargets()
	r.mu.Unlock()
	if res == nil || res.Reader != readerSomnus || res.Verdict != snmpread.Same || len(now) == 0 {
		return false, nil
	}
	if r.now().Sub(res.To) >= lastCounts {
		return false, &Stale{Reason: staleOld}
	}
	if compared == nil {
		return false, &Stale{Reason: staleUnknown}
	}
	st := &Stale{Reason: staleChanged}
	for _, t := range now {
		if compared[t.Job+" "+t.Address] != t.ReadAs && !slices.ContainsFunc(st.Devices, func(d infra.NameAddr) bool { return d.Address == t.Address }) {
			st.Devices = append(st.Devices, infra.NameAddr{Name: t.Name, Address: t.Address})
		}
	}
	if len(st.Devices) > 0 {
		return false, st
	}
	return true, nil
}

// Use changes over to a program. somnus-snmp has to have agreed with the
// exporter in a comparison, unless force says to change anyway; going back
// to the exporter needs none.
func (r *snmpReader) Use(ctx context.Context, name string, force bool) error {
	r.op.Lock()
	defer r.op.Unlock()
	if r.programs[name] == "" {
		return apperr.Reasoned(apperr.CodeBadRequest, reasonReaderUnknown, "unknown reader", nil)
	}
	r.mu.Lock()
	file := r.file
	r.mu.Unlock()
	if file.Reader == name {
		return nil
	}
	if !r.healthy(ctx, name) {
		return readerDown()
	}
	if name == readerSomnus && !force {
		if ok, _ := r.agreed(); !ok {
			return apperr.Reasoned(apperr.CodeConflict, reasonNotCompared, "the two programs have not agreed yet", nil)
		}
	}
	r.finish()
	now := r.now().UTC().Truncate(time.Second)
	r.mu.Lock()
	file = r.file
	r.mu.Unlock()
	file.Reader, file.Since = name, &now
	if err := r.save(file); err != nil {
		return fmt.Errorf("keep the choice of the SNMP reader: %w", err)
	}
	r.mu.Lock()
	r.file = file
	// The detailed result was against the other program.
	r.cmp = nil
	r.mu.Unlock()
	r.logger.Info("SNMP reader changed", "reader", name)
	r.publish(ctx)
	return nil
}

// ReaderStatus is the page view.
type ReaderStatus struct {
	Reader   string          `json:"reader"`
	Since    *time.Time      `json:"since,omitempty"`
	Programs map[string]bool `json:"programs"` // answers
	// Agreed: somnus-snmp may take over without being forced to.
	Agreed bool `json:"agreed"`
	// Stale: it might have, but its comparison has to be made again.
	Stale *Stale `json:"stale,omitempty"`
	// Reading is how the program in use fares, from what Prometheus stored
	// since it is in use.
	Reading ReadingStatus `json:"reading"`
	// Comparison is the one that runs or ran since the service started, Last
	// the result of the last one that ended.
	Comparison *snmpread.Report  `json:"comparison,omitempty"`
	Compared   string            `json:"compared,omitempty"`
	Last       *comparisonResult `json:"last,omitempty"`
}

// ReadingStatus counts devices: read by every job, not answering some, and
// not asked yet.
type ReadingStatus struct {
	Known   bool             `json:"known"` // Prometheus answered
	Total   int              `json:"total"`
	OK      int              `json:"ok"`
	Failing []infra.NameAddr `json:"failing"`
}

// Status answers the page.
func (r *snmpReader) Status(ctx context.Context) ReaderStatus {
	r.mu.Lock()
	st := ReaderStatus{Reader: r.file.Reader, Since: r.file.Since, Programs: map[string]bool{}, Last: r.file.Last}
	run, targets := r.cmp, r.targets
	st.Compared = r.compared
	r.mu.Unlock()
	if st.Agreed, st.Stale = r.agreed(); st.Reader != readerExporter {
		st.Stale = nil // it is in use
	}
	if run != nil {
		rep := run.Report()
		st.Comparison = &rep
	} else {
		st.Compared = ""
	}
	for name := range r.programs {
		st.Programs[name] = r.healthy(ctx, name)
	}
	st.Reading = r.reading(ctx, targets, st.Since)
	return st
}

// reading looks at the last read of every target. The slow jobs come round
// every ten minutes: right after a change they are not counted yet.
func (r *snmpReader) reading(ctx context.Context, targets []infra.SNMPTarget, since *time.Time) ReadingStatus {
	out := ReadingStatus{Failing: []infra.NameAddr{}}
	jobs := strings.Join(infra.StandaloneSNMPJobs, "|")
	raw, err := r.stored.QueryRawSamples(ctx, `up{job=~"`+jobs+`"}[11m]`, r.now())
	if err != nil {
		return out
	}
	out.Known = true
	type key struct{ job, address string }
	last := map[key]prom.Sample{}
	for _, s := range raw {
		j := infra.SNMPJobs[s.Labels["job"]]
		k := key{s.Labels["job"], s.Labels[j.Label]}
		if n := len(s.Samples); n > 0 && s.Samples[n-1].T > last[k].T && (since == nil || s.Samples[n-1].T >= float64(since.Unix())) {
			last[k] = s.Samples[n-1]
		}
	}
	type device struct {
		name          string
		asked, failed bool
	}
	byAddress, order := map[string]*device{}, []string{}
	for _, t := range targets {
		d := byAddress[t.Address]
		if d == nil {
			d = &device{name: t.Name}
			byAddress[t.Address] = d
			order = append(order, t.Address)
		}
		if s, ok := last[key{t.Job, t.Address}]; ok {
			d.asked = true
			d.failed = d.failed || s.V != 1
		}
	}
	out.Total = len(order)
	for _, a := range order {
		switch d := byAddress[a]; {
		case d.failed:
			out.Failing = append(out.Failing, infra.NameAddr{Name: d.name, Address: a})
		case d.asked:
			out.OK++
		}
	}
	return out
}

// exporterCommunity finds the community of a v2c auth in the exporter's own
// auth.yml: the file install.sh writes and the manual has the operator edit,
// or the same as JSON. "" for anything else (another version, a file laid
// out differently): somnus-snmp then says it does not know the auth.
func exporterCommunity(raw []byte, auth string) string {
	var file struct {
		Auths map[string]exporterAuth `json:"auths"`
	}
	if json.Unmarshal(raw, &file) == nil {
		if a := file.Auths[auth]; a.Version == 2 {
			return a.Community
		}
		return ""
	}
	// Path of the names above the line, by indentation.
	type level struct {
		indent int
		name   string
	}
	var at []level
	community, version := "", ""
	for line := range strings.Lines(string(raw)) {
		line = strings.TrimRight(line, "\r\n")
		text := strings.TrimLeft(line, " ")
		if text == "" || text[0] == '#' || strings.HasPrefix(text, "---") {
			continue
		}
		indent := len(line) - len(text)
		name, value, ok := strings.Cut(text, ":")
		if !ok || value != "" && value[0] != ' ' {
			return "" // not a mapping: not the file described above
		}
		for len(at) > 0 && at[len(at)-1].indent >= indent {
			at = at[:len(at)-1]
		}
		at = append(at, level{indent, yamlScalar(name)})
		if len(at) != 3 || at[0].name != "auths" || at[1].name != auth {
			continue
		}
		switch at[2].name {
		case "community":
			community = yamlScalar(value)
		case "version":
			version = yamlScalar(value)
		}
	}
	if version != "2" {
		return ""
	}
	return community
}

// yamlScalar is a plain or quoted value on one line.
func yamlScalar(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 1 && s[0] == '\'' {
		if v, _, ok := strings.Cut(strings.ReplaceAll(s[1:], "''", "\x00"), "'"); ok {
			return strings.ReplaceAll(v, "\x00", "'")
		}
		return ""
	}
	if len(s) > 1 && s[0] == '"' {
		dec := json.NewDecoder(strings.NewReader(s))
		var v string
		if dec.Decode(&v) != nil {
			return ""
		}
		return v
	}
	v, _, _ := strings.Cut(s, " #")
	return strings.TrimSpace(v)
}

// snmpReaderView is the reader for the API.
type snmpReaderView struct{ *snmpReader }

func (v snmpReaderView) Status(ctx context.Context) any { return v.snmpReader.Status(ctx) }
