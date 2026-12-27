package game

import (
	"context"
	"fmt"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
	"github.com/ggmolly/belfast/internal/region"
	"google.golang.org/protobuf/proto"
)

func TestIslandComboFormulaLoad(t *testing.T) {
	if err := region.Set("CN"); err != nil {
		t.Fatal(err)
	}
	if err := loadIslandProductionData(); err != nil {
		t.Fatal(err)
	}
	if got := len(productionFormulas); got != 360 {
		t.Errorf("loaded %d/360 production formulas", got)
	}
	for _, id := range []uint32{601101, 601102, 602101, 602102, 602103, 603101, 603102, 603103, 604101, 604102, 901101, 901102, 901103} {
		if _, ok := productionFormulas[id]; !ok {
			t.Errorf("combo formula %d was skipped", id)
		}
	}
	if got := len(productionCombos); got != 13 {
		t.Fatalf("loaded %d/13 combo conditions", got)
	}
	for id, formula := range productionFormulas {
		if formula.UnlockType != -1 {
			continue
		}
		if got := len(productionCombos[id].UnlockCondition); got != 2 {
			t.Errorf("combo formula %d has %d conditions, want 2", id, got)
		}
	}
	t.Logf("loaded %d formulas and %d combos", len(productionFormulas), len(productionCombos))
}

func TestIslandComboFormulaUnlock(t *testing.T) {
	if err := region.Set("CN"); err != nil {
		t.Fatal(err)
	}
	if err := loadIslandProductionData(); err != nil {
		t.Fatal(err)
	}

	state := &islandState{island: &protobuf.PB_ISLAND{
		PublicData:  &protobuf.PB_ISLAND_PUBLIC{},
		PrivateData: &protobuf.PB_ISLAND_PRIVATE{},
	}}
	if !state.formulaUnlocked(101001) || state.formulaUnlocked(601002) || state.formulaUnlocked(0) {
		t.Fatal("no-ability, ability-locked, or unknown formula returned the wrong result")
	}
	state.public().AbilityList = []uint32{3601002, 3601101}
	if !state.formulaUnlocked(601002) || state.formulaUnlocked(601101) {
		t.Fatal("ordinary ability or combo without history returned the wrong result")
	}
	state.public().AbilityList = nil
	state.private().FormulaNum = []*protobuf.PB_USE_FORMULA{
		{Id: proto.Uint32(601002), Num: proto.Uint32(5)},
		{Id: proto.Uint32(601004), Num: proto.Uint32(4)},
	}
	if state.formulaUnlocked(601101) {
		t.Fatal("one prerequisite cycle is still missing")
	}
	state.private().FormulaNum[1].Num = proto.Uint32(5)
	if !state.formulaUnlocked(601101) {
		t.Fatal("both prerequisites meet the threshold")
	}
}

func TestIslandComboDelegationAndCollection(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: player.ID}

	for _, tc := range []struct {
		place, slot, combo, first, second, product uint32
	}{
		{601, 9061, 601101, 601002, 601004, 3101},
		{602, 9071, 602101, 602005, 602001, 3103},
		{901, 9041, 901101, 901001, 901004, 3111},
	} {
		t.Run(fmt.Sprint(tc.combo), func(t *testing.T) {
			getState := func() *islandState {
				t.Helper()
				state, err := readIsland(ctx, game.DB.Queries, player.ID)
				if err != nil {
					t.Fatal(err)
				}
				if state == nil {
					t.Fatal("test island was not saved")
				}
				return state
			}
			_, _, err := game.commit(ctx, player.ID, func(tx *Tx) error {
				state, err := tx.island()
				if err != nil {
					return err
				}
				if state.building(tc.place) == nil {
					state.public().BuildList = append(state.public().BuildList, islandNewBuilding(tc.place))
				}
				for _, id := range []uint32{tc.first, tc.second} {
					formula := productionFormulas[id]
					if formula.UnlockType > 0 {
						state.public().AbilityList = append(state.public().AbilityList, uint32(formula.UnlockType))
					}
					for _, cost := range productionPairs(formula.CommissionCost) {
						state.addIslandItem(cost[0], cost[1]*5)
					}
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}

			start := func(id, cycles uint32) {
				t.Helper()
				if err := game.handleIslandStartDelegation(client, &protobuf.CS_21501{
					BuildId: proto.Uint32(tc.place), AreaId: proto.Uint32(tc.slot),
					ShipId: proto.Uint32(islandNpcShipID), FormulaId: proto.Uint32(id), Num: proto.Uint32(cycles),
				}); err != nil {
					t.Fatal(err)
				}
			}
			award := func() {
				t.Helper()
				if err := game.handleIslandDelegationAward(client, &protobuf.CS_21505{
					BuildId: proto.Uint32(tc.place), AreaId: proto.Uint32(tc.slot), Type: proto.Uint32(2),
				}); err != nil {
					t.Fatal(err)
				}
			}
			produce := func(id, cycles uint32) {
				t.Helper()
				start(id, cycles)
				// Move the synthetic appointment into the past instead of waiting for it.
				_, _, err := game.commit(ctx, player.ID, func(tx *Tx) error {
					state, err := tx.island()
					if err != nil {
						return err
					}
					appoint := shipAppoint(state.building(tc.place), tc.slot)
					if appoint == nil || appoint.GetFormulaId() != id {
						return fmt.Errorf("formula %d was refused", id)
					}
					appoint.StartTime = proto.Uint32(1)
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
				if err := game.handleIslandFinishDelegation(client, &protobuf.CS_21503{
					BuildId: proto.Uint32(tc.place), AreaId: proto.Uint32(tc.slot),
				}); err != nil {
					t.Fatal(err)
				}
				if got := appointAward(getState().building(tc.place), tc.slot).GetFormulaId(); got != id {
					t.Fatalf("pending award formula = %d, want %d", got, id)
				}
				award()
				if appointAward(getState().building(tc.place), tc.slot) != nil {
					t.Fatal("collected award remained pending")
				}
			}

			start(tc.combo, 1)
			award()
			state := getState()
			if state.formulaUnlocked(tc.combo) || shipAppoint(state.building(tc.place), tc.slot) != nil || state.islandItemCount(tc.product) != 0 {
				t.Fatal("combo started or yielded a product with no history")
			}
			produce(tc.first, 5)
			produce(tc.second, 4)
			state = getState()
			before := state.islandItemCount(tc.product)
			start(tc.combo, 1)
			award()
			state = getState()
			if state.formulaUnlocked(tc.combo) || shipAppoint(state.building(tc.place), tc.slot) != nil || state.islandItemCount(tc.product) != before {
				t.Fatal("combo started or yielded a product at 5+4")
			}
			produce(tc.second, 1)
			if !getState().formulaUnlocked(tc.combo) {
				t.Fatal("combo did not unlock after collecting its fifth prerequisite cycle")
			}
			produce(tc.combo, 1)
			if got := getState().islandItemCount(tc.product); got != before+1 {
				t.Fatalf("combo product %d count = %d, want %d", tc.product, got, before+1)
			}
			award()
			if got := getState().islandItemCount(tc.product); got != before+1 {
				t.Fatalf("repeated collection changed product count to %d", got)
			}
		})
	}
}
