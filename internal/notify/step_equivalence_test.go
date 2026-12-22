package notify

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"sort"
	"testing"
	"time"
)

// A random run of evaluations gives the same states and transitions as
// Step did when it copied every signal's detail first.
func TestStepMatchesReference(t *testing.T) {
	r := rand.New(rand.NewPCG(11, 12))
	rules := allOn()
	rules.Withdraw = 5 * time.Minute
	rules.Classes = map[string]ClassRule{ClassPlayer: {Sustain: 10 * time.Second, Recover: 0}, ClassDevice: {Sustain: 30 * time.Second, Recover: 20 * time.Second}}
	cats := []string{CategoryInfra, CategoryPlayerPing, CategoryAPICMP, CategoryNetwork, "bogus"}
	classes := []string{"", ClassPlayer, ClassDevice, ClassAP}
	statuses := []Status{StatusOK, StatusOK, StatusProblem, StatusProblem, StatusUnknown, StatusHold}
	got, want := map[string]State{}, map[string]State{}
	transitions := 0
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	for round := range 3000 {
		now = now.Add(time.Duration(1+r.IntN(20)) * time.Second)
		var sigs []Signal
		for range r.IntN(40) {
			k := r.IntN(30)
			s := Signal{Key: fmt.Sprintf("k%d", k), Category: cats[(k+r.IntN(20)/19)%len(cats)], Class: classes[k%len(classes)],
				Subject: fmt.Sprintf("subject %d", r.IntN(3)), Status: statuses[r.IntN(len(statuses))], Suppressed: r.IntN(8) == 0}
			if r.IntN(10) == 0 {
				s.Key = ""
			}
			switch r.IntN(3) {
			case 0:
			case 1:
				s.Detail = map[string]string{"value": fmt.Sprint(r.IntN(100))}
			default:
				s.Detail = map[string]string{"value": fmt.Sprint(r.IntN(100)), "class": s.Class}
			}
			sigs = append(sigs, s)
		}
		if round%97 == 0 {
			rules.Enabled[CategoryAPICMP] = !rules.Enabled[CategoryAPICMP]
		}
		gNext, gTr := Step(got, sigs, rules, now)
		wNext, wTr := stepReference(want, sigs, rules, now)
		if !reflect.DeepEqual(gNext, wNext) || !reflect.DeepEqual(gTr, wTr) {
			t.Fatalf("round %d:\nstates %+v\nwant   %+v\ntransitions %+v\nwant        %+v", round, gNext, wNext, gTr, wTr)
		}
		got, want = gNext, wNext
		transitions += len(gTr)
	}
	if transitions < 100 {
		t.Fatalf("only %d transitions exercised", transitions)
	}
}

// stepReference is Step as it was before withClass moved past the untracked OK signals. Step advances the states with the signals of one evaluation. prev is not
// modified. Signals with an empty key or an unknown category are ignored.
func stepReference(prev map[string]State, sigs []Signal, rules Rules, now time.Time) (map[string]State, []Transition) {
	next := make(map[string]State, len(prev))
	for k, s := range prev {
		next[k] = s
	}
	var out []Transition
	seen := map[string]bool{}
	for _, sig := range sigs {
		if sig.Key == "" || !validCategory(sig.Category) || seen[sig.Key] {
			continue
		}
		if !rules.Enabled[sig.Category] {
			continue
		}
		seen[sig.Key] = true
		sig.Detail = withClass(sig.Detail, sig.Class)
		st, has := next[sig.Key]
		if has && st.Category != sig.Category {
			// A key never changes category; treat as a different alert.
			continue
		}
		if !has {
			if sig.Status != StatusProblem {
				continue
			}
			st = State{Key: sig.Key, Category: sig.Category, Subject: sig.Subject, Phase: PhasePending, ProblemSince: now, Detail: sig.Detail}
		}
		if sig.Subject != "" {
			st.Subject = sig.Subject
		}
		sustain, recover := rules.timing(sig.Class)
		switch st.Phase {
		case PhasePending:
			switch sig.Status {
			case StatusProblem:
				var held bool
				st.Detail, held = foldPending(st.Detail, sig, now)
				if !held && now.Sub(st.ProblemSince) >= sustain {
					st.Phase = PhaseFiring
					st.UnknownSince = nil
					next[sig.Key] = st
					out = append(out, Transition{Kind: TransitionFiring, State: st, At: now})
					continue
				}
				next[sig.Key] = st
			default:
				// OK ends a pending problem; unknown does not prove the
				// problem continued, so it never completes a sustain.
				delete(next, sig.Key)
			}
		case PhaseFiring, PhaseRecovering:
			switch sig.Status {
			case StatusProblem, StatusHold:
				st.Phase, st.OKSince, st.UnknownSince = PhaseFiring, nil, nil
				if sig.Status == StatusProblem {
					st.Detail = sig.Detail
				}
				next[sig.Key] = st
			case StatusOK:
				st.UnknownSince = nil
				st.Detail = withLatestValue(st.Detail, sig.Detail)
				if st.Phase == PhaseFiring || st.OKSince == nil {
					t := now
					st.Phase, st.OKSince = PhaseRecovering, &t
				}
				if now.Sub(*st.OKSince) >= recover {
					delete(next, sig.Key)
					out = append(out, Transition{Kind: TransitionResolved, State: st, At: now})
					continue
				}
				next[sig.Key] = st
			default:
				// Unknown / stale: the recovery clock restarts; the alert
				// stays open.
				st = unknownTick(st, now)
				if now.Sub(*st.UnknownSince) >= rules.Withdraw {
					delete(next, sig.Key)
					out = append(out, Transition{Kind: TransitionWithdrawn, State: st, At: now})
					continue
				}
				next[sig.Key] = st
			}
		}
	}
	// Keys without a signal (removed target, disabled category): pending
	// ones are dropped; open ones count as unknown until withdrawn.
	keys := make([]string, 0, len(next))
	for k := range next {
		if !seen[k] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		st := next[k]
		if st.Phase == PhasePending {
			delete(next, k)
			continue
		}
		st = unknownTick(st, now)
		if !rules.Enabled[st.Category] || now.Sub(*st.UnknownSince) >= rules.Withdraw {
			delete(next, k)
			out = append(out, Transition{Kind: TransitionWithdrawn, State: st, At: now})
			continue
		}
		next[k] = st
	}
	return next, out
}
