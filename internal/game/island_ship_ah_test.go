package game

import (
	"context"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

func TestIslandShipInvitationAndFollowerPersistence(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: player.ID}
	var id uint32
	for _, candidate := range slices.Sorted(maps.Keys(islandShipConfigs)) {
		if candidate != islandNpcShipID {
			id = candidate
			break
		}
	}
	if id == 0 {
		t.Fatal("no island character configured")
	}
	if _, _, err := game.commit(ctx, player.ID, func(tx *Tx) error {
		state, err := tx.island()
		if err == nil {
			state.public().ShipSys.InviteList = append(state.public().ShipSys.InviteList, id)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	invite := &protobuf.CS_21609{ShipId: proto.Uint32(id)}
	follow := &protobuf.CS_21630{ShipId: proto.Uint32(id), Type: proto.Uint32(islandFollowerAdd)}
	for range 2 {
		if err := game.handleIslandShipInvite(client, invite); err != nil {
			t.Fatal(err)
		}
		if err := game.handleIslandFollower(client, follow); err != nil {
			t.Fatal(err)
		}
	}
	state, err := readIsland(ctx, game.DB.Queries, player.ID)
	if err != nil || state == nil {
		t.Fatalf("read persisted island: %v", err)
	}
	count := 0
	for _, ship := range state.public().GetShipSys().GetShipList() {
		if ship.GetId() == id {
			count++
		}
	}
	if count != 1 || slices.Contains(state.public().GetShipSys().GetInviteList(), id) ||
		!slices.Equal(state.private().GetFollowShips(), []uint32{id}) {
		t.Fatal("invitation or follower registration was not persisted exactly once")
	}
	islandShipsDaily(state, serverNow().Add(24*time.Hour))
	if state.islandShip(id) == nil || !slices.Equal(state.private().GetFollowShips(), []uint32{id}) {
		t.Fatal("daily reset changed ownership or follower selection")
	}
}
