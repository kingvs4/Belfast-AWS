package game

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
)

// 补丁 42 (2026-12-08): the research catch-up (type 71, 632, always open):
// activitytechcatchup.go. Seven phases of 19 tasks and a final task each.

const tcActivity = 632

func tcHas(t *testing.T, game *Game, commander, id uint32) (db.CommanderTask, bool) {
	t.Helper()
	task, err := game.DB.GetTask(context.Background(), db.GetTaskParams{CommanderID: commander, TaskID: id})
	return task, err == nil
}

// tcReceive marks the tasks as received, as a submit would
func tcReceive(t *testing.T, game *Game, commander uint32, ids []uint32) {
	t.Helper()
	for _, id := range ids {
		if _, ok := tcHas(t, game, commander, id); !ok {
			t.Fatalf("task %d was not handed out", id)
		}
		if _, err := game.DB.SubmitTask(context.Background(), db.SubmitTaskParams{SubmitTime: uint32(time.Now().Unix()), CommanderID: commander, TaskID: id}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTechCatchupPhases(t *testing.T) {
	fullManualFixture(t)
	phases, ok := techPhasesOf(activityConfigs[tcActivity])
	if !ok || len(phases) != 7 {
		t.Fatalf("%d phases ok=%v", len(phases), ok)
	}
	seen := map[uint32]bool{}
	for i, phase := range phases {
		if len(phase.tasks) != 19 || taskConfigs[phase.final].Type != taskConfigs[phase.tasks[0]].Type {
			t.Fatalf("phase %d: %d tasks, final %d", i+1, len(phase.tasks), phase.final)
		}
		for _, id := range append([]uint32{phase.final}, phase.tasks...) {
			if seen[id] {
				t.Fatalf("task %d is in two phases", id)
			}
			seen[id] = true
		}
	}
	if _, ok := techPhasesOf(activityConfigs[1]); ok {
		t.Fatal("a non catch-up activity has phases")
	}
}

// the whole flow: ready -> phase 1 -> its final task -> phase 3 (a skipped phase) -> refused picks
func TestTechCatchupFlow(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	phases, _ := techPhasesOf(activityConfigs[tcActivity])
	// run is the result the client would get: 0, or 1 for a refusal
	run := func(cmd, arg uint32) uint32 {
		t.Helper()
		err := game.techCatchupApply(client, activityConfigs[tcActivity], ops(tcActivity, cmd, arg, 0))
		if refused(err) {
			return 1
		}
		if err != nil {
			t.Fatal(err)
		}
		return 0
	}
	st := func() db.CommanderActivity { return state(t, game, player.ID, tcActivity) }

	// "ready": nothing handed out, the final task wanted too early does nothing
	if r := run(2, 0); r != 0 {
		t.Fatalf("cmd 2 at ready: result %d", r)
	}
	if _, ok := tcHas(t, game, player.ID, phases[0].final); ok {
		t.Fatal("a final task was handed out at ready")
	}
	if r := run(1, 8); r == 0 {
		t.Fatal("phase 8 does not exist")
	}
	if r := run(4, 1); r == 0 {
		t.Fatal("cmd 4 does not exist")
	}

	// first pick of phase 1: its 19 tasks, data2 stays 0 ("phase 0" page)
	if r := run(1, 1); r != 0 {
		t.Fatalf("pick phase 1: result %d", r)
	}
	if s := st(); s.Data1 != 1 || s.Data2 != 0 || len(s.Data1List) != 0 {
		t.Fatalf("after picking phase 1: %d %d %v", s.Data1, s.Data2, s.Data1List)
	}
	for _, id := range phases[0].tasks {
		if _, ok := tcHas(t, game, player.ID, id); !ok {
			t.Fatalf("task %d of phase 1 not handed out", id)
		}
	}
	if _, ok := tcHas(t, game, player.ID, phases[1].tasks[0]); ok {
		t.Fatal("a task of phase 2 was handed out")
	}
	// the start button: cmd 3
	if r := run(3, 0); r != 0 {
		t.Fatalf("cmd 3: result %d", r)
	}
	// the page leaves "phase 0": the client puts the running phase in data1_list (not the 0 of "ready")
	if s := st(); s.Data1 != 1 || s.Data2 != 1 || !slices.Equal([]uint32(s.Data1List), []uint32{1}) {
		t.Fatalf("after cmd 3: %d %d %v", s.Data1, s.Data2, s.Data1List)
	}
	if r := run(3, 0); r == 0 {
		t.Fatal("cmd 3 twice")
	}

	// phase 2 can't be picked while phase 1's final task is not received
	if r := run(1, 2); r == 0 {
		t.Fatal("phase 2 picked before phase 1 was over")
	}
	// all tasks but one received: no final task
	tcReceive(t, game, player.ID, phases[0].tasks[1:])
	run(2, 0)
	if _, ok := tcHas(t, game, player.ID, phases[0].final); ok {
		t.Fatal("final task handed out with a task missing")
	}
	tcReceive(t, game, player.ID, phases[0].tasks[:1])
	if r := run(2, 0); r != 0 {
		t.Fatalf("cmd 2: %d", r)
	}
	if _, ok := tcHas(t, game, player.ID, phases[0].final); !ok {
		t.Fatal("the final task was not handed out")
	}
	if r := run(2, 0); r != 0 { // again: the same, nothing new
		t.Fatalf("cmd 2 again: %d", r)
	}
	// the final task not received yet: still no next phase
	if r := run(1, 3); r == 0 {
		t.Fatal("phase 3 picked before phase 1's final task was received")
	}
	tcReceive(t, game, player.ID, []uint32{phases[0].final})

	// skip to phase 3 ("定向追赶"); phase 1 is left behind
	if r := run(1, 3); r != 0 {
		t.Fatalf("pick phase 3: result %d", r)
	}
	if s := st(); s.Data1 != 3 || s.Data2 != 1 || !slices.Equal([]uint32(s.Data1List), []uint32{1}) {
		t.Fatalf("after phase 3: %d %d %v", s.Data1, s.Data2, s.Data1List)
	}
	if _, ok := tcHas(t, game, player.ID, phases[2].tasks[18]); !ok {
		t.Fatal("phase 3's tasks were not handed out")
	}
	// a phase that is over or running can't be picked again
	if r := run(1, 1); r == 0 {
		t.Fatal("phase 1 picked again")
	}
	if r := run(1, 3); r == 0 {
		t.Fatal("phase 3 picked while running")
	}
	// the page of phase 1 asks for a final task (all received there): the running phase decides, nothing new
	if r := run(2, 0); r != 0 {
		t.Fatalf("cmd 2 on an old phase: %d", r)
	}
	if _, ok := tcHas(t, game, player.ID, phases[2].final); ok {
		t.Fatal("phase 3's final task handed out with its tasks open")
	}
	// SC_11200 gives it back
	if info := activityPTInfo(t, game, player, tcActivity); info.GetData1() != 3 || info.GetData2() != 1 || !slices.Equal(info.GetData1List(), []uint32{1}) {
		t.Fatalf("SC_11200: %d %d %v", info.GetData1(), info.GetData2(), info.GetData1List())
	}
}

// the tasks handed out are the ordinary ones: they count what the commander
// does and are paid by the ordinary submit
func TestTechCatchupTasksCount(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	phases, _ := techPhasesOf(activityConfigs[tcActivity])
	if err := game.techCatchupApply(client, activityConfigs[tcActivity], ops(tcActivity, 3, 0, 0)); err != nil {
		t.Fatal(err)
	}
	// 51101: "完成3次每日挑战" (sub type 186)
	const daily = 51101
	if config := taskConfigs[daily]; config.SubType != TaskSubDailyChallenge || config.TargetNum != 3 || !slices.Contains(phases[0].tasks, daily) {
		t.Fatalf("task %d is not what the test expects: %+v", daily, config)
	}
	if _, err := game.applyTaskEvents(context.Background(), game.DB.Queries, player.ID, []TaskEvent{{SubType: TaskSubDailyChallenge, Count: 3}}); err != nil {
		t.Fatal(err)
	}
	task, ok := tcHas(t, game, player.ID, daily)
	if !ok || task.Progress != 3 {
		t.Fatalf("task %d: %+v ok=%v", daily, task, ok)
	}
	// a task of a phase not picked does not count
	if _, ok := tcHas(t, game, player.ID, phases[1].tasks[0]); ok {
		t.Fatal("a task of phase 2 exists")
	}
}

// the request goes through the activity operation dispatch (CS_11202)
func TestTechCatchupIsDispatched(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	_ = game.handleActivityOperation(client, ops(tcActivity, 3, 0, 0))
	if s := state(t, game, player.ID, tcActivity); s.Data1 != 1 || s.Data2 != 1 {
		t.Fatalf("after cmd 3 through the dispatch: %d %d", s.Data1, s.Data2)
	}
	phases, _ := techPhasesOf(activityConfigs[tcActivity])
	if _, ok := tcHas(t, game, player.ID, phases[0].tasks[0]); !ok {
		t.Fatal("phase 1's tasks were not handed out through the dispatch")
	}
}
