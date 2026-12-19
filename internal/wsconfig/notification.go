package wsconfig

import (
	"strings"
	"unicode/utf8"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/feishubot"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
)

// Notification paths whose secret values are validated before sealing.
const (
	PathFeishuWebhook = "/notifications/feishu/webhook"
	PathFeishuSign    = "/notifications/feishu/sign_secret"
	// PathFeishuBotSecret is the bot app's secret; its destination is the
	// app id and host beside it, so changing either asks for it again.
	PathFeishuBotSecret = "/notifications/feishu_bot/app_secret"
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
	seen := map[string]bool{}
	for _, c := range n.Categories {
		ok := false
		for _, k := range notify.Categories {
			ok = ok || k == c
		}
		if !ok || seen[c] {
			out = append(out, "notify_category_invalid")
			break
		}
		seen[c] = true
	}
	for _, s := range []int{n.SustainSeconds, n.RecoverSeconds} {
		if s != 0 && (s < 10 || s > 3600) {
			out = append(out, "notify_period_invalid")
			break
		}
	}
	return out
}
