package feishubot

import (
	"fmt"
	"strings"
	"time"
)

// Pending deletion (V1 build_retire_confirm_card / build_response): a
// distribution switch that has been alerting offline for 48 hours is put
// to the group with "保留" and "确认删除" buttons. The buttons carry the
// Workspace, the alert key and a random token; only a press with the
// current token is acted on.

// Card button actions (the V1 values).
const (
	ActionDelete = "retire_delete"
	ActionKeep   = "retire_keep"
)

// PendingAfter is how long a switch must alert offline before it is put to
// the group (V1 DEVICE_REENROLL_AFTER_SECONDS); a "保留" asks again after
// the same time.
const PendingAfter = 48 * time.Hour

// MaxPendingCards bounds the cards one "待删除设备" answer sends (V1 20).
const MaxPendingCards = 20

// PendingDevice is one switch waiting for a decision.
type PendingDevice struct {
	Workspace, Key, Token string
	Name, Address         string
	DownSince             time.Time
	DryRun                bool // the mode this card promises
}

type pendingTexts struct {
	title, sub, lead, device, ip, offline, at, keep, del, dry, none           string
	doneTitle, deleted, dryDeleted, kept, failed, at2, busy, busyToast, toast string
	day, hour, minute, sep                                                    string
	notes                                                                     map[string]string
}

// Notes a pending-deletion answer can carry when a press changed nothing
// (PendingNote); the device notes take the device name as %s.
const (
	NoteNotConfigured = "not_configured"
	NoteForbidden     = "forbidden"
	NotePreflight     = "preflight"
	NoteConflict      = "conflict"
	NoteDeleteFailed  = "delete_failed"
	NoteExpired       = "expired"
	NoteDeleting      = "deleting"
	NoteOnlineAgain   = "online_again"
	NoteUnconfirmed   = "unconfirmed"
)

// PendingNote is the localized note kind; args fill the device note's %s.
func PendingNote(lang, kind string, args ...any) string {
	return fmt.Sprintf(pendingTextsFor(lang).notes[kind], args...)
}

var pendingZH = pendingTexts{
	title: "设备待删除确认", sub: "⚠️ 设备持续离线｜需要确认", lead: "设备已连续离线 48 小时，请确认删除或保留。",
	device: "💻 设备：%s", ip: "🌐 IP：%s", offline: "🔴 状态：连续离线 %s", at: "🕒 时间：%s",
	keep: "保留", del: "确认删除",
	dry:       "当前为演练模式：确认删除只回复会移除什么，不修改配置。",
	none:      "当前没有待删除设备。",
	doneTitle: "设备待删除确认", deleted: "✅ 已确认删除：%s，已从配置中移除它的 Ping 和采集",
	dryDeleted: "🧪 演练：确认删除会从配置中移除 %s 的 Ping 和采集，本次未修改配置",
	kept:       "🟢 已保留：%s，继续监控，48 小时后仍离线会再次询问", failed: "⚠️ %s", at2: "处理时间：%s",
	busy: "⏳ 正在删除 %s，结果稍后发到群里。", busyToast: "已收到，正在处理", toast: "已处理",
	day: "%d 天", hour: "%d 小时", minute: "%d 分钟", sep: "",
	notes: map[string]string{
		NoteNotConfigured: "配置里已经没有这台设备，本次未修改。",
		NoteForbidden:     "执行删除的账号没有修改这个配置的权限，本次未修改。",
		NotePreflight:     "移除后的配置没有通过预检，本次未修改，请到 V2 查看。",
		NoteConflict:      "配置同时被修改了，本次未修改，请重试。",
		NoteDeleteFailed:  "删除没有完成，本次未修改，请稍后再试。",
		NoteExpired:       "本次确认信息已失效，请发「待删除设备」刷新列表后重试。",
		NoteDeleting:      "这台设备正在删除，请等结果发到群里。",
		NoteOnlineAgain:   "%s 当前在线，已取消删除并恢复正常监控。",
		NoteUnconfirmed:   "暂时无法确认 %s 仍然离线，本次未删除，请稍后再试。",
	},
}

var pendingEN = pendingTexts{
	title: "Confirm device deletion", sub: "⚠️ Device offline | confirmation needed", lead: "This device has been offline for 48 hours. Delete it or keep it.",
	device: "💻 Device: %s", ip: "🌐 IP: %s", offline: "🔴 Offline for %s", at: "🕒 Time: %s",
	keep: "Keep", del: "Delete",
	dry:       "Dry run: deleting only replies with what would be removed; the configuration is not changed.",
	none:      "No devices are waiting to be deleted.",
	doneTitle: "Confirm device deletion", deleted: "✅ Deleted %s: its Ping and collection were removed from the configuration",
	dryDeleted: "🧪 Dry run: deleting would remove the Ping and collection of %s; the configuration was not changed",
	kept:       "🟢 Kept %s; monitoring continues and it is asked again after 48 hours offline", failed: "⚠️ %s", at2: "Handled at: %s",
	busy: "⏳ Deleting %s; the result follows in the group.", busyToast: "Received, working on it", toast: "Done",
	day: "%dd", hour: "%dh", minute: "%dm", sep: " ",
	notes: map[string]string{
		NoteNotConfigured: "The device is no longer in the configuration; nothing was changed.",
		NoteForbidden:     "The account set to delete devices cannot change this configuration; nothing was changed.",
		NotePreflight:     "The configuration check did not pass after removing the device; nothing was changed. Check it in V2.",
		NoteConflict:      "The configuration changed at the same time; nothing was changed. Please try again.",
		NoteDeleteFailed:  "The deletion failed; nothing was changed. Please try again later.",
		NoteExpired:       "This confirmation has expired. Send \"pending delete\" to refresh the list and try again.",
		NoteDeleting:      "This device is being deleted; the result follows in the group.",
		NoteOnlineAgain:   "%s is online again; the deletion was cancelled.",
		NoteUnconfirmed:   "Cannot confirm that %s is still offline; nothing was deleted. Please try again later.",
	},
}

func pendingTextsFor(lang string) pendingTexts { return pick(lang, pendingZH, pendingEN) }

func (t pendingTexts) duration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	days, hours, mins := int(d/(24*time.Hour)), int(d%(24*time.Hour)/time.Hour), int(d%time.Hour/time.Minute)
	var parts []string
	if days > 0 {
		parts = append(parts, fmt.Sprintf(t.day, days))
	}
	if hours > 0 {
		parts = append(parts, fmt.Sprintf(t.hour, hours))
	}
	if days == 0 && (mins > 0 || len(parts) == 0) {
		parts = append(parts, fmt.Sprintf(t.minute, mins))
	}
	return strings.Join(parts, t.sep)
}

func pendingButton(text, style, action string, d PendingDevice) map[string]any {
	return map[string]any{
		"tag": "button", "text": map[string]any{"tag": "plain_text", "content": text},
		"type": style, "width": "default", "margin": "8px 8px 0px 0px",
		"behaviors": []any{map[string]any{"type": "callback", "value": map[string]any{
			"action": action, "ws": d.Workspace, "key": d.Key, "token": d.Token,
			"device": location(d.Name, d.Address),
		}}},
	}
}

// PendingCard is the confirmation card of one switch (V1
// build_retire_confirm_card with buttons).
func PendingCard(d PendingDevice, dryRun bool, lang, event string, now time.Time, loc *time.Location) map[string]any {
	t := pendingTextsFor(lang)
	if loc == nil {
		loc = time.Local
	}
	name := d.Name
	if name == "" {
		name = d.Address
	}
	lines := []string{t.lead, "", fmt.Sprintf(t.device, name), fmt.Sprintf(t.ip, d.Address),
		fmt.Sprintf(t.offline, t.duration(now.Sub(d.DownSince))), fmt.Sprintf(t.at, now.In(loc).Format("2006-01-02 15:04:05"))}
	if dryRun {
		lines = append(lines, "", t.dry)
	}
	c := card(event, t.title, colorOrange, strings.Join(lines, "\n"))
	c["header"].(map[string]any)["subtitle"] = map[string]any{"tag": "plain_text", "content": t.sub}
	body := c["body"].(map[string]any)
	body["elements"] = append(body["elements"].([]any), map[string]any{
		"tag": "column_set", "flex_mode": "none", "horizontal_spacing": "default",
		"columns": []any{
			map[string]any{"tag": "column", "width": "auto", "elements": []any{pendingButton(t.keep, "default", ActionKeep, d)}},
			map[string]any{"tag": "column", "width": "auto", "elements": []any{pendingButton(t.del, "danger", ActionDelete, d)}},
		},
	})
	return c
}

// PendingCards answers "待删除设备": the oldest pending switches first, at
// most MaxPendingCards, or one card saying there are none.
func PendingCards(devs []PendingDevice, lang, event string, now time.Time, loc *time.Location) []map[string]any {
	if len(devs) == 0 {
		return []map[string]any{card(event, pendingTextsFor(lang).title, colorGreen, pendingTextsFor(lang).none)}
	}
	out := make([]map[string]any, 0, min(len(devs), MaxPendingCards))
	for _, d := range devs[:min(len(devs), MaxPendingCards)] {
		out = append(out, PendingCard(d, d.DryRun, lang, event, now, loc))
	}
	return out
}

// Outcome of a press.
const (
	OutcomeDeleted = "deleted"
	OutcomeDryRun  = "dry_run"
	OutcomeKept    = "kept"
	OutcomeBusy    = "busy"
	OutcomeFailed  = "failed"
)

// PendingResult is the finished (or still running) card of a press.
func PendingResult(outcome, device, message, lang, event string, now time.Time, loc *time.Location) map[string]any {
	t := pendingTextsFor(lang)
	if loc == nil {
		loc = time.Local
	}
	color := colorGreen
	var line string
	switch outcome {
	case OutcomeDeleted:
		line = fmt.Sprintf(t.deleted, device)
	case OutcomeDryRun:
		line = fmt.Sprintf(t.dryDeleted, device)
	case OutcomeKept:
		line = fmt.Sprintf(t.kept, device)
	case OutcomeBusy:
		line, color = fmt.Sprintf(t.busy, device), colorBlue
	default:
		line, color = fmt.Sprintf(t.failed, message), colorOrange
	}
	return card(event, t.doneTitle, color, line+"\n"+fmt.Sprintf(t.at2, now.In(loc).Format("2006-01-02 15:04:05")))
}

// PendingResponse is the callback answer: a toast and the replacement card.
func PendingResponse(outcome, device, message, lang, event string, now time.Time, loc *time.Location) map[string]any {
	t := pendingTextsFor(lang)
	toast := map[string]any{"type": "success", "content": t.toast}
	switch outcome {
	case OutcomeBusy:
		toast = map[string]any{"type": "info", "content": t.busyToast}
	case OutcomeFailed:
		toast = map[string]any{"type": "error", "content": clip(message, 100)}
	}
	return map[string]any{"toast": toast, "card": map[string]any{"type": "raw",
		"data": PendingResult(outcome, device, message, lang, event, now, loc)}}
}
