package game

import (
	"context"
	"maps"
	"slices"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

func TestIslandDrawTableExhaustionAndClaimLimit(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: player.ID}
	const activityID = 990009
	config, ok := activitySnapshot().configs[activityID]
	draw := islandDraw.configs[activityID]
	if !ok || len(draw.RewardList) == 0 || len(draw.RewardAcc) == 0 {
		t.Fatal("no CN draw tables for the fixture")
	}
	expected := map[uint32]uint32{}
	var total uint32
	for _, row := range draw.RewardList {
		expected[row[0]] += row[1]
		total += row[1]
	}
	if _, _, err := game.commit(ctx, player.ID, func(tx *Tx) error {
		return tx.addDrawTickets(activityID, total+1)
	}); err != nil {
		t.Fatal(err)
	}
	send := func(cmd, arg uint32) {
		t.Helper()
		if err := game.islandDrawOperation(client, config, &protobuf.CS_11202{
			ActivityId: proto.Uint32(activityID), Cmd: proto.Uint32(cmd), Arg1: proto.Uint32(arg),
		}); err != nil {
			t.Fatal(err)
		}
	}
	state := func() db.CommanderActivity {
		t.Helper()
		row, err := activityState(ctx, game.DB.Queries, player.ID, config)
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	values := func() map[uint32][]*protobuf.KEYVALUE_P11 {
		t.Helper()
		lists, err := activityKeyValues(ctx, game.DB.Queries, player.ID)
		if err != nil {
			t.Fatal(err)
		}
		return lists[activityID]
	}

	send(3, draw.RewardAcc[0][0])
	if len(islandDrawClaims(values())) != 0 {
		t.Fatal("claim before count threshold succeeded")
	}
	send(2, total)
	drawn := map[uint32]uint32{}
	for _, row := range values()[virtualBagList] {
		drawn[row.GetKey()] = row.GetValue()
	}
	if !maps.Equal(drawn, expected) || state().Data2 != total || state().Data1 != 1 {
		t.Fatal("exhausting the box did not use exactly the configured copies")
	}
	send(2, 1)
	if state().Data1 != 1 || state().Data2 != total {
		t.Fatal("empty draw box consumed a ticket")
	}

	for _, entry := range draw.RewardAcc {
		for range entry[1] {
			send(3, entry[0])
		}
	}
	claims := islandDrawClaims(values())
	send(3, draw.RewardAcc[0][0])
	if len(claims) != len(draw.AccCountList) || !slices.Equal(claims, islandDrawClaims(values())) {
		t.Fatal("cumulative awards did not stop at the configured limit")
	}
}

func TestIslandInventoryCapacity(t *testing.T) {
	_, player, now := fullManualFixture(t)
	state := newIsland(player.ID, uint32(now.Unix()))
	const nextItem = 1001
	capacity := state.islandCapacity()
	for _, id := range slices.Sorted(maps.Keys(islandItems)) {
		if state.islandUsedSlots() == capacity {
			break
		}
		if id != nextItem && islandItems[id].Type == islandItemMaterial {
			state.addIslandItem(id, 1)
		}
	}
	if state.islandUsedSlots() != capacity {
		t.Fatal("fixture could not fill the warehouse from CN materials")
	}
	if room := state.islandItemRoom(nextItem, 1); room != 0 || !state.islandItemOverflows(nextItem, 1) {
		t.Fatal("full warehouse did not redirect a new material to overflow")
	}
	if room := state.islandItemRoom(islandItemGold, 10); room != 10 {
		t.Fatal("full warehouse refused a currency that does not use a slot")
	}
}
