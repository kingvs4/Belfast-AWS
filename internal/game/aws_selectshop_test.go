package game

import (
	"context"
	"slices"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
)

// 18 (夜班修复窗口 2026-12-07): the meta shop (ACTIVITY_TYPE_SHOP_SELECTABLE,
// 119, activity 7104): goods of activity_shop_template paid with item 21000.
// 12011 is the one goods where a ship is chosen (commodity_id_list); not served.

func abFundItem(t *testing.T, game *Game, commander, item, count uint32) {
	t.Helper()
	if _, _, err := game.commit(context.Background(), commander, func(tx *Tx) error { return tx.AddItem(item, count) }); err != nil {
		t.Fatal(err)
	}
}

func TestSelectableShopBuysPlainGoods(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	id := uint32(7104)
	config := openForTest(t, id)
	if config.Type != activityTypeShopSelectable {
		t.Fatalf("activity %d is type %d", id, config.Type)
	}
	// 12012: 1 x item 16033 for 5 x item 21000, no limit
	buy := func(goods, count uint32) { _ = game.handleActivityOperation(client, ops(id, 1, goods, count)) }
	buy(12012, 1) // no money
	if msItem(t, game, player.ID, 16033) != 0 {
		t.Fatal("bought with no 21000")
	}
	abFundItem(t, game, player.ID, 21000, 12)
	buy(12012, 2)
	if got := msItem(t, game, player.ID, 16033); got != 2 {
		t.Fatalf("16033 %d, want 2", got)
	}
	if got := msItem(t, game, player.ID, 21000); got != 2 {
		t.Fatalf("21000 left %d, want 2", got)
	}
	buy(12012, 1) // 5 needed, 2 left
	if msItem(t, game, player.ID, 16033) != 2 {
		t.Fatal("bought without enough 21000")
	}
	buy(12011, 1) // the selectable goods: the ship isn't known to the server
	buy(99999999, 1)
	buy(12012, 0)
	info := activityPTInfo(t, game, player, id)
	if !slices.Equal(info.GetData1List(), []uint32{12012}) || !slices.Equal(info.GetData2List(), []uint32{2}) {
		t.Fatalf("SC_11200 purchases: %v / %v", info.GetData1List(), info.GetData2List())
	}
}
