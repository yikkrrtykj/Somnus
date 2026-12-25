package iperf

import "strings"

// Region is a group of public test servers. Name is its key; the page has
// the words.
type Region struct {
	Name    string   `json:"name"`
	Servers []Server `json:"servers"`
}

// Public servers, as V1 offers them (bigscreen/iperf-servers.json). They
// need no configuration: a test is started by hand, by an operator.
var publicRegions = []Region{
	{"hongkong", []Server{
		{"Leaseweb · 10G", "speedtest.hkg12.hk.leaseweb.net", "5201-5210"},
		{"23.249.58.14 · 10G", "23.249.58.14", "30000"},
		{"84.17.57.129 · 2×10G", "84.17.57.129", "5201"},
	}},
	{"singapore", []Server{
		{"Leaseweb · 10G", "speedtest.sin1.sg.leaseweb.net", "5201-5210"},
		{"OVH · 1G", "sgp.proof.ovh.net", "5201-5210"},
		{"96.45.38.22 · 10G", "96.45.38.22", "30000"},
		{"89.187.162.1 · 2×10G", "89.187.162.1", "5201"},
	}},
	{"istanbul", []Server{
		{"69.48.237.66 · 10G", "69.48.237.66", "30000"},
		{"156.146.52.1 · 2×10G", "156.146.52.1", "5201"},
		{"Bursa · iperf.pendc.com · 10G", "iperf.pendc.com", "5201-5209"},
	}},
	{"indonesia", []Server{
		{"Curug · iperf.scbd.net.id · 1G", "iperf.scbd.net.id", "5201-5209"},
		{"Kediri · MyRepublic", "speedtest.tangerang2.myrepublic.net.id", "9200-9209"},
	}},
}

// PublicRegions are the public servers by region.
func PublicRegions() []Region { return publicRegions }

func publicServer(host string) (Server, bool) {
	for _, r := range publicRegions {
		for _, s := range r.Servers {
			if strings.EqualFold(s.Server, host) {
				return s, true
			}
		}
	}
	return Server{}, false
}
