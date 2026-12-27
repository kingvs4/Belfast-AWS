package game

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/ggmolly/belfast/internal/db"
)

// 补丁 41 (2026-12-07): the carnival discount pack (item 81216, bought in the
// shop for 300 gems as shop good 60651): its content list names the coupon
// 65551 as a bag item ([2, 65551, 1]) though it is a virtual item of the
// wallet; the pack must give it (as type 8) rather than refuse to open.

const (
	cpPack   = 81216
	cpCoupon = 65551
	cpShop   = 60651
)

func cpWallet(t *testing.T, game *Game, commander, item uint32) uint32 {
	t.Helper()
	count, err := game.DB.GetVirtualItem(context.Background(), db.GetVirtualItemParams{CommanderID: commander, ItemID: item})
	if err != nil {
		return 0
	}
	return count
}

func TestCouponPackOpens(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	if _, ok := itemUses[cpPack]; !ok {
		t.Fatalf("item %d is not an opened item", cpPack)
	}
	ctx := context.Background()
	if _, _, err := game.commit(ctx, player.ID, func(tx *Tx) error { return tx.AddItem(cpPack, 2) }); err != nil {
		t.Fatal(err)
	}
	before15014, before15016 := msItem(t, game, player.ID, 15014), msItem(t, game, player.ID, 15016)
	if _, _, err := game.commit(ctx, player.ID, func(tx *Tx) error {
		_, err := tx.useItem(cpPack, 2, nil)
		return err
	}); err != nil {
		t.Fatalf("the pack does not open: %v", err)
	}
	if got := cpWallet(t, game, player.ID, cpCoupon); got != 2 {
		t.Fatalf("2 packs gave %d coupons, want 2", got)
	}
	if got := msItem(t, game, player.ID, 15014) - before15014; got != 30 {
		t.Fatalf("the pack's mind units: %d, want 30", got)
	}
	if got := msItem(t, game, player.ID, 15016) - before15016; got != 60 {
		t.Fatalf("the pack's other item: %d, want 60", got)
	}
	if got := msItem(t, game, player.ID, cpPack); got != 0 {
		t.Fatalf("%d packs left", got)
	}
}

// the shop good that sells it is a diamond gift package of exactly this item
// (its sale window, 2025-07-17 ~ 2025-08-13, is the shop's own rule)
func TestCouponPackShopGood(t *testing.T) {
	fullManualFixture(t)
	goods, ok := shopTemplate[cpShop]
	if !ok || goods.Genre != genreGiftPackage || goods.ResourceType != 14 || goods.ResourceNum != 300 {
		t.Fatalf("shop good %d: %+v ok=%v", cpShop, goods, ok)
	}
	var effect []uint32
	if err := json.Unmarshal(goods.EffectArgs, &effect); err != nil || len(effect) != 1 || effect[0] != cpPack {
		t.Fatalf("shop good %d gives %s, want the pack %d (%v)", cpShop, goods.EffectArgs, cpPack, err)
	}
	// the coupon it holds links to the carnival page's coupon activity
	link := vitemLinks[cpCoupon]
	if link.VirtualType != virtualTypeSkinCoupon {
		t.Fatalf("coupon %d is virtual type %d", cpCoupon, link.VirtualType)
	}
}
