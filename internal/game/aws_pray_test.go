package game

import (
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
)

// 16 (夜班修复窗口 2026-12-07): the wish pool, activity 51151 (type 55).

const prayActivity = 51151

// prayPair finds two ships of the pool's pickup_list that can be chosen
// together, the first of the wanted rarity.
func prayPair(t *testing.T, pool, rarity uint32) (uint32, uint32) {
	t.Helper()
	config := activityConfigs[prayActivity]
	row := prayRows[pool]
	for _, a := range row.PickupList {
		if shipTemplates[a].Rarity != rarity {
			continue
		}
		for _, b := range row.PickupList {
			if shipTemplates[b].Rarity == 4 && prayDrawOK(config, pool, a, b) {
				return a, b
			}
		}
	}
	t.Fatalf("no pair for pool %d with a rarity %d ship", pool, rarity)
	return 0, 0
}

func prayDrawOK(config activityConfig, pool uint32, ships ...uint32) bool {
	draw, _ := prayDraw(config, pool, ships)
	return draw != nil
}

func TestPrayRowsAndWhichShipsCanBeChosen(t *testing.T) {
	fullManualFixture(t)
	config, ok := activityConfigs[prayActivity]
	if !ok || config.Type != activityTypeBuildPray {
		t.Fatalf("activity %d: %+v", prayActivity, config)
	}
	for pool := uint32(1); pool <= 3; pool++ {
		row, ok := prayPoolOf(config, pool)
		if !ok {
			t.Fatalf("pool %d is not implemented", pool)
		}
		if _, has := activityBuildMaterials[row.CreateID]; !has {
			t.Fatalf("pool %d: material %d missing", pool, row.CreateID)
		}
		usable := 0
		for _, ship := range row.PickupList {
			other := row.PickupList[0]
			if other == ship {
				other = row.PickupList[1]
			}
			if prayDrawOK(config, pool, ship, other) {
				usable++
			}
		}
		if usable < 20 {
			t.Fatalf("pool %d: only %d of %d pickup ships can be chosen", pool, usable, len(row.PickupList))
		}
		t.Logf("pool %d (material %d): %d of %d pickup ships usable", pool, row.CreateID, usable, len(row.PickupList))
	}
	if _, ok := prayPoolOf(activityConfigs[5010], 1); ok {
		t.Fatal("the other type 55 activities have no pool rows and must stay refused")
	}
}

func TestPrayChosenShipsAreTheRateUpOnes(t *testing.T) {
	fullManualFixture(t)
	a, b := prayPair(t, 1, 5)
	draw, row := prayDraw(activityConfigs[prayActivity], 1, []uint32{a, b})
	if draw == nil || row.CreateID != 7 {
		t.Fatalf("draw %v row %+v", draw, row)
	}
	// ratio_display of the light pool: rarity 2.. -> 250 250 250 200: a chosen ship of
	// rarity 5 is 2% of a build, one of rarity 4 is 2.5%
	for _, c := range []struct {
		ship, rarity uint32
		percent      float64
	}{{a, 5, 2}, {b, 4, 2.5}} {
		var got float64
		for _, up := range draw.ups[c.rarity] {
			if up.template == c.ship {
				got = up.share * tipShare(draw, c.rarity) * 100
			}
		}
		if got < c.percent-1e-9 || got > c.percent+1e-9 {
			t.Fatalf("ship %d: %v%% of a build, want %v%%", c.ship, got, c.percent)
		}
	}
	if prayDrawOK(activityConfigs[prayActivity], 1, a, a) || prayDrawOK(activityConfigs[prayActivity], 1, a) ||
		prayDrawOK(activityConfigs[prayActivity], 1, a, 107161) || prayDrawOK(activityConfigs[prayActivity], 4, a, b) {
		t.Fatal("a repeated, missing or foreign choice was accepted")
	}
}

func TestPrayChooseOnceThenBuildInTheChosenPool(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	a, b := prayPair(t, 1, 5)
	op := func(cmd, arg1, arg2, arg3 uint32) {
		t.Helper()
		req := ops(prayActivity, cmd, arg1, arg2)
		req.Arg3 = proto.Uint32(arg3)
		_ = game.handleActivityOperation(client, req)
	}
	op(1, 1, a, b) // closed
	if state(t, game, player.ID, prayActivity).Data1 != 0 {
		t.Fatal("a closed wish pool took a choice")
	}
	openForTest(t, prayActivity)
	for _, bad := range [][3]uint32{{1, a, a}, {1, a, 99999999}, {4, a, b}, {0, a, b}, {1, a, 0}} {
		op(1, bad[0], bad[1], bad[2])
		if state(t, game, player.ID, prayActivity).Data1 != 0 {
			t.Fatalf("a bad choice %v was taken", bad)
		}
	}
	abFund(t, game, player.ID, 100000, 100)
	op(2, 1, 0, 0) // nothing chosen yet
	if len(abBuilds(t, game, player.ID)) != 0 {
		t.Fatal("built before choosing")
	}
	op(1, 1, a, b)
	st := state(t, game, player.ID, prayActivity)
	if st.Data1 != 1 || !slices.Equal(st.Data1List, []uint32{a, b}) {
		t.Fatalf("after choosing: %+v", st)
	}
	op(1, 2, b, a) // not twice
	if st := state(t, game, player.ID, prayActivity); st.Data1 != 1 || !slices.Equal(st.Data1List, []uint32{a, b}) {
		t.Fatalf("a second choice changed it: %+v", st)
	}

	abRolls(t, 0.0) // the rarest share, the first rate-up ship of it
	gold, cubes := abGold(t, game, player.ID), abCubes(t, game, player.ID)
	op(2, 1, 0, 0)
	builds := abBuilds(t, game, player.ID)
	if len(builds) != 1 || builds[0].TemplateID != a || builds[0].PoolID != 7 {
		t.Fatalf("builds %+v, want one of ship %d in pool 7", builds, a)
	}
	if abGold(t, game, player.ID) != gold-600 || abCubes(t, game, player.ID) != cubes-1 {
		t.Fatalf("paid %d gold %d cubes, want 600 and 1", gold-abGold(t, game, player.ID), cubes-abCubes(t, game, player.ID))
	}
	if st := state(t, game, player.ID, prayActivity); st.Data1 != 1 {
		t.Fatalf("building changed the chosen pool: data1 %d", st.Data1)
	}
	op(2, 10, 0, 0) // 1 + 10 > 10
	op(2, 1, 1, 0)  // a ticket: the page never asks
	op(2, 0, 0, 0)
	if len(abBuilds(t, game, player.ID)) != 1 {
		t.Fatal("a refused build went through")
	}
	op(2, 9, 0, 0)
	if len(abBuilds(t, game, player.ID)) != 10 || abGold(t, game, player.ID) != gold-600*10 {
		t.Fatalf("builds %d, gold %d", len(abBuilds(t, game, player.ID)), abGold(t, game, player.ID))
	}
	info := activityPTInfo(t, game, player, prayActivity)
	if info.GetData1() != 1 || !slices.Equal(info.GetData1List(), []uint32{a, b}) {
		t.Fatalf("SC_11200 after relog: data1 %d list %v", info.GetData1(), info.GetData1List())
	}
}
