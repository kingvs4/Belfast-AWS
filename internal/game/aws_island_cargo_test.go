package game

import (
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/protobuf"
)

func TestCNIslandCargoResearch(t *testing.T) {
	g, c := il150Fixture(t)
	for i, tech := range []uint32{610401, 610402, 610403} {
		want := [3]uint32{dropTypeIslandAbility, 25001 + uint32(i), 1}
		if got := productionTechAwards[tech]; len(got) != 1 || got[0] != want {
			t.Fatalf("cargo research %d: %v", tech, got)
		}
	}
	const tech = 610401
	formula := productionTechs[tech].FormulaID
	unlock := func() {
		must(t, g.handleIslandUnlockTech(c, &protobuf.CS_21520{TechId: proto.Uint32(tech)}))
	}
	il150Set(t, g, c, func(p *protobuf.PB_ISLAND_PUBLIC, s *islandState) {
		p.Level = proto.Uint32(8)
		il150Item(s, islandItemFunds, 1000)
	})
	unlock()
	s := is146Island(t, g, c)
	if s.formulaUnlocked(formula) || s.shipTimeReduction() != 0 || s.productionHasAbility(22) {
		t.Fatal("new island received an unearned unlock")
	}
	must(t, g.handleIslandDelegationAward(c, queueTechAward(t, g, c, 610101)))
	unlock()
	start := &protobuf.CS_21501{
		BuildId: proto.Uint32(702), AreaId: proto.Uint32(70201), ShipId: proto.Uint32(islandNpcShipID),
		FormulaId: proto.Uint32(formula), Num: proto.Uint32(1),
	}
	must(t, g.handleIslandStartDelegation(c, start))
	il150Set(t, g, c, func(_ *protobuf.PB_ISLAND_PUBLIC, s *islandState) {
		job := shipAppoint(s.building(702), 70201)
		if job.GetFormulaId() != formula || s.islandItemCount(islandItemFunds) != 0 || s.shipTimeReduction() != 0 {
			t.Fatal("research cost or timing incorrect")
		}
		job.StartTime = proto.Uint32(1)
	})
	must(t, g.handleIslandFinishDelegation(c, &protobuf.CS_21503{BuildId: start.BuildId, AreaId: start.AreaId}))
	if s = is146Island(t, g, c); appointAward(s.building(702), 70201) == nil || s.shipTimeReduction() != 0 {
		t.Fatal("research applied before collection")
	}
	collect := &protobuf.CS_21505{BuildId: start.BuildId, AreaId: start.AreaId, Type: proto.Uint32(2)}
	for range 2 {
		must(t, g.handleIslandDelegationAward(c, collect))
	}
	s = is146Island(t, g, c)
	if s.techFinished(tech) != 1 || !s.productionHasAbility(25001) || s.shipTimeReduction() != 5 {
		t.Fatal("cargo research missing or applied twice")
	}
	must(t, g.handleIslandShipOrderOp(c, &protobuf.CS_21408{ShipSlotId: proto.Uint32(302), Type: proto.Uint32(islandShipOpUnlock)}))
	checkCargoTime(t, is146Island(t, g, c).shipSlot(302), 5)
}

func checkCargoTime(t *testing.T, slot *protobuf.PB_ISLAND_ORDER_SHIP_SLOT, percent uint32) {
	t.Helper()
	var cost []*protobuf.PB_ISLAND_ITEM
	for _, load := range slot.GetCost() {
		cost = append(cost, cargo162(load.GetId(), load.GetNum()))
	}
	if want := shipLoadTime(cost) * (100 - percent) / 100; len(cost) == 0 || slot.GetLoadTime() != want {
		t.Fatalf("slot %d: duration %d, want %d", slot.GetId(), slot.GetLoadTime(), want)
	}
}

func TestCNIslandCargoFirstBerth(t *testing.T) {
	g, c := il150Fixture(t)
	r := transport162{g: g, c: c, slot: 301}
	il150Set(t, g, c, func(p *protobuf.PB_ISLAND_PUBLIC, _ *islandState) {
		p.Level, p.Exp = proto.Uint32(9), proto.Uint32(islandLevels[9].Exp)
	})
	refresh := func() {
		must(t, g.handleIslandData(c, &protobuf.CS_21200{IslandId: proto.Uint32(c.CommanderID)}))
	}
	refresh()
	r.op(t, islandShipOpUnlock)
	if s := r.read(t); s.productionHasAbility(22) || s.shipSlot(301) != nil {
		t.Fatal("first berth opened below level 10")
	}
	must(t, g.handleIslandUpgrade(c, &protobuf.CS_21000{}))
	s := r.read(t)
	if s.public().GetLevel() != 10 || !s.productionHasAbility(22) || s.shipSlot(301) != nil {
		t.Fatal("upgrade must give eligibility only")
	}
	il150Set(t, g, c, func(p *protobuf.PB_ISLAND_PUBLIC, _ *islandState) {
		p.Level = proto.Uint32(30)
		p.AbilityList = slices.DeleteFunc(p.AbilityList, func(id uint32) bool { return id == 22 })
	})
	for range 2 {
		refresh()
	}
	s = r.read(t)
	if !s.productionHasAbility(22) || s.productionHasAbility(23) || s.productionHasAbility(24) || s.shipSlot(301) != nil {
		t.Fatal("wrong restored berth eligibility")
	}
	ids := slices.Clone(s.public().AbilityList)
	slices.Sort(ids)
	if len(slices.Compact(ids)) != len(ids) {
		t.Fatal("duplicate unlock on refresh")
	}
	r.op(t, islandShipOpUnlock)
	checkCargoTime(t, r.read(t).shipSlot(301), 0)
}

func TestCNIslandCargoLegacy(t *testing.T) {
	g, c := il150Fixture(t)
	il150Set(t, g, c, func(p *protobuf.PB_ISLAND_PUBLIC, _ *islandState) {
		p.Tech = &protobuf.PB_ISLAND_TECH{FinishList: []uint32{610402, 610402}}
	})
	s := is146Island(t, g, c)
	s.public().Level = proto.Uint32(17)
	if !s.techUnlockable(productionTechs[610403]) || s.techUnlockable(productionTechs[610402]) {
		t.Fatal("wrong tier II/III prerequisites")
	}
	if s.productionHasAbility(25002) || s.shipTimeReduction() != 5 {
		t.Fatal("missing or double tier II before first full refresh")
	}
	for range 2 {
		must(t, g.handleIslandData(c, &protobuf.CS_21200{IslandId: proto.Uint32(c.CommanderID)}))
		s = is146Island(t, g, c)
		if s.productionHasAbility(25001) || !s.productionHasAbility(25002) || s.productionHasAbility(25003) || s.shipTimeReduction() != 5 {
			t.Fatal("tier II restored the wrong abilities")
		}
	}
	// A legacy ability without a corresponding completion is still valid.
	s.public().AbilityList = append(s.public().AbilityList, 25003, 25003)
	if s.shipTimeReduction() != 10 {
		t.Fatal("duplicate legacy ability changed the reduction")
	}
	s.public().AbilityList = append(s.public().AbilityList, 25001)
	for _, tc := range []struct{ count, base, want uint32 }{
		{1, 1800, 1530}, {107, 1819, 1546}, {1000, 14400, 12240},
	} {
		cost := []*protobuf.PB_ISLAND_ITEM{cargo162(2002, tc.count)}
		slot := &protobuf.PB_ISLAND_ORDER_SHIP_SLOT{}
		s.fillShipSlot(slot, cost, nil)
		if shipLoadTime(cost) != tc.base || slot.GetLoadTime() != tc.want {
			t.Fatalf("%d items: base %d reduced %d", tc.count, shipLoadTime(cost), slot.GetLoadTime())
		}
	}
}

func TestCNIslandCargoVoyage(t *testing.T) {
	r := fixture162(t)
	a, b, prize := r.cargo(t)
	r.load(t, a)
	partial := r.read(t).shipSlot(r.slot)
	claim := func(id uint32) {
		must(t, r.g.handleIslandDelegationAward(r.c, queueTechAward(t, r.g, r.c, id)))
	}
	claim(610401)
	if !proto.Equal(partial, r.read(t).shipSlot(r.slot)) {
		t.Fatal("research repriced a partially loaded job")
	}
	id, _ := ticket160Rows(t)
	step := islandOrderTicketTime[id].SpeedupTime
	count := (partial.GetLoadTime() + step - 1) / step
	end := islandTickets[id].end(serverNow())
	ticket := ticket160(id, end, count)
	il150Set(t, r.g, r.c, func(_ *protobuf.PB_ISLAND_PUBLIC, s *islandState) {
		s.addIslandItem(b, 1)
		s.private().SpeedTickets = []*protobuf.PB_SPEEDUP_TICKET{ticket}
	})
	before := uint32(serverNow().Unix())
	r.load(t, b)
	sailing := r.read(t).shipSlot(r.slot)
	if sailing.GetState() != islandShipSlotSubmited || sailing.GetGetTime() < before+partial.GetLoadTime() ||
		sailing.GetGetTime() > uint32(serverNow().Unix())+partial.GetLoadTime() {
		t.Fatal("loading changed the stored sailing time")
	}
	use := &protobuf.CS_21423{Type: proto.Uint32(islandTicketShipOrder), TargetId: proto.Uint32(r.slot), Tickets: []*protobuf.PB_SPEEDUP_TICKET{ticket}}
	must(t, r.g.handleIslandTicketUse(r.c, use))
	claim(610402)
	must(t, r.g.handleIslandData(r.c, &protobuf.CS_21200{IslandId: proto.Uint32(r.c.CommanderID)}))
	s := r.read(t)
	if !proto.Equal(sailing, s.shipSlot(r.slot)) || s.speedUp(r.slot) != step*count || len(s.private().SpeedTickets) != 0 {
		t.Fatal("research or refresh changed a ticketed voyage")
	}
	manualSQL(t, r.g, "CREATE TRIGGER fail_cargo BEFORE UPDATE ON commander_islands BEGIN SELECT RAISE(ABORT,'cargo rollback'); END")
	err := r.g.handleIslandShipOrderOp(r.c, &protobuf.CS_21408{ShipSlotId: proto.Uint32(r.slot), Type: proto.Uint32(islandShipOpGetAward)})
	manualSQL(t, r.g, "DROP TRIGGER fail_cargo")
	if err == nil || !strings.Contains(err.Error(), "cargo rollback") {
		t.Fatalf("expected save failure: %v", err)
	}
	r.unchanged(t, "failed collection", s)
	r.op(t, islandShipOpGetAward)
	s = r.read(t)
	if s.speedUp(r.slot) != 0 || s.islandItemCount(prize) != 2 || s.shipSlot(r.slot).GetFinishNum() != 1 {
		t.Fatal("retry lost the reward, sailing count or ticket reset")
	}
	checkCargoTime(t, s.shipSlot(r.slot), 10)
	r.op(t, islandShipOpGetAward)
	r.unchanged(t, "repeated claim", s)
	claim(610403)
	if !proto.Equal(s.shipSlot(r.slot), r.read(t).shipSlot(r.slot)) {
		t.Fatal("tier III repriced a waiting job")
	}
	offer := s.orders().AppointList[0].GetId()
	r.exchange(t, offer)
	s = r.read(t)
	checkCargoTime(t, s.shipSlot(r.slot), 15)
	r.exchange(t, offer)
	r.unchanged(t, "repeated exchange", s)
}
