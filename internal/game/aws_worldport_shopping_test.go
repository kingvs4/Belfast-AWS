package game

import (
	"bytes"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"github.com/ggmolly/belfast/internal/protocol"
)

func cartLine(id, count uint32) *protobuf.KVDATA {
	return &protobuf.KVDATA{Key: proto.Uint32(id), Value: proto.Uint32(count)}
}

func TestWorldPortShoppingWire(t *testing.T) {
	req := &protobuf.CS_33411{ShopType: proto.Uint32(2), GoodsList: []*protobuf.KVDATA{cartLine(7, 3), cartLine(9, 1)}}
	res := &protobuf.SC_33412{Result: proto.Uint32(0), DropList: []*protobuf.DROPINFO{dropInfo(12, 42, 3)}}
	check := func(msg, prototype proto.Message, wire []byte) {
		t.Helper()
		encoded, err := proto.Marshal(msg)
		must(t, err)
		if !bytes.Equal(encoded, wire) || prototype == nil {
			t.Fatalf("%T: bytes %x, registration %T", msg, encoded, prototype)
		}
		out := prototype.ProtoReflect().New().Interface()
		must(t, proto.Unmarshal(wire, out))
		if !proto.Equal(out, msg) {
			t.Fatalf("round trip %v, want %v", out, msg)
		}
	}
	check(req, protocol.ClientMessage(33411), []byte{8, 2, 18, 4, 8, 7, 16, 3, 18, 4, 8, 9, 16, 1})
	check(res, protocol.ServerMessage(33412), []byte{8, 0, 18, 6, 8, 12, 16, 42, 24, 3})
	for _, bad := range [][]byte{{}, {8, 2, 18, 2, 8, 1}} {
		if err := proto.Unmarshal(bad, new(protobuf.CS_33411)); err == nil {
			t.Fatalf("missing required field accepted: %x", bad)
		}
	}
}

func TestWorldPortShoppingCart(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	ctx := t.Context()
	cl := &connection.Client{CommanderID: p.ID}
	tx := newTx(ctx, g.DB.Queries, p.ID)
	read := func() *worldState {
		t.Helper()
		s, err := tx.worldState(serverNow())
		must(t, err)
		return s
	}
	snapshot := func() []byte {
		t.Helper()
		raw, err := g.DB.GetWorldState(ctx, p.ID)
		must(t, err)
		return raw
	}
	order := func(kind uint32, list ...*protobuf.KVDATA) ([]*protobuf.DROPINFO, error) {
		return g.worldShopping(cl, kind, list)
	}
	refuse := func(kind uint32, list ...*protobuf.KVDATA) {
		t.Helper()
		before := snapshot()
		drops, err := order(kind, list...)
		if !refused(err) || len(drops) != 0 || !bytes.Equal(before, snapshot()) {
			t.Fatalf("order %d %v: drops=%v err=%v or state changed", kind, list, drops, err)
		}
	}
	one, two := cartLine(10101, 1), cartLine(10102, 1)
	must(t, tx.saveWorldState(&worldState{}))
	refuse(worldShopNew, one)
	var templateID uint32
	for id, template := range worldTemplates {
		if template.port == 1 {
			templateID = id
			break
		}
	}
	if templateID == 0 {
		t.Fatal("missing port 1 template")
	}
	port := &worldPortState{PortID: 1, Goods: []worldCount{{ID: 10101, Count: 1}, {ID: 10102, Count: 1}}}
	s := &worldState{MapID: 7, Maps: []worldMapID{{RandomID: 7, TemplateID: templateID}}, Ports: []*worldPortState{port}, PortMarks: []uint32{1}}
	s.addItem(worldItemMoney, 2000)
	must(t, tx.saveWorldState(s))
	refuse(worldShopPort, one) // expired
	port.NextRefresh = uint32(serverNow().Add(time.Hour).Unix())
	must(t, tx.saveWorldState(s))
	refuse(worldShopPort, one, cartLine(10102, 2))
	refuse(worldShopPort, one, cartLine(999999, 1))
	refuse(worldShopPort, one, one)
	must(t, g.handleWorldPortShoppingList(cl, &protobuf.CS_33411{ShopType: proto.Uint32(worldShopPort), GoodsList: []*protobuf.KVDATA{one, two}}))
	got := read()
	bought := got.port(1)
	if got.item(worldItemMoney) != 0 || got.item(2002) != 2 || len(got.PortMarks) != 0 || !slices.Equal(bought.Bought, []uint32{10101, 10102}) || bought.Goods[0].Count != 0 || bought.Goods[1].Count != 0 {
		t.Fatalf("port purchases: %+v, items %v", bought, got.Items)
	}
	refuse(worldShopPort, one)

	s = &worldState{MapID: 7}
	s.addItem(worldItemMoney, 6000)
	must(t, tx.saveWorldState(s))
	refuse(0, one)
	refuse(worldShopNew)
	refuse(worldShopNew, nil)
	refuse(worldShopNew, one, cartLine(10102, 0))
	refuse(worldShopNew, one, one)                               // duplicates even when within quota
	refuse(worldShopNew, one, cartLine(10201, 1))                // locked
	refuse(worldShopNew, cartLine(10101, 2), cartLine(10103, 1)) // second currency missing
	drops, err := order(worldShopNew, cartLine(10101, 2), two)
	must(t, err)
	if len(drops) != 2 || !proto.Equal(drops[0], dropInfo(12, 2002, 2)) || !proto.Equal(drops[1], dropInfo(12, 2003, 1)) {
		t.Fatalf("new shop rewards: %v", drops)
	}
	got = read()
	if got.item(worldItemMoney) != 1000 || got.item(2002) != 2 || got.item(2003) != 1 || !slices.Equal(got.Goods, []worldCount{{ID: 10101, Count: 2}, {ID: 10102, Count: 1}}) {
		t.Fatalf("new shop items %v, purchases %v", got.Items, got.Goods)
	}
	refuse(worldShopNew, cartLine(10101, ^uint32(0)))
	must(t, g.handleWorldPortShopping(cl, &protobuf.CS_33403{ShopType: proto.Uint32(worldShopNew), ShopId: one.Key, Count: one.Value}))
	got = read()
	if got.item(worldItemMoney) != 0 || got.item(2002) != 3 || got.Goods[0].Count != 3 {
		t.Fatalf("legacy purchase: %v %v", got.Items, got.Goods)
	}
	got.addItem(worldItemMoney, 5000)
	must(t, tx.saveWorldState(got))
	refuse(worldShopNew, one)

	// Use synthetic prices to exercise database debits as well as the world
	// bag. The first reward must not finance the second line.
	old := worldNewGoods
	t.Cleanup(func() { worldNewGoods = old })
	worldNewGoods = maps.Clone(old)
	worldNewGoods[901] = worldGoods{Frequency: 2, PriceType: dropTypeResource, PriceID: ResourceGold, PriceNum: 10, ItemType: dropTypeWorldItem, ItemID: 101, ItemNum: 10}
	worldNewGoods[902] = worldGoods{Frequency: 1, PriceType: dropTypeWorldItem, PriceID: 101, PriceNum: 10, ItemType: dropTypeResource, ItemID: ResourceGold, ItemNum: 20}
	must(t, g.DB.AddResource(ctx, db.AddResourceParams{CommanderID: p.ID, ResourceID: ResourceGold, Amount: 20}))
	gold := func() uint32 { return voteResource(t, g, p.ID, ResourceGold) }
	initial := gold()
	before := snapshot()
	drops, err = order(worldShopNew, cartLine(901, 1), cartLine(902, 1))
	if !errors.Is(err, ErrNotEnough) || drops != nil || gold() != initial || !bytes.Equal(before, snapshot()) {
		t.Fatalf("second price: drops=%v err=%v gold=%d", drops, err, gold())
	}
	got.addItem(101, 10)
	must(t, tx.saveWorldState(got))
	before = snapshot()
	manualSQL(t, g, "CREATE TRIGGER fail_port BEFORE UPDATE ON world_states BEGIN SELECT RAISE(ABORT,'port save test'); END")
	drops, err = order(worldShopNew, cartLine(901, 1), cartLine(902, 1))
	if err == nil || !strings.Contains(err.Error(), "port save test") || drops != nil || gold() != initial || !bytes.Equal(before, snapshot()) {
		t.Fatalf("save rollback: drops=%v err=%v gold=%d", drops, err, gold())
	}
	manualSQL(t, g, "DROP TRIGGER fail_port")
	drops, err = order(worldShopNew, cartLine(901, 1), cartLine(902, 1))
	must(t, err)
	if gold() != initial+10 || len(drops) != 2 || read().item(101) != 10 {
		t.Fatalf("retry: gold=%d, drops=%v", gold(), drops)
	}
}
