package game

import (
	"context"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
)

// 补丁 35 (2026-12-07): the skin bundles, type 131 (activityskinpack.go).
// 50242 / 50660 / 50661 are closed in activity_template: each test opens the
// one it uses (openForTest). Gift: [2, 15006, 1] (the eternal gift box).

func spGems(t *testing.T, game *Game, commander uint32) uint32 {
	t.Helper()
	rows, err := game.DB.ListResources(context.Background(), commander)
	if err != nil {
		t.Fatal(err)
	}
	total := uint32(0)
	for _, row := range rows {
		if row.ResourceID == ResourceGem || row.ResourceID == ResourceFreeGem {
			total += row.Amount
		}
	}
	return total
}

func spGive(t *testing.T, game *Game, commander, gems uint32) {
	t.Helper()
	if _, _, err := game.commit(context.Background(), commander, func(tx *Tx) error { return tx.AddResource(ResourceGem, gems) }); err != nil {
		t.Fatal(err)
	}
}

func spBuy(game *Game, client *connection.Client, id, cmd uint32) {
	_ = game.handleActivityOperation(client, ops(id, cmd, 0, 0))
}

func spOwned(t *testing.T, game *Game, commander uint32) map[uint32]int64 {
	t.Helper()
	owned, err := ownedSkins(context.Background(), game.DB.Queries, commander, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return owned
}

// the three bundles as the table has them: the skins, their prices, the gift
func TestSkinPackRows(t *testing.T) {
	fullManualFixture(t)
	want := map[uint32]struct {
		skins []uint32
		price uint32
	}{
		50242: {[]uint32{105174, 799023, 107097}, 1260 + 980 + 980},
		50660: {[]uint32{818011, 806021, 605082}, 1280 + 1050 + 980},
		50661: {[]uint32{699022, 807023, 103122}, 1180 + 980 + 1030},
	}
	for id, w := range want {
		rule, ok := skinPackOf(activityConfigs[id])
		if !ok || len(rule.skins) != 3 || rule.gift != [3]uint32{2, 15006, 1} {
			t.Fatalf("%d: %+v ok=%v", id, rule, ok)
		}
		drops, price := rule.skinPackPurchase(map[uint32]int64{})
		if price != w.price || len(drops) != 3 {
			t.Fatalf("%d: price %d drops %d, want %d / 3", id, price, len(drops), w.price)
		}
		for i, skin := range w.skins {
			if rule.skins[i] != skin {
				t.Fatalf("%d: skin %d is %d", id, i, rule.skins[i])
			}
		}
	}
	if _, ok := skinPackOf(activityConfigs[1]); ok {
		t.Fatal("a non bundle activity matched")
	}
}

// the whole bundle: the gems go, the three skins and the gift come, once
func TestSkinPackBuyOnce(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	const id = 50242
	openForTest(t, id)
	spGive(t, game, player.ID, 5000)
	before := spGems(t, game, player.ID)

	spBuy(game, client, id, 2) // not a command of it
	if spGems(t, game, player.ID) != before || state(t, game, player.ID, id).Data1 != 0 {
		t.Fatal("an unknown command took something")
	}
	spBuy(game, client, id, 1)
	if got := spGems(t, game, player.ID); got != before-3220 {
		t.Fatalf("gems %d -> %d, want -3220", before, got)
	}
	owned := spOwned(t, game, player.ID)
	for _, skin := range []uint32{105174, 799023, 107097} {
		if end, ok := owned[skin]; !ok || end != 0 {
			t.Fatalf("skin %d: %v %v", skin, end, ok)
		}
	}
	if got := msItem(t, game, player.ID, 15006); got != 1 {
		t.Fatalf("gift: 15006 x%d", got)
	}
	if state(t, game, player.ID, id).Data1 != 1 {
		t.Fatal("data1 is not 1 after buying")
	}
	if info := activityPTInfo(t, game, player, id); info.GetData1() != 1 {
		t.Fatalf("SC_11200 data1 %d", info.GetData1())
	}
	spBuy(game, client, id, 1) // once
	if spGems(t, game, player.ID) != before-3220 || msItem(t, game, player.ID, 15006) != 1 {
		t.Fatal("bought twice")
	}
}

// the price is the skins not owned for good; a skin owned for a time is paid and kept for good
func TestSkinPackPriceOfWhatIsNotOwned(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	ctx := context.Background()
	const id = 50660
	openForTest(t, id)
	spGive(t, game, player.ID, 5000)
	if _, _, err := game.commit(ctx, player.ID, func(tx *Tx) error {
		if err := tx.AddSkin(818011); err != nil { // for good: not paid
			return err
		}
		return tx.AddTimedSkin(806021, 3600, time.Now()) // for a time: paid
	}); err != nil {
		t.Fatal(err)
	}
	before := spGems(t, game, player.ID)
	spBuy(game, client, id, 1)
	if got := spGems(t, game, player.ID); got != before-(1050+980) {
		t.Fatalf("gems %d -> %d, want -%d", before, got, 1050+980)
	}
	owned := spOwned(t, game, player.ID)
	if end, ok := owned[806021]; !ok || end != 0 {
		t.Fatalf("the timed skin: %v %v, want for good", end, ok)
	}
	if end, ok := owned[605082]; !ok || end != 0 {
		t.Fatal("the third skin was not given")
	}
}

// all three owned: nothing to pay, the gift still comes (the client shows "get")
func TestSkinPackAllOwnedIsFree(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	const id = 50661
	openForTest(t, id)
	if _, _, err := game.commit(context.Background(), player.ID, func(tx *Tx) error {
		for _, skin := range []uint32{699022, 807023, 103122} {
			if err := tx.AddSkin(skin); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	before := spGems(t, game, player.ID)
	spBuy(game, client, id, 1)
	if spGems(t, game, player.ID) != before || msItem(t, game, player.ID, 15006) != 1 || state(t, game, player.ID, id).Data1 != 1 {
		t.Fatalf("free bundle: gems %d -> %d, gift %d, data1 %d", before, spGems(t, game, player.ID),
			msItem(t, game, player.ID, 15006), state(t, game, player.ID, id).Data1)
	}
}

// not enough gems, or the activity not running: nothing is taken or given
func TestSkinPackRefusals(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	const id = 50242
	spGive(t, game, player.ID, 3219) // one gem short of 3220
	spBuy(game, client, id, 1)       // closed
	if state(t, game, player.ID, id).Data1 != 0 || len(spOwned(t, game, player.ID)) != 0 {
		t.Fatal("a closed bundle sold")
	}
	openForTest(t, id)
	before := spGems(t, game, player.ID)
	spBuy(game, client, id, 1)
	if spGems(t, game, player.ID) != before || len(spOwned(t, game, player.ID)) != 0 ||
		msItem(t, game, player.ID, 15006) != 0 || state(t, game, player.ID, id).Data1 != 0 {
		t.Fatal("a bundle that could not be paid took or gave something")
	}
	spGive(t, game, player.ID, 1) // now enough
	spBuy(game, client, id, 1)
	if state(t, game, player.ID, id).Data1 != 1 || spGems(t, game, player.ID) != before+1-3220 {
		t.Fatalf("with 3220 gems: data1 %d gems %d", state(t, game, player.ID, id).Data1, spGems(t, game, player.ID))
	}
}
