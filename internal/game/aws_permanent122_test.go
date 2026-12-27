package game

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// 补丁 122 (2026-12-12): the permanent activities through their handlers
// (permanent.go; before this no test called them): CS_11206 starts a
// mini-event or a boss rush archive, CS_11208 finishes (typ 1) or stops
// (typ 2) it. The replies stay in the client's unexported buffers; what is
// checked is what is stored, a refusal rolling everything back. Mini-events
// 6000 and 6001 (task lists, activity_group 1000; 6001's last day is tasks
// 35025 and 35026, its eliminate_task_id 35007-35026), the PT mini-event
// 6006 (type 74, seven targets) and the archives 50521 / 50522
// (activity_group 2000) are the data's.

const (
	pmMini      = 6001
	pmMiniOther = 6000
	pmPT        = 6006
	pmArchive   = 50521
	pmArchive2  = 50522
	pmLast1     = 35025
	pmLast2     = 35026
	pmEarly     = 35007 // a task of 6001's first day, in its eliminate_task_id
	pmEarly2    = 35008
	pmOtherTask = 35000 // 6000's first task
)

func pmStart(t *testing.T, g *Game, client *connection.Client, id uint32) {
	t.Helper()
	must(t, g.handlePermanentStart(client, &protobuf.CS_11206{ActivityId: proto.Uint32(id)}))
}

func pmEnd(t *testing.T, g *Game, client *connection.Client, id, typ uint32) {
	t.Helper()
	must(t, g.handlePermanentEnd(client, &protobuf.CS_11208{ActivityId: proto.Uint32(id), Typ: proto.Uint32(typ)}))
}

// pmRow is the commander's stored permanent activity, false without one.
func pmRow(t *testing.T, g *Game, commander, id uint32) (db.CommanderPermanentActivity, bool) {
	t.Helper()
	rows, err := g.DB.ListPermanentActivities(context.Background(), commander)
	must(t, err)
	for _, row := range rows {
		if row.ActivityID == id {
			return row, true
		}
	}
	return db.CommanderPermanentActivity{}, false
}

func pmState(t *testing.T, g *Game, commander, id uint32) (db.CommanderActivity, bool) {
	t.Helper()
	row, err := g.DB.GetActivity(context.Background(), db.GetActivityParams{CommanderID: commander, ActivityID: id})
	if errors.Is(err, sql.ErrNoRows) {
		return row, false
	}
	must(t, err)
	return row, true
}

func pmAddTask(t *testing.T, g *Game, commander, task uint32, claimed bool) {
	t.Helper()
	_, err := g.DB.CreateTask(context.Background(), db.CreateTaskParams{CommanderID: commander, TaskID: task, Progress: 1, AcceptTime: 1})
	must(t, err)
	if claimed {
		pmClaim(t, g, commander, task)
	}
}

func pmClaim(t *testing.T, g *Game, commander, task uint32) {
	t.Helper()
	manualSQL(t, g, "UPDATE commander_tasks SET submit_time = 1 WHERE commander_id = ? AND task_id = ?", commander, task)
}

func pmHasTask(t *testing.T, g *Game, commander, task uint32) bool {
	t.Helper()
	_, err := g.DB.GetTask(context.Background(), db.GetTaskParams{CommanderID: commander, TaskID: task})
	if errors.Is(err, sql.ErrNoRows) {
		return false
	}
	must(t, err)
	return true
}

func pmFixture(t *testing.T) (*Game, *connection.Client) {
	t.Helper()
	g, player, _ := fullManualFixture(t)
	configs := activitySnapshot().configs
	for id, want := range map[uint32][2]uint32{
		pmMini: {permanentTypeNormal, activityTypeTaskList}, pmMiniOther: {permanentTypeNormal, activityTypeTaskList},
		pmPT: {permanentTypeNormal, activityTypePTBuff},
	} {
		if config, ok := configs[id]; !ok || permanentType(id) != want[0] || config.Type != want[1] {
			t.Fatalf("activity %d: permanent type %d, config %v type %d, want %v", id, permanentType(id), ok, config.Type, want)
		}
	}
	for _, id := range []uint32{pmArchive, pmArchive2} {
		if _, ok := configs[id]; !ok || permanentType(id) != permanentTypeRemaster {
			t.Fatalf("archive %d: permanent type %d, config %v", id, permanentType(id), ok)
		}
	}
	if elim := permanentActivities[pmMini].eliminate; len(elim) != 20 || elim[0] != pmEarly || elim[19] != pmLast2 {
		t.Fatalf("activity %d eliminate_task_id %v", pmMini, elim)
	}
	if targets := eventPtConfigs[configs[pmPT].ConfigID].Target; len(targets) != 7 {
		t.Fatalf("activity %d targets %v", pmPT, targets)
	}
	return g, &connection.Client{CommanderID: player.ID}
}

func TestPermanentStartHandler(t *testing.T) {
	g, client := pmFixture(t)
	id := client.CommanderID
	running := func(step string, activity uint32, want bool) {
		t.Helper()
		if row, ok := pmRow(t, g, id, activity); ok != want || ok && (!row.Running || row.Finished) {
			t.Fatalf("%s: activity %d row %v %+v, want running %v", step, activity, ok, row, want)
		}
	}

	// not a permanent activity, an unknown one: refused, nothing stored
	pmStart(t, g, client, mgActStages)
	pmStart(t, g, client, 999999)
	if rows, err := g.DB.ListPermanentActivities(context.Background(), id); err != nil || len(rows) != 0 {
		t.Fatalf("refused starts stored: %v %v", rows, err)
	}

	// a mini-event: running, its activity state stored
	pmStart(t, g, client, pmMini)
	running("started", pmMini, true)
	if _, ok := pmState(t, g, id, pmMini); !ok {
		t.Fatal("started without an activity state")
	}
	// another mini-event while one runs: refused, rolled back
	pmStart(t, g, client, pmMiniOther)
	running("a second mini-event", pmMiniOther, false)
	if row, ok := pmState(t, g, id, pmMiniOther); ok {
		t.Fatalf("a refused start kept its activity state: %+v", row)
	}
	// the same one again: refused, still running
	pmStart(t, g, client, pmMini)
	running("started twice", pmMini, true)

	// an archive runs beside the mini-event, one archive at a time
	pmStart(t, g, client, pmArchive)
	running("an archive", pmArchive, true)
	pmStart(t, g, client, pmArchive2)
	running("a second archive", pmArchive2, false)
	// stopped, the other archive starts
	pmEnd(t, g, client, pmArchive, permanentStop)
	if row, ok := pmRow(t, g, id, pmArchive); !ok || row.Running || row.Finished {
		t.Fatalf("stopped archive: %v %+v", ok, row)
	}
	pmStart(t, g, client, pmArchive2)
	running("the second archive after the first stopped", pmArchive2, true)
	running("the mini-event beside the archives", pmMini, true)
}

func TestPermanentEndHandler(t *testing.T) {
	g, client := pmFixture(t)
	id := client.CommanderID
	row := func(activity uint32) db.CommanderPermanentActivity {
		t.Helper()
		r, _ := pmRow(t, g, id, activity)
		return r
	}

	// not running: both refused, nothing stored, its unclaimed task not
	// taken back
	pmAddTask(t, g, id, pmEarly, false)
	pmEnd(t, g, client, pmMini, permanentStop)
	pmEnd(t, g, client, pmMini, permanentFinish)
	if r, ok := pmRow(t, g, id, pmMini); ok {
		t.Fatalf("ending a mini-event never started stored %+v", r)
	}
	if !pmHasTask(t, g, id, pmEarly) {
		t.Fatalf("ending a mini-event never started took back task %d", pmEarly)
	}

	pmStart(t, g, client, pmMini)
	pmAddTask(t, g, id, pmEarly2, true)
	pmAddTask(t, g, id, pmLast1, false)
	pmAddTask(t, g, id, pmLast2, false)
	tasks := func(step string, want ...bool) {
		t.Helper()
		for i, task := range []uint32{pmEarly, pmEarly2, pmLast1, pmLast2} {
			if got := pmHasTask(t, g, id, task); got != want[i] {
				t.Fatalf("%s: task %d stored %v, want %v", step, task, got, want[i])
			}
		}
	}
	// an unknown typ: refused
	pmEnd(t, g, client, pmMini, 3)
	// the last day not claimed, half claimed: finishing refused, nothing taken
	pmEnd(t, g, client, pmMini, permanentFinish)
	pmClaim(t, g, id, pmLast1)
	pmEnd(t, g, client, pmMini, permanentFinish)
	if r := row(pmMini); !r.Running || r.Finished {
		t.Fatalf("refused finishes: %+v", r)
	}
	tasks("refused finishes", true, true, true, true)

	// the last day claimed: finished, the unclaimed task taken back
	pmClaim(t, g, id, pmLast2)
	pmEnd(t, g, client, pmMini, permanentFinish)
	if r := row(pmMini); r.Running || !r.Finished {
		t.Fatalf("finished: %+v", r)
	}
	tasks("finished", false, true, true, true)
	// finished: not again, not replayed
	pmEnd(t, g, client, pmMini, permanentFinish)
	pmStart(t, g, client, pmMini)
	if r := row(pmMini); r.Running || !r.Finished {
		t.Fatalf("a finished mini-event replayed: %+v", r)
	}

	// stopped: not finished, its unclaimed tasks taken back, startable again
	// from scratch
	pmStart(t, g, client, pmMiniOther)
	pmAddTask(t, g, id, pmOtherTask, false)
	state, _ := pmState(t, g, id, pmMiniOther)
	state.Data1List = db.IDList{1, 2, 3}
	must(t, g.DB.SaveActivity(context.Background(), db.SaveActivityParams(state)))
	pmEnd(t, g, client, pmMiniOther, permanentStop)
	if r := row(pmMiniOther); r.Running || r.Finished || pmHasTask(t, g, id, pmOtherTask) {
		t.Fatalf("stopped: %+v, task %d stored %v", r, pmOtherTask, pmHasTask(t, g, id, pmOtherTask))
	}
	pmEnd(t, g, client, pmMiniOther, permanentStop)
	if r := row(pmMiniOther); r.Running || r.Finished {
		t.Fatalf("stopped twice: %+v", r)
	}
	pmStart(t, g, client, pmMiniOther)
	if r := row(pmMiniOther); !r.Running || r.Finished {
		t.Fatalf("restarted: %+v", r)
	}
	if state, _ := pmState(t, g, id, pmMiniOther); len(state.Data1List) != 0 {
		t.Fatalf("restarted with the old state %+v", state)
	}
}

func TestPermanentFinishPTHandler(t *testing.T) {
	g, client := pmFixture(t)
	id := client.CommanderID
	targets := eventPtConfigs[activitySnapshot().configs[pmPT].ConfigID].Target
	claim := func(claimed []uint32) {
		t.Helper()
		state, ok := pmState(t, g, id, pmPT)
		if !ok {
			t.Fatal("no activity state")
		}
		state.Data1List = db.IDList(claimed)
		must(t, g.DB.SaveActivity(context.Background(), db.SaveActivityParams(state)))
	}
	finished := func(step string, want bool) {
		t.Helper()
		if r, ok := pmRow(t, g, id, pmPT); !ok || r.Finished != want || r.Running == want {
			t.Fatalf("%s: %v %+v, want finished %v", step, ok, r, want)
		}
	}

	pmStart(t, g, client, pmPT)
	// nothing claimed, all but the last, a wrong one in place of the last:
	// refused
	pmEnd(t, g, client, pmPT, permanentFinish)
	finished("nothing claimed", false)
	claim(slices.Clone(targets[:len(targets)-1]))
	pmEnd(t, g, client, pmPT, permanentFinish)
	finished("all but the last", false)
	wrong := slices.Clone(targets)
	wrong[len(wrong)-1]++
	claim(wrong)
	pmEnd(t, g, client, pmPT, permanentFinish)
	finished("a wrong last target", false)
	// all claimed, in any order: finished
	all := slices.Clone(targets)
	slices.Reverse(all)
	claim(all)
	pmEnd(t, g, client, pmPT, permanentFinish)
	finished("all claimed", true)
}
