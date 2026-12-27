package game

import (
	"context"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// Patch 137: the medal exchange (medalshop.go) from its requests, CS_16108
// buying and CS_16106 the month's stock (shops.go), which no test sent
// before. No change to the game code. The stock is drawn per commander and
// month (medalShopGoods), so the tests pick their goods from it: a plain one
// (goods_type 1, goods[1]) and a selectable one (goods_type 2, one of goods
// per purchase), both items (type 2). The medals are item 15001. Replies
// can't be read: the tests look at the bag and the purchases counted.

type ms137Fixture struct {
	g                *Game
	c                *connection.Client
	id               uint32
	next             time.Time
	plain, pick, off uint32 // goods ids: in stock plain / selectable, not in stock
}

func ms137Setup(t *testing.T) *ms137Fixture {
	t.Helper()
	g, player, _ := fullManualFixture(t)
	f := &ms137Fixture{g: g, c: &connection.Client{CommanderID: player.ID}, id: player.ID, next: nextMonth(time.Now())}
	stock := medalShopGoods(f.id, f.next)
	for _, id := range stock {
		goods := medalGoods[id]
		switch {
		case f.plain == 0 && goods.GoodsType != medalGoodsSelectable && goods.Type == 2 && goods.PurchaseLimit >= 2 && len(goods.Goods) >= 1:
			f.plain = id
		case f.pick == 0 && goods.GoodsType == medalGoodsSelectable && goods.Type == 2 && goods.PurchaseLimit >= 3 && len(goods.Goods) >= 2:
			f.pick = id
		}
	}
	for id := range medalGoods {
		if !slices.Contains(stock, id) && (f.off == 0 || id < f.off) {
			f.off = id
		}
	}
	if f.plain == 0 || f.pick == 0 || f.off == 0 {
		t.Fatalf("stock %v: plain %d, selectable %d, off %d", stock, f.plain, f.pick, f.off)
	}
	return f
}

func (f *ms137Fixture) buy(t *testing.T, id, flash uint32, picks ...[2]uint32) {
	t.Helper()
	req := &protobuf.CS_16108{Shopid: proto.Uint32(id), FlashTime: proto.Uint32(flash)}
	for _, p := range picks {
		req.Selected = append(req.Selected, &protobuf.SELECTED_INFO{Id: proto.Uint32(p[0]), Count: proto.Uint32(p[1])})
	}
	must(t, f.g.handleMedalShopPurchase(f.c, req))
}

func (f *ms137Fixture) flash() uint32 { return uint32(f.next.Unix()) }

func (f *ms137Fixture) bought(t *testing.T, id uint32) uint32 {
	t.Helper()
	bought, err := medalShopPurchases(context.Background(), f.g.DB.Queries, f.id, f.next)
	must(t, err)
	return bought[id]
}

// state is the medals, the given items and the purchases of the given goods.
func (f *ms137Fixture) state(t *testing.T, items []uint32, goods ...uint32) []uint32 {
	t.Helper()
	out := []uint32{msItem(t, f.g, f.id, itemHonorMedal)}
	for _, item := range items {
		out = append(out, msItem(t, f.g, f.id, item))
	}
	for _, id := range goods {
		out = append(out, f.bought(t, id))
	}
	return out
}

func TestMS137Data(t *testing.T) {
	fullManualFixture(t)
	if len(medalGoods) != 53 || len(medalShopGroups) == 0 {
		t.Fatalf("%d goods, %d groups", len(medalGoods), len(medalShopGroups))
	}
	if g := medalGoods[1]; g.GoodsType != medalGoodsSelectable || g.PurchaseLimit != 30 || g.Price != 2 || g.Num != 10 || len(g.Goods) != 5 {
		t.Fatalf("goods 1: %+v", g)
	}
	if g := medalGoods[2]; g.GoodsType != 1 || g.PurchaseLimit != 5 || g.Price != 30 || g.Num != 10 || !slices.Equal(g.Goods, []uint32{17002}) {
		t.Fatalf("goods 2: %+v", g)
	}
	// the stock: one row of each stocked group, the same for a commander and
	// a month
	next := nextMonth(time.Now())
	a := medalShopGoods(1, next)
	if len(a) != len(medalShopGroups) || !slices.Equal(a, medalShopGoods(1, next)) {
		t.Fatalf("stock %v", a)
	}
	for i, id := range a {
		if !slices.Contains(medalShopGroups[i], id) {
			t.Fatalf("stock %v: %d not of group %v", a, id, medalShopGroups[i])
		}
	}
}

func TestMS137Refused(t *testing.T) {
	f := ms137Setup(t)
	plain, pick := medalGoods[f.plain], medalGoods[f.pick]
	items := []uint32{plain.Goods[0], pick.Goods[0], pick.Goods[1]}
	abFundItem(t, f.g, f.id, itemHonorMedal, 100000)
	before := f.state(t, items, f.plain, f.pick, f.off)
	notOfPlain := pick.Goods[1]
	if notOfPlain == plain.Goods[0] {
		notOfPlain = pick.Goods[0]
	}
	for name, try := range map[string]func(){
		"unknown":        func() { f.buy(t, 999999, f.flash(), [2]uint32{plain.Goods[0], 1}) },
		"old stock":      func() { f.buy(t, f.plain, f.flash()-1, [2]uint32{plain.Goods[0], 1}) },
		"not in stock":   func() { f.buy(t, f.off, f.flash(), [2]uint32{medalGoods[f.off].Goods[0], 1}) },
		"nothing picked": func() { f.buy(t, f.plain, f.flash()) },
		"count 0":        func() { f.buy(t, f.plain, f.flash(), [2]uint32{plain.Goods[0], 0}) },
		"over limit":     func() { f.buy(t, f.plain, f.flash(), [2]uint32{plain.Goods[0], plain.PurchaseLimit + 1}) },
		// a plain goods gives goods[1] only
		"not its goods": func() { f.buy(t, f.plain, f.flash(), [2]uint32{notOfPlain, 1}) },
		// a selectable goods' picks share its purchase limit
		"picks over limit": func() {
			f.buy(t, f.pick, f.flash(), [2]uint32{pick.Goods[0], pick.PurchaseLimit - 1}, [2]uint32{pick.Goods[1], 2})
		},
		"pick not of goods": func() { f.buy(t, f.pick, f.flash(), [2]uint32{999999, 1}) },
		"one bad pick": func() {
			f.buy(t, f.pick, f.flash(), [2]uint32{pick.Goods[0], 1}, [2]uint32{999999, 1})
		},
	} {
		try()
		if got := f.state(t, items, f.plain, f.pick, f.off); !slices.Equal(got, before) {
			t.Fatalf("%s: %v (was %v)", name, got, before)
		}
	}
	// not enough medals: one purchase short
	f2 := ms137Setup(t)
	abFundItem(t, f2.g, f2.id, itemHonorMedal, plain.Price*2-1)
	f2.buy(t, f2.plain, f2.flash(), [2]uint32{plain.Goods[0], 2})
	if got := f2.state(t, []uint32{plain.Goods[0]}, f2.plain); !slices.Equal(got, []uint32{plain.Price*2 - 1, 0, 0}) {
		t.Fatalf("short of medals: %v", got)
	}
}

func TestMS137Plain(t *testing.T) {
	f := ms137Setup(t)
	plain := medalGoods[f.plain]
	item := plain.Goods[0]
	abFundItem(t, f.g, f.id, itemHonorMedal, 100000)
	start := msItem(t, f.g, f.id, item)
	f.buy(t, f.plain, f.flash(), [2]uint32{item, 2})
	if got := f.state(t, []uint32{item}, f.plain); !slices.Equal(got, []uint32{100000 - plain.Price*2, start + plain.Num*2, 2}) {
		t.Fatalf("bought 2: %v", got)
	}
	// up to the limit exactly, then no more
	rest := plain.PurchaseLimit - 2
	f.buy(t, f.plain, f.flash(), [2]uint32{item, rest + 1})
	if got := f.bought(t, f.plain); got != 2 {
		t.Fatalf("past the limit: %d bought", got)
	}
	f.buy(t, f.plain, f.flash(), [2]uint32{item, rest})
	want := []uint32{100000 - plain.Price*plain.PurchaseLimit, start + plain.Num*plain.PurchaseLimit, plain.PurchaseLimit}
	if got := f.state(t, []uint32{item}, f.plain); !slices.Equal(got, want) {
		t.Fatalf("limit: %v (want %v)", got, want)
	}
	f.buy(t, f.plain, f.flash(), [2]uint32{item, 1})
	if got := f.state(t, []uint32{item}, f.plain); !slices.Equal(got, want) {
		t.Fatalf("sold out: %v (want %v)", got, want)
	}
	// purchases from an older stock don't count against this one
	f2 := ms137Setup(t)
	must(t, f2.g.DB.AddMedalShopPurchase(context.Background(), db.AddMedalShopPurchaseParams{CommanderID: f2.id, GoodsID: f2.plain, FlashTime: f2.next.Unix() - 86400*31, Count: plain.PurchaseLimit}))
	abFundItem(t, f2.g, f2.id, itemHonorMedal, plain.Price)
	f2.buy(t, f2.plain, f2.flash(), [2]uint32{item, 1})
	if got := f2.bought(t, f2.plain); got != 1 || msItem(t, f2.g, f2.id, itemHonorMedal) != 0 {
		t.Fatalf("older stock: %d bought, %d medals", got, msItem(t, f2.g, f2.id, itemHonorMedal))
	}
}

func TestMS137Selectable(t *testing.T) {
	f := ms137Setup(t)
	pick := medalGoods[f.pick]
	a, b := pick.Goods[0], pick.Goods[1]
	abFundItem(t, f.g, f.id, itemHonorMedal, 100000)
	startA, startB := msItem(t, f.g, f.id, a), msItem(t, f.g, f.id, b)
	// two of one, one of another: three purchases
	f.buy(t, f.pick, f.flash(), [2]uint32{a, 2}, [2]uint32{b, 1})
	want := []uint32{100000 - pick.Price*3, startA + pick.Num*2, startB + pick.Num, 3}
	if got := f.state(t, []uint32{a, b}, f.pick); !slices.Equal(got, want) {
		t.Fatalf("picked: %v (want %v)", got, want)
	}
	// the same choice twice in one request counts both
	if pick.PurchaseLimit >= 5 {
		f.buy(t, f.pick, f.flash(), [2]uint32{a, 1}, [2]uint32{a, 1})
		want = []uint32{100000 - pick.Price*5, startA + pick.Num*4, startB + pick.Num, 5}
		if got := f.state(t, []uint32{a, b}, f.pick); !slices.Equal(got, want) {
			t.Fatalf("same pick twice: %v (want %v)", got, want)
		}
	}
	// past what is left: refused
	left := pick.PurchaseLimit - f.bought(t, f.pick)
	f.buy(t, f.pick, f.flash(), [2]uint32{a, left}, [2]uint32{b, 1})
	if got := f.state(t, []uint32{a, b}, f.pick); !slices.Equal(got, want) {
		t.Fatalf("past what is left: %v (want %v)", got, want)
	}
}

func TestMS137Shop(t *testing.T) {
	f := ms137Setup(t)
	before := f.state(t, nil, f.plain, f.pick)
	must(t, f.g.handleMedalShop(f.c, &protobuf.CS_16106{}))
	if got := f.state(t, nil, f.plain, f.pick); !slices.Equal(got, before) {
		t.Fatalf("CS_16106 changed: %v (was %v)", got, before)
	}
}
