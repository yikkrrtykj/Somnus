package app

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/identity"
)

// pingAnswers is a Prometheus whose Blackbox jobs get an answer from every
// address but the one in down.
type pingAnswers struct{ down atomic.Value }

var (
	labelJob  = regexp.MustCompile(`job="([a-z-]+-ping)"`)
	labelAddr = regexp.MustCompile(`(target_ip|instance)=~?"([^"]*)"`)
)

func (p *pingAnswers) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	q := r.FormValue("query")
	job, addr := labelJob.FindStringSubmatch(q), labelAddr.FindStringSubmatch(q)
	if strings.Contains(q, "sysHAStatus") {
		at := time.Now().Unix()
		_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"matrix","result":[
			{"metric":{"__name__":"sysHAStatus","job":"infra-fw-ha-snmp","target_ip":"192.0.2.252"},"values":[[%d,"4"]]},
			{"metric":{"__name__":"sysHAStatus","job":"infra-fw-ha-snmp","target_ip":"192.0.2.253"},"values":[[%d,"3"]]}]}}`, at, at)
		return
	}
	if job == nil || addr == nil || !strings.Contains(q, "probe_success") {
		_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
		return
	}
	now := float64(time.Now().UnixMilli()) / 1000
	down, _ := p.down.Load().(string)
	var out []string
	for _, a := range strings.Split(strings.NewReplacer(`\\.`, ".", `\.`, ".").Replace(addr[2]), "|") {
		ok := "1"
		if a == down {
			ok = "0"
		}
		for _, s := range [][3]string{{"probe_success", "", ok}, {"probe_icmp_duration_seconds", `,"phase":"rtt"`, "0.002"}, {"up", "", "1"}} {
			var vals []string
			for i := 10; i >= 0; i-- {
				vals = append(vals, fmt.Sprintf(`[%.3f,%q]`, now-float64(i), s[2]))
			}
			out = append(out, fmt.Sprintf(`{"metric":{"__name__":%q,"job":%q,%q:%q%s},"values":[%s]}`, s[0], job[1], addr[1], a, s[1], strings.Join(vals, ",")))
		}
	}
	_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"matrix","result":[`+strings.Join(out, ",")+`]}}`)
}

// An event filled in on the pages from nothing (the document is what the
// pages write, held to it by web/e2e/config-filled-in.spec.ts) runs without
// any file of the server being touched: every device is polled, pinged and
// shown, and a device that goes down reaches Feishu.
func TestFilledInOnThePagesAlone(t *testing.T) {
	unifi := &fakeUniFi{}
	unifi.aps.Store([]string{"AP-1=198.51.100.201"})
	controller := httptest.NewTLSServer(unifi)
	defer controller.Close()
	prom := &pingAnswers{}
	b := newBlankInstall(t, prom.ServeHTTP)
	body, err := os.ReadFile("../../fixtures/v2/config/filled-in.json")
	if err != nil {
		t.Fatal(err)
	}
	_, rev, err := b.a.ConfigSvc.Active(context.Background(), blankWS)
	if err != nil {
		t.Fatal(err)
	}
	b.applyBody(bytes.ReplaceAll(body, []byte("https://192.0.2.5"), []byte(controller.URL)), rev.Revision)

	// The two switches and the firewall answer SNMP; the members of the
	// firewall and the servers are never asked who they are.
	for addr, role := range map[string]string{"192.0.2.1": "core", "192.0.2.11": "access", "192.0.2.254": "firewall"} {
		kind := "switch"
		if role == "firewall" {
			kind = "firewall"
		}
		o := identity.Observation{ObservedAt: time.Now(), Source: "snmp", ManagementAddress: addr, Hostname: role, Vendor: "cisco",
			Serial: "SN" + addr, BootEpoch: "b1", Kind: kind, Role: role}
		if kind == "firewall" {
			// The page asks a firewall for its interfaces and WAN lines, not
			// for a serial: there is only its address to know it by.
			o.Vendor, o.Serial, o.SysObjectID = "", "", "1.3.6.1.4.1.28557.1.65535"
		}
		if _, err := b.a.Inventory.Ingest(context.Background(), blankWS, o); err != nil {
			t.Fatal(err)
		}
	}

	want := []string{
		"infra-core-ping 192.0.2.1", "infra-dist-ping 192.0.2.11",
		"infra-fw-ping 192.0.2.254", "infra-fw-unit-ping 192.0.2.252", "infra-fw-unit-ping 192.0.2.253", "infra-isp-ping 203.0.113.1",
		"infra-srv-ping 198.51.100.10", "infra-srv-ping 198.51.100.77",
		"infra-ap-ping 198.51.100.201", "player-ping 198.51.100.111",
	}
	sort.Strings(want)
	states := func() string {
		v, _ := b.a.Ping.Get(blankWS)
		if v == nil {
			return ""
		}
		var out []string
		for _, x := range v.Targets {
			out = append(out, fmt.Sprintf("%s %s %s", x.Job, x.Address, x.State))
		}
		sort.Strings(out)
		return strings.Join(out, "\n")
	}
	last := ""
	defer func() {
		if t.Failed() {
			t.Log(last)
		}
	}()
	waitUntil(t, 60*time.Second, "not every device is pinged and up", func() bool {
		last = states()
		return last == strings.Join(want, " up\n")+" up"
	})
	// The new device cards know the devices that answered SNMP and the AP,
	// not what is only typed in.
	var arrived []string
	list, err := b.a.alertDevices(context.Background(), blankWS)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range list {
		arrived = append(arrived, fmt.Sprintf("%s %s %v", d.Name, d.Address, d.AP))
	}
	sort.Strings(arrived)
	if got := strings.Join(arrived, ", "); got != "AP-1 198.51.100.201 true, access 192.0.2.11 false, core 192.0.2.1 false, firewall 192.0.2.254 false" {
		t.Errorf("devices for the cards: %s", got)
	}
	// Prometheus is told all of it: the devices to ping, and those whose
	// counters are read over SNMP.
	files := func(kind string) string {
		var all strings.Builder
		names, _ := filepath.Glob(filepath.Join(b.dir, "targets", kind, "*.json"))
		for _, n := range names {
			raw, err := os.ReadFile(n)
			if err != nil {
				t.Fatal(err)
			}
			all.Write(raw)
		}
		return all.String()
	}
	published := files("infra") + files("ap") + files("players")
	for _, w := range want {
		if a := strings.Fields(w)[1]; !strings.Contains(published, a) {
			t.Errorf("%s is not published", a)
		}
	}
	for _, a := range []string{"192.0.2.1", "192.0.2.11", "192.0.2.254"} {
		if !strings.Contains(files("snmp"), `"`+a+`"`) {
			t.Errorf("%s is not read over SNMP: %s", a, files("snmp"))
		}
	}

	// What the pages switch on is on.
	v, _ := b.a.Infra.Get(blankWS, true)
	var resources []string
	for _, r := range v.Snapshot.Resources {
		resources = append(resources, r.Address)
	}
	sort.Strings(resources)
	if got := strings.Join(resources, " "); got != "192.0.2.1 192.0.2.11 192.0.2.252 192.0.2.253" {
		t.Errorf("CPU and memory of %q", got)
	}
	waitUntil(t, 60*time.Second, "the pair of firewalls is not told apart", func() bool {
		v, _ := b.a.Infra.Get(blankWS, true)
		return v.Snapshot != nil && v.Snapshot.HA.Status == "normal" && v.Snapshot.HA.Active != ""
	})
	if s, err := b.a.iperfSettings(context.Background(), blankWS); err != nil || !s.Enabled || len(s.Servers) != 1 {
		t.Errorf("speed test %+v %v", s, err)
	}
	if v.Snapshot.Wireless.State != "ready" || v.Snapshot.VLANs.State == "unconfigured" || v.Snapshot.RemoteOB.State == "unconfigured" {
		t.Errorf("wireless %s, VLANs %s, tunnels %s", v.Snapshot.Wireless.State, v.Snapshot.VLANs.State, v.Snapshot.RemoteOB.State)
	}

	// Only what the alerts saw up is reported as down.
	seen := b.a.Notify.Stats().Evaluations
	waitUntil(t, 60*time.Second, "the alerts are not evaluated", func() bool { return b.a.Notify.Stats().Evaluations >= seen+2 })
	// The core switch goes down: the group is told.
	prom.down.Store("192.0.2.1")
	waitUntil(t, 60*time.Second, "a device that is down does not reach Feishu", func() bool { return b.sent.with("192.0.2.1") })
}
