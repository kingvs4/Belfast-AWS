package game

import (
	"context"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// Card D (live-test batch of 2026-12-05): activity shop purchases and the
// avatar frame that the client never saw, boss tasks that carried no
// chapter, always-open countdowns. Every test drives an entry point that
// exists without the fix (handleActivityOperation, activityList,
// handleFinishStage, endChapterAuto), so the same file fails on the old
// source and passes on the new one.

// openForTest makes activity id run for everyone, as the rerun package that
// holds it would for a commander, until the test ends.
func openForTest(t *testing.T, id uint32) activityConfig {
	t.Helper()
	original, ok := activityConfigs[id]
	if !ok {
		t.Fatalf("activity %d is not in activity_template", id)
	}
	open := original
	open.Time = gamedata.Window{Always: true}
	activityConfigs[id] = open
	t.Cleanup(func() { activityConfigs[id] = original })
	return open
}

func ops(activity, cmd, arg1, arg2 uint32) *protobuf.CS_11202 {
	return &protobuf.CS_11202{
		ActivityId: proto.Uint32(activity), Cmd: proto.Uint32(cmd),
		Arg1: proto.Uint32(arg1), Arg2: proto.Uint32(arg2),
	}
}

func monthZeroPurchases(t *testing.T, game *Game, commander uint32) map[uint32]uint32 {
	t.Helper()
	rows, err := game.DB.ListMonthShopPurchases(context.Background(), db.ListMonthShopPurchasesParams{CommanderID: commander, Month: 0})
	if err != nil {
		t.Fatal(err)
	}
	out := map[uint32]uint32{}
	for _, row := range rows {
		out[row.GoodsID] += row.Count
	}
	return out
}

// P1: a purchase has to come back as the client's own record of it
// (ActivityShop.Ctor: data1_list the goods, data2_list how many of each).
func TestActivityShopPurchasesAreServedBackAtLogin(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: player.ID}
	openForTest(t, 1000142)

	ship, bulk := activityShop[100262], activityShop[100263]
	if ship.NumLimit != 1 || bulk.NumLimit != 350 || ship.ResourceCategory != dropTypeVItem ||
		ship.ResourceType != 221018 || bulk.ResourceType != 221018 || activityShopOwner[100262] != 1000142 {
		t.Fatalf("the Helena UR shop rows are not what the card audited: %+v %+v owner %d", ship, bulk, activityShopOwner[100262])
	}
	const start = 5000
	if err := game.DB.AddVirtualItem(ctx, db.AddVirtualItemParams{CommanderID: player.ID, ItemID: 221018, Amount: start}); err != nil {
		t.Fatal(err)
	}
	lists := func() ([]uint32, []uint32) {
		info := activityPTInfo(t, game, player, 1000142)
		return info.GetData1List(), info.GetData2List()
	}
	buy := func(id, count uint32) {
		t.Helper()
		if err := game.handleActivityOperation(client, ops(1000142, 1, id, count)); err != nil {
			t.Fatal(err)
		}
	}
	wallet := func() uint32 { return walletPT(t, game, player.ID, 221018) }
	expect := func(step string, ids, counts []uint32, balance uint32) {
		t.Helper()
		gotIDs, gotCounts := lists()
		if !slices.Equal(gotIDs, ids) || !slices.Equal(gotCounts, counts) {
			t.Fatalf("%s: SC_11200 data1_list %v data2_list %v, want %v %v", step, gotIDs, gotCounts, ids, counts)
		}
		if got := wallet(); got != balance {
			t.Fatalf("%s: 221018 balance %d, want %d", step, got, balance)
		}
	}

	expect("before any purchase", nil, nil, start)
	buy(100262, 1)
	paid := start - ship.ResourceNum
	expect("one limited goods", []uint32{100262}, []uint32{1}, paid)
	// a limit of 1 refuses the second one: no payment, no second count
	buy(100262, 1)
	expect("limited goods bought twice", []uint32{100262}, []uint32{1}, paid)

	buy(100263, 5)
	paid -= bulk.ResourceNum * 5
	expect("five of the bulk goods", []uint32{100262, 100263}, []uint32{1, 5}, paid)
	// 5 + 346 is over num_limit 350: refused whole
	buy(100263, 346)
	expect("over the limit", []uint32{100262, 100263}, []uint32{1, 5}, paid)
	buy(100263, 345)
	paid -= bulk.ResourceNum * 345
	expect("up to the limit", []uint32{100262, 100263}, []uint32{1, 350}, paid)
	buy(100263, 1)
	expect("one past the limit", []uint32{100262, 100263}, []uint32{1, 350}, paid)

	// the server's own limit counts what the client is told
	if got := monthZeroPurchases(t, game, player.ID); got[100262] != 1 || got[100263] != 350 {
		t.Fatalf("stored purchases %v", got)
	}

	// purchases that are not this shop's goods or not permanent are not served
	var foreign uint32
	for _, id := range slices.Sorted(maps.Keys(activityShop)) {
		if activityShopOwner[id] != 1000142 {
			foreign = id
			break
		}
	}
	if foreign == 0 {
		t.Fatal("no goods of another shop in activity_shop_template")
	}
	for _, row := range []db.AddMonthShopPurchaseParams{
		{CommanderID: player.ID, GoodsID: foreign, Month: 0, Count: 3},
		{CommanderID: player.ID, GoodsID: 100261, Month: 202612, Count: 1},
	} {
		if err := game.DB.AddMonthShopPurchase(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	expect("rows of other shops and months", []uint32{100262, 100263}, []uint32{1, 350}, paid)
}

// P2: the avatar frame's progress is the points the commander holds; the
// claim is checked against the same number, once.
func TestAvatarFrameProgressIsServedAndClaimedOnce(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: player.ID}
	openForTest(t, 1000148)

	frame := avatarFrameEvents[100007]
	if frame.Target != 2800 || frame.PtID != 221019 || frame.LinkEvent != 1000143 {
		t.Fatalf("avatar frame row %+v", frame)
	}
	grant := func(amount uint32) {
		t.Helper()
		if err := game.DB.AddVirtualItem(ctx, db.AddVirtualItemParams{CommanderID: player.ID, ItemID: frame.PtID, Amount: amount}); err != nil {
			t.Fatal(err)
		}
	}
	claim := func() {
		t.Helper()
		if err := game.handleActivityOperation(client, ops(1000148, 1, 0, 0)); err != nil {
			t.Fatal(err)
		}
	}

	if info := activityPTInfo(t, game, player, 1000148); info.GetData1() != 0 || info.GetData2() != 0 {
		t.Fatalf("a new commander's frame page: %v", info)
	}
	grant(2799)
	if info := activityPTInfo(t, game, player, 1000148); info.GetData1() != 2799 {
		t.Fatalf("the page shows %d points, the commander holds 2799", info.GetData1())
	}
	claim()
	if got := state(t, game, player.ID, 1000148).Data2; got != 0 {
		t.Fatalf("claimed at 2799 of %d", frame.Target)
	}
	if got := walletPT(t, game, player.ID, frame.PtID); got != 2799 {
		t.Fatalf("a refused claim changed the points: %d", got)
	}

	grant(1) // 2800
	if info := activityPTInfo(t, game, player, 1000148); info.GetData1() != 2800 || info.GetData2() != 0 {
		t.Fatalf("at the target: %v", info)
	}
	claim()
	if got := state(t, game, player.ID, 1000148).Data2; got != 1 {
		t.Fatal("the claim at 2800 was refused")
	}
	// the frame's award shows pt_id x1 (activity_event_avatarframe.award_display)
	after := walletPT(t, game, player.ID, frame.PtID)
	if after != 2801 {
		t.Fatalf("points after the claim %d, want 2801", after)
	}
	info := activityPTInfo(t, game, player, 1000148)
	if info.GetData2() != 1 || info.GetData1() < frame.Target {
		t.Fatalf("relog after the claim: %v", info)
	}
	// once: a second claim gives nothing
	claim()
	if got := walletPT(t, game, player.ID, frame.PtID); got != after {
		t.Fatalf("claimed twice: %d points, was %d", got, after)
	}
}

// P7: an always-open new server activity must not count down from 1970.
func TestAlwaysOpenCountdownIsNeverNegative(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	list, err := game.activityList(context.Background(), player)
	if err != nil {
		t.Fatal(err)
	}
	now := uint32(time.Now().Unix())
	// ACTIVITY_TYPE_NEWSERVER_TASK / SHOP / GIFT / BUILD: the types whose
	// client pages subtract stop_time from the server time
	countdown := map[uint32]bool{82: true, 83: true, 84: true, 85: true}
	var seen, kept int
	for _, info := range list.GetActivityList() {
		config := activityConfigs[info.GetId()]
		if !config.Time.Always || config.Time.NewUser != nil {
			continue
		}
		if countdown[config.Type] {
			seen++
			if info.GetStopTime() <= now+uint32(10*365*24*3600) {
				t.Errorf("activity %d (type %d) stop_time %d would count down from %d", info.GetId(), config.Type, info.GetStopTime(), now)
			}
			continue
		}
		// the others' pages read no stop_time: 0, the client's "never ends"
		kept++
		if info.GetStopTime() != 0 {
			t.Errorf("always-open activity %d (type %d) got stop_time %d", info.GetId(), config.Type, info.GetStopTime())
		}
	}
	if seen == 0 || kept == 0 {
		t.Fatalf("fixture lists %d new-server and %d other always-open activities", seen, kept)
	}
}

// bossTasks picks, by chapter, a task naming it, a task naming another
// chapter and a task naming none (sub_type 21).
func bossTasks(chapter uint32) (named, other, anyTarget uint32) {
	for _, id := range slices.Sorted(maps.Keys(taskConfigs)) {
		config := taskConfigs[id]
		// ordinary tasks only: not the activity task lists (type 6...) nor the new server ones
		if config.SubType != TaskSubDefeatBoss || isNewServerTask(id) || config.Type > 5 {
			continue
		}
		switch {
		case config.target.any && anyTarget == 0:
			anyTarget = id
		case !config.target.any && config.target.min == nil && config.target.matches(chapter) && named == 0:
			named = id
		case !config.target.any && config.target.min == nil && !config.target.matches(chapter) && other == 0:
			other = id
		}
	}
	return named, other, anyTarget
}

// P3, campaign battle: the boss kill carries the chapter, so the tasks that
// name it count and the ones that name another don't.
func TestCampaignBossKillCarriesTheChapter(t *testing.T) {
	var g *Game
	var p db.Commander
	var surface db.Ship
	var fleet *protobuf.FLEET_INFO
	var chapter, named, other, anyTarget uint32
	g, p, surface, _, fleet = submarineFixture(t)
	// 8-4 is the stage the one ordinary task that names a chapter is about (5013)
	for _, id := range []uint32{804, 304, 504} {
		named, other, anyTarget = bossTasks(id)
		if named != 0 && other != 0 && anyTarget != 0 && chapterTemplates[id] != nil && len(chapterTemplates[id].bosses) > 0 {
			chapter = id
			break
		}
	}
	if chapter == 0 {
		t.Fatalf("no chapter with a named, another and an any-target boss task: %d %d %d", named, other, anyTarget)
	}
	ctx := context.Background()
	if _, err := acceptTasks(ctx, g.DB.Queries, p.ID, []uint32{named, other, anyTarget}, uint32(time.Now().Unix())); err != nil {
		t.Fatal(err)
	}
	client := &connection.Client{CommanderID: p.ID}
	if err := g.handleTracking13101(client, &protobuf.CS_13101{Id: proto.Uint32(chapter), Fleet: fleet}); err != nil {
		t.Fatal(err)
	}
	session, err := loadChapter(ctx, g.DB.Queries, p.ID)
	if err != nil || session == nil {
		t.Fatalf("no session: %v", err)
	}
	boss := session.template.bosses[0]
	if !expeditionTemplates[boss].isBoss() {
		t.Fatalf("expedition %d of chapter %d is no boss", boss, chapter)
	}
	// the fleet stands on the boss
	main := session.info.MainGroupList[0]
	setCell(session.cell(main.GetPos().GetRow(), main.GetPos().GetColumn()), attachBoss, boss, cellFlagActive)
	if err := session.save(ctx, g.DB.Queries, p.ID); err != nil {
		t.Fatal(err)
	}
	if err := g.handleBeginStage(client, &protobuf.CS_40001{System: proto.Uint32(systemScenario), Data: proto.Uint32(boss), ShipIdList: []uint32{surface.ID}}); err != nil {
		t.Fatal(err)
	}
	finish := &protobuf.CS_40003{System: proto.Uint32(systemScenario), Data: proto.Uint32(boss), Score: proto.Uint32(scoreS),
		Statistics: []*protobuf.STATISTICSINFO{{ShipId: proto.Uint32(surface.ID), HpRest: proto.Uint32(9000), DamageCause: proto.Uint32(100)}}}
	if err := g.handleFinishStage(client, finish); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		id   uint32
		want uint32
	}{{"names the chapter", named, 1}, {"names another chapter", other, 0}, {"names none", anyTarget, 1}} {
		if got := fixtureTask(t, g, p.ID, c.id).Progress; got != c.want {
			t.Errorf("boss task %d (%s): progress %d, want %d", c.id, c.name, got, c.want)
		}
	}
	if got, err := taskCounter(ctx, g.DB.Queries, p.ID, TaskSubDefeatBoss, chapter); err != nil || got != 1 {
		t.Errorf("boss counter of chapter %d: %d %v", chapter, got, err)
	}
	if got, err := taskCounter(ctx, g.DB.Queries, p.ID, TaskSubDefeatBoss, 0); err != nil || got != 1 {
		t.Errorf("boss counter of any chapter: %d %v", got, err)
	}
}

// P3, Operational Handover: a permit sortie's boss kill carries its chapter.
func TestChapterAutoBossKillCarriesTheChapter(t *testing.T) {
	g, p, now := fullManualFixture(t)
	ctx := context.Background()
	var chapter, named, other, anyTarget uint32
	for _, id := range slices.Sorted(maps.Keys(chapterAutoConfigs)) {
		if chapterTemplates[id] == nil {
			continue
		}
		if named, other, anyTarget = bossTasks(id); named != 0 && other != 0 && anyTarget != 0 {
			chapter = id
			break
		}
	}
	if chapter == 0 {
		t.Fatal("no handover stage with a named, another and an any-target boss task")
	}
	if _, err := acceptTasks(ctx, g.DB.Queries, p.ID, []uint32{named, other, anyTarget}, uint32(now.Unix())); err != nil {
		t.Fatal(err)
	}
	if err := g.DB.AddChapterAutoBattle(ctx, db.AddChapterAutoBattleParams{
		CommanderID: p.ID, Seq: 0, Type: chapterAutoCampaign, ChapterID: chapter,
		FinishAt: now.Unix() - 5, TicketExpireAt: now.Unix() + 3600, Seconds: 60,
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := g.commit(ctx, p.ID, func(tx *Tx) error {
		_, err := tx.endChapterAuto(now)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		id   uint32
		want uint32
	}{{"names the chapter", named, 1}, {"names another chapter", other, 0}, {"names none", anyTarget, 1}} {
		if got := fixtureTask(t, g, p.ID, c.id).Progress; got != c.want {
			t.Errorf("handover boss task %d (%s): progress %d, want %d", c.id, c.name, got, c.want)
		}
	}
}

// newServerShopFixture is newServerClaimFixture with the shop tables loaded
// too (the fixture itself only loads the tasks).
func newServerShopFixture(t *testing.T) (*Game, db.Commander, time.Time) {
	t.Helper()
	game, _, _ := fullManualFixture(t)
	pinNewServerWindow(t)
	now := time.Now().In(gamedata.Zone())
	player, err := game.DB.CreateCommander(context.Background(), db.CreateCommanderParams{
		AccountID: 67891, Name: "ShopFixture", StarterShip: 101171, RegisteredAt: now.Add(-time.Minute).Unix(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return game, player, now
}

// P5 (approved 2026-12-06): a new server task pays in the currency the open
// new server shop is priced in. The claim goes through the player's handler
// (CS_20005), the same one the client uses.
func TestNewServerTaskClaimPaysTheShopCurrency(t *testing.T) {
	game, player, now := newServerShopFixture(t)
	ctx := context.Background()
	fixtureCounter(t, game, player.ID, TaskSubBuild, 0, 1)
	fixtureSync(t, game, player.ID, now)
	id := nsID(t, 56802)
	if got := taskConfigs[id].awards; len(got) != 1 || got[0][0] != 1 || got[0][1] != 660 || got[0][2] != 500 {
		t.Fatalf("task %d award_display is %v, the table's [1,660,500] is the premise of the fix", id, got)
	}
	client := &connection.Client{CommanderID: player.ID}
	claim := func() {
		t.Helper()
		if err := game.handleSubmitTask(client, &protobuf.CS_20005{Id: proto.Uint32(id)}); err != nil {
			t.Fatal(err)
		}
	}
	claim()
	if got := walletPT(t, game, player.ID, 66132); got != 500 {
		t.Fatalf("shop currency 66132 after the claim: %d, want 500", got)
	}
	if resources, err := game.DB.ListResources(ctx, player.ID); err != nil || len(resources) != 0 {
		t.Fatalf("the task still paid a player resource: %v %v", resources, err)
	}
	if fixtureTask(t, game, player.ID, id).SubmitTime == 0 {
		t.Fatal("the task was not claimed")
	}
	claim()
	if got := walletPT(t, game, player.ID, 66132); got != 500 {
		t.Fatalf("a second claim paid again: %d", got)
	}
	// the shop spends what the task paid
	if _, _, err := game.commit(ctx, player.ID, func(tx *Tx) error { return tx.SpendVirtualCounter(66132, 500) }); err != nil {
		t.Fatalf("the PT of the tasks can't be spent: %v", err)
	}
}

// P4 (approved 2026-12-06): "defeat boss X with ship Y" counts when Y is in
// the fleet that wins the battle; nobody has to land the last hit.
func shipBossFixture(t *testing.T, template uint32) (*Game, db.Commander, db.Ship, uint32, *protobuf.FLEET_INFO) {
	t.Helper()
	g, p, surface, _, fleet := submarineFixture(t)
	manualSQL(t, g, "UPDATE ships SET template_id=? WHERE id=?", template, surface.ID)
	boss := uint32(1811213)
	if expeditionTemplates[boss].Type != expeditionTypeBoss {
		t.Fatalf("expedition %d is not a boss", boss)
	}
	return g, p, surface, boss, fleet
}

func finishBossBattle(t *testing.T, g *Game, p db.Commander, surface db.Ship, boss uint32, fleet *protobuf.FLEET_INFO, hp uint32) {
	t.Helper()
	ctx := context.Background()
	client := &connection.Client{CommanderID: p.ID}
	if err := g.handleTracking13101(client, &protobuf.CS_13101{Id: proto.Uint32(804), Fleet: fleet}); err != nil {
		t.Fatal(err)
	}
	session, err := loadChapter(ctx, g.DB.Queries, p.ID)
	if err != nil || session == nil {
		t.Fatalf("no session: %v", err)
	}
	main := session.info.MainGroupList[0]
	setCell(session.cell(main.GetPos().GetRow(), main.GetPos().GetColumn()), attachBoss, boss, cellFlagActive)
	if err := session.save(ctx, g.DB.Queries, p.ID); err != nil {
		t.Fatal(err)
	}
	if err := g.handleBeginStage(client, &protobuf.CS_40001{System: proto.Uint32(systemScenario), Data: proto.Uint32(boss), ShipIdList: []uint32{surface.ID}}); err != nil {
		t.Fatal(err)
	}
	finish := &protobuf.CS_40003{System: proto.Uint32(systemScenario), Data: proto.Uint32(boss), Score: proto.Uint32(scoreS),
		Statistics: []*protobuf.STATISTICSINFO{{ShipId: proto.Uint32(surface.ID), HpRest: proto.Uint32(hp), DamageCause: proto.Uint32(100)}}}
	if err := g.handleFinishStage(client, finish); err != nil {
		t.Fatal(err)
	}
}

func TestShipBossTaskCountsTheShipInTheFleet(t *testing.T) {
	// 20177 "use Arizona to defeat B3 or D3", 27296 the same with "and survive",
	// 20178 is another ship's task on the same boss
	g, p, surface, boss, fleet := shipBossFixture(t, 805031)
	if c := taskConfigs[20177]; c.SubType != 16 || !c.target.matches(boss) {
		t.Fatalf("task 20177 is not what the fixture expects: %+v", c)
	}
	ctx := context.Background()
	if _, err := acceptTasks(ctx, g.DB.Queries, p.ID, []uint32{20177, 27296, 20178}, uint32(time.Now().Unix())); err != nil {
		t.Fatal(err)
	}
	finishBossBattle(t, g, p, surface, boss, fleet, 9000)
	for id, want := range map[uint32]uint32{20177: 1, 27296: 1, 20178: 0} {
		if got := fixtureTask(t, g, p.ID, id).Progress; got != want {
			t.Errorf("task %d progress %d, want %d", id, got, want)
		}
	}
}
