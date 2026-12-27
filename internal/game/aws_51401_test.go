package game

import (
	"context"
	"slices"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
)

// A3c (夜班修复窗口 2026-12-06): activity 51401, 真理学院 limited construction
// (type 1, pool 4). Same machinery as 1000147; the data it needed (the two
// ships' groups and build times) is in this change. Static evidence only.

const lcActivity = 51401

func TestLimitedBuild51401SetupMatchesThePoolPage(t *testing.T) {
	fullManualFixture(t)
	draw := activityBuildSetup(activityConfigs[lcActivity])
	if draw == nil {
		t.Fatal("pool 4 of activity 51401 can't be drawn (ship data or build times missing?)")
	}
	if draw.pool.Gold != 1500 || draw.pool.Item != 20001 || draw.pool.ItemCount != 2 || draw.pool.ExchangeCount != 2 {
		t.Fatalf("pool 4 costs: %+v", draw.pool)
	}
	want := map[uint32]float64{5: 7, 4: 12, 3: 51, 2: 30} // the page: 7 / 12 / 51 / 30 %
	for _, r := range draw.rates {
		if want[r.rarity] != r.rate {
			t.Fatalf("rarity %d share %v, the page shows %v", r.rarity, r.rate, want[r.rarity])
		}
		delete(want, r.rarity)
	}
	if len(want) != 0 {
		t.Fatalf("rarities missing: %v", want)
	}
	for _, template := range []uint32{702131, 705101} {
		var chance float64
		for _, up := range draw.ups[5] {
			if up.template == template {
				chance = up.share * want2(draw, 5)
			}
		}
		if chance < 2-1e-9 || chance > 2+1e-9 {
			t.Fatalf("ship %d: %v%% of a build, the page shows 2%%", template, chance)
		}
		if buildTimes[template] == 0 {
			t.Fatalf("ship %d has no build time", template)
		}
		if _, ok := ownableShip(template); !ok {
			t.Fatalf("ship %d can't be given", template)
		}
	}
}

func TestLimitedBuild51401BuildsAndRefusesExchange(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: player.ID}
	openForTest(t, lcActivity)
	abFund(t, game, player.ID, 100000, 100)
	gold, cubes := abGold(t, game, player.ID), abCubes(t, game, player.ID)

	abRolls(t, 0.05, 0.1) // super rare, first rate-up ship
	if err := game.handleActivityOperation(client, ops(lcActivity, 1, 1, 0)); err != nil {
		t.Fatal(err)
	}
	builds := abBuilds(t, game, player.ID)
	if len(builds) != 1 || builds[0].PoolID != 4 || builds[0].TemplateID != 702131 || builds[0].Duration != buildTimes[702131] {
		t.Fatalf("builds %+v", builds)
	}
	if abGold(t, game, player.ID) != gold-1500 || abCubes(t, game, player.ID) != cubes-2 {
		t.Fatalf("payment: gold %d (was %d), cubes %d (was %d)", abGold(t, game, player.ID), gold, abCubes(t, game, player.ID), cubes)
	}
	if points, err := buildPoints(ctx, game.DB.Queries, player.ID); err != nil || points != 2 {
		t.Fatalf("build points %d %v, a build in pool 4 gives 2", points, err)
	}
	if st := state(t, game, player.ID, lcActivity); st.Data1 != 1 {
		t.Fatalf("activity data1 %d", st.Data1)
	}
	// second rate-up ship
	abRolls(t, 0.05, 0.4)
	if err := game.handleActivityOperation(client, ops(lcActivity, 1, 1, 0)); err != nil {
		t.Fatal(err)
	}
	if builds := abBuilds(t, game, player.ID); len(builds) != 2 || builds[1].TemplateID != 705101 {
		t.Fatalf("builds %+v", builds)
	}
	// no accumulated exchange for 51401: cmd 2 is refused, whatever data1 is
	st := state(t, game, player.ID, lcActivity)
	st.Data1 = 5000
	if err := game.DB.SaveActivity(ctx, db.SaveActivityParams(st)); err != nil {
		t.Fatal(err)
	}
	if err := game.handleActivityOperation(client, ops(lcActivity, 2, 0, 0)); err != nil {
		t.Fatal(err)
	}
	ships, err := game.DB.ListShipsByCommander(ctx, player.ID)
	if err != nil {
		t.Fatal(err)
	}
	if state(t, game, player.ID, lcActivity).Data2 != 0 || slices.ContainsFunc(ships, func(s db.Ship) bool { return s.TemplateID == 702131 || s.TemplateID == 705101 }) {
		t.Fatal("an exchange nobody defined gave something")
	}
}
