package notify

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

type apEvent struct {
	since, ended string
	cards        int
	detail       map[string]string
}

func (h *site) apEvents() (out []apEvent) {
	h.t.Helper()
	rows, err := h.st.Reader().Query(`SELECT problem_since, coalesce(resolved_at, ''), detail,
		(SELECT count(*) FROM notification_deliveries d WHERE d.event_id=e.id) FROM alert_events e ORDER BY rowid`)
	if err != nil {
		h.t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var e apEvent
		var d string
		if err := rows.Scan(&e.since, &e.ended, &d, &e.cards); err != nil {
			h.t.Fatal(err)
		}
		_ = json.Unmarshal([]byte(d), &e.detail)
		e.since, e.ended = e.since[11:19], e.ended[11:19]
		out = append(out, e)
	}
	return out
}

// away takes the AP off the network for d; tell is what the controller says
// of it once it is back.
func (h *site) away(d time.Duration, tell ...Happening) {
	h.apWithMAC("舞台A-主", false)
	h.run(d)
	h.apWithMAC("舞台A-主", true)
	sig := h.sigs["192.168.40.15"]
	sig.Happened = tell
	h.sigs["192.168.40.15"] = sig
	h.run(time.Minute)
}

// The report of Dec 24: a new channel takes an AP away for twenty seconds.
// The group hears nothing; the page has both outages, with their reason.
func TestBriefAPOutageIsRecordedNotTold(t *testing.T) {
	h := newSite(t)
	h.apWithMAC("舞台A-主", true)
	h.until("20:00:00")
	h.cards = nil
	h.away(20*time.Second, Happening{At: h.now.Add(20 * time.Second), Kind: "ap_channel", Text: "2.4G 6 → 1"})
	h.away(29 * time.Second)
	// A ping or two that are lost are no outage at all.
	h.apWithMAC("舞台A-主", false)
	sig := h.sigs["192.168.40.15"]
	sig.Proven = false
	h.sigs["192.168.40.15"] = sig
	h.run(3 * time.Second)
	h.apWithMAC("舞台A-主", true)
	h.run(time.Minute)
	same(t, h.cards)
	got := h.apEvents()
	if len(got) != 2 || got[0].since != "12:00:00" || got[0].ended != "12:00:20" || got[0].cards != 0 || got[0].detail[DetailBrief] != "1" ||
		got[0].detail[DetailCause] != "ap_channel" || got[0].detail[DetailCauseText] != "2.4G 6 → 1" || got[1].since != "12:01:20" || got[1].ended != "12:01:49" || got[1].detail[DetailCause] != "" {
		t.Fatalf("events: %+v", got)
	}

	// Half a minute is told, from when it went; the wait that confirms the
	// recovery is no part of the outage, on the card and on the page.
	h.away(35 * time.Second)
	same(t, h.cards, "AP 掉线告警|📶 AP：舞台A-主 (192.168.40.15)|20:04:22", "AP 上线恢复|📶 AP：舞台A-主 (192.168.40.15)|20:04:27")
	if e := h.apEvents()[2]; e.since != "12:03:52" || e.ended != "12:04:27" || e.cards != 2 {
		t.Fatalf("event: %+v", e)
	}
}

// Another drop before the recovery is confirmed: one outage, from the first
// drop to the last return.
func TestOutageLengthOverASecondDrop(t *testing.T) {
	h := newSite(t)
	h.apWithMAC("舞台A-主", true)
	h.until("20:00:00")
	h.cards = nil
	h.apWithMAC("舞台A-主", false)
	h.run(40 * time.Second)
	h.apWithMAC("舞台A-主", true)
	h.run(5 * time.Second)
	h.away(15 * time.Second)
	same(t, h.cards, "AP 掉线告警|📶 AP：舞台A-主 (192.168.40.15)|20:00:30", "AP 上线恢复|📶 AP：舞台A-主 (192.168.40.15)|20:01:00")
}

// A reason is only given for what happened during the outage, and a restart
// goes before the channel the AP comes back on.
func TestReasonOfAnOutage(t *testing.T) {
	since := time.Date(2026, 12, 24, 11, 20, 0, 0, time.UTC)
	now := since.Add(50 * time.Second)
	at := func(s int, kind string) Happening {
		return Happening{At: since.Add(time.Duration(s) * time.Second), Kind: kind, Text: kind}
	}
	for want, list := range map[string][]Happening{
		"":             {at(-60, "ap_channel"), at(-3600, "ap_restarted"), at(90, "ap_channel")},
		"ap_channel":   {at(-60, "ap_restarted"), at(28, "ap_channel")},
		"ap_restarted": {at(5, "ap_restarted"), at(40, "ap_channel")},
		"ap_upgraded":  {at(5, "ap_restarted"), at(40, "ap_upgraded")},
	} {
		if d := withReason(map[string]string{"class": "ap"}, list, since, now); d[DetailCause] != want || d["class"] != "ap" {
			t.Errorf("%s: %v", want, d)
		}
	}
	card, _ := json.Marshal(Card(Message{Kind: "resolved", Category: CategoryAPICMP, Subject: "舞台A-主", Since: since, At: now,
		Detail: map[string]string{DetailClass: ClassAP, DetailCause: "ap_channel", DetailCauseText: "2.4G 6 → 1"}}))
	if s := string(card); !strings.Contains(s, "恢复耗时：50 秒\\n🔎 原因：换信道 2.4G 6 → 1\\n") {
		t.Fatal(s)
	}
}

// Only APs wait half a minute.
func TestOnlyAPsWaitHalfAMinute(t *testing.T) {
	told := map[string]time.Duration{}
	for _, class := range []string{ClassDevice, ClassISP, ClassAP, ClassAPController} {
		rules := Rules{Classes: DefaultClasses(), Enabled: map[string]bool{CategoryInfra: true, CategoryAPICMP: true, CategoryAPController: true}, Withdraw: time.Hour}
		states, now := map[string]State{}, t0
		for s := 0; s < 200 && told[class] == 0; s++ {
			var trans []Transition
			at := now.Add(time.Duration(s) * time.Second)
			states, trans = Step(states, []Signal{{Key: "k", Category: CategoryInfra, Class: class, Status: StatusProblem, Proven: s >= 4}}, rules, at)
			if len(trans) == 1 {
				told[class] = at.Sub(now)
			}
		}
	}
	if got := fmt.Sprint(told[ClassDevice], told[ClassISP], told[ClassAP], told[ClassAPController]); got != "4s 10s 30s 2m0s" {
		t.Fatal(got)
	}
}
