package incident

import (
	"cmp"
	"slices"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// Net is the cabling as it is known now: which device leads each one to the
// core, and by which ports.
type Net struct {
	Name map[string]string
	// Up is the next device on the way to the core.
	Up map[string]string
	// UpPorts are the ports of that next device the cables are in.
	UpPorts map[string][]Port
	// Switch is the switch an AP was last seen on, by its address.
	Switch map[string]string
}

// Port is a port by the device and the name it has there.
type Port struct {
	DeviceID string `json:"device_id"`
	PortID   string `json:"port_id"`
	Name     string `json:"name"`
}

// apNode marks the node of an AP: APs are no part of the backbone and are
// known by their address.
const apNode = "ap:"

// APNode is the node of the AP at an address.
func APNode(address string) string { return apNode + address }

// node is what an alert is about in the cabling, "" when it is no part of it.
func (n Net) node(e notify.Event) string {
	if e.Category == notify.CategoryAPICMP {
		return APNode(e.Detail[notify.DetailAddress])
	}
	return e.Detail[notify.DetailDeviceID]
}

func (n Net) up(id string) string {
	if len(id) > len(apNode) && id[:len(apNode)] == apNode {
		return n.Switch[id[len(apNode):]]
	}
	return n.Up[id]
}

// maxDepth bounds the walk to the core.
const maxDepth = 32

// Above reports whether a is on the way from b to the core.
func (n Net) Above(a, b string) bool {
	for i := 0; i < maxDepth && b != ""; i++ {
		if b = n.up(b); b != "" && b == a {
			return true
		}
	}
	return false
}

// Below are the devices whose way to the core leads over id, by name.
func (n Net) Below(id string) []string {
	var out []string
	for d := range n.Name {
		if d != id && n.Above(id, d) {
			out = append(out, d)
		}
	}
	slices.SortFunc(out, func(a, b string) int { return cmp.Or(cmp.Compare(n.Name[a], n.Name[b]), cmp.Compare(a, b)) })
	return out
}

// Together is how far apart the alerts of one group begin at most. They
// happened at the same time; that one caused the other is not said.
const Together = 60 * time.Second

// Group is one or more alerts of the same device, or of devices one of which
// leads the other to the core, that began at the same time.
type Group struct {
	// ID is its first alert.
	ID       string `json:"id"`
	Subject  string `json:"subject"`
	Category string `json:"category"`
	Line     bool   `json:"line,omitempty"` // of an Internet line
	DeviceID string `json:"device_id,omitempty"`
	Since    string `json:"since"`
	// Until is when the last of them ended, "" while one is open.
	Until   string   `json:"until,omitempty"`
	Alerts  []string `json:"alerts"`
	Outage  bool     `json:"outage"`
	Seconds float64  `json:"seconds"`
}

func isLine(e notify.Event) bool {
	return e.Category == notify.CategoryInfra && e.Detail[notify.DetailClass] == notify.ClassISP
}

func since(e notify.Event) time.Time {
	t, _ := timefmt.Parse(e.ProblemSince)
	return t
}

func until(e notify.Event, now time.Time) time.Time {
	if e.ResolvedAt == nil {
		return now
	}
	t, _ := timefmt.Parse(*e.ResolvedAt)
	return t
}

// Groups puts the alerts that belong together into groups, the newest first.
// The first alert of a group stands for it: of those that began within the
// same moment, the one nearest to the core.
func Groups(events []notify.Event, net Net, now time.Time) []Group {
	events = slices.Clone(events)
	slices.SortStableFunc(events, func(a, b notify.Event) int {
		return cmp.Or(cmp.Compare(a.ProblemSince, b.ProblemSince), cmp.Compare(a.ID, b.ID))
	})
	root := make([]int, len(events))
	for i := range root {
		root[i] = i
	}
	find := func(i int) int {
		for root[i] != i {
			i = root[i]
		}
		return i
	}
	for i, a := range events {
		na := net.node(a)
		for j := i + 1; j < len(events) && since(events[j]).Sub(since(a)) <= Together; j++ {
			nb := net.node(events[j])
			if na != "" && nb != "" && (na == nb || net.Above(na, nb) || net.Above(nb, na)) || na == "" && a.Subject == events[j].Subject && a.Category == notify.CategoryInfra && events[j].Category == notify.CategoryWANData {
				if ri, rj := find(i), find(j); ri != rj {
					root[max(ri, rj)] = min(ri, rj)
				}
			}
		}
	}
	members := map[int][]notify.Event{}
	for i, e := range events {
		members[find(i)] = append(members[find(i)], e)
	}
	out := make([]Group, 0, len(members))
	for _, list := range members {
		first := list[0]
		head := first
		for _, e := range list[1:] {
			if a, b := net.node(e), net.node(head); a != "" && b != "" && net.Above(a, b) {
				head = e
			}
		}
		g := Group{ID: first.ID, Subject: head.Subject, Category: head.Category, Line: isLine(head), DeviceID: head.Detail[notify.DetailDeviceID], Since: first.ProblemSince}
		open := false
		end := since(first)
		for _, e := range list {
			g.Alerts = append(g.Alerts, e.ID)
			g.Outage = g.Outage || IsOutage(e)
			open = open || e.ResolvedAt == nil
			if t := until(e, now); t.After(end) {
				end = t
			}
		}
		if !open {
			g.Until = timefmt.Format(end)
		}
		g.Seconds = max(0, end.Sub(since(first)).Seconds())
		out = append(out, g)
	}
	slices.SortFunc(out, func(a, b Group) int { return cmp.Or(cmp.Compare(b.Since, a.Since), cmp.Compare(a.ID, b.ID)) })
	return out
}
