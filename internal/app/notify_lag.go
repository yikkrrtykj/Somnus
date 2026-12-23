package app

import (
	"strings"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/topology"
)

// lagSignals maps the aggregates of the topology view to alerts (V1
// interconnect_watcher.py): a problem when the aggregate or any member is
// down, OK when all are up, unknown while a state was not read. sigs are
// the Ping signals of the same evaluation; valid is false once the view
// is too old to be current.
//
// Two things V1 did not need, because it only watched the core: a cable is
// seen from both ends, so of two aggregates that face each other only the
// end nearer the core alerts; and an aggregate to a switch that is itself
// offline is covered by that switch's own card.
func lagSignals(pub *topology.Published, sigs []notify.Signal, valid bool) []notify.Signal {
	offline := map[string]bool{}
	for _, s := range sigs {
		id := s.Detail["device_id"]
		if id == "" || s.Class != notify.ClassDevice {
			continue
		}
		if s.Status == notify.StatusOK {
			offline[id] = false
		} else if _, seen := offline[id]; !seen && s.Status == notify.StatusProblem {
			offline[id] = true
		}
	}
	role := map[string]string{}
	for _, n := range pub.Nodes {
		role[n.ID] = n.Role
	}
	broken := map[string]bool{}
	status := make([]notify.Status, len(pub.LAGs))
	for i, l := range pub.LAGs {
		status[i] = lagStatus(l)
		if !valid {
			status[i] = notify.StatusUnknown
		}
		broken[l.Port] = status[i] == notify.StatusProblem
	}
	out := make([]notify.Signal, 0, len(pub.LAGs))
	for i, l := range pub.LAGs {
		var down, up []string
		for _, m := range l.Members {
			switch m.Status {
			case "up":
				up = append(up, m.Name)
			case "down":
				down = append(down, m.Name)
			}
		}
		detail := map[string]string{notify.DetailAddress: l.Address, "device_id": l.Device, "port": l.Name, "aggregate": l.Status,
			"down_ports": strings.Join(down, "、"), "up_ports": strings.Join(up, "、"), "peer_device": l.PeerName}
		s := notify.Signal{Key: notify.CategoryNetwork + ":lag:" + l.Port, Category: notify.CategoryNetwork, Class: notify.ClassNetLAG,
			Subject: l.DeviceName, Status: status[i], Detail: detail}
		if s.Status == notify.StatusProblem && (offline[l.Peer] || broken[l.PeerPort] && !nearerCore(l, role)) {
			s.Suppressed = true
		}
		out = append(out, s)
	}
	return out
}

func lagStatus(l topology.LAG) notify.Status {
	unknown := l.Status != "up" && l.Status != "down"
	down := l.Status == "down"
	for _, m := range l.Members {
		switch m.Status {
		case "up":
		case "down":
			down = true
		default:
			unknown = true
		}
	}
	switch {
	case unknown:
		return notify.StatusUnknown
	case down:
		return notify.StatusProblem
	}
	return notify.StatusOK
}

// nearerCore tells whether l is the end that reports for both.
func nearerCore(l topology.LAG, role map[string]string) bool {
	if a, b := role[l.Device] == "core", role[l.Peer] == "core"; a != b {
		return a
	}
	return l.Port < l.PeerPort
}
