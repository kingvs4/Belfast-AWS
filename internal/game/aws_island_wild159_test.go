package game

import (
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/protobuf"
)

func TestIslandWild159Unknown(t *testing.T) {
	g, c := il150Fixture(t)
	unknown := uint32(1)
	for {
		if _, ok := productionGathers[unknown]; !ok {
			break
		}
		unknown++
	}
	before := il151Read(t, g, c)
	taken, err := is146Island(t, g, c).wildTaken()
	must(t, err)
	must(t, g.handleIslandWildGather(c, &protobuf.CS_21524{IslandId: proto.Uint32(c.CommanderID), GatherId: proto.Uint32(unknown)}))
	il151Same(t, "unknown gather", g, c, before)
	after, err := is146Island(t, g, c).wildTaken()
	must(t, err)
	if !maps.Equal(taken, after) {
		t.Fatalf("unknown gather %d changed saved cooldowns: %v -> %v", unknown, taken, after)
	}
}

func wild159Resources(t *testing.T, state *islandState) (free, locked, event uint32) {
	t.Helper()
	for _, id := range slices.Sorted(maps.Keys(productionGathers)) {
		row := productionGathers[id]
		if row.Show != wildShowOwner || len(row.ObjectList) == 0 {
			continue
		}
		switch {
		case row.ActivityID != 0:
			if event == 0 && row.AbilityID == 0 {
				event = id
			}
		case row.AbilityID == 0:
			if free == 0 {
				free = id
			}
		case locked == 0 && !slices.Contains(state.public().AbilityList, row.AbilityID):
			locked = id
		}
	}
	if free == 0 || locked == 0 || event == 0 {
		t.Fatalf("need a free, ability-gated and activity resource: %d %d %d", free, locked, event)
	}
	t.Logf("free=%d locked=%d activity=%d", free, locked, event)
	return
}

func wild159Item(t *testing.T, id uint32) uint32 {
	t.Helper()
	raw, ok := strings.CutPrefix(productionGathers[id].Icon, "IslandProps/item_")
	if !ok {
		t.Fatalf("unexpected gather icon for %d", id)
	}
	n, err := strconv.ParseUint(raw, 10, 32)
	must(t, err)
	if _, ok := islandItems[uint32(n)]; !ok {
		t.Fatalf("unknown gather item %d", n)
	}
	return uint32(n)
}

func TestIslandWild159Gather(t *testing.T) {
	g, c := il150Fixture(t)
	free, locked, event := wild159Resources(t, is146Island(t, g, c))
	want := il151Read(t, g, c)
	cooldowns := map[uint32]wildTaken{}
	check := func() {
		t.Helper()
		got, err := is146Island(t, g, c).wildTaken()
		must(t, err)
		if !maps.Equal(got, cooldowns) {
			t.Fatalf("saved cooldowns %v want %v", got, cooldowns)
		}
		il151Same(t, "wild gather", g, c, want)
	}
	take := func(island, id uint32) {
		t.Helper()
		must(t, g.handleIslandWildGather(c, &protobuf.CS_21524{IslandId: proto.Uint32(island), GatherId: proto.Uint32(id)}))
	}
	take(c.CommanderID+1, free)
	check()
	take(c.CommanderID, locked)
	check()
	take(c.CommanderID, event)
	check()
	available := func(id, now uint32) *protobuf.PB_ISLAND_WILD_GATHER {
		t.Helper()
		for _, r := range is146Island(t, g, c).wildGathers(true, now) {
			if r.GetId() == id {
				return r
			}
		}
		t.Fatalf("missing gather %d", id)
		return nil
	}
	collect := func(id uint32) {
		t.Helper()
		before := available(id, productionNow())
		if before.GetState() != 0 || !slices.Contains(productionGathers[id].ObjectList, before.GetPos()) {
			t.Fatalf("not available: %v", before)
		}
		take(c.CommanderID, id)
		until := uint32(nextDay(serverNow()).Unix())
		cooldowns[id] = wildTaken{Pos: before.GetPos(), Until: until}
		want.items[wild159Item(t, id)]++
		check()
		gone := available(id, until-1)
		if gone.GetState() != 1 || gone.GetRefreshTime() != until || gone.GetPos() != before.GetPos() {
			t.Fatalf("not on cooldown: %v", gone)
		}
		back := available(id, until)
		if back.GetState() != 0 || back.GetRefreshTime() != 0 || !slices.Contains(productionGathers[id].ObjectList, back.GetPos()) {
			t.Fatalf("not refreshed at boundary: %v", back)
		}
		take(c.CommanderID, id)
		check()
	}
	collect(free)
	il150Set(t, g, c, func(p *protobuf.PB_ISLAND_PUBLIC, _ *islandState) {
		p.AbilityList = append(p.AbilityList, productionGathers[locked].AbilityID)
	})
	collect(locked)
	// Age only the saved free resource. The second resource must stay taken.
	old := cooldowns[free]
	old.Until = uint32(startOfDay(serverNow()).Unix())
	cooldowns[free] = old
	is146Edit(t, g, c, func(_ *Tx, s *islandState) error { return s.setExtra(productionWildKey, cooldowns) })
	collect(free)
}

func wild159Fragments(t *testing.T) (uint32, uint32) {
	t.Helper()
	first := map[uint32]uint32{}
	for _, id := range slices.Sorted(maps.Keys(productionFragments)) {
		row := productionFragments[id]
		if row.Task != 0 || row.Show != wildShowOwner || row.CollectionID == 0 || len(row.ObjectList) == 0 {
			continue
		}
		if earlier := first[row.CollectionID]; earlier != 0 {
			return earlier, id
		}
		first[row.CollectionID] = id
	}
	t.Fatal("need two owner-only fragments in one collection")
	return 0, 0
}

func TestIslandWild159Fragments(t *testing.T) {
	g, c := il150Fixture(t)
	a, b := wild159Fragments(t)
	collection := productionFragments[a].CollectionID
	before := il151Read(t, g, c)
	read := func() *protobuf.PB_ISLAND_COLLECT_SYS { return is146Island(t, g, c).private().GetCollectSys() }
	collect := func(owner, id uint32) {
		t.Helper()
		must(t, g.handleIslandWildCollect(c, &protobuf.CS_21529{IslandId: proto.Uint32(owner), FragmentId: proto.Uint32(id)}))
	}
	initial := read()
	collect(c.CommanderID+1, a)
	if !proto.Equal(read(), initial) {
		t.Fatal("collected on the wrong island")
	}
	for _, id := range []uint32{a, b} {
		s := is146Island(t, g, c)
		if !s.fragmentVisible(id, true) || s.fragmentVisible(id, false) {
			t.Fatalf("incorrect fragment visibility for %d", id)
		}
	}
	collect(c.CommanderID, a)
	saved := read()
	if len(saved.GetCollectItem()) != 1 || saved.CollectItem[0].GetId() != collection || !slices.Equal(saved.CollectItem[0].HadFragment, []uint32{a}) {
		t.Fatalf("first fragment %v", saved)
	}
	collect(c.CommanderID, a)
	if !proto.Equal(read(), saved) {
		t.Fatal("duplicate fragment was added")
	}
	collect(c.CommanderID, b)
	got := read()
	if len(got.GetCollectItem()) != 1 || !slices.Equal(got.CollectItem[0].HadFragment, []uint32{a, b}) {
		t.Fatalf("fragment group: %v", got)
	}
	il150Set(t, g, c, func(_ *protobuf.PB_ISLAND_PUBLIC, s *islandState) {
		s.private().CollectSys = &protobuf.PB_ISLAND_COLLECT_SYS{FinishList: []uint32{collection}}
	})
	finished := read()
	collect(c.CommanderID, a)
	if !proto.Equal(read(), finished) {
		t.Fatal("collected a finished set again")
	}
	il151Same(t, "fragments", g, c, before)
}

func TestIslandWild159Visitor(t *testing.T) {
	f := sign155Fixture(t)
	owner, guest := f.owner.CommanderID, f.guest.CommanderID
	free, _, _ := wild159Resources(t, is146Island(t, f.g, f.owner))
	a, _ := wild159Fragments(t)
	f.join(t, f.guest, owner)
	before := is146Island(t, f.g, f.owner)
	viewer := is146Island(t, f.g, f.guest)
	if before.gatherVisible(free, false) {
		t.Fatal("owner gather visible to guest")
	}
	must(t, f.g.handleIslandWildGatherSign(f.guest, &protobuf.CS_21526{IslandId: proto.Uint32(owner), GatherId: proto.Uint32(free)}))
	// CS_21531 currently only acknowledges the request; do not infer a stored mark from the reply.
	must(t, f.g.handleIslandWildCollectSign(f.guest, &protobuf.CS_21531{IslandId: proto.Uint32(owner), FragmentId: proto.Uint32(a)}))
	for _, original := range []*islandState{before, viewer} {
		c := f.owner
		if original.commanderID == guest {
			c = f.guest
		}
		s := is146Island(t, f.g, c)
		if !proto.Equal(s.private().GetCollectSys(), original.private().GetCollectSys()) || string(s.extra[productionWildKey]) != string(original.extra[productionWildKey]) || !maps.Equal(is146Items(s), is146Items(original)) {
			t.Fatalf("sign changed island %d", s.commanderID)
		}
	}
}
