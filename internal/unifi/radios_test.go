package unifi

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

// What the controller says of an AP's radios is optional and its shape
// differs between versions: a value that cannot be read is left out.
func TestRadios(t *testing.T) {
	for _, c := range []struct{ raw, want string }{
		{`{"type":"uap","mac":"02:00:00:00:00:01","state":1,"uptime":3600,"radio_table_stats":[{"radio":"na","channel":44,"cu_total":31,"num_sta":9},{"radio":"ng","channel":"6","cu_total":"72","num_sta":3},{"radio":"6e","channel":37}]}`,
			"1h0m0s [{2.4 6 72 3} {5 44 31 9} {6 37 -1 0}]"},
		{`{"type":"uap","mac":"02:00:00:00:00:01","radio_table_stats":[{"radio":"na","channel":44,"cu_total":400},{"radio":"ad"},{}]}`, "0s [{5 44 -1 0}]"},
		{`{"type":"uap","mac":"02:00:00:00:00:01","radio_table_stats":{"na":1}}`, "0s []"},
		{`{"type":"uap","mac":"02:00:00:00:00:01"}`, "0s []"},
	} {
		var d device
		if err := json.Unmarshal([]byte(c.raw), &d); err != nil {
			t.Fatal(err)
		}
		a, ok := d.ap("default")
		if got := fmt.Sprint(a.Uptime.Round(time.Second), a.Radios); !ok || got != c.want {
			t.Errorf("%s: %s, want %s", c.raw, got, c.want)
		}
	}
	s, ok := station{MAC: "02:00:00:00:02:02", Radio: "na", Signal: -61}.station(nil)
	if !ok || s.Band != "5" {
		t.Fatalf("%+v", s)
	}
}
