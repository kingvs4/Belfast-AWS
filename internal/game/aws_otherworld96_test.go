package game

import (
	"context"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// 补丁 96: the Otherworld rerun's task page 50377: 击破魔物数量 (25186,
// sub_type 14, target the five stages of 50371) and 解锁守护神数量 (25187,
// sub_type 419, the guardians of the lottery 50374 got).

const (
	otherworldTasks        = uint32(50377)
	otherworldMonsterTask  = uint32(25186)
	otherworldGuardianTask = uint32(25187)
)

// storedActTask is the progress kept for the task, the one the events wrote,
// without the task page counting it again. Activity tasks are not accepted:
// their row is written by the first event pushing them (none yet is 0).
func storedActTask(t *testing.T, g *Game, commander, act, id uint32) (uint32, bool) {
	t.Helper()
	rows, err := g.DB.Queries.ListActivityTasks(context.Background(), commander)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ActID == act && row.TaskID == id {
			return row.Progress, true
		}
	}
	return 0, false
}

// fightKills is fight with the ships sunk listed.
func fightKills(t *testing.T, f bossSingleFixture, expedition, score uint32, kills []uint32) {
	t.Helper()
	f.begin(t, expedition)
	var stats []*protobuf.STATISTICSINFO
	for _, id := range []uint32{f.surface, f.sub} {
		stats = append(stats, &protobuf.STATISTICSINFO{ShipId: proto.Uint32(id), HpRest: proto.Uint32(9000), DamageCause: proto.Uint32(100)})
	}
	req := &protobuf.CS_40003{
		System: proto.Uint32(systemBossSingle), Data: proto.Uint32(expedition), Score: proto.Uint32(score),
		Statistics: stats, KillIdList: kills,
	}
	if err := f.g.handleFinishStage(f.client, req); err != nil {
		t.Fatal(err)
	}
}

func TestOtherworldMonstersDefeated(t *testing.T) {
	f := newBossSingleFixture(t, bossSingleRerun)
	llTaskActivity(t, otherworldTasks) // after the fixture: it publishes the tables again
	got := func(when string, want uint32) {
		t.Helper()
		if progress, ok := llTaskProgress(t, f.g, f.player.ID, otherworldTasks, otherworldMonsterTask); !ok || progress != want {
			t.Fatalf("%s: task %d progress %d (listed %v), want %d", when, otherworldMonsterTask, progress, ok, want)
		}
		if progress, ok := storedActTask(t, f.g, f.player.ID, otherworldTasks, otherworldMonsterTask); progress != want {
			t.Fatalf("%s: task %d kept progress %d (kept %v), want %d", when, otherworldMonsterTask, progress, ok, want)
		}
	}
	got("start", 0)
	// a win sinking one ship counts one
	f.fight(t, 1799001, scoreS)
	got("after a win", 1)
	// a lost battle counts nothing
	f.fight(t, 1799002, 0)
	got("after a loss", 1)
	f.fight(t, 1799002, scoreS)
	got("after a second win", 2)
	// a win sinking three counts three, not one a battle
	fightKills(t, f, 1799001, scoreS, []uint32{1, 2, 3})
	got("after three sunk", 5)
}

func TestOtherworldGuardiansGotTask(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	openForTest(t, guardianLottery)
	client := &connection.Client{CommanderID: player.ID}
	// 100 coins a draw: 135 draws below
	if err := game.DB.AddResource(ctx, db.AddResourceParams{CommanderID: player.ID, ResourceID: lotCoin, Amount: 24000}); err != nil {
		t.Fatal(err)
	}
	// got checks the kept progress (what the draws pushed), then the page's
	got := func(want uint32) {
		t.Helper()
		if progress, ok := storedActTask(t, game, player.ID, otherworldTasks, otherworldGuardianTask); progress != want {
			t.Fatalf("task %d kept progress %d (kept %v), want %d", otherworldGuardianTask, progress, ok, want)
		}
		if progress, ok := llTaskProgress(t, game, player.ID, otherworldTasks, otherworldGuardianTask); !ok || progress != want {
			t.Fatalf("task %d progress %d (listed %v), want %d", otherworldGuardianTask, progress, ok, want)
		}
	}
	// guardian 1 got before the task page opens: the task starts from it
	guardianOp(t, game, client, 1, 10, 17)
	llTaskActivity(t, otherworldTasks)
	if progress, ok := llTaskProgress(t, game, player.ID, otherworldTasks, otherworldGuardianTask); !ok || progress != 1 {
		t.Fatalf("page opened: task %d progress %d (listed %v), want 1", otherworldGuardianTask, progress, ok)
	}
	// 20 more of pool 17 get guardian 2
	guardianOp(t, game, client, 1, 10, 17)
	got(1)
	guardianOp(t, game, client, 1, 10, 17)
	got(2)
	// another pool's first guardian
	guardianOp(t, game, client, 1, 10, 18)
	got(3)
	// more draws without a guardian: the count stays (absolute, not added)
	guardianOp(t, game, client, 1, 5, 18)
	got(3)
	// pool 17 to 100 draws: 3 (70), not yet 4 (120)
	for range 7 {
		guardianOp(t, game, client, 1, 10, 17)
	}
	got(4)
	// the rest of pool 17: 4 and with it 13
	for range 2 {
		guardianOp(t, game, client, 1, 10, 17)
	}
	got(6)
}

// otherworldFirstLottery is the first run's lottery (5264), on the same
// pools 17 18 19 as 50374.
const otherworldFirstLottery = uint32(5264)

// TestOtherworldGuardiansOtherActivity: the draws kept for the first run's
// lottery, on the same pool ids, are not this lottery's (补丁 96).
func TestOtherworldGuardiansOtherActivity(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	openForTest(t, guardianLottery)
	client := &connection.Client{CommanderID: player.ID}
	if err := game.DB.AddResource(ctx, db.AddResourceParams{CommanderID: player.ID, ResourceID: lotCoin, Amount: 1000}); err != nil {
		t.Fatal(err)
	}
	// pool 17 drawn out in 5264: there, guardians 1 to 4 and 13
	if err := game.DB.AddActivityKeyValue(ctx, db.AddActivityKeyValueParams{CommanderID: player.ID, ActivityID: otherworldFirstLottery, ListKey: 17, ItemKey: 1, Value: 120}); err != nil {
		t.Fatal(err)
	}
	// and its 419 counter, as 5264's draws pushed it: not inherited
	for _, target := range []uint32{0, otherworldFirstLottery} {
		if err := game.DB.SetTaskCounter(ctx, db.SetTaskCounterParams{CommanderID: player.ID, SubType: TaskSubGuardianGot, Target: target, Value: 5}); err != nil {
			t.Fatal(err)
		}
	}
	llTaskActivity(t, otherworldTasks)
	if progress, ok := storedActTask(t, game, player.ID, otherworldTasks, otherworldGuardianTask); progress != 0 {
		t.Fatalf("page opened: task %d kept progress %d (kept %v), want 0 (5264's counter is not inherited)", otherworldGuardianTask, progress, ok)
	}
	if progress, ok := llTaskProgress(t, game, player.ID, otherworldTasks, otherworldGuardianTask); !ok || progress != 0 {
		t.Fatalf("page opened: task %d progress %d (listed %v), want 0 (5264's draws are not 50374's)", otherworldGuardianTask, progress, ok)
	}
	guardianOp(t, game, client, 1, 10, 17)
	if progress, ok := storedActTask(t, game, player.ID, otherworldTasks, otherworldGuardianTask); progress != 1 {
		t.Fatalf("after 10 draws: task %d kept progress %d (kept %v), want 1", otherworldGuardianTask, progress, ok)
	}
	if progress, ok := llTaskProgress(t, game, player.ID, otherworldTasks, otherworldGuardianTask); !ok || progress != 1 {
		t.Fatalf("after 10 draws: task %d progress %d (listed %v), want 1", otherworldGuardianTask, progress, ok)
	}
}
