package game

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// Patch 142: the new commander shop and the Black Friday shop
// (newservershop.go, CS_26043 handleNewServerShopShopping, CS_26041
// handleGetNewServerShop), which no test sent before. No change to the game
// code. The replies can't be read: what is checked is the shop currency
// (66132), the items, the purchases and sub-goods stored. Activity 8133 is the
// always open new commander shop priced in 66132; 5702 the Black Friday shop,
// closed now.

const (
	ns142Act      = 8133
	ns142BF       = 5702
	ns142Currency = 66132
)

func ns142Client(t *testing.T) (*Game, *connection.Client) {
	t.Helper()
	g, player, _ := fullManualFixture(t)
	manualSQL(t, g, "DELETE FROM new_server_shop_goods WHERE commander_id = ?", player.ID)
	manualSQL(t, g, "DELETE FROM new_server_shop_sub_goods WHERE commander_id = ?", player.ID)
	return g, &connection.Client{CommanderID: player.ID}
}

func ns142Pick(item, count uint32) *protobuf.ACT_GOODS_BUY {
	return &protobuf.ACT_GOODS_BUY{Itemid: proto.Uint32(item), Count: proto.Uint32(count)}
}

func ns142Buy(t *testing.T, g *Game, c *connection.Client, act, goods uint32, picks ...*protobuf.ACT_GOODS_BUY) {
	t.Helper()
	must(t, g.handleNewServerShopShopping(c, &protobuf.CS_26043{ActId: proto.Uint32(act), Goodsid: proto.Uint32(goods), Selected: picks}))
}

func ns142Give(t *testing.T, g *Game, c *connection.Client, drops ...*protobuf.DROPINFO) {
	t.Helper()
	must(t, g.tx(context.Background(), c, func(tx *Tx) error { return tx.grantDrops(drops) }))
}

func ns142Bought(t *testing.T, g *Game, c *connection.Client, act uint32) map[uint32]uint32 {
	t.Helper()
	rows, err := g.DB.ListNewServerShopGoods(context.Background(), db.ListNewServerShopGoodsParams{CommanderID: c.CommanderID, ActivityID: act})
	must(t, err)
	bought := map[uint32]uint32{}
	for _, row := range rows {
		bought[row.GoodsID] = row.Bought
	}
	return bought
}

func ns142Sub(t *testing.T, g *Game, c *connection.Client, act uint32) []uint32 {
	t.Helper()
	rows, err := g.DB.ListNewServerShopSubGoods(context.Background(), db.ListNewServerShopSubGoodsParams{CommanderID: c.CommanderID, ActivityID: act})
	must(t, err)
	var items []uint32
	for _, row := range rows {
		items = append(items, row.ItemID)
	}
	return items
}

// ns142Want checks the currency, the purchases and the items listed.
func ns142Want(t *testing.T, g *Game, c *connection.Client, what string, wallet uint32, bought map[uint32]uint32, items map[uint32]uint32) {
	t.Helper()
	if got := walletPT(t, g, c.CommanderID, ns142Currency); got != wallet {
		t.Fatalf("%s: currency %d, want %d", what, got, wallet)
	}
	if got := ns142Bought(t, g, c, ns142Act); !maps.Equal(got, bought) {
		t.Fatalf("%s: bought %v, want %v", what, got, bought)
	}
	for item, want := range items {
		if got := msItem(t, g, c.CommanderID, item); got != want {
			t.Fatalf("%s: item %d is %d, want %d", what, item, got, want)
		}
	}
}

func TestNS142Data(t *testing.T) {
	ns142Client(t)
	config := activityConfigs[ns142Act]
	if config.Type != activityTypeNewServerShop || config.Time.NewUser != nil {
		t.Fatalf("%d: type %d, newuser %v", ns142Act, config.Type, config.Time.NewUser)
	}
	if _, open := openActivity(ns142Act, time.Now()); !open {
		t.Fatalf("%d is closed", ns142Act)
	}
	if _, open := openActivity(ns142BF, time.Now()); open || activityConfigs[ns142BF].Type != activityTypeBlackFridayShop {
		t.Fatalf("%d: open %v, type %d", ns142BF, open, activityConfigs[ns142BF].Type)
	}
	table := newServerShopGoods[activityTypeNewServerShop]
	check := func(id, goodsType, first, num, limit, price, unlock uint32, count int) {
		t.Helper()
		g, ok := table[id]
		if !ok || g.GoodsType != goodsType || len(g.Goods) != count || g.Goods[0] != first || g.Num != num || g.GoodsPurchaseLimit != limit ||
			g.ResourceNum != price || g.Discount != 0 || g.UnlockTime != unlock || g.ResourceCategory != dropTypeVItem || g.ResourceType != ns142Currency {
			t.Fatalf("goods %d: %+v", id, g)
		}
	}
	check(1005, 1, 20001, 1, 20, 100, 0, 1)
	check(1009, 1, 16502, 50, 5, 400, 0, 1)
	check(1012, newServerGoodsSelectable, 17003, 10, 100, 50, 0, 5)
	check(1003, newServerGoodsOnceEach, 11240, 1, 29, 200, 0, 29)
	check(1028, 1, 20001, 1, 20, 100, 604800, 1)
	if table[1005].Type != dropTypeItem || table[1012].Type != dropTypeItem {
		t.Fatalf("drop types %d %d", table[1005].Type, table[1012].Type)
	}
	var ids []uint32
	must(t, json.Unmarshal(config.ConfigData, &ids))
	for _, id := range []uint32{1003, 1005, 1009, 1012, 1028} {
		if !slices.Contains(ids, id) {
			t.Fatalf("%d is not in %d's goods", id, ns142Act)
		}
	}
	if _, ok := table[401]; !ok || slices.Contains(ids, 401) {
		t.Fatal("401 should be a goods of another shop")
	}
	bf := newServerShopGoods[activityTypeBlackFridayShop][27]
	if bf.ResourceCategory != dropTypeResource || bf.ResourceType != 444 || bf.ResourceNum != 1000 || bf.GoodsPurchaseLimit != 1 || bf.GoodsType != 1 {
		t.Fatalf("black friday 27: %+v", bf)
	}
}

func TestNS142Plain(t *testing.T) {
	g, c := ns142Client(t)
	a0, b0 := msItem(t, g, c.CommanderID, 20001), msItem(t, g, c.CommanderID, 16502)
	ns142Give(t, g, c, dropInfo(dropTypeVItem, ns142Currency, 1000))
	none := map[uint32]uint32{}
	ns142Want(t, g, c, "given", 1000, none, map[uint32]uint32{20001: a0, 16502: b0})

	// refused: nothing taken, given or counted
	ns142Buy(t, g, c, ns142Act, 999999, ns142Pick(20001, 1))
	// 401 is another shop's: refused although its own price is paid for, so
	// only the shelf check turns it down
	other := newServerShopGoods[activityTypeNewServerShop][401]
	if other.ResourceCategory != dropTypeResource || other.ResourceType == ns142Currency {
		t.Fatalf("401 is priced in %d/%d", other.ResourceCategory, other.ResourceType)
	}
	ns142Give(t, g, c, dropInfo(other.ResourceCategory, other.ResourceType, other.ResourceNum))
	ns142Buy(t, g, c, ns142Act, 401, ns142Pick(other.Goods[0], 1))
	ns142Buy(t, g, c, ns142Act, 1005, ns142Pick(20002, 1))
	ns142Buy(t, g, c, ns142Act, 1005, ns142Pick(20001, 0))
	ns142Buy(t, g, c, ns142Act, 1005, ns142Pick(20001, 21))
	ns142Buy(t, g, c, ns142Act, 1005, ns142Pick(20001, 1), ns142Pick(20001, 1))
	ns142Buy(t, g, c, ns142Act, 1005)
	ns142Buy(t, g, c, 999999, 1005, ns142Pick(20001, 1))
	ns142Buy(t, g, c, ns142BF, 1005, ns142Pick(20001, 1))
	ns142Want(t, g, c, "refused", 1000, none, map[uint32]uint32{20001: a0, 16502: b0})

	// 3 of 1005: 3 x 100, 3 x num 1
	ns142Buy(t, g, c, ns142Act, 1005, ns142Pick(20001, 3))
	ns142Want(t, g, c, "1005 x3", 700, map[uint32]uint32{1005: 3}, map[uint32]uint32{20001: a0 + 3})
	// 1 of 1009: num 50
	ns142Buy(t, g, c, ns142Act, 1009, ns142Pick(16502, 1))
	ns142Want(t, g, c, "1009 x1", 300, map[uint32]uint32{1005: 3, 1009: 1}, map[uint32]uint32{16502: b0 + 50})
	// 4 more of 1005 cost 400 of 300: refused whole
	ns142Buy(t, g, c, ns142Act, 1005, ns142Pick(20001, 4))
	ns142Want(t, g, c, "not enough", 300, map[uint32]uint32{1005: 3, 1009: 1}, map[uint32]uint32{20001: a0 + 3})

	// the limit: 3 + 18 > 20 refused, 3 + 17 taken, one more refused
	ns142Give(t, g, c, dropInfo(dropTypeVItem, ns142Currency, 10000))
	ns142Buy(t, g, c, ns142Act, 1005, ns142Pick(20001, 18))
	ns142Want(t, g, c, "over the limit", 10300, map[uint32]uint32{1005: 3, 1009: 1}, map[uint32]uint32{20001: a0 + 3})
	ns142Buy(t, g, c, ns142Act, 1005, ns142Pick(20001, 17))
	ns142Want(t, g, c, "up to the limit", 8600, map[uint32]uint32{1005: 20, 1009: 1}, map[uint32]uint32{20001: a0 + 20})
	ns142Buy(t, g, c, ns142Act, 1005, ns142Pick(20001, 1))
	ns142Want(t, g, c, "past the limit", 8600, map[uint32]uint32{1005: 20, 1009: 1}, map[uint32]uint32{20001: a0 + 20})
	if sub := ns142Sub(t, g, c, ns142Act); len(sub) != 0 {
		t.Fatalf("sub-goods %v", sub)
	}
}

func TestNS142Select(t *testing.T) {
	g, c := ns142Client(t)
	goods := newServerShopGoods[activityTypeNewServerShop][1012].Goods
	base := map[uint32]uint32{}
	for _, item := range goods {
		base[item] = msItem(t, g, c.CommanderID, item)
	}
	ns142Give(t, g, c, dropInfo(dropTypeVItem, ns142Currency, 10000))
	want := maps.Clone(base)

	// two items, 2 and 1: 3 times, 3 x 50, each count x num 10
	ns142Buy(t, g, c, ns142Act, 1012, ns142Pick(goods[0], 2), ns142Pick(goods[1], 1))
	want[goods[0]] += 20
	want[goods[1]] += 10
	ns142Want(t, g, c, "two items", 9850, map[uint32]uint32{1012: 3}, want)
	// the same item twice: twice
	ns142Buy(t, g, c, ns142Act, 1012, ns142Pick(goods[2], 1), ns142Pick(goods[2], 1))
	want[goods[2]] += 20
	ns142Want(t, g, c, "twice", 9750, map[uint32]uint32{1012: 5}, want)

	// refused whole: an item not of the goods, a count 0 or over the limit
	// among good picks, nothing picked
	ns142Buy(t, g, c, ns142Act, 1012, ns142Pick(goods[3], 1), ns142Pick(17002, 1))
	ns142Buy(t, g, c, ns142Act, 1012, ns142Pick(goods[3], 1), ns142Pick(goods[4], 0))
	ns142Buy(t, g, c, ns142Act, 1012, ns142Pick(goods[3], 101))
	ns142Buy(t, g, c, ns142Act, 1012)
	ns142Want(t, g, c, "refused", 9750, map[uint32]uint32{1012: 5}, want)

	// 5 + 96 > 100 refused (each pick under the limit), 5 + 95 taken
	ns142Buy(t, g, c, ns142Act, 1012, ns142Pick(goods[3], 48), ns142Pick(goods[4], 48))
	ns142Want(t, g, c, "over what is left", 9750, map[uint32]uint32{1012: 5}, want)
	ns142Buy(t, g, c, ns142Act, 1012, ns142Pick(goods[3], 48), ns142Pick(goods[4], 47))
	want[goods[3]] += 480
	want[goods[4]] += 470
	ns142Want(t, g, c, "up to the limit", 5000, map[uint32]uint32{1012: 100}, want)
	if sub := ns142Sub(t, g, c, ns142Act); len(sub) != 0 {
		t.Fatalf("sub-goods of a goods_type 2: %v", sub)
	}
}

func TestNS142OnceEach(t *testing.T) {
	g, c := ns142Client(t)
	goods := newServerShopGoods[activityTypeNewServerShop][1003].Goods
	ns142Give(t, g, c, dropInfo(dropTypeVItem, ns142Currency, 2000))

	// two of them once each: 2 times, 2 x 200, both recorded
	ns142Buy(t, g, c, ns142Act, 1003, ns142Pick(goods[0], 1), ns142Pick(goods[1], 1))
	ns142Want(t, g, c, "two", 1600, map[uint32]uint32{1003: 2}, nil)
	if sub := ns142Sub(t, g, c, ns142Act); !slices.Equal(sub, goods[:2]) {
		t.Fatalf("sub-goods %v", sub)
	}
	// refused: one taken before (alone, or with a new one: nothing of it
	// recorded), a count 2, an item not of the goods
	ns142Buy(t, g, c, ns142Act, 1003, ns142Pick(goods[0], 1))
	ns142Buy(t, g, c, ns142Act, 1003, ns142Pick(goods[2], 1), ns142Pick(goods[1], 1))
	ns142Buy(t, g, c, ns142Act, 1003, ns142Pick(goods[3], 2))
	ns142Buy(t, g, c, ns142Act, 1003, ns142Pick(17002, 1))
	ns142Want(t, g, c, "refused", 1600, map[uint32]uint32{1003: 2}, nil)
	if sub := ns142Sub(t, g, c, ns142Act); !slices.Equal(sub, goods[:2]) {
		t.Fatalf("sub-goods after the refusals %v", sub)
	}
	// a new one still can
	ns142Buy(t, g, c, ns142Act, 1003, ns142Pick(goods[2], 1))
	ns142Want(t, g, c, "third", 1400, map[uint32]uint32{1003: 3}, nil)
	if sub := ns142Sub(t, g, c, ns142Act); !slices.Equal(sub, goods[:3]) {
		t.Fatalf("sub-goods %v", sub)
	}
}

func TestNS142Unlock(t *testing.T) {
	g, c := ns142Client(t)
	now := time.Now()
	original := activityConfigs[ns142Act]
	t.Cleanup(func() { activityConfigs[ns142Act] = original })
	newUser := func(since time.Time) {
		config := original
		config.Time = gamedata.Window{Start: now.AddDate(0, 0, -60), End: now.AddDate(0, 0, 60), NewUser: &gamedata.NewUser{Since: since, Days: 28}}
		activityConfigs[ns142Act] = config
	}
	registered := func(at time.Time) {
		manualSQL(t, g, "UPDATE commanders SET registered_at = ? WHERE id = ?", at.Unix(), c.CommanderID)
	}
	ns142Give(t, g, c, dropInfo(dropTypeVItem, ns142Currency, 1000))
	a0 := msItem(t, g, c.CommanderID, 20001)

	// registered an hour ago: 1028 opens in 7 days, 1005 now
	newUser(now.AddDate(-1, 0, 0))
	registered(now.Add(-time.Hour))
	ns142Buy(t, g, c, ns142Act, 1028, ns142Pick(20001, 1))
	ns142Want(t, g, c, "1028 locked", 1000, map[uint32]uint32{}, map[uint32]uint32{20001: a0})
	ns142Buy(t, g, c, ns142Act, 1005, ns142Pick(20001, 1))
	ns142Want(t, g, c, "1005", 900, map[uint32]uint32{1005: 1}, map[uint32]uint32{20001: a0 + 1})
	// registered 8 days ago: 1028 open
	registered(now.AddDate(0, 0, -8))
	ns142Buy(t, g, c, ns142Act, 1028, ns142Pick(20001, 1))
	ns142Want(t, g, c, "1028 open", 800, map[uint32]uint32{1005: 1, 1028: 1}, map[uint32]uint32{20001: a0 + 2})
	// registered before since: no shop
	newUser(now.AddDate(0, 0, -1))
	ns142Buy(t, g, c, ns142Act, 1005, ns142Pick(20001, 1))
	ns142Want(t, g, c, "no shop", 800, map[uint32]uint32{1005: 1, 1028: 1}, map[uint32]uint32{20001: a0 + 2})
}

func TestNS142BlackFriday(t *testing.T) {
	g, c := ns142Client(t)
	pick := ns142Pick(newServerShopGoods[activityTypeBlackFridayShop][27].Goods[0], 1)
	bought := func() map[uint32]uint32 { return ns142Bought(t, g, c, ns142BF) }
	// closed
	ns142Give(t, g, c, dropInfo(dropTypeResource, 444, 1000))
	ns142Buy(t, g, c, ns142BF, 27, pick)
	if got := bought(); len(got) != 0 {
		t.Fatalf("closed: %v", got)
	}
	openForTest(t, ns142BF)
	// a goods of the other shop
	ns142Buy(t, g, c, ns142BF, 1005, ns142Pick(20001, 1))
	if got := bought(); len(got) != 0 {
		t.Fatalf("another shop's goods: %v", got)
	}
	// open: bought once, the limit 1
	ns142Buy(t, g, c, ns142BF, 27, pick)
	if got := bought(); !maps.Equal(got, map[uint32]uint32{27: 1}) {
		t.Fatalf("bought: %v", got)
	}
	// 27 took the 1000: 28 (500) is refused until more is given
	ns142Buy(t, g, c, ns142BF, 28, ns142Pick(newServerShopGoods[activityTypeBlackFridayShop][28].Goods[0], 1))
	if got := bought(); !maps.Equal(got, map[uint32]uint32{27: 1}) {
		t.Fatalf("nothing left: %v", got)
	}
	ns142Give(t, g, c, dropInfo(dropTypeResource, 444, 1000))
	ns142Buy(t, g, c, ns142BF, 27, pick)
	if got := bought(); !maps.Equal(got, map[uint32]uint32{27: 1}) {
		t.Fatalf("past the limit: %v", got)
	}
	// 28 costs 500 of the 1000 left; nothing left for 29 after
	ns142Buy(t, g, c, ns142BF, 28, ns142Pick(newServerShopGoods[activityTypeBlackFridayShop][28].Goods[0], 1))
	if got := bought(); !maps.Equal(got, map[uint32]uint32{27: 1, 28: 1}) {
		t.Fatalf("28: %v", got)
	}
}

func TestNS142Get(t *testing.T) {
	g, c := ns142Client(t)
	ns142Give(t, g, c, dropInfo(dropTypeVItem, ns142Currency, 1000))
	ns142Buy(t, g, c, ns142Act, 1003, ns142Pick(newServerShopGoods[activityTypeNewServerShop][1003].Goods[0], 1))
	req := func(act uint32) *protobuf.CS_26041 { return &protobuf.CS_26041{ActId: proto.Uint32(act)} }
	// the shop, an unknown one, a closed one: answered without failing
	for _, act := range []uint32{ns142Act, 999999, ns142BF} {
		must(t, g.handleGetNewServerShop(c, req(act)))
	}
	if got := ns142Bought(t, g, c, ns142Act); !maps.Equal(got, map[uint32]uint32{1003: 1}) {
		t.Fatalf("bought after CS_26041: %v", got)
	}
}
