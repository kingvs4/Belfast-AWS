package game

import (
	"strings"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// Patch 150: the island's own progress (island_inventory.go): CS_21000
// handleIslandUpgrade, CS_21004 handleIslandName, CS_21010
// handleIslandProsperityAward and CS_21012 handleIslandStorageUpgrade, never
// called by a test so far. No change to the game code. Replies can't be read
// (the client's buffers are unexported): the stored island is read back, a
// refused request must leave it as it was. The tables are changed only for
// the test (and restored): every island_level_award is empty and
// island_storage_level has a single level.

func il150Fixture(t *testing.T) (*Game, *connection.Client) {
	t.Helper()
	g, player, _ := fullManualFixture(t)
	c := &connection.Client{CommanderID: player.ID}
	is146Edit(t, g, c, func(tx *Tx, state *islandState) error { return nil }) // the island exists
	return g, c
}

// il150Public is the stored island's level, exp, storage level, name,
// prosperity and prosperity levels rewarded.
type il150Public struct {
	level, exp, storage, prosperity uint32
	name                            string
	rewarded                        string
}

func il150Read(t *testing.T, g *Game, c *connection.Client) (il150Public, map[uint32]uint32) {
	t.Helper()
	state := is146Island(t, g, c)
	p := state.public()
	rewarded := ""
	for _, level := range p.GetProsperityRewarded() {
		rewarded += string(rune('0'+level)) + ","
	}
	return il150Public{p.GetLevel(), p.GetExp(), p.GetStorageLevel(), p.GetProsperity(), p.GetName(), rewarded}, is146Items(state)
}

func il150Same(t *testing.T, what string, g *Game, c *connection.Client, public il150Public, items map[uint32]uint32) {
	t.Helper()
	gotPublic, gotItems := il150Read(t, g, c)
	if gotPublic != public || !sameItems(gotItems, items) {
		t.Fatalf("%s: island %+v items %v; want %+v items %v", what, gotPublic, gotItems, public, items)
	}
}

func sameItems(a, b map[uint32]uint32) bool {
	if len(a) != len(b) {
		return false
	}
	for id, n := range a {
		if b[id] != n {
			return false
		}
	}
	return true
}

func il150Set(t *testing.T, g *Game, c *connection.Client, fn func(public *protobuf.PB_ISLAND_PUBLIC, state *islandState)) {
	t.Helper()
	is146Edit(t, g, c, func(tx *Tx, state *islandState) error { fn(state.public(), state); return nil })
}

// il150Item sets the warehouse's count of id (0 removes it).
func il150Item(state *islandState, id, count uint32) {
	if have := state.islandItemCount(id); have > 0 {
		_ = state.takeIslandItem(id, have)
	}
	if count > 0 {
		state.addIslandItem(id, count)
	}
}

func TestIL150Upgrade(t *testing.T) {
	g, c := il150Fixture(t)
	first, ok := islandLevels[1]
	if !ok || first.Exp == 0 || islandMaxLevel < 2 {
		t.Fatalf("island_level 1: %+v (max level %d)", first, islandMaxLevel)
	}
	t.Cleanup(func() { islandLevels[1] = first })
	awarded := first
	awarded.Award = [][]uint32{{dropTypeIslandItem, 1, 7}}
	islandLevels[1] = awarded
	upgrade := func() { t.Helper(); must(t, g.handleIslandUpgrade(c, &protobuf.CS_21000{})) }

	il150Set(t, g, c, func(p *protobuf.PB_ISLAND_PUBLIC, _ *islandState) { p.Exp = proto.Uint32(first.Exp - 1) })
	public, items := il150Read(t, g, c)
	if public.level != 1 {
		t.Fatalf("a new island is level %d", public.level)
	}
	upgrade()
	il150Same(t, "one exp short", g, c, public, items)

	il150Set(t, g, c, func(p *protobuf.PB_ISLAND_PUBLIC, _ *islandState) { p.Exp = proto.Uint32(first.Exp + 20) })
	public, items = il150Read(t, g, c)
	upgrade()
	public.level, public.exp = 2, 20
	items[1] += 7
	il150Same(t, "enough exp", g, c, public, items)

	il150Set(t, g, c, func(p *protobuf.PB_ISLAND_PUBLIC, _ *islandState) {
		p.Level, p.Exp = proto.Uint32(islandMaxLevel), proto.Uint32(1_000_000)
	})
	public, items = il150Read(t, g, c)
	upgrade()
	il150Same(t, "max level", g, c, public, items)

	il150Set(t, g, c, func(p *protobuf.PB_ISLAND_PUBLIC, _ *islandState) { p.Level = proto.Uint32(0) })
	public, items = il150Read(t, g, c)
	upgrade()
	il150Same(t, "level 0 (no row)", g, c, public, items)
}

func TestIL150Name(t *testing.T) {
	g, c := il150Fixture(t)
	name := func(n string) { t.Helper(); must(t, g.handleIslandName(c, &protobuf.CS_21004{Name: proto.String(n)})) }
	public, items := il150Read(t, g, c)
	name("Belfast")
	public.name = "Belfast"
	il150Same(t, "named", g, c, public, items)
	for what, n := range map[string]string{"empty": "", "19 characters": strings.Repeat("岛", 19), "not utf-8": "a\xffb"} {
		name(n)
		il150Same(t, what, g, c, public, items)
	}
	longest := strings.Repeat("岛", 18)
	name(longest)
	public.name = longest
	il150Same(t, "renamed to 18 characters", g, c, public, items)
}

func TestIL150Prosperity(t *testing.T) {
	g, c := il150Fixture(t)
	first, ok := islandProsperities[1]
	second, ok2 := islandProsperities[2]
	if !ok || !ok2 || first.Prosperity == 0 || second.Prosperity <= first.Prosperity || len(first.Award) != 1 || len(first.Award[0]) != 3 || first.Award[0][0] != dropTypeIslandItem {
		t.Fatalf("island_prosperity 1 %+v, 2 %+v", first, second)
	}
	if islandSlots(first.Award[0][1], first.Award[0][2]) != 0 {
		t.Fatalf("island_prosperity 1's award %v takes warehouse slots (could overflow)", first.Award[0])
	}
	claim := func(level uint32) {
		t.Helper()
		must(t, g.handleIslandProsperityAward(c, &protobuf.CS_21010{Level: proto.Uint32(level)}))
	}
	unknown := uint32(1)
	for islandProsperities[unknown].Prosperity != 0 || unknown == 1 {
		unknown++
		if _, ok := islandProsperities[unknown]; !ok {
			break
		}
	}

	il150Set(t, g, c, func(p *protobuf.PB_ISLAND_PUBLIC, _ *islandState) { p.Prosperity = proto.Uint32(first.Prosperity - 1) })
	public, items := il150Read(t, g, c)
	claim(1)
	il150Same(t, "one prosperity short", g, c, public, items)
	claim(unknown)
	il150Same(t, "no such level", g, c, public, items)

	il150Set(t, g, c, func(p *protobuf.PB_ISLAND_PUBLIC, _ *islandState) { p.Prosperity = proto.Uint32(first.Prosperity) })
	public, items = il150Read(t, g, c)
	claim(1)
	public.rewarded = "1,"
	items[first.Award[0][1]] += first.Award[0][2]
	il150Same(t, "level 1 reached", g, c, public, items)
	claim(1)
	il150Same(t, "level 1 again", g, c, public, items)
	claim(2)
	il150Same(t, "level 2 not reached", g, c, public, items)
}

func TestIL150StorageUpgrade(t *testing.T) {
	g, c := il150Fixture(t)
	if _, ok := islandStorages[2]; ok {
		t.Fatal("island_storage_level has a level 2 now: the test assumes a single level")
	}
	t.Cleanup(func() { delete(islandStorages, 2) })
	upgrade := func() { t.Helper(); must(t, g.handleIslandStorageUpgrade(c, &protobuf.CS_21012{})) }
	public, items := il150Read(t, g, c)
	if public.storage != 1 {
		t.Fatalf("a new island's warehouse is level %d", public.storage)
	}
	upgrade()
	il150Same(t, "the only level", g, c, public, items)

	level2 := func(material ...[]uint32) {
		islandStorages[2] = islandStorageConfig{Capacity: islandStorages[1].Capacity + 20, Material: material}
	}
	level2([]uint32{dropTypeIslandItem, 1})
	il150Set(t, g, c, func(_ *protobuf.PB_ISLAND_PUBLIC, s *islandState) { il150Item(s, 1, 10) })
	public, items = il150Read(t, g, c)
	upgrade()
	il150Same(t, "a cost without its count", g, c, public, items)

	level2([]uint32{dropTypeIslandItem, 1, 11})
	upgrade()
	il150Same(t, "one material short", g, c, public, items)

	// the first material is there, the second isn't: nothing is taken
	level2([]uint32{dropTypeIslandItem, 1, 5}, []uint32{dropTypeIslandItem, 2, 5})
	il150Set(t, g, c, func(_ *protobuf.PB_ISLAND_PUBLIC, s *islandState) { il150Item(s, 2, 0) })
	public, items = il150Read(t, g, c)
	upgrade()
	il150Same(t, "the second material missing", g, c, public, items)

	level2([]uint32{dropTypeIslandItem, 1, 6})
	capacity := is146Island(t, g, c).islandCapacity() // abilities included
	upgrade()
	public.storage = 2
	items[1] = 4
	il150Same(t, "enough material", g, c, public, items)
	if got := is146Island(t, g, c).islandCapacity(); got != capacity+20 {
		t.Fatalf("capacity %d at level 2, want %d (level 1: %d)", got, capacity+20, capacity)
	}
	upgrade()
	il150Same(t, "no level 3", g, c, public, items)
}
