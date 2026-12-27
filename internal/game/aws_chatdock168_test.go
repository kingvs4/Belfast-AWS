package game

import (
	"context"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// Patch 168: world chat, player report, limit break, cognitive awakening.
type chatdock168 struct {
	g *Game
	c *connection.Client
}

func chatdock168Fixture(t *testing.T) *chatdock168 {
	t.Helper()
	g, player, _ := fullManualFixture(t)
	return &chatdock168{g: g, c: &connection.Client{CommanderID: player.ID}}
}

func (f *chatdock168) gold(t *testing.T) uint32 {
	t.Helper()
	return resourceAmount(t, f.g, f.c.CommanderID, ResourceGold)
}

func (f *chatdock168) items(t *testing.T, id uint32) uint32 {
	t.Helper()
	rows, err := f.g.DB.ListItems(t.Context(), f.c.CommanderID)
	must(t, err)
	for _, row := range rows {
		if row.ItemID == id {
			return row.Count
		}
	}
	return 0
}

func (f *chatdock168) grant(t *testing.T, fn func(tx *Tx) error) {
	t.Helper()
	_, _, err := f.g.commit(context.Background(), f.c.CommanderID, fn)
	must(t, err)
}

// setGold leaves the commander holding exactly amount gold.
func (f *chatdock168) setGold(t *testing.T, amount uint32) {
	t.Helper()
	current := f.gold(t)
	switch {
	case current < amount:
		f.grant(t, func(tx *Tx) error { return tx.AddResource(ResourceGold, amount-current) })
	case current > amount:
		f.grant(t, func(tx *Tx) error { return tx.SpendResource(ResourceGold, current-amount) })
	}
	if got := f.gold(t); got != amount {
		t.Fatalf("gold %d, want %d", got, amount)
	}
}

func (f *chatdock168) mkShip(t *testing.T, template, level, maxLevel uint32) db.Ship {
	t.Helper()
	ship, err := f.g.DB.CreateShip(context.Background(), db.CreateShipParams{
		CommanderID: f.c.CommanderID, TemplateID: template, Level: level,
		Energy: 150, Intimacy: 5000, MaxLevel: maxLevel, CreatedAt: 1,
	})
	must(t, err)
	return ship
}

func (f *chatdock168) ship(t *testing.T, id uint32) (db.Ship, bool) {
	t.Helper()
	ship, err := f.g.DB.GetShip(context.Background(), db.GetShipParams{
		ID: id, CommanderID: f.c.CommanderID,
	})
	return ship, err == nil
}

func TestChat168WorldAndReport(t *testing.T) {
	f := chatdock168Fixture(t)
	chat := func(c *connection.Client, content string) error {
		return f.g.handleWorldChat(c, &protobuf.CS_50102{
			Type: proto.Uint32(1), Content: proto.String(content),
		})
	}
	unknown := &connection.Client{CommanderID: 999999}
	// Empty world chat is dropped before the sender is even looked up.
	must(t, chat(unknown, ""))
	// A non-empty message from an unknown sender is an error, not a drop.
	if err := chat(unknown, "hello"); err == nil {
		t.Fatal("world chat from unknown commander accepted")
	}
	// Nobody online: the message goes nowhere and still succeeds.
	must(t, chat(f.c, "hello"))
	// The sender online in its own room receives its own message.
	f.g.online.mu.Lock()
	if f.g.online.clients == nil {
		f.g.online.clients = map[uint32]*connection.Client{}
	}
	f.g.online.clients[f.c.CommanderID] = f.c
	f.g.online.mu.Unlock()
	must(t, chat(f.c, "hello room"))
	// A stale online entry with no commander row breaks the broadcast,
	// but an empty message is still dropped first.
	f.g.online.mu.Lock()
	f.g.online.clients[999999] = unknown
	f.g.online.mu.Unlock()
	if err := chat(f.c, "hello"); err == nil {
		t.Fatal("world chat past a stale online entry accepted")
	}
	must(t, chat(f.c, ""))
	f.g.online.mu.Lock()
	delete(f.g.online.clients, 999999)
	delete(f.g.online.clients, f.c.CommanderID)
	f.g.online.mu.Unlock()

	// Reporting a player only logs and replies: unknown ids and empty
	// fields are answered the same way, nothing is stored.
	for _, req := range []*protobuf.CS_50111{
		{Id: proto.Uint32(999999), Info: proto.String("spam"), Content: proto.String("hello")},
		{Id: proto.Uint32(0), Info: proto.String(""), Content: proto.String("")},
	} {
		must(t, f.g.handleReportPlayer(f.c, req))
	}
}

func TestDock168LimitBreak(t *testing.T) {
	f := chatdock168Fixture(t)
	breakout, ok := breakouts[101171]
	if !ok || breakout.BreakoutID == 0 || breakout.UseCharNum != 1 {
		t.Fatalf("breakout for 101171 %+v", breakout)
	}
	breakStar := func(ship uint32, materials ...uint32) {
		t.Helper()
		must(t, f.g.handleUpgradeStar(f.c, &protobuf.CS_12027{
			ShipId: proto.Uint32(ship), MaterialIdList: materials,
		}))
	}
	unchanged := func(ship db.Ship, gold uint32, materials ...db.Ship) {
		t.Helper()
		got, exists := f.ship(t, ship.ID)
		if !exists || got.TemplateID != ship.TemplateID {
			t.Fatalf("ship %d template %d exists %v, want %d", ship.ID, got.TemplateID, exists, ship.TemplateID)
		}
		if f.gold(t) != gold {
			t.Fatalf("gold %d, want %d", f.gold(t), gold)
		}
		for _, material := range materials {
			if _, exists := f.ship(t, material.ID); !exists {
				t.Fatalf("material %d consumed by a refused limit break", material.ID)
			}
		}
	}

	mat1 := f.mkShip(t, 101171, 1, 100)
	mat2 := f.mkShip(t, 101171, 1, 100)
	wrongGroup := f.mkShip(t, 101374, 1, 100)
	if shipGroup(wrongGroup.TemplateID) == shipGroup(101171) {
		t.Fatal("wrong-group material is in the same group")
	}
	f.setGold(t, breakout.UseGold)

	// Unknown ship, a ship below the breakout level, the wrong number of
	// materials, a material of another group and the ship itself are all
	// refused without taking gold or materials.
	breakStar(999999, mat1.ID)
	young := f.mkShip(t, 101171, breakout.Level-1, 100)
	breakStar(young.ID, mat1.ID)
	unchanged(young, breakout.UseGold, mat1, mat2)

	ship := f.mkShip(t, 101171, breakout.Level, 100)
	breakStar(ship.ID)
	breakStar(ship.ID, mat1.ID, mat2.ID)
	breakStar(ship.ID, wrongGroup.ID)
	breakStar(ship.ID, ship.ID)
	unchanged(ship, breakout.UseGold, mat1, mat2, wrongGroup)

	// One coin short: refused, nothing taken.
	f.setGold(t, breakout.UseGold-1)
	breakStar(ship.ID, mat1.ID)
	unchanged(ship, breakout.UseGold-1, mat1)

	// Exactly enough at exactly the breakout level: the template moves
	// to the breakout id, the material is consumed, the gold is taken.
	f.setGold(t, breakout.UseGold)
	breakStar(ship.ID, mat1.ID)
	got, exists := f.ship(t, ship.ID)
	if !exists || got.TemplateID != breakout.BreakoutID {
		t.Fatalf("after limit break template %d exists %v, want %d", got.TemplateID, exists, breakout.BreakoutID)
	}
	if _, exists := f.ship(t, mat1.ID); exists {
		t.Fatal("material survived the limit break")
	}
	if f.gold(t) != 0 {
		t.Fatalf("gold %d after limit break, want 0", f.gold(t))
	}
	// The next star needs a higher level than this ship has.
	f.setGold(t, breakout.UseGold)
	breakStar(ship.ID, mat2.ID)
	got, _ = f.ship(t, ship.ID)
	if got.TemplateID != breakout.BreakoutID {
		t.Fatalf("second limit break moved template to %d", got.TemplateID)
	}
	if _, exists := f.ship(t, mat2.ID); !exists {
		t.Fatal("material consumed by a refused second limit break")
	}
}

func TestDock168Awakening(t *testing.T) {
	f := chatdock168Fixture(t)
	awaken := func(ship uint32) {
		t.Helper()
		must(t, f.g.handleUpgradeMaxLevel(f.c, &protobuf.CS_12038{ShipId: proto.Uint32(ship)}))
	}
	// 101174 is the full-star template: it keeps exp past its max level.
	if !shipLevelings[101174].accumulate || shipLevelings[101171].accumulate {
		t.Fatal("accumulate flags for 101171/101174 changed")
	}
	cost, priced := awakeningCost(db.Ship{TemplateID: 101174, MaxLevel: 100})
	if !priced || len(cost) != 2 {
		t.Fatalf("awakening cost at 100 %v priced %v", cost, priced)
	}
	var goldCost, itemID, itemCost uint32
	for _, row := range cost {
		switch row[0] {
		case dropTypeResource:
			if row[1] != ResourceGold {
				t.Fatalf("awakening resource cost %v", row)
			}
			goldCost = row[2]
		case dropTypeItem:
			itemID, itemCost = row[1], row[2]
		default:
			t.Fatalf("awakening cost row %v", row)
		}
	}
	if goldCost == 0 || itemID == 0 || itemCost == 0 {
		t.Fatalf("awakening cost gold %d item %d x%d", goldCost, itemID, itemCost)
	}

	// Unknown ship, a ship that keeps no exp past its max level, a ship
	// below its max level and a ship at the last level limit are refused.
	awaken(999999)
	for _, ship := range []db.Ship{
		f.mkShip(t, 101171, 100, 100),
		f.mkShip(t, 101174, 99, 100),
		f.mkShip(t, 101174, shipConfigMaxLevel, shipConfigMaxLevel),
	} {
		awaken(ship.ID)
		got, exists := f.ship(t, ship.ID)
		if !exists || got.MaxLevel != ship.MaxLevel || got.Level != ship.Level {
			t.Fatalf("refused awakening changed ship %+v to %+v", ship, got)
		}
	}

	ship := f.mkShip(t, 101174, 100, 100)
	// One item short: refused, gold and items untouched.
	f.setGold(t, goldCost)
	f.grant(t, func(tx *Tx) error { return tx.AddItem(itemID, itemCost-1) })
	awaken(ship.ID)
	got, _ := f.ship(t, ship.ID)
	if got.MaxLevel != 100 || f.gold(t) != goldCost || f.items(t, itemID) != itemCost-1 {
		t.Fatalf("short awakening: max %d gold %d items %d", got.MaxLevel, f.gold(t), f.items(t, itemID))
	}
	// Exactly enough: max level rises to the next limit, costs are taken.
	f.grant(t, func(tx *Tx) error { return tx.AddItem(itemID, 1) })
	awaken(ship.ID)
	got, _ = f.ship(t, ship.ID)
	if got.MaxLevel != 105 || got.Level != 100 {
		t.Fatalf("after awakening level %d max %d, want 100/105", got.Level, got.MaxLevel)
	}
	if f.gold(t) != 0 || f.items(t, itemID) != 0 {
		t.Fatalf("after awakening gold %d items %d, want 0/0", f.gold(t), f.items(t, itemID))
	}
	// Below the new max level it cannot awaken again.
	awaken(ship.ID)
	got, _ = f.ship(t, ship.ID)
	if got.MaxLevel != 105 {
		t.Fatalf("second awakening raised max level to %d", got.MaxLevel)
	}
}
