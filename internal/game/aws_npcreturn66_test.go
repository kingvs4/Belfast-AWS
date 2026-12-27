package game

import (
	"context"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
)

// 补丁 66: the ships an NPC collection event lent go back when it ends.

func lentShip(t *testing.T, game *Game, commander, template uint32) (uint32, bool) {
	t.Helper()
	ships, err := game.DB.ListShipsByCommander(context.Background(), commander)
	if err != nil {
		t.Fatal(err)
	}
	for _, ship := range ships {
		if ship.TemplateID == template {
			return ship.ID, true
		}
	}
	return 0, false
}

func TestNPCCollectionShipGoesBackWhenTheEventEnds(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	const act, template = uint32(50501), uint32(405061)
	closed := activityConfigs[act]
	openForTest(t, act)
	client := &connection.Client{CommanderID: player.ID}
	if err := game.handleActivityOperation(client, ops(act, 1, 0, 0)); err != nil {
		t.Fatal(err)
	}
	ship, ok := lentShip(t, game, player.ID, template)
	if !ok {
		t.Fatal("the ship was not lent")
	}
	// while the event runs nothing goes back
	if n, err := game.expireLentShips(ctx, player.ID, time.Now()); err != nil || n != 0 {
		t.Fatalf("returned %d (%v) while the event runs", n, err)
	}
	// the event ends, but the ship is the flagship secretary: it stays
	activityConfigs[act] = closed
	if err := game.DB.SetSecretary(ctx, db.SetSecretaryParams{CommanderID: player.ID, Position: 1, ShipID: ship}); err != nil {
		t.Fatal(err)
	}
	if n, err := game.expireLentShips(ctx, player.ID, time.Now()); err != nil || n != 0 {
		t.Fatalf("returned %d (%v) a ship that is the secretary", n, err)
	}
	if _, ok := lentShip(t, game, player.ID, template); !ok {
		t.Fatal("a ship in use was taken back")
	}
	// free again: the kick command the client sends takes it back
	if err := game.DB.SetSecretary(ctx, db.SetSecretaryParams{CommanderID: player.ID, Position: 1, ShipID: 0}); err != nil {
		t.Fatal(err)
	}
	detail, err := game.gmRun(client, "kick", nil)
	if err != nil {
		t.Fatal(err)
	}
	if detail != "1 lent ships returned" {
		t.Fatalf("kick: %q", detail)
	}
	if _, ok := lentShip(t, game, player.ID, template); ok {
		t.Fatal("the ship is still there after the kick")
	}
	// nothing is left to take back, and the event doesn't lend it a second time
	if n, err := game.expireLentShips(ctx, player.ID, time.Now()); err != nil || n != 0 {
		t.Fatalf("returned %d (%v) twice", n, err)
	}
	openForTest(t, act)
	_ = game.handleActivityOperation(client, ops(act, 1, 0, 0))
	if _, ok := lentShip(t, game, player.ID, template); ok {
		t.Fatal("the event lent the ship a second time")
	}
	if info := activityPTInfo(t, game, player, act); info.GetData1() != 1 || info.GetData2() != 0 {
		t.Fatalf("after the return: data1 %d data2 %d, want 1 and 0", info.GetData1(), info.GetData2())
	}
}
