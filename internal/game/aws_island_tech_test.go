package game

import (
	"math"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// Collect an ended one-cycle research job via 21505. The full lifecycle,
// including formula unlock, costs and the other collection mode, is below.
func queueTechAward(t *testing.T, g *Game, c *connection.Client, id uint32) *protobuf.CS_21505 {
	t.Helper()
	formula := productionTechs[id].FormulaID
	is146Edit(t, g, c, func(_ *Tx, state *islandState) error {
		build := state.building(productionPlaceTechnoloy)
		if formula == 0 || appointArea(build, 70201) == nil || appointAward(build, 70201) != nil {
			t.Fatalf("cannot queue research %d", id)
		}
		build.AwardList = append(build.AwardList, &protobuf.PB_ISLAND_APPOINT_AREA_AWARD{
			Id: proto.Uint32(70201), ShipId: proto.Uint32(islandNpcShipID), Exp: proto.Uint32(0),
			FormulaId: proto.Uint32(formula), MainNum: proto.Uint32(0), OtherNum: proto.Uint32(0),
			FormulaDropList: []*protobuf.PB_FORMULA_DROP_INFO{{Id: proto.Uint32(formula), Num: proto.Uint32(1)}},
		})
		return nil
	})
	return &protobuf.CS_21505{BuildId: proto.Uint32(productionPlaceTechnoloy), AreaId: proto.Uint32(70201), Type: proto.Uint32(2)}
}

func TestCNIslandTechAwards(t *testing.T) {
	g, c := il150Fixture(t)
	if len(productionTechs) != 203 || len(productionTechAwards) != 200 || len(productionTechLetters) != 7 {
		t.Fatalf("techs=%d awards=%d letters=%d", len(productionTechs), len(productionTechAwards), len(productionTechLetters))
	}
	for _, id := range []uint32{100001, 100003, 310001} {
		if len(productionTechAwards[id]) != 0 {
			t.Fatalf("unexpected direct award for %d", id)
		}
	}
	initial := is146Island(t, g, c)
	before := initial.islandCapacity()
	if initial.dailyOrderLimit() != 5 || islandSupplyFetchMax(initial) != 3 || initial.building(602) != nil || initial.building(704) != nil {
		t.Fatal("wrong starting limits or buildings")
	}
	var abilities, letters int
	is146Edit(t, g, c, func(tx *Tx, state *islandState) error {
		for _, id := range sortedKeys(productionTechAwards) {
			config := productionTechs[id]
			if !config.once() || config.AutoFinish != 1 || productionTechByFormula[config.FormulaID] != id {
				t.Fatalf("research %d has no unique delegation", id)
			}
			drops, err := tx.finishTech(state, id)
			if err != nil || len(drops) != len(productionTechAwards[id]) {
				t.Fatalf("first completion %d: %v %v", id, drops, err)
			}
			for i, award := range productionTechAwards[id] {
				drop := drops[i]
				if drop.GetType() != award[0] || drop.GetId() != award[1] || drop.GetNumber() != 1 {
					t.Fatalf("tech %d: %v vs %v", id, award, drop)
				}
			}
			if err := tx.grantDrops(drops); err != nil {
				return err
			}
			if again, err := tx.finishTech(state, id); err != nil || len(again) != 0 {
				t.Fatalf("repeated research %d: %v %v", id, again, err)
			}
		}
		return nil
	})
	state := is146Island(t, g, c)
	for id, awards := range productionTechAwards {
		if state.techFinished(id) != 1 {
			t.Fatalf("lost technology %d", id)
		}
		for _, award := range awards {
			key := award[1]
			if award[0] == dropTypeIslandItem {
				letters++
				if state.islandItemCount(key) != 1 {
					t.Fatalf("lost letter %d", key)
				}
				continue
			}
			abilities++
			if initial.productionHasAbility(key) || !state.productionHasAbility(key) {
				t.Fatalf("tech %d ability %d given early or lost", id, key)
			}
			a := productionAbilities[key]
			switch a.Type {
			case islandAbilitySlot:
				slot := productionSlots[a.Effect]
				build := state.building(slot.Place)
				if handArea(build, a.Effect) == nil && appointArea(build, a.Effect) == nil {
					t.Fatalf("missing slot %d at %d", a.Effect, slot.Place)
				}
			case islandAbilityFormula:
				if !state.formulaUnlocked(a.Effect) {
					t.Fatalf("recipe %d still locked", a.Effect)
				}
			case islandAbilityRestaurant:
				if state.restaurant(a.Effect) == nil {
					t.Fatalf("restaurant %d missing", a.Effect)
				}
			}
		}
	}
	if abilities != 238 || letters != 7 || state.dailyOrderLimit() != 15 || islandSupplyFetchMax(state) != 5 || state.islandCapacity() != before+320 {
		t.Fatalf("abilities=%d letters=%d orders=%d supplies=%d storage delta=%d", abilities, letters, state.dailyOrderLimit(), islandSupplyFetchMax(state), state.islandCapacity()-before)
	}
	if state.private().GetFishSys().GetFishRod() != 3 || len(state.building(101).HandList) != 36 || len(state.building(501).HandList) != 16 {
		t.Fatal("rod or field expansions missing")
	}
}

func TestCNIslandTechRanch(t *testing.T) {
	g, c := il150Fixture(t)
	claim := func(id uint32) {
		t.Helper()
		must(t, g.handleIslandDelegationAward(c, queueTechAward(t, g, c, id)))
	}
	claim(400001) // Unlock poultry and leather by-products.
	for _, farm := range []struct {
		slot, formula, firstTech, levels   uint32
		firstAnimal, product, base, second uint32
	}{
		{9031, 101013, 410301, 5, 11, 2601, 5, 2602},
		{9032, 101015, 420302, 3, 1, 2600, 4, 0},
		{9033, 101016, 430302, 3, 31, 2603, 4, 2604},
		{9034, 101018, 440302, 3, 41, 2605, 4, 0},
	} {
		if farm.slot != 9031 {
			claim(farm.firstTech - 1) // Open the pen before expanding it.
		}
		for level := uint32(0); level <= farm.levels; level++ {
			if level > 0 {
				claim(farm.firstTech + level - 1)
			}
			state := is146Island(t, g, c)
			area := appointArea(state.building(productionPlacePasture), farm.slot)
			animals := area.GetPartList()
			if uint32(len(animals)) != 2*(level+1) || animalCost(productionPlacePasture, area) != 2*level {
				t.Fatalf("slot %d level %d: animals %v", farm.slot, level, animals)
			}
			for i, animal := range animals {
				if animal != farm.firstAnimal+uint32(i) {
					t.Fatalf("wrong animal on slot %d: %v", farm.slot, animals)
				}
			}
			// Three cycles include a full secondary product period.
			job := &protobuf.PB_ISLAND_SHIP_APPOINT{
				FormulaId: proto.Uint32(farm.formula), TimesExtra: partEffects(productionPlacePasture, area, 3),
			}
			drops := returnDrops(farm.formula, state.delegationReturn(area, job, 0, 3))
			if len(drops) == 0 || drops[0].GetId() != farm.product || drops[0].GetNumber() != 3*farm.base*(level+1) {
				t.Fatalf("slot %d level %d: main %v", farm.slot, level, drops)
			}
			if farm.second == 0 {
				if len(drops) != 1 {
					t.Fatalf("unexpected secondary product %v", drops)
				}
			} else if len(drops) != 2 || drops[1].GetId() != farm.second || drops[1].GetNumber() != 4*(level+1) {
				t.Fatalf("slot %d level %d: second %v", farm.slot, level, drops)
			}
		}
	}
}

func TestCNIslandTechRanchRecovery(t *testing.T) {
	g, c := il150Fixture(t)
	is146Edit(t, g, c, func(_ *Tx, s *islandState) error {
		s.public().Tech = &protobuf.PB_ISLAND_TECH{FinishList: []uint32{430302, 430301, 430302, 400001}}
		s.addIslandItem(3002, 11)
		return nil
	})
	for range 2 {
		must(t, g.handleIslandData(c, &protobuf.CS_21200{IslandId: proto.Uint32(c.CommanderID)}))
		s := is146Island(t, g, c)
		area := appointArea(s.building(productionPlacePasture), 9033)
		if !slices.Equal(area.GetPartList(), []uint32{31, 32, 33, 34}) || !s.productionHasAbility(15023) || !s.productionHasAbility(15024) {
			t.Fatalf("restored cattle: %v", area)
		}
	}
	start := &protobuf.CS_21501{
		BuildId: proto.Uint32(productionPlacePasture), AreaId: proto.Uint32(9033), ShipId: proto.Uint32(islandNpcShipID),
		FormulaId: proto.Uint32(101016), Num: proto.Uint32(3),
	}
	must(t, g.handleIslandStartDelegation(c, start))
	is146Edit(t, g, c, func(_ *Tx, s *islandState) error {
		if s.islandItemCount(3002) != 11 || shipAppoint(s.building(productionPlacePasture), 9033) != nil {
			t.Fatal("started a cattle job with insufficient feed")
		}
		s.addIslandItem(3002, 1)
		return nil
	})
	must(t, g.handleIslandStartDelegation(c, start))
	// A later expansion must not retroactively change paid cycles.
	must(t, g.handleIslandDelegationAward(c, queueTechAward(t, g, c, 430303)))
	is146Edit(t, g, c, func(_ *Tx, s *islandState) error {
		build := s.building(productionPlacePasture)
		job := shipAppoint(build, 9033)
		if job == nil || s.islandItemCount(3002) != 0 || len(appointArea(build, 9033).GetPartList()) != 6 {
			t.Fatal("cattle job cost or expansion missing")
		}
		job.StartTime = proto.Uint32(1)
		return nil
	})
	must(t, g.handleIslandFinishDelegation(c, &protobuf.CS_21503{BuildId: start.BuildId, AreaId: start.AreaId}))
	for range 2 {
		must(t, g.handleIslandDelegationAward(c, &protobuf.CS_21505{BuildId: start.BuildId, AreaId: start.AreaId, Type: proto.Uint32(2)}))
		s := is146Island(t, g, c)
		if s.islandItemCount(2603) != 24 || s.islandItemCount(2604) != 8 || s.islandItemCount(3002) != 0 {
			t.Fatalf("milk=%d leather=%d feed=%d", s.islandItemCount(2603), s.islandItemCount(2604), s.islandItemCount(3002))
		}
	}
}

func TestCNIslandTechDelegation(t *testing.T) {
	g, c := il150Fixture(t)
	const tech = 100001
	const task = 10001141
	seed157(t, g, c, task)
	submit := func() { must(t, g.handleIslandTaskSubmit(c, &protobuf.CS_21038{TaskId: proto.Uint32(task)})) }
	submit()
	if s := is146Island(t, g, c); islandTask(s, task) == nil || len(s.public().ShipSys.InviteList) != 0 {
		t.Fatal("invitation before research")
	}
	is146Edit(t, g, c, func(tx *Tx, state *islandState) error {
		state.addIslandItem(islandItemFunds, 4000)
		return tx.grantDrops([]*protobuf.DROPINFO{dropInfo(dropTypeIslandAbility, 99025, 1)})
	})
	start := func(slot, id uint32) {
		must(t, g.handleIslandStartDelegation(c, &protobuf.CS_21501{
			BuildId: proto.Uint32(702), AreaId: proto.Uint32(slot), ShipId: proto.Uint32(islandNpcShipID),
			FormulaId: proto.Uint32(productionTechs[id].FormulaID), Num: proto.Uint32(1),
		}))
	}
	unlock := func(id uint32) { must(t, g.handleIslandUnlockTech(c, &protobuf.CS_21520{TechId: proto.Uint32(id)})) }
	finish := func() {
		must(t, g.handleIslandFinishDelegation(c, &protobuf.CS_21503{BuildId: proto.Uint32(702), AreaId: proto.Uint32(70201)}))
	}
	collect := func(kind uint32) {
		must(t, g.handleIslandDelegationAward(c, &protobuf.CS_21505{BuildId: proto.Uint32(702), AreaId: proto.Uint32(70201), Type: proto.Uint32(kind)}))
	}
	advance := func() {
		is146Edit(t, g, c, func(_ *Tx, state *islandState) error {
			job := shipAppoint(state.building(702), 70201)
			if job == nil {
				t.Fatal("missing running job")
			}
			job.StartTime = proto.Uint32(1)
			return nil
		})
	}
	start(70201, tech)
	unlock(110101)
	if s := is146Island(t, g, c); s.islandItemCount(islandItemFunds) != 4000 || s.formulaUnlocked(7110101) {
		t.Fatal("started locked research or ignored prerequisites")
	}
	unlock(tech)
	unlock(tech)
	must(t, g.handleIslandFinishTech(c, &protobuf.CS_21522{TechId: proto.Uint32(tech)}))
	start(70201, tech)
	start(70202, tech)
	advance()
	finish()
	start(70202, tech)
	s := is146Island(t, g, c)
	if s.techFinished(tech) != 0 || s.islandItemCount(islandItemFunds) != 3000 || shipAppoint(s.building(702), 70202) != nil || appointAward(s.building(702), 70201) == nil {
		t.Fatal("duplicate charge or premature completion")
	}
	collect(2)
	collect(2)
	start(70201, tech)
	s = is146Island(t, g, c)
	if s.techFinished(tech) != 1 || s.islandItemCount(islandItemFunds) != 3000 || len(s.public().ShipSys.InviteList) != 0 || appointAward(s.building(702), 70201) != nil {
		t.Fatal("wrong task-only completion")
	}
	submit()
	submit()
	if got := is146Island(t, g, c).public().ShipSys.InviteList; !slices.Equal(got, []uint32{10703}) {
		t.Fatalf("invitation list %v", got)
	}
	is146Edit(t, g, c, func(_ *Tx, s *islandState) error {
		s.public().Level = proto.Uint32(4)
		s.public().TaskInfo.TaskIdListFinish = append(s.public().TaskInfo.TaskIdListFinish, 10001070)
		return nil
	})
	unlock(110101)
	start(70201, 110101)
	advance()
	collect(1)
	collect(1)
	finish()
	collect(2)
	s = is146Island(t, g, c)
	if s.techFinished(110101) != 1 || s.orderSlot(102) == nil || formulaCount(appointArea(s.building(702), 70201), 7110101) != 1 || s.islandItemCount(islandItemFunds) != 2000 {
		t.Fatal("midway research collection missing or repeated")
	}
}

func TestCNIslandTechOrdersAndSpeed(t *testing.T) {
	g, c := il150Fixture(t)
	claim := func(id uint32) { must(t, g.handleIslandDelegationAward(c, queueTechAward(t, g, c, id))) }
	for i := uint32(0); i < 3; i++ {
		claim(110101 + i)
		state := is146Island(t, g, c)
		for slot := uint32(101); slot <= 105; slot++ {
			if (state.orderSlot(slot) != nil) != (slot <= 102+i) {
				t.Fatalf("order level %d slot %d", i+1, slot)
			}
		}
	}
	for i := uint32(0); i < 2; i++ {
		slot := 302 + i
		req := &protobuf.CS_21408{ShipSlotId: proto.Uint32(slot), Type: proto.Uint32(islandShipOpUnlock)}
		must(t, g.handleIslandShipOrderOp(c, req))
		if is146Island(t, g, c).shipSlot(slot) != nil {
			t.Fatalf("early transport slot %d", slot)
		}
		claim(610101 + i)
		must(t, g.handleIslandShipOrderOp(c, req))
		must(t, g.handleIslandShipOrderOp(c, req))
		s := is146Island(t, g, c)
		if s.shipSlot(slot).GetLoadTime() == 0 || len(s.orders().ShipSlotList) != int(i+1) {
			t.Fatalf("transport slot %d opened incorrectly", slot)
		}
	}
	for _, tc := range []struct{ tech, place, formula, bonus uint32 }{
		{210601, 402, 402001, 5}, {220601, 401, 401001, 5}, {460301, 201, 201001, 5}, {460302, 201, 201001, 10},
	} {
		s := is146Island(t, g, c)
		ship := s.workingShip(islandNpcShipID)
		before := cycleTimes(s, ship, tc.formula, 1, tc.place)[0]
		claim(tc.tech)
		s = is146Island(t, g, c)
		formula := productionFormulas[tc.formula]
		bonus := statGrade(shipStat(ship, formula.Attribute)).Effect + shipSkillEffect(ship, islandBuffShipProductRatio, tc.place) + tc.bonus
		want := uint32(math.Floor(float64(formula.Workload) / (float64(productionBaseEfficiency) * (1 + 0.01*float64(bonus)))))
		if got := cycleTimes(s, ship, tc.formula, 1, tc.place)[0]; got != want || got >= before || tc.tech == 210601 && s.islandAbilityEffects(islandAbilityProductMining) != 0 {
			t.Fatalf("technology %d cycle %d -> %d, want %d", tc.tech, before, got, want)
		}
	}
}

func TestCNIslandTechAppleAndRecovery(t *testing.T) {
	g, c := il150Fixture(t)
	is146Edit(t, g, c, func(_ *Tx, s *islandState) error {
		s.addIslandItem(islandItemFunds, 200)
		return nil
	})
	buy := func() {
		must(t, g.handleIslandShopBuy(c, &protobuf.CS_21018{GoodsList: []*protobuf.KVDATA2{{
			Key: proto.Uint32(10027), Value1: proto.Uint32(411016), Value2: proto.Uint32(1),
		}}}))
	}
	buy()
	if s := is146Island(t, g, c); !s.formulaUnlocked(501001) || s.islandItemCount(1016) != 0 || s.islandItemCount(islandItemFunds) != 200 {
		t.Fatal("apple production and seed purchase requirements mixed up")
	}
	must(t, g.handleIslandDelegationAward(c, queueTechAward(t, g, c, 500231)))
	buy()
	if s := is146Island(t, g, c); s.islandItemCount(1016) != 1 || s.islandItemCount(islandItemFunds) != 100 {
		t.Fatal("apple seed not sold at its configured price")
	}
	// Prior saves could have pre-opened buildings, missed other unlocks,
	// completed technologies out of order and consumed an access letter.
	is146Edit(t, g, c, func(tx *Tx, s *islandState) error {
		s.public().Tech.FinishList = append(s.public().Tech.FinishList, 520101, 520001, 110101, 110101, 120001, 460001)
		return tx.grantDrops([]*protobuf.DROPINFO{dropInfo(43, 2013, 1), dropInfo(43, 41002, 1)})
	})
	for range 2 {
		must(t, g.handleIslandData(c, &protobuf.CS_21200{IslandId: proto.Uint32(c.CommanderID)}))
		s := is146Island(t, g, c)
		if s.building(704) == nil || s.restaurant(602) == nil || appointArea(s.building(602), 9072) == nil || s.orderSlot(102) == nil || s.islandItemCount(200005) != 0 || s.private().GetFishSys().GetFishRod() != 3 {
			t.Fatal("legacy island recovery lost a site, replaced a rod or reissued a letter")
		}
		seen := map[uint32]bool{}
		for _, id := range s.public().AbilityList {
			if seen[id] {
				t.Fatalf("duplicate ability %d", id)
			}
			seen[id] = true
		}
	}
}

func TestCNIslandTechLetterRollback(t *testing.T) {
	g, c := il150Fixture(t)
	const letter, ship = 200005, 10517
	if productionTechLetters[ship] != letter {
		t.Fatal("new jersey letter mismatch")
	}
	request := queueTechAward(t, g, c, 120001)
	collect := func() error { return g.handleIslandDelegationAward(c, request) }
	invite := func(id uint32) error {
		return g.handleIslandShipInvite(c, &protobuf.CS_21609{ShipId: proto.Uint32(id)})
	}
	failSave := func(action func() error) {
		t.Helper()
		manualSQL(t, g, "CREATE TRIGGER fail_tech BEFORE UPDATE ON commander_islands BEGIN SELECT RAISE(ABORT,'tech rollback'); END")
		err := action()
		manualSQL(t, g, "DROP TRIGGER fail_tech")
		if err == nil || !strings.Contains(err.Error(), "tech rollback") {
			t.Fatalf("expected island save failure, got %v", err)
		}
	}
	failSave(collect)
	s := is146Island(t, g, c)
	if s.techFinished(120001) != 0 || s.islandItemCount(letter) != 0 || appointAward(s.building(702), 70201) == nil {
		t.Fatal("failed collection committed")
	}
	must(t, collect())
	must(t, collect())
	must(t, invite(70104))
	failSave(func() error { return invite(ship) })
	s = is146Island(t, g, c)
	if s.islandItemCount(letter) != 1 || s.islandShip(ship) != nil || s.islandShip(70104) != nil || appointAward(s.building(702), 70201) != nil {
		t.Fatal("lost letter on retry, wrong character or failed activation")
	}
	must(t, invite(ship))
	must(t, invite(ship))
	must(t, g.handleIslandDelegationAward(c, queueTechAward(t, g, c, 120001)))
	must(t, g.handleIslandData(c, &protobuf.CS_21200{IslandId: proto.Uint32(c.CommanderID)}))
	s = is146Island(t, g, c)
	if s.islandItemCount(letter) != 0 || s.islandShip(ship) == nil || s.techFinished(120001) != 1 || len(s.public().ShipSys.ShipList) != 1 {
		t.Fatal("activation failed or repeated")
	}
	is146Edit(t, g, c, func(_ *Tx, s *islandState) error {
		s.addIslandItem(200010, 1)
		s.public().ShipSys.InviteList = append(s.public().ShipSys.InviteList, 70104)
		return nil
	})
	must(t, invite(70104))
	if s := is146Island(t, g, c); s.islandShip(70104) == nil || s.islandItemCount(200010) != 1 || len(s.public().ShipSys.InviteList) != 0 {
		t.Fatal("existing invitation consumed a second entitlement")
	}
}

func TestCNIslandTechInvalidAward(t *testing.T) {
	g, c := il150Fixture(t)
	req := queueTechAward(t, g, c, 110101)
	for _, formula := range []uint32{7110101, 0} {
		is146Edit(t, g, c, func(_ *Tx, state *islandState) error {
			award := appointAward(state.building(702), 70201)
			award.FormulaId = proto.Uint32(formula)
			award.FormulaDropList[0].Id = proto.Uint32(0)
			return nil
		})
		must(t, g.handleIslandDelegationAward(c, req))
		s := is146Island(t, g, c)
		if appointAward(s.building(702), 70201) == nil || s.techFinished(110101) != 0 || s.productionHasAbility(13) || len(appointArea(s.building(702), 70201).FormulaList) != 0 {
			t.Fatalf("inconsistent formula %d consumed or counted", formula)
		}
	}
}
