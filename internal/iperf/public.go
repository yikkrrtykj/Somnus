package iperf

import "strings"

// Region is a group of public test servers. Name is its key; the page has
// the words.
type Region struct {
	Name    string   `json:"name"`
	Servers []Server `json:"servers"`
}

// Public servers: V1's (bigscreen/iperf-servers.json) and those of the
// public list github.com/R0GGER/public-iperf3-servers, which drops a server
// that is up less than 90 % of a month. Every one here answered a test on
// 2026-12-25; five of V1 no longer did and are left out. They need no
// configuration: a test is started by hand, by an operator.
var publicRegions = []Region{
	{"china", []Server{
		{"成都 Chengdu · 116.169.118.91", "116.169.118.91", "5201-5210"},
		{"福州 Fuzhou · 59.56.22.40", "59.56.22.40", "5201-5210"},
		{"南京 Nanjing · 114.230.93.99", "114.230.93.99", "5201-5210"},
		{"宁波 Ningbo · 122.228.230.122", "122.228.230.122", "5201-5210"},
		{"郑州 Zhengzhou · 123.53.44.221", "123.53.44.221", "5201-5210"},
	}},
	{"hongkong", []Server{
		{"Leaseweb · 10G", "speedtest.hkg12.hk.leaseweb.net", "5201-5210"},
		{"FDCservers · 2G", "lg-hkg.fdcservers.net", "5201-5202"},
		{"23.249.58.14 · 10G", "23.249.58.14", "30000"},
	}},
	{"taiwan", []Server{
		{"台北 Taipei · 189.25.98.63 · 10G", "189.25.98.63", "30001-30009"},
	}},
	{"singapore", []Server{
		{"Leaseweb · 10G", "speedtest.sin1.sg.leaseweb.net", "5201-5210"},
		{"OVH · 1G", "sgp.proof.ovh.net", "5201-5210"},
		{"176.23.128.102 · 10G", "176.23.128.102", "30002-30009"},
	}},
	{"japan", []Server{
		{"东京 Tokyo · Leaseweb · 10G", "speedtest.tyo11.jp.leaseweb.net", "5201-5210"},
	}},
	{"indonesia", []Server{
		{"Kediri · MyRepublic", "speedtest.tangerang2.myrepublic.net.id", "9205-9214"},
	}},
	{"asia", []Server{
		{"印度 Pune · 69.48.236.198 · 10G", "69.48.236.198", "30001-30009"},
		{"阿联酋 Dubai · 189.25.101.151 · 10G", "189.25.101.151", "30001-30009"},
		{"蒙古 Ulaanbaatar · Mobicom", "coverage1.mobicom.mn", "5201-5202"},
		{"乌兹别克斯坦 Tashkent · Uztelecom · 10G", "speedtest.uztelecom.uz", "5200-5209"},
	}},
	{"turkey", []Server{
		{"Istanbul · 69.48.237.66 · 10G", "69.48.237.66", "30001-30009"},
		{"Bursa · iperf.pendc.com · 10G", "iperf.pendc.com", "5201-5209"},
	}},
	{"world", []Server{
		{"澳大利亚 Sydney · Leaseweb · 10G", "speedtest.syd12.au.leaseweb.net", "5201-5210"},
		{"德国 Frankfurt · Leaseweb · 10G", "speedtest.fra1.de.leaseweb.net", "5201-5210"},
		{"美国 Los Angeles · Leaseweb · 10G", "speedtest.lax12.us.leaseweb.net", "5201-5210"},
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
