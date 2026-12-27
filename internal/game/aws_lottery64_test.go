package game

import (
	"context"
	"slices"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
)

// 补丁 64: the Otherworld lottery (type 22, 5264 / 50374): three pools of 120
// slips, 100 coins (player_resource 625) a draw, no replacement.

const (
	lotActivity = uint32(5264)
	lotCoin     = uint32(625)
)

func lotOp(t *testing.T, game *Game, client *connection.Client, cmd, arg1, arg2 uint32) {
	t.Helper()
	if err := game.handleActivityOperation(client, ops(lotActivity, cmd, arg1, arg2)); err != nil {
		t.Fatal(err)
	}
}

func lotItems(t *testing.T, game *Game, commander uint32) map[uint32]uint32 {
	t.Helper()
	rows, err := game.DB.Queries.ListItems(context.Background(), commander)
	if err != nil {
		t.Fatal(err)
	}
	got := map[uint32]uint32{}
	for _, row := range rows {
		got[row.ItemID] = row.Count
	}
	return got
}

func TestLotteryIsServed(t *testing.T) {
	fullManualFixture(t)
	if !lotteryOn {
		t.Fatal("the lottery data is not loaded")
	}
	for _, id := range []uint32{5264, 50374} {
		pools := lotteryPoolsOf(activityConfigs[id])
		if !slices.Equal(pools, []uint32{17, 18, 19}) {
			t.Fatalf("activity %d pools %v", id, pools)
		}
		for _, pool := range pools {
			row := lotteryPools[pool]
			var slips uint32
			for _, entry := range row.ItemList {
				slips += entry[1]
			}
			if row.ResourceCategory != 1 || row.ResourceType != lotCoin || row.ResourceNum != 100 || slips != 120 {
				t.Errorf("pool %d: %+v, %d slips", pool, row, slips)
			}
		}
	}
}

func TestLotteryDrawsTheWholePoolOnce(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	openForTest(t, lotActivity)
	client := &connection.Client{CommanderID: player.ID}
	if err := game.DB.AddResource(ctx, db.AddResourceParams{CommanderID: player.ID, ResourceID: lotCoin, Amount: 12100}); err != nil {
		t.Fatal(err)
	}
	// the page starts on the first pool, with a list per pool
	info := activityPTInfo(t, game, player, lotActivity)
	if info.GetData1() != 17 || len(info.GetDate1KeyValueList()) != 3 {
		t.Fatalf("start: data1 %d, %d lists", info.GetData1(), len(info.GetDate1KeyValueList()))
	}
	// refused: no such pool, a pool of another activity, nothing, more than the pool has
	lotOp(t, game, client, 1, 1, 99)
	lotOp(t, game, client, 1, 0, 17)
	lotOp(t, game, client, 1, 121, 17)
	lotOp(t, game, client, 2, 99, 0)
	if got := resourceAmount(t, game, player.ID, lotCoin); got != 12100 {
		t.Fatalf("coins after the refused draws: %d", got)
	}
	if got := activityPTInfo(t, game, player, lotActivity).GetData1(); got != 17 {
		t.Fatalf("a bad pool switched the page to %d", got)
	}
	// 12 draws of ten empty the pool
	items := lotItems(t, game, player.ID)
	for i := 0; i < 12; i++ {
		lotOp(t, game, client, 1, 10, 17)
	}
	if got := resourceAmount(t, game, player.ID, lotCoin); got != 100 {
		t.Fatalf("coins after 120 draws: %d, want 100", got)
	}
	// each slip once: the drawn counts are the pool's, the prizes the pool's
	want := map[uint32]uint32{}
	for _, entry := range lotteryPools[17].ItemList {
		item := lotteryItems[entry[0]]
		if item.ResourceCategory == dropTypeItem {
			want[item.CommodityID] += entry[1] * item.Num
		}
	}
	var seen int
	for _, list := range activityPTInfo(t, game, player, lotActivity).GetDate1KeyValueList() {
		if list.GetKey() != 17 {
			continue
		}
		for _, kv := range list.GetValueList() {
			seen++
			var slips uint32
			for _, entry := range lotteryPools[17].ItemList {
				if entry[0] == kv.GetKey() {
					slips = entry[1]
				}
			}
			if kv.GetValue() != slips {
				t.Errorf("row %d drawn %d times, the pool has %d slips", kv.GetKey(), kv.GetValue(), slips)
			}
		}
	}
	if seen != len(lotteryPools[17].ItemList) {
		t.Fatalf("%d rows drawn, the pool has %d", seen, len(lotteryPools[17].ItemList))
	}
	got := lotItems(t, game, player.ID)
	for item, count := range want {
		if got[item]-items[item] != count {
			t.Errorf("item %d: got %d, want %d", item, got[item]-items[item], count)
		}
	}
	// the pool is empty: one more is refused and costs nothing
	lotOp(t, game, client, 1, 1, 17)
	if got := resourceAmount(t, game, player.ID, lotCoin); got != 100 {
		t.Fatalf("a draw from an empty pool cost coins: %d", got)
	}
	// another pool is still full; the page can be switched to it
	lotOp(t, game, client, 2, 18, 0)
	if got := activityPTInfo(t, game, player, lotActivity).GetData1(); got != 18 {
		t.Fatalf("after switching: data1 %d", got)
	}
	lotOp(t, game, client, 1, 1, 18)
	if got := resourceAmount(t, game, player.ID, lotCoin); got != 0 {
		t.Fatalf("one draw of pool 18: %d coins left, want 0", got)
	}
	lotOp(t, game, client, 1, 1, 18) // no coins left
	for _, list := range activityPTInfo(t, game, player, lotActivity).GetDate1KeyValueList() {
		if list.GetKey() == 18 {
			var n uint32
			for _, kv := range list.GetValueList() {
				n += kv.GetValue()
			}
			if n != 1 {
				t.Fatalf("pool 18 drawn %d times, want 1", n)
			}
		}
	}
}

// 补丁 71: a boss of an ordinary chapter pays no coins, the lottery running or
// not (the wiki: the coins are the 魔王城's and the tasks')
func TestLotteryNoCoinsFromABossWin(t *testing.T) {
	g, p, surface, boss, fleet := shipBossFixture(t, 805031)
	finishBossBattle(t, g, p, surface, boss, fleet, 100)
	openForTest(t, lotActivity)
	finishBossBattle(t, g, p, surface, boss, fleet, 100)
	if got := resourceAmount(t, g, p.ID, lotCoin); got != 0 {
		t.Fatalf("coins after boss wins: %d, want 0", got)
	}
}
