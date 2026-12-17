package dhcp

import "testing"

func BenchmarkParseCiscoPools(b *testing.B) {
	text := section(fixture(b, "c3850_dhcp_pool_sanitized.txt"), "show ip dhcp pool")
	b.ReportAllocs()
	for b.Loop() {
		ParseCiscoPools(text)
	}
}

func BenchmarkParseCiscoStatistics(b *testing.B) {
	text := section(fixture(b, "c3850_dhcp_aux_sanitized.txt"), "show ip dhcp server statistics")
	b.ReportAllocs()
	for b.Loop() {
		ParseCiscoStatistics(text)
	}
}
