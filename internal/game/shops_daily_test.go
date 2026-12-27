package game

import (
	"bytes"
	"context"
	"io"
	"maps"
	"reflect"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
	"github.com/ggmolly/belfast/internal/protocol"
	"github.com/ggmolly/belfast/internal/region"
	"google.golang.org/protobuf/proto"
)

func loadStreetFixture(t *testing.T) {
	t.Helper()
	if err := region.Set("CN"); err != nil {
		t.Fatal(err)
	}
	if err := loadShopData(); err != nil {
		t.Fatal(err)
	}
}

func TestStreetStockServerDayAndMembership(t *testing.T) {
	loadStreetFixture(t)
	candidates := 0
	for _, goods := range shopTemplate {
		if goods.Genre == genreShoppingStreet {
			candidates++
			if goods.Discount != 0 {
				t.Fatalf("CN candidate has unexpected discount: %+v", goods)
			}
		}
	}
	if candidates != 165 {
		t.Fatalf("CN street candidates = %d, want 165", candidates)
	}
	now := time.Date(2026, 12, 7, 0, 0, 0, 0, gamedata.Zone())
	stock := streetGoods(now)
	for _, offset := range []time.Duration{0, 12 * time.Hour, 18 * time.Hour, 24*time.Hour - time.Nanosecond} {
		if got := streetGoods(now.Add(offset).UTC()); !slices.Equal(stock, got) {
			t.Fatalf("same server day changed stock at %s: %v / %v", offset, stock, got)
		}
	}
	var previous []uint32
	for n := range 32 { // includes the month/year boundary
		at := now.AddDate(0, 0, n)
		goods := streetGoods(at)
		if len(goods) != 10 {
			t.Fatalf("day %d has %d goods", n, len(goods))
		}
		ids := make([]uint32, 0, len(goods))
		for _, entry := range goods {
			ids = append(ids, entry[0])
			if shopTemplate[entry[0]].Genre != genreShoppingStreet || entry[1] != 100 {
				t.Fatalf("invalid candidate or wire discount: %v", entry)
			}
			if discount, ok := streetDiscount(entry[0], at); !ok || discount != entry[1] {
				t.Fatalf("display/purchase disagree for %v", entry)
			}
		}
		slices.Sort(ids)
		if len(slices.Compact(ids)) != 10 || slices.Equal(previous, ids) {
			t.Fatalf("day %d repeats an ID or yesterday's set: %v", n, ids)
		}
		previous = ids
	}
	// Returning a snapshot must not expose mutable shared inventory.
	stock[0] = [2]uint32{}
	if got := streetGoods(now); got[0][0] == 0 {
		t.Fatal("caller mutated shared stock")
	}
	original := shopTemplate
	defer func() { shopTemplate = original }()
	want := streetGoods(now)
	shopTemplate = make(map[uint32]shopGoods, len(original))
	for _, id := range slices.Backward(slices.Sorted(maps.Keys(original))) {
		shopTemplate[id] = original[id]
	}
	if got := streetGoods(now); !slices.Equal(got, streetGoods(now.UTC())) {
		t.Fatal("equivalent instants differ by time zone")
	}
	if !slices.Equal(streetGoods(now), want) {
		t.Fatal("candidate insertion order changed the draw")
	}
}

func TestStreetDiscountAndSmallPool(t *testing.T) {
	loadStreetFixture(t)
	original := shopTemplate
	defer func() { shopTemplate = original }()
	shopTemplate = map[uint32]shopGoods{
		1: {shopConfig: shopConfig{Genre: genreShoppingStreet, Discount: 0, ResourceNum: 101}},
		2: {shopConfig: shopConfig{Genre: genreShoppingStreet, Discount: 80, ResourceNum: 101}},
		3: {shopConfig: shopConfig{Genre: genreGemShop, Discount: 20}},
	}
	now := time.Now()
	if len(streetGoods(now)) != 2 {
		t.Fatal("small candidate pool should contain each eligible row once")
	}
	for id, want := range map[uint32]uint32{1: 100, 2: 80} {
		if discount, ok := streetDiscount(id, now); !ok || discount != want {
			t.Fatalf("discount for %d = %d/%v, want %d", id, discount, ok, want)
		}
	}
	if _, ok := streetDiscount(3, now); ok {
		t.Fatal("another genre entered the street stock")
	}
	goods := shopTemplate[2]
	if price, ok := goods.price(1, 80, now); !ok || price != 81 {
		t.Fatalf("wire discount must round up: %d/%v", price, ok)
	}
	// The client's separate configured promotion remains an additional layer.
	goods.discountTime.Always = true
	if price, ok := goods.price(1, 80, now); !ok || price != 16 {
		t.Fatalf("existing configured promotion changed: %d/%v", price, ok)
	}
	shopTemplate = nil
	if len(streetGoods(now)) != 0 {
		t.Fatal("empty data should produce empty stock")
	}
}

func streetWallet(t *testing.T, game *Game, commander uint32) map[uint32]uint32 {
	t.Helper()
	rows, err := game.DB.ListResources(context.Background(), commander)
	if err != nil {
		t.Fatal(err)
	}
	out := map[uint32]uint32{}
	for _, row := range rows {
		out[row.ResourceID] = row.Amount
	}
	return out
}

func streetBag(t *testing.T, game *Game, commander uint32) map[uint32]uint32 {
	t.Helper()
	rows, err := game.DB.ListItems(context.Background(), commander)
	if err != nil {
		t.Fatal(err)
	}
	out := map[uint32]uint32{}
	for _, row := range rows {
		out[row.ItemID] = row.Count
	}
	return out
}

func streetBuyReply(t *testing.T, game *Game, commander, id uint32) *protobuf.SC_16002 {
	t.Helper()
	client := &connection.Client{CommanderID: commander}
	if err := game.handleShopping(client, &protobuf.CS_16001{Id: proto.Uint32(id), Number: proto.Uint32(1)}); err != nil {
		t.Fatal(err)
	}
	buffer := reflect.ValueOf(client).Elem().FieldByName("writeBuffer").Bytes()
	reader := bytes.NewReader(buffer)
	for {
		frame, err := protocol.ReadFrame(reader)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if protocol.ParseHeader(frame).ID == 16002 {
			var reply protobuf.SC_16002
			if err := proto.Unmarshal(frame[protocol.HeaderSize:], &reply); err != nil {
				t.Fatal(err)
			}
			return &reply
		}
	}
	t.Fatal("missing SC_16002")
	return nil
}

func TestStreetPurchaseAndResetIntegration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		game, players := plainFixture(t, 39002, 39003)
		loadStreetFixture(t)
		ctx, commander := context.Background(), players[0].ID
		for _, resource := range []uint32{ResourceGold, ResourceFreeGem} {
			if err := game.DB.AddResource(ctx, db.AddResourceParams{CommanderID: commander, ResourceID: resource, Amount: 10000000}); err != nil {
				t.Fatal(err)
			}
		}
		time.Sleep(startOfDay(time.Now()).Add(12*time.Hour - time.Second).Sub(time.Now()))
		first := streetReply(t, game, commander)
		ids := streetReplyIDs(first)
		id := ids[0]
		goods := shopTemplate[id]
		wantWallet, wantBag := streetWallet(t, game, commander), streetBag(t, game, commander)
		assertState := func() {
			t.Helper()
			if !maps.Equal(wantWallet, streetWallet(t, game, commander)) || !maps.Equal(wantBag, streetBag(t, game, commander)) {
				t.Fatalf("payment/delivery mismatch: wallet=%v bag=%v", streetWallet(t, game, commander), streetBag(t, game, commander))
			}
		}
		buy := func() {
			t.Helper()
			reply := streetBuyReply(t, game, commander, id)
			wantDrops := [][3]uint32{{goods.Type, goods.target, uint32(goods.Num)}}
			if reply.GetResult() != 0 || !slices.Equal(dropsOf(reply.GetDropList()), wantDrops) {
				t.Fatalf("purchase failed or wrong drops: %v", reply)
			}
			wantWallet[goods.ResourceType] -= uint32(goods.ResourceNum)
			wantBag[goods.target] += uint32(goods.Num)
			assertState()
			shown := streetReply(t, game, commander)
			if !slices.Equal(ids, streetReplyIDs(shown)) || shown.GetGoodsList()[0].GetBuyCount() != 0 {
				t.Fatalf("purchase did not keep stock and mark sold: %v", shown)
			}
			rows, err := game.DB.ListShopPurchases(ctx, db.ListShopPurchasesParams{CommanderID: commander, Now: time.Now().Unix()})
			if err != nil || len(rows) != 1 || rows[0].ShopID != id || rows[0].Count != 1 {
				t.Fatalf("purchase record/expiry mismatch: %v %v", rows, err)
			}
			resetRows, err := game.DB.ListShopPurchases(ctx, db.ListShopPurchasesParams{CommanderID: commander, Now: nextExerciseReset(time.Now()).Unix()})
			if err != nil || len(resetRows) != 0 {
				t.Fatalf("purchase must expire exactly at the next refill: %v %v", resetRows, err)
			}
		}
		buy()
		outside := uint32(0)
		for candidate, row := range shopTemplate {
			if row.Genre == genreShoppingStreet && !slices.Contains(ids, candidate) {
				outside = candidate
				break
			}
		}
		if outside == 0 {
			t.Fatal("missing stock-outside candidate")
		}
		for _, refusedID := range []uint32{id, outside} {
			reply := streetBuyReply(t, game, commander, refusedID)
			if reply.GetResult() == 0 || len(reply.GetDropList()) != 0 {
				t.Fatalf("repeat/outside purchase accepted: %d %v", refusedID, reply)
			}
			assertState()
		}
		poorWallet, poorBag := streetWallet(t, game, players[1].ID), streetBag(t, game, players[1].ID)
		if reply := streetBuyReply(t, game, players[1].ID, id); reply.GetResult() == 0 || len(reply.GetDropList()) != 0 {
			t.Fatalf("unfunded purchase accepted: %v", reply)
		}
		if !maps.Equal(poorWallet, streetWallet(t, game, players[1].ID)) || !maps.Equal(poorBag, streetBag(t, game, players[1].ID)) {
			t.Fatal("refused payment changed resources or items")
		}
		for _, hour := range []int{12, 18, 24} {
			reset := startOfDay(time.Now()).Add(time.Duration(hour) * time.Hour)
			if first.GetNextFlashTime() != uint32(reset.Unix()) && hour == 12 {
				t.Fatalf("next flash does not match purchase reset: %v", first)
			}
			time.Sleep(reset.Sub(time.Now()))
			shown := streetReply(t, game, commander)
			if shown.GetNextFlashTime() != uint32(nextExerciseReset(time.Now()).Unix()) {
				t.Fatal("next flash changed semantics")
			}
			for _, row := range shown.GetGoodsList() {
				if row.GetBuyCount() != 1 {
					t.Fatalf("reset left sold stock: %v", row)
				}
			}
			counts, err := shopPurchases(ctx, game.DB.Queries, commander, time.Now())
			if err != nil || len(counts) != 0 {
				t.Fatalf("expired purchases still count: %v %v", counts, err)
			}
			if hour < 24 {
				if !slices.Equal(ids, streetReplyIDs(shown)) {
					t.Fatal("intraday refill changed inventory")
				}
				buy()
			} else {
				nextIDs := streetReplyIDs(shown)
				if slices.Equal(ids, nextIDs) {
					t.Fatal("midnight did not change inventory")
				}
				for _, oldID := range ids {
					if !slices.Contains(nextIDs, oldID) {
						if reply := streetBuyReply(t, game, commander, oldID); reply.GetResult() == 0 {
							t.Fatalf("yesterday-only item %d accepted", oldID)
						}
						assertState()
						break
					}
				}
			}
		}
	})
}

func TestStreetAdminRangeUsesDailyStock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		loadStreetFixture(t)
		for range 2 {
			var got [][2]uint32
			for _, row := range shopStreetGoods {
				got = append(got, row)
			}
			if !slices.Equal(got, streetGoods(time.Now())) {
				t.Fatal("admin adapter differs from daily stock")
			}
			board := streetBoard(AdminShop{}, nil, time.Now())
			if len(board) != 10 {
				t.Fatalf("admin board has %d rows", len(board))
			}
			for i, row := range board {
				if row.ID != got[i][0] || row.Price != uint32(shopTemplate[row.ID].ResourceNum) {
					t.Fatalf("admin board mismatch: %+v", row)
				}
			}
			for range shopStreetGoods { // early exit obeys the iterator contract
				break
			}
			time.Sleep(24 * time.Hour)
		}
	})
}

func TestStreetOtherShopsRegression(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, gamedata.Zone())
	// The monthly shop still spends core-data items, grants its box and keeps
	// its independent monthly limit, regardless of the daily street stock.
	const monthlyID = 10003
	monthly := activityShop[monthlyID]
	if monthly.CommodityType != dropTypeItem || monthly.ResourceCategory != dropTypeItem || monthly.NumLimit != 1 {
		t.Fatalf("unexpected monthly fixture: %+v", monthly)
	}
	if err := game.DB.AddItem(ctx, db.AddItemParams{CommanderID: player.ID, ItemID: monthly.ResourceType, Count: monthly.ResourceNum * 2}); err != nil {
		t.Fatal(err)
	}
	before := streetBag(t, game, player.ID)
	drops, err := claim(t, game, player.ID, func(tx *Tx) ([]*protobuf.DROPINFO, error) {
		return tx.buyMonthShopGoods(monthShopCore, monthlyID, 1, now)
	})
	if err != nil || !slices.Equal(dropsOf(drops), [][3]uint32{{monthly.CommodityType, monthly.CommodityID, monthly.Num}}) {
		t.Fatalf("monthly purchase: %v %v", drops, err)
	}
	after := streetBag(t, game, player.ID)
	if after[monthly.ResourceType] != before[monthly.ResourceType]-monthly.ResourceNum || after[monthly.CommodityID] != before[monthly.CommodityID]+monthly.Num {
		t.Fatalf("monthly payment/delivery: %v / %v", before, after)
	}
	if _, err := claim(t, game, player.ID, func(tx *Tx) ([]*protobuf.DROPINFO, error) {
		return tx.buyMonthShopGoods(monthShopCore, monthlyID, 1, now)
	}); !refused(err) || !maps.Equal(after, streetBag(t, game, player.ID)) {
		t.Fatalf("monthly repeat limit: %v", err)
	}

	// Exercise the real new-server handler against only an in-memory opened
	// activity and this test's synthetic database. No configuration file changes.
	openForTest(t, 8133)
	if err := game.DB.AddVirtualItem(ctx, db.AddVirtualItemParams{CommanderID: player.ID, ItemID: 66132, Amount: 500}); err != nil {
		t.Fatal(err)
	}
	beforeCurrency := walletPT(t, game, player.ID, 66132)
	beforeTickets := walletPT(t, game, player.ID, 66131)
	client := &connection.Client{CommanderID: player.ID}
	if err := game.handleNewServerShopShopping(client, &protobuf.CS_26043{
		ActId: proto.Uint32(8133), Goodsid: proto.Uint32(1002),
		Selected: []*protobuf.ACT_GOODS_BUY{{Itemid: proto.Uint32(66131), Count: proto.Uint32(1)}},
	}); err != nil {
		t.Fatal(err)
	}
	if walletPT(t, game, player.ID, 66132) != beforeCurrency-100 || walletPT(t, game, player.ID, 66131) != beforeTickets+1 {
		t.Fatal("new-server purchase did not spend 100 PT and deliver one ticket")
	}
	rows, err := game.DB.ListNewServerShopGoods(ctx, db.ListNewServerShopGoodsParams{CommanderID: player.ID, ActivityID: 8133})
	if err != nil || len(rows) != 1 || rows[0].GoodsID != 1002 || rows[0].Bought != 1 {
		t.Fatalf("new-server purchase record: %v %v", rows, err)
	}
}
