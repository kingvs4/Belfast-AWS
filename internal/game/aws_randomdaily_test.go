package game

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// A2 (夜班修复窗口 2026-12-06): activity 1000153, ACTIVITY_TYPE_RANDOM_DAILY_TASK.
// Static evidence only; these tests drive the real entry points
// (handleActivityOperation, handleSubmitTask, commit, taskList).

const (
	rdActivity = 1000153
	rdPT       = 221018
)

func rdTask(t *testing.T, game *Game, commander, id uint32) (db.CommanderTask, bool) {
	t.Helper()
	task, err := game.DB.GetTask(context.Background(), db.GetTaskParams{CommanderID: commander, TaskID: id})
	if errors.Is(err, sql.ErrNoRows) {
		return task, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return task, true
}

// rdPin makes the draw take task id (the pool's first pick) until the test ends.
func rdPin(t *testing.T, config activityConfig, id uint32) {
	t.Helper()
	index := slices.Index(randomDailyCandidates(config), id)
	if index < 0 {
		t.Fatalf("task %d is not a candidate of activity %d: %v", id, config.ID, randomDailyCandidates(config))
	}
	original := randomDailyPick
	randomDailyPick = func(n int) int { return index }
	t.Cleanup(func() { randomDailyPick = original })
}

func rdDraw(t *testing.T, game *Game, client *connection.Client) {
	t.Helper()
	if err := game.handleActivityOperation(client, ops(rdActivity, 1, 0, 0)); err != nil {
		t.Fatal(err)
	}
}

func rdClaim(t *testing.T, game *Game, client *connection.Client, id uint32) {
	t.Helper()
	if err := game.handleSubmitTask(client, &protobuf.CS_20005{Id: proto.Uint32(id)}); err != nil {
		t.Fatal(err)
	}
}

func rdProgress(t *testing.T, game *Game, commander uint32, event TaskEvent) {
	t.Helper()
	if _, _, err := game.commit(context.Background(), commander, func(tx *Tx) error { tx.event(event); return nil }); err != nil {
		t.Fatal(err)
	}
}

// rdAgeDraw moves the stored draw (activity state and task row) a day and
// two hours into the past: yesterday's draw.
func rdAgeDraw(t *testing.T, game *Game, commander uint32, ids ...uint32) {
	t.Helper()
	const back = 26 * 3600
	st := state(t, game, commander, rdActivity)
	st.Data1 -= back
	if err := game.DB.SaveActivity(context.Background(), db.SaveActivityParams(st)); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		manualSQL(t, game, "UPDATE commander_tasks SET accept_time=accept_time-? WHERE commander_id=? AND task_id=?", back, commander, id)
	}
}

func TestRandomDailyDataAndCandidates(t *testing.T) {
	fullManualFixture(t)
	if !randomDailyOn {
		t.Fatal("activity_event_turning is not loaded")
	}
	config, ok := activityConfigs[rdActivity]
	if !ok || config.Type != activityTypeRandomDailyTask || config.ConfigID != 16 {
		t.Fatalf("activity %d: %+v ok=%v", rdActivity, config, ok)
	}
	all := randomDailyTaskIDs(config)
	if len(all) != 15 || all[0] != 10000538 || all[14] != 10000552 {
		t.Fatalf("turning row 16 tasks: %v", all)
	}
	candidates := randomDailyCandidates(config)
	if len(candidates) != 14 || slices.Contains(candidates, 10000546) {
		t.Fatalf("candidates %v (10000546 counts a sub_type the server never reports)", candidates)
	}
	for _, id := range all {
		task, ok := taskConfigs[id]
		if !ok || len(task.awards) != 1 || !slices.Equal(task.awards[0], []uint32{8, rdPT, 10}) {
			t.Fatalf("task %d: ok=%v config=%+v", id, ok, task)
		}
	}
}

func TestRandomDailyIsRefusedWhileClosed(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	rdPin(t, activityConfigs[rdActivity], 10000540)
	rdDraw(t, game, client)
	for _, id := range randomDailyTaskIDs(activityConfigs[rdActivity]) {
		if _, ok := rdTask(t, game, player.ID, id); ok {
			t.Fatalf("a closed activity gave task %d", id)
		}
	}
}

func TestRandomDailyDrawOncePerDayAndClaimOnce(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: player.ID}
	config := openForTest(t, rdActivity)
	rdPin(t, config, 10000540) // sub_type 80: commissions done, 2 of them

	if info := activityPTInfo(t, game, player, rdActivity); info.GetData1() != 0 {
		t.Fatalf("a new commander's data1 %d", info.GetData1())
	}
	rdDraw(t, game, client)
	task, ok := rdTask(t, game, player.ID, 10000540)
	if !ok || task.Progress != 0 || task.SubmitTime != 0 || task.AcceptTime == 0 {
		t.Fatalf("drawn task: %+v ok=%v", task, ok)
	}
	drawn := 0
	for _, id := range randomDailyTaskIDs(config) {
		if _, ok := rdTask(t, game, player.ID, id); ok {
			drawn++
		}
	}
	if drawn != 1 {
		t.Fatalf("%d tasks drawn, want 1", drawn)
	}
	st := state(t, game, player.ID, rdActivity)
	if !slices.Equal(st.Data1List, []uint32{10000540}) || !sameServerDay(time.Unix(int64(st.Data1), 0), time.Now()) {
		t.Fatalf("activity state after the draw: %+v", st)
	}
	info := activityPTInfo(t, game, player, rdActivity)
	if info.GetData1() != st.Data1 {
		t.Fatalf("SC_11200 data1 %d, stored %d", info.GetData1(), st.Data1)
	}
	// the second request of the day changes nothing, the client may send it again
	rdDraw(t, game, client)
	if after := state(t, game, player.ID, rdActivity); after.Data1 != st.Data1 || !slices.Equal(after.Data1List, st.Data1List) {
		t.Fatalf("second draw of the day: %+v then %+v", st, after)
	}
	// the login list carries it
	list, err := taskList(ctx, game.DB.Queries, player.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(list.GetInfo(), func(i *protobuf.TASKINFO) bool { return i.GetId() == 10000540 }) {
		t.Fatal("today's random daily task is missing from SC_20001")
	}

	// not finished: refused, nothing paid
	rdClaim(t, game, client, 10000540)
	if task, _ := rdTask(t, game, player.ID, 10000540); task.SubmitTime != 0 || walletPT(t, game, player.ID, rdPT) != 0 {
		t.Fatalf("claimed an unfinished task: %+v", task)
	}
	rdProgress(t, game, player.ID, TaskEvent{SubType: TaskSubCommission, Count: 1})
	if task, _ := rdTask(t, game, player.ID, 10000540); task.Progress != 1 {
		t.Fatalf("progress after one commission: %+v", task)
	}
	rdProgress(t, game, player.ID, TaskEvent{SubType: TaskSubCommission, Count: 1})
	if task, _ := rdTask(t, game, player.ID, 10000540); task.Progress != 2 {
		t.Fatalf("progress after two commissions: %+v", task)
	}
	rdClaim(t, game, client, 10000540)
	if task, _ := rdTask(t, game, player.ID, 10000540); task.SubmitTime == 0 {
		t.Fatal("the finished task was refused")
	}
	if got := walletPT(t, game, player.ID, rdPT); got != 10 {
		t.Fatalf("221018 after the claim: %d, want 10", got)
	}
	rdClaim(t, game, client, 10000540)
	if got := walletPT(t, game, player.ID, rdPT); got != 10 {
		t.Fatalf("claimed twice: %d", got)
	}
	// a claimed task stays claimed through a second draw request of the day
	rdDraw(t, game, client)
	if task, _ := rdTask(t, game, player.ID, 10000540); task.SubmitTime == 0 {
		t.Fatal("a second draw of the day reopened the claimed task")
	}
}

func TestRandomDailyYesterdaysTaskIsStaleAndReplaced(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: player.ID}
	config := openForTest(t, rdActivity)
	rdPin(t, config, 10000540)
	rdDraw(t, game, client)
	rdProgress(t, game, player.ID, TaskEvent{SubType: TaskSubCommission, Count: 2})
	rdAgeDraw(t, game, player.ID, 10000540)

	// a day later, before the next draw: no list entry, no claim
	list, err := taskList(ctx, game.DB.Queries, player.ID)
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(list.GetInfo(), func(i *protobuf.TASKINFO) bool { return i.GetId() == 10000540 }) {
		t.Fatal("yesterday's task is still listed")
	}
	rdClaim(t, game, client, 10000540)
	if task, _ := rdTask(t, game, player.ID, 10000540); task.SubmitTime != 0 || walletPT(t, game, player.ID, rdPT) != 0 {
		t.Fatalf("claimed yesterday's task: %+v", task)
	}

	// the next draw takes it back and gives another one
	rdPin(t, config, 10000539) // sub_type 40
	rdDraw(t, game, client)
	if _, ok := rdTask(t, game, player.ID, 10000540); ok {
		t.Fatal("yesterday's task survived the new draw")
	}
	if task, ok := rdTask(t, game, player.ID, 10000539); !ok || task.Progress != 0 || task.SubmitTime != 0 {
		t.Fatalf("today's task: %+v ok=%v", task, ok)
	}
	if st := state(t, game, player.ID, rdActivity); !slices.Equal(st.Data1List, []uint32{10000539}) || !sameServerDay(time.Unix(int64(st.Data1), 0), time.Now()) {
		t.Fatalf("state after the new draw: %+v", st)
	}
}

func TestRandomDailySameTaskTwoDaysRunStartsOver(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	config := openForTest(t, rdActivity)
	rdPin(t, config, 10000540)
	rdDraw(t, game, client)
	rdProgress(t, game, player.ID, TaskEvent{SubType: TaskSubCommission, Count: 2})
	rdClaim(t, game, client, 10000540)
	if got := walletPT(t, game, player.ID, rdPT); got != 10 {
		t.Fatalf("first day's claim paid %d", got)
	}
	rdAgeDraw(t, game, player.ID, 10000540)

	rdDraw(t, game, client) // the same task again
	task, ok := rdTask(t, game, player.ID, 10000540)
	if !ok || task.Progress != 0 || task.SubmitTime != 0 {
		t.Fatalf("second day's task is not a fresh one: %+v ok=%v", task, ok)
	}
	rdClaim(t, game, client, 10000540)
	if got := walletPT(t, game, player.ID, rdPT); got != 10 {
		t.Fatalf("claimed the fresh task unfinished: %d", got)
	}
	rdProgress(t, game, player.ID, TaskEvent{SubType: TaskSubCommission, Count: 2})
	rdClaim(t, game, client, 10000540)
	if got := walletPT(t, game, player.ID, rdPT); got != 20 {
		t.Fatalf("second day's claim: %d, want 20", got)
	}
}

func TestRandomDailyStopsWhenTheActivityEnds(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	original := activityConfigs[rdActivity]
	config := openForTest(t, rdActivity)
	rdPin(t, config, 10000540)
	rdDraw(t, game, client)
	rdProgress(t, game, player.ID, TaskEvent{SubType: TaskSubCommission, Count: 2})

	activityConfigs[rdActivity] = original // the activity is over (openForTest restores it again at the end)
	rdClaim(t, game, client, 10000540)
	if task, _ := rdTask(t, game, player.ID, 10000540); task.SubmitTime != 0 || walletPT(t, game, player.ID, rdPT) != 0 {
		t.Fatalf("claimed after the activity ended: %+v", task)
	}
	list, err := taskList(context.Background(), game.DB.Queries, player.ID)
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(list.GetInfo(), func(i *protobuf.TASKINFO) bool { return i.GetId() == 10000540 }) {
		t.Fatal("a task of an ended activity is still listed")
	}
}
