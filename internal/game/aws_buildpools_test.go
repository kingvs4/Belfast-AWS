package game

import (
	"context"
	"slices"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
)

// C (夜班修复窗口 2026-12-07): every type 1 activity in activityBuildPools must be
// drawable with the data in the data dir, and an exchange row it has must name a
// ship that can be given. A new whitelist entry that lacks data fails here
// instead of reaching a player as a refused build.

func TestActivityBuildWhitelistIsDrawable(t *testing.T) {
	fullManualFixture(t)
	if len(activityBuildPools) < 9 {
		t.Fatalf("whitelist has %d entries, expected at least 9", len(activityBuildPools))
	}
	for id := range activityBuildPools {
		config, ok := activityConfigs[id]
		if !ok || (config.Type != activityTypeBuildShip && config.Type != activityTypeNewServerBuild) {
			t.Fatalf("whitelisted %d is not a type 1 or 85 activity: %+v ok=%v", id, config, ok)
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
		if row, has := activityBuildExchanges[id]; has && row.Request > 0 {
			if len(row.Ships) != 1 || row.Times == 0 {
				t.Fatalf("activity %d exchange row %+v", id, row)
			}
			if _, owned := ownableShip(row.Ships[0]); !owned {
				t.Fatalf("activity %d exchanges for ship %d that can't be given", id, row.Ships[0])
			}
		}
	}
	// the permanent pools stay out of it
	for _, id := range []uint32{1000141, 1000142} {
		if activityBuildPools[id] {
			t.Fatalf("%d must not be whitelisted", id)
		}
	}
	ids := make([]uint32, 0, len(activityBuildPools))
	for id := range activityBuildPools {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	t.Logf("whitelisted: %v", ids)
}

// An older package's pool builds and exchanges its own ship like 1000147 does.
func TestActivityBuildOlderPackagePoolBuildsAndExchanges(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: player.ID}
	openForTest(t, 1000027)
	row := activityBuildExchanges[1000027]
	if row.Request != 200 || len(row.Ships) != 1 {
		t.Fatalf("exchange row of 1000027: %+v", row)
	}
	abFund(t, game, player.ID, 100000, 10)
	abRolls(t, 0.5, 0.5)
	if err := game.handleActivityOperation(client, ops(1000027, 1, 1, 0)); err != nil {
		t.Fatal(err)
	}
	builds := abBuilds(t, game, player.ID)
	if len(builds) != 1 || builds[0].PoolID != activityConfigs[1000027].ConfigID || builds[0].Duration == 0 {
		t.Fatalf("builds %+v", builds)
	}
	if st := state(t, game, player.ID, 1000027); st.Data1 != 1 {
		t.Fatalf("data1 %d", st.Data1)
	}
	st := state(t, game, player.ID, 1000027)
	st.CommanderID, st.ActivityID, st.Data1 = player.ID, 1000027, row.Request
	if err := game.DB.SaveActivity(ctx, db.SaveActivityParams(st)); err != nil {
		t.Fatal(err)
	}
	if err := game.handleActivityOperation(client, ops(1000027, 2, 0, 0)); err != nil {
		t.Fatal(err)
	}
	ships, err := game.DB.ListShipsByCommander(ctx, player.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(ships, func(s db.Ship) bool { return s.TemplateID == row.Ships[0] }) || state(t, game, player.ID, 1000027).Data2 != 1 {
		t.Fatalf("exchange gave no ship %d: state %+v", row.Ships[0], state(t, game, player.ID, 1000027))
	}
}