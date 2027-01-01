package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Webhook hosts. The request host is always one of these constants: the
// stored secret only selects the host and carries the bot token, so a
// configured value can never point the server at another address (SSRF).
var webhookHosts = map[string]bool{"open.feishu.cn": true, "open.larksuite.com": true}

const webhookPath = "/open-apis/bot/v2/hook/"

var tokenPattern = regexp.MustCompile(`^[A-Za-z0-9-]{8,128}$`)

// Endpoint is where the cards go: a validated Feishu custom bot webhook, or
// the group of the Workspace's own Feishu app.
type Endpoint struct {
	host, token string
	app         *App
	// id names the delivery, so that Feishu posts a card that is sent again
	// once only (the app; a custom bot has nothing like it).
	id string
}

// once reports whether Feishu itself drops a card it already posted.
func (e Endpoint) once() bool { return e.app != nil }

// App is a Feishu app (the one that answers the group commands) and the
// group it posts to, by name or oc_ id.
type App struct {
	Lark             bool
	ID, Secret, Chat string
}

// AppEndpoint posts as the app instead of a custom bot.
func AppEndpoint(a App) Endpoint { return Endpoint{app: &a} }

// TargetFingerprint returns a non-reversible SHA-256 hex digest binding a
// delivery to its Workspace and webhook destination without exposing the token.
func TargetFingerprint(ws string, ep Endpoint) string {
	if ep.app != nil {
		sum := sha256.Sum256([]byte(fmt.Sprintf("feishu-app-target/1|%s|%t|%s|%s", ws, ep.app.Lark, ep.app.ID, ep.app.Chat)))
		return hex.EncodeToString(sum[:])
	}
	if ep.host == "" || ep.token == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("feishu-target/1|" + ws + "|" + ep.host + "|" + ep.token))
	return hex.EncodeToString(sum[:])
}

// Error codes (never carry a URL, token or response body).
const (
	ErrWebhookInvalid = "webhook_invalid"
	ErrWebhookHost    = "webhook_host_not_allowed"
	ErrSignInvalid    = "sign_secret_invalid"
)

// ParseWebhook accepts a bare bot token or the full https URL of an allowed
// host.
func ParseWebhook(s string) (Endpoint, error) {
	s = strings.TrimSpace(s)
	if tokenPattern.MatchString(s) {
		return Endpoint{host: "open.feishu.cn", token: s}, nil
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Port() != "" {
		return Endpoint{}, errors.New(ErrWebhookInvalid)
	}
	if !webhookHosts[strings.ToLower(u.Hostname())] {
		return Endpoint{}, errors.New(ErrWebhookHost)
	}
	if !strings.HasPrefix(u.Path, webhookPath) {
		return Endpoint{}, errors.New(ErrWebhookInvalid)
	}
	tok := strings.TrimPrefix(u.Path, webhookPath)
	if !tokenPattern.MatchString(tok) {
		return Endpoint{}, errors.New(ErrWebhookInvalid)
	}
	return Endpoint{host: strings.ToLower(u.Hostname()), token: tok}, nil
}

// ValidateSignSecret checks a signing secret's form.
func ValidateSignSecret(s string) error {
	if len(s) < 8 || len(s) > 128 || strings.ContainsAny(s, " \t\r\n") {
		return errors.New(ErrSignInvalid)
	}
	return nil
}

// Host is the allowed host the endpoint posts to.
func (e Endpoint) Host() string { return e.host }

func (e Endpoint) url() string { return "https://" + e.host + webhookPath + e.token }

// Sign is the Feishu custom bot signature: base64(HMAC-SHA256(key =
// timestamp + "\n" + secret, message = "")).
func Sign(secret string, ts int64) string {
	mac := hmac.New(sha256.New, []byte(strconv.FormatInt(ts, 10)+"\n"+secret))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// Message is one notification, language-neutral facts plus the language.
type Message struct {
	Kind      string // firing, resolved, test, internet, arrival, missed
	Workspace string
	EventName string
	Category  string
	Subject   string
	Since     time.Time
	At        time.Time
	Detail    map[string]string
	Mentions  []string
	Language  string // zh-CN (default) or en-US
	// Timezone is the IANA zone of the card's times (empty: DefaultTimezone).
	Timezone string
	// Burst makes this a summary card of several alerts (burst.go).
	Burst *Burst `json:",omitempty"`
	// Internet is the content of a KindInternet card.
	Internet *InternetReport `json:",omitempty"`
	// Arrival is the content of a KindArrival card.
	Arrival *Arrival `json:",omitempty"`
	// Missed is the content of a KindMissed card.
	Missed *Missed `json:",omitempty"`
	// Still: a drop of a row that was already told is not over (flap.go).
	Still bool `json:",omitempty"`
	// key is the alert key (for the mutes; not part of the card).
	key string
}

// Detail keys the card renders (any other key is kept in the stored event
// only).
const (
	DetailClass      = "class"
	DetailAddress    = "address"
	DetailDeviceID   = "device_id"
	DetailMAC        = "mac"        // of an AP, which keeps it when its address changes
	DetailDownstream = "downstream" // devices folded under this root cause
	DetailValue      = "value"      // current percentage, e.g. "93.5"
	DetailRate       = "rate"       // current rate with its unit, e.g. "93.5 Mbps" (ISP bandwidth)
	DetailThreshold  = "threshold"  // alert threshold percentage, e.g. "90"
	DetailDirection  = "direction"  // in / out (ISP bandwidth, port traffic)
	DetailPortID     = "port_id"
	DetailPort       = "port"        // port name
	DetailPortDesc   = "description" // its description on the switch
	// Why an AP was away, once it is back (Happening), and the mark of an
	// outage that ended before it was told.
	DetailCause     = "cause"
	DetailCauseText = "cause_text"
	DetailBrief     = "brief"
)

// classCard is the card wording of one class.
type classCard struct {
	firing, resolved string // header titles
	icon, label      string // subject line
	warn             bool   // orange header (threshold alerts) instead of red
	down             bool   // reachability: DOWN / UP status, outage time
	rate             bool   // the bandwidth card: orange, the rate itself, no limit
	metric           string // label of the current value line
	unit             string // of the value and the threshold (default %)
	note             string // last line of a firing card
}

var classCards = map[string]map[string]classCard{
	"zh-CN": {
		ClassDevice: {firing: "🔴 设备离线告警", resolved: "🟢 设备上线恢复", icon: "🖥", label: "设备", down: true},
		ClassISP:    {firing: "🔴 外网 ISP 告警", resolved: "🟢 外网 ISP 恢复", icon: "🌐", label: "ISP", down: true},
		ClassAP:     {firing: "🔴 AP 掉线告警", resolved: "🟢 AP 上线恢复", icon: "📶", label: "AP", down: true},
		ClassAPController: {firing: "🔴 AP 控制器连接失败", resolved: "🟢 AP 控制器连接恢复", icon: "📡", label: "控制器", down: true,
			note: "ℹ️ 不影响 AP 工作，AP 掉线另行告警。"},
		ClassISPBandwidth: {firing: "🟠 外网 ISP 带宽超限", resolved: "🟢 外网 ISP 带宽恢复", icon: "🌐", label: "ISP", rate: true},
		ClassWANData: {firing: "🔴 外网流量采集中断", resolved: "🟢 外网流量采集恢复", icon: "🌐", label: "ISP",
			note: "💡 请检查防火墙 SNMP 连接，以及基础配置中的“WAN 口识别关键词”是否匹配当前接口。"},
		ClassCPU: {firing: "🟠 交换机 CPU 高占用", resolved: "🟢 交换机 CPU 恢复", icon: "🖥", label: "设备", warn: true, metric: "当前 CPU",
			note: "ℹ️ CPU 使用率采用设备的 5 分钟平均值。"},
		ClassMemory: {firing: "🟠 交换机内存高占用", resolved: "🟢 交换机内存恢复", icon: "🖥", label: "设备", warn: true, metric: "当前内存"},
		ClassDHCPPool: {firing: "🟠 DHCP 地址快用完", resolved: "🟢 DHCP 地址池恢复", icon: "🔢", label: "地址池", warn: true, metric: "已使用",
			note: "💡 用完后，新接入的设备连得上但没有网。可以清理不用的租约、缩短租期或扩大地址池。"},
		ClassPortTraffic: {firing: "🟠 接口流量超限", resolved: "🟢 接口流量恢复", icon: "🔌", label: "接口", warn: true, metric: "当前", unit: " Mbps"},
	},
	"en-US": {
		ClassDevice: {firing: "🔴 Device offline", resolved: "🟢 Device back online", icon: "🖥", label: "Device", down: true},
		ClassISP:    {firing: "🔴 ISP down", resolved: "🟢 ISP recovered", icon: "🌐", label: "ISP", down: true},
		ClassAP:     {firing: "🔴 AP offline", resolved: "🟢 AP back online", icon: "📶", label: "AP", down: true},
		ClassAPController: {firing: "🔴 AP controller unreachable", resolved: "🟢 AP controller recovered", icon: "📡", label: "Controller", down: true,
			note: "ℹ️ The APs keep working. An AP that goes offline has its own alert."},
		ClassISPBandwidth: {firing: "🟠 ISP bandwidth over limit", resolved: "🟢 ISP bandwidth recovered", icon: "🌐", label: "ISP", rate: true},
		ClassWANData: {firing: "🔴 WAN traffic data missing", resolved: "🟢 WAN traffic data recovered", icon: "🌐", label: "ISP",
			note: "💡 Check the firewall SNMP connection and whether the WAN interface keywords in Basics match the current interface."},
		ClassCPU: {firing: "🟠 Switch CPU high", resolved: "🟢 Switch CPU recovered", icon: "🖥", label: "Device", warn: true, metric: "Current CPU",
			note: "ℹ️ CPU is the device's 5-minute average."},
		ClassMemory: {firing: "🟠 Switch memory high", resolved: "🟢 Switch memory recovered", icon: "🖥", label: "Device", warn: true, metric: "Current memory"},
		ClassDHCPPool: {firing: "🟠 DHCP pool nearly full", resolved: "🟢 DHCP pool recovered", icon: "🔢", label: "Pool", warn: true, metric: "Used",
			note: "💡 Once it is full, new devices connect but have no network. Clear unused leases, shorten the lease time or enlarge the pool."},
		ClassPortTraffic: {firing: "🟠 Port traffic over limit", resolved: "🟢 Port traffic recovered", icon: "🔌", label: "Port", warn: true, metric: "Current", unit: " Mbps"},
	},
}

var cardText = map[string]map[string]string{
	"zh-CN": {
		"colon": "：", "test": "【测试通知】", "test_body": "这是一条测试通知，用于确认飞书通道可用。", "workspace": "Workspace", "event": "赛事",
		"status": "状态", "down": "DOWN", "up": "UP", "over": "超过阈值", "full": "带宽超限", "current": "当前", "for": "持续时间", "missing": "数据中断", "recovered": "已恢复",
		"outage": "断线时间", "took": "恢复耗时", "lasted": "持续", "since": "开始时间", "at": "时间", "threshold": "告警阈值",
		"direction": "方向", "in": "下载", "out": "上传", "rx": "接收", "tx": "发送", "description": "描述",
		"downstream": "📉 下游 %s 台设备同时不可达（疑似受其影响，已折叠）",
		"sec":        "%d 秒", "min": "%d 分 %d 秒", "hour": "%d 小时 %d 分",
		"category": "类别", "subject": "对象",
		CategoryInfra: "基础设施", CategoryAPICMP: "AP ICMP", CategoryAPController: "AP 控制器",
		CategoryISPBandwidth: "ISP 带宽和质量", CategoryWANData: "监控和流量数据", CategoryResource: "设备资源", CategoryNetwork: "网络事件", CategoryPortTraffic: "接口流量",
		"firing": "【告警】", "resolved": "【恢复】",
		"burst_firing": "🔴 %d 个目标同时离线", "burst_resolved": "🟢 %d 个目标恢复", "burst_sep": "、", "burst_more": " 等",
		"burst_note":  "💡 多台同时断开，建议先检查它们共同的上级交换机、供电和主干线路。",
		"burst_still": "🔴 %d 个目标仍未恢复", "burst_stable": "🟢 %d 个目标恢复稳定", "burst_flaps": "🔁 反复掉线：%d 个",
		"flap_note": "ℹ️ 稳定 5 分钟后再发恢复，期间掉线不再逐条发送；2 分钟未恢复再提醒一次。", "still_note": "ℹ️ 恢复并稳定 5 分钟后再发恢复。",
		"net_title": "🌐 外网已恢复", "net_from": "断开", "net_to": "恢复", "net_took": "断网时长",
		"net_still": "断网期间出问题，现在还没恢复", "net_back": "断网期间已恢复", "net_passed": "ℹ️ 断网期间另有 %d 条告警已自行恢复",
		"missed_title": "🔴 %d 条告警未恢复", "missed_since": "最早开始", "missed_more": "另有 %d 条，见告警页",
		"missed_note": "ℹ️ 飞书发送失败期间出现，现已恢复发送；期间已恢复的告警见告警页。",
		"net_clear":   "✅ 现在没有断网期间遗留的告警", "list_sep": "、", "list_more": " 等 %d 个",
		"arrival": "🔵 新设备上线", "arrival_n": "🔵 新设备上线 %d 台", "arrival_device": "设备", "arrival_model": "型号", "arrival_more": "另外还有 %d 台",
		"why": "原因", "ap_channel": "换信道", "ap_restarted": "AP 重启", "ap_upgraded": "固件升级",
		"renamed": "🟡 设备改名", "renamed_n": "🟡 设备改名 %d 台", "renamed_name": "名称",
	},
	"en-US": {
		"colon": ": ", "test": "[TEST] ", "test_body": "Test notification: the Feishu channel works.", "workspace": "Workspace", "event": "Event",
		"status": "Status", "down": "DOWN", "up": "UP", "over": "over threshold", "full": "over limit", "current": "Current", "for": "Lasting", "missing": "no data", "recovered": "recovered",
		"outage": "Down for", "took": "Recovered after", "lasted": "Lasted", "since": "Since", "at": "Time", "threshold": "Threshold",
		"direction": "Direction", "in": "download", "out": "upload", "rx": "RX", "tx": "TX", "description": "Description",
		"downstream": "📉 %s downstream devices unreachable at the same time (likely caused by this, folded)",
		"sec":        "%ds", "min": "%dm %ds", "hour": "%dh %dm",
		"category": "Category", "subject": "Subject",
		CategoryInfra: "Infrastructure", CategoryAPICMP: "AP ICMP", CategoryAPController: "AP controller",
		CategoryISPBandwidth: "ISP bandwidth and quality", CategoryWANData: "Monitor and traffic data", CategoryResource: "Device resources", CategoryNetwork: "Network events", CategoryPortTraffic: "Port traffic",
		"firing": "[ALERT] ", "resolved": "[RECOVERED] ",
		"burst_firing": "🔴 %d targets offline together", "burst_resolved": "🟢 %d targets back", "burst_sep": ", ", "burst_more": " and more",
		"burst_note":  "💡 Several failed together: check their common upstream switch, power and trunk first.",
		"burst_still": "🔴 %d targets still down", "burst_stable": "🟢 %d targets stable again", "burst_flaps": "🔁 Keep dropping: %d",
		"flap_note": "ℹ️ The next card comes once it has held for 5 minutes. Drops until then are not sent one by one; one that lasts 2 minutes is.", "still_note": "ℹ️ The next card comes once it is back and has held for 5 minutes.",
		"net_title": "🌐 Internet is back", "net_from": "Lost", "net_to": "Back", "net_took": "Down for",
		"net_still": "Went down meanwhile and still down", "net_back": "Recovered meanwhile", "net_passed": "ℹ️ %d more alerts came and went meanwhile",
		"missed_title": "🔴 %d alerts still open", "missed_since": "First since", "missed_more": "%d more on the alerts page",
		"missed_note": "ℹ️ They began while Feishu refused the cards; cards are sent again. Alerts that recovered meanwhile are on the alerts page.",
		"net_clear":   "✅ Nothing is left open from the outage", "list_sep": ", ", "list_more": " and more, %d in total",
		"arrival": "🔵 New device", "arrival_n": "🔵 %d new devices", "arrival_device": "Device", "arrival_model": "Model", "arrival_more": "%d more",
		"why": "Reason", "ap_channel": "channel change", "ap_restarted": "AP restart", "ap_upgraded": "firmware upgrade",
		"renamed": "🟡 Device renamed", "renamed_n": "🟡 %d devices renamed", "renamed_name": "Name",
	},
}

// categoryClass is the card class of a stored event without a class
// (written before classes existed).
var categoryClass = map[string]string{
	CategoryInfra: ClassDevice, CategoryAPICMP: ClassAP, CategoryAPController: ClassAPController,
	CategoryISPBandwidth: ClassISPBandwidth, CategoryWANData: ClassWANData, CategoryPortTraffic: ClassPortTraffic,
}

var mentionPattern = regexp.MustCompile(`^(all|ou_[A-Za-z0-9]{8,64})$`)

// ValidMention reports whether m is "all" or a Feishu open_id.
func ValidMention(m string) bool { return mentionPattern.MatchString(m) }

// cardTime formats t (%Y-%m-%d %H:%M:%S) in the Workspace zone.
func cardTime(t time.Time, zone string) string {
	return t.In(Location(zone)).Format("2006-01-02 15:04:05")
}

// DefaultTimezone is the zone of card times when a Workspace names none.
// Never the server's own: a fresh Linux server is often on UTC, and nobody
// reading a card can tell.
const DefaultTimezone = "Asia/Shanghai"

var defaultLocation = time.FixedZone("CST", 8*60*60)

// Location returns the zone named by a Workspace, or the default one.
func Location(zone string) *time.Location {
	if zone != "" {
		if l, err := time.LoadLocation(zone); err == nil {
			return l
		}
	}
	return defaultLocation
}

// cardDuration is a duration as text: N 秒 / N 分 N 秒 / N 小时 N 分.
func cardDuration(d time.Duration, t map[string]string) string {
	if d < 0 {
		d = 0
	}
	sec := int(d / time.Second)
	switch {
	case sec < 60:
		return fmt.Sprintf(t["sec"], sec)
	case sec < 3600:
		return fmt.Sprintf(t["min"], sec/60, sec%60)
	default:
		return fmt.Sprintf(t["hour"], sec/3600, (sec%3600)/60)
	}
}

// Card builds the interactive card body: a coloured header titled per
// alert class, then one markdown line per fact with its icon, times in the
// Workspace's zone.
func Card(m Message) map[string]any {
	lang := m.Language
	if _, ok := cardText[lang]; !ok {
		lang = "zh-CN"
	}
	t := cardText[lang]
	c := t["colon"]
	prefix := ""
	if m.EventName != "" {
		prefix = "【" + escape(m.EventName) + "】"
	}
	var title, template string
	var lines []string
	if m.Kind == KindInternet {
		var name string
		name, lines = internetCard(m, t)
		title, template = prefix+name, "green"
		if m.Internet != nil && len(m.Internet.Still) > 0 {
			template = "orange"
		}
	} else if m.Kind == KindArrival && m.Arrival != nil {
		var name string
		name, lines = arrivalCard(m, t)
		title, template = prefix+name, map[bool]string{true: "yellow", false: "blue"}[m.Arrival.Renamed]
	} else if m.Kind == KindMissed && m.Missed != nil {
		var name string
		name, lines = missedCard(m, t)
		title, template = prefix+name, "red"
	} else if m.Kind == "test" {
		title, template = prefix+t["test"]+escape(m.Workspace), "blue"
		lines = append(lines, fmt.Sprintf("**%s**: %s", t["workspace"], escape(m.Workspace)), t["test_body"])
	} else if m.Burst != nil {
		var name string
		name, lines = burstCard(m, lang, t)
		title, template = prefix+name, map[bool]string{true: "red", false: "green"}[m.Kind == "firing"]
	} else {
		class := m.Detail[DetailClass]
		if class == "" {
			class = categoryClass[m.Category]
		}
		cc, known := classCards[lang][class]
		netTitle, netLines, isNet := netCard(m, lang, c, cardDuration(m.At.Sub(m.Since), t))
		firing := m.Kind == "firing"
		switch {
		case !firing:
			template = "green"
		case cc.warn || cc.rate:
			template = "orange"
		default:
			template = "red"
		}
		siteTitle, siteTemplate, siteLines, isSite := siteCard(m, lang, c, t)
		switch {
		case isSite:
			title, template = prefix+siteTitle, siteTemplate
			lines = append(lines, siteLines...)
		case isNet:
			if firing {
				template = "orange"
			}
			title = prefix + netTitle
			lines = append(lines, netLines...)
		case !known:
			title = prefix + t[m.Kind] + escape(m.Subject)
			lines = append(lines, fmt.Sprintf("**%s**: %s", t["category"], t[m.Category]),
				fmt.Sprintf("**%s**: %s", t["subject"], escape(m.Subject)))
		default:
			if firing {
				title = prefix + cc.firing
			} else {
				title = prefix + cc.resolved
			}
			lines = append(lines, fmt.Sprintf("%s %s%s%s", cc.icon, cc.label, c, cardSubject(m)))
			if d := m.Detail[DetailPortDesc]; d != "" {
				lines = append(lines, fmt.Sprintf("🏷 %s%s%s", t["description"], c, escape(d)))
			}
			if d := m.Detail[DetailDirection]; class == ClassPortTraffic {
				// As the port pages say it: seen from the switch.
				lines = append(lines, fmt.Sprintf("📶 %s%s%s", t["direction"], c, t[map[string]string{"in": "rx", "out": "tx"}[d]]))
			} else if d == "in" || d == "out" {
				lines = append(lines, fmt.Sprintf("📶 %s%s%s", t["direction"], c, t[d]))
			}
			status := map[bool]string{true: "🔴 " + t["status"] + c, false: "🟢 " + t["status"] + c}[firing]
			switch {
			case !firing && cc.down:
				status += t["up"]
			case !firing:
				status += t["recovered"]
			case cc.down:
				status += t["down"]
			case cc.warn:
				status = "🟠 " + t["status"] + c + t["over"]
			case cc.rate:
				status = "🟠 " + t["status"] + c + t["full"]
			default:
				status += t["missing"]
			}
			lines = append(lines, status)
			if r := m.Detail[DetailRate]; cc.rate && r != "" {
				lines = append(lines, fmt.Sprintf("📈 %s%s%s", t["current"], c, escape(r)))
			}
			if cc.metric != "" {
				unit := cc.unit
				if unit == "" {
					unit = "%"
				}
				if v := m.Detail[DetailValue]; v != "" {
					lines = append(lines, fmt.Sprintf("📊 %s%s**%s%s**", cc.metric, c, escape(v), unit))
				}
				if th := m.Detail[DetailThreshold]; th != "" && firing {
					lines = append(lines, fmt.Sprintf("⚙️ %s%s%s%s", t["threshold"], c, escape(th), unit))
				}
			}
			d := m.At.Sub(m.Since)
			switch {
			case cc.down && firing:
				lines = append(lines, fmt.Sprintf("⏳ %s%s%s", t["outage"], c, cardDuration(d, t)))
			case cc.rate && firing:
				lines = append(lines, fmt.Sprintf("⏳ %s%s%s", t["for"], c, cardDuration(d, t)))
			case firing:
				lines = append(lines, fmt.Sprintf("⏳ %s%s%s", t["since"], c, cardTime(m.Since, m.Timezone)))
			case cc.down || cc.rate:
				lines = append(lines, fmt.Sprintf("⏳ %s%s%s", t["took"], c, cardDuration(d, t)))
				if why := t[m.Detail[DetailCause]]; m.Detail[DetailCause] != "" && why != "" {
					lines = append(lines, strings.TrimSpace(fmt.Sprintf("🔎 %s%s%s %s", t["why"], c, why, escape(m.Detail[DetailCauseText]))))
				}
			default:
				lines = append(lines, fmt.Sprintf("⏳ %s%s%s", t["lasted"], c, cardDuration(d, t)))
			}
			if n := m.Detail[DetailDownstream]; n != "" && n != "0" && firing {
				lines = append(lines, fmt.Sprintf(t["downstream"], escape(n)))
			}
			if cc.note != "" && firing {
				lines = append(lines, cc.note)
			}
		}
	}
	title = clip(title, 200)
	if m.Kind != KindInternet {
		lines = append(lines, fmt.Sprintf("⏰ %s%s%s", t["at"], c, cardTime(m.At, m.Timezone)))
	}
	for _, mention := range m.Mentions {
		if !ValidMention(mention) {
			continue
		}
		if mention == "all" {
			lines = append(lines, `<at id=all></at>`)
		} else {
			lines = append(lines, fmt.Sprintf(`<at id=%s></at>`, mention))
		}
	}
	return map[string]any{
		"msg_type": "interactive",
		"card": map[string]any{
			"config":   map[string]any{"wide_screen_mode": true},
			"header":   map[string]any{"template": template, "title": map[string]any{"tag": "plain_text", "content": title}},
			"elements": []any{map[string]any{"tag": "markdown", "content": strings.Join(lines, "\n")}},
		},
	}
}

var feishuEscaper = strings.NewReplacer("<", "＜", ">", "＞", "*", "＊", "\r", " ", "\n", " ")

func escape(s string) string {
	return clip(feishuEscaper.Replace(s), 256)
}

// Transport posts one card. The production transport is HTTPSender; tests
// use a recorder. An instance that may not send has one that refuses.
type Transport interface {
	Post(ctx context.Context, ep Endpoint, signSecret string, card map[string]any) error
}

// DeliveryError is a classified failure: Code never contains a URL, token
// or response body; Retry says whether a later attempt may succeed;
// Uncertain means the request may already have reached Feishu, so sending it
// again may show the card twice (Service.again decides).
type DeliveryError struct {
	Code      string
	Retry     bool
	Uncertain bool
}

func (e *DeliveryError) Error() string { return e.Code }

// MaxResponseBytes bounds a read Feishu response.
const MaxResponseBytes = 64 << 10

// HTTPSender posts to Feishu over HTTPS. It never follows redirects and
// classifies every error without echoing the request URL.
type HTTPSender struct {
	Client *http.Client
	// App posts the card of an AppEndpoint; card is the card itself,
	// without the webhook envelope, and id names it for Feishu.
	App func(ctx context.Context, app App, id string, card map[string]any) error
	Now func() time.Time
}

// NewHTTPSender returns a sender with a bounded timeout (proxy from the
// environment, TLS verification on, no redirects). Every card gets a
// connection of its own: one kept open is dead once the site changes over to
// another Internet line, and the next card, the recovery of that line, would
// be lost on it.
func NewHTTPSender(timeout time.Duration) *HTTPSender {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxResponseHeaderBytes = 16 << 10
	tr.DisableKeepAlives = true
	return &HTTPSender{Client: &http.Client{Timeout: timeout, Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// Post sends card to ep. Note: Feishu HTTP webhook calls are not transactional
// (not strictly exactly-once when response/timeout ambiguity happens).
func (s *HTTPSender) Post(ctx context.Context, ep Endpoint, signSecret string, card map[string]any) error {
	if ep.app != nil {
		c, ok := card["card"].(map[string]any)
		if s.App == nil || !ok {
			return &DeliveryError{Code: "encode"}
		}
		return s.App(ctx, *ep.app, ep.id, c)
	}
	if !webhookHosts[ep.host] || !tokenPattern.MatchString(ep.token) {
		return &DeliveryError{Code: ErrWebhookInvalid}
	}
	body := map[string]any{}
	for k, v := range card {
		body[k] = v
	}
	if signSecret != "" {
		now := time.Now
		if s.Now != nil {
			now = s.Now
		}
		ts := now().Unix()
		body["timestamp"] = strconv.FormatInt(ts, 10)
		body["sign"] = Sign(signSecret, ts)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return &DeliveryError{Code: "encode"}
	}
	var connected atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ep.url(), bytes.NewReader(raw))
	if err != nil {
		return &DeliveryError{Code: ErrWebhookInvalid}
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, err := s.Client.Do(req)
	if err != nil {
		var de *DeliveryError
		if err = ClassifyTransport(err); errors.As(err, &de) && !connected.Load() && s.traced() {
			// The time ran out while connecting: nothing was sent.
			de.Retry, de.Uncertain = true, false
		}
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes))
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return &DeliveryError{Code: "redirect_refused"}
	}
	switch {
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable:
		// Explicit back-pressure: the request was refused, not processed.
		return &DeliveryError{Code: fmt.Sprintf("http_%d", resp.StatusCode), Retry: true}
	case resp.StatusCode >= 500:
		// Any other 5xx (500, 502, 504, ...) may come from a gateway after the
		// bot already accepted the message; a blind retry could duplicate it.
		return &DeliveryError{Code: fmt.Sprintf("http_%d", resp.StatusCode), Uncertain: true}
	}
	if resp.StatusCode != http.StatusOK {
		return &DeliveryError{Code: fmt.Sprintf("http_%d", resp.StatusCode)}
	}
	return feishuResult(data)
}

// traced reports whether the client tells when it is connected (a test's
// RoundTripper may not).
func (s *HTTPSender) traced() bool {
	_, ok := s.Client.Transport.(*http.Transport)
	return ok
}

// feishuResult reads {"code":0} (current) or {"StatusCode":0} (legacy).
// On HTTP 200 with malformed or unreadable body, the request already reached
// Feishu, so it is Uncertain.
func feishuResult(data []byte) error {
	var r struct {
		Code       *int `json:"code"`
		StatusCode *int `json:"StatusCode"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return &DeliveryError{Code: "response_invalid", Uncertain: true}
	}
	code := -1
	switch {
	case r.Code != nil:
		code = *r.Code
	case r.StatusCode != nil:
		code = *r.StatusCode
	}
	switch code {
	case 0:
		return nil
	case 11232, 9499: // rate limited / frequency control
		return &DeliveryError{Code: "feishu_" + strconv.Itoa(code), Retry: true}
	case -1:
		return &DeliveryError{Code: "response_invalid", Uncertain: true}
	}
	return &DeliveryError{Code: "feishu_" + strconv.Itoa(code)}
}

// ClassifyTransport separates errors that provably happened before the
// request left this host (DNS, dial, TLS handshake, proxy CONNECT: safe to
// retry) from everything else. A timeout, cancellation, reset or EOF after
// the connection was established may follow a request Feishu already
// received, so it is Uncertain.
func ClassifyTransport(err error) error {
	var (
		dnsErr  *net.DNSError
		opErr   *net.OpError
		recErr  tls.RecordHeaderError
		certErr *tls.CertificateVerificationError
		uaErr   x509.UnknownAuthorityError
		hostErr x509.HostnameError
		invErr  x509.CertificateInvalidError
	)
	msg := err.Error()
	switch {
	case errors.As(err, &dnsErr) || strings.Contains(msg, "no such host"):
		return &DeliveryError{Code: "dns", Retry: true}
	case (errors.As(err, &opErr) && opErr.Op == "dial") || strings.Contains(msg, "dial tcp") || strings.Contains(msg, "connection refused"):
		return &DeliveryError{Code: "connect", Retry: true}
	case strings.Contains(msg, "proxyconnect"):
		return &DeliveryError{Code: "proxy", Retry: true}
	case errors.As(err, &certErr) || errors.As(err, &uaErr) || errors.As(err, &hostErr) || errors.As(err, &invErr) ||
		errors.As(err, &recErr) || strings.Contains(msg, "tls: ") || strings.Contains(msg, "x509"):
		return &DeliveryError{Code: "tls", Retry: true}
	case errors.Is(err, context.Canceled):
		return &DeliveryError{Code: "cancelled", Uncertain: true}
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &opErr) && opErr.Timeout()):
		return &DeliveryError{Code: "timeout", Uncertain: true}
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return &DeliveryError{Code: "timeout", Uncertain: true}
	}
	return &DeliveryError{Code: "transport_ambiguous", Uncertain: true}
}

// Refuse is the transport of an instance that may not send: nothing leaves the
// process.
type Refuse struct{}

var errRefused = &DeliveryError{Code: "notifications_disabled"}

func (Refuse) Post(context.Context, Endpoint, string, map[string]any) error { return errRefused }
