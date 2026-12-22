package syslog

import (
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
)

// Lines as published for the named models (addresses are documentation
// examples).
var hardwareSamples = []struct {
	line string
	want Event
}{
	{"<188>1: Dec 22 10:00:00.000: %IP-4-DUPADDR: Duplicate address 192.0.2.1 on Vlan100, sourced by 0011.2233.4455",
		Event{Kind: KindDuplicateIP, IP: "192.0.2.1", Port: "Vlan100", MAC: "00:11:22:33:44:55"}},
	// 2960X / 3750
	{"%PLATFORM_ENV-1-FRU_PS_ACCESS: FRU Power Supply is not responding",
		Event{Kind: KindPower, Reason: "FRU Power Supply is not responding"}},
	{"%PLATFORM_ENV-1-FRU_PS_SIGNAL_FAULTY: POWER_GOOD signal on power supply 2 is faulty",
		Event{Kind: KindPower, Slot: "2", Reason: "POWER_GOOD signal on power supply 2 is faulty"}},
	{"%PLATFORM_ENV-1-FRU_PS_SIGNAL_OK: POWER_GOOD signal on power supply 2 is restored", Event{Kind: KindPower, Slot: "2", Cleared: true}},
	{"%PLATFORM_ENV-6-FRU_PS_OIR: FRU Power Supply 2 removed", Event{Kind: KindPower, Slot: "2", Reason: "FRU Power Supply 2 removed"}},
	{"%PLATFORM_ENV-1-FAN: Faulty fan detected", Event{Kind: KindFan, Reason: "Faulty fan detected"}},
	{"%HARDWARE-2-FAN_ERROR: Fan  Failure", Event{Kind: KindFan, Reason: "Fan  Failure"}},
	{"%STACKMGR-6-SWITCH_REMOVED: Switch 7 has been REMOVED from the stack", Event{Kind: KindStack, Member: "7"}},
	// 3650 / 3850 / 9300
	{"%NGWC_PLATFORM_FEP-1-FRU_PS_ACCESS: Switch 1: power supply B is not responding",
		Event{Kind: KindPower, Member: "1", Slot: "B", Reason: "power supply B is not responding"}},
	{"%NGWC_PLATFORM_FEP-6-FRU_PS_OIR: Switch 1: FRU power supply B inserted", Event{Kind: KindPower, Member: "1", Slot: "B", Cleared: true}},
	{"%PLATFORM_FEP-6-FRU_PS_OIR: Switch 3: FRU power supply B powered off",
		Event{Kind: KindPower, Member: "3", Slot: "B", Reason: "FRU power supply B powered off"}},
	{"%PLATFORM_FEP-1-FRU_PS_SIGNAL_OK: Switch 1: signal on power supply A is restored", Event{Kind: KindPower, Member: "1", Slot: "A", Cleared: true}},
	{"%PLATFORM_THERMAL-1-FRU_FAN_FAILURE: Switch 1: System fan 2 failed",
		Event{Kind: KindFan, Member: "1", Slot: "2", Reason: "System fan 2 failed"}},
	{"%PLATFORM_THERMAL-1-FRU_FAN_NOT_PRESENT: Switch 1: System fan 2 not present",
		Event{Kind: KindFan, Member: "1", Slot: "2", Reason: "System fan 2 not present"}},
	{"%PLATFORM_THERMAL-6-FRU_FAN_OIR: Switch 1: System fan 2 inserted", Event{Kind: KindFan, Member: "1", Slot: "2", Cleared: true}},
	{"%STACKMGR-4-SWITCH_REMOVED: Switch 2 R0/0: stack_mgr: Switch 1 has been removed from the stack.", Event{Kind: KindStack, Member: "1"}},
	{"%STACKMGR-4-SWITCH_ADDED: Switch 2 R0/0: stack_mgr: Switch 1 has been added to the stack.", Event{Kind: KindStack, Member: "1", Cleared: true}},
	{"%STACKMGR-6-STACK_LINK_CHANGE: Switch 2 R0/0: stack_mgr: Stack port 1 on Switch 2 is down", Event{Kind: KindStack, Member: "2", Slot: "1"}},
	{"%STACKMGR-1-STACK_LINK_CHANGE:Switch 2 R0/0: stack_mgr: Stack port 2 on switch 2 is up", Event{Kind: KindStack, Member: "2", Slot: "2", Cleared: true}},
	// IOS XE routers and modular switches
	{"%IOSXE_PEM-3-PEMFAIL: The PEM in slot 0 is switched off or encountering a failure condition.",
		Event{Kind: KindPower, Slot: "0", Reason: "The PEM in slot 0 is switched off or encountering a failure condition"}},
	{"%IOSXE_PEM-6-PEMOK: The PEM in slot P2 is functioning properly", Event{Kind: KindPower, Slot: "P2", Cleared: true}},
	{"%IOSXE_PEM-3-FANFAIL: The fan in slot 2/0 is encountering a failure condition",
		Event{Kind: KindFan, Slot: "2/0", Reason: "The fan in slot 2/0 is encountering a failure condition"}},
	{"%IOSXE_PEM-6-FANOK: The fan in slot 2/0 is functioning properly", Event{Kind: KindFan, Slot: "2/0", Cleared: true}},
}

func TestParseHardwareSamples(t *testing.T) {
	for _, c := range hardwareSamples {
		text := ParseFrame([]byte(c.line)).Text
		if got, ok := ParseEvent(text); !ok || got != c.want {
			t.Errorf("%q: got %+v %v", c.line, got, ok)
		}
		if got, ok := parseEvent(text, fold(text)); !ok || got != c.want {
			t.Errorf("pre-checked %q: got %+v %v", c.line, got, ok)
		}
	}
	for _, line := range []string{
		"%NGWC_PLATFORM_FEP-1-FRU_PS_SUSTAINED_OVERLOAD_RECOVERY: Switch 1: power supply B recovered from sustained overload condition.",
		"%STACKMGR-6-ACTIVE_ELECTED: Switch 1 R0/0: stack_mgr: Switch 1 has been elected ACTIVE.",
		"%IOSXE_PEM-6-INSPEM_FM: PEM/FM slot P2 inserted",
		"%PLATFORM_ENV-1-TEMP: Abnormal temperature detected",
		"%ILPOWER-5-POWER_GRANTED: Interface Gi1/0/19: Power granted",
	} {
		if ev, ok := ParseEvent(line); ok {
			t.Errorf("%q must not be an event: %+v", line, ev)
		}
	}
}

func status(tr *Tracker, now time.Time, key string) notify.Status {
	return byKey(tr.Signals(ws, now, nil))["network:"+host+"|"+key].Status
}

func TestPowerSupplyRecoversWhenTheSwitchSaysSo(t *testing.T) {
	tr := NewTracker()
	c := &clock{time.Unix(1_800_000_000, 0)}
	const key = "power_supply|1|B"
	observe(tr, "%NGWC_PLATFORM_FEP-1-FRU_PS_SIGNAL_FAULTY: Switch 1: signal on power supply B is faulty", c.now)
	if s := tr.Signals(ws, c.now, nil); len(s) != 1 || s[0].Class != notify.ClassNetPower || s[0].Detail["member"] != "1" || s[0].Detail["slot"] != "B" {
		t.Fatalf("got %+v", s)
	}
	if status(tr, c.add(time.Hour), key) != notify.StatusProblem {
		t.Fatal("silence is no recovery")
	}
	// The other supply, then a loose cable: inserted, and dead again.
	observe(tr, "%NGWC_PLATFORM_FEP-1-FRU_PS_SIGNAL_OK: Switch 1: signal on power supply A is restored", c.now)
	if status(tr, c.add(RecoverStable+time.Second), key) != notify.StatusProblem {
		t.Fatal("another supply must not clear it")
	}
	observe(tr, "%NGWC_PLATFORM_FEP-6-FRU_PS_OIR: Switch 1: FRU power supply B inserted", c.now)
	observe(tr, "%NGWC_PLATFORM_FEP-1-FRU_PS_ACCESS: Switch 1: power supply B is not responding", c.add(time.Second))
	if status(tr, c.add(RecoverStable+time.Second), key) != notify.StatusProblem {
		t.Fatal("a repeat must cancel the recovery")
	}
	observe(tr, "%NGWC_PLATFORM_FEP-6-FRU_PS_OIR: Switch 1: FRU power supply B inserted", c.now)
	if status(tr, c.add(RecoverStable-time.Second), key) != notify.StatusProblem || status(tr, c.add(2*time.Second), key) != notify.StatusOK {
		t.Fatal("it recovers after the stable period")
	}
}

func TestUnnumberedSupplyIsClearedByTheNumberedMessage(t *testing.T) {
	tr := NewTracker()
	c := &clock{time.Unix(1_800_000_000, 0)}
	observe(tr, "%PLATFORM_ENV-1-FRU_PS_ACCESS: FRU Power Supply is not responding", c.now)
	observe(tr, "%PLATFORM_ENV-1-FRU_PS_SIGNAL_OK: POWER_GOOD signal on power supply 2 is restored", c.add(time.Minute))
	if status(tr, c.add(RecoverStable), "power_supply||") != notify.StatusOK {
		t.Fatal("not recovered")
	}
}

func TestStackMemberExplainsItsStackPorts(t *testing.T) {
	tr := NewTracker()
	c := &clock{time.Unix(1_800_000_000, 0)}
	port := func(n, state string) string {
		return "%STACKMGR-6-STACK_LINK_CHANGE: Switch 2 R0/0: stack_mgr: Stack port " + n + " on Switch 2 is " + state
	}
	// One port just before and one just after the member message.
	observe(tr, port("1", "down"), c.now)
	observe(tr, "%STACKMGR-4-SWITCH_REMOVED: Switch 2 R0/0: stack_mgr: Switch 1 has been removed from the stack.", c.now)
	observe(tr, port("2", "down"), c.add(time.Second))
	s := tr.Signals(ws, c.add(Correlation+time.Second), nil)
	if len(s) != 1 || s[0].Key != "network:"+host+"|stack|1|" || s[0].Class != notify.ClassNetStack {
		t.Fatalf("one alert for the member, got %+v", s)
	}
	observe(tr, port("1", "up"), c.add(3*time.Minute))
	observe(tr, port("2", "up"), c.now)
	observe(tr, "%STACKMGR-4-SWITCH_ADDED: Switch 2 R0/0: stack_mgr: Switch 1 has been added to the stack.", c.now)
	if status(tr, c.add(RecoverStable), "stack|1|") != notify.StatusOK {
		t.Fatal("the member is back")
	}
}

func TestStackPortAloneWaitsForTheUpOfABoot(t *testing.T) {
	tr := NewTracker()
	c := &clock{time.Unix(1_800_000_000, 0)}
	down := "%STACKMGR-6-STACK_LINK_CHANGE: Switch 1 R0/0: stack_mgr: Stack port 1 on Switch 1 is down"
	up := "%STACKMGR-6-STACK_LINK_CHANGE: Switch 1 R0/0: stack_mgr: Stack port 1 on Switch 1 is up"
	observe(tr, down, c.now)
	observe(tr, up, c.add(time.Second))
	if s := tr.Signals(ws, c.add(time.Minute), nil); len(s) != 0 {
		t.Fatalf("a booting stack must not alert: %+v", s)
	}
	observe(tr, down, c.now)
	if status(tr, c.add(Correlation), "stack|1|1") != notify.StatusProblem {
		t.Fatal("a stack cable that stays down must alert")
	}
	observe(tr, up, c.now)
	if status(tr, c.add(RecoverStable), "stack|1|1") != notify.StatusOK {
		t.Fatal("not recovered")
	}
}

func TestDuplicateIPRecoversAfterALongQuiet(t *testing.T) {
	tr := NewTracker()
	c := &clock{time.Unix(1_800_000_000, 0)}
	line := "%IP-4-DUPADDR: Duplicate address 192.0.2.1 on Vlan100, sourced by 0011.2233.4455"
	observe(tr, line, c.now)
	observe(tr, line, c.add(5*time.Minute))
	if s := tr.Signals(ws, c.add(QuietDuplicateIP-time.Second), nil); len(s) != 1 || s[0].Status != notify.StatusProblem || s[0].Detail["ip"] != "192.0.2.1" {
		t.Fatalf("got %+v", s)
	}
	if status(tr, c.add(time.Second), "duplicate_ip|192.0.2.1") != notify.StatusOK {
		t.Fatal("not recovered")
	}
}

// A model that never logs the end must not keep an alert open for ever, and
// silence must not be reported as a recovery either.
func TestHardwareEventWithoutRecoveryMessageIsDropped(t *testing.T) {
	tr := NewTracker()
	c := &clock{time.Unix(1_800_000_000, 0)}
	observe(tr, "%PLATFORM_ENV-1-FAN: Faulty fan detected", c.now)
	if status(tr, c.add(maxUntilCleared-time.Second), "fan||") != notify.StatusProblem {
		t.Fatal("dropped too early")
	}
	if s := tr.Signals(ws, c.add(time.Second), nil); len(s) != 0 {
		t.Fatalf("got %+v", s)
	}
}

func TestHardwareKindCanBeTurnedOff(t *testing.T) {
	tr := NewTracker()
	tr.Configure(ws, Config{Kinds: []string{KindMACFlap}})
	now := time.Unix(1_800_000_000, 0)
	observe(tr, "%PLATFORM_ENV-1-FAN: Faulty fan detected", now)
	if s := tr.Signals(ws, now, nil); len(s) != 0 {
		t.Fatalf("got %+v", s)
	}
}

// The port goes down again shortly before its recovery is due: the wait for
// a member message must not let the recovery through.
func TestStackPortDownAgainCancelsRecoveryAtOnce(t *testing.T) {
	tr := NewTracker()
	c := &clock{time.Unix(1_800_000_000, 0)}
	down := "%STACKMGR-6-STACK_LINK_CHANGE: Switch 1 R0/0: stack_mgr: Stack port 1 on Switch 1 is down"
	observe(tr, down, c.now)
	if status(tr, c.add(Correlation), "stack|1|1") != notify.StatusProblem {
		t.Fatal("not open")
	}
	observe(tr, "%STACKMGR-6-STACK_LINK_CHANGE: Switch 1 R0/0: stack_mgr: Stack port 1 on Switch 1 is up", c.now)
	observe(tr, down, c.add(RecoverStable-5*time.Second))
	for range 20 {
		if status(tr, c.add(time.Second), "stack|1|1") != notify.StatusProblem {
			t.Fatal("reported as recovered while the port is down")
		}
	}
}

// A numbered fault keeps the alert of the same supply open that the switch
// first reported without a number.
func TestNumberedRepeatCancelsRecoveryOfUnnumbered(t *testing.T) {
	tr := NewTracker()
	c := &clock{time.Unix(1_800_000_000, 0)}
	observe(tr, "%PLATFORM_ENV-1-FRU_PS_ACCESS: FRU Power Supply is not responding", c.now)
	observe(tr, "%PLATFORM_ENV-1-FRU_PS_SIGNAL_OK: POWER_GOOD signal on power supply 2 is restored", c.add(time.Second))
	observe(tr, "%PLATFORM_ENV-1-FRU_PS_SIGNAL_FAULTY: POWER_GOOD signal on power supply 2 is faulty", c.add(time.Minute))
	if status(tr, c.add(RecoverStable), "power_supply||") != notify.StatusProblem {
		t.Fatal("reported as recovered while the supply is faulty")
	}
}
