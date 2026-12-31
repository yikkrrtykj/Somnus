package legacy

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestConfigGetsTheNamesOfToday(t *testing.T) {
	const old = `{"schema_version":2,"collection":{"credentials":{"v1-snmp":{"version":"2c","community_env":"MONITOR_V1_SNMP_COMMUNITY"},"v1-snmp-firewall":{"version":"2c"},"own":{"version":"2c","community_env":"X","community_file":"/etc/monitor-v2/snmp/core"}},
		"targets":[{"address":"192.0.2.1","credential":"v1-snmp","n":12345678901234567890},{"address":"192.0.2.2","credential":"v1-snmp-firewall"},{"address":"192.0.2.3","credential":"own"}],"discovery":{"credential":"v1-snmp"}},
		"infra":{"isp":{"capacity":[{"isp":"*","source":"v1_default"},{"isp":"a","source":"v1_port_speed"},{"isp":"b","source":"contract"}]}}}`
	const now = `{"schema_version":2,"collection":{"credentials":{"snmp":{"version":"2c","community_env":"SOMNUS_SNMP_COMMUNITY"},"snmp-firewall":{"version":"2c"},"own":{"version":"2c","community_env":"X","community_file":"/etc/somnus/snmp/core"}},
		"targets":[{"address":"192.0.2.1","credential":"snmp","n":12345678901234567890},{"address":"192.0.2.2","credential":"snmp-firewall"},{"address":"192.0.2.3","credential":"own"}],"discovery":{"credential":"snmp"}},
		"infra":{"isp":{"capacity":[{"isp":"*","source":"default"},{"isp":"a","source":"port_speed"},{"isp":"b","source":"contract"}]}}}`
	same := func(a, b string) bool {
		var x, y any
		return json.Unmarshal([]byte(a), &x) == nil && json.Unmarshal([]byte(b), &y) == nil && reflect.DeepEqual(x, y)
	}
	if got := string(Config([]byte(old))); !same(got, now) {
		t.Errorf("got %s", got)
	}
	for _, as := range []string{now, `{"a":1} {"v1-snmp":2}`, `{"v1-snmp`} {
		if got := string(Config([]byte(as))); got != as {
			t.Errorf("%s became %s", as, got)
		}
	}
	// The operator has a credential of that name: neither replaces the other.
	const both = `{"collection":{"credentials":{"v1-snmp":{"version":"2c"},"snmp":{"version":"1"}},"targets":[{"credential":"v1-snmp"},{"credential":"snmp"}]}}`
	if got := string(Config([]byte(both))); !same(got, both) {
		t.Errorf("got %s", got)
	}
}
