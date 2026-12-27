package game

import (
	"context"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// Patch 174: equip skin, exchange code, ship exp books, fleet rename.
type skins174 struct {
	g    *Game
	c    *connection.Client
	ship db.Ship
}

func skins174Fixture(t *testing.T) *skins174 {
	t.Helper()
	g, player, _ := fullManualFixture(t)
	ship, err := g.DB.CreateShip(t.Context(), db.CreateShipParams{
		CommanderID: player.ID, TemplateID: player.StarterShip, Level: 1,
		Energy: 150, Intimacy: 5000, MaxLevel: 100, CreatedAt: 1,
	})
	must(t, err)
	return &skins174{g: g, c: &connection.Client{CommanderID: player.ID}, ship: ship}
}

func (f *skins174) grant(t *testing.T, fn func(tx *Tx) error) {
	t.Helper()
	_, _, err := f.g.commit(context.Background(), f.c.CommanderID, fn)
	must(t, err)
}

func TestSkins174EquipSkin(t *testing.T) {
	f := skins174Fixture(t)
	template := ownableShips[f.ship.TemplateID]
	var fit, unfit uint32
	for id, skin := range equipSkins {
		ok := slices.ContainsFunc(template.slotTypes(1), func(kind uint32) bool {
			return slices.Contains(skin.EquipType, kind)
		})
		if ok && fit == 0 {
			fit = id
		}
		if !ok && unfit == 0 {
			unfit = id
		}
	}
	if fit == 0 || unfit == 0 {
		t.Fatalf("fit %d unfit %d", fit, unfit)
	}
	apply := func(shipID, pos, skin uint32) {
		t.Helper()
		must(t, f.g.handleShipEquipSkin(f.c, &protobuf.CS_12036{
			ShipId: proto.Uint32(shipID), Pos: proto.Uint32(pos), EquipSkinId: proto.Uint32(skin),
		}))
	}
	slot := func() db.ShipEquipment {
		t.Helper()
		slots, err := shipEquipments(t.Context(), f.g.DB.Queries, f.c.CommanderID, f.ship.ID)
		must(t, err)
		return slots[0]
	}
	// Unknown ship, bad pos, unfit skin, unowned fit skin, take off empty: refused.
	apply(999999, 1, fit)
	apply(f.ship.ID, 0, fit)
	apply(f.ship.ID, shipEquipSlots+1, fit)
	apply(f.ship.ID, 1, unfit)
	apply(f.ship.ID, 1, fit)
	apply(f.ship.ID, 1, 0)
	if got := slot().SkinID; got != 0 {
		t.Fatalf("refused skin applied %d", got)
	}
	f.grant(t, func(tx *Tx) error { return tx.AddEquipSkin(fit, 1) })
	apply(f.ship.ID, 1, fit)
	if got := slot().SkinID; got != fit {
		t.Fatalf("slot skin %d, want %d", got, fit)
	}
	// Take off returns it to the box; taking off again refused.
	apply(f.ship.ID, 1, 0)
	if got := slot().SkinID; got != 0 {
		t.Fatalf("slot skin after take-off %d", got)
	}
	apply(f.ship.ID, 1, 0)
	// Returned skin can be applied again.
	apply(f.ship.ID, 1, fit)
	if got := slot().SkinID; got != fit {
		t.Fatalf("re-applied skin %d", got)
	}
}

func TestSkins174ExchangeCode(t *testing.T) {
	f := skins174Fixture(t)
	// Unknown and empty codes refused, no redemption recorded.
	for _, key := range []string{"", "no-such-code-174"} {
		must(t, f.g.handleExchangeCode(f.c, &protobuf.CS_11508{Key: proto.String(key)}))
		used, err := f.g.DB.CountExchangeCodeRedemptions(t.Context(), db.CountExchangeCodeRedemptionsParams{
			CommanderID: f.c.CommanderID, Code: key,
		})
		must(t, err)
		if used != 0 {
			t.Fatalf("unknown code %q recorded", key)
		}
	}
	// A configured code works once (case-insensitive), then refused.
	var key string
	for code := range exchangeCodes {
		key = code
		break
	}
	if key == "" {
		t.Skip("no exchange code configured")
	}
	must(t, f.g.handleExchangeCode(f.c, &protobuf.CS_11508{Key: proto.String(key)}))
	used, err := f.g.DB.CountExchangeCodeRedemptions(t.Context(), db.CountExchangeCodeRedemptionsParams{
		CommanderID: f.c.CommanderID, Code: key,
	})
	must(t, err)
	if used != 1 {
		t.Fatalf("redemptions %d, want 1", used)
	}
	must(t, f.g.handleExchangeCode(f.c, &protobuf.CS_11508{Key: proto.String(key)}))
	used, err = f.g.DB.CountExchangeCodeRedemptions(t.Context(), db.CountExchangeCodeRedemptionsParams{
		CommanderID: f.c.CommanderID, Code: key,
	})
	must(t, err)
	if used != 1 {
		t.Fatalf("second redemption recorded %d", used)
	}
}

func TestSkins174ExpBooksRename(t *testing.T) {
	f := skins174Fixture(t)
	var bookID, per uint32
	for id, exp := range shipExpBooks {
		bookID, per = id, exp
		break
	}
	use := func(shipID uint32, books []*protobuf.ITEM_INFO) {
		t.Helper()
		must(t, f.g.handleUseShipExpBooks(f.c, &protobuf.CS_22011{
			ShipId: proto.Uint32(shipID), Books: books,
		}))
	}
	book := func(id, num uint32) []*protobuf.ITEM_INFO {
		return []*protobuf.ITEM_INFO{{Id: proto.Uint32(id), Num: proto.Uint32(num)}}
	}
	// Unknown ship, no books, unknown book, unowned book: refused.
	use(999999, book(bookID, 1))
	use(f.ship.ID, nil)
	use(f.ship.ID, book(999999, 1))
	use(f.ship.ID, book(bookID, 1))
	f.grant(t, func(tx *Tx) error { return tx.AddItem(bookID, 2) })
	before, err := f.g.DB.GetShip(t.Context(), db.GetShipParams{ID: f.ship.ID, CommanderID: f.c.CommanderID})
	must(t, err)
	use(f.ship.ID, book(bookID, 1))
	after, err := f.g.DB.GetShip(t.Context(), db.GetShipParams{ID: f.ship.ID, CommanderID: f.c.CommanderID})
	must(t, err)
	if after.Level <= before.Level && after.Exp <= before.Exp {
		t.Fatalf("exp book no gain %+v -> %+v (per %d)", before, after, per)
	}
	// Fleet rename: bad id/name refused, valid stored.
	must(t, f.g.handleRenameFleet(f.c, &protobuf.CS_12104{Id: proto.Uint32(0), Name: proto.String("fleet")}))
	must(t, f.g.handleRenameFleet(f.c, &protobuf.CS_12104{Id: proto.Uint32(1), Name: proto.String("x")}))
	must(t, f.g.DB.CreateFleet(t.Context(), db.CreateFleetParams{CommanderID: f.c.CommanderID, FleetID: 1, Name: ""}))
	must(t, f.g.handleRenameFleet(f.c, &protobuf.CS_12104{Id: proto.Uint32(1), Name: proto.String("my fleet")}))
	fleets, err := f.g.DB.ListFleets(t.Context(), f.c.CommanderID)
	must(t, err)
	found := false
	for _, fleet := range fleets {
		if fleet.FleetID == 1 {
			found = true
			if fleet.Name != "my fleet" {
				t.Fatalf("fleet name %q", fleet.Name)
			}
		}
	}
	if !found {
		t.Fatalf("fleets %+v", fleets)
	}
}
