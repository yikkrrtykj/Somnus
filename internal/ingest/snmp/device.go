package snmp

import (
	"context"
	"net/netip"
	"time"
)

// Device is one conversation with one device. Two programs can hold it: this
// one (Session) and somnus-snmp (Somnus, probe/snmp). They ask the same
// questions in the same order and come to the same Report; which of them is
// in use is chosen on the System health page. It is not safe for concurrent
// use.
type Device interface {
	// Space spreads the requests of a run (Session.Space).
	Space(total time.Duration)
	// Collect runs c with the capabilities.
	Collect(ctx context.Context, c Collector, caps map[string]bool) Report
	// LateModel is the model of a device whose run r did not name one
	// (LateModel).
	LateModel(ctx context.Context, memo *Memo, r Report) string
	// Identity is what tells one kind of device from another.
	Identity(ctx context.Context) (SystemIdentity, error)
	// PortStates is the operational status of every port by its name; only a
	// complete read is returned.
	PortStates(ctx context.Context) (map[string]int, error)
	// PortErrors are the error counters of ports.
	PortErrors(ctx context.Context, ports []int) (map[int]PortErrors, error)
	// OperStatus is the ifOperStatus of ports; one the device does not answer
	// for is left out.
	OperStatus(ctx context.Context, ports []int) map[int]int
	// Links are what ports negotiated; one the device does not answer for is
	// left out.
	Links(ctx context.Context, ports []int) map[int]Link
	Usage() Usage
	Close() error
}

// Dialer opens a conversation. No packet is sent before the first question.
type Dialer func(ctx context.Context, target netip.AddrPort, cred Credentials, lim Limits) (Device, error)

// DialOwn has this program read the device.
func DialOwn(ctx context.Context, target netip.AddrPort, cred Credentials, lim Limits) (Device, error) {
	s, err := Dial(ctx, target, cred, lim)
	if err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Session) Collect(ctx context.Context, c Collector, caps map[string]bool) Report {
	return c.Collect(ctx, s, caps)
}

func (s *Session) LateModel(ctx context.Context, memo *Memo, r Report) string {
	return lateModel(ctx, memo, r, func(ctx context.Context) []EntityRow { return readModel(ctx, s) })
}

func (s *Session) PortStates(ctx context.Context) (map[string]int, error) {
	return PortOperStates(ctx, s)
}

func (s *Session) PortErrors(ctx context.Context, ports []int) (map[int]PortErrors, error) {
	return ReadPortErrors(ctx, s, ports)
}

// Link is what a port negotiated. SpeedMbps is 0 when the device does not say.
type Link struct {
	SpeedMbps  int
	HalfDuplex bool
}

var (
	oidIfHighSpeed      = mustOID("1.3.6.1.2.1.31.1.1.1.15") // Mbit/s
	oidDot3DuplexStatus = mustOID("1.3.6.1.2.1.10.7.2.1.19") // 1 unknown, 2 half, 3 full
)

func (s *Session) OperStatus(ctx context.Context, ports []int) map[int]int {
	oids := make([]OID, 0, len(ports))
	for _, i := range ports {
		oids = append(oids, instance(oidIfOperStatus, i))
	}
	got, _ := s.Get(ctx, oids)
	out := make(map[int]int, len(got))
	for n, i := range ports {
		if v, isInt := got[oids[n].String()].AsInt(); isInt && v >= 1 && v <= 7 {
			out[i] = int(v)
		}
	}
	return out
}

func (s *Session) Links(ctx context.Context, ports []int) map[int]Link {
	oids := make([]OID, 0, 2*len(ports))
	for _, i := range ports {
		oids = append(oids, instance(oidIfHighSpeed, i), instance(oidDot3DuplexStatus, i))
	}
	got, _ := s.Get(ctx, oids)
	out := map[int]Link{}
	for n, i := range ports {
		var l Link
		v, answered := got[oids[2*n].String()]
		if !answered {
			continue
		}
		if n, ok := v.AsInt(); ok && n > 0 && n <= 1_000_000 {
			l.SpeedMbps = int(n)
		}
		if n, ok := got[oids[2*n+1].String()].AsInt(); ok {
			l.HalfDuplex = n == 2
		}
		out[i] = l
	}
	return out
}
