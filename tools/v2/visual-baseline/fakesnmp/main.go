// Command fakesnmp serves the visual baseline's synthetic switches over
// SNMP v2c on loopback (RC.4 R04): the B1 synthetic Cisco stack and access
// fixtures, plus an ARP entry on the stack that puts one game server
// (198.51.100.10) on a MAC the access switch learned on an edge port
// (Gi1/0/12). The other servers have no ARP or FDB evidence (the "cloud /
// remote" control). Synthetic data for screenshots only; it never answers
// for, or impersonates, a field device.
package main

import (
	"encoding/hex"
	"flag"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/gosnmp/gosnmp"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp/snmptest"
)

const sysUpTime = "1.3.6.1.2.1.1.3.0"

func load(dir, name string) map[string]snmptest.Value {
	f, err := os.Open(filepath.Join(dir, name))
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	t, err := snmptest.ParseSnmprec(f)
	if err != nil {
		log.Fatal(err)
	}
	return t
}

func main() {
	stackAddr := flag.String("stack", "127.0.0.2:16161", "stack agent address")
	accessAddr := flag.String("access", "127.0.0.3:16161", "access agent address")
	community := flag.String("community", "", "community (required)")
	fixtures := flag.String("fixtures", "fixtures/v2/b1-snmp", "directory of the synthetic snmprec fixtures")
	flag.Parse()
	if *community == "" {
		log.Fatal("community is required")
	}
	stack := load(*fixtures, "synthetic-cisco-stack.snmprec")
	// ipNetToMediaTable on Vlan40 (ifIndex 40): server → the MAC the access
	// switch learned on bridge port 12 (00:00:5e:00:53:2a, Gi1/0/12).
	mac, _ := hex.DecodeString("00005e00532a")
	stack["1.3.6.1.2.1.4.22.1.2.40.198.51.100.10"] = snmptest.Value{Type: gosnmp.OctetString, Value: mac}
	stack["1.3.6.1.2.1.4.22.1.4.40.198.51.100.10"] = snmptest.Value{Type: gosnmp.Integer, Value: 3}
	access := load(*fixtures, "synthetic-cisco-access.snmprec")
	a1, err := snmptest.Listen(*stackAddr, *community, stack)
	if err != nil {
		log.Fatal(err)
	}
	defer a1.Close()
	a2, err := snmptest.Listen(*accessAddr, *community, access)
	if err != nil {
		log.Fatal(err)
	}
	defer a2.Close()
	// sysUpTime advances with the wall clock, as on a running switch: a
	// frozen uptime moves the derived boot time forward and the collector
	// rightly reads each inventory cycle as a reboot (new boot epoch).
	start := time.Now()
	go func() {
		for range time.Tick(time.Second) {
			ticks := uint32(time.Since(start) / (10 * time.Millisecond))
			for _, x := range []struct {
				a *snmptest.Agent
				t map[string]snmptest.Value
			}{{a1, stack}, {a2, access}} {
				base := x.t[sysUpTime]
				t := make(map[string]snmptest.Value, len(x.t))
				for k, v := range x.t {
					t[k] = v
				}
				if b, ok := base.Value.(uint32); ok {
					t[sysUpTime] = snmptest.Value{Type: gosnmp.TimeTicks, Value: b + ticks}
				}
				x.a.SetTable(t)
			}
		}
	}()
	log.Printf("fakesnmp: stack %s access %s", a1.Addr(), a2.Addr())
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	<-sig
}
