package game

import (
	"context"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

func TestIslandTradeConcurrentRequestsRespectQuota(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: player.ID}
	if _, _, err := game.commit(ctx, player.ID, func(tx *Tx) error {
		state, err := tx.island()
		if err != nil {
			return err
		}
		state.public().Level = proto.Uint32(islandTradeUnlockLevel)
		info := state.public().TaskInfo
		info.TaskIdListFinish = append(info.TaskIdListFinish, islandTradeUnlockTask)
		state.public().Treasure.WeekBuyNum = proto.Uint32(islandSocialConfig.tradeLimit[0] - 1)
		state.addIslandItem(islandItemGold, 10000)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := game.joinIsland(ctx, client, player.ID); err != nil {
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
	trade := func(id uint32) error {
		return game.handleIslandTrade(client, &protobuf.CS_21240{
			IslandId: proto.Uint32(id), Type: proto.Uint32(islandTradeBuy), Num: proto.Uint32(1),
		})
	}
	before := read()
	if err := trade(player.ID + 1); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(before.island, read().island) {
		t.Fatal("request for a market outside the current island changed balances")
	}
	start := make(chan struct{})
	done := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			done <- trade(player.ID)
		}()
	}
	close(start)
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	after := read()
	price := islandTradeLatest(before.public().Treasure).GetPrice() * islandSocialConfig.tradeBuy / 100
	if after.public().Treasure.GetWeekBuyNum() != islandSocialConfig.tradeLimit[0] ||
		after.islandItemCount(islandItemPearl) != before.islandItemCount(islandItemPearl)+1 ||
		after.islandItemCount(islandItemGold) != before.islandItemCount(islandItemGold)-price {
		t.Fatal("concurrent requests did not settle exactly one purchase at the final quota")
	}
}

func TestIslandSignInResetsAfterServerDay(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: player.ID}
	sign := func() {
		t.Helper()
		if err := game.handleIslandSignIn(client, &protobuf.CS_21310{}); err != nil {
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
	sign()
	first := read()
	if first.daily(islandDailySignIn) != 1 || first.public().GetTreeGiftCount() != islandSocialConfig.giftCount {
		t.Fatal("sign-in did not create today's supplies")
	}
	sign()
	if !proto.Equal(first.island, read().island) {
		t.Fatal("duplicate sign-in changed the island")
	}
	if _, _, err := game.commit(ctx, player.ID, func(tx *Tx) error {
		state, err := tx.island()
		if err != nil {
			return err
		}
		state.private().DailyTimestamp = proto.Uint32(uint32(startOfDay(serverNow()).Unix() - 1))
		state.public().TreeGiftCount = proto.Uint32(0)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	sign()
	after := read()
	if after.daily(islandDailySignIn) != 1 || after.public().GetTreeGiftCount() != islandSocialConfig.giftCount {
		t.Fatal("new server day did not allow sign-in again")
	}
}
