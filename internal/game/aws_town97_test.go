package game

import (
	"context"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 97 (2026-12-11): ACTIVITY_TYPE_TOWN (116), 荒野假日开拓记 5523 and its
// task page 5534: the five CS_11202 cmds, the gold piles, 65010 / 65011 and
// the 9002 / 9003 / 1006 tasks.

const (
	townActivity97 = uint32(5523)
	townTasks97    = uint32(5534)
	townLv2Task    = uint32(20446) // 9002: 小镇等级达至LV.2
	ranchLv2Task   = uint32(20443) // 9003 group 1: 牧场等级达到LV.2
	farmLv5Task    = uint32(20463) // 9003 group 2: 农场达到LV.5
	coinTask       = uint32(20460) // 1006 1004/65011: 提交1000000个拓荒金币 (1e9)
)

func TestTownData(t *testing.T) {
	fullManualFixture(t)
	if len(townLevels) != 15 || len(townWorks) != 53 {
		t.Fatalf("rows: %d levels, %d workplaces", len(townLevels), len(townWorks))
	}
	if townNext[1] != 2 || townNext[5] != 6 || townNext[6] != 0 || townNext[131] != 132 || townNext[141] != 0 {
		t.Fatalf("next: 1->%d 5->%d 6->%d 131->%d 141->%d", townNext[1], townNext[5], townNext[6], townNext[131], townNext[141])
	}
	if townLevels[1].Gold != 50000 || townLevels[1].Exp != 30 || townLevels[15].GoldMax != 99999999000 || townLevels[2].UnlockChara != 3 {
		t.Fatalf("levels %+v / %+v", townLevels[1], townLevels[15])
	}
	if townItemActivity(65010) != townActivity97 || townItemActivity(65011) != townActivity97 || townItemActivity(65014) != 0 || townItemActivity(66001) != 0 {
		t.Fatal("town items")
	}
	if townExpItem(townActivity97) != 65010 {
		t.Fatalf("exp item %d", townExpItem(townActivity97))
	}
	if town, ok := townActivity(); !ok || town.ID != townActivity97 {
		t.Fatalf("town %d %v", town.ID, ok)
	}
	if taskConfigs[townLv2Task].SubType != taskSubTownLevel || taskConfigs[ranchLv2Task].SubType != taskSubTownPlace {
		t.Fatal("task sub types")
	}
	if kind, item, count, ok := materialTask(taskConfigs[coinTask]); !ok || kind != 1004 || item != 65011 || count != 1_000_000_000 {
		t.Fatalf("20460 %d %d %d %v", kind, item, count, ok)
	}
}

func TestTownGold(t *testing.T) {
	fullManualFixture(t)
	const t0 = uint32(1_700_000_000)
	// a ranch LV.1 (1000/s) and group 5's LV.1 (type 2; the office, group 8, adds 0)
	office := townNext[101]
	st := townState{places: map[uint32]uint32{2: t0, office: t0}, slots: map[uint32]townSlot{}}
	st.row.Data2 = 3
	ratio := townWorks[office].GoldGain
	if townWorks[office].Type != townTypeRatio || ratio == 0 || st.ratio() != ratio {
		t.Fatalf("office %+v ratio %d", townWorks[office], st.ratio())
	}
	want := uint64(1000) * 100 * (10000 + ratio) / 10000
	if got := st.total(t0 + 100); got != want {
		t.Fatalf("total %d want %d", got, want)
	}
	st.settle(t0 + 100)
	if st.gold != want || st.places[2] != t0+100 || st.total(t0+100) != want {
		t.Fatalf("settled %d %v", st.gold, st.places)
	}
	// capped by the level's gold_max
	st.gold = st.limit() - 10
	if st.total(t0+200) != st.limit() {
		t.Fatalf("cap %d limit %d", st.total(t0+200), st.limit())
	}
	// list 3 splits it as the client adds it back
	parts := townGoldParts(12_345_678_901)
	if parts != [3]uint32{678_901, 345, 12} {
		t.Fatalf("parts %v", parts)
	}
}

func TestTownFlow(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	ctx := context.Background()
	open := openForTest(t, townActivity97)
	llTaskActivity(t, townTasks97)
	const t0 = uint32(1_700_000_000)

	apply := func(req *protobuf.CS_11202, now uint32) (*protobuf.SC_11203, error) {
		t.Helper()
		reply := &protobuf.SC_11203{}
		err := game.tx(ctx, client, func(tx *Tx) error { return tx.townApply(open, req, now, reply) })
		if err != nil && !refused(err) {
			t.Fatal(err)
		}
		return reply, err
	}
	town := func(now uint32) townState {
		t.Helper()
		st, err := loadTown(ctx, game.DB.Queries, player.ID, open, now)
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
				if a.id == townTasks97 && tk.taskID == id {
					return tk.progress
				}
			}
		}
		t.Fatalf("task %d not listed", id)
		return 0
	}

	// a new town: level 1, the ranch at LV.0
	info := activityPTInfo(t, game, player, townActivity97)
	lists := info.GetDate1KeyValueList()
	if info.GetData2() != 1 || len(lists) != 3 || len(lists[0].GetValueList()) != 1 || lists[0].GetValueList()[0].GetKey() != 1 {
		t.Fatalf("new town data2 %d lists %v", info.GetData2(), lists)
	}
	if task(townLv2Task) != 1 || task(ranchLv2Task) != 0 {
		t.Fatalf("new town tasks %d %d", task(townLv2Task), task(ranchLv2Task))
	}

	// the ranch LV.0 -> LV.1 costs nothing, gives its 10 exp
	reply, err := apply(ops(townActivity97, 2, 1, 0), t0)
	if err != nil || len(reply.GetNumber()) != 1 || reply.GetNumber()[0] != t0 {
		t.Fatalf("ranch LV.1: %v %v", err, reply.GetNumber())
	}
	if a := reply.GetAwardList(); len(a) != 1 || a[0].GetId() != 65010 || a[0].GetNumber() != 10 {
		t.Fatalf("awards %v", a)
	}
	if st := town(t0); st.row.Data1 != 10 || st.places[2] != t0 || len(st.places) != 1 {
		t.Fatalf("after LV.1: exp %d places %v", st.row.Data1, st.places)
	}
	// LV.1 -> LV.2 costs 50000: 49 s of 1000/s isn't enough
	if _, err := apply(ops(townActivity97, 2, 2, 0), t0+49); !refused(err) {
		t.Fatalf("LV.2 with 49000: %v", err)
	}
	// cmd 5 settles 100 s
	if reply, err := apply(ops(townActivity97, 5, 0, 0), t0+100); err != nil || len(reply.GetNumber()) != 2 || reply.GetNumber()[1] != t0+100 {
		t.Fatalf("settle %v %v", err, reply.GetNumber())
	}
	if st := town(t0 + 100); st.gold != 100_000 || st.places[2] != t0+100 {
		t.Fatalf("settled %d %v", st.gold, st.places)
	}
	if _, err := apply(ops(townActivity97, 2, 2, 0), t0+100); err != nil {
		t.Fatalf("LV.2: %v", err)
	}
	if st := town(t0 + 100); st.gold != 50_000 || st.row.Data1 != 20 || st.places[3] != t0+100 {
		t.Fatalf("after LV.2: gold %d exp %d places %v", st.gold, st.row.Data1, st.places)
	}
	if task(ranchLv2Task) != 2 {
		t.Fatalf("ranch task %d", task(ranchLv2Task))
	}
	// LV.2 -> LV.3 needs town level 2 (中型牧场LV.3's town_level is 2 on 4; LV.2's is 1, so gold decides)
	if _, err := apply(ops(townActivity97, 2, 999, 0), t0+100); !refused(err) {
		t.Fatalf("unknown workplace: %v", err)
	}
	if _, err := apply(ops(townActivity97, 2, 1, 0), t0+100); !refused(err) {
		t.Fatalf("a workplace no longer held: %v", err)
	}

	// the town: 50000 gold, 30 exp; 20 exp is short
	if _, err := apply(ops(townActivity97, 1, 0, 0), t0+100); !refused(err) {
		t.Fatalf("town LV.2 with 20 exp: %v", err)
	}
	give(65010, 10) // exp, not the wallet
	give(65011, 1)  // 1 coin = 1000
	if st := town(t0 + 100); st.row.Data1 != 30 || st.gold != 51_000 {
		t.Fatalf("after drops: exp %d gold %d", st.row.Data1, st.gold)
	}
	if reply, err := apply(ops(townActivity97, 1, 0, 0), t0+100); err != nil || len(reply.GetNumber()) != 1 {
		t.Fatalf("town LV.2: %v", err)
	}
	if st := town(t0 + 100); st.level() != 2 || st.gold != 1000 || st.row.Data1 != 30 {
		t.Fatalf("after town LV.2: level %d gold %d exp %d", st.level(), st.gold, st.row.Data1)
	}
	if task(townLv2Task) != 2 || task(farmLv5Task) != 0 {
		t.Fatalf("town tasks %d %d", task(townLv2Task), task(farmLv5Task))
	}

	// slots: 3 at level 2, the commander's ships, one slot each
	ship, err := game.DB.CreateShip(ctx, NewShip(player.ID, 299011))
	if err != nil {
		t.Fatal(err)
	}
	other, err := game.DB.CreateShip(ctx, NewShip(player.ID, 299011))
	if err != nil {
		t.Fatal(err)
	}
	ships := func(kv ...uint32) *protobuf.CS_11202 {
		req := ops(townActivity97, 3, 0, 0)
		for i := 0; i+1 < len(kv); i += 2 {
			req.Kvargs1 = append(req.Kvargs1, &protobuf.KVDATA{Key: proto.Uint32(kv[i]), Value: proto.Uint32(kv[i+1])})
		}
		return req
	}
	if _, err := apply(ships(4, ship.ID), t0+100); !refused(err) {
		t.Fatalf("slot 4 at level 2: %v", err)
	}
	if _, err := apply(ships(1, 999_999), t0+100); !refused(err) {
		t.Fatalf("someone else's ship: %v", err)
	}
	if _, err := apply(ships(1, ship.ID, 2, ship.ID), t0+100); !refused(err) {
		t.Fatalf("a ship in two slots: %v", err)
	}
	if _, err := apply(ships(1, ship.ID), t0+100); err != nil {
		t.Fatalf("slot 1: %v", err)
	}
	if _, err := apply(ships(1, other.ID), t0+200); err != nil {
		t.Fatalf("slot 1 changed: %v", err)
	}
	if st := town(t0 + 200); st.slots[1] != (townSlot{ship: other.ID, start: t0 + 100}) {
		t.Fatalf("slot 1 %+v (a changed ship keeps the start)", st.slots[1])
	}
	// bubbles: one every 5400 s
	bubble := func(pos ...uint32) *protobuf.CS_11202 {
		req := ops(townActivity97, 4, 0, 0)
		req.ArgList = pos
		return req
	}
	if _, err := apply(bubble(1), t0+100+5399); !refused(err) {
		t.Fatalf("bubble too early: %v", err)
	}
	if _, err := apply(bubble(2), t0+100+5400); !refused(err) {
		t.Fatalf("empty slot's bubble: %v", err)
	}
	if reply, err := apply(bubble(1), t0+100+5400); err != nil || len(reply.GetNumber()) != 1 || reply.GetNumber()[0] != t0+100+5400 || len(reply.GetAwardList()) != 0 {
		t.Fatalf("bubble: %v %v", err, reply)
	}
	if st := town(t0 + 5500); st.slots[1].start != t0+5500 {
		t.Fatalf("slot after the bubble %+v", st.slots[1])
	}
	if _, err := apply(ops(townActivity97, 9, 0, 0), t0+5500); !refused(err) {
		t.Fatalf("cmd 9: %v", err)
	}

	// SC_11200: list 2 by slot (ship, start), list 3 the settled gold
	info = activityPTInfo(t, game, player, townActivity97)
	lists = info.GetDate1KeyValueList()
	if info.GetData1() != 30 || info.GetData2() != 2 || len(lists) != 3 {
		t.Fatalf("SC_11200 %v", info)
	}
	if s := lists[1].GetValueList(); len(s) != 1 || s[0].GetKey() != other.ID || s[0].GetValue() != t0+5500 {
		t.Fatalf("list 2 %v", s)
	}
	if g := lists[2].GetValueList(); len(g) != 3 || g[0].GetValue() != 1000 || g[1].GetValue() != 0 {
		t.Fatalf("list 3 %v", g)
	}

	// 1006 1004/65011: the total gold, the piles counted (a long-past start)
	if p := task(coinTask); p < 1000 {
		t.Fatalf("coin task progress %d", p)
	}
	if err := game.tx(ctx, client, func(tx *Tx) error {
		if town, err := tx.spendTownGold(townActivity97, 2_000_000_000); !town || err != ErrNotEnough {
			t.Fatalf("spend over the cap: %v %v", town, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	nowSt := town(uint32(time.Now().Unix()))
	before := nowSt.total(uint32(time.Now().Unix()))
	if err := game.tx(ctx, client, func(tx *Tx) error {
		_, err := tx.spendTownGold(townActivity97, 1000)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if after := town(uint32(time.Now().Unix())).gold; after+1000 < before || after+1000 > before+5000 {
		t.Fatalf("spent 1000: before %d after %d", before, after)
	}
}
