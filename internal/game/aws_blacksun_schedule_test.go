package game

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

func openBlackSunPage(t *testing.T, g *Game, client *connection.Client, start time.Time) {
	t.Helper()
	openForTest(t, 51695)
	must(t, g.DB.SaveActivity(context.Background(), db.SaveActivityParams{
		CommanderID: client.CommanderID, ActivityID: 51695, Data1: uint32(start.Unix()),
	}))
	must(t, g.handleActivityOperation(client, ops(51695, 1, 0, 0)))
}

func TestBlackSunMissingPacks(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	ctx := t.Context()
	client := &connection.Client{CommanderID: player.ID}
	openBlackSunPage(t, g, client, startOfDay(time.Now()))
	must(t, g.tx(ctx, client, func(tx *Tx) error {
		tx.event(TaskEvent{SubType: 24, Count: 10})
		// Preserve a balance left by the old display-counter implementation.
		return tx.AddVirtualItem(54049, 3)
	}))
	restore := hideMysteryPacks(t, 54049, 54033)
	for _, id := range []uint32{28002, 28003, 28007} {
		if drops, err := winterTaskDrops(id, taskConfigs[id].awards, time.Now()); !refused(err) || len(drops) != 0 {
			t.Fatalf("unresolved task %d returned %v, %v", id, drops, err)
		}
	}
	must(t, g.handleSubmitTask(client, &protobuf.CS_20005{Id: proto.Uint32(28002)}))
	must(t, g.handleSubmitTasks(client, &protobuf.CS_20011{IdList: []uint32{28001, 28002}}))
	if fixtureTask(t, g, player.ID, 28001).SubmitTime != 0 || fixtureTask(t, g, player.ID, 28002).SubmitTime != 0 ||
		voteResource(t, g, player.ID, 1) != 0 || walletPT(t, g, player.ID, 54049) != 3 || mgItem(t, g, player.ID, 54049) != 0 {
		t.Fatal("unresolved pack consumed a claim, changed the legacy wallet or paid part of a batch")
	}
	restore()
	claim, ok, err := g.taskClaim(ctx, player.ID, 28002)
	must(t, err)
	if !ok {
		t.Fatal("missing pool lost the login reward")
	}
	awards, err := g.claimTasks(ctx, client, []taskClaimed{claim}, nil)
	must(t, err)
	checkMysteryDraw(t, awards, 54049, 2)
	for _, award := range awards {
		if mgItem(t, g, player.ID, award.GetId()) != award.GetNumber() {
			t.Fatalf("retry did not match inventory: %v", awards)
		}
	}
	if walletPT(t, g, player.ID, 54049) != 3 {
		t.Fatal("legacy wallet changed")
	}
	if awards, err := g.claimTasks(ctx, client, []taskClaimed{claim}, nil); !refused(err) || len(awards) != 0 || mysteryInventory(t, g, player.ID, 54049) != 2 {
		t.Fatalf("replayed claim: %v, %v", awards, err)
	}
}

func TestBlackSunSchedule(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	ctx := context.Background()
	today := startOfDay(time.Now())
	fixtureCounter(t, g, player.ID, TaskSubLevel, 0, player.Level)
	openBlackSunPage(t, g, client, today)
	page := activityConfigs[51695]
	pairs := blackSunSchedule(page)
	if len(pairs) != 7 {
		t.Fatalf("unlock_task: %v", pairs)
	}
	for i, pair := range pairs {
		first := uint32(28001 + 2*i)
		if !slices.Equal(pair, []uint32{first, first + 1}) {
			t.Fatalf("day %d: %v", i+1, pair)
		}
	}
	bad := page
	bad.ConfigClient = bytes.Replace(page.ConfigClient, []byte("28014"), []byte("28013"), 1)
	if blackSunSchedule(bad) != nil {
		t.Fatal("duplicate task accepted")
	}
	activityConfigs[51695] = bad
	if _, ok, err := g.taskClaim(ctx, player.ID, 28002); err != nil || ok {
		t.Fatalf("invalid schedule paid: %v, %v", ok, err)
	}
	activityConfigs[51695] = page

	// Later pairs count immediately. Both tasks in a pair are independently claimable.
	must(t, g.tx(ctx, client, func(tx *Tx) error {
		tx.event(TaskEvent{SubType: 24, Count: 10}, TaskEvent{SubType: 27, Count: 2})
		return nil
	}))
	if fixtureTask(t, g, player.ID, 28003).Progress != 2 {
		t.Fatal("future pair did not count")
	}
	must(t, g.handleSubmitTask(client, &protobuf.CS_20005{Id: proto.Uint32(28002)}))
	tomorrow := today.AddDate(0, 0, 1)
	check := func(now time.Time, want bool) {
		t.Helper()
		ok, err := blackSunClaimAllowed(ctx, g.DB.Queries, player.ID, 28003, now)
		must(t, err)
		if ok != want {
			t.Fatalf("28003 at %v: allowed=%v, want %v", now, ok, want)
		}
	}
	check(tomorrow, false)
	must(t, g.handleSubmitTasks(client, &protobuf.CS_20011{IdList: []uint32{28001, 28001, 28002, 28003}}))
	check(tomorrow.Add(-time.Second), false)
	check(tomorrow, true)
	if mysteryInventory(t, g, player.ID, 54049) != 2 || walletPT(t, g, player.ID, 54049) != 0 || voteResource(t, g, player.ID, 1) != 100 ||
		fixtureTask(t, g, player.ID, 28003).SubmitTime != 0 {
		t.Fatal("duplicate or locked reward paid")
	}

	must(t, g.handleActivityOperation(client, ops(51695, 1, 0, 0)))
	list, err := taskList(ctx, g.DB.Queries, player.ID)
	must(t, err)
	seen := map[uint32]bool{}
	for _, task := range list.GetInfo() {
		id := task.GetId()
		if id < 28001 || id > 28015 {
			continue
		}
		if seen[id] || (task.GetSubmitTime() > 0) != (id <= 28002) {
			t.Fatalf("duplicate or wrong status on login: %v", task)
		}
		seen[id] = true
	}
	activities, err := g.activityList(ctx, player)
	must(t, err)
	if len(seen) != 15 || activityListEntry(activities, 51695).GetData3() != 1 {
		t.Fatalf("task group lost on login: %v", seen)
	}
}

func TestBlackSunSevenPairs(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: player.ID}
	start := startOfDay(time.Now()).AddDate(0, 0, -6)
	openBlackSunPage(t, g, client, start)
	must(t, g.tx(ctx, client, func(tx *Tx) error {
		for _, sub := range []uint32{24, 1011, 27, 80, 31, 186, 34, 71, 11, 61, 30, 50, 21} {
			tx.event(TaskEvent{SubType: sub, Count: 20})
		}
		return nil
	}))
	readStory(t, g, client, 8236)
	if fixtureTask(t, g, player.ID, 28015).Progress != 0 {
		t.Fatal("wrong story credited")
	}
	must(t, g.handleStoryList(client, &protobuf.CS_11032{StoryIds: []uint32{8236, 8237, 8237}}))
	readStory(t, g, client, 8237)
	if fixtureTask(t, g, player.ID, 28015).Progress != 1 {
		t.Fatal("story list did not count 8237")
	}
	for i := 0; i < 7; i++ {
		id := uint32(28001 + i*2)
		if _, ok, err := g.taskClaim(ctx, player.ID, 28015); err != nil || ok {
			t.Fatalf("early story claim before pair %d: %v, %v", i+1, ok, err)
		}
		before := start.AddDate(0, 0, i).Add(-time.Second)
		if ok, err := blackSunClaimAllowed(ctx, g.DB.Queries, player.ID, id, before); err != nil || ok {
			t.Fatalf("pair %d before midnight: %v, %v", i+1, ok, err)
		}
		must(t, g.handleSubmitTasks(client, &protobuf.CS_20011{IdList: []uint32{id + 1, id, 28015}}))
		if fixtureTask(t, g, player.ID, id).SubmitTime == 0 || fixtureTask(t, g, player.ID, id+1).SubmitTime == 0 {
			t.Fatalf("unpaid pair %d", i+1)
		}
	}
	if fixtureTask(t, g, player.ID, 28015).SubmitTime != 0 {
		t.Fatal("claim batch pulled the next reward forward")
	}
	for range 2 {
		must(t, g.handleSubmitTask(client, &protobuf.CS_20005{Id: proto.Uint32(28015)}))
	}
	skins, err := g.DB.ListEquipSkins(ctx, player.ID)
	must(t, err)
	if len(skins) != 1 || skins[0].SkinID != 3101 || skins[0].Count != 1 ||
		voteResource(t, g, player.ID, 1) != 700 || mgItem(t, g, player.ID, 17003) != 10 || mgItem(t, g, player.ID, 20013) != 1 {
		t.Fatalf("wrong final rewards: %v", skins)
	}
	if mysteryInventory(t, g, player.ID, 54049) != 4 || mysteryInventory(t, g, player.ID, 54033) != 2 {
		t.Fatal("wrong quantity of blueprints or tech packs")
	}
	for _, pool := range []uint32{54015, 54006} {
		var total uint32
		for _, ref := range dropPools[pool] {
			total += mgItem(t, g, player.ID, ref.id)
		}
		if total != 5 {
			t.Fatalf("pool %d gave %d items", pool, total)
		}
	}
	for _, id := range []uint32{54049, 54015, 54033, 54006} {
		if walletPT(t, g, player.ID, id) != 0 || mgItem(t, g, player.ID, id) != 0 {
			t.Fatalf("placeholder %d credited", id)
		}
	}
}

func TestBlackSunLegacyProgress(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	// A pre-existing task and a read recorded before this page knew about 8237.
	seedTaskListTasks(t, g, player.ID, []uint32{28002, 28015}, nil)
	readStory(t, g, client, 8237)
	if fixtureTask(t, g, player.ID, 28015).Progress != 0 {
		t.Fatal("closed task progressed")
	}
	openBlackSunPage(t, g, client, startOfDay(time.Now()))
	for _, id := range []uint32{28002, 28015} {
		row := fixtureTask(t, g, player.ID, id)
		if row.Progress != 1 || row.AcceptTime != 1 || row.SubmitTime != 0 {
			t.Errorf("legacy task not reconciled: %+v", row)
		}
	}
}

func TestBlackSunResumeLogin(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: player.ID}
	resume := func() {
		t.Helper()
		must(t, g.DB.InTx(ctx, func(q *db.Queries) error {
			return resumeBlackSunTasks(ctx, q, player.ID, time.Now())
		}))
	}
	// Old client: the regular task list exists and story 8237 was recorded
	// while the page was closed. There is no 28015 row yet.
	seedTaskListTasks(t, g, player.ID, []uint32{28001}, []uint32{28002})
	readStory(t, g, client, 8237)
	resume()
	key := db.GetTaskParams{CommanderID: player.ID, TaskID: 28015}
	if _, err := g.DB.GetTask(ctx, key); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("closed login created a row: %v", err)
	}
	openForTest(t, 51695)
	resume()
	story := fixtureTask(t, g, player.ID, 28015)
	resume()
	if story.Progress != 1 || story.SubmitTime != 0 || story != fixtureTask(t, g, player.ID, 28015) {
		t.Fatalf("story on repeated login: %+v", story)
	}
	if row := fixtureTask(t, g, player.ID, 28002); row.SubmitTime != 2 || row.Progress != 0 {
		t.Fatalf("claimed row rewritten: %+v", row)
	}
	if fixtureTask(t, g, player.ID, 28001).Progress != 0 {
		t.Fatal("login advanced a battle task")
	}
}

func TestBlackSunClaimRollback(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: player.ID}
	fixtureCounter(t, g, player.ID, TaskSubLevel, 0, player.Level)
	openBlackSunPage(t, g, client, startOfDay(time.Now()))
	readStory(t, g, client, 8237)
	if fixtureTask(t, g, player.ID, 28015).Progress != 1 {
		t.Fatal("single story did not count")
	}
	must(t, g.tx(ctx, client, func(tx *Tx) error {
		tx.event(TaskEvent{SubType: 24, Count: 10})
		return nil
	}))
	var claims []taskClaimed
	for _, id := range []uint32{28001, 28002} {
		claim, ok, err := g.taskClaim(ctx, player.ID, id)
		must(t, err)
		if !ok {
			t.Fatalf("task %d not ready", id)
		}
		claims = append(claims, claim)
	}
	must(t, g.DB.SetTaskProgress(ctx, db.SetTaskProgressParams{CommanderID: player.ID, TaskID: 28002, Progress: 0}))
	awards, err := g.claimTasks(ctx, client, claims, nil)
	if !refused(err) || len(awards) != 0 || voteResource(t, g, player.ID, 1) != 0 ||
		walletPT(t, g, player.ID, 54049) != 0 || fixtureTask(t, g, player.ID, 28001).SubmitTime != 0 {
		t.Fatalf("stale second claim left first paid: %v, %v", awards, err)
	}
}

func TestBlackSunDormFood(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: player.ID}
	openBlackSunPage(t, g, client, startOfDay(time.Now()))
	var food uint32
	for id, use := range itemUses {
		if use.usage == usageFood && use.food > 0 && (food == 0 || id < food) {
			food = id
		}
	}
	if food == 0 {
		t.Fatal("no food in table")
	}
	must(t, g.tx(ctx, client, func(tx *Tx) error { return tx.AddItem(food, 7) }))
	use := func(count, want uint32) {
		t.Helper()
		must(t, g.handleUseItem(client, &protobuf.CS_15002{Id: proto.Uint32(food), Count: proto.Uint32(count)}))
		if got := fixtureTask(t, g, player.ID, 28010).Progress; got != want {
			t.Fatalf("used %d food: progress=%d, want %d", count, got, want)
		}
	}
	use(8, 0)
	use(2, 1)
	for i := uint32(2); i <= 5; i++ {
		use(1, i)
	}
	use(1, 5)
	use(1, 5)
	counters, err := listTaskCounters(ctx, g.DB.Queries, player.ID)
	must(t, err)
	if counters[taskCounterKey{60, 0}] != 7*itemUses[food].food || counters[taskCounterKey{61, 0}] != 6 ||
		mgItem(t, g, player.ID, food) != 0 {
		t.Fatal("food quantity, successful uses or stock mismatch")
	}
}

// 51696 and the ordinary 51695 rerun use one TaskProxy key and one reward.
func blackSunStoryInList(t *testing.T, g *Game, commander uint32) *protobuf.TASKINFO {
	t.Helper()
	list, err := taskList(t.Context(), g.DB.Queries, commander)
	must(t, err)
	var story *protobuf.TASKINFO
	for _, task := range list.GetInfo() {
		if task.GetId() == 28015 {
			if story != nil {
				t.Fatal("duplicate ordinary story task")
			}
			story = task
		}
	}
	return story
}

func checkBlackSunSkin(t *testing.T, g *Game, commander, want uint32) {
	t.Helper()
	rows, err := g.DB.ListEquipSkins(t.Context(), commander)
	must(t, err)
	var got uint32
	for _, row := range rows {
		if row.SkinID == 3101 {
			got += row.Count
		}
	}
	if got != want {
		t.Fatalf("skin 3101 x%d, want %d", got, want)
	}
}

func TestBlackSunStoryRouting(t *testing.T) {
	g, player, now := fullManualFixture(t)
	ctx := t.Context()
	client := &connection.Client{CommanderID: player.ID}
	story := activityConfigs[51696]
	if story.ID != 51696 || story.Type != 13 || !slices.Equal(story.tasks, []uint32{28015}) ||
		story.Time.Open(time.Date(2026, time.December, 12, 12, 0, 0, 0, time.UTC)) || afInit(t, g, player.ID, 51696) != nil {
		t.Fatalf("wrong or active story page: %+v", story)
	}
	afSubmit(t, g, client, 51696, 28015)
	openTaskActivityForTest(t, 51696)
	readStory(t, g, client, 8237)
	afSubmit(t, g, client, 51696, 28015)
	if afInit(t, g, player.ID, 51696) != nil || blackSunStoryInList(t, g, player.ID) != nil {
		t.Fatal("orphan story page published a task")
	}
	if row, ok := at125Row(t, g, player.ID, 51696, 28015); ok {
		t.Fatalf("orphan page wrote %+v", row)
	}
	openForTest(t, 51695)
	if got, ok := afProgress(afInit(t, g, player.ID, 51696), 28015); !ok || got != 1 {
		t.Fatalf("early read lost on login: %d %v", got, ok)
	}
	tx, _, err := g.commit(ctx, player.ID, func(tx *Tx) error {
		return tx.openTaskListDays(activityConfigs[51695], now)
	})
	must(t, err)
	var added []uint32
	for _, push := range tx.pushes {
		if tasks, ok := push.(*protobuf.SC_20003); ok {
			for _, task := range tasks.GetInfo() {
				added = append(added, task.GetId())
			}
		}
	}
	if len(added) != 14 || slices.Contains(added, 28015) {
		t.Fatalf("ordinary page overwrote actId: %v", added)
	}
	must(t, g.handleActivityOperation(client, ops(51695, 1, 0, 0)))
	must(t, g.DB.InTx(ctx, func(q *db.Queries) error {
		return resumeBlackSunTasks(ctx, q, player.ID, time.Now())
	}))
	if _, err := g.DB.GetTask(ctx, db.GetTaskParams{CommanderID: player.ID, TaskID: 28015}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("ordinary task created with both pages open: %v", err)
	}
	afSubmit(t, g, client, 51696, 28015)
	if blackSunStoryInList(t, g, player.ID) != nil || len(afInit(t, g, player.ID, 51696).GetFinishIds()) != 0 {
		t.Fatal("story paid before the seven pairs")
	}
	checkBlackSunSkin(t, g, player.ID, 0)
}

func TestBlackSunStoryClaim(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	ctx := t.Context()
	client := &connection.Client{CommanderID: player.ID}
	seedTaskListTasks(t, g, player.ID, []uint32{28015}, taskListDays(activityConfigs[51695])[0])
	openTaskActivityForTest(t, 51696)
	today := startOfDay(time.Now())
	openBlackSunPage(t, g, client, today)
	must(t, g.DB.SetActivityTaskProgress(ctx, db.SetActivityTaskProgressParams{
		CommanderID: player.ID, ActID: 51696, TaskID: 28015, Progress: 1,
	}))
	if p, ok := afProgress(afInit(t, g, player.ID, 51696), 28015); !ok || p != 0 {
		t.Fatal("stale progress counted without story 8237")
	}
	must(t, g.handleStoryList(client, &protobuf.CS_11032{StoryIds: []uint32{8236, 8237, 8237}}))
	readStory(t, g, client, 8237)
	row, ok := at125Row(t, g, player.ID, 51696, 28015)
	if !ok || row.Progress != 1 || row.Finished || fixtureTask(t, g, player.ID, 28015).Progress != 0 {
		t.Fatalf("story credited twice or on wrong page: %+v", row)
	}
	afSubmit(t, g, client, 51696, 28015)
	checkBlackSunSkin(t, g, player.ID, 0)
	must(t, g.DB.SaveActivity(ctx, db.SaveActivityParams{
		CommanderID: player.ID, ActivityID: 51695, Data1: uint32(today.AddDate(0, 0, -6).Unix()),
	}))
	afSubmit(t, g, client, 51696, 28015, 28015)
	afSubmit(t, g, client, 51696, 28015, 28014)
	must(t, g.handleQuickActivityTask(client, &protobuf.CS_20207{
		ActId: proto.Uint32(51696), TaskId: proto.Uint32(28015), ItemCost: proto.Uint32(0),
	}))
	checkBlackSunSkin(t, g, player.ID, 0)
	rollback := errors.New("after story award")
	_, _, err := g.commit(ctx, player.ID, func(tx *Tx) error {
		drops, removed, err := tx.finishActivityTasks(51696, []activityTask{{taskID: 28015, progress: 1}})
		if err != nil {
			return err
		}
		if len(drops) != 1 || !proto.Equal(drops[0], dropInfo(dropTypeEquipSkin, 3101, 1)) ||
			removed.GetActId() != 51696 || len(removed.GetTasks()) != 1 || removed.GetTasks()[0].GetId() != 28015 {
			t.Fatalf("wrong award or removal: %v %v", drops, removed)
		}
		return rollback
	})
	if !errors.Is(err, rollback) || at125Finished(t, g, player.ID, 51696, 28015) {
		t.Fatalf("rollback failed: %v", err)
	}
	checkBlackSunSkin(t, g, player.ID, 0)
	for range 2 {
		afSubmit(t, g, client, 51696, 28015)
	}
	list := afInit(t, g, player.ID, 51696)
	if len(list.GetTasks()) != 0 || !slices.Equal(list.GetFinishIds(), []uint32{28015}) || blackSunStoryInList(t, g, player.ID) != nil {
		t.Fatalf("wrong login after claim: %v", list)
	}
	checkBlackSunSkin(t, g, player.ID, 1)
}

func TestBlackSunStoryLegacyActivity(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	ctx := t.Context()
	client := &connection.Client{CommanderID: player.ID}
	seedTaskListTasks(t, g, player.ID, nil, taskListDays(activityConfigs[51695])[0])
	readStory(t, g, client, 8237)
	openBlackSunPage(t, g, client, startOfDay(time.Now()).AddDate(0, 0, -6))
	claim, ok, err := g.taskClaim(ctx, player.ID, 28015)
	must(t, err)
	if !ok {
		t.Fatal("ordinary claim was not ready")
	}
	before := fixtureTask(t, g, player.ID, 28015)
	t.Run("paired", func(t *testing.T) {
		openTaskActivityForTest(t, 51696)
		if blackSunStoryInList(t, g, player.ID) != nil {
			t.Fatal("old ordinary task visible alongside 51696")
		}
		must(t, g.handleSubmitTasks(client, &protobuf.CS_20011{IdList: []uint32{28015, 28015}}))
		if drops, err := g.claimTasks(ctx, client, []taskClaimed{claim}, nil); !refused(err) || len(drops) != 0 {
			t.Fatalf("stale ordinary claim: %v %v", drops, err)
		}
		afSubmit(t, g, client, 51696, 28015)
		checkBlackSunSkin(t, g, player.ID, 1)
	})
	if drops, err := g.claimTasks(ctx, client, []taskClaimed{claim}, nil); !refused(err) || len(drops) != 0 {
		t.Fatalf("paid again after closing 51696: %v %v", drops, err)
	}
	must(t, g.handleActivityOperation(client, ops(51695, 1, 0, 0)))
	must(t, g.handleSubmitTask(client, &protobuf.CS_20005{Id: proto.Uint32(28015)}))
	must(t, g.handleSubmitTasks(client, &protobuf.CS_20011{IdList: []uint32{28015, 28015}}))
	if blackSunStoryInList(t, g, player.ID).GetSubmitTime() == 0 || fixtureTask(t, g, player.ID, 28015) != before {
		t.Fatal("activity finish was lost or rewrote the old ordinary task")
	}
	checkBlackSunSkin(t, g, player.ID, 1)
}

func TestBlackSunStoryLegacyOrdinary(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	ctx := t.Context()
	client := &connection.Client{CommanderID: player.ID}
	seedTaskListTasks(t, g, player.ID, nil, taskListDays(activityConfigs[51695])[0])
	openBlackSunPage(t, g, client, startOfDay(time.Now()).AddDate(0, 0, -6))
	readStory(t, g, client, 8237)
	must(t, g.handleSubmitTasks(client, &protobuf.CS_20011{IdList: []uint32{28015, 28015}}))
	before := fixtureTask(t, g, player.ID, 28015)
	if before.SubmitTime == 0 {
		t.Fatal("ordinary batch did not claim")
	}
	checkBlackSunSkin(t, g, player.ID, 1)
	openTaskActivityForTest(t, 51696)
	afSubmit(t, g, client, 51696, 28015)
	list := afInit(t, g, player.ID, 51696)
	if !slices.Equal(list.GetFinishIds(), []uint32{28015}) || len(list.GetTasks()) != 0 || blackSunStoryInList(t, g, player.ID) != nil {
		t.Fatalf("old ordinary claim missing on paired login: %v", list)
	}
	_, _, err := g.commit(ctx, player.ID, func(tx *Tx) error {
		_, _, err := tx.finishActivityTasks(51696, []activityTask{{taskID: 28015, progress: 1}})
		return err
	})
	if !refused(err) || fixtureTask(t, g, player.ID, 28015) != before {
		t.Fatalf("stale activity claim after ordinary award: %v", err)
	}
	if _, ok := at125Row(t, g, player.ID, 51696, 28015); ok {
		t.Fatal("viewing the old award created an activity row")
	}
	checkBlackSunSkin(t, g, player.ID, 1)
}
