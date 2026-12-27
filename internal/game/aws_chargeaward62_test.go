package game

import (
	"context"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
)

// 补丁 62: the charge award (activity 9): counted as charged, one take, once.
// 补丁 76: the take gives one Saratoga 107031 (wiki 「萌新下海指南」), no gems or gold.

func TestChargeAwardCountsAsChargedAndGivesOnce(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	const saratoga = uint32(107031)
	if activityConfigs[9].Type != activityTypeChargeAward || !activityConfigs[9].Time.Always {
		t.Fatalf("activity 9: %+v", activityConfigs[9])
	}
	client := &connection.Client{CommanderID: player.ID}
	count := func() (n int) {
		ships, err := game.DB.ListShipsByCommander(ctx, player.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, ship := range ships {
			if ship.TemplateID == saratoga {
				n++
			}
		}
		return n
	}
	info := activityPTInfo(t, game, player, 9)
	if info.GetData1() != 1 || info.GetData2() != 0 {
		t.Fatalf("before the take: data1 %d data2 %d, want 1 and 0", info.GetData1(), info.GetData2())
	}
	ships := count()
	gems, gold := resourceAmount(t, game, player.ID, ResourceFreeGem), resourceAmount(t, game, player.ID, ResourceGold)
	// only cmd 1 takes
	if err := game.handleActivityOperation(client, ops(9, 2, 0, 0)); err != nil {
		t.Fatal(err)
	}
	if got := count(); got != ships {
		t.Fatalf("cmd 2 gave Saratoga: %d -> %d", ships, got)
	}
	if err := game.handleActivityOperation(client, ops(9, 1, 0, 0)); err != nil {
		t.Fatal(err)
	}
	if got := count(); got != ships+1 {
		t.Fatalf("Saratoga after the take: %d, want %d", got, ships+1)
	}
	if got := resourceAmount(t, game, player.ID, ResourceFreeGem); got != gems {
		t.Fatalf("gems after the take: %d, want %d (no gems since 补丁 76)", got, gems)
	}
	if got := resourceAmount(t, game, player.ID, ResourceGold); got != gold {
		t.Fatalf("gold after the take: %d, want %d (no gold since 补丁 76)", got, gold)
	}
	if info := activityPTInfo(t, game, player, 9); info.GetData1() != 1 || info.GetData2() != 1 {
		t.Fatalf("after the take: data1 %d data2 %d, want 1 and 1", info.GetData1(), info.GetData2())
	}
	// the second take is refused: nothing more
	_ = game.handleActivityOperation(client, ops(9, 1, 0, 0))
	if got := count(); got != ships+1 {
		t.Fatalf("a second take gave Saratoga: %d, want %d", got, ships+1)
	}
}
