package game

import (
	"maps"
	"slices"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// Patch 151: the rest of island_inventory.go: CS_21006
// handleIslandOverflow, CS_21014 handleIslandConvert, CS_21026
// handleIslandUseItem and CS_21066 handleIslandExchange, never called by a
// test so far. No change to the game code. Replies can't be read: the
// stored warehouse, overflow list and season points are read back, a
// refused request must leave them as they were (UseItem is always refused,
// so its test only checks nothing changes). The items are picked from the
// real tables (every material takes one slot: group_max is 0 for all).

// il151State is the stored island's warehouse, overflow list and season
// points.
type il151State struct {
	items, overflow map[uint32]uint32
	pt              uint32
}

func il151Read(t *testing.T, g *Game, c *connection.Client) il151State {
	t.Helper()
	state := is146Island(t, g, c)
	overflow := map[uint32]uint32{}
	for _, item := range state.private().GetItemListCache() {
		if item.GetNum() > 0 {
			overflow[item.GetId()] += item.GetNum()
		}
	}
	return il151State{is146Items(state), overflow, state.private().GetSeason().GetPt()}
}

func il151Same(t *testing.T, what string, g *Game, c *connection.Client, want il151State) {
	t.Helper()
	got := il151Read(t, g, c)
	if got.pt != want.pt || !sameItems(got.items, want.items) || !sameItems(got.overflow, want.overflow) {
		t.Fatalf("%s: items %v overflow %v pt %d; want items %v overflow %v pt %d",
			what, got.items, got.overflow, got.pt, want.items, want.overflow, want.pt)
	}
}

// il151Store replaces the warehouse with items and the overflow list with
// cache (id, count pairs, in that order).
func il151Store(t *testing.T, g *Game, c *connection.Client, items map[uint32]uint32, cache ...[2]uint32) {
	t.Helper()
	il150Set(t, g, c, func(_ *protobuf.PB_ISLAND_PUBLIC, state *islandState) {
		private := state.private()
		private.ItemList = nil
		for _, id := range slices.Sorted(maps.Keys(items)) {
			state.addIslandItem(id, items[id])
		}
		private.ItemListCache = nil
		for _, entry := range cache {
			private.ItemListCache = append(private.ItemListCache, &protobuf.PB_ISLAND_ITEM{Id: proto.Uint32(entry[0]), Num: proto.Uint32(entry[1])})
		}
	})
}

// il151Materials is every material taking one slot, by id.
func il151Materials() []uint32 {
	var ids []uint32
	for id, config := range islandItems {
		if config.Type == islandItemMaterial && config.GroupMax == 0 {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

func TestIL151Overflow(t *testing.T) {
	g, c := il150Fixture(t)
	overflow := func() { t.Helper(); must(t, g.handleIslandOverflow(c, &protobuf.CS_21006{})) }
	capacity := is146Island(t, g, c).islandCapacity()
	if capacity < 2 {
		t.Fatalf("warehouse capacity %d", capacity)
	}
	// low is rarity 1; highA < highB are rarity 2; fillers take all the
	// slots but one
	var low, highA, highB uint32
	var fillers []uint32
	for _, id := range il151Materials() {
		switch rarity := islandItems[id].Rarity; {
		case rarity == 1 && low == 0:
			low = id
		case rarity == 2 && highA == 0:
			highA = id
		case rarity == 2 && highB == 0:
			highB = id
		default:
			if uint32(len(fillers)) < capacity-1 {
				fillers = append(fillers, id)
			}
		}
	}
	var free uint32 // an item taking no slot
	for _, id := range slices.Sorted(maps.Keys(islandItems)) {
		if islandSlots(id, 1) == 0 {
			free = id
			break
		}
	}
	if low == 0 || highB == 0 || free == 0 || uint32(len(fillers)) != capacity-1 {
		t.Fatalf("materials: low %d high %d %d free %d fillers %d of %d", low, highA, highB, free, len(fillers), capacity-1)
	}
	warehouse := map[uint32]uint32{}
	for _, id := range fillers {
		warehouse[id] = 1
	}
	warehouse[fillers[0]] = 2

	// one slot free: the higher rarity first, then the lower id; an item
	// already in the warehouse takes no new slot
	il151Store(t, g, c, warehouse, [2]uint32{low, 3}, [2]uint32{highB, 4}, [2]uint32{fillers[0], 5}, [2]uint32{highA, 2})
	want := il151Read(t, g, c)
	overflow()
	want.items[fillers[0]] = 7
	want.items[highA] = 2
	want.overflow = map[uint32]uint32{low: 3, highB: 4}
	il151Same(t, "one slot free", g, c, want)

	// the warehouse is full: only what takes no slot moves
	il150Set(t, g, c, func(_ *protobuf.PB_ISLAND_PUBLIC, state *islandState) {
		state.private().ItemListCache = append(state.private().ItemListCache, &protobuf.PB_ISLAND_ITEM{Id: proto.Uint32(free), Num: proto.Uint32(1)})
	})
	want = il151Read(t, g, c)
	overflow()
	want.items[free]++
	delete(want.overflow, free)
	il151Same(t, "warehouse full", g, c, want)

	overflow()
	il151Same(t, "warehouse full again", g, c, want)

	il150Set(t, g, c, func(_ *protobuf.PB_ISLAND_PUBLIC, state *islandState) { state.private().ItemListCache = nil })
	want = il151Read(t, g, c)
	overflow()
	il151Same(t, "nothing waiting", g, c, want)
}

func TestIL151Convert(t *testing.T) {
	g, c := il150Fixture(t)
	// rich and plain are converted (pt_num > 1, pt_num 1); other isn't
	var rich, plain, other uint32
	for _, id := range il151Materials() {
		config := islandItems[id]
		switch {
		case config.Convert != 1:
			if other == 0 {
				other = id
			}
		case config.PtNum > 1 && rich == 0:
			rich = id
		case config.PtNum == 1 && plain == 0:
			plain = id
		}
	}
	unknown := uint32(1)
	for {
		if _, ok := islandItems[unknown]; !ok {
			break
		}
		unknown++
	}
	if rich == 0 || plain == 0 || other == 0 {
		t.Fatalf("items: rich %d plain %d other %d", rich, plain, other)
	}
	pt := islandItems[rich].PtNum
	convert := func(kind uint32, list ...[2]uint32) {
		t.Helper()
		req := &protobuf.CS_21014{Type: proto.Uint32(kind)}
		for _, entry := range list {
			req.ItemList = append(req.ItemList, &protobuf.PB_ISLAND_ITEM{Id: proto.Uint32(entry[0]), Num: proto.Uint32(entry[1])})
		}
		must(t, g.handleIslandConvert(c, req))
	}

	il151Store(t, g, c, map[uint32]uint32{rich: 5, plain: 3, other: 1}, [2]uint32{rich, 2})
	want := il151Read(t, g, c)
	for _, refused := range []struct {
		what string
		kind uint32
		list [][2]uint32
	}{
		{"more than in the warehouse", 1, [][2]uint32{{rich, 6}}},
		{"not on the overflow list", 2, [][2]uint32{{plain, 1}}},
		{"more than on the overflow list", 2, [][2]uint32{{rich, 3}}},
		{"type 0", 0, [][2]uint32{{rich, 1}}},
		{"type 3", 3, [][2]uint32{{rich, 1}}},
		{"not converted", 1, [][2]uint32{{other, 1}}},
		{"unknown item", 1, [][2]uint32{{unknown, 1}}},
		{"none of it", 1, [][2]uint32{{rich, 0}}},
		{"the second short", 1, [][2]uint32{{rich, 1}, {plain, 4}}},
		{"twice, the second short", 1, [][2]uint32{{rich, 3}, {rich, 3}}},
	} {
		convert(refused.kind, refused.list...)
		il151Same(t, refused.what, g, c, want)
	}
	convert(1)
	il151Same(t, "nothing", g, c, want)

	convert(1, [2]uint32{rich, 2}, [2]uint32{plain, 3})
	want.items[rich] = 3
	delete(want.items, plain)
	want.pt += 2*pt + 3*islandItems[plain].PtNum
	il151Same(t, "from the warehouse", g, c, want)

	convert(1, [2]uint32{rich, 1}, [2]uint32{rich, 1})
	want.items[rich] = 1
	want.pt += 2 * pt
	il151Same(t, "the same item twice", g, c, want)

	convert(2, [2]uint32{rich, 2})
	delete(want.overflow, rich)
	want.pt += 2 * pt
	il151Same(t, "from the overflow list", g, c, want)
}

func TestIL151UseItem(t *testing.T) {
	g, c := il150Fixture(t)
	id := il151Materials()[0]
	il151Store(t, g, c, map[uint32]uint32{id: 3})
	want := il151Read(t, g, c)
	must(t, g.handleIslandUseItem(c, &protobuf.CS_21026{Id: proto.Uint32(id), Count: proto.Uint32(1)}))
	il151Same(t, "use", g, c, want)
}

func TestIL151Exchange(t *testing.T) {
	g, c := il150Fixture(t)
	first, ok := islandExchanges[101]
	second, ok2 := islandExchanges[202]
	ids := map[uint32]bool{first.Origin: true, first.Target: true, second.Origin: true, second.Target: true}
	if !ok || !ok2 || len(ids) != 4 || first.TargetNum == 0 || second.TargetNum == 0 {
		t.Fatalf("island_exchange_template 101 %+v, 202 %+v", first, second)
	}
	unknown := uint32(1)
	for {
		if _, ok := islandExchanges[unknown]; !ok {
			break
		}
		unknown++
	}
	exchange := func(list ...[2]uint32) {
		t.Helper()
		req := &protobuf.CS_21066{}
		for _, entry := range list {
			req.Makes = append(req.Makes, &protobuf.PB_ISLAND_MAKE{MakeId: proto.Uint32(entry[0]), Num: proto.Uint32(entry[1])})
		}
		must(t, g.handleIslandExchange(c, req))
	}

	il151Store(t, g, c, map[uint32]uint32{first.Origin: 3, second.Origin: 1, first.Target: 1})
	want := il151Read(t, g, c)
	for what, list := range map[string][][2]uint32{
		"unknown make":            {{unknown, 1}},
		"none of it":              {{101, 0}},
		"more than there is":      {{101, 4}},
		"nothing":                 nil,
		"the second short":        {{101, 1}, {202, 2}},
		"twice, the second short": {{101, 2}, {101, 2}},
	} {
		exchange(list...)
		il151Same(t, what, g, c, want)
	}

	exchange([2]uint32{101, 2}, [2]uint32{202, 1})
	want.items[first.Origin] = 1
	want.items[first.Target] = 1 + 2*first.TargetNum
	delete(want.items, second.Origin)
	want.items[second.Target] = second.TargetNum
	il151Same(t, "made", g, c, want)

	exchange([2]uint32{101, 1}, [2]uint32{101, 1})
	il151Same(t, "twice, one left", g, c, want)

	exchange([2]uint32{101, 1})
	delete(want.items, first.Origin)
	want.items[first.Target] += first.TargetNum
	il151Same(t, "the last one", g, c, want)
}
