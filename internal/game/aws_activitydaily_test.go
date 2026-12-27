package game

import (
	"context"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 30 (接手窗 2026-12-07): the daily tasks of activity 51405 (29208 build, 29209
// win 15 battles, 29210 clear a hard main stage; task type 36) start over at
// each server midnight.

const dailyAct = 51405

var dailyTasks = []uint32{29208, 29209, 29210}

func dailyDay(t time.Time) string { return t.In(gamedata.Zone()).Format("2006-01-02") }

// dailyRows are the commander's stored rows of the activity by task.
func dailyRows(t *testing.T, game *Game, commander uint32) map[uint32]db.ListActivityTasksRow {
	t.Helper()
	rows, err := game.DB.Queries.ListActivityTasks(context.Background(), commander)
	if err != nil {
		t.Fatal(err)
	}
	out := map[uint32]db.ListActivityTasksRow{}
	for _, row := range rows {
		if row.ActID == dailyAct {
			out[row.TaskID] = row
		}
	}
	return out
}

func dailySeed(t *testing.T, game *Game, commander uint32) {
	t.Helper()
	ctx := context.Background()
	q := game.DB.Queries
	if err := q.SetActivityTaskProgress(ctx, db.SetActivityTaskProgressParams{CommanderID: commander, ActID: dailyAct, TaskID: 29207, Progress: 1}); err != nil {
		t.Fatal(err)
	}
	if err := q.FinishActivityTask(ctx, db.FinishActivityTaskParams{CommanderID: commander, ActID: dailyAct, TaskID: 29208, Progress: 3}); err != nil {
		t.Fatal(err)
	}
	if err := q.SetActivityTaskProgress(ctx, db.SetActivityTaskProgressParams{CommanderID: commander, ActID: dailyAct, TaskID: 29209, Progress: 7}); err != nil {
		t.Fatal(err)
	}
}

// dailyMark makes the activity's last seen day the given time's.
func dailyMark(t *testing.T, game *Game, commander uint32, at time.Time) {
	t.Helper()
	if err := game.DB.Queries.SaveNewServerDay(context.Background(), commander, dailyAct, db.NewServerDay{Day: dailyDay(at), Baseline: "{}"}); err != nil {
		t.Fatal(err)
	}
}

func TestDailyActivityTasksOnlyForTheListedActivity(t *testing.T) {
	fullManualFixture(t)
	if got := dailyActivityTaskIDs(dailyAct); !slices.Equal(got, dailyTasks) {
		t.Fatalf("51405 daily tasks %v, want %v", got, dailyTasks)
	}
	// these hold type 36 tasks too (or none); they must stay as they were
	for _, id := range []uint32{4897, 51402, 51404, 1111, 970001, 51602, 1000005, 1000125, 0} {
		if got := dailyActivityTaskIDs(id); len(got) != 0 {
			t.Errorf("activity %d would roll %v", id, got)
		}
	}
}

func TestDailyActivityRollKeepsTodayAndStartsANewDayOver(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	q := game.DB.Queries
	today := time.Now()
	tomorrow := nextDay(today).Add(time.Hour)
	yesterday := startOfDay(today).Add(-time.Hour)
	dailySeed(t, game, player.ID)

	// the first look only notes the day: the rows may be today's
	for i := 0; i < 2; i++ {
		rolled, _, err := rollActivityDay(ctx, q, player.ID, dailyAct, today)
		if err != nil || rolled {
			t.Fatalf("look %d today: rolled=%v err=%v", i, rolled, err)
		}
	}
	if rows := dailyRows(t, game, player.ID); len(rows) != 3 || !rows[29208].Finished || rows[29209].Progress != 7 {
		t.Fatalf("rows changed on the first look: %+v", rows)
	}

	// another activity's rows and a clock that went back start nothing over
	if rolled, _, err := rollActivityDay(ctx, q, player.ID, 51402, tomorrow); err != nil || rolled {
		t.Fatalf("51402 rolled=%v err=%v", rolled, err)
	}
	if rolled, _, err := rollActivityDay(ctx, q, player.ID, dailyAct, yesterday); err != nil || rolled {
		t.Fatalf("a day back rolled=%v err=%v", rolled, err)
	}
	if rows := dailyRows(t, game, player.ID); len(rows) != 3 {
		t.Fatalf("rows changed: %+v", rows)
	}

	// tomorrow: the three daily tasks start over, the story task stays
	rolled, ids, err := rollActivityDay(ctx, q, player.ID, dailyAct, tomorrow)
	if err != nil || !rolled || !slices.Equal(ids, dailyTasks) {
		t.Fatalf("tomorrow: rolled=%v ids=%v err=%v", rolled, ids, err)
	}
	rows := dailyRows(t, game, player.ID)
	if len(rows) != 1 || rows[29207].Progress != 1 {
		t.Fatalf("rows after the new day: %+v, want only 29207 at 1", rows)
	}
	// and only once for the day
	dailySeed(t, game, player.ID)
	if rolled, _, err := rollActivityDay(ctx, q, player.ID, dailyAct, tomorrow.Add(time.Hour)); err != nil || rolled {
		t.Fatalf("second look of the day: rolled=%v err=%v", rolled, err)
	}
	if rows := dailyRows(t, game, player.ID); len(rows) != 3 {
		t.Fatalf("rows lost within a day: %+v", rows)
	}
}

func TestDailyActivityListStartsTheDayOver(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	openForTest(t, dailyAct)
	dailySeed(t, game, player.ID)
	dailyMark(t, game, player.ID, time.Now().AddDate(0, 0, -1))

	info := afInit(t, game, player.ID, dailyAct)
	if info == nil {
		t.Fatal("51405 is not in SC_20201")
	}
	if p, ok := afProgress(info, 29209); !ok || p != 0 {
		t.Fatalf("29209 progress %d ok=%v, want 0 on a new day", p, ok)
	}
	if slices.Contains(info.GetFinishIds(), 29208) {
		t.Fatalf("29208 still claimed on a new day: %v", info.GetFinishIds())
	}
	if p, ok := afProgress(info, 29207); !ok || p != 1 {
		t.Fatalf("29207 (not a daily task) progress %d ok=%v, want 1", p, ok)
	}
}

func TestDailyActivityTaskCanBeClaimedAgainTheNextDay(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	openForTest(t, dailyAct)
	ctx := context.Background()
	client := &connection.Client{CommanderID: player.ID}
	dailyMark(t, game, player.ID, time.Now())

	win15 := func() {
		t.Helper()
		if _, _, err := game.commit(ctx, player.ID, func(tx *Tx) error {
			tx.event(TaskEvent{SubType: TaskSubWin, Count: 15})
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	win15()
	if p, ok := afProgress(afInit(t, game, player.ID, dailyAct), 29209); !ok || p != 15 {
		t.Fatalf("29209 after 15 wins: %d ok=%v", p, ok)
	}
	afSubmit(t, game, client, dailyAct, 29209)
	if info := afInit(t, game, player.ID, dailyAct); !slices.Contains(info.GetFinishIds(), 29209) {
		t.Fatalf("29209 not claimed: %v", info)
	}

	// the day after
	dailyMark(t, game, player.ID, time.Now().AddDate(0, 0, -1))
	info := afInit(t, game, player.ID, dailyAct)
	if slices.Contains(info.GetFinishIds(), 29209) {
		t.Fatalf("29209 still claimed the next day: %v", info.GetFinishIds())
	}
	if p, _ := afProgress(info, 29209); p != 0 {
		t.Fatalf("29209 progress %d the next day", p)
	}
	win15()
	afSubmit(t, game, client, dailyAct, 29209)
	if info := afInit(t, game, player.ID, dailyAct); !slices.Contains(info.GetFinishIds(), 29209) {
		t.Fatalf("29209 not claimed the second day: %v", info)
	}
}

func TestDailyActivityMidnightPushDropsAndGivesTheTasksBack(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	openForTest(t, dailyAct)
	ctx := context.Background()
	midnight := nextDay(time.Now())

	// a commander the day of whom isn't known yet: noted, nothing to push
	if pushes, err := game.rollDailyActivityTasks(ctx, player.ID, midnight); err != nil || pushes != nil {
		t.Fatalf("first look: %v err=%v", pushes, err)
	}
	pushes, err := game.rollDailyActivityTasks(ctx, player.ID, midnight.AddDate(0, 0, 1))
	if err != nil || len(pushes) != 2 {
		t.Fatalf("a new day: %d pushes err=%v", len(pushes), err)
	}
	removed, ok1 := pushes[0].(*protobuf.SC_20204)
	added, ok2 := pushes[1].(*protobuf.SC_20203)
	if !ok1 || !ok2 {
		t.Fatalf("pushes are %T, %T, want SC_20204 then SC_20203", pushes[0], pushes[1])
	}
	for name, lists := range map[string][]*protobuf.ACT_TASK_LIST{"SC_20204": removed.GetInfo(), "SC_20203": added.GetInfo()} {
		// 51405 and 1000145 (31) both run, in no fixed order
		if len(lists) != 2 {
			t.Fatalf("%s lists %v, want 51405 and 1000145", name, lists)
		}
		var list, other *protobuf.ACT_TASK_LIST
		for _, l := range lists {
			if l.GetActId() == dailyAct {
				list = l
			} else {
				other = l
			}
		}
		if list == nil || other.GetActId() != 1000145 || len(other.GetTasks()) != 4 {
			t.Fatalf("%s lists %v, want 51405 and 1000145 (4 tasks)", name, lists)
		}
		var ids []uint32
		for _, task := range list.GetTasks() {
			if task.GetProgress() != 0 {
				t.Fatalf("%s task %v has progress", name, task)
			}
			ids = append(ids, task.GetId())
		}
		if !slices.Equal(ids, dailyTasks) {
			t.Fatalf("%s tasks %v, want %v", name, ids, dailyTasks)
		}
	}
	for _, gone := range removed.GetInfo() {
		for _, again := range added.GetInfo() {
			if again.GetActId() == gone.GetActId() && !proto.Equal(gone, again) {
				t.Fatalf("activity %d: dropped and given back tasks differ", gone.GetActId())
			}
		}
	}
	// the same day again: nothing
	if pushes, err := game.rollDailyActivityTasks(ctx, player.ID, midnight.AddDate(0, 0, 1)); err != nil || pushes != nil {
		t.Fatalf("same day again: %v err=%v", pushes, err)
	}
}

// 31 (接手窗 2026-12-07): activity 1000145 (Capsule Rerun 9, the lightweight
// Lexington II rerun, type 13, always) refreshes its four daily tasks every
// day too (user): 10000515 build, 10000516 win 15, 10000517 clear a hard
// stage, 10000518 clear an event stage. Its other 17 tasks are one-off.
func TestDailyActivity1000145StartsItsFourDailyTasksOverAndKeepsTheRest(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	const act = 1000145
	openForTest(t, act)
	ctx := context.Background()
	q := game.DB.Queries
	if got, want := dailyActivityTaskIDs(act), []uint32{10000515, 10000516, 10000517, 10000518}; !slices.Equal(got, want) {
		t.Fatalf("1000145 daily tasks %v, want %v", got, want)
	}
	if err := q.FinishActivityTask(ctx, db.FinishActivityTaskParams{CommanderID: player.ID, ActID: act, TaskID: 10000515, Progress: 3}); err != nil {
		t.Fatal(err)
	}
	if err := q.SetActivityTaskProgress(ctx, db.SetActivityTaskProgressParams{CommanderID: player.ID, ActID: act, TaskID: 10000516, Progress: 7}); err != nil {
		t.Fatal(err)
	}
	// one-off tasks: a claimed one and one under way
	if err := q.FinishActivityTask(ctx, db.FinishActivityTaskParams{CommanderID: player.ID, ActID: act, TaskID: 10000519, Progress: 1}); err != nil {
		t.Fatal(err)
	}
	if err := q.SetActivityTaskProgress(ctx, db.SetActivityTaskProgressParams{CommanderID: player.ID, ActID: act, TaskID: 10000535, Progress: 2}); err != nil {
		t.Fatal(err)
	}
	if err := q.SaveNewServerDay(ctx, player.ID, act, db.NewServerDay{Day: dailyDay(time.Now().AddDate(0, 0, -1)), Baseline: "{}"}); err != nil {
		t.Fatal(err)
	}
	info := afInit(t, game, player.ID, act)
	if info == nil {
		t.Fatal("1000145 is not in SC_20201")
	}
	if slices.Contains(info.GetFinishIds(), 10000515) {
		t.Fatalf("10000515 still claimed on a new day: %v", info.GetFinishIds())
	}
	if p, ok := afProgress(info, 10000516); !ok || p != 0 {
		t.Fatalf("10000516 progress %d ok=%v, want 0 on a new day", p, ok)
	}
	if !slices.Contains(info.GetFinishIds(), 10000519) {
		t.Fatalf("one-off 10000519 lost its claim: %v", info.GetFinishIds())
	}
	if p, ok := afProgress(info, 10000535); !ok || p != 2 {
		t.Fatalf("one-off 10000535 progress %d ok=%v, want 2", p, ok)
	}
}
