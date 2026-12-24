package app

import (
	"context"
	"path/filepath"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/httpapi"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/porterrors"
)

const (
	// errorsTick is shorter than the minute over which the rates are taken,
	// so no error is missed.
	errorsTick = 20 * time.Second
	// errorsTimeout bounds the read of one switch.
	errorsTimeout = 10 * time.Second
)

func (a *App) dataFile(name string) string {
	if a.Config.DataDir == "" {
		return ""
	}
	return filepath.Join(a.Config.DataDir, name)
}

// watchErrors reads what kind of errors the ports count that count some.
func (p *ports) watchErrors(ctx context.Context) {
	t := time.NewTicker(errorsTick)
	defer t.Stop()
	defer func() { _ = p.Errors.Save(time.Now(), true) }()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			list, err := p.active(ctx)
			if err != nil {
				continue
			}
			for _, ws := range list {
				p.readErrors(ctx, ws, now)
			}
			if err := p.Errors.Save(now, false); err != nil {
				p.app.Logger.Warn("port error kinds not saved", "error", err.Error())
			}
		}
	}
}

func (p *ports) readErrors(ctx context.Context, ws string, now time.Time) {
	loads := p.loads(ws)
	for id, l := range loads {
		if l.Kind != "physical" || l.Index == nil {
			continue
		}
		if m := l.Current(now); m != nil && (m.InErrors != nil && *m.InErrors > 0 || m.OutErrors != nil && *m.OutErrors > 0) {
			p.Errors.Seen(ws, l.Address, id, now)
		}
	}
	for address, ids := range p.Errors.Due(ws, now) {
		byIndex := map[int]string{}
		var idx []int
		for _, id := range ids {
			if l, ok := loads[id]; ok && l.Index != nil && l.Address == address {
				byIndex[l.Index.IfIndex] = id
				idx = append(idx, l.Index.IfIndex)
			}
		}
		if len(idx) == 0 {
			continue
		}
		sub, cancel := context.WithTimeout(ctx, errorsTimeout)
		got, err := p.app.Collection.PortErrors(sub, ws, address, idx)
		cancel()
		if err != nil {
			p.app.Logger.Debug("port error counters not read", "workspace", ws, "error", err.Error())
		}
		at := time.Now().UTC()
		for i, e := range got {
			p.Errors.Add(ws, byIndex[i], porterrors.Read{At: at, In: e.In, Out: e.Out, Kinds: e.Kinds})
		}
	}
}

// errorSources are the reads of the port, or of the members of an aggregate
// that counted errors in the period.
func (p *ports) errorSources(ctx context.Context, ws, port string, from, to time.Time) ([]httpapi.PortErrors, error) {
	loads := p.loads(ws)
	l, ok := loads[port]
	if !ok {
		return []httpapi.PortErrors{}, nil
	}
	if l.Kind != "lag" {
		return []httpapi.PortErrors{{PortID: port, Port: l.Port, Reads: p.Errors.Between(ws, port, from, to)}}, nil
	}
	out := []httpapi.PortErrors{}
	if p.Reader == nil {
		return out, nil
	}
	totals, err := infra.PortTotals(ctx, p.Reader, l.Address, from, to)
	if err != nil {
		return out, err
	}
	for id, m := range loads {
		if m.LAG != port || m.Index == nil {
			continue
		}
		if t := totals[m.Index.IfIndex]; t.Errors != nil && *t.Errors > 0 {
			out = append(out, httpapi.PortErrors{PortID: id, Port: m.Port, Member: true, Total: t.Errors, Reads: p.Errors.Between(ws, id, from, to)})
		}
	}
	sortErrors(out)
	return out, nil
}

func sortErrors(list []httpapi.PortErrors) {
	for i := 1; i < len(list); i++ {
		for j := i; j > 0 && list[j].Port < list[j-1].Port; j-- {
			list[j], list[j-1] = list[j-1], list[j]
		}
	}
}
