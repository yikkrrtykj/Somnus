package app

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/feishubot"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/topology"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/workspace"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

// V2.0-E E3 / E-R03: alert evaluation and Feishu delivery. Shadow mode and
// NotificationsEnabled=false are hard bans: the service gets Refuse{} and no
// HTTP client is created. Otherwise each Workspace's own switch decides,
// which is off until ticked on the page. Restored data brings its switches
// along, so nothing is sent on it until a person says so (resumeSending).
func (a *App) newNotify() {
	a.LAGUp = infra.NewAnswered(filepath.Join(a.Config.DataDir, "lag_up.json"))
	var tr notify.Transport = notify.Refuse{}
	if !a.Config.ShadowMode && a.Config.NotificationsEnabled {
		sender := notify.NewHTTPSender(a.Config.NotifySendTimeout.D())
		sender.App = (&appSender{newAPI: func(lark bool, id, secret string) feishubot.API {
			return feishubot.New(lark, id, secret, a.Config.NotifySendTimeout.D())
		}}).post
		tr = sender
	}
	var watch *notify.InternetWatch
	if !a.Config.ShadowMode && a.Config.NotificationsEnabled {
		watch = notify.NewInternetWatch(a.Config.InternetProbeTargets)
	}
	a.Notify = &notify.Service{
		Internet:              watch,
		Store:                 a.Store,
		Transport:             tr,
		Shadow:                a.Config.ShadowMode,
		NotificationsDisabled: !a.Config.NotificationsEnabled,
		SendTimeout:           a.Config.NotifySendTimeout.D(),
		Scopes:                a.alertScopes,
		Channel:               a.alertChannel,
		Lifecycle:             a.notifyLifecycle,
		Signals:               a.alertSignals,
		Devices:               a.alertDevices,
		BurstHold:             notify.BurstHold,
		SeenPath:              filepath.Join(a.Config.DataDir, seenFileName),
		Audit: func(ctx context.Context, actor, ws, action, object, result string, detail map[string]any) {
			if a.Auth == nil {
				return
			}
			if err := a.Auth.Audit(ctx, actor, ws, action, object, result, detail); err != nil {
				a.Logger.Warn("notification audit failed", "error", err.Error())
			}
		},
	}
}

const seenFileName = "alert_seen.json"

// holdRestored keeps an instance on restored data from sending.
func (a *App) holdRestored(ctx context.Context) error {
	restored, err := a.Store.Restored(ctx)
	if restored {
		a.Notify.Held.Store(true)
		a.Logger.Warn("this data was restored from a backup: Feishu sends nothing until sending is resumed on the Feishu page")
	}
	return err
}

// resumeSending is the person's word that this instance may send.
func (a *App) resumeSending(ctx context.Context) error {
	if err := a.Store.ConfirmRestored(ctx); err != nil {
		return err
	}
	a.Notify.Held.Store(false)
	return nil
}

func (a *App) notifyLifecycle(ctx context.Context, ws string) (notify.LifecycleInfo, error) {
	var info notify.LifecycleInfo
	err := a.Store.Read(ctx, func(tx *sql.Tx) error {
		lc, err := workspace.LoadLifecycleTx(ctx, tx, ws)
		if err != nil {
			return err
		}
		info = notify.LifecycleInfo{State: lc.State, Generation: lc.Generation}
		return nil
	})
	return info, err
}

func (a *App) alertScopes(ctx context.Context) ([]notify.Scope, error) {
	list, err := a.Workspaces.List(ctx, nil)
	if err != nil {
		return nil, err
	}
	out := make([]notify.Scope, 0, len(list))
	for _, ws := range list {
		if ws.Lifecycle == workspace.StateTemplate {
			continue
		}
		out = append(out, notify.Scope{ID: ws.ID, Active: ws.Lifecycle == workspace.StateActive})
	}
	return out, nil
}

// alertChannel resolves the applied notification configuration of ws.
// A Workspace without an applied configuration evaluates the default
// categories with the channel off. Any other read failure is returned so
// the caller skips or retries instead of treating it as "channel off".
func (a *App) alertChannel(ctx context.Context, ws string) (notify.Channel, error) {
	agg, _, err := a.ConfigSvc.ActiveSealed(ctx, ws)
	if err != nil {
		if !apperr.Is(err, apperr.CodeNotFound) {
			return notify.Channel{}, err
		}
		agg = wsconfig.Default()
	}
	a.Syslog.configure(ws, agg.Notifications.Feishu)
	return channelOf(agg, ws, a.sealer())
}

func channelOf(agg wsconfig.Aggregate, ws string, sealer wsconfig.Sealer) (notify.Channel, error) {
	f := agg.Notifications.Feishu
	rules := notify.Rules{Sustain: notify.DefaultSustain, Recover: notify.DefaultRecover, Withdraw: notify.DefaultWithdraw,
		Classes: notify.DefaultClasses(), Enabled: map[string]bool{}}
	// The Workspace's sustain / recover override the reachability alerts
	// (Ping and controller); bandwidth, WAN data and resources keep V1's
	// own windows. An AP always waits its half minute and the controller its
	// two: a new channel, or a restart for an update, is no outage.
	for _, c := range notify.PingClasses {
		cr := rules.Classes[c]
		if f.SustainSeconds > 0 && c != notify.ClassAP && c != notify.ClassAPController {
			cr.Sustain, cr.Proven = time.Duration(f.SustainSeconds)*time.Second, false
		}
		if f.RecoverSeconds > 0 {
			cr.Recover = time.Duration(f.RecoverSeconds) * time.Second
		}
		rules.Classes[c] = cr
	}
	for _, c := range notify.EffectiveCategories(f.Categories, f.KnownCategories) {
		rules.Enabled[c] = true
	}
	ch := notify.Channel{Mentions: f.Mentions, Language: f.Language, EventName: agg.Basics.EventName, Timezone: agg.Basics.Timezone, Rules: rules}
	if !f.Enabled || len(wsconfig.ValidateNotification(f)) > 0 {
		return ch, nil
	}
	if len(f.Webhook) == 0 {
		// Without a webhook the app that answers the commands posts the
		// alerts too (V1 needed one app only).
		b := agg.Notifications.FeishuBot
		if b == nil || !b.Enabled || len(wsconfig.ValidateFeishuBot(b)) > 0 {
			return ch, nil
		}
		secret, ok, err := wsconfig.OpenField(sealer, ws, wsconfig.PathFeishuBotSecret, b.AppSecret)
		if err != nil || !ok {
			return ch, nil
		}
		ch.Enabled, ch.Endpoint = true, notify.AppEndpoint(notify.App{Lark: b.Lark, ID: b.AppID, Secret: secret, Chat: b.Chat})
		return ch, nil
	}
	hook, ok, err := wsconfig.OpenField(sealer, ws, wsconfig.PathFeishuWebhook, f.Webhook)
	if err != nil || !ok {
		// An unreadable secret disables delivery (recorded as suppressed),
		// never evaluation.
		return ch, nil
	}
	ep, err := notify.ParseWebhook(hook)
	if err != nil {
		return ch, nil
	}
	sign, _, err := wsconfig.OpenField(sealer, ws, wsconfig.PathFeishuSign, f.SignSecret)
	if err != nil {
		return ch, nil
	}
	ch.Enabled, ch.Endpoint, ch.SignSecret = true, ep, sign
	return ch, nil
}

// alertSignals maps the current Ping, Topology and Infra views of ws to
// signals. Each category has its own source: AP ICMP targets (ap_icmp), the
// controller scrape (ap_controller), every other Ping group but the players
// (infra), the WAN lines (isp_bandwidth, wan_data) and the device resources
// (device_resource). A result past its valid_until, out of scope or not up/down is unknown.
func (a *App) alertSignals(ws string, now time.Time) []notify.Signal {
	var out []notify.Signal
	if a.Ping != nil {
		if v, ok := a.Ping.Get(ws); ok {
			sigs := pingSignals(v, now)
			lost, macs, happened := lostSince(v), a.apMACs(ws), a.apHappened(ws, now)
			for i, s := range sigs {
				if mac := macs[s.Detail[notify.DetailAddress]]; mac != "" && s.Class == notify.ClassAP {
					sigs[i].Detail = withDetail(s.Detail, notify.DetailMAC, mac)
					sigs[i].Happened = happened[mac]
				}
				if s.Category == notify.CategoryAPICMP && s.Status == notify.StatusProblem && a.apAlive(ws, s.Detail[notify.DetailAddress], lost[s.Key], now) {
					sigs[i].Status = notify.StatusOK
				}
			}
			if a.Topology != nil {
				if pub, ok := a.Topology.Get(ws); ok {
					suppressDownstream(sigs, pub)
					out = append(out, a.networkLAGs(ws, pub, sigs, now.Before(pub.StructureValidUntil()))...)
				}
			}
			out = append(out, sigs...)
		}
	}
	if a.Infra != nil {
		if v, ok := a.Infra.Get(ws, true); ok && v.Snapshot != nil {
			if v.Snapshot.Wireless.State != "unconfigured" {
				st := notify.StatusUnknown
				switch {
				case v.Freshness != "fresh":
				case v.Snapshot.Wireless.Controller.Scrape == "up":
					st = notify.StatusOK
				case v.Snapshot.Wireless.Controller.Scrape == "down":
					st = notify.StatusProblem
				}
				out = append(out, notify.Signal{Key: "ap_controller", Category: notify.CategoryAPController, Class: notify.ClassAPController,
					Subject: a.controllerName(ws), Status: st, Detail: map[string]string{"scrape": v.Snapshot.Wireless.Controller.Scrape}})
			}
			lines := map[string]string{}
			for _, s := range out {
				if s.Class == notify.ClassISP {
					lines[s.Subject], lines[s.Detail[notify.DetailAddress]] = s.Key, s.Key
				}
			}
			out = append(out, linePortSignals(v, lines)...)
			out = append(out, infraSignals(v, lines)...)
		}
	}
	if a.Ports != nil {
		out = append(out, a.Ports.signals(ws, now)...)
	}
	out = blameMonitor(append(out, a.selfSignals(ws, now)...))
	out = append(out, a.dhcpSignals(ws, now)...)
	return append(out, a.syslogSignals(ws, now)...)
}

// blameMonitor takes back that the traffic data of the lines is missing while
// nothing at all is read any more: the one card about the monitor says it, and
// the firewall is not to blame. sigs is updated in place.
func blameMonitor(sigs []notify.Signal) []notify.Signal {
	if !slices.ContainsFunc(sigs, func(s notify.Signal) bool {
		return s.Class == notify.ClassMonitorData && s.Status == notify.StatusProblem && s.Detail[notify.DetailStopped] != notify.StoppedProbe
	}) {
		return sigs
	}
	for i, s := range sigs {
		if s.Class == notify.ClassWANData && s.Status == notify.StatusProblem {
			sigs[i].Status = notify.StatusUnknown
		}
	}
	return sigs
}

func pingSignals(v *ping.View, now time.Time) []notify.Signal {
	viewValid := validAt(v.ValidUntil, now)
	out := make([]notify.Signal, 0, len(v.Targets))
	for _, r := range v.Targets {
		// A device added on the Ping page is watched, not alerted on (V1
		// kept custom Ping out of the device alerts). Players show on the
		// event screen only, and many a firewall does not answer on its
		// outside address.
		if r.Origin == ping.OriginCustom || r.Group == ping.GroupPlayer || r.Group == ping.GroupWAN {
			continue
		}
		cat, class := notify.CategoryInfra, notify.ClassDevice
		switch r.Group {
		case ping.GroupAP:
			cat, class = notify.CategoryAPICMP, notify.ClassAP
		case ping.GroupISP:
			class = notify.ClassISP
		}
		st := notify.StatusUnknown
		switch targetPingState(viewValid, r, now) {
		case pingDownNow:
			st = notify.StatusProblem
		case pingUpNow:
			st = notify.StatusOK
		}
		detail := map[string]string{"group": r.Group, notify.DetailAddress: r.Address}
		if r.Reason != "" {
			detail["reason"] = r.Reason
		}
		// The screens wait until a target is silent; an alert has a wait of
		// its own and counts from the first lost probe.
		if st == notify.StatusOK && r.Lost {
			st, detail["reason"] = notify.StatusProblem, "newest_probe_failed"
		}
		if r.DeviceID != "" {
			detail[notify.DetailDeviceID] = r.DeviceID
		}
		// The Ping key is the target identity (job|address, or custom
		// id + generation): a new address is a new alert, never a
		// continuation of another target's episode.
		key := cat + ":" + r.Key
		out = append(out, notify.Signal{Key: key, Category: cat, Class: class, Subject: r.Name, Status: st, Detail: detail,
			Proven: st == notify.StatusProblem && r.ConsecutiveFailures >= notify.ProvenLosses})
		if class == notify.ClassISP {
			out = append(out, lineQuality(v, r, key, st))
		}
	}
	return out
}

// lineSilent without an answer is an outage, no longer a bad line.
const lineSilent = 10 * time.Second

// lineQuality judges an Internet line that answers by the limits of the
// "loss and latency" page, over the last minute. The figures on the screens
// cover ten seconds: they move with every ping. On a bad line the newest ping
// is often a lost one, so a few of those in a row do not count as an outage.
func lineQuality(v *ping.View, r ping.Result, line string, reach notify.Status) notify.Signal {
	detail := map[string]string{notify.DetailAddress: r.Address}
	st := notify.StatusUnknown
	silent := time.Duration(float64(r.ConsecutiveFailures) * r.IntervalSeconds * float64(time.Second))
	if reach != notify.StatusUnknown && silent < lineSilent && r.LossMinute != nil {
		loss, rtt := *r.LossMinute*100, 0.0
		detail[notify.DetailLoss] = strconv.FormatFloat(loss, 'f', 1, 64)
		// Many lost pings leave too few answers for the latency of the minute.
		if r.RTTMedianMs != nil {
			rtt = *r.RTTMedianMs
			detail[notify.DetailLatency] = strconv.FormatFloat(rtt, 'f', 1, 64)
		}
		switch {
		case loss >= v.LossPct || rtt >= v.RTTMs:
			st = notify.StatusProblem
			var over []string
			if loss >= v.LossPct {
				over = append(over, notify.DetailLoss)
			}
			if rtt >= v.RTTMs {
				over = append(over, notify.DetailLatency)
			}
			detail[notify.DetailOver] = strings.Join(over, ",")
			detail[notify.DetailThreshold] = strconv.FormatFloat(v.LossPct, 'f', -1, 64) + "% / " + strconv.FormatFloat(v.RTTMs, 'f', -1, 64) + " ms"
		case loss < v.LossPct/2 && rtt < v.RTTMs*0.9 && r.RTTMedianMs != nil:
			st = notify.StatusOK
		default:
			st = notify.StatusHold
		}
	}
	return notify.Signal{Key: notify.CategoryISPBandwidth + ":quality:" + r.Key, Category: notify.CategoryISPBandwidth, Class: notify.ClassISPQuality,
		Subject: r.Name, Status: st, Detail: detail, Line: line}
}

// linePortSignals are the outages of the lines no gateway tells of (PPPoE,
// one whose gateway never answered a ping): their interface went down. Once
// the gateway answers, only the recovery is taken from the interface. lines
// (by name and gateway) then lead to these signals.
func linePortSignals(v infra.View, lines map[string]string) []notify.Signal {
	if slices.Contains(v.ExpiredDomains, "wan") {
		return nil
	}
	tells := map[string]bool{}
	for _, g := range v.Snapshot.Gateways {
		if g.Kind == "isp_gateway" && g.Reason != infra.ReasonNeverAnswered {
			tells[g.Address] = true
		}
	}
	var out []notify.Signal
	for _, l := range v.Snapshot.WAN.Lines {
		if !l.Counted() {
			continue
		}
		key, name := notify.CategoryInfra+":isp_port:"+l.ID, cmp.Or(l.Name, l.ID)
		silent := l.Gateway == "" || !tells[l.Gateway]
		if silent {
			lines[name] = key
			if l.Gateway != "" {
				lines[l.Gateway] = key
			}
		}
		st := notify.StatusUnknown
		switch {
		case l.Port == "up":
			st = notify.StatusOK
		case l.Port == infra.Down && silent:
			st = notify.StatusProblem
		}
		detail := map[string]string{"group": ping.GroupISP}
		if l.WANIP != "" {
			detail[notify.DetailAddress] = l.WANIP
		}
		out = append(out, notify.Signal{Key: key, Category: notify.CategoryInfra, Class: notify.ClassISP,
			Subject: name, Status: st, Detail: detail})
	}
	return out
}

// controllerName is the address of the AP controller, as the cards show it.
func (a *App) controllerName(ws string) string {
	if a.UniFi != nil {
		if r, ok := a.UniFi.Get(ws); ok && r.Controller != "" {
			return r.Controller
		}
	}
	return "UniFi"
}

// apMACs are the MACs of the APs that are pinged, by address.
func (a *App) apMACs(ws string) map[string]string {
	if a.Infra == nil {
		return nil
	}
	v, ok := a.Infra.Get(ws, true)
	if !ok {
		return nil
	}
	out := map[string]string{}
	for _, p := range v.Snapshot.PublishedAPs() {
		if !strings.HasPrefix(p.MAC, "recovered:") {
			out[p.IP] = p.MAC
		}
	}
	return out
}

// lostSince is when each AP that is down now lost its first ping, by alert
// key.
func lostSince(v *ping.View) map[string]time.Time {
	out := map[string]time.Time{}
	for _, r := range v.Targets {
		if r.Group != ping.GroupAP || r.ConsecutiveFailures == 0 || r.SampleAt == nil {
			continue
		}
		if at, err := timefmt.Parse(*r.SampleAt); err == nil {
			out[notify.CategoryAPICMP+":"+r.Key] = at.Add(-time.Duration(float64(r.ConsecutiveFailures-1) * r.IntervalSeconds * float64(time.Second)))
		}
	}
	return out
}

// suppressDownstream is V1's root cause suppression
// (alertmanager-feishu-bridge: BFS from the core over the LLDP links): a
// down device or AP whose path to the core crosses another down device is
// suppressed (no card while the upstream is down), and the topmost down
// device's card counts the devices folded under it. A device that answers
// proves its path works, so nothing below it is blamed on a device above.
// Followed are the valid links and, for a down device, the ones it had
// when it was last heard of (topology.Fold): its evidence expires minutes
// into the outage. An AP that is no inventory device hangs under the
// switch it was last learned on. Without a core device nothing is
// suppressed. sigs is updated in place (Detail maps are replaced, never
// mutated).
func suppressDownstream(sigs []notify.Signal, pub *topology.Published) {
	byDevice := map[string][]int{}
	for i, s := range sigs {
		id := s.Detail["device_id"]
		if id == "" && s.Class == notify.ClassAP && pub.Fold.Switch[s.Detail[notify.DetailAddress]] != "" {
			id = apNode + s.Detail[notify.DetailAddress]
		}
		if id != "" && (s.Class == notify.ClassDevice || s.Class == notify.ClassAP) {
			byDevice[id] = append(byDevice[id], i)
		}
	}
	if len(byDevice) == 0 {
		return
	}
	// A device is down when it has a down target and no up one.
	down, up := map[string]bool{}, map[string]bool{}
	for id, idx := range byDevice {
		hasDown, hasUp := false, false
		for _, i := range idx {
			switch sigs[i].Status {
			case notify.StatusOK:
				hasUp = true
			case notify.StatusProblem:
				hasDown = true
			}
		}
		down[id], up[id] = hasDown && !hasUp, hasUp
	}
	adj := map[string][]string{}
	join := func(a, b string) {
		adj[a] = append(adj[a], b)
		adj[b] = append(adj[b], a)
	}
	for _, e := range pub.Edges {
		if e.Validity != topology.EvidenceValid || e.A.Device == "" || e.B.Device == "" || e.A.Device == e.B.Device {
			continue
		}
		join(e.A.Device, e.B.Device)
	}
	for _, l := range pub.Fold.Links {
		if (down[l.A] || down[l.B]) && (l.LastA || !down[l.A]) && (l.LastB || !down[l.B]) {
			join(l.A, l.B)
		}
	}
	for addr, sw := range pub.Fold.Switch {
		if len(byDevice[apNode+addr]) > 0 {
			join(apNode+addr, sw)
		}
	}
	var queue []string
	parent := map[string]string{}
	for _, n := range pub.Nodes {
		if n.Role == "core" {
			queue = append(queue, n.ID)
			parent[n.ID] = ""
		}
	}
	sort.Strings(queue)
	for k := range adj {
		sort.Strings(adj[k])
	}
	// root[id]: the topmost down device on the path from the core to id
	// (id itself when no device above it is down).
	root := map[string]string{}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		above := root[parent[cur]]
		if p := parent[cur]; p != "" && down[p] && above == "" {
			above = p
		}
		if above != "" && !up[cur] {
			root[cur] = above
		}
		for _, nb := range adj[cur] {
			if _, seen := parent[nb]; seen {
				continue
			}
			parent[nb] = cur
			queue = append(queue, nb)
		}
	}
	count := map[string]int{}
	for id, idx := range byDevice {
		r := root[id]
		if r == "" || !down[id] {
			continue
		}
		count[r]++
		for _, i := range idx {
			if sigs[i].Status == notify.StatusProblem {
				sigs[i].Suppressed = true
				sigs[i].Detail = withDetail(sigs[i].Detail, "suppressed_by", r)
			}
		}
	}
	for id, n := range count {
		for _, i := range byDevice[id] {
			if sigs[i].Status == notify.StatusProblem && !sigs[i].Suppressed {
				sigs[i].Detail = withDetail(sigs[i].Detail, notify.DetailDownstream, strconv.Itoa(n))
			}
		}
	}
}

// apNode prefixes the graph id of an AP known only by its address.
const apNode = "ap-address:"

func withDetail(d map[string]string, k, v string) map[string]string {
	out := make(map[string]string, len(d)+1)
	for kk, vv := range d {
		out[kk] = vv
	}
	out[k] = v
	return out
}

// V1 thresholds (feishu_bridge/isp_bandwidth.py, device_resources.py).
const (
	ispBandwidthAlert = 0.90 // ISP_ALERT_UTILIZATION_PERCENT
	ispBandwidthMax   = 5.0  // samples at or above 5x the capacity are bogus
	cpuAlert          = 70.0 // DEVICE_CPU_ALERT_PERCENT
	cpuRecover        = 60.0 // DEVICE_CPU_RECOVER_PERCENT
	memAlert          = 80.0 // DEVICE_MEMORY_ALERT_PERCENT
	memRecover        = 70.0 // DEVICE_MEMORY_RECOVER_PERCENT
)

// infraSignals maps the Infra snapshot to the WAN and resource alerts. A
// domain whose data expired yields unknown signals (never a recovery,
// never an alert). lines are the Ping alert keys of the lines by
// gateway address and by name.
func infraSignals(v infra.View, lines map[string]string) []notify.Signal {
	expired := map[string]bool{}
	for _, d := range v.ExpiredDomains {
		expired[d] = true
	}
	var out []notify.Signal
	for _, l := range v.Snapshot.WAN.Lines {
		if !l.Counted() {
			continue
		}
		name := l.Name
		if name == "" {
			name = l.ID
		}
		// WAN data (V1 ISP_DATA_MISSING_ALERT): the line's counters stopped
		// arriving. Lines without an identity or binding are not missing
		// data but unconfigured, so they stay unknown.
		dst := notify.StatusUnknown
		switch {
		case expired["wan"]:
		case l.Quality == "ok" || l.Quality == "ok_inventory_stale":
			dst = notify.StatusOK
		case l.Quality == "stale" || l.Quality == "source_error" || l.Quality == "unknown":
			dst = notify.StatusProblem
		}
		out = append(out, notify.Signal{Key: notify.CategoryWANData + ":" + l.ID, Category: notify.CategoryWANData, Class: notify.ClassWANData,
			Subject: name, Status: dst, Detail: map[string]string{"quality": l.Quality}})
		line := lines[l.Gateway]
		if line == "" {
			line = lines[name]
		}
		in, sent := l.MeanUtilization()
		for _, dir := range []struct {
			name string
			u    *float64
			bps  *float64
		}{{"in", in, l.In.MeanBPS}, {"out", sent, l.Out.MeanBPS}} {
			st := notify.StatusUnknown
			detail := map[string]string{notify.DetailDirection: dir.name, notify.DetailThreshold: "90"}
			if !expired["wan"] && dir.u != nil && *dir.u >= 0 && *dir.u < ispBandwidthMax {
				detail[notify.DetailValue] = strconv.FormatFloat(*dir.u*100, 'f', 1, 64)
				if dir.bps != nil {
					detail[notify.DetailRate] = rateText(*dir.bps)
				}
				st = notify.StatusOK
				if *dir.u >= ispBandwidthAlert {
					st = notify.StatusProblem
				}
			}
			out = append(out, notify.Signal{Key: notify.CategoryISPBandwidth + ":" + l.ID + ":" + dir.name, Category: notify.CategoryISPBandwidth,
				Class: notify.ClassISPBandwidth, Subject: name, Status: st, Detail: detail, Line: line})
		}
	}
	for _, r := range v.Snapshot.Resources {
		if r.Unit {
			continue
		}
		id := r.DeviceID
		if id == "" {
			id = r.ID
		}
		name := r.Name
		if name == "" {
			name = r.Address
		}
		mk := func(class string, val infra.Value, scale, alert, recover float64, threshold string) {
			st := notify.StatusUnknown
			detail := map[string]string{notify.DetailAddress: r.Address, notify.DetailThreshold: threshold}
			if !expired["resource"] && val.State == "ok" && val.Value != nil {
				pct := *val.Value * scale
				detail[notify.DetailValue] = strconv.FormatFloat(pct, 'f', 1, 64)
				switch {
				case pct >= alert:
					st = notify.StatusProblem
				case pct <= recover:
					st = notify.StatusOK
				default:
					st = notify.StatusHold
				}
			}
			out = append(out, notify.Signal{Key: notify.CategoryResource + ":" + class + ":" + id, Category: notify.CategoryResource,
				Class: class, Subject: name, Status: st, Detail: detail})
		}
		mk(notify.ClassCPU, r.CPUPercent, 1, cpuAlert, cpuRecover, "70")
		mk(notify.ClassMemory, r.MemoryUsedFraction, 100, memAlert, memRecover, "80")
	}
	return out
}

// rateText is V1's format_bps.
func rateText(bps float64) string {
	units := []string{"bps", "Kbps", "Mbps", "Gbps", "Tbps"}
	i := 0
	for ; bps >= 1000 && i < len(units)-1; i++ {
		bps /= 1000
	}
	digits := 0
	if i >= 2 {
		digits = 1
	}
	return strconv.FormatFloat(bps, 'f', digits, 64) + " " + units[i]
}

func validAt(s string, now time.Time) bool {
	t, err := timefmt.Parse(s)
	return err == nil && now.Before(t)
}

// runNotify recovers stale in-flight deliveries left by prior process runs,
// then runs the evaluator until ctx ends.
func (a *App) runNotify(ctx context.Context) {
	if n, err := a.Notify.RecoverInFlight(ctx, time.Now()); err != nil && !errors.Is(err, context.Canceled) {
		a.Logger.Warn("notify in-flight recovery failed", "error", err.Error())
	} else if n > 0 {
		a.Logger.Warn("recovered interrupted notification deliveries", "count", n)
	}
	if w := a.Notify.Internet; w != nil {
		done := make(chan struct{})
		go func() { defer close(done); w.Run(ctx) }()
		defer func() { <-done }()
	}
	a.Notify.Run(ctx, a.Config.NotifyInterval.D(), func(err error) {
		if !errors.Is(err, context.Canceled) {
			a.Logger.Warn("alert evaluation failed", "error", err.Error())
		}
	})
}
