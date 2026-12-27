package game

import (
	"context"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
)

// 补丁 65: the NPC collection events (type 15) lend a ship once, flagged as
// the activity's in the ship list.

var npcLoans = map[uint32]uint32{6027: 10600111, 50254: 11500051, 50501: 405061, 50832: 305171, 51012: 303211, 51022: 307141}

func TestNPCCollectionShipsAreServed(t *testing.T) {
	fullManualFixture(t)
	for act, ship := range npcLoans {
		got, ok := npcShipOf(activityConfigs[act])
		if !ok || got != ship {
			t.Errorf("activity %d: ship %d ok=%v, want %d", act, got, ok, ship)
		}
	}
}

func TestNPCCollectionLendsTheShipOnce(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	const act, template = uint32(50501), uint32(405061)
	openForTest(t, act)
	client := &connection.Client{CommanderID: player.ID}
	count := func() (n int) {
		ships, err := game.DB.ListShipsByCommander(ctx, player.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, ship := range ships {
			if ship.TemplateID == template {
				n++
			}
		}
		return n
	}
	if count() != 0 {
		t.Fatal("the ship is owned to start with")
	}
	// only cmd 1 lends it
	if err := game.handleActivityOperation(client, ops(act, 2, 0, 0)); err != nil {
		t.Fatal(err)
	}
	if count() != 0 {
		t.Fatal("cmd 2 lent the ship")
	}
	if err := game.handleActivityOperation(client, ops(act, 1, 0, 0)); err != nil {
		t.Fatal(err)
	}
	if count() != 1 {
		t.Fatalf("ships of template %d after the loan: %d", template, count())
	}
	info := activityPTInfo(t, game, player, act)
	ships, err := game.DB.ListShipsByCommander(ctx, player.ID)
	if err != nil {
		t.Fatal(err)
	}
	var lent uint32
	for _, ship := range ships {
		if ship.TemplateID == template {
			lent = ship.ID
		}
	}
	if info.GetData1() != 1 || info.GetData2() != lent {
		t.Fatalf("activity state: data1 %d data2 %d, want 1 and ship %d", info.GetData1(), info.GetData2(), lent)
	}
	// the ship list flags it as this activity's, and only it
	list, err := shipList(ctx, game.DB.Queries, player.ID, ships)
	if err != nil {
		t.Fatal(err)
	}
	for _, ship := range list.GetShiplist() {
		want := uint32(0)
		if ship.GetId() == lent {
			want = act
		}
		if ship.GetActivityNpc() != want {
			t.Errorf("ship %d: activity_npc %d, want %d", ship.GetId(), ship.GetActivityNpc(), want)
		}
	}
	// the second loan is refused
	_ = game.handleActivityOperation(client, ops(act, 1, 0, 0))
	if count() != 1 {
		t.Fatalf("a second loan: %d ships", count())
	}
}
