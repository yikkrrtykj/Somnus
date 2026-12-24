package wsconfig

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/feishubot"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/syslog"
)

// Notification paths whose secret values are validated before sealing.
const (
	PathFeishuWebhook = "/notifications/feishu/webhook"
	PathFeishuSign    = "/notifications/feishu/sign_secret"
	// PathFeishuBotSecret is the bot app's secret; its destination is the
	// app id and host beside it, so changing either asks for it again.
	PathFeishuBotSecret = "/notifications/feishu_bot/app_secret"
	// PathUniFiPassword is the password of the UniFi controller account.
	PathUniFiPassword = "/integrations/unifi/password"
)

// MaxBotChat bounds a group name (Feishu allows 60 characters).
const MaxBotChat = 100

// secretValidators reject a malformed secret before it is sealed: the
// webhook must be a bot token or an allowed Feishu / Lark https URL (no
// other host can ever be stored, SSRF), the signing secret a plain token.
var secretValidators = map[string]func(string) error{
	PathFeishuWebhook:   func(v string) error { _, err := notify.ParseWebhook(v); return err },
	PathFeishuSign:      notify.ValidateSignSecret,
	PathFeishuBotSecret: feishubot.ValidateAppSecret,
}

// ValidateFeishuBot returns the reason codes of an invalid bot. A disabled
// bot may be half filled in, but what is there must still be well formed.
func ValidateFeishuBot(b *FeishuBot) []string {
	if b == nil {
		return nil
	}
	var out []string
	if b.AppID != "" && !feishubot.ValidAppID(b.AppID) {
		out = append(out, "notify_bot_app_id_invalid")
	}
	c := strings.TrimSpace(b.Chat)
	switch {
	case c != b.Chat, utf8.RuneCountInString(c) > MaxBotChat, strings.ContainsAny(c, "\r\n\t"):
		out = append(out, "notify_bot_chat_invalid")
	case strings.HasPrefix(c, "oc_") && !feishubot.IsChatID(c):
		out = append(out, "notify_bot_chat_invalid")
	}
	if b.Enabled {
		if b.AppID == "" {
			out = append(out, "notify_bot_app_id_not_set")
		}
		if len(b.AppSecret) == 0 {
			out = append(out, "notify_bot_secret_not_set")
		}
		if c == "" {
			out = append(out, "notify_bot_chat_not_set")
		}
	}
	u := strings.TrimSpace(b.DeleteAs)
	if u != b.DeleteAs || utf8.RuneCountInString(u) > 64 || strings.ContainsAny(u, " \r\n\t") {
		out = append(out, "notify_bot_delete_as_invalid")
	}
	if b.DeleteApply && u == "" {
		out = append(out, "notify_bot_delete_as_not_set")
	}
	return out
}

// ValidateNotification returns the reason codes of an invalid channel.
func ValidateNotification(n Notification) []string {
	var out []string
	if n.Language != "" && n.Language != "zh-CN" && n.Language != "en-US" {
		out = append(out, "notify_language_invalid")
	}
	if len(n.Mentions) > 20 {
		out = append(out, "notify_mentions_too_many")
	}
	for _, m := range n.Mentions {
		if !notify.ValidMention(m) {
			out = append(out, "notify_mention_invalid")
			break
		}
	}
	if !validCategoryList(n.Categories) || !validCategoryList(n.KnownCategories) {
		out = append(out, "notify_category_invalid")
	}
	if s, r := n.SustainSeconds, n.RecoverSeconds; s != 0 && (s < MinSustainSeconds || s > 3600) || r != 0 && (r < 10 || r > 3600) {
		out = append(out, "notify_period_invalid")
	}
	return append(out, networkEventProblems(n)...)
}

// MinSustainSeconds: one lost ping shows as an outage for up to three
// seconds, and never is one.
const MinSustainSeconds = 4

// EventKinds is the network event kinds that are on: nil for the default
// kinds, an empty non-nil list for none.
func (n Notification) EventKinds() []string {
	if n.NetworkEventKinds == nil {
		return nil
	}
	if *n.NetworkEventKinds == nil {
		return []string{}
	}
	return *n.NetworkEventKinds
}

// networkEventProblems validates the network event rules.
func networkEventProblems(n Notification) []string {
	var out []string
	seen := map[string]bool{}
	for _, k := range n.EventKinds() {
		if !slices.Contains(syslog.Kinds, k) || seen[k] {
			out = append(out, "notify_network_kind_invalid")
			break
		}
		seen[k] = true
	}
	if len(n.GatewayMACs) > 32 {
		out = append(out, "notify_gateway_macs_too_many")
	}
	for _, m := range n.GatewayMACs {
		if syslog.NormalizeMAC(m) == "" {
			out = append(out, "notify_gateway_mac_invalid")
			break
		}
	}
	if len(n.GatewayUplinkPorts) > 32 {
		out = append(out, "notify_uplink_ports_too_many")
	}
	for _, p := range n.GatewayUplinkPorts {
		if p == "" || len(p) > 64 || strings.ContainsAny(p, " \t\r\n") {
			out = append(out, "notify_uplink_port_invalid")
			break
		}
	}
	if w := n.MACFlapWindowSeconds; w != 0 && (w < 10 || w > 3600) {
		out = append(out, "notify_mac_flap_window_invalid")
	}
	if c := n.MACFlapThreshold; c != 0 && (c < 1 || c > syslog.MaxFlapThreshold) {
		out = append(out, "notify_mac_flap_threshold_invalid")
	}
	return out
}

// validCategoryList reports whether every entry is a known category, or
// one that was, once.
func validCategoryList(list []string) bool {
	seen := map[string]bool{}
	for _, c := range list {
		if seen[c] || !slices.Contains(notify.Categories, c) && !slices.Contains(notify.RetiredCategories, c) {
			return false
		}
		seen[c] = true
	}
	return true
}
