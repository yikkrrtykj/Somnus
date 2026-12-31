package dhcp

import "testing"

// UI-R2-E: lease and ARP rows column by column, from IOS-XE (Catalyst
// 9300 / 3850 16.x, with State and Interface) and classic IOS 15 (no State
// / Interface) layouts. A client identifier becomes a MAC only when it is
// of hardware type 1 with six octets.

const iosXEBinding = `Bindings from all pools not associated with VRF:
IP address      Client-ID/              Lease expiration        Type       State      Interface
                Hardware address/
                User name
10.10.20.11     0100.5056.9a1b.2c       Dec 14 2026 10:00 AM    Automatic  Active     Vlan20
10.10.20.12     0063.6973.636f.2d30.    Infinite                Manual     Active     Unknown
                3030.632e.3239.6431.
                2e33.6132.302d.566c.
                3130
10.10.20.13     ff12.3456.7800.0100.    Dec 14 2026 09:58 PM    Automatic  Selecting  Vlan20
                0100.5056.9a1b.2d
10.10.20.14     0050.569a.1b2e          Dec 14 2026 11:00 AM    Automatic  Active     Vlan20
`

const ios15Binding = `IP address       Client-ID/              Lease expiration        Type
                 Hardware address/
                 User name
192.168.10.21    0100.1b21.3a4b.5c       Mar 02 2026 12:00 AM    Automatic
`

func TestParseCiscoBindingColumns(t *testing.T) {
	b := ParseCiscoBindings(iosXEBinding)
	if len(b) != 4 {
		t.Fatalf("rows: %+v", b)
	}
	first := b[0]
	if first.ClientID != "0100.5056.9a1b.2c" || first.MAC != "00:50:56:9a:1b:2c" || first.MACSource != "client_id_type1" ||
		first.Expires != "Dec 14 2026 10:00 AM" || first.Type != "Automatic" || first.State != "Active" || first.Interface != "Vlan20" {
		t.Fatalf("first: %+v", first)
	}
	// A text client identifier (wrapped over four lines) is joined and
	// never turned into a MAC.
	if b[1].ClientID != "0063.6973.636f.2d30.3030.632e.3239.6431.2e33.6132.302d.566c.3130" || b[1].MAC != "" || b[1].Expires != "Infinite" || b[1].Type != "Manual" {
		t.Fatalf("text client-id: %+v", b[1])
	}
	// A DUID-style identifier (type ff) is not a MAC either, even when its
	// tail looks like one.
	if b[2].MAC != "" || b[2].State != "Selecting" {
		t.Fatalf("duid: %+v", b[2])
	}
	// Six bare octets are an identifier without its hardware type: no
	// evidence that it is the client's MAC.
	if b[3].ClientID != "0050.569a.1b2e" || b[3].MAC != "" {
		t.Fatalf("bare octets: %+v", b[3])
	}
	// The row as read is kept for every row.
	for _, x := range b {
		if x.Detail == "" || x.IP == "" {
			t.Fatalf("detail lost: %+v", x)
		}
	}

	old := ParseCiscoBindings(ios15Binding)
	if len(old) != 1 || old[0].MAC != "00:1b:21:3a:4b:5c" || old[0].Type != "Automatic" || old[0].State != "" || old[0].Interface != "" {
		t.Fatalf("ios15: %+v", old)
	}
	// A row that does not read column by column keeps only its detail.
	odd := ParseCiscoBindings("10.0.0.9  something unexpected\n")
	if len(odd) != 1 || odd[0].Detail != "something unexpected" || odd[0].ClientID != "" || odd[0].MAC != "" {
		t.Fatalf("odd: %+v", odd)
	}
}

func TestParseCiscoARPColumns(t *testing.T) {
	a := ParseCiscoARP(`Protocol  Address          Age (min)  Hardware Addr   Type   Interface
Internet  10.10.20.1              -   00a3.d1ee.0041  ARPA   Vlan20
Internet  10.10.20.11             3   0050.569a.1b2c  ARPA   Vlan20
Internet  10.10.20.99             0   Incomplete      ARPA
`)
	if len(a) != 2 {
		t.Fatalf("rows: %+v", a)
	}
	if a[0].AgeMinutes != nil || a[0].MAC != "00:a3:d1:ee:00:41" || a[0].MACSource != "arp" || a[0].Interface != "Vlan20" {
		t.Fatalf("own: %+v", a[0])
	}
	if a[1].AgeMinutes == nil || *a[1].AgeMinutes != 3 || a[1].MAC != "00:50:56:9a:1b:2c" {
		t.Fatalf("neighbour: %+v", a[1])
	}
}

func TestMACFromClientID(t *testing.T) {
	for in, want := range map[string]string{
		"0100.5056.9a1b.2c":    "00:50:56:9a:1b:2c",
		"01:00:50:56:9a:1b:2c": "00:50:56:9a:1b:2c",
		"0050.569a.1b2c":       "",
		"0200.5056.9a1b.2c":    "",
		"0100.5056.9a1b.2c3":   "",
		"01zz.5056.9a1b.2c":    "",
	} {
		if got := MACFromClientID(in); got != want {
			t.Fatalf("%s: %q want %q", in, got, want)
		}
	}
}
