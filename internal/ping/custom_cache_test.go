package ping

import (
	"context"
	"database/sql"
	"reflect"
	"testing"
)

// 自定义目标按清单版本号缓存：版本号不变时不重读目标，
// 新增、修改、删除都会推进版本号，下一次 Load 一定读到新数据；
// 调用方改动返回的切片不会污染缓存。
func TestCustomLoadCachesTargetsByRevision(t *testing.T) {
	ctx := context.Background()
	s, _ := newCustomStore(t)
	g := &allowGuard{}

	ts, _, rev, err := s.Load(ctx, "w1")
	if err != nil || len(ts) != 0 || rev != 0 {
		t.Fatalf("空工作区: %v %d %v", ts, rev, err)
	}
	a, err := s.Create(ctx, g, "w1", CustomChange{Name: sp("a"), Group: sp("Remote"), Kind: sp(KindIPv4), Address: sp("8.8.8.8")}, openPolicy)
	if err != nil {
		t.Fatal(err)
	}
	first, _, rev1, err := s.Load(ctx, "w1")
	if err != nil || len(first) != 1 || rev1 <= rev {
		t.Fatalf("新增后应读到 1 个目标且版本号前进: %v %d %v", first, rev1, err)
	}

	// 命中缓存：结果一致，且与数据库里的行一致。
	second, _, rev2, err := s.Load(ctx, "w1")
	if err != nil || rev2 != rev1 || !reflect.DeepEqual(first, second) {
		t.Fatalf("同一版本号应返回相同结果: %v vs %v", first, second)
	}
	if c := s.targets["w1"]; c.rev != rev1 || len(c.targets) != 1 {
		t.Fatalf("Load 后应按版本号 %d 缓存目标: %+v", rev1, c)
	}
	var fresh []CustomTarget
	if err := s.Store.Read(ctx, func(tx *sql.Tx) error { var e error; fresh, e = loadTargets(ctx, tx, "w1"); return e }); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(second, fresh) {
		t.Fatalf("缓存结果应与直接读库一致:\n got %+v\nwant %+v", second, fresh)
	}

	// 调用方改返回值不影响下一次 Load。
	second[0].Name = "改坏"
	second[0].PrivateCIDRs = append(second[0].PrivateCIDRs, "10.0.0.0/8")
	third, _, _, _ := s.Load(ctx, "w1")
	if third[0].Name != "a" || len(third[0].PrivateCIDRs) != 0 {
		t.Fatalf("缓存被调用方修改污染: %+v", third[0])
	}

	// 修改推进版本号，下一次 Load 读到新名字。
	if _, err := s.Update(ctx, g, "w1", a.ID, a.Revision, CustomChange{Name: sp("b")}, openPolicy); err != nil {
		t.Fatal(err)
	}
	upd, _, rev3, _ := s.Load(ctx, "w1")
	if rev3 <= rev1 || len(upd) != 1 || upd[0].Name != "b" {
		t.Fatalf("修改后应读到新数据: %+v %d", upd, rev3)
	}

	// 删除同样让缓存失效；其他工作区互不影响。
	if err := s.Delete(ctx, g, "w1", a.ID, upd[0].Revision); err != nil {
		t.Fatal(err)
	}
	if del, _, _, _ := s.Load(ctx, "w1"); len(del) != 0 {
		t.Fatalf("删除后应为空: %+v", del)
	}
	if other, _, _, _ := s.Load(ctx, "w2"); len(other) != 0 {
		t.Fatalf("w2 不应看到 w1 的目标: %+v", other)
	}
}
