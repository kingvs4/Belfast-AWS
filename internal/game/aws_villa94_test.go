package game

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 94 (2026-12-11): ACTIVITY_TYPE_HOLIDAY_VILLA (125), 5951 and its task
// page 5952: the villa's items live in its list 1, the wharf's fleet tasks
// (type 16, sub_type 1007) are repeatable and bring activity_holiday_trans's
// award, cmd 2 records a clicked site, cmd 1 (the exchange) is refused.

const (
	villaActivity94 = uint32(5951)
	villaTasks94    = uint32(5952)
	villaSmallFleet = uint32(23727) // 66006 x1 -> 66001 x200, 66002 x200
	villaCruise     = uint32(23730) // 66006 x2 -> 66005 x1000
	villaExchange   = uint32(23725) // type 6: 66001 x1000, 66003 x1600, 66004 x2400
)

func TestHolidayVillaData(t *testing.T) {
	fullManualFixture(t)
	if len(holidayTrans) != 4 || len(holidaySites) != 57 || len(holidayTransByTask[villaSmallFleet]) != 2 {
		t.Fatalf("rows: %d fleets, %d sites, fleet 23727 %v", len(holidayTrans), len(holidaySites), holidayTransByTask[villaSmallFleet])
	}
	for _, id := range []uint32{66001, 66002, 66003, 66004, 66005, 66006} {
		if holidayVillaItemActivity(id) != villaActivity94 {
			t.Fatalf("item %d not kept by 5951", id)
		}
	}
	if holidayVillaItemActivity(pacmanGift) != 0 || holidayVillaItemActivity(vitemRemasterTicket) != 0 {
		t.Fatal("another item kept by the villa")
	}
	// virtual_type 0 items linked to other activities: 巡游点数 59583 (7017, type 54), 修理工具 65104 (50116, type 129)
	if holidayVillaItemActivity(59583) != 0 || holidayVillaItemActivity(65104) != 0 {
		t.Fatal("an item of another activity kept by the villa")
	}
	// a 1007 task of another activity's bag is not served: no such task in the data
	// (24214-24233 are 1001, the atelier's), so made up; 1004 is TOWN 5523's bag
	made := taskConfig{Type: taskTypeActivityCircle, SubType: taskSubMaterialSet, TargetNum: 1, TargetID: json.RawMessage(`1005`), TargetID2: json.RawMessage(`[[66006,1]]`)}
	if _, _, ok := materialSetTask(made); !ok {
		t.Fatal("made-up villa 1007 task not served")
	}
	made.TargetID = json.RawMessage(`1004`)
	if _, _, ok := materialSetTask(made); ok {
		t.Fatal("a 1007 task of TOWN 5523's bag served")
	}
	if !activityTaskCircle(taskConfigs[villaSmallFleet]) || activityTaskCircle(taskConfigs[villaExchange]) {
		t.Fatal("circle: the fleets repeat, the exchange task doesn't")
	}
	if act, items, ok := materialSetTask(taskConfigs[villaCruise]); !ok || act != villaActivity94 || len(items) != 1 || items[0] != [2]uint32{66006, 2} {
		t.Fatalf("23730 %d %v %v", act, items, ok)
	}
	if _, items, ok := materialSetTask(taskConfigs[villaExchange]); !ok || len(items) != 3 {
		t.Fatalf("23725 %v %v", items, ok)
	}
	// every 1007 task served is a holiday villa's; the BUFF pages' are left out (D142)
	served := 0
	for id, config := range taskConfigs {
		if act, _, ok := materialSetTask(config); ok {
			served++
			if activitySnapshot().configs[act].Type != activityTypeHolidayVilla {
				t.Fatalf("task %d served for %d", id, act)
			}
		}
	}
	if served < 5 {
		t.Fatalf("%d 1007 tasks served", served)
	}
}

func TestHolidayVillaFlow(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	ctx := context.Background()
	// closed: the site click is not stored
	if err := game.handleActivityOperation(client, ops(villaActivity94, 2, 1, 0)); err != nil {
		t.Fatal(err)
	}
	open := openForTest(t, villaActivity94)
	llTaskActivity(t, villaTasks94)
	bag := func() map[uint32]uint32 {
		t.Helper()
		lists, err := activityKeyValues(ctx, game.DB.Queries, player.ID)
		if err != nil {
			t.Fatal(err)
		}
		got := map[uint32]uint32{}
		for _, kv := range lists[villaActivity94][virtualBagList] {
			got[kv.GetKey()] = kv.GetValue()
		}
		return got
	}
	give := func(item, n uint32) {
		t.Helper()
		if err := game.tx(ctx, client, func(tx *Tx) error {
			return tx.grantDrops([]*protobuf.DROPINFO{dropInfo(dropTypeVItem, item, n)})
		}); err != nil {
			t.Fatal(err)
		}
	}
	claim := func(id uint32) {
		t.Helper()
		if err := game.handleSubmitActivityTasks(client, &protobuf.CS_20205{ActId: proto.Uint32(villaTasks94), TaskIds: []uint32{id}}); err != nil {
			t.Fatal(err)
		}
	}
	task := func(id uint32) (uint32, bool) {
		t.Helper()
		lists, err := game.activityTaskLists(ctx, game.DB.Queries, player.ID, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range lists {
			if a.id != villaTasks94 {
				continue
			}
			for _, tk := range a.tasks {
				if tk.taskID == id {
					return tk.progress, tk.finished
				}
			}
		}
		t.Fatalf("task %d not listed", id)
		return 0, false
	}

	// wharf capacity (a daily task's award) lands in list 1, not the wallet, and is sent
	give(66006, 2)
	if b := bag(); b[66006] != 2 {
		t.Fatalf("list 1 %v", b)
	}
	if w, _ := game.DB.GetVirtualItem(ctx, db.GetVirtualItemParams{CommanderID: player.ID, ItemID: 66006}); w != 0 {
		t.Fatalf("wallet holds %d", w)
	}
	info := activityPTInfo(t, game, player, villaActivity94)
	if len(info.GetDate1KeyValueList()) != 1 || info.GetDate1KeyValueList()[0].GetKey() != 1 || len(info.GetDate1KeyValueList()[0].GetValueList()) != 1 {
		t.Fatalf("SC_11200 lists %v", info.GetDate1KeyValueList())
	}
	if p, _ := task(villaSmallFleet); p != 1 {
		t.Fatalf("23727 progress %d with capacity held", p)
	}

	// the small fleet twice: capacity taken, the fleet's award given, never finished
	claim(villaSmallFleet)
	if b := bag(); b[66006] != 1 || b[66001] != 200 || b[66002] != 200 {
		t.Fatalf("after a fleet %v", b)
	}
	if p, finished := task(villaSmallFleet); finished || p != 1 {
		t.Fatalf("23727 after a claim: progress %d finished %v", p, finished)
	}
	claim(villaSmallFleet)
	if b := bag(); b[66006] != 0 || b[66001] != 400 || b[66002] != 400 {
		t.Fatalf("after two fleets %v", b)
	}
	if p, finished := task(villaSmallFleet); finished || p != 0 {
		t.Fatalf("23727 with no capacity: progress %d finished %v", p, finished)
	}
	claim(villaSmallFleet) // no capacity: refused, nothing given
	if b := bag(); b[66001] != 400 {
		t.Fatalf("a refused fleet gave %v", b)
	}
	give(66006, 1)
	claim(villaCruise) // needs 2, holds 1
	if b := bag(); b[66005] != 0 || b[66006] != 1 {
		t.Fatalf("cruise with 1 capacity %v", b)
	}
	give(66006, 1)
	claim(villaCruise)
	if b := bag(); b[66005] != 1000 || b[66006] != 0 {
		t.Fatalf("after the cruise %v", b)
	}

	// the exchange task (type 6): every listed material taken once, then finished
	give(66001, 700)
	give(66003, 1600)
	if p, _ := task(villaExchange); p != 0 {
		t.Fatalf("23725 progress %d without the electronics", p)
	}
	give(66004, 2400)
	claim(villaExchange)
	if b := bag(); b[66001] != 100 || b[66003] != 0 || b[66004] != 0 {
		t.Fatalf("after the exchange task %v", b)
	}
	if _, finished := task(villaExchange); !finished {
		t.Fatal("23725 not finished")
	}
	give(66003, 1600)
	give(66004, 2400)
	give(66001, 900)
	claim(villaExchange) // once
	if b := bag(); b[66001] != 1000 || b[66003] != 1600 {
		t.Fatalf("a second exchange task took %v", b)
	}

	// sites
	apply := func(cmd, arg1 uint32) error {
		t.Helper()
		err := game.holidayVillaApply(client, open, ops(villaActivity94, cmd, arg1, 0))
		if err != nil && !refused(err) {
			t.Fatal(err)
		}
		return err
	}
	if err := apply(2, 99); !refused(err) {
		t.Fatalf("unknown site: %v", err)
	}
	if err := apply(1, 0); !refused(err) {
		t.Fatalf("cmd 1 (no exchange rate): %v", err)
	}
	if err := apply(2, 3); err != nil {
		t.Fatalf("site 3: %v", err)
	}
	if err := apply(2, 3); err != nil {
		t.Fatalf("site 3 again: %v", err)
	}
	if err := game.handleActivityOperation(client, ops(villaActivity94, 2, 1, 0)); err != nil {
		t.Fatal(err)
	}
	list := activityPTInfo(t, game, player, villaActivity94).GetData1List()
	if len(list) != 2 || !slices.Contains(list, 3) || !slices.Contains(list, 1) {
		t.Fatalf("data1_list %v", list)
	}
}
