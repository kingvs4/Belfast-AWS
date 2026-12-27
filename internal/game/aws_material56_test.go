package game

import (
	"context"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 56 (2026-12-09): the material tasks (sub_type 1006, activitymaterial.go).

func atelierCount(t *testing.T, g *Game, commander, item uint32) uint32 {
	t.Helper()
	rows, err := g.DB.ListAtelierItems(context.Background(), commander)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ItemID == item {
			return row.Count
		}
	}
	return 0
}

// every 1006 task names a place its item can be kept in
func TestMaterialTasksAreWhole(t *testing.T) {
	fullManualFixture(t)
	n := 0
	for id, config := range taskConfigs {
		if config.SubType != taskSubVirtualItem {
			continue
		}
		n++
		kind, item, count, ok := materialTask(config)
		if !ok || item == 0 || count == 0 {
			t.Errorf("task %d: not read (%+v)", id, config)
			continue
		}
		if _, bag := activityItemDrop(kind); kind != dropTypeRyza && !bag {
			t.Errorf("task %d: drop type %d is kept nowhere", id, kind)
		}
	}
	if n < 28 {
		t.Fatalf("%d material tasks, want at least the 28 of 50044, 50057, 5534, 50442", n)
	}
}

func TestMaterialTaskShowsWhatIsHeldAndTakesItOnClaim(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	llTaskActivity(t, 50044)
	client := &connection.Client{CommanderID: player.ID}
	const one, three = 24178, 24177 // item 11 x1 -> material 58; item 7 x3 -> material 56
	if _, _, _, ok := materialTask(taskConfigs[one]); !ok {
		t.Fatal("24178 is not a material task")
	}
	progress := func(id uint32) uint32 {
		got, listed := llTaskProgress(t, game, player.ID, 50044, id)
		if !listed {
			t.Fatalf("task %d is not listed", id)
		}
		return got
	}
	if progress(one) != 0 || progress(three) != 0 {
		t.Fatalf("progress with nothing held: %d / %d", progress(one), progress(three))
	}
	give := func(item, n uint32) {
		t.Helper()
		if _, _, err := game.commit(context.Background(), player.ID, func(tx *Tx) error {
			return tx.grantDrops([]*protobuf.DROPINFO{dropInfo(dropTypeRyza, item, n)})
		}); err != nil {
			t.Fatal(err)
		}
	}
	give(11, 3)
	give(7, 2)
	if progress(one) != 3 || progress(three) != 2 {
		t.Fatalf("progress %d / %d, want what is held (3 / 2)", progress(one), progress(three))
	}
	claim := func(id uint32) {
		t.Helper()
		if err := game.handleSubmitActivityTasks(client, &protobuf.CS_20205{ActId: proto.Uint32(50044), TaskIds: []uint32{id}}); err != nil {
			t.Fatal(err)
		}
	}
	claim(three) // 2 of 3: refused, nothing taken
	if atelierCount(t, game, player.ID, 7) != 2 || atelierCount(t, game, player.ID, 56) != 0 {
		t.Fatalf("a refused claim changed the bag: item 7 %d, material 56 %d", atelierCount(t, game, player.ID, 7), atelierCount(t, game, player.ID, 56))
	}
	claim(one) // 3 held, asks 1: takes 1, pays material 58
	if got := atelierCount(t, game, player.ID, 11); got != 2 {
		t.Fatalf("item 11: %d left, want 2", got)
	}
	if got := atelierCount(t, game, player.ID, 58); got != 1 {
		t.Fatalf("reward material 58: %d, want 1", got)
	}
	claim(one) // once
	if got := atelierCount(t, game, player.ID, 11); got != 2 {
		t.Fatalf("a second claim took more: item 11 %d", got)
	}
	give(7, 1) // now 3: claimable
	claim(three)
	if got := atelierCount(t, game, player.ID, 7); got != 0 {
		t.Fatalf("item 7: %d left, want 0", got)
	}
	if got := atelierCount(t, game, player.ID, 56); got != 1 {
		t.Fatalf("reward material 56: %d, want 1", got)
	}
}
