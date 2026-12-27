package game

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
	"github.com/ggmolly/belfast/internal/region"
	"google.golang.org/protobuf/proto"
)

func newServerFixture(t *testing.T) (*Game, db.Commander, time.Time) {
	t.Helper()
	if err := region.Set("CN"); err != nil {
		t.Fatal(err)
	}
	if err := loadTaskData(); err != nil {
		t.Fatal(err)
	}
	store, err := db.Open(filepath.Join(t.TempDir(), "synthetic-only.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	now := time.Date(2026, 11, 11, 15, 0, 0, 0, region.Zone())
	commander, err := store.CreateCommander(context.Background(), db.CreateCommanderParams{
		AccountID: 12345, Name: "SyntheticTest", StarterShip: 101171, RegisteredAt: now.Add(-time.Hour).Unix(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if config, open := newServerActivity(commander, now); !open || config.ID != celebrationConfig(t).ID {
		t.Fatalf("fixture commander is not served the newest new-server event (got %d, open=%v)", config.ID, open)
	}
	return &Game{DB: store}, commander, now
}

// celebrationConfig is the new-server event the server prefers: the highest
// id of type 82 (newServerActivity lets a newer event supersede an older
// one). Fixtures never name an event id, so they keep working when a newer
// event is shipped (8135, task 57001-57149, replaced 8120).
func celebrationConfig(t *testing.T) activityConfig {
	t.Helper()
	var newest activityConfig
	for _, config := range activityConfigs {
		if config.Type == activityTypeNewServerTasks && config.ID > newest.ID {
			newest = config
		}
	}
	if newest.ID == 0 {
		t.Fatal("no new-server activity is configured")
	}
	return newest
}

// pinNewServerWindow keeps the current new-server event open for both the
// fixtures' fixed day (2026-11-11) and the machine's real clock.
//
// Why this exists: the handlers under test (taskList, applyTaskEvents,
// taskClaim, Game.commit) read time.Now(), while most fixtures pin 2026-11-11.
// An event with a bounded window (a timer, or a per-commander newuser span of
// a few weeks) looks expired once the real date moves on, and the assertions
// fail for a reason that has nothing to do with the code under test.
//
// A window that is already "always" needs nothing. Otherwise this widens the
// timer to 2020-2035 and a newuser span to 100 years, only inside the test
// process; no production behaviour and no shipped data change.
//
// Tests that assert the timer's own behaviour (for example
// TestNewServerWindowUsesCommanderAndTimer) must NOT call this.
func pinNewServerWindow(t *testing.T) {
	t.Helper()
	original := celebrationConfig(t)
	if original.Time.Always {
		return
	}
	pinned := original
	pinned.Time = gamedata.Window{
		Start: time.Date(2020, 1, 1, 0, 0, 0, 0, region.Zone()),
		End:   time.Date(2035, 1, 1, 0, 0, 0, 0, region.Zone()),
	}
	if user := original.Time.NewUser; user != nil {
		pinned.Time.NewUser = &gamedata.NewUser{
			Since:  time.Date(2020, 1, 1, 0, 0, 0, 0, region.Zone()),
			Offset: user.Offset,
			Days:   user.Days,
		}
		if user.Days > 0 {
			pinned.Time.NewUser.Days = 36500
		}
	}
	activityConfigs[original.ID] = pinned
	t.Cleanup(func() { activityConfigs[original.ID] = original })
}

// limitNewServerWindow gives the current event a timer that ends at end, for
// tests that need it to expire (an "always" event never does).
func limitNewServerWindow(t *testing.T, end time.Time) {
	t.Helper()
	original := celebrationConfig(t)
	limited := original
	limited.Time = gamedata.Window{Start: time.Date(2020, 1, 1, 0, 0, 0, 0, region.Zone()), End: end}
	activityConfigs[original.ID] = limited
	t.Cleanup(func() { activityConfigs[original.ID] = original })
}

// isolatePerCommanderNewServerWindow leaves only the newest new-server event
// that has a per-commander newuser span, so the span and timer arithmetic can
// still be asserted now that the newest event is "always".
func isolatePerCommanderNewServerWindow(t *testing.T) activityConfig {
	t.Helper()
	var keep activityConfig
	for _, config := range activityConfigs {
		if config.Type == activityTypeNewServerTasks && config.Time.NewUser != nil && config.ID > keep.ID {
			keep = config
		}
	}
	if keep.ID == 0 {
		t.Fatal("no new-server activity with a newuser window is configured")
	}
	removed := map[uint32]activityConfig{}
	for id, config := range activityConfigs {
		if config.Type == activityTypeNewServerTasks && id != keep.ID {
			removed[id] = config
		}
	}
	for id := range removed {
		delete(activityConfigs, id)
	}
	t.Cleanup(func() {
		for id, config := range removed {
			activityConfigs[id] = config
		}
	})
	return keep
}

func celebrationIDs(t *testing.T) []uint32 {
	t.Helper()
	config := celebrationConfig(t)
	var groups [][]uint32
	if err := json.Unmarshal(config.ConfigData, &groups); err != nil {
		t.Fatal(err)
	}
	var ids []uint32
	for _, group := range groups {
		ids = append(ids, group...)
	}
	return ids
}

// legacyNewServerFirstTask is the first task of the previous event (8120).
// The tests below still name tasks by their old ids; nsID maps each one to the
// task at the same position in the current event, whose layout is identical
// (same sub types, targets, counts and award_display, ids shifted by a
// constant).
const legacyNewServerFirstTask = 56801

func nsID(t *testing.T, legacy uint32) uint32 {
	t.Helper()
	ids := celebrationIDs(t)
	index := int(legacy) - legacyNewServerFirstTask
	if index < 0 || index >= len(ids) {
		t.Fatalf("task slot %d is outside the current new-server event (%d tasks)", legacy, len(ids))
	}
	return ids[index]
}

func TestNewServerStarterGetsAllTasks(t *testing.T) {
	game, commander, _ := newServerFixture(t)
	pinNewServerWindow(t)
	ctx := context.Background()
	if err := game.DB.InTx(ctx, func(q *db.Queries) error {
		return grantTasksStarter(newTx(ctx, q, commander.ID), commander)
	}); err != nil {
		t.Fatal(err)
	}
	list, err := taskList(ctx, game.DB.Queries, commander.ID)
	if err != nil {
		t.Fatal(err)
	}
	have := map[uint32]bool{}
	for _, task := range list.Info {
		have[task.GetId()] = true
	}
	for _, id := range celebrationIDs(t) {
		if !have[id] {
			t.Fatalf("new commander is missing celebration task %d", id)
		}
	}
}

func TestNewServerClaimedTaskIsListed(t *testing.T) {
	game, commander, now := newServerFixture(t)
	pinNewServerWindow(t)
	ctx := context.Background()
	if _, err := acceptTasks(ctx, game.DB.Queries, commander.ID, celebrationIDs(t), uint32(now.Unix())); err != nil {
		t.Fatal(err)
	}
	if _, err := game.DB.SubmitTask(ctx, db.SubmitTaskParams{CommanderID: commander.ID, TaskID: nsID(t, 56802), SubmitTime: uint32(now.Unix())}); err != nil {
		t.Fatal(err)
	}
	list, err := taskList(ctx, game.DB.Queries, commander.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range list.Info {
		if task.GetId() == nsID(t, 56802) && task.GetSubmitTime() == uint32(now.Unix()) {
			return
		}
	}
	t.Fatal("claimed celebration task disappeared from login list")
}

func fixtureSync(t *testing.T, game *Game, commander uint32, now time.Time) {
	t.Helper()
	if _, err := game.syncNewServerTasks(context.Background(), commander, now); err != nil {
		t.Fatal(err)
	}
}

func fixtureTask(t *testing.T, game *Game, commander, id uint32) db.CommanderTask {
	t.Helper()
	task, err := game.DB.GetTask(context.Background(), db.GetTaskParams{CommanderID: commander, TaskID: id})
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func fixtureCounter(t *testing.T, game *Game, commander, subtype, target, value uint32) {
	t.Helper()
	if err := game.DB.SetTaskCounter(context.Background(), db.SetTaskCounterParams{
		CommanderID: commander, SubType: subtype, Target: target, Value: value,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestNewServerIdempotenceAndNoRewards(t *testing.T) {
	game, player, now := newServerFixture(t)
	first, err := game.syncNewServerTasks(context.Background(), player.ID, now)
	if err != nil || first == nil || len(first.Info) != len(celebrationIDs(t)) {
		t.Fatalf("initialization: %v %v", first, err)
	}
	second, err := game.syncNewServerTasks(context.Background(), player.ID, now.Add(time.Second))
	if err != nil || second != nil {
		t.Fatalf("idempotent sync returned changes: %v %v", second, err)
	}
	resources, err := game.DB.ListResources(context.Background(), player.ID)
	if err != nil || len(resources) != 0 {
		t.Fatalf("sync changed rewards: %v %v", resources, err)
	}
}

func TestNewServerRecoversCountersWithoutDoubleCounting(t *testing.T) {
	game, player, now := newServerFixture(t)
	fixtureCounter(t, game, player.ID, TaskSubBuild, 0, 1)
	fixtureCounter(t, game, player.ID, TaskSubWin, 0, 2)
	fixtureCounter(t, game, player.ID, TaskSubDefeatEnemy, 0, 13)
	fixtureSync(t, game, player.ID, now)
	for id, want := range map[uint32]uint32{nsID(t, 56802): 1, nsID(t, 56910): 1, nsID(t, 56851): 2, nsID(t, 56870): 10} {
		if got := fixtureTask(t, game, player.ID, id).Progress; got != want {
			t.Fatalf("task %d = %d, want %d", id, got, want)
		}
	}
	fixtureSync(t, game, player.ID, now.Add(time.Minute))
	if got := fixtureTask(t, game, player.ID, nsID(t, 56851)).Progress; got != 2 {
		t.Fatalf("sync double counted wins: %d", got)
	}
}

func TestNewServerDailyRenewalKeepsMilestoneClaims(t *testing.T) {
	game, player, now := newServerFixture(t)
	fixtureCounter(t, game, player.ID, TaskSubBuild, 0, 1)
	fixtureSync(t, game, player.ID, now)
	for _, id := range []uint32{nsID(t, 56802), nsID(t, 56910)} {
		if _, err := game.DB.SubmitTask(context.Background(), db.SubmitTaskParams{
			CommanderID: player.ID, TaskID: id, SubmitTime: uint32(now.Unix()),
		}); err != nil {
			t.Fatal(err)
		}
	}
	fixtureSync(t, game, player.ID, now.Add(time.Minute))
	if fixtureTask(t, game, player.ID, nsID(t, 56802)).SubmitTime == 0 {
		t.Fatal("same-day claim reset")
	}
	fixtureSync(t, game, player.ID, now.AddDate(0, 0, 1))
	daily, milestone := fixtureTask(t, game, player.ID, nsID(t, 56802)), fixtureTask(t, game, player.ID, nsID(t, 56910))
	if daily.Progress != 0 || daily.SubmitTime != 0 || milestone.SubmitTime != uint32(now.Unix()) {
		t.Fatalf("daily %v milestone %v", daily, milestone)
	}
	fixtureCounter(t, game, player.ID, TaskSubBuild, 0, 2)
	fixtureSync(t, game, player.ID, now.AddDate(0, 0, 1).Add(time.Minute))
	if fixtureTask(t, game, player.ID, nsID(t, 56802)).Progress != 1 {
		t.Fatal("next day's build was not counted")
	}
}

func TestNewServerOlderUnknownDayDoesNotGuessDailyHistory(t *testing.T) {
	game, player, now := newServerFixture(t)
	fixtureCounter(t, game, player.ID, TaskSubBuild, 0, 10)
	fixtureSync(t, game, player.ID, now.AddDate(0, 0, 1))
	if fixtureTask(t, game, player.ID, nsID(t, 56802)).Progress != 0 || fixtureTask(t, game, player.ID, nsID(t, 56910)).Progress != 1 {
		t.Fatal("ambiguous daily history credited or milestone history lost")
	}
}

func TestNewServerPreservesAuthoritativeProgress(t *testing.T) {
	game, player, now := newServerFixture(t)
	fixtureSync(t, game, player.ID, now)
	if err := game.DB.SetTaskProgress(context.Background(), db.SetTaskProgressParams{CommanderID: player.ID, TaskID: nsID(t, 56803), Progress: 1}); err != nil {
		t.Fatal(err)
	}
	fixtureSync(t, game, player.ID, now.Add(time.Minute))
	if fixtureTask(t, game, player.ID, nsID(t, 56803)).Progress != 1 {
		t.Fatal("stored daily progress was reset")
	}
}

func TestNewServerShipAndChapterState(t *testing.T) {
	game, player, now := newServerFixture(t)
	for _, level := range []uint32{100, 101, 99} {
		if _, err := game.DB.CreateShip(context.Background(), db.CreateShipParams{
			CommanderID: player.ID, TemplateID: 101171, Level: level, MaxLevel: 125,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := game.DB.SaveChapterProgress(context.Background(), db.SaveChapterProgressParams{CommanderID: player.ID, ChapterID: 104, Progress: 100}); err != nil {
		t.Fatal(err)
	}
	fixtureSync(t, game, player.ID, now)
	for id, want := range map[uint32]uint32{nsID(t, 56920): 1, nsID(t, 56921): 2, nsID(t, 56922): 2, nsID(t, 56808): 1, nsID(t, 56809): 0} {
		if fixtureTask(t, game, player.ID, id).Progress != want {
			t.Fatalf("wrong state-derived task %d", id)
		}
	}
}

func TestNewServerClockRollbackAndMalformedBaselineFailClosed(t *testing.T) {
	game, player, now := newServerFixture(t)
	fixtureSync(t, game, player.ID, now.AddDate(0, 0, 1))
	if _, err := game.syncNewServerTasks(context.Background(), player.ID, now); err == nil {
		t.Fatal("clock rollback was accepted")
	}
	if err := game.DB.SaveNewServerDay(context.Background(), player.ID, celebrationConfig(t).ID, db.NewServerDay{Day: "2026-11-11", Baseline: "null"}); err != nil {
		t.Fatal(err)
	}
	if _, err := game.syncNewServerTasks(context.Background(), player.ID, now); err == nil {
		t.Fatal("malformed baseline was accepted")
	}
}

func TestNewServerExpiryDoesNotResetAndCannotClaim(t *testing.T) {
	game, player, now := newServerFixture(t)
	fixtureSync(t, game, player.ID, now)
	before := fixtureTask(t, game, player.ID, nsID(t, 56802))
	limitNewServerWindow(t, now.AddDate(0, 0, 7))
	expired := now.AddDate(1, 0, 0)
	changed, err := game.syncNewServerTasks(context.Background(), player.ID, expired)
	if err != nil || changed != nil || fixtureTask(t, game, player.ID, nsID(t, 56802)) != before {
		t.Fatal("expired activity changed tasks")
	}
	allowed, err := newServerTaskAllowed(context.Background(), game.DB.Queries, player.ID, nsID(t, 56802), expired)
	if err != nil || allowed {
		t.Fatal("expired celebration claim allowed")
	}
}

func TestNewServerSeparateCommandersAndUnrelatedTask(t *testing.T) {
	game, player, now := newServerFixture(t)
	other, err := game.DB.CreateCommander(context.Background(), db.CreateCommanderParams{
		AccountID: 12346, Name: "OtherSynthetic", StarterShip: 101171, RegisteredAt: player.RegisteredAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := game.DB.CreateTask(context.Background(), db.CreateTaskParams{CommanderID: player.ID, TaskID: 1, Progress: 7, AcceptTime: 8}); err != nil {
		t.Fatal(err)
	}
	fixtureCounter(t, game, player.ID, TaskSubBuild, 0, 1)
	fixtureSync(t, game, player.ID, now)
	fixtureSync(t, game, other.ID, now)
	if fixtureTask(t, game, other.ID, nsID(t, 56802)).Progress != 0 || fixtureTask(t, game, player.ID, 1).Progress != 7 {
		t.Fatal("other character or unrelated task changed")
	}
}

func TestNewServerEventsCoverTaskSubtypes(t *testing.T) {
	game, player, now := newServerFixture(t)
	pinNewServerWindow(t)
	fixtureSync(t, game, player.ID, now)
	events := []TaskEvent{
		{SubType: TaskSubDefeatBoss, Count: 3}, {SubType: TaskSubBuild, Count: 1},
		{SubType: TaskSubDailyChallenge, Count: 1}, {SubType: TaskSubHardChapter, Count: 1},
		{SubType: TaskSubExercise, Count: 1}, {SubType: TaskSubCommission, Count: 1},
		{SubType: TaskSubResearch, Count: 1}, {SubType: TaskSubWin, Count: 1},
		{SubType: TaskSubDefeatEnemy, Count: 10}, {SubType: TaskSubTacticalTraining, Count: 1},
		{SubType: TaskSubTrainMeowfficer, Count: 1}, {SubType: TaskSubGuildShopShip, Target: 102051, Count: 1},
	}
	if err := game.DB.InTx(context.Background(), func(q *db.Queries) error {
		_, err := game.applyTaskEvents(context.Background(), q, player.ID, events)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[uint32]uint32{nsID(t, 56801): 3, nsID(t, 56802): 1, nsID(t, 56803): 1, nsID(t, 56804): 1, nsID(t, 56805): 1, nsID(t, 56806): 1,
		nsID(t, 56807): 1, nsID(t, 56850): 1, nsID(t, 56870): 10, nsID(t, 56890): 1, nsID(t, 56930): 1, nsID(t, 56829): 1, nsID(t, 56940): 1} {
		if got := fixtureTask(t, game, player.ID, id).Progress; got != want {
			t.Fatalf("event task %d=%d, want %d", id, got, want)
		}
	}
}

func TestNewServerStaleConcurrentClaimCannotPayTwice(t *testing.T) {
	game, player, now := newServerClaimFixture(t)
	fixtureCounter(t, game, player.ID, TaskSubBuild, 0, 1)
	fixtureSync(t, game, player.ID, now)
	claim, ok, err := game.taskClaim(context.Background(), player.ID, nsID(t, 56802))
	if err != nil || !ok {
		t.Fatalf("claim unavailable: %v", err)
	}
	client := &connection.Client{CommanderID: player.ID}
	first, err := game.claimTasks(context.Background(), client, []taskClaimed{claim}, nil)
	if err != nil || len(first) != 1 || first[0].GetNumber() != 500 {
		t.Fatalf("initial payout: %v %v", first, err)
	}
	second, err := game.claimTasks(context.Background(), client, []taskClaimed{claim}, nil)
	if !refused(err) || len(second) != 0 {
		t.Fatalf("stale claim paid twice: %v %v", second, err)
	}
	resources, err := game.DB.ListResources(context.Background(), player.ID)
	if err != nil || len(resources) != 1 || resources[0].ResourceID != 660 || resources[0].Amount != 500 {
		t.Fatalf("wrong Pt balance: %v %v", resources, err)
	}
}

func TestNewServerWindowUsesCommanderAndTimer(t *testing.T) {
	_, player, now := newServerFixture(t)
	isolatePerCommanderNewServerWindow(t)
	if config, open := newServerActivity(player, now); !open || config.Time.NewUser == nil {
		t.Fatal("eligible commander missing active event")
	}
	player.RegisteredAt = now.AddDate(0, 0, -22).Unix()
	if _, open := newServerActivity(player, now); open {
		t.Fatal("21-day commander window ignored")
	}
	player.RegisteredAt = now.Unix()
	if _, open := newServerActivity(player, time.Date(2026, 11, 19, 0, 0, 0, 0, region.Zone())); open {
		t.Fatal("event timer ignored")
	}
}

func TestNewServerRealLessonHandlerCountsOnlySuccess(t *testing.T) {
	game, player, now := newServerFixture(t)
	pinNewServerWindow(t)
	fixtureSync(t, game, player.ID, now)
	oldBooks, oldSkills, oldExp := lessonBooks, skills, skillNeedExp
	t.Cleanup(func() { lessonBooks, skills, skillNeedExp = oldBooks, oldSkills, oldExp })
	lessonBooks = map[uint32]lessonBook{10001: {time: 3600, exp: 100, skillType: 1}}
	skills = map[uint32]skillConfig{100: {MaxLevel: 10, Type: 1}}
	skillNeedExp = map[uint32]uint32{1: 100, 2: 100}
	ship, err := game.DB.CreateShip(context.Background(), db.CreateShipParams{CommanderID: player.ID, TemplateID: 101171, Level: 1, MaxLevel: 100})
	if err != nil {
		t.Fatal(err)
	}
	if err := game.DB.AddShipSkill(context.Background(), db.AddShipSkillParams{ShipID: ship.ID, SkillID: 100, Level: 1}); err != nil {
		t.Fatal(err)
	}
	if err := game.DB.AddItem(context.Background(), db.AddItemParams{CommanderID: player.ID, ItemID: 10001, Count: 1}); err != nil {
		t.Fatal(err)
	}
	client := &connection.Client{CommanderID: player.ID}
	req := &protobuf.CS_22201{RoomId: proto.Uint32(1), ShipId: proto.Uint32(ship.ID), SkillPos: proto.Uint32(100), ItemId: proto.Uint32(10001)}
	if err := game.handleStartLesson(client, req); err != nil {
		t.Fatal(err)
	}
	if fixtureTask(t, game, player.ID, nsID(t, 56890)).Progress != 1 {
		t.Fatal("successful lesson did not count")
	}
	if err := game.handleStartLesson(client, req); err != nil {
		t.Fatal(err)
	}
	if fixtureTask(t, game, player.ID, nsID(t, 56891)).Progress != 1 {
		t.Fatal("refused repeated lesson counted")
	}
}

func TestNewServerRealCatHandlerCountsOnlySuccess(t *testing.T) {
	game, player, now := newServerFixture(t)
	pinNewServerWindow(t)
	fixtureSync(t, game, player.ID, now)
	oldPools, oldCandidates, oldTimes, oldCount := meowfficerPools, meowfficerCandidates, meowfficerTimes, meowfficerBoxCount
	t.Cleanup(func() {
		meowfficerPools, meowfficerCandidates, meowfficerTimes, meowfficerBoxCount = oldPools, oldCandidates, oldTimes, oldCount
	})
	meowfficerPools = map[uint32]meowfficerBoxPool{1: {ID: 1, UseItem: 20011, Number: 1}}
	meowfficerCandidates = map[uint32][]uint32{1: {100}}
	meowfficerTimes = map[uint32]uint32{100: 3600}
	meowfficerBoxCount = 1
	if err := game.DB.AddItem(context.Background(), db.AddItemParams{CommanderID: player.ID, ItemID: 20011, Count: 1}); err != nil {
		t.Fatal(err)
	}
	client := &connection.Client{CommanderID: player.ID}
	if err := game.handleTrainMeowfficerBox(client, &protobuf.CS_25002{Boxid: proto.Uint32(1)}); err != nil {
		t.Fatal(err)
	}
	if fixtureTask(t, game, player.ID, nsID(t, 56930)).Progress != 1 {
		t.Fatal("successful cat training did not count")
	}
	if err := game.handleTrainMeowfficerBox(client, &protobuf.CS_25002{Boxid: proto.Uint32(1)}); err != nil {
		t.Fatal(err)
	}
	if fixtureTask(t, game, player.ID, nsID(t, 56931)).Progress != 1 {
		t.Fatal("refused cat training counted")
	}
}

func TestNewServerRenewedGenerationRejectsStaleClaim(t *testing.T) {
	game, player, now := newServerClaimFixture(t)
	fixtureCounter(t, game, player.ID, TaskSubBuild, 0, 1)
	fixtureSync(t, game, player.ID, now)
	claim, ok, err := game.taskClaim(context.Background(), player.ID, nsID(t, 56802))
	if err != nil || !ok {
		t.Fatalf("initial claim unavailable: %v", err)
	}
	if err := game.DB.RenewNewServerTask(context.Background(), player.ID, nsID(t, 56802), claim.task.AcceptTime+86400); err != nil {
		t.Fatal(err)
	}
	if err := game.DB.SetTaskProgress(context.Background(), db.SetTaskProgressParams{CommanderID: player.ID, TaskID: nsID(t, 56802), Progress: 1}); err != nil {
		t.Fatal(err)
	}
	awards, err := game.claimTasks(context.Background(), &connection.Client{CommanderID: player.ID}, []taskClaimed{claim}, nil)
	if !refused(err) || len(awards) != 0 {
		t.Fatal("previous day's pending claim could claim renewed task")
	}
}

func TestNewServerUnknownCommanderFails(t *testing.T) {
	game, _, now := newServerFixture(t)
	if _, err := game.syncNewServerTasks(context.Background(), 99999, now); err == nil {
		t.Fatal("unknown commander accepted")
	}
}

func TestNewServerConcurrentClaimsPayOnce(t *testing.T) {
	game, player, now := newServerClaimFixture(t)
	fixtureCounter(t, game, player.ID, TaskSubBuild, 0, 1)
	fixtureSync(t, game, player.ID, now)
	claim, ok, err := game.taskClaim(context.Background(), player.ID, nsID(t, 56802))
	if err != nil || !ok {
		t.Fatalf("claim unavailable: %v", err)
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	errors := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := game.claimTasks(context.Background(), &connection.Client{CommanderID: player.ID}, []taskClaimed{claim}, nil)
			errors <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errors)
	success, rejected := 0, 0
	for err := range errors {
		if err == nil {
			success++
		} else if refused(err) {
			rejected++
		} else {
			t.Fatal(err)
		}
	}
	resources, err := game.DB.ListResources(context.Background(), player.ID)
	if err != nil || success != 1 || rejected != 1 || len(resources) != 1 || resources[0].Amount != 500 {
		t.Fatalf("concurrent claim: successes=%d rejected=%d resources=%v err=%v", success, rejected, resources, err)
	}
}

// These tests exercise handlers using the real clock. The other calendar tests
// retain their fixed fixture; crossing midnight must not renew this fixture
// between setup and the handler under test.
func newServerClaimFixture(t *testing.T) (*Game, db.Commander, time.Time) {
	game, _, _ := newServerFixture(t)
	pinNewServerWindow(t)
	now := time.Now().In(region.Zone())
	player, err := game.DB.CreateCommander(context.Background(), db.CreateCommanderParams{
		AccountID: 67890, Name: "CurrentDayFixture", StarterShip: 101171, RegisteredAt: now.Add(-time.Minute).Unix(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return game, player, now
}

func TestNewServerDoesNotBreakQuickFinishOfOtherTasks(t *testing.T) {
	game, player, _ := newServerFixture(t)
	config := taskConfigs[1]
	config.TargetNum, config.QuickFinish, config.SubType = 99, 1, TaskSubWin
	config.awards = [][]uint32{{dropTypeResource, 660, 500}}
	if _, err := game.DB.CreateTask(context.Background(), db.CreateTaskParams{
		CommanderID: player.ID, TaskID: 1, Progress: 0, AcceptTime: 100,
	}); err != nil {
		t.Fatal(err)
	}
	task := fixtureTask(t, game, player.ID, 1)
	if err := game.DB.AddItem(context.Background(), db.AddItemParams{CommanderID: player.ID, ItemID: itemQuickTaskPass, Count: 1}); err != nil {
		t.Fatal(err)
	}
	claim := taskClaimed{task: task, config: config, drops: config.awards}
	awards, err := game.claimTasks(context.Background(), &connection.Client{CommanderID: player.ID}, []taskClaimed{claim}, func(tx *Tx) error {
		return tx.SpendItem(itemQuickTaskPass, 1)
	})
	if err != nil || len(awards) != 1 {
		t.Fatalf("ordinary voucher quick-finish regressed: %v %v", awards, err)
	}
}
