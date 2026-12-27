package game

import (
	"context"
	"slices"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
)

// 补丁 60 (2026-12-09): ACTIVITY_TYPE_PUZZLE_CONNECT (1001), activity 5691
// (the ToLove orders). Seven orders, each: pay 200 energy crumbs (cmd 1),
// solve the jigsaw (cmd 2), draw the circuit (cmd 3, the reward).

const (
	pcActivity = uint32(5691)
	pcCrumb    = uint32(441) // the energy crumbs: player_resource 441 (item 65048 is its icon)
)

func pcOp(t *testing.T, game *Game, client *connection.Client, cmd, order uint32) {
	t.Helper()
	if err := game.handleActivityOperation(client, ops(pcActivity, cmd, order, 0)); err != nil {
		t.Fatal(err)
	}
}

func pcEquipment(t *testing.T, game *Game, commander, equip uint32) uint32 {
	t.Helper()
	rows, err := game.DB.Queries.ListEquipments(context.Background(), commander)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.EquipID == equip {
			return row.Count
		}
	}
	return 0
}

func TestPuzzleConnectIsServed(t *testing.T) {
	fullManualFixture(t)
	if !puzzleConnectOn {
		t.Fatal("the connect puzzle data is not loaded")
	}
	orders := puzzleConnectOrders(activityConfigs[pcActivity])
	if !slices.Equal(orders, []uint32{1, 2, 3, 4, 5, 6, 7}) {
		t.Fatalf("orders %v", orders)
	}
	for _, id := range orders {
		row := puzzleConnectRows[id]
		if row.Need[0] != 1 || row.Need[1] != 441 || row.Need[2] != 200 || row.Reward[0] != 3 {
			t.Errorf("order %d: %+v", id, row)
		}
	}
}

func TestPuzzleConnectOrderRunsPayThenSolveThenReward(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	openForTest(t, pcActivity)
	client := &connection.Client{CommanderID: player.ID}
	if err := game.DB.AddResource(ctx, db.AddResourceParams{CommanderID: player.ID, ResourceID: pcCrumb, Amount: 450}); err != nil {
		t.Fatal(err)
	}
	// solving or drawing before paying is refused, so is the second order before the first is done
	pcOp(t, game, client, 2, 1)
	pcOp(t, game, client, 3, 1)
	pcOp(t, game, client, 1, 2)
	if info := activityPTInfo(t, game, player, pcActivity); len(info.GetData1List()) != 0 || len(info.GetData2List()) != 0 || len(info.GetData3List()) != 0 {
		t.Fatalf("an early step went through: %v %v %v", info.GetData1List(), info.GetData2List(), info.GetData3List())
	}
	if got := resourceAmount(t, game, player.ID, pcCrumb); got != 450 {
		t.Fatalf("crumbs after the refused steps: %d", got)
	}
	// order 1: pay 200
	pcOp(t, game, client, 1, 1)
	info := activityPTInfo(t, game, player, pcActivity)
	if !slices.Equal(info.GetData1List(), []uint32{1}) || resourceAmount(t, game, player.ID, pcCrumb) != 250 {
		t.Fatalf("after paying: data1 %v, crumbs %d", info.GetData1List(), resourceAmount(t, game, player.ID, pcCrumb))
	}
	pcOp(t, game, client, 1, 1) // paying twice
	pcOp(t, game, client, 3, 1) // drawing before solving
	if got := resourceAmount(t, game, player.ID, pcCrumb); got != 250 {
		t.Fatalf("paid twice: %d crumbs", got)
	}
	// solve, then draw: the reward (equipment 150440)
	pcOp(t, game, client, 2, 1)
	if pcEquipment(t, game, player.ID, 150440) != 0 {
		t.Fatal("the reward came before the circuit")
	}
	pcOp(t, game, client, 3, 1)
	info = activityPTInfo(t, game, player, pcActivity)
	if !slices.Equal(info.GetData2List(), []uint32{1}) || !slices.Equal(info.GetData3List(), []uint32{1}) || info.StrData1 != nil {
		t.Fatalf("after order 1: data2 %v data3 %v str %v", info.GetData2List(), info.GetData3List(), info.StrData1)
	}
	if got := pcEquipment(t, game, player.ID, 150440); got != 1 {
		t.Fatalf("reward 150440: %d", got)
	}
	pcOp(t, game, client, 3, 1) // the reward is once
	if got := pcEquipment(t, game, player.ID, 150440); got != 1 {
		t.Fatalf("reward given twice: %d", got)
	}
	// order 2 is open now: 250 crumbs pay it, order 3 is not
	pcOp(t, game, client, 1, 3)
	pcOp(t, game, client, 1, 2)
	info = activityPTInfo(t, game, player, pcActivity)
	if !slices.Equal(info.GetData1List(), []uint32{1, 2}) || resourceAmount(t, game, player.ID, pcCrumb) != 50 {
		t.Fatalf("order 2: data1 %v, crumbs %d", info.GetData1List(), resourceAmount(t, game, player.ID, pcCrumb))
	}
	// too few crumbs for the next one once order 2 is done
	pcOp(t, game, client, 2, 2)
	pcOp(t, game, client, 3, 2)
	pcOp(t, game, client, 1, 3)
	if info := activityPTInfo(t, game, player, pcActivity); slices.Contains(info.GetData1List(), 3) || resourceAmount(t, game, player.ID, pcCrumb) != 50 {
		t.Fatalf("order 3 was paid with 50 crumbs: %v", info.GetData1List())
	}
	if got := pcEquipment(t, game, player.ID, 150460); got != 1 {
		t.Fatalf("reward 150460: %d", got)
	}
}
