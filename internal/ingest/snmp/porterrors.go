package snmp

import "context"

// The packets a port counted as errors, by kind (EtherLike-MIB). Received:
// alignment, fcs (checksum), too_long, internal_rx, symbol. Sent: late and
// excessive (collisions), carrier, internal_tx.
var portErrorKinds = []struct {
	kind   string
	column uint32
}{
	{"alignment", 2}, {"fcs", 3}, {"late", 8}, {"excessive", 9}, {"internal_tx", 10}, {"carrier", 11},
	{"too_long", 13}, {"internal_rx", 16}, {"symbol", 18},
}

var (
	oidIfInErrors  = OID{1, 3, 6, 1, 2, 1, 2, 2, 1, 14}
	oidIfOutErrors = OID{1, 3, 6, 1, 2, 1, 2, 2, 1, 20}
	oidDot3Entry   = OID{1, 3, 6, 1, 2, 1, 10, 7, 2, 1}
)

// PortErrors are the error counters of one port as they stand. Kinds has the
// ones the switch answers for.
type PortErrors struct {
	In, Out uint64
	Kinds   map[string]uint64
}

// ReadPortErrors GETs the error counters of the ports: one small request per
// port, never a walk. A port without ifInErrors is left out.
func ReadPortErrors(ctx context.Context, s *Session, ports []int) (map[int]PortErrors, error) {
	defer s.gentle()()
	out := map[int]PortErrors{}
	for _, p := range ports {
		at := func(base OID, tail ...uint32) OID { return append(append(OID(nil), base...), tail...) }
		in, sent := at(oidIfInErrors, uint32(p)), at(oidIfOutErrors, uint32(p))
		oids := []OID{in, sent}
		for _, k := range portErrorKinds {
			oids = append(oids, at(oidDot3Entry, k.column, uint32(p)))
		}
		got, err := s.Get(ctx, oids)
		if err != nil {
			return out, err
		}
		num := func(o OID) (uint64, bool) {
			v, ok := got[o.String()]
			if !ok {
				return 0, false
			}
			n, ok := v.AsInt()
			return uint64(max(n, 0)), ok && n >= 0
		}
		e := PortErrors{Kinds: map[string]uint64{}}
		var ok bool
		if e.In, ok = num(in); !ok {
			continue
		}
		e.Out, _ = num(sent)
		for i, k := range portErrorKinds {
			if n, ok := num(oids[i+2]); ok {
				e.Kinds[k.kind] = n
			}
		}
		out[p] = e
	}
	return out, nil
}
