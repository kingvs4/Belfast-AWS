package game

import (
	"context"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
)

// 20 (夜班修复窗口 2026-12-07): the new server construction (type 85): pool 11
// "庆典新手建造" (1500 gold + 1 cube, 7/12/51/30%), no rate-up ship; 40 builds
// exchange for 107061 once. Rows 8044 8056 8083 8094 8105 8119 8134.

var nsbIDs = []uint32{8044, 8056, 8083, 8094, 8105, 8119, 8134}

func TestNewServerBuildRowsCanBeDrawn(t *testing.T) {
	fullManualFixture(t)
	for _, id := range nsbIDs {
		config, ok := activityConfigs[id]
		if !ok || config.Type != activityTypeNewServerBuild || !activityBuildPools[id] {
			t.Fatalf("activity %d: %+v ok=%v", id, config, ok)
		}
		draw := activityBuildSetup(config)
		if draw == nil {
			t.Fatalf("activity %d can't be drawn", id)
		}
		want := map[uint32]float64{5: 7, 4: 12, 3: 51, 2: 30}
		for _, r := range draw.rates {
			if want[r.rarity] != r.rate {
				t.Fatalf("activity %d rarity %d share %v", id, r.rarity, r.rate)
			}
			delete(want, r.rarity)
		}
		if len(want) != 0 || len(draw.ups) != 0 {
			t.Fatalf("activity %d: shares missing %v, rate-up %v", id, want, draw.ups)
		}
	}
}

func TestNewServerBuildBuildsAndExchanges(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	id := uint32(8119)
	openForTest(t, id)
	abRolls(t, 0.5) // some rarity, the first of its ships
	op := func(cmd, arg1, arg2 uint32) { _ = game.handleActivityOperation(client, ops(id, cmd, arg1, arg2)) }
	op(1, 1, 0) // no money
	if len(abBuilds(t, game, player.ID)) != 0 {
		t.Fatal("built with no gold")
	}
	abFund(t, game, player.ID, 100000, 100)
	gold, cubes := abGold(t, game, player.ID), abCubes(t, game, player.ID)
	op(1, 2, 0)
	builds := abBuilds(t, game, player.ID)
	if len(builds) != 2 || builds[0].PoolID != 11 {
		t.Fatalf("builds %+v", builds)
	}
	if abGold(t, game, player.ID) != gold-3000 || abCubes(t, game, player.ID) != cubes-2 {
		t.Fatalf("paid %d gold %d cubes, want 3000 and 2", gold-abGold(t, game, player.ID), cubes-abCubes(t, game, player.ID))
	}
	if got := state(t, game, player.ID, id).Data1; got != 2 {
		t.Fatalf("data1 %d, want 2 builds", got)
	}
	op(2, 0, 0) // 2 of 40
	if state(t, game, player.ID, id).Data2 != 0 {
		t.Fatal("exchanged with 2 builds")
	}
	st := state(t, game, player.ID, id)
	st.Data1 = 40
	if err := game.DB.SaveActivity(context.Background(), db.SaveActivityParams(st)); err != nil {
		t.Fatal(err)
	}
	op(2, 0, 0)
	if got := state(t, game, player.ID, id).Data2; got != 1 {
		t.Fatalf("data2 %d after the exchange, want 1", got)
	}
	op(2, 0, 0) // once only
	if got := state(t, game, player.ID, id).Data2; got != 1 {
		t.Fatalf("exchanged twice: data2 %d", got)
	}
}
