package game

import (
	"context"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
)

// 补丁 36 (2026-12-07): the skin discount coupons, 124 (counting, "return
// skins" login page) and 68 (the coupon): activitycoupon.go. All closed in
// activity_template: each test opens what it uses (openForTest).
//
//   5852 (124, coupon 65550) -> 5850 (68), 50031 (124, 65551) -> 50034 (68),
//   50140 (124, 65552) -> 50142 (68), 50479 (124, 65557) -> 50500 (68);
//   50267 (124, 65555) -> 50445, which this server's activity table lacks.

func couponShops(t *testing.T, id uint32) []uint32 {
	t.Helper()
	counting, ok := skinCouponCountingOf(activityConfigs[id])
	if !ok {
		t.Fatalf("%d is not a counting activity", id)
	}
	return counting.shops
}

// couponGoods are the first n skin shop goods of list that can be bought now.
func couponGoods(t *testing.T, game *Game, list []uint32, n int) []uint32 {
	t.Helper()
	var out []uint32
	for _, id := range list {
		goods := shopTemplate[id]
		if goods.Genre != genreSkinShop || !goods.Time.Open(time.Now()) || goods.ResourceNum <= 0 || goods.level > 1 {
			continue
		}
		if _, ok := shipSkins[goods.target]; !ok {
			continue
		}
		out = append(out, id)
		if len(out) == n {
			return out
		}
	}
	t.Fatalf("only %d of %d goods can be bought now", len(out), n)
	return nil
}

func couponBuy(t *testing.T, game *Game, commander, shop uint32) {
	t.Helper()
	if _, _, err := game.commit(context.Background(), commander, func(tx *Tx) error {
		_, err := tx.buyGoods(shop, 1, time.Now())
		return err
	}); err != nil {
		t.Fatalf("buying %d: %v", shop, err)
	}
}

func couponUse(game *Game, client *connection.Client, id, shop, count uint32) {
	_ = game.handleActivityOperation(client, ops(id, 1, shop, count))
}

func TestSkinCouponRows(t *testing.T) {
	fullManualFixture(t)
	for _, id := range []uint32{5850, 50034, 50142, 50269, 50270, 50500} {
		row, ok := skinCouponOf(activityConfigs[id])
		if !ok || row.DiscountPrice == 0 || len(row.ShopList) == 0 || vitemLinks[row.ItemID].VirtualType != virtualTypeSkinCoupon {
			t.Fatalf("68 %d: %+v ok=%v", id, row, ok)
		}
	}
	want := map[uint32]uint32{5852: 65550, 50031: 65551, 50140: 65552, 50267: 65555, 50479: 65557}
	for id, item := range want {
		counting, ok := skinCouponCountingOf(activityConfigs[id])
		if !ok || counting.item != item || len(counting.shops) == 0 {
			t.Fatalf("124 %d: %+v ok=%v", id, counting, ok)
		}
	}
	if _, ok := skinCouponOf(activityConfigs[5852]); ok {
		t.Fatal("a counting activity is a coupon one")
	}
}

// a skin of the list bought in the shop is one coupon to take, while the
// activity runs; another skin or a closed activity counts nothing
func TestSkinCouponPurchasesCount(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	spGive(t, game, player.ID, 200000)
	const id = 5852
	list := couponShops(t, id)
	picks := couponGoods(t, game, list, 2)

	couponBuy(t, game, player.ID, picks[0]) // closed
	if state(t, game, player.ID, id).Data1 != 0 {
		t.Fatal("a closed activity counted")
	}
	openForTest(t, id)
	couponBuy(t, game, player.ID, picks[1])
	if got := state(t, game, player.ID, id).Data1; got != 1 {
		t.Fatalf("one purchase: data1 %d", got)
	}
	// a skin that is not on 5852's list
	other := uint32(0)
	for sid, goods := range shopTemplate {
		if goods.Genre == genreSkinShop && goods.Time.Open(time.Now()) && goods.ResourceNum > 0 && goods.level <= 1 {
			if _, ok := shipSkins[goods.target]; !ok {
				continue
			}
			listed := false
			for _, s := range list {
				listed = listed || s == sid
			}
			if !listed {
				other = sid
				break
			}
		}
	}
	if other == 0 {
		t.Skip("no skin goods outside the list")
	}
	couponBuy(t, game, player.ID, other)
	if got := state(t, game, player.ID, id).Data1; got != 1 {
		t.Fatalf("a skin outside the list counted: data1 %d", got)
	}
	if info := activityPTInfo(t, game, player, id); info.GetData1() != 1 || info.GetData2() != 0 {
		t.Fatalf("SC_11200: data1 %d data2 %d", info.GetData1(), info.GetData2())
	}
}

// taking the coupons: wallet + data2, data1 back to 0; only while the coupon activity runs
func TestSkinCouponClaim(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	spGive(t, game, player.ID, 200000)
	const id, link, item = 5852, 5850, 65550
	openForTest(t, id)
	picks := couponGoods(t, game, couponShops(t, id), 2)
	couponBuy(t, game, player.ID, picks[0])
	couponBuy(t, game, player.ID, picks[1])

	spBuy(game, client, id, 1) // the coupon activity 5850 is not running
	if walletPT(t, game, player.ID, item) != 0 || state(t, game, player.ID, id).Data1 != 2 {
		t.Fatal("coupons were handed out for an activity that is over")
	}
	openForTest(t, link)
	spBuy(game, client, id, 2) // not a command of it
	if walletPT(t, game, player.ID, item) != 0 {
		t.Fatal("an unknown command took coupons")
	}
	spBuy(game, client, id, 1)
	if got := walletPT(t, game, player.ID, item); got != 2 {
		t.Fatalf("coupons taken: %d, want 2", got)
	}
	if st := state(t, game, player.ID, id); st.Data1 != 0 || st.Data2 != 2 {
		t.Fatalf("124 after claim: data1 %d data2 %d", st.Data1, st.Data2)
	}
	spBuy(game, client, id, 1) // nothing left
	if walletPT(t, game, player.ID, item) != 2 {
		t.Fatal("taken twice")
	}
	if info := activityPTInfo(t, game, player, link); info.GetData1() != 2 || info.GetData2() != 0 {
		t.Fatalf("5850 SC_11200: data1 %d data2 %d", info.GetData1(), info.GetData2())
	}
}

// a coupon whose activity this server does not have is never handed out
func TestSkinCouponWithoutItsActivityIsNotHandedOut(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	spGive(t, game, player.ID, 200000)
	const id = 50267
	openForTest(t, id)
	openForTest(t, 50269)
	// 补丁 62 (2026-12-10): any skin good of the shops, bought at a moment inside
	// its own window, so the test no longer needs a good that is on sale today
	// (the only ones, 71043/71044, ended 2026-12-09)
	var pick uint32
	var at time.Time
	for _, shop := range couponShops(t, id) {
		goods := shopTemplate[shop]
		if goods.Genre != genreSkinShop || goods.Time.Start.IsZero() || goods.ResourceNum <= 0 || goods.level > 1 {
			continue
		}
		if _, ok := shipSkins[goods.target]; !ok {
			continue
		}
		pick, at = shop, goods.Time.Start.Add(time.Hour)
		break
	}
	if pick == 0 {
		t.Fatal("no skin good with a window in the shops")
	}
	if _, _, err := game.commit(context.Background(), player.ID, func(tx *Tx) error {
		_, err := tx.buyGoods(pick, 1, at)
		return err
	}); err != nil {
		t.Fatalf("buying %d: %v", pick, err)
	}
	spBuy(game, client, id, 1)
	if walletPT(t, game, player.ID, 65555) != 0 || state(t, game, player.ID, id).Data1 != 1 {
		t.Fatal("handed out a coupon for an activity that is not in the table")
	}
}

// using a coupon: the price less the discount, the skin, data2 + 1; never without one
func TestSkinCouponUse(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	spGive(t, game, player.ID, 200000)
	const id, item = 5850, 65550
	openForTest(t, id)
	row := skinCouponOf2(t, id)
	picks := couponGoods(t, game, row.ShopList, 3)
	goods := shopTemplate[picks[0]]
	price := uint32(goods.ResourceNum)

	before := spGems(t, game, player.ID)
	couponUse(game, client, id, picks[0], 1) // no coupon
	if spGems(t, game, player.ID) != before || len(spOwned(t, game, player.ID)) != 0 {
		t.Fatal("a skin was bought with no coupon")
	}
	if _, _, err := game.commit(context.Background(), player.ID, func(tx *Tx) error { return tx.AddVirtualItem(item, 2) }); err != nil {
		t.Fatal(err)
	}
	if info := activityPTInfo(t, game, player, id); info.GetData1() != 2 {
		t.Fatalf("coupons shown: %d", info.GetData1())
	}
	couponUse(game, client, id, 1, 1)        // not on the list
	couponUse(game, client, id, picks[0], 2) // two at once
	couponUse(game, client, id, picks[0], 0) // none
	if spGems(t, game, player.ID) != before || len(spOwned(t, game, player.ID)) != 0 {
		t.Fatal("a refused request took something")
	}
	couponUse(game, client, id, picks[0], 1)
	if got := spGems(t, game, player.ID); got != before-(price-min(price, row.DiscountPrice)) {
		t.Fatalf("gems %d -> %d, price %d discount %d", before, got, price, row.DiscountPrice)
	}
	if _, ok := spOwned(t, game, player.ID)[goods.target]; !ok {
		t.Fatal("the skin was not given")
	}
	if st := state(t, game, player.ID, id); st.Data2 != 1 {
		t.Fatalf("data2 %d, want 1", st.Data2)
	}
	couponUse(game, client, id, picks[0], 1) // owned for good now
	if state(t, game, player.ID, id).Data2 != 1 {
		t.Fatal("bought a skin that is owned")
	}
	couponUse(game, client, id, picks[1], 1) // the second coupon
	couponUse(game, client, id, picks[2], 1) // none left
	if st := state(t, game, player.ID, id); st.Data2 != 2 || len(spOwned(t, game, player.ID)) != 2 {
		t.Fatalf("after the second coupon: data2 %d skins %d", st.Data2, len(spOwned(t, game, player.ID)))
	}
	if info := activityPTInfo(t, game, player, id); info.GetData1() != 2 || info.GetData2() != 2 {
		t.Fatalf("SC_11200: data1 %d data2 %d", info.GetData1(), info.GetData2())
	}
}

func skinCouponOf2(t *testing.T, id uint32) couponRow {
	t.Helper()
	row, ok := skinCouponOf(activityConfigs[id])
	if !ok {
		t.Fatalf("%d is not a coupon activity", id)
	}
	return row
}
