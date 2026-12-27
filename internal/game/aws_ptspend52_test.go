package game

import (
	"context"
	"slices"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
)

// 补丁 52: the type 2 PT page 51062 counts the gems spent (link_act of the
// ConsumeGemSignInPage 51063). The free and the bought gems both count.

func TestPTSpendCountsGemsSpentWhileRunning(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	const id = 51062
	pt, ok := ptBuffEligible(activityConfigs[id])
	if !ok || pt.Type != ptKindSpend || pt.PT != ResourceGem || pt.Target[0] != 100 || pt.Target[1] != 300 {
		t.Fatalf("activity %d: %+v ok=%v", id, pt, ok)
	}
	if _, _, err := game.commit(context.Background(), player.ID, func(tx *Tx) error {
		if err := tx.AddResource(ResourceGem, 1000); err != nil {
			return err
		}
		if err := tx.AddResource(ResourceFreeGem, 200); err != nil {
			return err
		}
		return tx.AddResource(ResourceGold, 100000)
	}); err != nil {
		t.Fatal(err)
	}
	spend := func(f func(tx *Tx) error) {
		t.Helper()
		if _, _, err := game.commit(context.Background(), player.ID, f); err != nil {
			t.Fatal(err)
		}
	}
	claim := func(cmd, arg1 uint32) { t.Helper(); _ = game.handleActivityOperation(client, ops(id, cmd, arg1, 0)) }

	spend(func(tx *Tx) error { return tx.SpendShopResource(ResourceGem, 10) }) // closed: nothing counts
	if got := state(t, game, player.ID, id).Data1; got != 0 {
		t.Fatalf("a closed page counted %d", got)
	}
	openForTest(t, id)
	// a price in gems comes out of the free ones first: both count, once
	spend(func(tx *Tx) error { return tx.SpendShopResource(ResourceGem, 150) })
	spend(func(tx *Tx) error { return tx.SpendResource(ResourceGold, 500) }) // another resource
	spend(func(tx *Tx) error { return tx.AddResource(ResourceGem, 77) })       // a gain is not a spending
	if info := activityPTInfo(t, game, player, id); info.GetData1() != 150 {
		t.Fatalf("SC_11200 data1 %d, want 150", info.GetData1())
	}
	claim(1, 300) // not enough yet
	if len(state(t, game, player.ID, id).Data1List) != 0 {
		t.Fatal("claimed 300 at 150")
	}
	claim(1, 100)
	if got := state(t, game, player.ID, id).Data1List; !slices.Equal(got, []uint32{100}) {
		t.Fatalf("after the first claim %v", got)
	}
	claim(1, 100) // twice
	if len(state(t, game, player.ID, id).Data1List) != 1 {
		t.Fatal("claimed the same stage twice")
	}
	spend(func(tx *Tx) error { return tx.SpendShopResource(ResourceGem, 160) }) // 50 free + 110 bought
	if got := state(t, game, player.ID, id).Data1; got != 310 {
		t.Fatalf("data1 %d, want 310", got)
	}
	claim(4, 300)
	if got := state(t, game, player.ID, id).Data1List; !slices.Equal(got, []uint32{100, 300}) {
		t.Fatalf("after the batch claim %v", got)
	}
}

// a type 2 page on a resource other than the gems counts that resource alone
func TestPTSpendCountsOnlyItsOwnResource(t *testing.T) {
	if !ptSpendCounts(ResourceGem, ResourceGem) || !ptSpendCounts(ResourceGem, ResourceFreeGem) {
		t.Fatal("a gem page counts the free and the bought gems")
	}
	if ptSpendCounts(ResourceGem, ResourceGold) || ptSpendCounts(ResourceGold, ResourceGem) || !ptSpendCounts(ResourceGold, ResourceGold) {
		t.Fatal("any other page counts its own resource only")
	}
	for id, config := range activityConfigs {
		if pt, ok := ptBuffEligible(config); ok && pt.Type == ptKindSpend && id != 51062 {
			t.Logf("type 2 page %d on resource %d", id, pt.PT)
		}
	}
}