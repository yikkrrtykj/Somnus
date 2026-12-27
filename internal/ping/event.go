package ping

import (
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// EventPing is the target chosen for the big screens as the event screen
// shows it (nil: none is chosen, or it is not pinged now). It is read from
// this view alone, so its number is the last point of its curve.
func (v *View) EventPing(now time.Time) *infra.EventPing {
	for _, c := range v.Custom {
		if !c.Wall || c.Key == "" {
			continue
		}
		r, ok := v.Target(c.Key)
		if !ok {
			return nil
		}
		s := infra.EventServer{Name: infra.NameWithoutAddress(c.Name), State: r.State, RTTms: r.RTTms, RTTMeanMs: r.RTTMeanMs, Loss: r.Loss, Newest: infra.EventProbePoints(newest(r))}
		if v.Expired(now) || r.ValidUntil != nil && !before(now, *r.ValidUntil) {
			s.State = infra.Stale
		}
		return &infra.EventPing{Key: c.Key, Server: s}
	}
	return nil
}

func before(now time.Time, stamp string) bool {
	t, err := timefmt.Parse(stamp)
	return err == nil && now.Before(t)
}

// newest are the valid probes of the last infra.NewestSpan up to the one the
// result's RTT is of.
func newest(r Result) []infra.Probe {
	if r.SampleAt == nil {
		return nil
	}
	end, err := timefmt.Parse(*r.SampleAt)
	if err != nil {
		return nil
	}
	var out []infra.Probe
	for _, p := range r.Trend {
		at, err := timefmt.Parse(p.At)
		if err != nil || !p.Valid || at.After(end) || end.Sub(at) > infra.NewestSpan || p.OK && p.RTTms == nil {
			continue
		}
		one := infra.Probe{At: at}
		if p.OK {
			one.RTTms = p.RTTms
		}
		out = append(out, one)
	}
	return out
}
