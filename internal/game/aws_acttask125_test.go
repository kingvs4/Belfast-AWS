package game

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// 补丁 125: CS_20209 (handleUpdateActivityTaskProgress) and CS_20207
// (handleQuickActivityTask) had no test calling them.

const (
	at125TaskAct   = 4982  // type 13; 19209 / 19210 are sub_type 2012 (client counted)
	at125CruiseAct = 7011  // type 54; 42318 is sub_type 23, target 60, quick_finish 1
	at125Cruise    = 42318 // award [1, 4011, 60]
)

func at125Update(act, task, mode, progress uint32) *protobuf.ACT_TASK_UPDATE {
	return &protobuf.ACT_TASK_UPDATE{ActId: proto.Uint32(act), TaskId: proto.Uint32(task), Mode: proto.Uint32(mode), Progress: proto.Uint32(progress)}
}

func at125Progress(t *testing.T, game *Game, commander, act, task uint32) uint32 {
	t.Helper()
	info := afInit(t, game, commander, act)
	if info == nil {
		t.Fatalf("activity %d not in the task lists", act)
	}
	progress, ok := afProgress(info, task)
	if !ok {
		t.Fatalf("task %d not open in activity %d (finished %v)", task, act, info.GetFinishIds())
	}
	return progress
}

func at125Finished(t *testing.T, game *Game, commander, act, task uint32) bool {
	t.Helper()
	info := afInit(t, game, commander, act)
	return info != nil && slices.Contains(info.GetFinishIds(), task)
}

// at125Row is the stored activity_tasks row, which afInit doesn't show for a
// task that isn't one of the activity's.
func at125Row(t *testing.T, game *Game, commander, act, task uint32) (db.ListActivityTasksRow, bool) {
	t.Helper()
	rows, err := game.DB.ListActivityTasks(context.Background(), commander)
	must(t, err)
	for _, row := range rows {
		if row.ActID == act && row.TaskID == task {
			return row, true
		}
	}
	return db.ListActivityTasksRow{}, false
}

func TestAT125ActivityTaskProgressSetsAndAppends(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	openTaskActivityForTest(t, at125TaskAct)
	client := &connection.Client{CommanderID: player.ID}
	send := func(updates ...*protobuf.ACT_TASK_UPDATE) {
		t.Helper()
		if err := game.handleUpdateActivityTaskProgress(client, &protobuf.CS_20209{Progressinfo: updates}); err != nil {
			t.Fatal(err)
		}
	}
	if got := at125Progress(t, game, player.ID, at125TaskAct, 19210); got != 0 {
		t.Fatalf("19210 starts at %d", got)
	}
	send(at125Update(at125TaskAct, 19209, taskProgressSet, 1), at125Update(at125TaskAct, 19210, taskProgressAppend, 3))
	if got := at125Progress(t, game, player.ID, at125TaskAct, 19209); got != 1 {
		t.Fatalf("19209 %d after set 1", got)
	}
	if got := at125Progress(t, game, player.ID, at125TaskAct, 19210); got != 3 {
		t.Fatalf("19210 %d after append 3", got)
	}
	send(at125Update(at125TaskAct, 19210, taskProgressAppend, 2))
	if got := at125Progress(t, game, player.ID, at125TaskAct, 19210); got != 5 {
		t.Fatalf("19210 %d after append 2 more", got)
	}
	// activity tasks keep counting past their target (10)
	send(at125Update(at125TaskAct, 19210, taskProgressSet, 15))
	if got := at125Progress(t, game, player.ID, at125TaskAct, 19210); got != 15 {
		t.Fatalf("19210 %d after set 15", got)
	}
	if at125Finished(t, game, player.ID, at125TaskAct, 19210) {
		t.Fatal("a progress report finished 19210")
	}
}

func TestAT125ActivityTaskProgressRefusals(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	openTaskActivityForTest(t, at125TaskAct)
	openTaskActivityForTest(t, at125CruiseAct)
	client := &connection.Client{CommanderID: player.ID}
	send := func(updates ...*protobuf.ACT_TASK_UPDATE) {
		t.Helper()
		if err := game.handleUpdateActivityTaskProgress(client, &protobuf.CS_20209{Progressinfo: updates}); err != nil {
			t.Fatal(err)
		}
	}
	send(at125Update(at125TaskAct, 19210, taskProgressSet, 4))
	cases := []struct {
		name    string
		updates []*protobuf.ACT_TASK_UPDATE
	}{
		{"unknown mode", []*protobuf.ACT_TASK_UPDATE{at125Update(at125TaskAct, 19210, 2, 9)}},
		{"unknown activity", []*protobuf.ACT_TASK_UPDATE{at125Update(99999999, 19210, taskProgressSet, 9)}},
		{"unknown task", []*protobuf.ACT_TASK_UPDATE{at125Update(at125TaskAct, 99999999, taskProgressSet, 9)}},
		{"task of another activity", []*protobuf.ACT_TASK_UPDATE{at125Update(at125CruiseAct, 19210, taskProgressSet, 9)}},
		{"server counted sub type", []*protobuf.ACT_TASK_UPDATE{at125Update(at125CruiseAct, at125Cruise, taskProgressSet, 60)}},
		{"overflow", []*protobuf.ACT_TASK_UPDATE{at125Update(at125TaskAct, 19210, taskProgressAppend, ^uint32(0))}},
		// one bad entry refuses the whole batch
		{"batch with a bad entry", []*protobuf.ACT_TASK_UPDATE{at125Update(at125TaskAct, 19210, taskProgressSet, 9), at125Update(at125TaskAct, 19209, 7, 1)}},
	}
	for _, c := range cases {
		send(c.updates...)
		if got := at125Progress(t, game, player.ID, at125TaskAct, 19210); got != 4 {
			t.Fatalf("%s: 19210 %d, want 4", c.name, got)
		}
		if got := at125Progress(t, game, player.ID, at125TaskAct, 19209); got != 0 {
			t.Fatalf("%s: 19209 %d, want 0", c.name, got)
		}
		if got := at125Progress(t, game, player.ID, at125CruiseAct, at125Cruise); got != 0 {
			t.Fatalf("%s: %d %d, want 0", c.name, at125Cruise, got)
		}
		if row, ok := at125Row(t, game, player.ID, at125CruiseAct, 19210); ok {
			t.Fatalf("%s: stored a row for 19210 under %d: %+v", c.name, at125CruiseAct, row)
		}
	}
}

func TestAT125ActivityTaskProgressSkipsFinishedTask(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	openTaskActivityForTest(t, at125TaskAct)
	client := &connection.Client{CommanderID: player.ID}
	send := func(updates ...*protobuf.ACT_TASK_UPDATE) {
		t.Helper()
		if err := game.handleUpdateActivityTaskProgress(client, &protobuf.CS_20209{Progressinfo: updates}); err != nil {
			t.Fatal(err)
		}
	}
	send(at125Update(at125TaskAct, 19209, taskProgressSet, 1))
	task, ok, err := game.openActivityTask(context.Background(), player.ID, at125TaskAct, 19209, time.Now())
	must(t, err)
	if !ok || task.progress != 1 {
		t.Fatalf("19209 %+v open %v", task, ok)
	}
	if _, _, err := game.commit(context.Background(), player.ID, func(tx *Tx) error {
		_, _, err := tx.finishActivityTasks(at125TaskAct, []activityTask{task})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if !at125Finished(t, game, player.ID, at125TaskAct, 19209) {
		t.Fatal("19209 not finished")
	}
	send(at125Update(at125TaskAct, 19209, taskProgressSet, 5))
	row, ok := at125Row(t, game, player.ID, at125TaskAct, 19209)
	if !ok || !row.Finished || row.Progress != 1 {
		t.Fatalf("finished 19209 after a report: %+v (stored %v)", row, ok)
	}
}

func TestAT125QuickActivityTask(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	openTaskActivityForTest(t, at125TaskAct)
	openTaskActivityForTest(t, at125CruiseAct)
	client := &connection.Client{CommanderID: player.ID}
	quick := func(act, task, cost uint32) {
		t.Helper()
		req := &protobuf.CS_20207{ActId: proto.Uint32(act), TaskId: proto.Uint32(task), ItemCost: proto.Uint32(cost)}
		if err := game.handleQuickActivityTask(client, req); err != nil {
			t.Fatal(err)
		}
	}
	state := func(name string, finished bool, tickets, resource uint32) {
		t.Helper()
		if got := at125Finished(t, game, player.ID, at125CruiseAct, at125Cruise); got != finished {
			t.Fatalf("%s: %d finished %v, want %v", name, at125Cruise, got, finished)
		}
		if got := mgItem(t, game, player.ID, itemQuickTaskPass); got != tickets {
			t.Fatalf("%s: %d tickets %d, want %d", name, itemQuickTaskPass, got, tickets)
		}
		if got := voteResource(t, game, player.ID, 4011); got != resource {
			t.Fatalf("%s: resource 4011 %d, want %d", name, got, resource)
		}
	}
	base := voteResource(t, game, player.ID, 4011)
	quick(at125CruiseAct, at125Cruise, 1) // no ticket
	state("no ticket", false, 0, base)
	abFundItem(t, game, player.ID, itemQuickTaskPass, 2)
	quick(at125CruiseAct, at125Cruise, 2) // quick_finish is 1
	state("wrong cost", false, 2, base)
	quick(at125CruiseAct, at125Cruise, 0)
	state("zero cost", false, 2, base)
	quick(99999999, at125Cruise, 1)
	state("unknown activity", false, 2, base)
	quick(at125TaskAct, at125Cruise, 1)
	state("task of another activity", false, 2, base)
	quick(at125TaskAct, 19209, 0) // quick_finish 0: never quick finished
	quick(at125TaskAct, 19209, 1)
	if at125Finished(t, game, player.ID, at125TaskAct, 19209) {
		t.Fatal("19209 (quick_finish 0) was quick finished")
	}
	state("no quick finish", false, 2, base)

	quick(at125CruiseAct, at125Cruise, 1)
	state("quick finished", true, 1, base+60)
	// finished at its target, not at the 0 it was at
	if row, ok := at125Row(t, game, player.ID, at125CruiseAct, at125Cruise); !ok || !row.Finished || row.Progress != 60 {
		t.Fatalf("quick finished %d row %+v (stored %v)", at125Cruise, row, ok)
	}
	quick(at125CruiseAct, at125Cruise, 1) // already finished
	state("again", true, 1, base+60)
}
