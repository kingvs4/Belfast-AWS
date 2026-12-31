package game

import (
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/protobuf"
)

func TestCNIslandNurseryExpansion(t *testing.T) {
	g, c := il150Fixture(t)
	check := func(fields, posts int) {
		t.Helper()
		s := is146Island(t, g, c)
		b := s.building(productionPlaceGarden)
		if len(b.GetHandList()) != fields || len(b.GetAppointList()) != posts {
			t.Fatalf("garden fields %d/%d, posts %d/%d", len(b.GetHandList()), fields, len(b.GetAppointList()), posts)
		}
		for i := range 6 {
			id := uint32(1201 + i)
			if (handArea(b, id) != nil) != (i < fields) || i >= 2 && s.productionHasAbility(90000+id) != (i < fields) {
				t.Fatalf("wrong garden field %d at %d fields", id, fields)
			}
		}
		for i := range 2 {
			id := uint32(9111 + i)
			if (appointArea(b, id) != nil) != (i < posts) {
				t.Fatalf("wrong garden post %d at %d posts", id, posts)
			}
		}
	}
	check(2, 0)
	il150Set(t, g, c, func(p *protobuf.PB_ISLAND_PUBLIC, s *islandState) {
		p.Level = proto.Uint32(34)
		il150Item(s, islandItemFunds, 500)
	})
	unlock := func(id uint32) {
		must(t, g.handleIslandUnlockTech(c, &protobuf.CS_21520{TechId: proto.Uint32(id)}))
	}
	unlock(320301)
	unlock(320101)
	s := is146Island(t, g, c)
	if s.formulaUnlocked(7320301) || s.formulaUnlocked(7320101) {
		t.Fatal("missing task or expansion prerequisite ignored")
	}
	il150Set(t, g, c, func(p *protobuf.PB_ISLAND_PUBLIC, _ *islandState) {
		p.TaskInfo.TaskIdListFinish = append(p.TaskInfo.TaskIdListFinish, 10003070)
	})
	unlock(320301)
	start := &protobuf.CS_21501{
		BuildId: proto.Uint32(702), AreaId: proto.Uint32(70201), ShipId: proto.Uint32(islandNpcShipID),
		FormulaId: proto.Uint32(7320301), Num: proto.Uint32(1),
	}
	must(t, g.handleIslandStartDelegation(c, start))
	il150Set(t, g, c, func(_ *protobuf.PB_ISLAND_PUBLIC, s *islandState) {
		job := shipAppoint(s.building(702), 70201)
		if job.GetFormulaId() != 7320301 || s.islandItemCount(islandItemFunds) != 0 {
			t.Fatal("first expansion cost or job missing")
		}
		job.StartTime = proto.Uint32(1)
	})
	must(t, g.handleIslandFinishDelegation(c, &protobuf.CS_21503{BuildId: start.BuildId, AreaId: start.AreaId}))
	check(2, 0)
	req := &protobuf.CS_21505{BuildId: start.BuildId, AreaId: start.AreaId, Type: proto.Uint32(2)}
	manualSQL(t, g, "CREATE TRIGGER fail_nursery BEFORE UPDATE ON commander_islands BEGIN SELECT RAISE(ABORT,'nursery rollback'); END")
	err := g.handleIslandDelegationAward(c, req)
	manualSQL(t, g, "DROP TRIGGER fail_nursery")
	if err == nil || !strings.Contains(err.Error(), "nursery rollback") {
		t.Fatalf("expected save error: %v", err)
	}
	check(2, 0)
	if s = is146Island(t, g, c); s.techFinished(320301) != 0 || appointAward(s.building(702), 70201) == nil {
		t.Fatal("failed expansion consumed its pending award")
	}
	for range 2 {
		must(t, g.handleIslandDelegationAward(c, req))
	}
	check(3, 0)
	for _, tc := range []struct {
		tech          uint32
		fields, posts int
	}{
		{320101, 3, 1}, {320302, 4, 1}, {320303, 5, 1}, {320304, 6, 1}, {320102, 6, 2},
	} {
		s = is146Island(t, g, c)
		if !s.techUnlockable(productionTechs[tc.tech]) || s.techUnlockable(productionTechs[320102]) != (tc.fields == 6 && tc.posts == 2) {
			t.Fatalf("wrong prerequisites before %d", tc.tech)
		}
		must(t, g.handleIslandDelegationAward(c, queueTechAward(t, g, c, tc.tech)))
		check(tc.fields, tc.posts)
	}
}

func TestCNIslandNurseryProduction(t *testing.T) {
	g, c := il150Fixture(t)
	const seed, crop = 1010, 2010
	il150Set(t, g, c, func(_ *protobuf.PB_ISLAND_PUBLIC, s *islandState) {
		il150Item(s, seed, 9)
	})
	plant := func(ids ...uint32) {
		must(t, g.handleIslandHandPlant(c, &protobuf.CS_21509{
			BuildId: proto.Uint32(502), FormulaId: proto.Uint32(502001), SlotList: ids,
		}))
	}
	plant(1201, 1203)
	if s := is146Island(t, g, c); s.islandItemCount(seed) != 9 || handArea(s.building(502), 1201).GetState() != 0 {
		t.Fatal("locked plot charged or planted a partial batch")
	}
	for _, tech := range []uint32{320301, 320101, 320302, 320303, 320304, 320102} {
		must(t, g.handleIslandDelegationAward(c, queueTechAward(t, g, c, tech)))
	}
	start := func(post uint32) {
		must(t, g.handleIslandStartDelegation(c, &protobuf.CS_21501{
			BuildId: proto.Uint32(502), AreaId: proto.Uint32(post), ShipId: proto.Uint32(islandNpcShipID),
			FormulaId: proto.Uint32(502001), Num: proto.Uint32(1),
		}))
	}
	plant(1203, 1206)
	start(9111)
	start(9112)
	il150Set(t, g, c, func(_ *protobuf.PB_ISLAND_PUBLIC, s *islandState) {
		b := s.building(502)
		if s.islandItemCount(seed) != 7 || len(b.ShipAppointList) != 0 {
			t.Fatal("delegation occupied a planted plot")
		}
		for _, id := range []uint32{1203, 1206} {
			area := handArea(b, id)
			if area.GetFormulaId() != 502001 || area.GetState() != 1 {
				t.Fatalf("missing flax on %d", id)
			}
			area.EndTime = proto.Uint32(1)
		}
	})
	for range 2 {
		must(t, g.handleIslandHandPlantAward(c, &protobuf.CS_21511{BuildId: proto.Uint32(502), AreaIds: []uint32{1203, 1206}}))
	}
	for i, post := range []uint32{9111, 9112} {
		start(post)
		s := is146Island(t, g, c)
		if shipAppoint(s.building(502), post) == nil || s.islandItemCount(seed) != uint32(4-3*i) || s.islandItemCount(crop) != 12 {
			t.Fatalf("wrong harvest or delegation %d", post)
		}
		field := uint32(1203 + 3*i)
		plant(field)
		s = is146Island(t, g, c)
		if handArea(s.building(502), field).GetState() != 0 || s.islandItemCount(seed) != uint32(4-3*i) {
			t.Fatalf("delegated field %d accepted a seed", field)
		}
	}
}

func TestCNIslandNurseryLegacy(t *testing.T) {
	g, c := il150Fixture(t)
	il150Set(t, g, c, func(p *protobuf.PB_ISLAND_PUBLIC, s *islandState) {
		p.Tech = &protobuf.PB_ISLAND_TECH{FinishList: []uint32{320304, 320301, 320304, 320101, 320303}}
		p.AbilityList = append(p.AbilityList, 91206, 99111)
		// Field 1203 already exists with a growing crop, but without its
		// corresponding ability. Field 1206 has the opposite discrepancy.
		b := s.building(502)
		area := newHandArea(1203)
		area.FormulaId, area.State, area.EndTime = proto.Uint32(502001), proto.Uint32(1), proto.Uint32(1234567890)
		b.HandList = append(b.HandList, area)
	})
	old := handArea(is146Island(t, g, c).building(502), 1203)
	for range 2 {
		must(t, g.handleIslandData(c, &protobuf.CS_21200{IslandId: proto.Uint32(c.CommanderID)}))
		s := is146Island(t, g, c)
		b := s.building(502)
		if len(b.HandList) != 5 || !proto.Equal(old, handArea(b, 1203)) || handArea(b, 1204) != nil ||
			handArea(b, 1205) == nil || handArea(b, 1206) == nil || len(b.AppointList) != 1 || appointArea(b, 9111) == nil {
			t.Fatal("legacy refresh lost a crop or restored the wrong areas")
		}
		ids := slices.Clone(s.public().AbilityList)
		slices.Sort(ids)
		if len(slices.Compact(ids)) != len(ids) || !s.productionHasAbility(91203) || s.productionHasAbility(91204) {
			t.Fatal("duplicate or inferred intermediate unlock")
		}
	}
}
