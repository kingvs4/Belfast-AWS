package game

import (
	"context"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

func TestIslandCollectRespectsFormulaUnlock(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: player.ID}

	const (
		slot      = 2001
		formulaID = 401001
		ability   = 3601002
	)
	original := productionFormulas[formulaID]
	formula := original
	formula.UnlockType = ability
	productionFormulas[formulaID] = formula
	t.Cleanup(func() { productionFormulas[formulaID] = original })
	product := handProduct(formulaID)[0][0]

	if _, _, err := game.commit(ctx, player.ID, func(tx *Tx) error {
		state, err := tx.island()
		if err != nil {
			return err
		}
		mine := islandNewBuilding(productionPlaceMine)
		mine.BuildCollect.CollectList = []uint32{slot}
		state.public().BuildList = []*protobuf.PB_ISLAND_BUILD{mine}
		state.addIslandItem(islandGoldItem, 1000)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	read := func() *islandState {
		t.Helper()
		state, err := readIsland(ctx, game.DB.Queries, player.ID)
		if err != nil || state == nil {
			t.Fatalf("read persisted island: %v", err)
		}
		return state
	}
	manual := func() error {
		return game.handleIslandSlotCollect(client, &protobuf.CS_21507{
			BuildId: proto.Uint32(productionPlaceMine), AreaId: proto.Uint32(slot), Type: proto.Uint32(nodeNormal),
		})
	}
	auto := func() error {
		return game.handleIslandAutoCollect(client, &protobuf.CS_21539{
			Type: proto.Uint32(autoCollectNodes), ShipList: []uint32{islandNpcShipID},
		})
	}
	for _, test := range []struct {
		name string
		run  func() error
	}{
		{"manual", manual},
		{"automatic", auto},
	} {
		t.Run(test.name, func(t *testing.T) {
			reset := func() {
				t.Helper()
				if _, _, err := game.commit(ctx, player.ID, func(tx *Tx) error {
					state, err := tx.island()
					if err != nil {
						return err
					}
					build := state.building(productionPlaceMine)
					build.BuildCollect.GetNum = proto.Uint32(0)
					build.BuildCollect.RefreshTime = proto.Uint32(0)
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			reset()
			before := read()
			if err := test.run(); err != nil {
				t.Fatal(err)
			}
			after := read()
			if !proto.Equal(before.island, after.island) {
				t.Error("locked collection changed persisted products, gold, or node state")
			}
		})
	}
	if _, _, err := game.commit(ctx, player.ID, func(tx *Tx) error {
		state, err := tx.island()
		if err != nil {
			return err
		}
		state.public().AbilityList = append(state.public().AbilityList, ability)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	before := read()
	if err := manual(); err != nil {
		t.Fatal(err)
	}
	after := read()
	if after.islandItemCount(product) <= before.islandItemCount(product) {
		t.Fatal("unlocked manual collection granted no product")
	}
	if err := manual(); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(after.island, read().island) {
		t.Fatal("duplicate manual collection changed island before regrowth")
	}
}
