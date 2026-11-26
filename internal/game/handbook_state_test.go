package game

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

func fullManualFixture(t *testing.T) (*Game, db.Commander, time.Time) {
	t.Helper()
	g, p, now := newServerFixture(t)
	if err := LoadGameData(); err != nil {
		t.Fatal(err)
	}
	return g, p, now
}

func manualSQL(t *testing.T, g *Game, query string, args ...any) {
	t.Helper()
	if err := g.DB.HandbookWrite(context.Background(), query, args...); err != nil {
		t.Fatal(err)
	}
}

func TestFullManualStateGroups(t *testing.T) {
	g, p, now := fullManualFixture(t)
	ctx := context.Background()
	manualSQL(t, g, "UPDATE commanders SET oil_field_level=1,gold_field_level=5,oil_field_upgrade_at=?,level=19 WHERE id=?", time.Now().Unix()-1, p.ID)
	ship := addManualFixtureShip(t, g, p.ID, 20)
	manualSQL(t, g, "INSERT INTO ship_skills(ship_id,skill_id,level,exp) VALUES(?,?,5,0)", ship.ID, 1)
	for _, r := range [][4]uint32{{101, 1, 3, 1}, {102, 1, 2, 1}, {103, 1, 5, 1}} {
		manualSQL(t, g, "INSERT INTO chapter_progress(commander_id,chapter_id,progress,kill_boss_count,kill_enemy_count,take_box_count) VALUES(?,?,100,?,?,?)", p.ID, r[0], r[1], r[2], r[3])
	}
	// Hard and event stars do not count toward the ordinary campaign total.
	manualSQL(t, g, "INSERT INTO chapter_progress(commander_id,chapter_id,progress,kill_boss_count,kill_enemy_count,take_box_count) VALUES(?,10101,100,999,999,999)", p.ID)
	expected := map[uint32]uint32{22013: 2, 22036: 5, 22064: 5, 22075: 5, 22093: 5, 23043: 2,
		22018: 8, 22021: 20, 22028: 19, 23042: 5, 22012: 1, 23001: 5, 23501: 8}
	for id, want := range expected {
		added, err := acceptTasks(ctx, g.DB.Queries, p.ID, []uint32{id}, uint32(now.Unix()))
		if err != nil || added == nil {
			t.Fatalf("accept %d: %v", id, err)
		}
		got := fixtureTask(t, g, p.ID, id)
		if got.Progress != want || got.SubmitTime != 0 {
			t.Fatalf("task %d got=%+v want=%d", id, got, want)
		}
	}
	before := fixtureTask(t, g, p.ID, 22013)
	if _, err := g.DB.SubmitTask(ctx, db.SubmitTaskParams{CommanderID: p.ID, TaskID: 22013, SubmitTime: 456}); err != nil {
		t.Fatal(err)
	}
	manualSQL(t, g, "UPDATE commanders SET gold_field_level=8 WHERE id=?", p.ID)
	if _, err := syncManualStateTasks(ctx, g.DB.Queries, p.ID); err != nil {
		t.Fatal(err)
	}
	if got := fixtureTask(t, g, p.ID, 22013); got.Progress != before.Progress || got.SubmitTime != 456 || got.AcceptTime != before.AcceptTime {
		t.Fatal("claim or timestamps altered")
	}
	if changed, err := syncManualStateTasks(ctx, g.DB.Queries, p.ID); err != nil || changed != nil {
		t.Fatalf("not idempotent: %v %v", changed, err)
	}
}

func TestFullManualEquipmentOwnedAndUpgradeBoundaries(t *testing.T) {
	g, p, now := fullManualFixture(t)
	ctx := context.Background()
	stats, err := handbookEquipment()
	if err != nil {
		t.Fatal(err)
	}
	var purple, plus8 uint32
	for id, c := range equipTemplates {
		if stats[equipRoot(id)].Rarity >= 4 && c.Prev == 0 {
			purple = id
		}
		steps := 0
		cur := id
		for steps < 20 && equipTemplates[cur].Prev != 0 {
			steps++
			cur = equipTemplates[cur].Prev
		}
		if steps == 8 && stats[equipRoot(id)].Rarity >= 2 {
			plus8 = id
		}
	}
	if purple == 0 || plus8 == 0 {
		t.Fatal("no equipment fixture")
	}
	manualSQL(t, g, "INSERT INTO commander_equipments VALUES(?,?,2)", p.ID, purple)
	s := addManualFixtureShip(t, g, p.ID, 1)
	manualSQL(t, g, "INSERT INTO ship_equipments(ship_id,pos,equip_id,skin_id) VALUES(?,1,?,0)", s.ID, purple)
	manualSQL(t, g, "INSERT INTO commander_equipments VALUES(?,?,1)", p.ID, plus8)
	for id, want := range map[uint32]uint32{22032: 3, 22074: 1, 22097: 1, 23052: 1, 23049: 4} {
		if _, err := acceptTasks(ctx, g.DB.Queries, p.ID, []uint32{id}, uint32(now.Unix())); err != nil {
			t.Fatal(err)
		}
		if got := fixtureTask(t, g, p.ID, id).Progress; got != want {
			t.Fatalf("%d got%d want%d", id, got, want)
		}
	}
}

func TestFullManualBoxSuccessFailureQuantityAndNoFutureInheritance(t *testing.T) {
	g, p, now := fullManualFixture(t)
	ctx := context.Background()
	if _, err := acceptTasks(ctx, g.DB.Queries, p.ID, []uint32{22015}, uint32(now.Unix())); err != nil {
		t.Fatal(err)
	}
	manualSQL(t, g, "INSERT INTO commander_items VALUES(?,30011,6)", p.ID)
	_, _, err := g.commit(ctx, p.ID, func(tx *Tx) error { _, err := tx.useItem(30011, 6, nil); return err })
	if err != nil {
		t.Fatal(err)
	}
	if got := fixtureTask(t, g, p.ID, 22015).Progress; got != 6 {
		t.Fatalf("successful six boxes counted %d", got)
	}
	_, _, err = g.commit(ctx, p.ID, func(tx *Tx) error { _, err := tx.useItem(30011, 1, nil); return err })
	if err == nil {
		t.Fatal("empty box use succeeded")
	}
	if got := fixtureTask(t, g, p.ID, 22015).Progress; got != 6 {
		t.Fatal("failure counted")
	}
	if _, err := acceptTasks(ctx, g.DB.Queries, p.ID, []uint32{22023}, uint32(now.Unix())); err != nil {
		t.Fatal(err)
	}
	if got := fixtureTask(t, g, p.ID, 22023).Progress; got != 0 {
		t.Fatal("lifetime boxes inherited contrary to reference")
	}
	if _, err := syncManualStateTasks(ctx, g.DB.Queries, p.ID); err != nil {
		t.Fatal(err)
	}
	if got := fixtureTask(t, g, p.ID, 22015).Progress; got != 6 {
		t.Fatal("sync doubled boxes")
	}
}

func TestFullManualAll199ConfigAcceptanceAndPreservation(t *testing.T) {
	g, p, now := fullManualFixture(t)
	ctx := context.Background()
	count := 0
	for id, c := range taskConfigs {
		if c.Type != 17 {
			continue
		}
		count++
		if _, err := acceptTasks(ctx, g.DB.Queries, p.ID, []uint32{id}, uint32(now.Unix())); err != nil {
			t.Fatalf("task %d: %v", id, err)
		}
		if fixtureTask(t, g, p.ID, id).SubmitTime != 0 {
			t.Fatalf("automatic claim %d", id)
		}
	}
	if count != 199 {
		t.Fatalf("scope=%d", count)
	}
	if _, err := syncManualStateTasks(ctx, g.DB.Queries, p.ID); err != nil {
		t.Fatal(err)
	}
	resources, err := g.DB.ListResources(ctx, p.ID)
	if err != nil || len(resources) != 0 {
		t.Fatal("state sync granted rewards")
	}
	other, err := g.DB.CreateCommander(ctx, db.CreateCommanderParams{AccountID: 222, Name: "Other", StarterShip: 101171, RegisteredAt: now.Unix()})
	if err != nil {
		t.Fatal(err)
	}
	addManualFixtureShip(t, g, other.ID, 100)
	if fixtureTask(t, g, p.ID, 22021).Progress != 0 {
		t.Fatal("another role counted")
	}
}

func TestFullManualEntryGateAndClientEventForgery(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: p.ID}
	if err := g.handleHandbookGetTasks(client, &protobuf.CS_22302{Id: proto.Uint32(100201), Index: proto.Uint32(1)}); err != nil {
		t.Fatal(err)
	}
	rows, err := g.DB.ListTasks(context.Background(), p.ID)
	if err != nil || len(rows) != 0 {
		t.Fatal("locked phase accepted")
	}
	if err := g.handleClientTaskEvent(client, &protobuf.CS_20016{EventType: proto.Uint32(50), EventCount: proto.Uint32(99)}); err != nil {
		t.Fatal(err)
	}
	if value, err := taskCounter(context.Background(), g.DB.Queries, p.ID, 50, 0); err != nil || value != 0 {
		t.Fatal("forged backend event accepted")
	}
}

func TestFullManualBuildingPendingAndCleaningDays(t *testing.T) {
	if handbookFieldLevel(1, 200, 100) != 1 || handbookFieldLevel(1, 100, 100) != 2 || handbookFieldLevel(2, 0, 100) != 2 {
		t.Fatal("building timer boundary")
	}
	g, p, now := fullManualFixture(t)
	for _, at := range []time.Time{now, now.Add(time.Hour), now.AddDate(0, 0, 1)} {
		if _, _, err := g.commit(context.Background(), p.ID, func(tx *Tx) error { return manualCleanDay(tx, at) }); err != nil {
			t.Fatal(err)
		}
	}
	if value, err := taskCounter(context.Background(), g.DB.Queries, p.ID, 171, 0); err != nil || value != 2 {
		t.Fatalf("clean days %d %v", value, err)
	}
}

func TestFullManualBreakoutStagesAndFullStrength(t *testing.T) {
	g, p, now := fullManualFixture(t)
	ctx := context.Background()
	for _, id := range []uint32{101171, 101172, 101173, 101174} {
		s := addManualFixtureShip(t, g, p.ID, 100)
		manualSQL(t, g, "UPDATE ships SET template_id=? WHERE id=?", id, s.ID)
	}
	for id, want := range map[uint32]uint32{22031: 1, 22044: 1, 22051: 1, 22061: 1, 22072: 0} {
		if _, err := acceptTasks(ctx, g.DB.Queries, p.ID, []uint32{id}, uint32(now.Unix())); err != nil {
			t.Fatal(err)
		}
		if got := fixtureTask(t, g, p.ID, id).Progress; got != want {
			t.Fatalf("%d got=%d want=%d", id, got, want)
		}
	}
	ships, err := g.DB.ListShipsByCommander(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	s := ships[0]
	if err := newTx(ctx, g.DB.Queries, p.ID).maxShipStrength(s, []uint32{2, 3, 5, 6}); err != nil {
		t.Fatal(err)
	}
	if _, err := syncManualStateTasks(ctx, g.DB.Queries, p.ID); err != nil {
		t.Fatal(err)
	}
	if got := fixtureTask(t, g, p.ID, 22072).Progress; got != 1 {
		t.Fatalf("full strengthen=%d", got)
	}
	pr := addManualFixtureShip(t, g, p.ID, 100)
	manualSQL(t, g, "UPDATE ships SET template_id=299011 WHERE id=?", pr.ID)
	manualSQL(t, g, "INSERT INTO ship_strengths VALUES(?,30,0)", pr.ID)
	if _, err := syncManualStateTasks(ctx, g.DB.Queries, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := acceptTasks(ctx, g.DB.Queries, p.ID, []uint32{22084}, uint32(now.Unix())); err != nil {
		t.Fatal(err)
	}
	if got := fixtureTask(t, g, p.ID, 22084).Progress; got != 2 {
		t.Fatalf("PR max not counted, progress=%d", got)
	}
}

func TestFullManualClaimPagePtAndDuplicateReward(t *testing.T) {
	g, p, now := fullManualFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: p.ID}
	manualSQL(t, g, "UPDATE commanders SET oil_field_level=2,gold_field_level=1 WHERE id=?", p.ID)
	if _, err := acceptTasks(ctx, g.DB.Queries, p.ID, []uint32{22013, 23510}, uint32(now.Unix())); err != nil {
		t.Fatal(err)
	}
	claim, ok, err := g.taskClaim(ctx, p.ID, 22013)
	if err != nil || !ok {
		t.Fatalf("claim eligible %v %v", ok, err)
	}
	if _, err := g.claimTasks(ctx, client, []taskClaimed{claim}, nil); err != nil {
		t.Fatal(err)
	}
	finished, err := g.DB.ListHandbookPageFinished(ctx, db.ListHandbookPageFinishedParams{CommanderID: p.ID, PageID: 100101})
	if err != nil {
		t.Fatal(err)
	}
	if handbookPageConfigs[100101].pt(finished) != 1 {
		t.Fatal("page pt not one")
	}
	items, err := g.DB.ListItems(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.claimTasks(ctx, client, []taskClaimed{claim}, nil); err == nil {
		t.Fatal("stale duplicate claim accepted")
	}
	after, err := g.DB.ListItems(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != len(after) {
		t.Fatal("duplicate granted items")
	}
	for i := range items {
		if items[i] != after[i] {
			t.Fatal("duplicate changed items")
		}
	}
	if fixtureTask(t, g, p.ID, 23510).Progress != 1 {
		t.Fatal("phase count wrong")
	}
	for _, id := range []uint32{22011, 22012, 22014, 22015, 22016} {
		manualSQL(t, g, "INSERT INTO commander_handbook_finished VALUES(?,?,?)", p.ID, 100101, id)
	}
	if _, err := syncManualStateTasks(ctx, g.DB.Queries, p.ID); err != nil {
		t.Fatal(err)
	}
	if fixtureTask(t, g, p.ID, 23510).Progress != 6 {
		t.Fatal("phase count recovery wrong")
	}
}

func TestFullManualClientTaskAllTwelveAndOverflow(t *testing.T) {
	g, p, now := fullManualFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: p.ID}
	count := 0
	for id, c := range taskConfigs {
		if c.Type != 17 || !clientTaskSubType(c.SubType) {
			continue
		}
		count++
		if _, err := acceptTasks(ctx, g.DB.Queries, p.ID, []uint32{id}, uint32(now.Unix())); err != nil {
			t.Fatal(err)
		}
		if err := g.handleClientTaskEvent(client, &protobuf.CS_20016{EventType: proto.Uint32(c.SubType), EventTarget: proto.Uint32(0), EventCount: proto.Uint32(1)}); err != nil {
			t.Fatal(err)
		}
		if fixtureTask(t, g, p.ID, id).Progress != 1 {
			t.Fatalf("client task %d", id)
		}
	}
	if count != 12 {
		t.Fatalf("client scope=%d", count)
	}
	if _, ok := taskUpdate(taskProgressAppend, ^uint32(0), 1); ok {
		t.Fatal("uint32 wrap accepted")
	}
}

// Event delivery for every configured behavior task, using synthetic events.
// This is not proof that an unsupported world/multiplayer handler emits them.
func TestFullManualEveryBehaviorConfigEventDelivery(t *testing.T) {
	g, p, now := fullManualFixture(t)
	ctx := context.Background()
	count := 0
	for id, c := range taskConfigs {
		if c.Type != 17 || manualStateTask(c) {
			continue
		}
		count++
		if _, err := acceptTasks(ctx, g.DB.Queries, p.ID, []uint32{id}, uint32(now.Unix())); err != nil {
			t.Fatal(err)
		}
		// Clear only THIS fixture's row to isolate target filtering and clamp.
		manualSQL(t, g, "UPDATE commander_tasks SET progress=0 WHERE commander_id=? AND task_id=?", p.ID, id)
		target := uint32(0)
		if c.target.min != nil {
			target = *c.target.min
		} else if len(c.target.ids) > 0 {
			target = c.target.ids[0]
		}
		if _, err := g.applyTaskEvents(ctx, g.DB.Queries, p.ID, []TaskEvent{{SubType: c.SubType, Target: target, Count: c.TargetNum}}); err != nil {
			t.Fatal(err)
		}
		if got := fixtureTask(t, g, p.ID, id); got.Progress != c.TargetNum || got.SubmitTime != 0 {
			t.Fatalf("event task=%d got=%+v want=%d", id, got, c.TargetNum)
		}
	}
	if count < 100 {
		t.Fatalf("unexpected behavior coverage=%d", count)
	}
}

func TestFullManualWorldShopLimitsAndRollback(t *testing.T) {
	g, p, now := fullManualFixture(t)
	ctx := context.Background()
	state := &worldState{ActivateTime: uint32(now.Unix()), MapID: 1, Count: worldCountInfo{Progress: worldSystemDailyTask}}
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	manualSQL(t, g, "INSERT INTO world_states VALUES(?,?)", p.ID, raw)
	manualSQL(t, g, "INSERT INTO commander_resources(commander_id,resource_id,amount) VALUES(?,?,1000)", p.ID, worldResource)
	if _, err := acceptTasks(ctx, g.DB.Queries, p.ID, []uint32{23103}, uint32(now.Unix())); err != nil {
		t.Fatal(err)
	}
	goods := shopTemplate[100001]
	_, _, err = g.commit(ctx, p.ID, func(tx *Tx) error { _, err := tx.buyWorldManualGoods(100001, 1, goods, now); return err })
	if err != nil {
		t.Fatal(err)
	}
	if fixtureTask(t, g, p.ID, 23103).Progress != 1 {
		t.Fatal("world exchange task not counted")
	}
	before, err := g.DB.ListResources(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = g.commit(ctx, p.ID, func(tx *Tx) error { _, err := tx.buyWorldManualGoods(100001, 100, goods, now); return err })
	if err == nil {
		t.Fatal("over-limit exchange accepted")
	}
	after, err := g.DB.ListResources(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(before) != len(after) {
		t.Fatal("refusal changed resources")
	}
	for i := range before {
		if before[i] != after[i] {
			t.Fatal("refusal charged resources")
		}
	}
}

func TestFullManualLoopModeAndEmptyEnhanceBoundaries(t *testing.T) {
	g, p, now := fullManualFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: p.ID}
	s := addManualFixtureShip(t, g, p.ID, 30)
	manualSQL(t, g, "INSERT INTO commander_resources VALUES(?,?,1000)", p.ID, ResourceOil)
	fleet := &protobuf.FLEET_INFO{Id: proto.Uint32(0), MainTeam: []*protobuf.TEAM_INFO{{Id: proto.Uint32(1), ShipList: []uint32{s.ID}}}}
	if err := g.handleTracking13101(client, &protobuf.CS_13101{Id: proto.Uint32(101), Fleet: fleet, LoopFlag: proto.Uint32(1)}); err != nil {
		t.Fatal(err)
	}
	if chapter, err := loadChapter(ctx, g.DB.Queries, p.ID); err != nil || chapter != nil {
		t.Fatal("uncleared loop accepted")
	}
	manualSQL(t, g, "INSERT INTO chapter_progress(commander_id,chapter_id,progress) VALUES(?,101,100)", p.ID)
	if err := g.handleTracking13101(client, &protobuf.CS_13101{Id: proto.Uint32(101), Fleet: fleet, LoopFlag: proto.Uint32(1)}); err != nil {
		t.Fatal(err)
	}
	chapter, err := loadChapter(ctx, g.DB.Queries, p.ID)
	if err != nil || chapter == nil || chapter.info.GetLoopFlag() != 1 {
		t.Fatal("loop flag not persisted")
	}
	if _, err := acceptTasks(ctx, g.DB.Queries, p.ID, []uint32{23031}, uint32(now.Unix())); err != nil {
		t.Fatal(err)
	}
	if err := g.handleModShip(client, &protobuf.CS_12017{ShipId: proto.Uint32(s.ID)}); err != nil {
		t.Fatal(err)
	}
	if fixtureTask(t, g, p.ID, 23031).Progress != 0 {
		t.Fatal("empty enhance counted")
	}
}

func TestFullManualDormAcceptedActionNotExistingOccupancy(t *testing.T) {
	g, p, now := fullManualFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: p.ID}
	s := addManualFixtureShip(t, g, p.ID, 10)
	manualSQL(t, g, "INSERT INTO dorm_ships(ship_id,commander_id,floor,pop_at) VALUES(?,?,1,?)", s.ID, p.ID, time.Now().Unix()+3600)
	if _, err := acceptTasks(ctx, g.DB.Queries, p.ID, []uint32{23057}, uint32(now.Unix())); err != nil {
		t.Fatal(err)
	}
	if fixtureTask(t, g, p.ID, 23057).Progress != 0 {
		t.Fatal("existing dorm incorrectly credited")
	}
	manualSQL(t, g, "DELETE FROM dorm_ships WHERE ship_id=?", s.ID)
	if err := g.handleDormAddShip(client, &protobuf.CS_19002{ShipId: proto.Uint32(s.ID), Type: proto.Uint32(1)}); err != nil {
		t.Fatal(err)
	}
	if fixtureTask(t, g, p.ID, 23057).Progress != 1 {
		t.Fatal("successful dorm placement not counted")
	}
}
