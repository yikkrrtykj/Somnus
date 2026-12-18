package feishubot

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Card colors (Feishu header templates).
const (
	colorGreen  = "green"
	colorOrange = "orange"
	colorBlue   = "blue"
	colorRed    = "red"
)

// card is the V1 card layout (feishu_bridge/card_presentation.make_card):
// a schema 2.0 card with one markdown body, the title prefixed with
// 【event】.
func card(event, title, color, body string) map[string]any {
	if event != "" {
		title = "【" + event + "】 " + title
	}
	return map[string]any{
		"schema": "2.0",
		"config": map[string]any{"style": map[string]any{"text_size": map[string]any{
			"normal_v2": map[string]any{"default": "normal", "pc": "normal", "mobile": "heading"}}}},
		"header": map[string]any{
			"title":    map[string]any{"tag": "plain_text", "content": clip(title, 120)},
			"template": color,
			"padding":  "12px 12px 12px 12px",
		},
		"body": map[string]any{
			"direction": "vertical",
			"padding":   "12px 12px 12px 12px",
			"elements": []any{map[string]any{
				"tag": "markdown", "content": body, "text_align": "left", "text_size": "normal_v2",
				"margin": "0px 0px 0px 0px",
			}},
		},
	}
}

// texts holds the card wording per language (zh-CN is the default, as in
// the alert cards).
type texts struct {
	helpTitle, helpIntro, helpUsage                string
	cmd                                            map[string]string
	unknown, notReady, failed                      string
	netTitle, netAt, netUp, netDown, netUnknown    string
	netTotal, netStacks, netNone, netMore, netPage string
	stUp, stDown, stUnknown                        string
	stackOK, stackRing, stackBad, member, sep      string
	stackStale                                     string
	role                                           map[int]string
	state                                          map[int]string
	issueCount, issueDup, issueNoState, issueState string
	issueRole, issueMaster, issueRing, roleUnknown string
	stateUnknown                                   string
}

var zh = texts{
	helpTitle: "机器人帮助", helpIntro: "可用命令：", helpUsage: "@机器人 %s%s — %s",
	cmd: map[string]string{
		KindNetwork: "网络巡检|查看网络设备状态和堆叠健康",
		KindFiber:   "光功率巡检|查看光功率和异常链路",
		KindUplink:  "上联冗余巡检|查看设备上联和冗余状态",
		KindPending: "待删除设备|查看和处理待删除设备",
	},
	unknown:  "未识别这条命令，请参考以下帮助。",
	notReady: "这个命令在 V2 里还没有接上，目前可用的命令见帮助。",
	failed:   "查询失败，请稍后再试。",
	netTitle: "网络巡检", netAt: "巡检时间：%s", netUp: "✅ 网络可达：**%d 台**", netDown: "🔴 网络离线：**%d 台**",
	netUnknown: "⚪ 状态未知：**%d 台**", netTotal: "📋 设备合计：**%d 台**", netStacks: "🧩 思科堆叠：**%d 组**（异常 %d 组）",
	netNone: "暂无已监控的设备。", netMore: "另有 %d 项未展开。", netPage: "（%d/%d）",
	stUp: "🟢", stDown: "🔴", stUnknown: "⚪",
	stackOK: "• 🟢 **%s**：%d 成员，%s%s", stackRing: "，环路冗余正常", stackBad: "• 🔴 **%s**：%s", member: "成员 %d", sep: "；",
	stackStale: "• ⚪ **%s**：堆叠数据已超时 %d 分钟没有更新，状态未知",
	role:       map[int]string{1: "主控", 2: "成员", 3: "非成员", 4: "备用"},
	state:      map[int]string{1: "等待其它成员上线", 2: "选举或兼容性检查中", 3: "正在加入", 4: "正常", 5: "SDM 模板不一致", 6: "系统版本不一致", 7: "功能不一致", 8: "新主控初始化中", 9: "已配置但未在线", 10: "无效状态", 11: "成员已移除"},
	issueCount: "成员数量由 %d 变为 %d", issueDup: "检测到重复成员编号", issueNoState: "%s 状态无数据", issueState: "%s：%s",
	issueRole: "%s：角色%s", issueMaster: "主控角色异常（当前 %d 个）", issueRing: "堆叠环不冗余，请检查 StackWise 线缆",
	roleUnknown: "未知角色 %d", stateUnknown: "未知状态 %d",
}

var en = texts{
	helpTitle: "Bot help", helpIntro: "Commands:", helpUsage: "@bot %s%s — %s",
	cmd: map[string]string{
		KindNetwork: "check network|device reachability and stack health",
		KindFiber:   "check fiber|optical power and failing links",
		KindUplink:  "check uplinks|uplinks and redundancy",
		KindPending: "pending delete|devices waiting to be deleted",
	},
	unknown:  "Unknown command. See the help below.",
	notReady: "This command is not available in V2 yet. The help lists what is.",
	failed:   "The query failed. Please try again later.",
	netTitle: "Network inspection", netAt: "Checked at: %s", netUp: "✅ Reachable: **%d**", netDown: "🔴 Offline: **%d**",
	netUnknown: "⚪ Unknown: **%d**", netTotal: "📋 Devices: **%d**", netStacks: "🧩 Cisco stacks: **%d** (%d failing)",
	netNone: "No monitored devices.", netMore: "%d more not shown.", netPage: " (%d/%d)",
	stUp: "🟢", stDown: "🔴", stUnknown: "⚪",
	stackOK: "• 🟢 **%s**: %d members, %s%s", stackRing: ", ring redundant", stackBad: "• 🔴 **%s**: %s", member: "member %d", sep: "; ",
	stackStale: "• ⚪ **%s**: stack data overdue by %d min, state unknown",
	role:       map[int]string{1: "active", 2: "member", 3: "not a member", 4: "standby"},
	state:      map[int]string{1: "waiting for members", 2: "electing / checking compatibility", 3: "joining", 4: "ready", 5: "SDM template mismatch", 6: "version mismatch", 7: "feature mismatch", 8: "new active initializing", 9: "provisioned, not present", 10: "invalid", 11: "removed"},
	issueCount: "member count changed from %d to %d", issueDup: "duplicate member numbers", issueNoState: "%s: no state data", issueState: "%s: %s",
	issueRole: "%s: role %s", issueMaster: "active role wrong (%d active)", issueRing: "stack ring not redundant; check the StackWise cables",
	roleUnknown: "unknown role %d", stateUnknown: "unknown state %d",
}

func textsFor(lang string) texts {
	if lang == "en-US" {
		return en
	}
	return zh
}

// Available is the order the help lists the commands in.
var Available = []string{KindNetwork, KindFiber, KindUplink, KindPending}

// HelpCard lists the commands in kinds (V1 build_bot_help_text). The
// usage line names the event, which a shared group needs.
func HelpCard(lang, event string, kinds []string, lead string) map[string]any {
	t := textsFor(lang)
	var b strings.Builder
	if lead != "" {
		b.WriteString(lead + "\n\n")
	}
	b.WriteString(t.helpIntro)
	ev := ""
	if event != "" {
		ev = event + " "
	}
	for _, k := range kinds {
		word, what, _ := strings.Cut(t.cmd[k], "|")
		b.WriteString("\n• " + fmt.Sprintf(t.helpUsage, ev, word, what))
	}
	return card(event, t.helpTitle, colorBlue, b.String())
}

// TextCard is a one-paragraph reply.
func TextCard(lang, event, body string) map[string]any {
	return card(event, textsFor(lang).helpTitle, colorBlue, body)
}

// Unknown and NotReady are the replies for a command the bot does not know
// and one it does not have yet.
func Unknown(lang string) string  { return textsFor(lang).unknown }
func NotReady(lang string) string { return textsFor(lang).notReady }
func Failed(lang string) string   { return textsFor(lang).failed }

// Device states for the network inspection.
const (
	StateUp      = "up"
	StateDown    = "down"
	StateUnknown = "unknown"
)

// Device is one monitored infrastructure device.
type Device struct {
	Name, Address, State string
}

// StackMember is one StackWise member as polled (CISCO-STACKWISE-MIB
// cswSwitchNumCurrent, cswSwitchRole, cswSwitchState).
type StackMember struct {
	Number, Role, State int
}

// Stack is a switch's StackWise table. Ring is cswRingRedundant (1 true,
// 2 false, 0 unknown). Expected is the member count of the last healthy
// read (0: none yet).
type Stack struct {
	Name, Address string
	Ring          int
	Members       []StackMember
	Expected      int
	// StaleFor is how long the last read is past its freshness window;
	// zero means current. A stale table is shown as unknown, never as
	// healthy.
	StaleFor time.Duration
}

// IsStack reports whether the table describes a stack: Cisco answers the
// MIB on standalone switches too, so a single member is a stack only when
// an earlier healthy read saw more (V1 evaluate_cisco_stackwise_samples).
func (s Stack) IsStack() bool { return len(s.Members) >= 2 || s.Expected >= 2 }

// Healthy reports whether every member is ready with a known role, there
// is exactly one active member and the ring is not broken.
func (s Stack) Healthy() bool {
	if s.StaleFor > 0 {
		return false
	}
	if len(s.Members) < 2 || s.Ring == 2 || (s.Expected >= 2 && len(s.Members) != s.Expected) {
		return false
	}
	active := 0
	seen := map[int]bool{}
	for _, m := range s.Members {
		if m.State != 4 || (m.Role != 1 && m.Role != 2 && m.Role != 4) || seen[m.Number] {
			return false
		}
		seen[m.Number] = true
		if m.Role == 1 {
			active++
		}
	}
	return active == 1
}

// issues names what is wrong with the stack (V1 wording).
func (s Stack) issues(t texts) []string {
	var out []string
	if s.Expected >= 2 && len(s.Members) != s.Expected {
		out = append(out, fmt.Sprintf(t.issueCount, s.Expected, len(s.Members)))
	}
	seen := map[int]bool{}
	dup := false
	active := 0
	for _, m := range s.Members {
		if seen[m.Number] {
			dup = true
		}
		seen[m.Number] = true
	}
	if dup {
		out = append(out, t.issueDup)
	}
	for _, m := range s.Members {
		who := memberLabel(t, m.Number)
		switch {
		case m.State == 0:
			out = append(out, fmt.Sprintf(t.issueNoState, who))
		case m.State != 4:
			name, ok := t.state[m.State]
			if !ok {
				name = fmt.Sprintf(t.stateUnknown, m.State)
			}
			out = append(out, fmt.Sprintf(t.issueState, who, name))
		case m.Role != 1 && m.Role != 2 && m.Role != 4:
			name, ok := t.role[m.Role]
			if !ok {
				name = fmt.Sprintf(t.roleUnknown, m.Role)
			}
			out = append(out, fmt.Sprintf(t.issueRole, who, name))
		}
		if m.State == 4 && m.Role == 1 {
			active++
		}
	}
	if active != 1 {
		out = append(out, fmt.Sprintf(t.issueMaster, active))
	}
	if s.Ring == 2 {
		out = append(out, t.issueRing)
	}
	return out
}

func memberLabel(t texts, n int) string { return fmt.Sprintf(t.member, n) }

func location(name, address string) string {
	switch {
	case address == "":
		return name
	case name == "" || name == address:
		return address
	}
	return name + " (" + address + ")"
}

func (s Stack) line(t texts) string {
	loc := location(s.Name, s.Address)
	if s.StaleFor > 0 {
		return fmt.Sprintf(t.stackStale, loc, int(s.StaleFor.Round(time.Minute)/time.Minute))
	}
	if !s.Healthy() {
		return fmt.Sprintf(t.stackBad, loc, strings.Join(s.issues(t), t.sep))
	}
	counts := map[int]int{}
	for _, m := range s.Members {
		counts[m.Role]++
	}
	var roles []string
	for _, r := range []int{1, 4, 2} {
		if counts[r] > 0 {
			roles = append(roles, t.role[r]+" "+strconv.Itoa(counts[r]))
		}
	}
	ring := ""
	if s.Ring == 1 {
		ring = t.stackRing
	}
	return fmt.Sprintf(t.stackOK, loc, len(s.Members), strings.Join(roles, " / "), ring)
}

// Network is one network inspection: the devices from the Ping view and
// the stacks from the latest SNMP reads.
type Network struct {
	At      time.Time
	Devices []Device
	Stacks  []Stack
}

// Inspection page bounds: V1 shows 35 lines a card; at most MaxCards cards
// are sent for one command.
const (
	LinesPerCard = 35
	MaxCards     = 8
)

// NetworkCards renders the network inspection (V1
// build_network_inspection_snapshot): a summary, the devices offline
// first, then the stacks.
func NetworkCards(n Network, lang, event string, loc *time.Location) []map[string]any {
	t := textsFor(lang)
	devs := append([]Device(nil), n.Devices...)
	rank := map[string]int{StateDown: 0, StateUnknown: 1, StateUp: 2}
	sort.SliceStable(devs, func(i, j int) bool {
		if rank[devs[i].State] != rank[devs[j].State] {
			return rank[devs[i].State] < rank[devs[j].State]
		}
		if a, b := strings.ToLower(devs[i].Name), strings.ToLower(devs[j].Name); a != b {
			return a < b
		}
		return devs[i].Address < devs[j].Address
	})
	var up, down, unknown int
	var lines []string
	for _, d := range devs {
		mark := t.stUp
		switch d.State {
		case StateUp:
			up++
		case StateDown:
			down++
			mark = t.stDown
		default:
			unknown++
			mark = t.stUnknown
		}
		lines = append(lines, "• "+mark+" **"+location(d.Name, d.Address)+"**")
	}
	var stacks []Stack
	failing := 0
	for _, s := range n.Stacks {
		if !s.IsStack() {
			continue
		}
		stacks = append(stacks, s)
		if !s.Healthy() {
			failing++
		}
	}
	sort.SliceStable(stacks, func(i, j int) bool {
		if hi, hj := stacks[i].Healthy(), stacks[j].Healthy(); hi != hj {
			return !hi
		}
		return location(stacks[i].Name, stacks[i].Address) < location(stacks[j].Name, stacks[j].Address)
	})
	for _, s := range stacks {
		lines = append(lines, s.line(t))
	}
	if loc == nil {
		loc = time.Local
	}
	summary := []string{
		fmt.Sprintf(t.netAt, n.At.In(loc).Format("2006-01-02 15:04:05")),
		fmt.Sprintf(t.netUp, up),
		fmt.Sprintf(t.netDown, down),
	}
	if unknown > 0 {
		summary = append(summary, fmt.Sprintf(t.netUnknown, unknown))
	}
	summary = append(summary, fmt.Sprintf(t.netTotal, len(devs)), fmt.Sprintf(t.netStacks, len(stacks), failing), "")
	color := colorGreen
	if down > 0 || unknown > 0 || failing > 0 {
		color = colorOrange
	}
	if len(devs) == 0 && len(stacks) == 0 {
		lines = []string{t.netNone}
	}
	max := LinesPerCard * MaxCards
	more := 0
	if len(lines) > max {
		more = len(lines) - max
		lines = lines[:max]
	}
	pages := (len(lines) + LinesPerCard - 1) / LinesPerCard
	var out []map[string]any
	for p := 0; p < pages; p++ {
		chunk := lines[p*LinesPerCard : min((p+1)*LinesPerCard, len(lines))]
		body := chunk
		if p == 0 {
			body = append(append([]string(nil), summary...), chunk...)
		}
		if p == pages-1 && more > 0 {
			body = append(append([]string(nil), body...), fmt.Sprintf(t.netMore, more))
		}
		title := t.netTitle
		if pages > 1 {
			title += fmt.Sprintf(t.netPage, p+1, pages)
		}
		out = append(out, card(event, title, color, strings.Join(body, "\n")))
	}
	return out
}
