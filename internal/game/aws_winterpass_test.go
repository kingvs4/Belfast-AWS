package game

import (
	"errors"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

func TestWinterPassStopped(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, gamedata.Zone())
	client := &connection.Client{CommanderID: p.ID}
	for _, id := range []uint32{7307, 51697} {
		cfg, open, err := g.commanderActivity(ctx, p.ID, id, now)
		must(t, err)
		if open || cfg.ID != id || cfg.Time.Raw != `"stop"` {
			t.Fatalf("expected stopped activity %d", id)
		}
	}
	must(t, g.DB.SaveActivity(ctx, db.SaveActivityParams{CommanderID: p.ID, ActivityID: 7307, Data1: 1500, Data2: 1}))
	must(t, g.DB.SetActivityTaskProgress(ctx, db.SetActivityTaskProgressParams{CommanderID: p.ID, ActID: 7307, TaskID: 43863, Progress: 3}))
	for _, cmd := range []uint32{1, 2, 3, 4} {
		must(t, g.handleActivityOperation(client, awardReq(7307, cmd, 100)))
	}
	must(t, g.handleSubmitActivityTasks(client, &protobuf.CS_20205{ActId: proto.Uint32(7307), TaskIds: []uint32{43863}}))
	if row, ok := at125Row(t, g, p.ID, 7307, 43863); !ok || row.Finished {
		t.Fatalf("stopped task changed: %+v", row)
	}
	tasks, err := g.activityTasksList(ctx, g.DB.Queries, p.ID, now)
	must(t, err)
	for _, info := range tasks.GetInfo() {
		if info.GetActId() == 7307 {
			t.Fatal("stopped pass published tasks")
		}
	}
	list, err := g.activityList(ctx, p)
	must(t, err)
	for _, info := range list.GetActivityList() {
		if info.GetId() == 7307 || info.GetId() == 51697 {
			t.Fatal("stopped activity listed")
		}
	}
	if s := state(t, g, p.ID, 7307); s.Data1 != 1500 || len(s.Data1List) != 0 || walletPT(t, g, p.ID, 65564) != 0 {
		t.Fatalf("stopped pass changed: %+v", s)
	}
}

func TestWinterPassSchedule(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	start := time.Date(2026, 12, 10, 0, 0, 0, 0, gamedata.Zone())
	config := activityConfigs[7307]
	config.Time = gamedata.Window{Start: start, End: start.AddDate(0, 0, 21)}
	for _, tc := range []struct {
		offset time.Duration
		want   int
	}{
		{-time.Second, 0}, {0, 14}, {24*time.Hour - time.Second, 14},
		{24 * time.Hour, 18}, {11 * 24 * time.Hour, 58}, {21 * 24 * time.Hour, 0},
	} {
		ids := activityTaskIDs(config, start.Add(tc.offset))
		if len(ids) != tc.want {
			t.Fatalf("offset %v: %v", tc.offset, ids)
		}
		if tc.want > 0 && (!slices.Contains(ids, 43919) || ids[0] != 43860) {
			t.Fatalf("group numbers leaked: %v", ids)
		}
		if tc.want == 58 {
			want := append([]uint32(nil), ids...)
			slices.Sort(want)
			for i, id := range want[:57] {
				if id != uint32(43860+i) {
					t.Fatalf("unexpected day task %d", id)
				}
			}
		}
	}
	openTaskActivityForTest(t, 7307)
	visit := func(day int) {
		t.Helper()
		must(t, g.DB.InTx(t.Context(), func(q *db.Queries) error {
			_, err := syncWinterLogin(t.Context(), q, p.ID, start.AddDate(0, 0, day))
			return err
		}))
	}
	for _, day := range []int{0, 0, 2, 1, 2} {
		visit(day)
	}
	if row, _ := at125Row(t, g, p.ID, 7307, 43916); row.Progress != 2 {
		t.Fatalf("repeat or missed day counted: %+v", row)
	}
	for day := 3; day <= 8; day++ {
		visit(day)
	}
	for id, want := range map[uint32]uint32{43915: 1, 43916: 7} {
		if row, _ := at125Row(t, g, p.ID, 7307, id); row.Progress != want {
			t.Fatalf("task %d: %+v", id, row)
		}
	}
}

func TestWinterPassTaskAndCoupon(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	ctx := t.Context()
	client := &connection.Client{CommanderID: p.ID}
	openTaskActivityForTest(t, 7307)
	spGive(t, g, p.ID, 200000)
	_, _, err := g.commit(ctx, p.ID, func(tx *Tx) error {
		tx.event(TaskEvent{SubType: TaskSubBuild, Count: 20})
		return nil
	})
	must(t, err)
	submit := func(ids ...uint32) {
		t.Helper()
		must(t, g.handleSubmitActivityTasks(client, &protobuf.CS_20205{ActId: proto.Uint32(7307), TaskIds: ids}))
	}
	submit(43863, 43863)
	if got := state(t, g, p.ID, 7307).Data1; got != 0 {
		t.Fatalf("duplicate task paid %d", got)
	}
	for range 2 {
		submit(43863, 43912)
	}
	if info := activityPTInfo(t, g, p, 7307); info.GetData1() != 110 || walletPT(t, g, p.ID, 65112) != 0 {
		t.Fatalf("winter PT not isolated: %v", info)
	}
	if got := activityPTInfo(t, g, p, 7032).GetData1(); got != 0 {
		t.Fatalf("world pass received %d", got)
	}
	must(t, g.handleActivityOperation(client, awardReq(7307, 1, 0)))
	if len(state(t, g, p.ID, 7307).Data1List) != 0 || walletPT(t, g, p.ID, 65564) != 0 {
		t.Fatal("closed coupon consumed the level")
	}
	openForTest(t, 51697)
	for range 2 {
		must(t, g.handleActivityOperation(client, awardReq(7307, 1, 0)))
	}
	if walletPT(t, g, p.ID, 65564) != 1 {
		t.Fatal("first threshold must grant exactly one coupon")
	}
	row := skinCouponOf2(t, 51697)
	if row.DiscountPrice != 180 || !slices.Equal(row.ShopList, taskConfigs[43919].target.ids) {
		t.Fatal("shop references differ")
	}
	picks := couponGoods(t, g, row.ShopList, 3)
	for range 2 {
		couponUse(g, client, 51697, picks[0], 1)
	}
	if got := state(t, g, p.ID, 51697).Data2; got != 1 {
		t.Fatalf("coupon used %d times", got)
	}
	for _, id := range picks[1:] {
		couponBuy(t, g, p.ID, id)
	}
	if row, _ := at125Row(t, g, p.ID, 7307, 43919); row.Progress != 3 {
		t.Fatalf("shop progress: %+v", row)
	}
	submit(43919)
	if got := activityPTInfo(t, g, p, 7307).GetData1(); got != 310 {
		t.Fatalf("after SP: %d", got)
	}
}

func TestWinterPassFreeAndPaid(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	ctx := t.Context()
	client := &connection.Client{CommanderID: p.ID}
	openTaskActivityForTest(t, 7307)
	openForTest(t, 51697)
	pass := winterPasses[7307]
	if len(pass.Target) != 15 || pass.Target[14] != 1500 || pass.Award[14] != 121 || pass.Pt != 65112 {
		t.Fatalf("winter table: %+v", pass)
	}
	save := func(pt, paid uint32) {
		s := state(t, g, p.ID, 7307)
		s.ActivityID, s.CommanderID, s.Data1, s.Data2 = 7307, p.ID, pt, paid
		must(t, g.DB.SaveActivity(ctx, db.SaveActivityParams(s)))
	}
	save(1499, 0)
	for _, cmd := range []uint32{2, 3, 4} {
		must(t, g.handleActivityOperation(client, ops(7307, cmd, 1500, 1)))
	}
	if len(state(t, g, p.ID, 7307).Data1List) != 0 {
		t.Fatal("wrong command paid")
	}
	collect := func() *protobuf.ACTIVITYINFO {
		t.Helper()
		must(t, g.handleActivityOperation(client, ops(7307, 1, 1500, 1)))
		return activityPTInfo(t, g, p, 7307)
	}
	if info := collect(); !slices.Equal(info.GetData1List(), pass.Target[:14]) || len(info.GetData2List()) > 0 {
		t.Fatalf("before last: %v", info)
	}
	checkAttireApply(t, g, p.ID, attireTypeIconFrame, 616, false)
	save(1500, 0)
	if info := collect(); !slices.Equal(info.GetData1List(), pass.Target) || len(info.GetData2List()) != 0 {
		t.Fatalf("free: %v", info)
	}
	checkAttireApply(t, g, p.ID, attireTypeIconFrame, 616, true)
	checkAttireApply(t, g, p.ID, attireTypeCombatUI, 120, false)
	save(1500, 1)
	for range 2 {
		info := collect()
		if !slices.Equal(info.GetData2List(), pass.Target) || walletPT(t, g, p.ID, 65564) != 1 {
			t.Fatalf("paid: %v", info)
		}
	}
	checkAttireApply(t, g, p.ID, attireTypeCombatUI, 120, true)
	if msItem(t, g, p.ID, 54016) != 0 || msItem(t, g, p.ID, 54007) != 0 {
		t.Fatal("unresolved random award stored")
	}
}

func TestWinterPassRollback(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	ctx := t.Context()
	client := &connection.Client{CommanderID: p.ID}
	openTaskActivityForTest(t, 7307)
	openForTest(t, 51697)
	must(t, g.DB.SaveActivity(ctx, db.SaveActivityParams{CommanderID: p.ID, ActivityID: 7307, Data1: math.MaxUint32, Data2: 1}))
	must(t, g.DB.SetActivityTaskProgress(ctx, db.SetActivityTaskProgressParams{CommanderID: p.ID, ActID: 7307, TaskID: 43863, Progress: 3}))
	must(t, g.handleSubmitActivityTasks(client, &protobuf.CS_20205{ActId: proto.Uint32(7307), TaskIds: []uint32{43863}}))
	if row, _ := at125Row(t, g, p.ID, 7307, 43863); row.Finished || state(t, g, p.ID, 7307).Data1 != math.MaxUint32 {
		t.Fatal("PT overflow consumed the task")
	}
	// Fail after the coupon was credited and both sets of claim markers written.
	must(t, g.DB.AddVirtualItem(ctx, db.AddVirtualItemParams{CommanderID: p.ID, ItemID: 65564, Amount: math.MaxUint32 - 1}))
	original := winterAwards[30]
	t.Cleanup(func() { winterAwards[30] = original })
	winterAwards[30] = winterAwards[103]
	_, _, err := g.commit(ctx, p.ID, func(tx *Tx) error {
		drops, err := tx.winterPassAward(activityConfigs[7307], awardReq(7307, 1, 0))
		if err != nil {
			return err
		}
		return tx.grantDrops(drops)
	})
	if !errors.Is(err, errRefused) {
		t.Fatalf("second grant: %v", err)
	}
	info := activityPTInfo(t, g, p, 7307)
	if len(info.GetData1List()) != 0 || len(info.GetData2List()) != 0 || walletPT(t, g, p.ID, 65564) != math.MaxUint32-1 {
		t.Fatalf("partial grant: %v", info)
	}
}
