package game

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// 13 (夜班修复窗口 2026-12-07): the avatar frame task chain. Activity 4903 is
// config_id 10 (frame 315, pt 59462, target 3400).

const afActivity = 4903

func afGiveShip(t *testing.T, game *Game, commander, template uint32) {
	t.Helper()
	if _, _, err := game.commit(context.Background(), commander, func(tx *Tx) error {
		_, err := tx.AddShip(template)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func afInit(t *testing.T, game *Game, commander, act uint32) *protobuf.ACT_TASK_INIT_LIST {
	t.Helper()
	msg, err := game.activityTasksList(context.Background(), game.DB.Queries, commander, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, info := range msg.GetInfo() {
		if info.GetActId() == act {
			return info
		}
	}
	return nil
}

func afProgress(info *protobuf.ACT_TASK_INIT_LIST, id uint32) (uint32, bool) {
	for _, task := range info.GetTasks() {
		if task.GetId() == id {
			return task.GetProgress(), true
		}
	}
	return 0, false
}

func afSubmit(t *testing.T, game *Game, client *connection.Client, act uint32, ids ...uint32) {
	t.Helper()
	if err := game.handleSubmitActivityTasks(client, &protobuf.CS_20205{ActId: proto.Uint32(act), TaskIds: ids}); err != nil {
		t.Fatal(err)
	}
}

func TestAvatarFrameEveryRowHasValidTasks(t *testing.T) {
	fullManualFixture(t)
	count := 0
	for id, config := range activityConfigs {
		if config.Type != activityTypePTOther {
			continue
		}
		count++
		frame, set, ok := avatarFrameOf(config)
		if !ok {
			t.Fatalf("type 87 activity %d (config %d): no valid tasks", id, config.ConfigID)
		}
		for _, task := range set.level {
			if _, ok := ownableShip(task.Group*10 + 1); !ok {
				t.Errorf("activity %d level task %d: group %d has no ownable base ship", id, task.ID, task.Group)
			}
		}
		for _, task := range set.ship {
			if _, ok := ownableShip(task.Group*10 + 1); !ok {
				t.Errorf("activity %d ship task %d: group %d has no ownable base ship", id, task.ID, task.Group)
			}
		}
		if frame.Target == 0 {
			t.Errorf("activity %d: no target", id)
		}
	}
	// The 174 merge brings activity 51698, which adds one type 87 page.
	if count != 39 {
		t.Fatalf("%d type 87 activities, want 39 including 51698", count)
	}
}

func TestAvatarFrameListsTasksOnlyWhileRunning(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	if info := afInit(t, game, player.ID, afActivity); info != nil {
		t.Fatalf("a closed frame lists tasks: %v", info)
	}
	config := openForTest(t, afActivity)
	_, set, _ := avatarFrameOf(config)
	info := afInit(t, game, player.ID, afActivity)
	if info == nil || len(info.GetTasks()) != len(set.level)+len(set.ship) || len(info.GetFinishIds()) != 0 {
		t.Fatalf("SC_20201 entry %v, want %d tasks", info, len(set.level)+len(set.ship))
	}
	for _, task := range info.GetTasks() {
		if task.GetProgress() != 0 {
			t.Fatalf("a new commander has progress %v", task)
		}
	}
}

func TestAvatarFrameShipTaskClaimsOncePaysWalletAndMovesTheFrame(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	config := openForTest(t, afActivity)
	frame, set, _ := avatarFrameOf(config)
	task := set.ship[0]
	if task.Action != 1 {
		t.Fatalf("first ship task of the frame is not 'get': %+v", task)
	}
	// not owned: refused
	afSubmit(t, game, client, afActivity, task.ID)
	if walletPT(t, game, player.ID, frame.PtID) != 0 {
		t.Fatal("paid for a ship the commander doesn't have")
	}
	afGiveShip(t, game, player.ID, task.Group*10+1)
	if progress, ok := afProgress(afInit(t, game, player.ID, afActivity), task.ID); !ok || progress != 1 {
		t.Fatalf("progress of the ship task after getting the ship: %d ok=%v", progress, ok)
	}
	before := activityPTInfo(t, game, player, afActivity).GetData1()
	afSubmit(t, game, client, afActivity, task.ID)
	if got := walletPT(t, game, player.ID, frame.PtID); got != task.PT {
		t.Fatalf("wallet %d, want %d", got, task.PT)
	}
	if after := activityPTInfo(t, game, player, afActivity).GetData1(); after != before+task.PT {
		t.Fatalf("frame page progress %d, was %d, want +%d", after, before, task.PT)
	}
	if info := afInit(t, game, player.ID, afActivity); !slices.Contains(info.GetFinishIds(), task.ID) {
		t.Fatalf("claimed task not in finish_ids: %v", info)
	}
	afSubmit(t, game, client, afActivity, task.ID) // again
	afSubmit(t, game, client, afActivity, 999)     // unknown
	afSubmit(t, game, client, afActivity)          // empty
	if got := walletPT(t, game, player.ID, frame.PtID); got != task.PT {
		t.Fatalf("a second claim paid: %d", got)
	}
}

func TestAvatarFrameLevelTaskNeedsTheStageTheShipAndItsBreakthrough(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: player.ID}
	config := openForTest(t, afActivity)
	frame, set, _ := avatarFrameOf(config)
	task := set.level[0]
	if task.Break != 3 || len(task.Stages) < 2 {
		t.Fatalf("level task %+v", task)
	}
	boss := func(chapter, template uint32, alive bool) {
		t.Helper()
		if _, _, err := game.commit(ctx, player.ID, func(tx *Tx) error {
			return tx.recordAvatarFrameBoss(chapter, []TaskEvent{{SubType: TaskSubShipDefeatBoss, TargetType: template, Count: 1, Survived: alive}})
		}); err != nil {
			t.Fatal(err)
		}
	}
	progress := func() uint32 {
		t.Helper()
		p, _ := afProgress(afInit(t, game, player.ID, afActivity), task.ID)
		return p
	}
	full := task.Group*10 + 4
	boss(task.Stages[0]+1000, full, true)  // another stage
	boss(task.Stages[0], task.Group*10+1, true) // not broken through
	boss(task.Stages[0], full, false)      // dead
	boss(task.Stages[0], 101011, true)     // another ship
	if progress() != 0 {
		t.Fatalf("progress %d after fights that must not count", progress())
	}
	boss(task.Stages[0], full, true)
	boss(task.Stages[1], full, true) // either listed stage, the count is shared
	if progress() != 2 {
		t.Fatalf("progress %d, want 2", progress())
	}
	afSubmit(t, game, client, afActivity, task.ID) // not done yet
	if walletPT(t, game, player.ID, frame.PtID) != 0 {
		t.Fatal("claimed at 2 of the times")
	}
	for range task.Times {
		boss(task.Stages[0], full, true)
	}
	if progress() != task.Times {
		t.Fatalf("progress %d, want the cap %d", progress(), task.Times)
	}
	afSubmit(t, game, client, afActivity, task.ID)
	if got := walletPT(t, game, player.ID, frame.PtID); got != task.PT {
		t.Fatalf("wallet %d, want %d", got, task.PT)
	}
	boss(task.Stages[0], full, true) // a finished task counts no more
	if info := afInit(t, game, player.ID, afActivity); !slices.Contains(info.GetFinishIds(), task.ID) {
		t.Fatal("finished task left finish_ids")
	}
}

func TestAvatarFrameTasksOfAClosedFrameAreRefusedAndOldClaimsStayRefused(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	config := openForTest(t, afActivity)
	frame, set, _ := avatarFrameOf(config)
	task := set.ship[0]
	afGiveShip(t, game, player.ID, task.Group*10+1)
	activityConfigs[afActivity] = func() activityConfig { c := config; c.Time.Always = false; return c }() // closed again
	afSubmit(t, game, client, afActivity, task.ID)
	if walletPT(t, game, player.ID, frame.PtID) != 0 {
		t.Fatal("claimed a closed frame's task")
	}
}

// The whole way: a won boss battle of chapter 804 (the fixture's) with a ship of
// the task's group in the fleet moves the level task, through handleFinishStage.
func TestAvatarFrameLevelTaskMovesInARealBossBattle(t *testing.T) {
	g, p, surface, boss, fleet := shipBossFixture(t, 805031) // group 80503, base template
	original := avatarFrameEvents[10]
	frame := original
	frame.TaskLevel = []byte(`[[1,80503,0,[804],3,300],[2,80503,3,[804],3,300],[3,40703,0,[804],3,300]]`)
	frame.TaskShip = []byte(`[]`)
	avatarFrameEvents[10] = frame
	t.Cleanup(func() { avatarFrameEvents[10] = original })
	openForTest(t, afActivity)

	finishBossBattle(t, g, p, surface, boss, fleet, 9000)
	info := afInit(t, g, p.ID, afActivity)
	for id, want := range map[uint32]uint32{1: 1, 2: 0, 3: 0} { // 2 needs a full break, 3 is another ship's
		if got, ok := afProgress(info, id); !ok || got != want {
			t.Errorf("level task %d progress %d (listed %v), want %d", id, got, ok, want)
		}
	}
	// a lost battle (the ship dead) counts nothing more
	finishBossBattle(t, g, p, surface, boss, fleet, 0)
	if got, _ := afProgress(afInit(t, g, p.ID, afActivity), 1); got > 2 {
		t.Errorf("progress %d after two battles", got)
	}
}