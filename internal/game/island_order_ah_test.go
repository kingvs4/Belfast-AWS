package game

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

func TestIslandOrderReplaceAfterDailyLimitResets(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: player.ID}
	commit := func(update func(*islandState) error) {
		t.Helper()
		if _, _, err := game.commit(ctx, player.ID, func(tx *Tx) error {
			state, err := tx.island()
			if err != nil {
				return err
			}
			return update(state)
		}); err != nil {
			t.Fatal(err)
		}
	}
	read := func() *islandState {
		t.Helper()
		state, err := readIsland(ctx, game.DB.Queries, player.ID)
		if err != nil || state == nil {
			t.Fatalf("read persisted island: %v", err)
		}
		return state
	}
	var id uint32
	now := serverNow()
	commit(func(state *islandState) error {
		if _, err := islandOrdersUpdate(state, now); err != nil {
			return err
		}
		for _, slot := range state.orders().GetSlotList() {
			if slot.GetType() != islandOrderNormal {
				continue
			}
			id = slot.GetId()
			for _, item := range slot.GetCost() {
				state.addIslandItem(item.GetId(), item.GetNum())
			}
			break
		}
		state.orders().DailySlotNum = proto.Uint32(state.dailyOrderLimit() - 1)
		return nil
	})
	start := read()
	if id == 0 || len(start.orderSlot(id).GetCost()) == 0 {
		t.Fatal("configured common order was not generated")
	}
	commit(func(state *islandState) error {
		_, err := islandOrdersUpdate(state, now)
		return err
	})
	if !proto.Equal(start.orderSlot(id), read().orderSlot(id)) {
		t.Fatal("same-day refresh changed the order")
	}

	submit := func(slot uint32) {
		t.Helper()
		if err := game.handleIslandOrderSubmit(client, &protobuf.CS_21401{SlotId: proto.Uint32(slot)}); err != nil {
			t.Fatal(err)
		}
	}
	submit(id)
	after := read()
	fundsBefore := start.islandItemCount(islandItemFunds)
	if after.islandItemCount(islandItemFunds) <= fundsBefore || after.orderSlot(id).GetViewFlag() != islandOrderTomorrow {
		t.Fatal("submission failed to pay the reward or defer the next slot")
	}
	submit(id)
	submit(0)
	if !proto.Equal(after.island, read().island) {
		t.Fatal("duplicate or invalid submission changed the island")
	}

	// Reopen the persisted slot at the next server day without changing the host clock.
	commit(func(state *islandState) error {
		slot := state.orderSlot(id)
		slot.SubmitTime = proto.Uint32(uint32(startOfDay(now).Unix()))
		var extra islandOrderExtra
		if _, err := state.getExtra(islandOrderExtraKey, &extra); err != nil {
			return err
		}
		extra.Day = startOfDay(now.AddDate(0, 0, -1)).Unix()
		return state.setExtra(islandOrderExtraKey, extra)
	})
	if err := game.handleIslandOrderReplace(client, &protobuf.CS_21403{SlotId: proto.Uint32(id)}); err != nil {
		t.Fatal(err)
	}
	next := read()
	if next.orders().GetDailySlotNum() != 0 || next.orderSlot(id).GetViewFlag() == islandOrderTomorrow {
		t.Fatal("previous-day slot did not become replaceable after the quota reset")
	}
}

func TestIslandShipOrderLoadAndClaimOnce(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: player.ID}
	var id uint32
	var ability uint32
	for key, config := range islandOrderAbilities {
		if config.Type == islandAbilityOrderSlot && islandOrderSlots[config.Effect].Type == islandOrderListShip {
			id, ability = config.Effect, key
			break
		}
	}
	if id == 0 {
		t.Fatal("no configured shipping slot ability")
	}
	update := func(change func(*islandState)) {
		t.Helper()
		if _, _, err := game.commit(ctx, player.ID, func(tx *Tx) error {
			state, err := tx.island()
			if err == nil {
				change(state)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	read := func() *islandState {
		t.Helper()
		state, err := readIsland(ctx, game.DB.Queries, player.ID)
		if err != nil || state == nil {
			t.Fatalf("read persisted island: %v", err)
		}
		return state
	}
	update(func(state *islandState) {
		state.public().AbilityList = append(state.public().AbilityList, ability)
		for _, cost := range islandOrderSlots[id].UnlockCost {
			if len(cost) >= 2 {
				state.addIslandItem(cost[0], cost[1])
			}
		}
	})
	op := func(kind, slot uint32) {
		t.Helper()
		if err := game.handleIslandShipOrderOp(client, &protobuf.CS_21408{
			Type: proto.Uint32(kind), ShipSlotId: proto.Uint32(slot),
		}); err != nil {
			t.Fatal(err)
		}
	}
	op(islandShipOpUnlock, id)
	start := read()
	slot := start.shipSlot(id)
	if slot == nil || len(slot.GetCost()) == 0 || len(slot.GetReward()) == 0 {
		t.Fatal("unlock did not generate load and reward")
	}
	var items []uint32
	update(func(state *islandState) {
		for _, load := range slot.GetCost() {
			items = append(items, load.GetId())
			state.addIslandItem(load.GetId(), load.GetNum())
		}
	})
	if err := game.handleIslandShipOrderLoad(client, &protobuf.CS_21416{
		ShipSlotId: proto.Uint32(id), ItemId: items,
	}); err != nil {
		t.Fatal(err)
	}
	loaded := read()
	if loaded.shipSlot(id).GetState() != islandShipSlotSubmited {
		t.Fatal("fully loaded order ship did not sail")
	}
	op(islandShipOpGetAward, id)
	if !proto.Equal(loaded.island, read().island) {
		t.Fatal("early claim changed island")
	}
	update(func(state *islandState) {
		state.shipSlot(id).GetTime = proto.Uint32(uint32(serverNow().Add(-time.Minute).Unix()))
	})
	before := read()
	op(islandShipOpGetAward, id)
	after := read()
	if after.shipSlot(id).GetState() != islandShipSlotWaiting ||
		!slices.ContainsFunc(slot.GetReward(), func(item *protobuf.PB_ISLAND_ITEM) bool {
			return after.islandItemCount(item.GetId()) > before.islandItemCount(item.GetId())
		}) {
		t.Fatal("claim failed to reward the island and reset the ship slot")
	}
	op(islandShipOpGetAward, id)
	op(islandShipOpGetAward, 0)
	if !proto.Equal(after.island, read().island) {
		t.Fatal("duplicate or invalid claim changed the island")
	}
}
