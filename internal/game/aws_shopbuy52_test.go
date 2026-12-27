package game

import (
	"context"
	"testing"
	"time"
)

// 33 (接手窗 2026-12-07): task 29211 of activity 51405, "buy 20 of the
// appearance box 30390 at the supply shop" (task sub type 52, item 30390 =
// shop_template 31916, genre shopping_street).

func TestShopBuyCountsTheBoxTowardTask29211(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	// the street's stock is the captured one; 31916 isn't in it, which is why
	// the box can't be bought today (see D038). Put it in for this test.
	original := shopTemplate
	box, boxOK := original[31916]
	other, otherOK := original[31022]
	if !boxOK || !otherOK {
		t.Fatalf("expected goods 31916 and 31022 in shop_template: box=%v other=%v", boxOK, otherOK)
	}
	shopTemplate = map[uint32]shopGoods{31916: box, 31022: other}
	t.Cleanup(func() { shopTemplate = original })

	if _, _, err := game.commit(ctx, player.ID, func(tx *Tx) error { return tx.AddResource(ResourceGold, 100000) }); err != nil {
		t.Fatal(err)
	}
	if p, ok := afProgress(afInit(t, game, player.ID, 51405), 29211); !ok || p != 0 {
		t.Fatalf("29211 before: %d ok=%v", p, ok)
	}
	buy := func(id uint32) error {
		_, _, err := game.commit(ctx, player.ID, func(tx *Tx) error {
			_, err := tx.buyGoods(id, 1, time.Now())
			return err
		})
		return err
	}
	if err := buy(31916); err != nil {
		t.Fatalf("the box could not be bought: %v", err)
	}
	if p, _ := afProgress(afInit(t, game, player.ID, 51405), 29211); p != 1 {
		t.Fatalf("29211 after one box: %d, want 1", p)
	}
	// another street goods doesn't count
	if err := buy(31022); err != nil {
		t.Fatalf("31022: %v", err)
	}
	if p, _ := afProgress(afInit(t, game, player.ID, 51405), 29211); p != 1 {
		t.Fatalf("29211 after another goods: %d, want 1", p)
	}
}
