package game

import (
	"context"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 98 (2026-12-11): ACTIVITY_TYPE_TOWN2 (135), 春满客栈Online 50434 and
// its task page 50442: cmd 2-6, the piles, 66011 / 66012 and the 9008 /
// 9009 / 1006 tasks.

const (
	town2Activity98 = uint32(50434)
	town2Tasks98    = uint32(50442)
	town2Lv2Task    = uint32(25249) // 9008: 客栈等级达到2级
	jiulouLv6Task   = uint32(25231) // 9009 group 1: 酒楼达到6级
	storeLv6Task    = uint32(25243) // 9009 group 2: 神秘仓库达到6级
	town2CoinTask   = uint32(25248) // 1006 1006/66011: 提交1000000000个金币
)

func TestTown2Data(t *testing.T) {
	fullManualFixture(t)
	cfg, ok := town2Configs[town2Activity98]
	if !ok || len(town2Works) != 89 {
		t.Fatalf("rows: %v, %d workplaces", ok, len(town2Works))
	}
	if cfg.GoldTimeLimit != 21600 || len(cfg.LevelUpGold) != 14 || cfg.BubbleInterval != 3600 || cfg.BubbleMax != 6 || cfg.GoldItem != 66011 {
		t.Fatalf("config %+v", cfg)
	}
	if town2Next[1] != 2 || town2Next[15] != 16 || town2Next[16] != 0 || town2Next[35] != 0 || town2Next[44] != 45 {
		t.Fatalf("next: 1->%d 15->%d 16->%d 35->%d 44->%d", town2Next[1], town2Next[15], town2Next[16], town2Next[35], town2Next[44])
	}
	first := func(group uint32) uint32 { return town2First[[2]uint32{town2Activity98, group}] }
	if first(1) != 1 || first(2) != 21 || first(3) != 36 || first(4) != 51 || first(5) != 71 || first(6) != 91 || len(town2First) != 6 {
		t.Fatalf("first %v", town2First)
	}
	if w := town2Works[35]; w.Type != town2TypeLimit || w.TypeParam != 3_000_000_000 {
		t.Fatalf("warehouse LV.15 %+v", w)
	}
	if w := town2Works[6]; len(w.Upgrade) != 2 || w.Upgrade[1][1] != 66012 || w.TownLevel != 6 {
		t.Fatalf("酒楼 LV.5 %+v", w)
	}
	if town2ItemActivity(66011) != town2Activity98 || town2ItemActivity(66012) != town2Activity98 || town2ItemActivity(65011) != 0 || townItemActivity(66011) != 0 {
		t.Fatal("town2 items")
	}
	if town, ok := town2Activity(); !ok || town.ID != town2Activity98 {
		t.Fatalf("town2 %d %v", town.ID, ok)
	}
	if taskConfigs[town2Lv2Task].SubType != taskSubTown2Level || taskConfigs[jiulouLv6Task].SubType != taskSubTown2Place {
		t.Fatal("task sub types")
	}
	if kind, item, count, ok := materialTask(taskConfigs[town2CoinTask]); !ok || kind != 1006 || item != 66011 || count != 1_000_000_000 {
		t.Fatalf("25248 %d %d %d %v", kind, item, count, ok)
	}
}

func TestTown2Gold(t *testing.T) {
	fullManualFixture(t)
	st := town2State{cfg: town2Configs[town2Activity98]}
	for _, c := range []struct {
		all   uint64
		level uint32
	}{{0, 1}, {7999, 1}, {8000, 2}, {23_999, 2}, {24_000, 3}, {316_583_999, 14}, {316_584_000, 15}, {999_999_999_999, 15}} {
		st.all = c.all
		if got := st.level(); got != c.level {
			t.Fatalf("level of %d: %d want %d", c.all, got, c.level)
		}
	}
	const t0 = uint32(1_700_000_000)
	// 酒楼 LV.1 (100/s), 神秘仓库 LV.1 (20000), 旅舍 LV.2 (2 slots)
	st = town2State{cfg: town2Configs[town2Activity98], places: map[uint32]uint32{2: t0, 21: t0, 38: t0}}
	if st.limit() != 20000 || st.slotCount() != 2 {
		t.Fatalf("limit %d slots %d", st.limit(), st.slotCount())
	}
	if st.pile(2, t0+50) != 5000 || st.pile(2, t0+30000) != 100*21600 || st.pile(21, t0+50) != 0 || st.pile(2, t0) != 0 {
		t.Fatalf("piles %d %d", st.pile(2, t0+50), st.pile(2, t0+30000))
	}
	if got := st.take(2, t0+100); got != 10000 || st.gold != 10000 || st.all != 10000 || st.places[2] != t0+100 {
		t.Fatalf("take %d: gold %d all %d", got, st.gold, st.all)
	}
	// capped by the warehouse: the rest is lost, the pile restarts
	if got := st.take(2, t0+300); got != 10000 || st.gold != 20000 || st.all != 20000 || st.places[2] != t0+300 {
		t.Fatalf("capped take %d: gold %d all %d", got, st.gold, st.all)
	}
	if got := st.take(2, t0+400); got != 0 || st.gold != 20000 {
		t.Fatalf("full take %d", got)
	}
}

func TestTown2Flow(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	ctx := context.Background()
	open := openForTest(t, town2Activity98)
	llTaskActivity(t, town2Tasks98)
	t0 := uint32(time.Now().Unix()) + 100_000

	apply := func(req *protobuf.CS_11202, now uint32) (*protobuf.SC_11203, error) {
		t.Helper()
		reply := &protobuf.SC_11203{}
		err := game.tx(ctx, client, func(tx *Tx) error { return tx.town2Apply(open, req, now, reply) })
		if err != nil && !refused(err) {
			t.Fatal(err)
		}
		return reply, err
	}
	town := func() town2State {
		t.Helper()
		st, err := loadTown2(ctx, game.DB.Queries, player.ID, open, t0)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	give := func(item, n uint32) {
		t.Helper()
		if err := game.tx(ctx, client, func(tx *Tx) error {
			return tx.grantDrops([]*protobuf.DROPINFO{dropInfo(dropTypeVItem, item, n)})
		}); err != nil {
			t.Fatal(err)
		}
	}
	task := func(id uint32) uint32 {
		t.Helper()
		lists, err := game.activityTaskLists(ctx, game.DB.Queries, player.ID, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range lists {
			for _, tk := range a.tasks {
				if a.id == town2Tasks98 && tk.taskID == id {
					return tk.progress
				}
			}
		}
		t.Fatalf("task %d not listed", id)
		return 0
	}

	// a new town: every group's lowest level, five lists
	info := activityPTInfo(t, game, player, town2Activity98)
	lists := info.GetDate1KeyValueList()
	if len(lists) != 5 || len(lists[0].GetValueList()) != 6 || lists[0].GetValueList()[0].GetKey() != 1 || lists[0].GetValueList()[1].GetKey() != 21 {
		t.Fatalf("new town lists %v", lists)
	}
	if task(town2Lv2Task) != 1 || task(jiulouLv6Task) != 0 || task(storeLv6Task) != 1 {
		t.Fatalf("new town tasks %d %d %d", task(town2Lv2Task), task(jiulouLv6Task), task(storeLv6Task))
	}

	// 酒楼 LV.0 piles nothing; its upgrade costs 1000
	if _, err := apply(ops(town2Activity98, 5, 1, 0), t0); !refused(err) {
		t.Fatalf("LV.0 pile: %v", err)
	}
	if _, err := apply(ops(town2Activity98, 2, 1, 0), t0); !refused(err) {
		t.Fatalf("upgrade with 0 gold: %v", err)
	}
	// drops: 66011 the gold (and the gold ever got), 66012 元宝, not the wallet
	give(66011, 1500)
	give(66012, 2)
	if st := town(); st.gold != 1500 || st.all != 1500 || st.gold2 != 2 {
		t.Fatalf("after drops: gold %d all %d 元宝 %d", st.gold, st.all, st.gold2)
	}
	reply, err := apply(ops(town2Activity98, 2, 1, 0), t0)
	if err != nil || len(reply.GetNumber()) != 1 || reply.GetNumber()[0] != t0 || len(reply.GetAwardList()) != 0 {
		t.Fatalf("酒楼 LV.1: %v %v", err, reply)
	}
	if st := town(); st.gold != 500 || st.places[2] != t0 || st.placeIn(1) != 2 {
		t.Fatalf("after LV.1: gold %d places %v", st.gold, st.places)
	}
	if task(jiulouLv6Task) != 1 {
		t.Fatalf("酒楼 task %d", task(jiulouLv6Task))
	}
	// LV.1 -> LV.2 needs the town at level 2 (8000 gold ever got)
	give(66011, 2000)
	if _, err := apply(ops(town2Activity98, 2, 2, 0), t0); !refused(err) {
		t.Fatalf("LV.2 at town level 1: %v", err)
	}
	if _, err := apply(ops(town2Activity98, 2, 999, 0), t0); !refused(err) {
		t.Fatalf("unknown workplace: %v", err)
	}
	if _, err := apply(ops(town2Activity98, 2, 1, 0), t0); !refused(err) {
		t.Fatalf("a workplace no longer held: %v", err)
	}

	// cmd 5: 100 s of 100/s, as 66011
	reply, err = apply(ops(town2Activity98, 5, 2, 0), t0+100)
	if err != nil || len(reply.GetNumber()) != 2 || reply.GetNumber()[1] != t0+100 {
		t.Fatalf("settle: %v %v", err, reply.GetNumber())
	}
	if a := reply.GetAwardList(); len(a) != 1 || a[0].GetId() != 66011 || a[0].GetNumber() != 10000 || a[0].GetType() != dropTypeVItem {
		t.Fatalf("awards %v", a)
	}
	if st := town(); st.gold != 12500 || st.all != 13500 || st.level() != 2 || st.places[2] != t0+100 {
		t.Fatalf("after settle: gold %d all %d level %d", st.gold, st.all, st.level())
	}
	if task(town2Lv2Task) != 2 {
		t.Fatalf("town level task %d", task(town2Lv2Task))
	}
	if _, err := apply(ops(town2Activity98, 2, 2, 0), t0+100); err != nil {
		t.Fatalf("酒楼 LV.2: %v", err)
	}
	// cmd 6: 酒楼 LV.2 (130/s) for 100 s is 13000, the warehouse has 9500 left
	reply, err = apply(ops(town2Activity98, 6, 0, 0), t0+200)
	if err != nil || len(reply.GetNumber()) != 2 || reply.GetNumber()[0] != 3 || reply.GetNumber()[1] != t0+200 {
		t.Fatalf("all gold: %v %v", err, reply.GetNumber())
	}
	if a := reply.GetAwardList(); len(a) != 1 || a[0].GetNumber() != 9500 {
		t.Fatalf("all gold awards %v", a)
	}
	if st := town(); st.gold != 20000 || st.all != 23000 || st.places[3] != t0+200 {
		t.Fatalf("after all gold: gold %d all %d places %v", st.gold, st.all, st.places)
	}
	if _, err := apply(ops(town2Activity98, 6, 0, 0), t0+300); !refused(err) {
		t.Fatalf("all gold when full: %v", err)
	}
	if _, err := apply(ops(town2Activity98, 5, 3, 0), t0+300); !refused(err) {
		t.Fatalf("settle when full: %v", err)
	}
	if _, err := apply(ops(town2Activity98, 5, 21, 0), t0+300); !refused(err) {
		t.Fatalf("settle the warehouse: %v", err)
	}
	// the warehouse LV.1 -> LV.2 (2000) and the inn LV.0 -> LV.1 (1500, one slot)
	if _, err := apply(ops(town2Activity98, 2, 21, 0), t0+300); err != nil {
		t.Fatalf("warehouse LV.2: %v", err)
	}
	if _, err := apply(ops(town2Activity98, 2, 36, 0), t0+300); err != nil {
		t.Fatalf("inn LV.1: %v", err)
	}
	if st := town(); st.gold != 16500 || st.limit() != 50000 || st.slotCount() != 1 || task(storeLv6Task) != 2 {
		t.Fatalf("after warehouse / inn: gold %d limit %d slots %d", st.gold, st.limit(), st.slotCount())
	}

	// slots: one at the inn's LV.1
	ship, err := game.DB.CreateShip(ctx, NewShip(player.ID, 299011))
	if err != nil {
		t.Fatal(err)
	}
	ships := func(kv ...uint32) *protobuf.CS_11202 {
		req := ops(town2Activity98, 3, 0, 0)
		for i := 0; i+1 < len(kv); i += 2 {
			req.Kvargs1 = append(req.Kvargs1, &protobuf.KVDATA{Key: proto.Uint32(kv[i]), Value: proto.Uint32(kv[i+1])})
		}
		return req
	}
	if _, err := apply(ships(2, ship.ID), t0+300); !refused(err) {
		t.Fatalf("slot 2 at the inn's LV.1: %v", err)
	}
	if _, err := apply(ships(1, 999_999), t0+300); !refused(err) {
		t.Fatalf("someone else's ship: %v", err)
	}
	if _, err := apply(ships(1, ship.ID), t0+300); err != nil {
		t.Fatalf("slot 1: %v", err)
	}
	// bubbles: one every 3600 s, nothing given (待核)
	bubble := func(pos ...uint32) *protobuf.CS_11202 {
		req := ops(town2Activity98, 4, 0, 0)
		req.ArgList = pos
		return req
	}
	if _, err := apply(bubble(1), t0+300+3599); !refused(err) {
		t.Fatalf("bubble too early: %v", err)
	}
	if _, err := apply(bubble(2), t0+300+3600); !refused(err) {
		t.Fatalf("empty slot's bubble: %v", err)
	}
	if reply, err := apply(bubble(1), t0+300+3600); err != nil || len(reply.GetNumber()) != 1 || reply.GetNumber()[0] != t0+3900 || len(reply.GetAwardList()) != 0 {
		t.Fatalf("bubble: %v %v", err, reply)
	}
	if st := town(); st.slots[1] != (townSlot{ship: ship.ID, start: t0 + 3900}) {
		t.Fatalf("slot after the bubble %+v", st.slots[1])
	}
	for _, cmd := range []uint32{1, 9} {
		if _, err := apply(ops(town2Activity98, cmd, 0, 0), t0+3900); !refused(err) {
			t.Fatalf("cmd %d: %v", cmd, err)
		}
	}

	// SC_11200: list 2 by slot, 3 the settled gold, 4 元宝, 5 the gold ever got
	info = activityPTInfo(t, game, player, town2Activity98)
	lists = info.GetDate1KeyValueList()
	if len(lists) != 5 {
		t.Fatalf("SC_11200 %v", info)
	}
	if s := lists[1].GetValueList(); len(s) != 1 || s[0].GetKey() != ship.ID || s[0].GetValue() != t0+3900 {
		t.Fatalf("list 2 %v", s)
	}
	if g := lists[2].GetValueList(); len(g) != 3 || g[0].GetValue() != 16500 || g[1].GetValue() != 0 {
		t.Fatalf("list 3 %v", g)
	}
	if g := lists[3].GetValueList(); len(g) != 1 || g[0].GetValue() != 2 {
		t.Fatalf("list 4 %v", g)
	}
	if g := lists[4].GetValueList(); len(g) != 3 || g[0].GetValue() != 23000 {
		t.Fatalf("list 5 %v", g)
	}
	if g := lists[0].GetValueList(); len(g) != 6 || g[0].GetKey() != 3 || g[1].GetKey() != 22 || g[2].GetKey() != 37 {
		t.Fatalf("list 1 %v", g)
	}

	// 1006 1006/66011: the gold as the client counts it
	if p := task(town2CoinTask); p != 16500 {
		t.Fatalf("coin task progress %d", p)
	}
	if err := game.tx(ctx, client, func(tx *Tx) error {
		if town, err := tx.spendTown2Item(town2Activity98, 66011, 20000); !town || err != ErrNotEnough {
			t.Fatalf("spend over the gold: %v %v", town, err)
		}
		if town, err := tx.spendTown2Item(town2Activity98, 66011, 1000); !town || err != nil {
			t.Fatalf("spend 1000: %v %v", town, err)
		}
		if town, err := tx.spendTown2Item(town2Activity98, 66012, 3); !town || err != ErrNotEnough {
			t.Fatalf("spend 3 元宝: %v %v", town, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if st := town(); st.gold != 15500 || st.all != 23000 || st.gold2 != 2 {
		t.Fatalf("after spending: gold %d all %d 元宝 %d", st.gold, st.all, st.gold2)
	}
	// a type 116 town's helpers leave it alone
	if _, town, _ := townGoldHeld(ctx, game.DB.Queries, player.ID, town2Activity98); town {
		t.Fatal("townGoldHeld took a TOWN2")
	}
}
