package feishubot

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestPendingCardButtonsAndText(t *testing.T) {
	now := time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC)
	d := PendingDevice{Workspace: "ev", Key: "infra:infra-dist-ping|10.0.0.21", Token: "tok", Name: "dist-1", Address: "10.0.0.21",
		DownSince: now.Add(-50*time.Hour - 5*time.Minute)}
	c := PendingCard(d, true, "zh-CN", "SG", now, time.UTC)
	raw, _ := json.Marshal(c)
	s := string(raw)
	for _, want := range []string{"【SG】 设备待删除确认", "设备已连续离线 48 小时", "dist-1", "10.0.0.21", "连续离线 2 天2 小时", "演练模式",
		`"action":"retire_keep"`, `"action":"retire_delete"`, `"token":"tok"`, `"ws":"ev"`, `"type":"danger"`} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(string(mustJSON(PendingCard(d, false, "zh-CN", "SG", now, time.UTC))), "演练模式") {
		t.Error("the dry-run line shows when deletion is real")
	}
	if got := pendingEN.duration(30 * time.Minute); got != "30m" {
		t.Errorf("en duration %q", got)
	}
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

func TestPendingCardsListAndResponse(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	none := PendingCards(nil, true, "zh-CN", "", now, time.UTC)
	if len(none) != 1 || !strings.Contains(string(mustJSON(none[0])), "当前没有待删除设备") {
		t.Fatalf("none: %s", mustJSON(none))
	}
	many := make([]PendingDevice, MaxPendingCards+3)
	if got := PendingCards(many, true, "zh-CN", "", now, time.UTC); len(got) != MaxPendingCards {
		t.Fatalf("cards %d", len(got))
	}
	r := PendingResponse(OutcomeFailed, "", "本次确认信息已失效", "zh-CN", "SG", now, time.UTC)
	if r["toast"].(map[string]any)["type"] != "error" || !strings.Contains(string(mustJSON(r)), "本次确认信息已失效") {
		t.Fatalf("failed response: %s", mustJSON(r))
	}
	for outcome, want := range map[string]string{OutcomeKept: "已保留", OutcomeDryRun: "演练", OutcomeDeleted: "已确认删除", OutcomeBusy: "正在删除"} {
		if s := string(mustJSON(PendingResponse(outcome, "dist-1 (10.0.0.21)", "", "zh-CN", "", now, time.UTC))); !strings.Contains(s, want) || !strings.Contains(s, `"type":"raw"`) {
			t.Errorf("%s: %s", outcome, s)
		}
	}
}
