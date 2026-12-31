package game

import (
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

func checkSpWeaponDepot(t *testing.T, g *Game, id, capacity uint32, count int) {
	t.Helper()
	msg, err := equipmentDepot(t.Context(), g.DB.Queries, id)
	must(t, err)
	if msg.GetSpweaponBagSize() != capacity || len(msg.GetSpweaponList()) != count {
		t.Fatalf("SC_14001: got %d/%d, want %d/%d", len(msg.GetSpweaponList()), msg.GetSpweaponBagSize(), count, capacity)
	}
}

func TestSpWeaponBagPurchase(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	const shop = 61018
	ctx := t.Context()
	check := func(free, paid, slots, bought uint32) {
		t.Helper()
		checkSpWeaponDepot(t, g, p.ID, slots, 0)
		purchases, err := shopPurchases(ctx, g.DB.Queries, p.ID, time.Now())
		must(t, err)
		if a, b := resourceAmount(t, g, p.ID, ResourceFreeGem), resourceAmount(t, g, p.ID, ResourceGem); a != free || b != paid || purchases[shop] != bought {
			t.Fatalf("free/paid/bought %d/%d/%d, want %d/%d/%d", a, b, purchases[shop], free, paid, bought)
		}
	}
	buy := func(success bool) {
		t.Helper()
		reply := streetBuyReply(t, g, p.ID, shop)
		if (reply.GetResult() == 0) != success || len(reply.GetDropList()) != 0 {
			t.Fatalf("purchase success=%v, got %v", success, reply)
		}
	}
	gr130Set(t, g, p.ID, ResourceFreeGem, 40)
	gr130Set(t, g, p.ID, ResourceGem, 59)
	buy(false)
	check(40, 59, 150, 0)
	gr130Set(t, g, p.ID, ResourceGem, 460)
	for _, n := range []uint32{0, 2, 1<<31 + 1} {
		_, _, err := g.commit(ctx, p.ID, func(tx *Tx) error {
			_, err := tx.buyGoods(shop, n, time.Now())
			return err
		})
		if err != errRefused {
			t.Fatalf("number %d: %v", n, err)
		}
	}
	check(40, 460, 150, 0)
	manualSQL(t, g, `CREATE TRIGGER cancel_purchase BEFORE INSERT ON commander_shop_purchases
		WHEN NEW.shop_id = 61018 BEGIN SELECT RAISE(ABORT, 'purchase interrupted'); END`)
	err := g.handleShopping(&connection.Client{CommanderID: p.ID}, &protobuf.CS_16001{Id: proto.Uint32(shop), Number: proto.Uint32(1)})
	if err == nil || !strings.Contains(err.Error(), "purchase interrupted") {
		t.Fatalf("expected late failure: %v", err)
	}
	check(40, 460, 150, 0)
	manualSQL(t, g, "DROP TRIGGER cancel_purchase")
	buy(true)
	check(0, 400, 160, 1)
	must(t, g.DB.LifeDeleteShopPurchases(ctx, db.LifeDeleteShopPurchasesParams{CommanderID: p.ID, ShopID: shop}))
	check(0, 400, 160, 0)
	other, err := g.DB.CreateCommander(ctx, db.CreateCommanderParams{AccountID: 61018, Name: "Other", StarterShip: 101171, RegisteredAt: 1})
	must(t, err)
	checkSpWeaponDepot(t, g, other.ID, 150, 0)
	manualSQL(t, g, "UPDATE commander_spweapon_bag SET extra=1841 WHERE commander_id=?", p.ID)
	buy(false)
	check(0, 400, 1991, 0)
	manualSQL(t, g, "UPDATE commander_spweapon_bag SET extra=1840 WHERE commander_id=?", p.ID)
	buy(true)
	buy(false)
	check(0, 300, 2000, 1)
	// Ordinary equipment still supports buying two lots at once.
	_, _, err = g.commit(ctx, p.ID, func(tx *Tx) error {
		_, err := tx.buyGoods(61002, 2, time.Now())
		return err
	})
	must(t, err)
	got, err := g.DB.GetCommander(ctx, p.ID)
	must(t, err)
	if got.EquipBagMax != p.EquipBagMax+40 {
		t.Fatalf("equipment capacity %d", got.EquipBagMax)
	}
	check(0, 100, 2000, 1)
}

func TestSpWeaponBagFull(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	ctx := t.Context()
	ship := addManualFixtureShip(t, g, p.ID, 30)
	row, err := g.DB.CreateSpWeapon(ctx, db.CreateSpWeaponParams{CommanderID: p.ID, TemplateID: 10000})
	must(t, err)
	must(t, g.DB.EquipSpWeapon(ctx, db.EquipSpWeaponParams{ShipID: ship.ID, SpweaponID: row.ID}))
	manualSQL(t, g, `WITH RECURSIVE slots(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM slots WHERE n<150)
		INSERT INTO spweapons (commander_id,template_id) SELECT ?,10000 FROM slots`, p.ID)
	gr130Set(t, g, p.ID, ResourceFreeGem, 100)
	gr130Set(t, g, p.ID, ResourceGold, 10000)
	for item, count := range map[uint32]uint32{15014: 15, 15017: 3} {
		must(t, g.DB.AddItem(ctx, db.AddItemParams{CommanderID: p.ID, ItemID: item, Count: count}))
	}
	client := &connection.Client{CommanderID: p.ID}
	remove := &protobuf.CS_14201{ShipId: proto.Uint32(ship.ID), SpweaponId: proto.Uint32(0)}
	craft := &protobuf.CS_14209{TemplateId: proto.Uint32(10000), ItemIdList: []uint32{15017, 15017, 15017}}
	must(t, g.handleShipSpWeapon(client, remove))
	must(t, g.handleCompositeSpWeapon(client, craft))
	checkSpWeaponDepot(t, g, p.ID, 150, 150)
	if worn, err := g.DB.GetShipSpWeapon(ctx, ship.ID); err != nil || worn != row.ID || resourceAmount(t, g, p.ID, ResourceGold) != 10000 {
		t.Fatalf("full bag: worn=%d, err=%v", worn, err)
	}
	if reply := streetBuyReply(t, g, p.ID, 61018); reply.GetResult() != 0 {
		t.Fatal(reply)
	}
	checkSpWeaponDepot(t, g, p.ID, 160, 150)
	must(t, g.handleShipSpWeapon(client, remove))
	checkSpWeaponDepot(t, g, p.ID, 160, 151)
	must(t, g.handleCompositeSpWeapon(client, craft))
	checkSpWeaponDepot(t, g, p.ID, 160, 152)
	if resourceAmount(t, g, p.ID, ResourceGold) != 0 || streetBag(t, g, p.ID)[15017] != 0 {
		t.Fatal("wrong crafting cost")
	}
}
