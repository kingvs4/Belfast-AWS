package game

import (
	"context"
	"strconv"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// Patch 171: dorm visitor, ship exp, ship exit, pop events, intimacy,
// money, put furniture, rename, buy furniture.
type dorm171 struct {
	g *Game
	c *connection.Client
}

func dorm171Fixture(t *testing.T) *dorm171 {
	t.Helper()
	g, player, _ := fullManualFixture(t)
	return &dorm171{g: g, c: &connection.Client{CommanderID: player.ID}}
}

func (f *dorm171) state(t *testing.T) db.CommanderDorm {
	t.Helper()
	state, err := dormState(t.Context(), f.g.DB.Queries, f.c.CommanderID, time.Now().Unix())
	must(t, err)
	return state
}

func (f *dorm171) grant(t *testing.T, fn func(tx *Tx) error) {
	t.Helper()
	_, _, err := f.g.commit(context.Background(), f.c.CommanderID, fn)
	must(t, err)
}

func (f *dorm171) money(t *testing.T) uint32 {
	t.Helper()
	return resourceAmount(t, f.g, f.c.CommanderID, ResourceDormMoney)
}

func (f *dorm171) mkShip(t *testing.T) db.Ship {
	t.Helper()
	ship, err := f.g.DB.CreateShip(context.Background(), db.CreateShipParams{
		CommanderID: f.c.CommanderID, TemplateID: 101171, Level: 1,
		Energy: 150, Intimacy: 5000, MaxLevel: 100, CreatedAt: 1,
	})
	must(t, err)
	return ship
}

func (f *dorm171) dormShips(t *testing.T) []db.DormShip {
	t.Helper()
	ships, err := f.g.DB.ListDormShips(t.Context(), f.c.CommanderID)
	must(t, err)
	return ships
}

func (f *dorm171) owned(t *testing.T, id uint32) uint32 {
	t.Helper()
	rows, err := f.g.DB.ListFurniture(t.Context(), f.c.CommanderID)
	must(t, err)
	for _, row := range rows {
		if row.FurnitureID == id {
			return row.Count
		}
	}
	return 0
}

func TestDorm171RenameVisitorExp(t *testing.T) {
	f := dorm171Fixture(t)
	if got := f.state(t); got.Level != 1 || got.FloorNum != 1 || got.Name != "" {
		t.Fatalf("initial dorm %+v", got)
	}
	// Empty rename refused, name unchanged.
	must(t, f.g.handleDormRename(f.c, &protobuf.CS_19016{Name: proto.String("")}))
	if got := f.state(t).Name; got != "" {
		t.Fatalf("empty rename stored %q", got)
	}
	must(t, f.g.handleDormRename(f.c, &protobuf.CS_19016{Name: proto.String("my dorm")}))
	if got := f.state(t).Name; got != "my dorm" {
		t.Fatalf("rename stored %q", got)
	}
	// Visitor view and ship-exp settlement succeed with nobody training.
	must(t, f.g.handleBackyardVisitor(f.c, &protobuf.CS_19024{}))
	must(t, f.g.handleDormShipExp(f.c, &protobuf.CS_19026{Type: proto.Uint32(0)}))
	if ships := f.dormShips(t); len(ships) != 0 {
		t.Fatalf("dorm ships %+v", ships)
	}
}

func TestDorm171BuyPutFurniture(t *testing.T) {
	f := dorm171Fixture(t)
	// Cheapest always-on-sale dorm-money piece, chosen by condition.
	var id, price uint32
	for goodsID, goods := range furnitureShop {
		if p, ok := goods.price(ResourceDormMoney, time.Now()); ok && (id == 0 || p < price) {
			id, price = goodsID, p
		}
	}
	if id == 0 {
		t.Fatal("no buyable furniture")
	}
	buy := func(ids []uint32, currency uint32) {
		t.Helper()
		must(t, f.g.handleBuyFurniture(f.c, &protobuf.CS_19006{
			FurnitureId: ids, Currency: proto.Uint32(currency),
		}))
	}
	// Empty list, unknown piece, wrong currency and no money: refused.
	buy(nil, ResourceDormMoney)
	buy([]uint32{999999999}, ResourceDormMoney)
	buy([]uint32{id}, 999999)
	buy([]uint32{id}, ResourceDormMoney)
	if got := f.owned(t, id); got != 0 {
		t.Fatalf("refused buys granted %d", got)
	}
	f.grant(t, func(tx *Tx) error { return tx.AddResource(ResourceDormMoney, price) })
	buy([]uint32{id}, ResourceDormMoney)
	if got := f.owned(t, id); got != 1 {
		t.Fatalf("owned %d, want 1", got)
	}
	if got := f.money(t); got != 0 {
		t.Fatalf("money left %d, want 0", got)
	}
	// Put owned piece on floor 1: stored. Unowned piece and floor 2: refused.
	put := func(floor uint32, piece string) {
		t.Helper()
		must(t, f.g.handlePutFurniture(f.c, &protobuf.CS_19008{
			Floor:            proto.Uint32(floor),
			FurniturePutList: []*protobuf.FURNITUREPUTINFO{{Id: proto.String(piece), X: proto.Uint32(0), Y: proto.Uint32(0), Dir: proto.Uint32(1), Parent: proto.Uint64(0), ShipId: proto.Uint32(0)}},
		}))
	}
	layouts, err := floorLayouts(t.Context(), f.g.DB.Queries, f.c.CommanderID)
	must(t, err)
	before := len(layouts)
	put(1, strconv.Itoa(int(id)))
	layouts, err = floorLayouts(t.Context(), f.g.DB.Queries, f.c.CommanderID)
	must(t, err)
	if len(layouts) != before+1 || layouts[1] == nil || len(layouts[1].GetFurniturePutList()) != 1 {
		t.Fatalf("layouts after put %+v", layouts)
	}
	put(2, strconv.Itoa(int(id)))
	put(1, "999999999")
	put(0, strconv.Itoa(int(id)))
	layouts, err = floorLayouts(t.Context(), f.g.DB.Queries, f.c.CommanderID)
	must(t, err)
	if len(layouts) != before+1 {
		t.Fatalf("refused puts stored %+v", layouts)
	}
}

func TestDorm171ShipPopHarvestExit(t *testing.T) {
	f := dorm171Fixture(t)
	ship := f.mkShip(t)
	// Exit / harvest for a ship not in the dorm is refused.
	must(t, f.g.handleDormShipExit(f.c, &protobuf.CS_19004{ShipId: proto.Uint32(ship.ID)}))
	must(t, f.g.handleDormIntimacy(f.c, &protobuf.CS_19011{Id: proto.Uint32(ship.ID)}))
	must(t, f.g.handleDormMoney(f.c, &protobuf.CS_19013{Id: proto.Uint32(0)}))
	must(t, f.g.handleDormMoney(f.c, &protobuf.CS_19013{Id: proto.Uint32(ship.ID)}))
	// Harvest-all with empty dorm succeeds and grants nothing.
	must(t, f.g.handleDormIntimacy(f.c, &protobuf.CS_19011{Id: proto.Uint32(0)}))
	if got := f.money(t); got != 0 {
		t.Fatalf("empty harvest granted %d", got)
	}
	// Put ship in training directly, with popped coins/affection waiting.
	now := time.Now().Unix()
	f.grant(t, func(tx *Tx) error {
		if err := tx.AddDormShip(tx.ctx, db.AddDormShipParams{
			ShipID: ship.ID, CommanderID: tx.commanderID, Floor: dormFloorTrain, PopAt: now + 3600,
		}); err != nil {
			return err
		}
		return tx.SetDormShipPop(tx.ctx, db.SetDormShipPopParams{
			PopIcon: 7, PopIntimacy: 3, PopAt: now + 3600,
			ShipID: ship.ID, CommanderID: tx.commanderID,
		})
	})
	// Pop events before PopAt: waiting amounts stay.
	must(t, f.g.handleDormPopEvents(f.c, &protobuf.CS_19009{}))
	if ships := f.dormShips(t); len(ships) != 1 || ships[0].PopIcon != 7 || ships[0].PopIntimacy != 3 {
		t.Fatalf("pop before time %+v", ships)
	}
	// Harvest by money entry: coins to dorm money, affection to ship, cleared.
	must(t, f.g.handleDormMoney(f.c, &protobuf.CS_19013{Id: proto.Uint32(ship.ID)}))
	if got := f.money(t); got != 7 {
		t.Fatalf("harvested money %d, want 7", got)
	}
	after, err := f.g.DB.GetShip(t.Context(), db.GetShipParams{ID: ship.ID, CommanderID: f.c.CommanderID})
	must(t, err)
	if after.Intimacy != ship.Intimacy+3 {
		t.Fatalf("intimacy %d, want %d", after.Intimacy, ship.Intimacy+3)
	}
	if ships := f.dormShips(t); ships[0].PopIcon != 0 || ships[0].PopIntimacy != 0 {
		t.Fatalf("pop not cleared %+v", ships)
	}
	// Second harvest grants nothing more.
	must(t, f.g.handleDormIntimacy(f.c, &protobuf.CS_19011{Id: proto.Uint32(ship.ID)}))
	if got := f.money(t); got != 7 {
		t.Fatalf("second harvest money %d", got)
	}
	// Exit removes the ship; exiting again refused.
	must(t, f.g.handleDormShipExit(f.c, &protobuf.CS_19004{ShipId: proto.Uint32(ship.ID)}))
	if ships := f.dormShips(t); len(ships) != 0 {
		t.Fatalf("after exit %+v", ships)
	}
	must(t, f.g.handleDormShipExit(f.c, &protobuf.CS_19004{ShipId: proto.Uint32(ship.ID)}))
}
