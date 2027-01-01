package infra

import (
	"context"
	"database/sql"
	"fmt"
	"math/rand"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/somnus/internal/storage"
	"github.com/yikkrrtykj/somnus/internal/testutil"
	"github.com/yikkrrtykj/somnus/internal/timefmt"
)

// refReadDeviceWindows 与 refHolders 是批量化之前的逐地址查询，
// 留在测试里作为对照，证明批量版本结果完全一致。
func refReadDeviceWindows(ctx context.Context, tx querier, ws, address string, from, to time.Time) (deviceWindows, error) {
	var dw deviceWindows
	rows, err := tx.QueryContext(ctx, `SELECT m.workspace_id, m.device_id, m.valid_from, m.valid_to, d.identity_state, d.lifecycle
		FROM management_addresses m JOIN devices d ON d.workspace_id = m.workspace_id AND d.id = m.device_id
		WHERE m.address = ? AND m.valid_from <= ? AND (m.valid_to IS NULL OR m.valid_to > ?)
		ORDER BY m.valid_from LIMIT ?`, address, timefmt.Format(to), timefmt.Format(from), 2*MaxBindingWindows+1)
	if err != nil {
		return dw, err
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		n++
		var w, dev, f, idState, life string
		var t sql.NullString
		if err := rows.Scan(&w, &dev, &f, &t, &idState, &life); err != nil {
			return dw, err
		}
		ft, err := timefmt.Parse(f)
		if err != nil {
			return dw, err
		}
		tt, err := parseOpt(t)
		if err != nil {
			return dw, err
		}
		if w == ws {
			dw.mine = append(dw.mine, devWin{device: dev, from: ft, to: tt, identity: idState, lifecycle: life})
		} else {
			dw.others = append(dw.others, Interval{From: ft, To: tt})
		}
	}
	dw.tooMany = n > 2*MaxBindingWindows
	return dw, rows.Err()
}

func refHolders(ctx context.Context, tx querier, address string, from, to time.Time) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT workspace_id FROM management_addresses
		WHERE address = ? AND valid_from <= ? AND (valid_to IS NULL OR valid_to > ?)
		ORDER BY workspace_id LIMIT ?`, address, timefmt.Format(to), timefmt.Format(from), MaxBindingWindows+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var w string
		if err := rows.Scan(&w); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) > MaxBindingWindows {
		out = append(out[:MaxBindingWindows], "\x00overflow")
	}
	sort.Strings(out)
	return out, nil
}

// refResolve 是批量化之前 StoreAttributor.Resolve 的逐地址实现。
func refResolve(ctx context.Context, s *storage.Store, ws string, subjects []Subject, addresses []string, from, to time.Time) (Bindings, error) {
	out := Bindings{By: map[string]Binding{}, Holders: map[string][]string{}}
	err := s.Read(ctx, func(tx *sql.Tx) error {
		var status string
		if err := tx.QueryRowContext(ctx, `SELECT status FROM workspaces WHERE id=?`, ws).Scan(&status); err != nil {
			return err
		}
		if out.Active = status == "active"; !out.Active {
			return nil
		}
		q := &stmtCache{tx: tx, stmts: map[string]*sql.Stmt{}}
		defer q.close()
		devices := map[string]deviceWindows{}
		for _, sub := range subjects {
			dw, ok := devices[sub.Address]
			if !ok {
				var err error
				if dw, err = refReadDeviceWindows(ctx, q, ws, sub.Address, from, to); err != nil {
					return err
				}
				devices[sub.Address] = dw
			}
			b, err := resolveSubject(ctx, q, ws, sub, dw, from, to)
			if err != nil {
				return err
			}
			out.By[sub.Key] = b
		}
		for _, addr := range uniqueStrings(addresses) {
			h, err := refHolders(ctx, q, addr, from, to)
			if err != nil {
				return err
			}
			out.Holders[addr] = h
		}
		return nil
	})
	return out, err
}

// seedRandomBindings 随机生成多工作区、多设备的地址持有历史，
// 包含超过 2*MaxBindingWindows 个窗口和超过 MaxBindingWindows 个持有工作区的地址。
func seedRandomBindings(t *testing.T, s *storage.Store, rng *rand.Rand, nAddr int) ([]string, []string) {
	t.Helper()
	var wss []string
	for i := 0; i < MaxBindingWindows+6; i++ {
		ws := fmt.Sprintf("ws-%02d", i)
		testutil.Workspace(t, s, ws)
		wss = append(wss, ws)
	}
	addrs := make([]string, nAddr)
	for i := range addrs {
		addrs[i] = fmt.Sprintf("10.0.%d.%d", i/250, i%250+1)
	}
	states := []string{"verified", "provisional", "conflict"}
	lifes := []string{"active", "retired"}
	err := s.Write(context.Background(), func(tx *sql.Tx) error {
		dev := func(ws, id string) error {
			_, err := tx.Exec(`INSERT OR IGNORE INTO devices (workspace_id,id,kind,role,identity_state,lifecycle,display_name,created_at,updated_at)
				VALUES (?,?,'switch','access',?,?,?,?,?)`, ws, id, states[rng.Intn(len(states))], lifes[rng.Intn(len(lifes))], id, ts(epoch0), ts(epoch0))
			return err
		}
		win := func(ws, id, addr string, from, to time.Time) error {
			_, err := tx.Exec(`INSERT INTO management_addresses (workspace_id,device_id,address,source,valid_from,valid_to) VALUES (?,?,?,'test',?,?)`,
				ws, id, addr, ts(from), ts(to))
			return err
		}
		for i, addr := range addrs {
			switch {
			case i == 0: // 持有工作区超过上限
				for _, ws := range wss {
					if err := dev(ws, "d-many"); err != nil {
						return err
					}
					if err := win(ws, "d-many", addr, end.Add(-time.Hour), time.Time{}); err != nil {
						return err
					}
				}
			case i == 1: // 窗口数超过上限
				if err := dev(wss[0], "d-flap"); err != nil {
					return err
				}
				for k := 0; k < 2*MaxBindingWindows+10; k++ {
					f := end.Add(-time.Hour + time.Duration(k)*10*time.Second)
					if err := win(wss[0], "d-flap", addr, f, f.Add(5*time.Second)); err != nil {
						return err
					}
				}
			default:
				open := map[string]bool{}
				for k := rng.Intn(5); k > 0; k-- {
					ws := wss[rng.Intn(3)]
					id := fmt.Sprintf("d-%d-%d", i, k)
					if err := dev(ws, id); err != nil {
						return err
					}
					f := end.Add(-time.Duration(rng.Intn(120)) * time.Minute)
					to := time.Time{}
					if rng.Intn(3) > 0 || open[ws] {
						to = f.Add(time.Duration(rng.Intn(90)+1) * time.Minute)
					}
					open[ws] = open[ws] || to.IsZero()
					if err := win(ws, id, addr, f, to); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return wss, addrs
}

// 批量查询与逐地址查询对每个地址、每个工作区给出完全相同的窗口和持有者。
func TestBatchQueriesMatchPerAddress(t *testing.T) {
	ctx := context.Background()
	s := testutil.Store(t)
	rng := rand.New(rand.NewSource(7))
	wss, addrs := seedRandomBindings(t, s, rng, 200)
	addrs = append(addrs, "198.51.100.9") // 没有任何记录的地址
	for _, w := range []time.Duration{30 * time.Minute, 2 * time.Hour} {
		compareBatch(t, s, wss, addrs, end.Add(-w), end)
	}
	err := s.Read(ctx, func(tx *sql.Tx) error {
		got, err := holdersBatch(ctx, tx, addrs, end.Add(-30*time.Minute), end)
		if err != nil {
			return err
		}
		if h := got[addrs[0]]; len(h) != MaxBindingWindows+1 || h[0] != "\x00overflow" {
			t.Errorf("持有者超限时应截断并带溢出标记, got %d 个", len(h))
		}
		dw, err := readDeviceWindowsBatch(ctx, tx, wss[0], addrs[1:2], end.Add(-2*time.Hour), end)
		if err != nil {
			return err
		}
		if !dw[addrs[1]].tooMany || len(dw[addrs[1]].mine) != 2*MaxBindingWindows+1 {
			t.Errorf("窗口超限时应标记 tooMany, got %v / %d", dw[addrs[1]].tooMany, len(dw[addrs[1]].mine))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func compareBatch(t *testing.T, s *storage.Store, wss, addrs []string, from, to time.Time) {
	t.Helper()
	ctx := context.Background()
	err := s.Read(ctx, func(tx *sql.Tx) error {
		for _, ws := range wss[:3] {
			got, err := readDeviceWindowsBatch(ctx, tx, ws, addrs, from, to)
			if err != nil {
				return err
			}
			for _, addr := range addrs {
				want, err := refReadDeviceWindows(ctx, tx, ws, addr, from, to)
				if err != nil {
					return err
				}
				if !reflect.DeepEqual(got[addr], want) {
					t.Errorf("%s %s 设备窗口不一致:\n got %+v\nwant %+v", ws, addr, got[addr], want)
				}
			}
		}
		got, err := holdersBatch(ctx, tx, addrs, from, to)
		if err != nil {
			return err
		}
		for _, addr := range addrs {
			want, err := refHolders(ctx, tx, addr, from, to)
			if err != nil {
				return err
			}
			if !reflect.DeepEqual(got[addr], want) {
				t.Errorf("%s 持有者不一致:\n got %v\nwant %v", addr, got[addr], want)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Resolve 的批量实现与旧的逐地址实现输出完全一致，含端口与名称绑定。
func TestResolveMatchesReference(t *testing.T) {
	ctx := context.Background()
	s := testutil.Store(t)
	rng := rand.New(rand.NewSource(11))
	wss, addrs := seedRandomBindings(t, s, rng, 120)
	var subjects []Subject
	for i, addr := range addrs {
		if i%2 == 0 {
			subjects = append(subjects, Subject{Key: "k" + addr, Address: addr})
		}
		if i%7 == 0 {
			subjects = append(subjects, Subject{Key: "if" + addr, Address: addr, IfIndex: 3})
			subjects = append(subjects, Subject{Key: "nm" + addr, Address: addr, PortNames: []string{"tunnel1"}})
		}
	}
	extra := append(append([]string(nil), addrs...), addrs[3], "203.0.113.5")
	a := StoreAttributor{Store: s}
	for _, ws := range wss[:3] {
		for _, w := range []time.Duration{10 * time.Minute, 2 * time.Hour} {
			from, to := end.Add(-w), end
			got, err := a.Resolve(ctx, ws, subjects, extra, from, to)
			if err != nil {
				t.Fatal(err)
			}
			want, err := refResolve(ctx, s, ws, subjects, extra, from, to)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("%s 窗口 %s: 批量 Resolve 与逐地址实现不一致", ws, w)
			}
		}
	}
}

// 300 个目标（三分之一有设备）时一次 Resolve 的开销。
func BenchmarkResolve300(b *testing.B) {
	ctx := context.Background()
	s := testutil.Store(b)
	rng := rand.New(rand.NewSource(3))
	testutil.Workspace(b, s, "ws-a")
	addrs := make([]string, 300)
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		for i := range addrs {
			addrs[i] = fmt.Sprintf("10.1.%d.%d", i/250, i%250+1)
			if i%3 != 0 {
				continue
			}
			id := fmt.Sprintf("d%d", i)
			if _, err := tx.Exec(`INSERT INTO devices (workspace_id,id,kind,role,identity_state,lifecycle,display_name,created_at,updated_at)
				VALUES ('ws-a',?,'switch','access','verified','active',?,?,?)`, id, id, ts(epoch0), ts(epoch0)); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO management_addresses (workspace_id,device_id,address,source,valid_from,valid_to) VALUES ('ws-a',?,?,'test',?,NULL)`,
				id, addrs[i], ts(end.Add(-time.Duration(rng.Intn(60)+60)*time.Minute))); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		b.Fatal(err)
	}
	var subjects []Subject
	for i, addr := range addrs {
		if i%2 == 0 {
			subjects = append(subjects, Subject{Key: addr, Address: addr})
		}
	}
	from, to := end.Add(-10*time.Minute), end
	run := func(b *testing.B, f func() error) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if err := f(); err != nil {
				b.Fatal(err)
			}
		}
	}
	b.Run("batch", func(b *testing.B) {
		a := StoreAttributor{Store: s}
		run(b, func() error { _, err := a.Resolve(ctx, "ws-a", subjects, addrs, from, to); return err })
	})
	b.Run("per-address", func(b *testing.B) {
		run(b, func() error { _, err := refResolve(ctx, s, "ws-a", subjects, addrs, from, to); return err })
	})
}

// Every restart of a switch leaves one window per port. What a refresh reads
// for one port must not grow with the windows of all the other switches.
func TestPortWindowsBeginWithTheDevice(t *testing.T) {
	s := testutil.Store(t)
	for _, q := range []struct {
		query string
		args  []any
	}{
		{portsByIndex, []any{"ws-a", "d1", 3, "2", "1", 9}},
		{fmt.Sprintf(portsByName, "?"), []any{"ws-a", "d1", "tunnel1", "2", "1", 9}},
	} {
		rows, err := s.Reader().Query("EXPLAIN QUERY PLAN "+q.query, q.args...)
		if err != nil {
			t.Fatal(err)
		}
		var plan []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, detail)
		}
		rows.Close()
		if len(plan) < 2 || !strings.Contains(plan[0], "SEARCH p ") || !strings.Contains(plan[0], "device_id=?") || !strings.Contains(plan[1], "port_id=?") {
			t.Errorf("plan: %q", plan)
		}
	}
}
