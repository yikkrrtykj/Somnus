package snmp

import (
	"context"
	"slices"
	"time"

	"github.com/gosnmp/gosnmp"
)

// togetherVars bounds the values one shared request asks for: about what a
// 1500 byte answer holds.
const togetherVars = 40

// walkTogether reads several columns of one table at once: each request
// asks for the next rows of all of them, so a small table takes a request
// or two instead of one or two for every column. The results are those of
// a Walk per column. nil: the columns have to be walked one by one, because
// their size is not known yet, one is over maxRows, or the agent does not
// answer such requests as RFC 3416 has it (it is not asked again until it
// restarts).
func (s *Session) walkTogether(ctx context.Context, cols []OID, maxRows int) []WalkResult {
	if s.mem == nil || s.mem.apart || s.sizes == nil || len(cols) < 2 {
		return nil
	}
	if maxRows <= 0 || maxRows > s.lim.MaxRowsPerWalk {
		maxRows = s.lim.MaxRowsPerWalk
	}
	for _, c := range cols {
		if n, ok := s.sizes[c.String()]; !ok || n > maxRows {
			return nil
		}
	}
	vars := togetherVars
	if s.reps < s.lim.MaxRepetitions { // gentle, or a tooBig answer
		vars = int(s.reps)
	}
	out, cursor := make([]WalkResult, len(cols)), slices.Clone(cols)
	open := make([]int, len(cols))
	for i := range cols {
		open[i] = i
	}
	for len(open) > 0 {
		// No more rows than the shortest open column is thought to have left.
		reps := max(1, vars/len(open))
		names := make([]string, len(open))
		for k, i := range open {
			size := s.sizes[cols[i].String()]
			if left := size + 1 + size/16 - len(out[i].Rows); left > 0 {
				reps = min(reps, left)
			}
			names[k] = "." + cursor[i].String()
		}
		pkt, err := s.send(ctx, func() (*gosnmp.SnmpPacket, error) { return s.g.GetBulk(names, 0, uint32(reps)) })
		if err != nil {
			for _, i := range open {
				out[i].Status, out[i].Err = WalkFailed, classify(ctx, err)
				delete(s.sizes, cols[i].String())
			}
			return out
		}
		if pkt.Error != gosnmp.NoError || len(pkt.Variables) == 0 || len(pkt.Variables) > reps*len(open) {
			s.mem.apart = true
			return nil
		}
		ended := make([]bool, len(cols))
		for k, p := range pkt.Variables {
			i := open[k%len(open)]
			v, err := convert(p)
			if err != nil {
				s.mem.apart = true
				return nil
			}
			if v.Kind == KindEndOfMibView {
				ended[i] = true
				continue
			}
			// Also past the end of a column: an answer that leaves out the
			// columns that ended puts the others in the wrong place.
			if v.OID.Compare(cursor[i]) <= 0 {
				s.mem.apart = true
				return nil
			}
			cursor[i] = v.OID
			if ended[i] = ended[i] || !v.OID.HasPrefix(cols[i]); ended[i] {
				continue
			}
			if len(out[i].Rows) >= maxRows {
				return nil
			}
			out[i].Rows = append(out[i].Rows, v)
		}
		open = slices.DeleteFunc(open, func(i int) bool {
			if ended[i] {
				out[i].Status = done(out[i].Rows)
				s.sizes[cols[i].String()] = len(out[i].Rows)
			}
			return ended[i]
		})
	}
	return out
}

// fixedTable is a table of columns that keep their values while the switch
// runs, such as the names of its interfaces.
type fixedTable struct {
	at time.Time
	table
}

// walkFixed is walkColumns for such columns: they are read again after
// memoHold, and at once when they do not answer for the rows in use now
// (complete), as after a VLAN interface was added.
func walkFixed(ctx context.Context, s *Session, complete func(table) bool, cols ...OID) table {
	if s.mem == nil {
		return walkColumns(ctx, s, 0, cols...)
	}
	key := cols[0].String()
	if f, ok := s.mem.fixed[key]; ok && held(f.at, time.Now(), memoHold) && complete(f.table) {
		return f.table
	}
	delete(s.mem.fixed, key)
	t := walkColumns(ctx, s, 0, cols...)
	if t.status == SectionComplete {
		s.mem.fixed[key] = fixedTable{time.Now(), t}
	}
	return t
}

// sameRows reports whether two tables have the same rows.
func sameRows(a, b table) bool {
	if len(a.rows) != len(b.rows) {
		return false
	}
	for idx := range a.rows {
		if b.rows[idx] == nil {
			return false
		}
	}
	return true
}
