package snmp

import "time"

// FDBSnapshotDevice is the fresh part of one switch's cached table: what
// the last confirmed read showed, by stable port.
type FDBSnapshotDevice struct {
	Address   string
	DeviceID  string
	BootEpoch string
	ReadAt    time.Time
	Entries   []FDBSnapshotEntry
}

// FDBSnapshotEntry is one MAC on one port.
type FDBSnapshotEntry struct {
	MAC      string
	FDBID    int // the VLAN on most switches; 0: not known
	IfIndex  int
	PortID   string
	PortMACs int
	Seen     time.Time
}

// SnapshotWorkspace returns the fresh entries of every confirmed table of
// ws whose port is known. It reads the cache only; whether the device and
// port are still current is checked by the caller (collect.FDBTables).
func (c *FDBCache) SnapshotWorkspace(ws string, now time.Time) []FDBSnapshotDevice {
	c.mu.Lock()
	defer c.mu.Unlock()
	defer c.noteHeld(time.Now())
	var out []FDBSnapshotDevice
	for _, d := range c.devs {
		if d.ws != ws || !d.attr.Confirmed || now.Sub(d.readAt) > c.maxAge {
			continue
		}
		s := FDBSnapshotDevice{Address: d.address, DeviceID: d.attr.DeviceID, BootEpoch: d.attr.Epoch, ReadAt: d.readAt,
			Entries: make([]FDBSnapshotEntry, 0, len(d.entries))}
		for k, v := range d.entries {
			if v.port == "" || now.Sub(v.seen) > c.maxAge {
				continue
			}
			s.Entries = append(s.Entries, FDBSnapshotEntry{MAC: k.mac, FDBID: k.fid, IfIndex: v.ifIndex, PortID: v.port, PortMACs: d.perPort[v.ifIndex], Seen: v.seen})
		}
		out = append(out, s)
	}
	return out
}
