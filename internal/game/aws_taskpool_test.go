package game

import (
	"context"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 19 (夜班修复窗口 2026-12-07): task pools (type 86), 4919: config_id 1,
// tasks 18963 18964 18965 (type 14, sub_type 1011), award [2,30314,1] each.

const tpActivity = 4919

var tpTasks = []uint32{18963, 18964, 18965}

func tpSync(t *testing.T, game *Game, commander uint32) {
	t.Helper()
	if err := game.DB.InTx(context.Background(), func(q *db.Queries) error {
		_, err := syncTaskPoolTasks(context.Background(), q, commander, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func tpList(t *testing.T, game *Game, commander uint32) map[uint32]uint32 {
	t.Helper()
	list, err := taskList(context.Background(), game.DB.Queries, commander)
	if err != nil {
		t.Fatal(err)
	}
	out := map[uint32]uint32{}
	for _, info := range list.GetInfo() {
		if slices.Contains(tpTasks, info.GetId()) {
			out[info.GetId()] = info.GetSubmitTime()
		}
	}
	return out
}

func tpClaim(game *Game, client *connection.Client, id uint32) {
	_ = game.handleSubmitTask(client, &protobuf.CS_20005{Id: proto.Uint32(id)})
}

func TestTaskPoolRows(t *testing.T) {
	fullManualFixture(t)
	owners := taskPoolOwners()
	total := 0
	for id, config := range activityConfigs {
		if config.Type != activityTypeTaskPool {
			continue
		}
		total++
		for _, task := range taskPoolTasks(config) {
			cfg, ok := taskConfigs[task]
			if !ok || cfg.TargetNum != 1 || len(cfg.awards) == 0 {
				t.Errorf("activity %d task %d: %+v ok=%v", id, task, cfg, ok)
			}
			if len(owners[task]) != 1 {
				t.Errorf("task %d is listed by %d pools", task, len(owners[task]))
			}
		}
		if config.ConfigID == 0 {
			t.Errorf("activity %d unlocks no task a day", id)
		}
	}
	// The two new pools 51703 and 51704 add five and eight tasks.
	if total != 29 || len(owners) != 117 {
		t.Fatalf("%d type 86 activities with %d distinct tasks, want 29 and 117", total, len(owners))
	}
}

func TestTaskPoolUnlocksADayAndKeepsClaimed(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	id := uint32(tpActivity)

	// closed: nothing is accepted, nothing claimable
	tpSync(t, game, player.ID)
	if got := tpList(t, game, player.ID); len(got) != 0 {
		t.Fatalf("a closed pool listed tasks: %v", got)
	}

	msStart(t, id, 0) // day 1: one task unlocked
	tpSync(t, game, player.ID)
	tpSync(t, game, player.ID) // twice: nothing new
	got := tpList(t, game, player.ID)
	if len(got) != 3 {
		t.Fatalf("tasks after the login sync: %v", got)
	}
	tpClaim(game, client, 18965)
	tpClaim(game, client, 18964) // the day's one is used
	list := tpList(t, game, player.ID)
	if list[18965] == 0 || list[18964] != 0 {
		t.Fatalf("after claiming on day 1: %v", list)
	}
	if got := msItem(t, game, player.ID, 30314); got != 1 {
		t.Fatalf("30314 %d, want 1", got)
	}
	tpClaim(game, client, 18965) // twice
	if got := msItem(t, game, player.ID, 30314); got != 1 {
		t.Fatalf("claimed a task twice: 30314 %d", got)
	}

	msStart(t, id, 1) // day 2
	tpClaim(game, client, 18963)
	tpClaim(game, client, 18964) // day 2 unlocks one more only
	if got := msItem(t, game, player.ID, 30314); got != 2 {
		t.Fatalf("day 2: 30314 %d, want 2", got)
	}
	msStart(t, id, 2) // day 3
	tpClaim(game, client, 18964)
	if got := msItem(t, game, player.ID, 30314); got != 3 {
		t.Fatalf("day 3: 30314 %d, want 3", got)
	}
	if list := tpList(t, game, player.ID); len(list) != 3 || slices.Contains([]uint32{list[18963], list[18964], list[18965]}, 0) {
		t.Fatalf("claimed tasks must stay listed with their submit_time: %v", list)
	}
}

func TestTaskPoolEndedPoolListsAndPaysNothing(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	id := uint32(tpActivity)
	msStart(t, id, 2)
	tpSync(t, game, player.ID)
	tpClaim(game, client, 18963)
	activityConfigs[id] = originalClosed(t, id)
	if got := tpList(t, game, player.ID); len(got) != 0 {
		t.Fatalf("an ended pool listed tasks: %v", got)
	}
	tpClaim(game, client, 18964)
	if got := msItem(t, game, player.ID, 30314); got != 1 {
		t.Fatalf("an ended pool paid: 30314 %d", got)
	}
}

// originalClosed returns a copy of the activity with a "stop" window.
func originalClosed(t *testing.T, id uint32) activityConfig {
	t.Helper()
	config := activityConfigs[id]
	config.Time.Always = false
	config.Time.Start, config.Time.End = time.Time{}, time.Time{}
	return config
}
