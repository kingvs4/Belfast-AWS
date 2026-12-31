package game

import (
	"context"
	"slices"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
)

// 社区修复补丁 21 (2026-12-07): the 66 historical limited constructions whose
// config_data was emptied (activity_build_up.json): the exchange row's ship and
// the ships the client names in buildship_tip are their rate-up ships (the
// weights are 自拟).

func TestHistoricalBuildPoolsAreServed(t *testing.T) {
	fullManualFixture(t)
	if len(activityBuildUps) != 66 {
		t.Fatalf("activity_build_up has %d pools, want 66", len(activityBuildUps))
	}
	withUp, noUp, headlines := 0, 0, 0
	for id, ups := range activityBuildUps {
		config, ok := activityConfigs[id]
		if !ok || config.Type != activityTypeBuildShip || !activityBuildEnabled(id) {
			t.Fatalf("activity %d: %+v ok=%v", id, config, ok)
		}
		draw := activityBuildSetup(config)
		if draw == nil {
			t.Fatalf("activity %d (pool %d) can't be drawn", id, config.ConfigID)
		}
		total := 0.0
		for _, r := range draw.rates {
			total += r.rate
		}
		if total < 99.9 || total > 100.1 {
			t.Fatalf("activity %d: rarity shares add up to %v", id, total)
		}
		served := 0
		for _, list := range draw.ups {
			served += len(list)
		}
		if served > len(ups) {
			t.Fatalf("activity %d serves %d rate-up ships of %d", id, served, len(ups))
		}
		if served > 0 {
			withUp++
		} else {
			noUp++
		}
		if row, has := activityBuildExchanges[id]; has {
			if len(row.Ships) != 1 {
				t.Fatalf("activity %d exchange row %+v", id, row)
			}
			if len(draw.ups[6]) == 1 && draw.ups[6][0].template == row.Ships[0] {
				headlines++
			}
		}
	}
	t.Logf("66 pools: %d with rate-up ships, %d without; %d exchange ships are the rate-up ship", withUp, noUp, headlines)
	if withUp < 40 || headlines < 20 {
		t.Fatalf("only %d pools have rate-up ships, %d headline ships", withUp, headlines)
	}
	// the permanent pools and the 9 earlier ones stay as they were
	for _, id := range []uint32{1000141, 1000142} {
		if activityBuildEnabled(id) {
			t.Fatalf("permanent pool %d must not be served", id)
		}
	}
}

func TestHistoricalBuildPoolBuildsItsHeadlineShipAndExchanges(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	id := uint32(5005) // 云仙 303191, pool 10, 200 builds -> the ship
	config := openForTest(t, id)
	draw := activityBuildSetup(config)
	if draw == nil || len(draw.ups[6]) != 1 || draw.ups[6][0].template != 303191 {
		t.Fatalf("5005 draw: %+v", draw)
	}
	abRolls(t, 0.0) // the rarest share, then its rate-up ship
	abFund(t, game, player.ID, 100000, 100)
	gold := abGold(t, game, player.ID)
	_ = game.handleActivityOperation(client, ops(id, 1, 1, 0))
	builds := abBuilds(t, game, player.ID)
	if len(builds) != 1 || builds[0].TemplateID != 303191 || builds[0].PoolID != 10 {
		t.Fatalf("builds %+v", builds)
	}
	if got := gold - abGold(t, game, player.ID); got != draw.pool.Gold {
		t.Fatalf("paid %d gold, the pool costs %d", got, draw.pool.Gold)
	}
	if got := state(t, game, player.ID, id).Data1; got != 1 {
		t.Fatalf("data1 %d", got)
	}
	_ = game.handleActivityOperation(client, ops(id, 2, 0, 0)) // 1 of 200
	if state(t, game, player.ID, id).Data2 != 0 {
		t.Fatal("exchanged with 1 build")
	}
	st := state(t, game, player.ID, id)
	st.Data1 = 200
	if err := game.DB.SaveActivity(context.Background(), db.SaveActivityParams(st)); err != nil {
		t.Fatal(err)
	}
	_ = game.handleActivityOperation(client, ops(id, 2, 0, 0))
	if got := state(t, game, player.ID, id).Data2; got != 1 {
		t.Fatalf("data2 %d after the exchange", got)
	}
}

func TestHistoricalBuildPoolWithoutRateUpDrawsPermanentShips(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	var id uint32
	for candidate, ups := range activityBuildUps {
		if len(ups) == 0 && (id == 0 || candidate < id) {
			id = candidate
		}
	}
	if id == 0 {
		t.Fatal("no pool without rate-up ships")
	}
	config := openForTest(t, id)
	draw := activityBuildSetup(config)
	if draw == nil || len(draw.ups) != 0 {
		t.Fatalf("pool %d: %+v", id, draw)
	}
	abRolls(t, 0.5)
	abFund(t, game, player.ID, 100000, 100)
	_ = game.handleActivityOperation(client, ops(id, 1, 2, 0))
	builds := abBuilds(t, game, player.ID)
	if len(builds) != 2 {
		t.Fatalf("builds %+v", builds)
	}
	for _, build := range builds {
		found := false
		for _, ships := range draw.others {
			if slices.Contains(ships, build.TemplateID) {
				found = true
			}
		}
		if !found {
			t.Fatalf("built %d, not a permanent pool ship", build.TemplateID)
		}
	}
}

func TestGraftingNowLinksToHistoricalPools(t *testing.T) {
	fullManualFixture(t)
	linked, drawable := 0, 0
	for _, config := range activityConfigs {
		if config.Type != activityTypeGrafting {
			continue
		}
		link, _, ok := graftingLink(config)
		if !ok {
			continue
		}
		linked++
		if activityBuildEnabled(link.ID) {
			drawable++
		}
	}
	t.Logf("%d grafting activities link to a construction with an exchange row, %d of them are served", linked, drawable)
	if drawable < 20 {
		t.Fatalf("only %d grafting activities have a served construction", drawable)
	}
}
