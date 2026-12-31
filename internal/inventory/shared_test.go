package inventory_test

import (
	"database/sql"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/identity"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/inventory"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/storage"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
)

// Two WS-C2960X answer with one LLDP chassis ID (sharedChassis) and, in releases up
// to 2.2.5, with no serial.
const sharedChassis = "02:00:00:00:29:60"

type neighbour struct{ port, address, name, remotePort string }

// sw is one switch as it answers its readings.
type sw struct {
	address, name, serial, chassis string
	foreign                        bool // the chassis ID is not its own (snmp.LLDPChassis)
	links                          []neighbour
}

func (s sw) observation(at time.Time) identity.Observation {
	o := identity.Observation{ObservedAt: at, Source: "snmp", ManagementAddress: s.address, Hostname: s.name,
		SysObjectID: "1.3.6.1.4.1.9.1.1208", Vendor: "cisco", Serial: s.serial, SerialInStack: true, BootEpoch: "b", Kind: "switch", Role: "access",
		CompleteInterfaces: true}
	if s.chassis != "" {
		o.ChassisID, o.ChassisIDSubtype, o.ChassisVerified = s.chassis, identity.ChassisSubtypeMAC, !s.foreign
	}
	for i, n := range []string{"Gi0/7", "Gi1/0/23", "Gi1/0/24", "Gi1/0/25", "Te1/1/6", "Te2/1/5"} {
		o.Interfaces = append(o.Interfaces, itf(i+1, n, 6))
	}
	return o
}

type floor struct {
	t    *testing.T
	repo *inventory.Repository
	db   *storage.Store
	at   time.Time
}

// read reads every switch in turn, half a minute apart, once per five minutes.
func (f *floor) read(rounds int, switches ...*sw) {
	f.t.Helper()
	for range rounds {
		start := f.at
		for i, s := range switches {
			now := start.Add(time.Duration(i) * 30 * time.Second)
			res := ingest(f.t, f.repo, "ws-a", s.observation(now))
			if res.Disposition == inventory.DispositionIsolated {
				continue
			}
			for _, n := range s.links {
				if _, err := f.repo.IngestLink(ctx, "ws-a", inventory.LinkObservation{ObservedAt: now, Source: "cdp",
					LocalDeviceID: res.Decision.DeviceID, LocalPort: n.port, RemoteAddress: n.address, RemoteName: n.name,
					RemotePort: n.remotePort, HoldTime: 11 * time.Minute}); err != nil {
					f.t.Fatal(err)
				}
			}
		}
		f.at = start.Add(5 * time.Minute)
	}
}

// devices are the names of the devices that hold an address, by address.
func (f *floor) devices() map[string]string {
	f.t.Helper()
	list, err := allDevices(f.t, f.repo, "ws-a")
	if err != nil {
		f.t.Fatal(err)
	}
	out := map[string]string{}
	for _, d := range list {
		if a := activeAddress(d); a != "" {
			out[a] = d.DisplayName + " " + d.IdentityState
		}
	}
	return out
}

func (f *floor) links() []string {
	f.t.Helper()
	if _, err := f.repo.ExpireLinks(ctx, "ws-a", f.at); err != nil {
		f.t.Fatal(err)
	}
	var out []string
	err := f.db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT a.display_name, pa.display_name, b.display_name, pb.display_name FROM links l
			JOIN ports pa ON pa.id=l.a_port_id JOIN devices a ON a.id=l.a_device_id JOIN ports pb ON pb.id=l.b_port_id JOIN devices b ON b.id=l.b_device_id
			WHERE l.state='active'`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var a, pa, b, pb string
			if err := rows.Scan(&a, &pa, &b, &pb); err != nil {
				return err
			}
			ends := []string{a + " " + pa, b + " " + pb}
			slices.Sort(ends)
			out = append(out, strings.Join(ends, " - "))
		}
		return rows.Err()
	})
	if err != nil {
		f.t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

func (f *floor) renames() int {
	n := 0
	for _, k := range eventKinds(f.t, f.repo, "ws-a") {
		if k == "hostname_changed" {
			n++
		}
	}
	return n
}

func TestReplacedSwitchWithTheChassisIDOfAnother(t *testing.T) {
	for _, reads := range []string{"no serials", "serials", "serials and base addresses"} {
		t.Run(reads, func(t *testing.T) {
			serials, foreign := reads != "no serials", reads == "serials and base addresses"
			repo, db := setup(t)
			f := &floor{t: t, repo: repo, db: db, at: testutil.Clock(0)}
			core := &sw{address: "192.0.2.1", name: "core", serial: "FOC0000C0RE", links: []neighbour{
				{"Te1/1/6", "192.0.2.25", "FOH-24P", "Gi1/0/25"}, {"Te2/1/5", "192.0.2.33", "office-2", "Gi0/7"}}}
			foh := &sw{address: "192.0.2.25", name: "FOH-24P", chassis: sharedChassis, foreign: foreign, links: []neighbour{{"Gi1/0/25", "192.0.2.1", "core", "Te1/1/6"}}}
			old := &sw{address: "192.0.2.33", name: "office-2", serial: "FOC0000V1P0", links: []neighbour{{"Gi0/7", "192.0.2.1", "core", "Te2/1/5"}}}
			if serials {
				foh.serial = "FCW00000F0H"
			}
			f.read(4, core, foh, old)

			// office-2 becomes vip, a new switch takes its place and name, and
			// vip moves behind it.
			old.address, old.name, old.links = "192.0.2.34", "vip", []neighbour{{"Gi0/7", "192.0.2.33", "office-2", "Gi1/0/23"}}
			fresh := &sw{address: "192.0.2.33", name: "office-2", chassis: sharedChassis, foreign: foreign, links: []neighbour{
				{"Gi1/0/25", "192.0.2.1", "core", "Te2/1/5"}, {"Gi1/0/23", "192.0.2.34", "vip", "Gi0/7"}}}
			if serials {
				fresh.serial = "FCW0000F1C2"
			}
			core.links[1].remotePort = "Gi1/0/25"
			f.read(1, core, foh, fresh, old)
			if !serials {
				f.read(1, core, foh, fresh, old) // one more reading of each tells them apart
			}
			f.read(1, core, foh, fresh, old)
			want := map[string]string{"192.0.2.1": "core verified", "192.0.2.25": "FOH-24P verified", "192.0.2.33": "office-2 verified", "192.0.2.34": "vip verified"}
			for range 6 {
				if got := f.devices(); !maps.Equal(got, want) {
					t.Fatalf("devices = %v", got)
				}
				f.read(1, core, foh, fresh, old)
			}
			wantLinks := []string{"FOH-24P Gi1/0/25 - core Te1/1/6", "core Te2/1/5 - office-2 Gi1/0/25", "office-2 Gi1/0/23 - vip Gi0/7"}
			if got := f.links(); !slices.Equal(got, wantLinks) {
				t.Fatalf("links = %q", got)
			}
			if n := f.renames(); n != 1 {
				t.Fatalf("office-2 became vip once, recorded %d times", n)
			}
			if list, _ := allReviews(t, repo, "ws-a"); len(list) != 0 {
				t.Fatalf("nothing is left for a person: %+v", list)
			}
		})
	}
}

// What 2.2.5 made one device of comes apart by itself: whichever of the two
// it was read as last, both are there after two readings of each, each with
// its own ports' cables.
func TestTwoSwitchesRecordedAsOneComeApart(t *testing.T) {
	for _, c := range []struct {
		last     int
		upgraded bool // to a version that reads the serial and the base address
	}{{0, false}, {1, false}, {0, true}, {1, true}} {
		t.Run(fmt.Sprintf("%+v", c), func(t *testing.T) {
			repo, db := setup(t)
			f := &floor{t: t, repo: repo, db: db, at: testutil.Clock(0)}
			core := &sw{address: "192.0.2.1", name: "core", serial: "FOC0000C0RE", links: []neighbour{
				{"Te1/1/6", "192.0.2.25", "FOH-24P", "Gi1/0/25"}, {"Te2/1/5", "192.0.2.33", "office-2", "Gi1/0/25"}}}
			vip := &sw{address: "192.0.2.34", name: "vip", serial: "FOC0000V1P0", links: []neighbour{{"Gi0/7", "192.0.2.33", "office-2", "Gi1/0/23"}}}
			foh := &sw{address: "192.0.2.25", name: "FOH-24P", chassis: sharedChassis, links: []neighbour{{"Gi1/0/25", "192.0.2.1", "core", "Te1/1/6"}}}
			office := &sw{address: "192.0.2.33", name: "office-2", chassis: sharedChassis, links: []neighbour{
				{"Gi1/0/25", "192.0.2.1", "core", "Te2/1/5"}, {"Gi1/0/23", "192.0.2.34", "vip", "Gi0/7"}}}
			// The one device has the cables of both.
			one := *[]*sw{foh, office}[c.last]
			one.links = slices.Concat(foh.links, office.links[1:])
			f.read(2, core, &one, vip)
			numbered := func() {
				foh.serial, office.serial, foh.foreign, office.foreign = "FCW00000F0H", "FCW0000F1C2", c.upgraded, c.upgraded
			}
			if c.upgraded {
				// One reading of each is enough; the cables follow.
				numbered()
				f.read(1, core, foh, office, vip)
				if got := f.devices(); len(got) != 4 {
					t.Fatalf("devices after one reading = %v", got)
				}
			}
			f.read(3, core, foh, office, vip)
			want := map[string]string{"192.0.2.1": "core verified", "192.0.2.25": "FOH-24P verified", "192.0.2.33": "office-2 verified", "192.0.2.34": "vip verified"}
			if got := f.devices(); !maps.Equal(got, want) {
				t.Fatalf("devices = %v", got)
			}
			wantLinks := []string{"FOH-24P Gi1/0/25 - core Te1/1/6", "core Te2/1/5 - office-2 Gi1/0/25", "office-2 Gi1/0/23 - vip Gi0/7"}
			if got := f.links(); !slices.Equal(got, wantLinks) {
				t.Fatalf("links = %q", got)
			}
			if n := f.renames(); n != 0 {
				t.Fatalf("nobody was renamed, recorded %d times", n)
			}
			// They report serials too: the same devices.
			numbered()
			f.read(2, core, foh, office, vip)
			if got := f.devices(); !maps.Equal(got, want) {
				t.Fatalf("devices with serials = %v", got)
			}
			// A new address for one of them, with its name: still that one.
			office.address, core.links[1].address, vip.links[0].address = "192.0.2.35", "192.0.2.35", "192.0.2.35"
			f.read(1, core, foh, office, vip)
			delete(want, "192.0.2.33")
			want["192.0.2.35"] = "office-2 verified"
			if got := f.devices(); !maps.Equal(got, want) {
				t.Fatalf("devices after the move = %v", got)
			}
		})
	}
}

// A device that gets another address and name at once is the same one: when
// its old address stays silent, after GoneAfter.
func TestMovedAndRenamedAtOnceIsOneDevice(t *testing.T) {
	repo, db := setup(t)
	f := &floor{t: t, repo: repo, db: db, at: testutil.Clock(0)}
	s := &sw{address: "192.0.2.40", name: "stage-a", chassis: sharedChassis}
	f.read(2, s)
	id := ingest(t, repo, "ws-a", s.observation(f.at.Add(-time.Minute))).Decision.DeviceID
	s.address, s.name = "192.0.2.41", "stage-b"
	f.read(4, s)
	if got := f.devices(); !maps.Equal(got, map[string]string{"192.0.2.41": "stage-b verified"}) {
		t.Fatalf("devices = %v", got)
	}
	if d := device(t, repo, "ws-a", id); activeAddress(d) != "192.0.2.41" || f.renames() != 1 {
		t.Fatalf("device = %+v, renamed %d times", d, f.renames())
	}
}

// A 2960X in place of another, with its address, name and chassis ID: the
// serial tells, and nobody has to confirm it.
func TestSpareWithTheSameChassisIDIsAnotherDevice(t *testing.T) {
	repo, db := setup(t)
	f := &floor{t: t, repo: repo, db: db, at: testutil.Clock(0)}
	s := &sw{address: "192.0.2.40", name: "stage-a", serial: "FCW00000F0H", chassis: sharedChassis, foreign: true}
	f.read(2, s)
	before, _ := allDevices(t, repo, "ws-a")
	s.serial = "FCW0000F1C2"
	f.read(1, s)
	after, _ := allDevices(t, repo, "ws-a")
	if len(before) != 1 || len(after) != 2 || len(f.devices()) != 1 {
		t.Fatalf("before %d, after %d, at an address %v", len(before), len(after), f.devices())
	}
}

// Switches 2.2.5 read without a serial: with a chassis ID that is their own,
// one that is not but that nobody else has, and none at all. Each stays the
// device it was when its serial is read, when the chassis ID changes at a
// restart and when it is renamed, and nobody has to confirm it.
func TestSwitchesGainTheirSerial(t *testing.T) {
	for name, chassis := range map[string]string{"own": "02:00:00:00:00:14", "not its own": "02:00:00:a1:03:1c", "none": ""} {
		t.Run(name, func(t *testing.T) {
			repo, db := setup(t)
			f := &floor{t: t, repo: repo, db: db, at: testutil.Clock(0)}
			s := &sw{address: "192.0.2.14", name: "stage4", chassis: chassis}
			f.read(2, s)
			s.serial, s.foreign = "FCW00000F0H", name == "not its own"
			f.read(1, s)
			if s.foreign {
				s.chassis = "02:00:00:a1:03:1d"
				f.read(1, s)
			}
			s.name = "stage5"
			f.read(2, s)
			list, _ := allDevices(t, repo, "ws-a")
			if len(list) != 1 || !maps.Equal(f.devices(), map[string]string{"192.0.2.14": "stage5 verified"}) || f.renames() != 1 {
				t.Fatalf("%d devices, %v, renamed %d times", len(list), f.devices(), f.renames())
			}
			if reviews, _ := allReviews(t, repo, "ws-a"); len(reviews) != 0 {
				t.Fatalf("reviews: %+v", reviews)
			}
		})
	}
}
