package app

import (
	"strings"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/topology"
)

// lagSignals maps the aggregates of the topology view to alerts (V1
// interconnect_watcher.py): a problem when the aggregate or a member is
// down, OK when all are up, unknown while a state was not read. sigs are
// the Ping signals of the same evaluation; valid is false once the view
// is too old to be current.
//
// Port-channels are configured before the cables are in, and with more
// members than cables: up tells which aggregates and members were ever up,
// and only those are watched. One shut down on the switch is not either.
//
// Two things V1 did not need, because it only watched the core: a cable is
// seen from both ends, so of two aggregates that face each other only the
// end nearer the core alerts; and an aggregate to a switch that is itself
// offline is covered by that switch's own card.
func lagSignals(pub *topology.Published, sigs []notify.Signal, valid bool, up lagUp) []notify.Signal {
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
	status, watched := make([]notify.Status, len(pub.LAGs)), make([][]topology.LAGMember, len(pub.LAGs))
	for i, l := range pub.LAGs {
		status[i], watched[i] = lagStatus(l, up)
		if !valid {
			status[i] = notify.StatusUnknown
		}
		broken[l.Port] = status[i] == notify.StatusProblem
	}
	out := make([]notify.Signal, 0, len(pub.LAGs))
	for i, l := range pub.LAGs {
		var down, up []string
		for _, m := range watched[i] {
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

// lagUp tells whether a member was ever up in the aggregate; member "" is
// the aggregate itself.
type lagUp func(aggregate, member string) bool

// lagStatus is the state of l and the members it depends on.
func lagStatus(l topology.LAG, up lagUp) (notify.Status, []topology.LAGMember) {
	if l.AdminDown || l.Status != "up" && !up(l.Port, "") {
		return notify.StatusVoid, nil
	}
	var watched []topology.LAGMember
	unknown := l.Status != "up" && l.Status != "down"
	down := l.Status == "down"
	for _, m := range l.Members {
		if m.AdminDown || m.Status != "up" && !up(l.Port, m.Port) {
			continue
		}
		watched = append(watched, m)
		switch m.Status {
		case "up":
		case "down":
			down = true
		default:
			unknown = true
		}
	}
	switch {
	case len(watched) == 0:
		return notify.StatusVoid, nil
	case unknown:
		return notify.StatusUnknown, watched
	case down:
		return notify.StatusProblem, watched
	}
	return notify.StatusOK, watched
}

// The names of a port-channel and of a member in the list of what was up.
const (
	lagJob       = "lag"
	lagMemberJob = "lag-member"
)

// networkLAGs are the port-channel signals of ws; what is up now is
// remembered, also over a restart.
func (a *App) networkLAGs(ws string, pub *topology.Published, sigs []notify.Signal, valid bool) []notify.Signal {
	if valid {
		var seen []infra.GatewayTarget
		for _, l := range pub.LAGs {
			if l.Status == "up" {
				seen = append(seen, infra.GatewayTarget{Job: lagJob, Address: l.Port})
			}
			for _, m := range l.Members {
				if m.Status == "up" {
					seen = append(seen, infra.GatewayTarget{Job: lagMemberJob, Address: l.Port + "|" + m.Port})
				}
			}
		}
		if err := a.LAGUp.Mark(ws, seen); err != nil {
			a.Logger.Warn("port-channels that were up not saved; retried", "workspace", ws, "error", err.Error())
		}
	}
	return lagSignals(pub, sigs, valid, func(aggregate, member string) bool {
		if member == "" {
			return a.LAGUp.Seen(ws, lagJob, aggregate)
		}
		return a.LAGUp.Seen(ws, lagMemberJob, aggregate+"|"+member)
	})
}

// nearerCore tells whether l is the end that reports for both.
func nearerCore(l topology.LAG, role map[string]string) bool {
	if a, b := role[l.Device] == "core", role[l.Peer] == "core"; a != b {
		return a
	}
	return l.Port < l.PeerPort
}
