package game

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// Patch 131: the Arcade's Prize Shop (minigameshop.go) from its requests:
// CS_26150 the shop, CS_26154 its refresh, CS_26152 a purchase; and the
// owned check the patch adds (MiniGameGoods:CanPurchase, Drop:getOwnedLimit:
// a skin, an icon or chat frame 1, furniture its count). The data
// (gameroom_shop_template): 41 goods, all goods_type 1 and month_re 0;
// goods 1 skin 201221 at 7500 tickets, limit 1; goods 41 icon frame 601 at
// 7500, limit 1; goods 31 furniture 169 (count 1) at 7500, limit 1; goods 3
// item 30302 at 1200, limit 10; goods 4 item 30304 at 1200, limit 10. Replies
// can't be read (the Client's buffer is private): the tests look at the
// tickets, items, skins, frames, furniture and purchases in the database.

const (
	mgs131Skin  = 1  // 美味的祭典？ skin 201221
	mgs131Frame = 41 // 冰淇淋纪念 icon frame 601
	mgs131Furn  = 31 // 梦想具现化装置 furniture 169
	mgs131Box   = 3  // 外观装备箱 item 30302
	mgs131Box2  = 4  // 外观装备箱(春节) item 30304
)

func mgs131Buy(g *Game, c *connection.Client, goods uint32, picks ...uint32) error {
	req := &protobuf.CS_26152{Goodsid: proto.Uint32(goods)}
	for i := 0; i+1 < len(picks); i += 2 {
		req.Selected = append(req.Selected, &protobuf.SELECT_INFO{Id: proto.Uint32(picks[i]), Num: proto.Uint32(picks[i+1])})
	}
	return g.handleMiniGameShopBuy(c, req)
}

func mgs131Items(t *testing.T, g *Game, commander, item uint32) uint32 {
	t.Helper()
	rows, err := g.DB.ListItems(context.Background(), commander)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ItemID == item {
			return row.Count
		}
	}
	return 0
}

func mgs131Furniture(t *testing.T, g *Game, commander, furniture uint32) uint32 {
	t.Helper()
	rows, err := g.DB.ListFurniture(context.Background(), commander)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.FurnitureID == furniture {
			return row.Count
		}
	}
	return 0
}

// mgs131Skin is the skin's end_time and whether the commander has it now.
func mgs131SkinOf(t *testing.T, g *Game, commander, skin uint32) (int64, bool) {
	t.Helper()
	rows, err := g.DB.ListSkins(context.Background(), db.ListSkinsParams{CommanderID: commander, Now: time.Now().Unix()})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.SkinID == skin {
			return row.EndTime, true
		}
	}
	return 0, false
}

func mgs131HasFrame(t *testing.T, g *Game, commander, kind, frame uint32) bool {
	t.Helper()
	has, err := g.DB.HasAttireFrame(context.Background(), db.HasAttireFrameParams{CommanderID: commander, DropType: kind, FrameID: frame})
	if err != nil {
		t.Fatal(err)
	}
	return has
}

// mgs131Bought is this month's purchases of the goods.
func mgs131Bought(t *testing.T, g *Game, commander, goods uint32) uint32 {
	t.Helper()
	rows, err := g.DB.ListMiniGameShopPurchases(context.Background(), commander)
	if err != nil {
		t.Fatal(err)
	}
	month := startOfMonth(time.Now()).Unix()
	total := uint32(0)
	for _, row := range rows {
		if row.GoodsID == goods && row.MonthStart == month {
			total += row.Count
		}
	}
	return total
}

// mgs131Patch changes the goods' config for the test, put back after it.
func mgs131Patch(t *testing.T, goods uint32, change func(*miniGameGoodsConfig)) {
	t.Helper()
	old, ok := miniGameGoods[goods]
	if !ok {
		t.Fatalf("no goods %d", goods)
	}
	next := old
	next.Goods = slices.Clone(old.Goods)
	change(&next)
	miniGameGoods[goods] = next
	t.Cleanup(func() { miniGameGoods[goods] = old })
}

func TestMGS131Data(t *testing.T) {
	fullManualFixture(t)
	now := time.Now()
	for _, tc := range []struct {
		id, kind, drop, limit, price uint32
	}{
		{mgs131Skin, dropTypeSkin, 201221, 1, 7500},
		{mgs131Frame, dropTypeIconFrame, 601, 1, 7500},
		{mgs131Furn, dropTypeFurniture, 169, 1, 7500},
		{mgs131Box, dropTypeItem, 30302, 10, 1200},
		{mgs131Box2, dropTypeItem, 30304, 10, 1200},
	} {
		g := miniGameGoods[tc.id]
		if g.DropType != tc.kind || !slices.Equal(g.Goods, []uint32{tc.drop}) || g.PurchaseLimit != tc.limit || g.Price != tc.price ||
			g.Num != 1 || g.GoodsType != 1 || g.MonthRe != 0 || !g.Time.Open(now) {
			t.Fatalf("goods %d: %+v", tc.id, g)
		}
	}
	if len(miniGameGoods) != 41 {
		t.Fatalf("%d goods", len(miniGameGoods))
	}
	for id, g := range miniGameGoods {
		if g.GoodsType != 1 || g.MonthRe != 0 {
			t.Fatalf("goods %d: goods_type %d month_re %d", id, g.GoodsType, g.MonthRe)
		}
	}
	if _, ok := shipSkins[201221]; !ok {
		t.Fatal("no skin 201221")
	}
	if _, ok := iconFrames[601]; !ok {
		t.Fatal("no icon frame 601")
	}
	if furnitures[169].Count != 1 {
		t.Fatalf("furniture 169: %+v", furnitures[169])
	}
	// Drop:getOwnedLimit
	for _, tc := range []struct{ kind, id, want uint32 }{
		{dropTypeSkin, 201221, 1}, {dropTypeIconFrame, 601, 1}, {dropTypeChatFrame, 601, 1},
		{dropTypeFurniture, 169, 1}, {dropTypeFurniture, 4294967295, 0}, {dropTypeItem, 30302, 0},
	} {
		if got := miniGameOwnedLimit(tc.kind, tc.id); got != tc.want {
			t.Fatalf("limit %d:%d = %d, want %d", tc.kind, tc.id, got, tc.want)
		}
	}
}

func TestMGS131Box(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	id := player.ID
	c := &connection.Client{CommanderID: id}
	must(t, g.handleMiniGameShop(c, &protobuf.CS_26150{}))
	must(t, g.handleMiniGameShopFlush(c, &protobuf.CS_26154{}))

	gr130Set(t, g, id, resourceGameTicket, 100000)
	base := mgs131Items(t, g, id, 30302)
	check := func(name string, tickets, items, bought uint32) {
		t.Helper()
		if gt, gi, gb := gr130Res(t, g, id, resourceGameTicket), mgs131Items(t, g, id, 30302), mgs131Bought(t, g, id, mgs131Box); gt != tickets || gi != base+items || gb != bought {
			t.Fatalf("%s: %d tickets, %d items, %d bought (want %d, %d, %d)", name, gt, gi-base, gb, tickets, items, bought)
		}
	}
	must(t, mgs131Buy(g, c, mgs131Box, 30302, 3))
	check("3", 96400, 3, 3)
	for name, picks := range map[string][]uint32{
		"past the limit":      {30302, 8},
		"none":                {30302, 0},
		"not its goods":       {30304, 1},
		"nothing picked":      {},
		"two picks past left": {30302, 4, 30302, 4},
		"one pick past limit": {30302, 11},
	} {
		must(t, mgs131Buy(g, c, mgs131Box, picks...))
		check(name, 96400, 3, 3)
	}
	must(t, mgs131Buy(g, c, 9999, 30302, 1))
	check("unknown goods", 96400, 3, 3)
	must(t, mgs131Buy(g, c, mgs131Box, 30302, 7))
	check("up to the limit", 88000, 10, 10)
	must(t, mgs131Buy(g, c, mgs131Box, 30302, 1))
	check("after the limit", 88000, 10, 10)

	// not enough tickets: nothing changes
	gr130Set(t, g, id, resourceGameTicket, 1000)
	before := mgs131Items(t, g, id, 30304)
	if err := mgs131Buy(g, c, mgs131Box2, 30304, 1); err != nil {
		t.Logf("short of tickets: %v", err)
	}
	if gt, gi, gb := gr130Res(t, g, id, resourceGameTicket), mgs131Items(t, g, id, 30304), mgs131Bought(t, g, id, mgs131Box2); gt != 1000 || gi != before || gb != 0 {
		t.Fatalf("short of tickets: %d tickets, %d items (had %d), %d bought", gt, gi, before, gb)
	}
}

func TestMGS131OwnedSkin(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	id := player.ID
	c := &connection.Client{CommanderID: id}
	gr130Set(t, g, id, resourceGameTicket, 100000)
	now := time.Now().Unix()
	check := func(name string, tickets, bought uint32) {
		t.Helper()
		if gt, gb := gr130Res(t, g, id, resourceGameTicket), mgs131Bought(t, g, id, mgs131Skin); gt != tickets || gb != bought {
			t.Fatalf("%s: %d tickets, %d bought (want %d, %d)", name, gt, gb, tickets, bought)
		}
	}
	manualSQL(t, g, "DELETE FROM commander_skins WHERE commander_id = ? AND skin_id = ?", id, 201221)

	// owned for good (from elsewhere): refused, the tickets kept
	manualSQL(t, g, "INSERT INTO commander_skins (commander_id, skin_id, end_time) VALUES (?, ?, 0)", id, 201221)
	must(t, mgs131Buy(g, c, mgs131Skin, 201221, 1))
	check("owned for good", 100000, 0)

	// owned for a time, still running: refused too (ShipSkinProxy:hasSkin)
	manualSQL(t, g, "UPDATE commander_skins SET end_time = ? WHERE commander_id = ? AND skin_id = ?", now+3600, id, 201221)
	must(t, mgs131Buy(g, c, mgs131Skin, 201221, 1))
	check("owned for a time", 100000, 0)

	// the time ran out: bought, now for good
	manualSQL(t, g, "UPDATE commander_skins SET end_time = ? WHERE commander_id = ? AND skin_id = ?", now-3600, id, 201221)
	if _, has := mgs131SkinOf(t, g, id, 201221); has {
		t.Fatal("expired skin still listed")
	}
	must(t, mgs131Buy(g, c, mgs131Skin, 201221, 1))
	check("expired", 92500, 1)
	if end, has := mgs131SkinOf(t, g, id, 201221); !has || end != 0 {
		t.Fatalf("after buying: has %v end_time %d", has, end)
	}
}

func TestMGS131OwnedFrame(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	id := player.ID
	c := &connection.Client{CommanderID: id}
	gr130Set(t, g, id, resourceGameTicket, 100000)
	check := func(name string, tickets, bought uint32) {
		t.Helper()
		if gt, gb := gr130Res(t, g, id, resourceGameTicket), mgs131Bought(t, g, id, mgs131Frame); gt != tickets || gb != bought {
			t.Fatalf("%s: %d tickets, %d bought (want %d, %d)", name, gt, gb, tickets, bought)
		}
	}
	manualSQL(t, g, "DELETE FROM attire_frames WHERE commander_id = ? AND frame_id = ?", id, 601)

	manualSQL(t, g, "INSERT INTO attire_frames (commander_id, drop_type, frame_id) VALUES (?, ?, ?)", id, dropTypeIconFrame, 601)
	must(t, mgs131Buy(g, c, mgs131Frame, 601, 1))
	check("owned", 100000, 0)

	// a chat frame with the same id is not the icon frame
	manualSQL(t, g, "DELETE FROM attire_frames WHERE commander_id = ? AND frame_id = ?", id, 601)
	manualSQL(t, g, "INSERT INTO attire_frames (commander_id, drop_type, frame_id) VALUES (?, ?, ?)", id, dropTypeChatFrame, 601)
	if mgs131HasFrame(t, g, id, dropTypeIconFrame, 601) {
		t.Fatal("icon frame 601 owned before buying")
	}
	must(t, mgs131Buy(g, c, mgs131Frame, 601, 1))
	check("not owned", 92500, 1)
	if !mgs131HasFrame(t, g, id, dropTypeIconFrame, 601) {
		t.Fatal("icon frame 601 not given")
	}
}

func TestMGS131OwnedFurniture(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	id := player.ID
	c := &connection.Client{CommanderID: id}
	gr130Set(t, g, id, resourceGameTicket, 100000)
	check := func(name string, tickets, pieces, bought uint32) {
		t.Helper()
		if gt, gp, gb := gr130Res(t, g, id, resourceGameTicket), mgs131Furniture(t, g, id, 169), mgs131Bought(t, g, id, mgs131Furn); gt != tickets || gp != pieces || gb != bought {
			t.Fatalf("%s: %d tickets, %d pieces, %d bought (want %d, %d, %d)", name, gt, gp, gb, tickets, pieces, bought)
		}
	}
	manualSQL(t, g, "DELETE FROM commander_furniture WHERE commander_id = ? AND furniture_id = ?", id, 169)

	// one owned, count 1: refused (before, a second piece and 7500 tickets gone)
	manualSQL(t, g, "INSERT INTO commander_furniture (commander_id, furniture_id, count) VALUES (?, ?, 1)", id, 169)
	must(t, mgs131Buy(g, c, mgs131Furn, 169, 1))
	check("owned", 100000, 1, 0)

	// the limit is the furniture's count: at 2 a second may be bought
	old := furnitures[169]
	t.Cleanup(func() { furnitures[169] = old })
	two := old
	two.Count = 2
	furnitures[169] = two
	must(t, mgs131Buy(g, c, mgs131Furn, 169, 1))
	check("count 2", 92500, 2, 1)
}

func TestMGS131MonthRe(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	id := player.ID
	c := &connection.Client{CommanderID: id}
	gr130Set(t, g, id, resourceGameTicket, 100000)
	last := startOfMonth(startOfMonth(time.Now()).Add(-time.Hour)).Unix()
	// ten bought last month of each
	for _, goods := range []uint32{mgs131Box, mgs131Box2} {
		manualSQL(t, g, "INSERT INTO commander_mini_game_shop_purchases (commander_id, goods_id, month_start, count) VALUES (?, ?, ?, 10)", id, goods, last)
	}

	// without month_re they still count: refused
	must(t, mgs131Buy(g, c, mgs131Box2, 30304, 1))
	if gt := gr130Res(t, g, id, resourceGameTicket); gt != 100000 {
		t.Fatalf("no month_re: %d tickets", gt)
	}

	// with month_re only this month's count
	mgs131Patch(t, mgs131Box, func(cfg *miniGameGoodsConfig) { cfg.MonthRe = 1 })
	base := mgs131Items(t, g, id, 30302)
	must(t, mgs131Buy(g, c, mgs131Box, 30302, 10))
	if gt, gi, gb := gr130Res(t, g, id, resourceGameTicket), mgs131Items(t, g, id, 30302), mgs131Bought(t, g, id, mgs131Box); gt != 88000 || gi != base+10 || gb != 10 {
		t.Fatalf("month_re: %d tickets, %d items, %d bought", gt, gi-base, gb)
	}
	must(t, mgs131Buy(g, c, mgs131Box, 30302, 1))
	if gt := gr130Res(t, g, id, resourceGameTicket); gt != 88000 {
		t.Fatalf("month_re past this month's limit: %d tickets", gt)
	}
}

func TestMGS131Selectable(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	id := player.ID
	c := &connection.Client{CommanderID: id}
	gr130Set(t, g, id, resourceGameTicket, 100000)
	a, b := mgs131Items(t, g, id, 30302), mgs131Items(t, g, id, 30304)

	// goods_type 2: any of goods, several in one purchase
	mgs131Patch(t, mgs131Box, func(cfg *miniGameGoodsConfig) {
		cfg.GoodsType = miniGameGoodsSelectable
		cfg.Goods = []uint32{30302, 30304}
	})
	must(t, mgs131Buy(g, c, mgs131Box, 30302, 2, 30304, 3))
	if gt, ga, gb, n := gr130Res(t, g, id, resourceGameTicket), mgs131Items(t, g, id, 30302), mgs131Items(t, g, id, 30304), mgs131Bought(t, g, id, mgs131Box); gt != 94000 || ga != a+2 || gb != b+3 || n != 5 {
		t.Fatalf("selectable: %d tickets, +%d +%d items, %d bought", gt, ga-a, gb-b, n)
	}
	must(t, mgs131Buy(g, c, mgs131Box, 30305, 1))
	if gt := gr130Res(t, g, id, resourceGameTicket); gt != 94000 {
		t.Fatalf("selectable, not in goods: %d tickets", gt)
	}

	// goods_type 1 sold more than once: only goods[1]
	mgs131Patch(t, mgs131Box2, func(cfg *miniGameGoodsConfig) { cfg.Goods = []uint32{30304, 30302} })
	must(t, mgs131Buy(g, c, mgs131Box2, 30302, 1))
	if gt := gr130Res(t, g, id, resourceGameTicket); gt != 94000 {
		t.Fatalf("single, second of goods: %d tickets", gt)
	}
	must(t, mgs131Buy(g, c, mgs131Box2, 30304, 1))
	if gt, gb := gr130Res(t, g, id, resourceGameTicket), mgs131Items(t, g, id, 30304); gt != 92800 || gb != b+4 {
		t.Fatalf("single, goods[1]: %d tickets, +%d items", gt, gb-b)
	}
}
