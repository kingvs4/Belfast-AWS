package game

import (
	"context"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// Card D, P4 / P5 (2026-12-06): the cases that use the new functions
// directly, so they can't run against the old code (their end-to-end twins
// are in dactfix_test.go).

// The mapping is narrow: other tasks, other resources, and a shop priced in a
// player resource (the earlier periods) are paid as the table says.
func TestNewServerTaskDropsOnlyMapTheShopPeriod(t *testing.T) {
	newServerShopFixture(t)
	now := time.Now()
	table := [][]uint32{{1, 660, 500}, {1, 1, 7}, {2, 15003, 2}}
	if got := newServerTaskDrops(1, table, now); !slices.EqualFunc(got, table, slices.Equal[[]uint32]) {
		t.Fatalf("a task of the main story changed its drops: %v", got)
	}
	id := nsID(t, 56802)
	got := newServerTaskDrops(id, table, now)
	if !slices.Equal(got[0], []uint32{8, 66132, 500}) || !slices.Equal(got[1], table[1]) || !slices.Equal(got[2], table[2]) {
		t.Fatalf("new server task drops %v", got)
	}
	if !slices.Equal(table[0], []uint32{1, 660, 500}) {
		t.Fatal("the task table's drops were modified")
	}
	// the shop priced in a player resource: nothing to map
	shop := newServerShopGoods[activityTypeNewServerShop]
	saved := map[uint32]newServerGoods{}
	for goods, row := range shop {
		saved[goods] = row
		row.ResourceCategory, row.ResourceType = dropTypeResource, 660
		shop[goods] = row
	}
	t.Cleanup(func() { maps.Copy(shop, saved) })
	if got := newServerTaskDrops(id, table, now); !slices.EqualFunc(got, table, slices.Equal[[]uint32]) {
		t.Fatalf("a shop priced in a resource still mapped: %v", got)
	}
}


// "and survives" (35 of the 70 tasks) needs the ship alive; the others only
// need it in the fleet; another ship or another boss doesn't count.
func TestShipBossEventsSurvivalAndMatching(t *testing.T) {
	g, p, _, _, _ := shipBossFixture(t, 805031)
	ctx := context.Background()
	mk := func(template uint32) db.Ship {
		ship, err := g.DB.CreateShip(ctx, NewShip(p.ID, template))
		if err != nil {
			t.Fatal(err)
		}
		return ship
	}
	arizona, other := mk(805034), mk(803021) // 805034 is the fourth form of 20177's ship
	ships := map[uint32]db.Ship{arizona.ID: arizona, other.ID: other}
	stats := func(hp, otherHP uint32) []*protobuf.STATISTICSINFO {
		return []*protobuf.STATISTICSINFO{{ShipId: &arizona.ID, HpRest: &hp}, {ShipId: &other.ID, HpRest: &otherHP}}
	}
	if _, err := acceptTasks(ctx, g.DB.Queries, p.ID, []uint32{20177, 27296, 20178, 27297}, uint32(time.Now().Unix())); err != nil {
		t.Fatal(err)
	}
	run := func(boss uint32, events []TaskEvent) {
		t.Helper()
		if _, _, err := g.commit(ctx, p.ID, func(tx *Tx) error { tx.event(events...); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	progress := func() map[uint32]uint32 {
		out := map[uint32]uint32{}
		for _, id := range []uint32{20177, 27296, 20178, 27297} {
			out[id] = fixtureTask(t, g, p.ID, id).Progress
		}
		return out
	}
	// Arizona went down (hp 0), the other ship is alive: Arizona's plain task
	// counts and its "and survive" one doesn't; the other ship's both do
	run(1811213, shipBossEvents(1811213, stats(0, 100), ships))
	if got := progress(); got[20177] != 1 || got[27296] != 0 || got[20178] != 1 || got[27297] != 1 {
		t.Fatalf("dead ships: %v", got)
	}
	// another battle with the ships alive: the survival tasks count now
	run(1811213, shipBossEvents(1811213, stats(1, 1), ships))
	if got := progress(); got[27296] != 1 || got[27297] != 1 {
		t.Fatalf("surviving ships: %v", got)
	}
	// another boss that is none of the tasks' (the 1991213 of 10000553): no change
	if _, err := acceptTasks(ctx, g.DB.Queries, p.ID, []uint32{19653}, uint32(time.Now().Unix())); err != nil {
		t.Fatal(err)
	}
	before := progress()
	run(1991213, shipBossEvents(1991213, stats(1, 1), ships))
	if got := progress(); !maps.Equal(got, before) || fixtureTask(t, g, p.ID, 19653).Progress != 0 {
		t.Fatalf("another boss moved tasks: %v -> %v", before, got)
	}
	// two ships of one template are one event
	twin := mk(805034)
	ships[twin.ID] = twin
	hp := uint32(5)
	events := shipBossEvents(1811213, append(stats(1, 1), &protobuf.STATISTICSINFO{ShipId: &twin.ID, HpRest: &hp}), ships)
	if len(events) != 2 || !slices.ContainsFunc(events, func(e TaskEvent) bool { return e.TargetType == 805034 && e.Survived }) {
		t.Fatalf("events %+v", events)
	}
	// a ship that isn't the commander's is ignored
	stranger := uint32(99999999)
	if got := shipBossEvents(1811213, []*protobuf.STATISTICSINFO{{ShipId: &stranger, HpRest: &hp}}, ships); len(got) != 0 {
		t.Fatalf("a stranger's ship counted: %+v", got)
	}
}
