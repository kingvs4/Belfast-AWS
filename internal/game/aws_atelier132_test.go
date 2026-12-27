package game

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// Patch 132: the Atelier (atelier.go) from its requests: CS_26051 the data,
// CS_26053 a synthesis, CS_26055 the buff slots; and the two uint32 wraps
// the patch fixes in CS_26053: used+times past the recipe's item_num, and a
// material in k circles costing k*times. The data: activity 50043 (type 88,
// time "stop", opened with openForTest); recipe 210 item_num -1, product
// material 21, circles 2100-2102 each taking 6, 9, 12, 15 or 18; recipe 350
// item_num 100, product item 15016, circle 3501 taking 7, 3502 and 3503 6
// or 9; STRENGTHEN materials 34 and 35, three benefit_buff levels each.
// Replies can't be read (the Client's buffer is private): the tests look at
// the materials, items, recipe uses and buff slots in the database.

const (
	at132Act    = 50043
	at132Free   = 210 // item_num -1
	at132Capped = 350 // item_num 100
)

// at132Composite sends CS_26053: items are circle, material pairs.
func at132Composite(g *Game, c *connection.Client, recipe, times uint32, items ...uint32) error {
	req := &protobuf.CS_26053{ActId: proto.Uint32(at132Act), RecipeId: proto.Uint32(recipe), Times: proto.Uint32(times)}
	for i := 0; i+1 < len(items); i += 2 {
		req.Items = append(req.Items, &protobuf.KVDATA{Key: proto.Uint32(items[i]), Value: proto.Uint32(items[i+1])})
	}
	return g.handleAtelierComposite(c, req)
}

// at132Buff sends CS_26055: slots are pos, item, num triples.
func at132Buff(g *Game, c *connection.Client, slots ...uint32) error {
	req := &protobuf.CS_26055{ActId: proto.Uint32(at132Act)}
	for i := 0; i+2 < len(slots); i += 3 {
		req.Slots = append(req.Slots, &protobuf.BUFF_SLOT{Pos: proto.Uint32(slots[i]), Itemid: proto.Uint32(slots[i+1]), Itemnum: proto.Uint32(slots[i+2])})
	}
	return g.handleAtelierRefreshBuff(c, req)
}

// at132Set makes the commander hold count of the material.
func at132Set(t *testing.T, g *Game, commander, item uint32, count uint64) {
	t.Helper()
	manualSQL(t, g, "DELETE FROM commander_atelier_items WHERE commander_id = ? AND item_id = ?", commander, item)
	manualSQL(t, g, "INSERT INTO commander_atelier_items (commander_id, item_id, count) VALUES (?, ?, ?)", commander, item, count)
}

// at132SetUsed makes the recipe used n times.
func at132SetUsed(t *testing.T, g *Game, commander, recipe, n uint32) {
	t.Helper()
	manualSQL(t, g, "DELETE FROM commander_atelier_recipes WHERE commander_id = ? AND recipe_id = ?", commander, recipe)
	manualSQL(t, g, "INSERT INTO commander_atelier_recipes (commander_id, recipe_id, used) VALUES (?, ?, ?)", commander, recipe, n)
}

// at132Used is how many times the recipe was synthesized.
func at132Used(t *testing.T, g *Game, commander, recipe uint32) uint32 {
	t.Helper()
	rows, err := g.DB.ListAtelierRecipes(context.Background(), commander)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.RecipeID == recipe {
			return row.Used
		}
	}
	return 0
}

// at132Slots is the buff slots as "pos:item x num" joined by spaces.
func at132Slots(t *testing.T, g *Game, commander uint32) string {
	t.Helper()
	rows, err := g.DB.ListAtelierSlots(context.Background(), commander)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, row := range rows {
		out = append(out, fmt.Sprintf("%d:%dx%d", row.Pos, row.ItemID, row.ItemNum))
	}
	return strings.Join(out, " ")
}

func at132Client(t *testing.T) (*Game, *connection.Client, uint32) {
	g, player, _ := fullManualFixture(t)
	manualSQL(t, g, "DELETE FROM commander_atelier_items WHERE commander_id = ?", player.ID)
	manualSQL(t, g, "DELETE FROM commander_atelier_recipes WHERE commander_id = ?", player.ID)
	manualSQL(t, g, "DELETE FROM commander_atelier_slots WHERE commander_id = ?", player.ID)
	return g, &connection.Client{CommanderID: player.ID}, player.ID
}

func TestAT132Data(t *testing.T) {
	fullManualFixture(t)
	if cfg, ok := activityConfigs[at132Act]; !ok || cfg.Type != activityTypeAtelier {
		t.Fatalf("activity %d: %+v", at132Act, cfg)
	}
	free, capped := atelierRecipes[at132Free], atelierRecipes[at132Capped]
	if free.ItemNum != -1 || !slices.Equal(free.ItemID, []uint32{dropTypeRyza, 21}) || !slices.Equal(free.RecipeCircle, []uint32{2100, 2101, 2102}) {
		t.Fatalf("recipe 210: %+v", free)
	}
	if capped.ItemNum != 100 || !slices.Equal(capped.ItemID, []uint32{dropTypeItem, 15016}) || !slices.Equal(capped.RecipeCircle, []uint32{3501, 3502, 3503}) {
		t.Fatalf("recipe 350: %+v", capped)
	}
	for _, tc := range []struct {
		recipe, circle, item uint32
		want                 bool
	}{
		{at132Free, 2100, 18, true}, {at132Free, 2101, 18, true}, {at132Free, 2102, 18, true},
		{at132Free, 2100, 6, true}, {at132Free, 2101, 9, true}, {at132Free, 2102, 12, true},
		{at132Free, 2100, 21, false}, // its own product
		{at132Free, 2100, 34, false},
		{at132Capped, 3501, 7, true}, {at132Capped, 3502, 6, true}, {at132Capped, 3503, 9, true},
		{at132Capped, 3501, 6, false},
	} {
		if got := atelierAccepts(atelierRecipes[tc.recipe], atelierCircles[tc.circle], tc.item); got != tc.want {
			t.Fatalf("recipe %d circle %d item %d: %v, want %v", tc.recipe, tc.circle, tc.item, got, tc.want)
		}
	}
	for _, id := range []uint32{34, 35} {
		if item := atelierItems[id]; item.Type != atelierItemStrengthen || item.buffs() != 3 || item.Version != 1 {
			t.Fatalf("material %d: %+v", id, item)
		}
	}
}

func TestAT132Closed(t *testing.T) {
	g, c, id := at132Client(t)
	at132Set(t, g, id, 18, 3)
	at132Set(t, g, id, 34, 5) // so only the activity refuses the buff slot
	// activity 50043 is "stop": refused, nothing spent
	must(t, at132Composite(g, c, at132Free, 1, 2100, 18, 2101, 18, 2102, 18))
	must(t, at132Buff(g, c, 1, 34, 1))
	must(t, g.handleAtelierRequest(c, &protobuf.CS_26051{ActId: proto.Uint32(at132Act)}))
	if h, p, u := atelierCount(t, g, id, 18), atelierCount(t, g, id, 21), at132Used(t, g, id, at132Free); h != 3 || p != 0 || u != 0 {
		t.Fatalf("closed: material 18 %d, product %d, used %d (want 3, 0, 0)", h, p, u)
	}
	if s := at132Slots(t, g, id); s != "" {
		t.Fatalf("closed: slots %q", s)
	}
	// opened: the same synthesis goes through, the data request answers
	openForTest(t, at132Act)
	must(t, g.handleAtelierRequest(c, &protobuf.CS_26051{ActId: proto.Uint32(at132Act)}))
	must(t, at132Composite(g, c, at132Free, 1, 2100, 18, 2101, 18, 2102, 18))
	if h, p, u := atelierCount(t, g, id, 18), atelierCount(t, g, id, 21), at132Used(t, g, id, at132Free); h != 0 || p != 1 || u != 1 {
		t.Fatalf("opened: material 18 %d, product %d, used %d (want 0, 1, 1)", h, p, u)
	}
	must(t, g.handleAtelierRequest(c, &protobuf.CS_26051{ActId: proto.Uint32(at132Act)}))
}

func TestAT132Composite(t *testing.T) {
	g, c, id := at132Client(t)
	openForTest(t, at132Act)
	check := func(name string, held, product, used uint32) {
		t.Helper()
		if h, p, u := atelierCount(t, g, id, 18), atelierCount(t, g, id, 21), at132Used(t, g, id, at132Free); h != held || p != product || u != used {
			t.Fatalf("%s: material 18 %d, product %d, used %d (want %d, %d, %d)", name, h, p, u, held, product, used)
		}
	}
	// one material in all three circles: 3 per synthesis
	at132Set(t, g, id, 18, 6)
	must(t, at132Composite(g, c, at132Free, 2, 2100, 18, 2101, 18, 2102, 18))
	check("twice", 0, 2, 2)

	at132Set(t, g, id, 18, 5)
	at132Set(t, g, id, 7, 1) // so only the circle refuses "not its circle"
	for name, req := range map[string][]uint32{
		"times 0":        {0, 2100, 18, 2101, 18, 2102, 18},
		"two circles":    {1, 2100, 18, 2101, 18},
		"four entries":   {1, 2100, 18, 2101, 18, 2102, 18, 2100, 18},
		"a circle twice": {1, 2100, 18, 2100, 18, 2102, 18},
		"not its circle": {1, 2100, 18, 2101, 18, 3501, 7},
		"own product":    {1, 2100, 21, 2101, 18, 2102, 18},
		"not taken":      {1, 2100, 34, 2101, 18, 2102, 18},
		"short":          {2, 2100, 18, 2101, 18, 2102, 18}, // 6 of 5
	} {
		must(t, at132Composite(g, c, at132Free, req[0], req[1:]...))
		check(name, 5, 2, 2)
	}
	must(t, at132Composite(g, c, 9999, 1, 2100, 18, 2101, 18, 2102, 18))
	check("unknown recipe", 5, 2, 2)
	if n := atelierCount(t, g, id, 7); n != 1 {
		t.Fatalf("material 7: %d, want 1", n)
	}

	// three materials, one each
	for _, m := range []uint32{6, 9, 12} {
		at132Set(t, g, id, m, 1)
	}
	must(t, at132Composite(g, c, at132Free, 1, 2100, 6, 2101, 9, 2102, 12))
	check("mixed", 5, 3, 3)
	for _, m := range []uint32{6, 9, 12} {
		if n := atelierCount(t, g, id, m); n != 0 {
			t.Fatalf("mixed: material %d left %d", m, n)
		}
	}
}

func TestAT132WrapsMaterials(t *testing.T) {
	g, c, id := at132Client(t)
	openForTest(t, at132Act)
	check := func(name string, held18, held6, product, used uint32) {
		t.Helper()
		if h, s, p, u := atelierCount(t, g, id, 18), atelierCount(t, g, id, 6), atelierCount(t, g, id, 21), at132Used(t, g, id, at132Free); h != held18 || s != held6 || p != product || u != used {
			t.Fatalf("%s: material 18 %d, 6 %d, product %d, used %d (want %d, %d, %d, %d)", name, h, s, p, u, held18, held6, product, used)
		}
	}
	// 18 in three circles, times 1431655766: 3*times is 2^32+2, before
	// patch 132 2 in uint32, 1431655766 of material 21 for 2 of 18
	at132Set(t, g, id, 18, 2)
	must(t, at132Composite(g, c, at132Free, 1431655766, 2100, 18, 2101, 18, 2102, 18))
	check("k=3", 2, 0, 0, 0)

	// 18 in two circles, times 2^31: 2*times wrapped to 0, the row of 18
	// (holding 0) took it
	at132Set(t, g, id, 18, 0)
	at132Set(t, g, id, 6, 1<<31)
	must(t, at132Composite(g, c, at132Free, 1<<31, 2100, 18, 2101, 18, 2102, 6))
	check("k=2", 0, 1<<31, 0, 0)

	// a normal synthesis still goes through
	at132Set(t, g, id, 18, 3)
	must(t, at132Composite(g, c, at132Free, 1, 2100, 18, 2101, 18, 2102, 18))
	check("normal", 0, 1<<31, 1, 1)
}

func TestAT132Limit(t *testing.T) {
	g, c, id := at132Client(t)
	openForTest(t, at132Act)
	base := mgs131Items(t, g, id, 15016)
	check := func(name string, held, items, used uint32) {
		t.Helper()
		for _, m := range []uint32{7, 6, 9} {
			if n := atelierCount(t, g, id, m); n != held {
				t.Fatalf("%s: material %d %d, want %d", name, m, n, held)
			}
		}
		if gi, u := mgs131Items(t, g, id, 15016), at132Used(t, g, id, at132Capped); gi != base+items || u != used {
			t.Fatalf("%s: +%d items, used %d (want +%d, %d)", name, gi-base, u, items, used)
		}
	}
	for _, m := range []uint32{7, 6, 9} {
		at132Set(t, g, id, m, 10)
	}
	at132SetUsed(t, g, id, at132Capped, 98)
	must(t, at132Composite(g, c, at132Capped, 3, 3501, 7, 3502, 6, 3503, 9))
	check("past the limit", 10, 0, 98)
	must(t, at132Composite(g, c, at132Capped, 2, 3501, 7, 3502, 6, 3503, 9))
	check("up to the limit", 8, 2, 100)
	must(t, at132Composite(g, c, at132Capped, 1, 3501, 7, 3502, 6, 3503, 9))
	check("after the limit", 8, 2, 100)

	// used 99, times 2^32-1: used+times wrapped to 98, under 100, before
	// patch 132
	for _, m := range []uint32{7, 6, 9} {
		at132Set(t, g, id, m, math.MaxUint32)
	}
	at132SetUsed(t, g, id, at132Capped, 99)
	must(t, at132Composite(g, c, at132Capped, math.MaxUint32, 3501, 7, 3502, 6, 3503, 9))
	check("wraps", math.MaxUint32, 2, 99)
	must(t, at132Composite(g, c, at132Capped, 1, 3501, 7, 3502, 6, 3503, 9))
	check("the last one", math.MaxUint32-1, 3, 100)
}

func TestAT132Buff(t *testing.T) {
	g, c, id := at132Client(t)
	openForTest(t, at132Act)
	at132Set(t, g, id, 34, 5)
	at132Set(t, g, id, 35, 1)
	at132Set(t, g, id, 18, 5)
	must(t, at132Buff(g, c, 1, 34, 2, 3, 35, 1))
	const set = "1:34x2 3:35x1"
	if s := at132Slots(t, g, id); s != set {
		t.Fatalf("set: %q", s)
	}
	for name, slots := range map[string][]uint32{
		"pos 0":           {0, 34, 1},
		"pos 6":           {6, 34, 1},
		"a pos twice":     {1, 34, 1, 1, 35, 1},
		"an item twice":   {1, 34, 1, 2, 34, 1},
		"not strengthen":  {1, 18, 1},
		"unknown item":    {1, 99999, 1},
		"num 0":           {1, 34, 0},
		"past its levels": {1, 34, 4}, // 3 levels, 5 held
		"past held":       {1, 35, 2}, // 1 held
		"six slots":       {1, 34, 1, 2, 35, 1, 3, 34, 1, 4, 35, 1, 5, 34, 1, 6, 35, 1},
	} {
		must(t, at132Buff(g, c, slots...))
		if s := at132Slots(t, g, id); s != set {
			t.Fatalf("%s: %q, want %q", name, s, set)
		}
	}
	must(t, at132Buff(g, c, 2, 35, 1, 5, 34, 3))
	if s := at132Slots(t, g, id); s != "2:35x1 5:34x3" {
		t.Fatalf("replaced: %q", s)
	}
	must(t, at132Buff(g, c))
	if s := at132Slots(t, g, id); s != "" {
		t.Fatalf("cleared: %q", s)
	}
	// the materials stay held
	if a, b := atelierCount(t, g, id, 34), atelierCount(t, g, id, 35); a != 5 || b != 1 {
		t.Fatalf("held: 34 %d, 35 %d", a, b)
	}
	must(t, g.handleAtelierRequest(c, &protobuf.CS_26051{ActId: proto.Uint32(at132Act)}))
}
