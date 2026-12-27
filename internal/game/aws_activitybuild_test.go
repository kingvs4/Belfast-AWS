package game

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
)

// A3 (夜班修复窗口 2026-12-06): activity 1000147, limited construction (type 1,
// pool 16). Static evidence only; the probabilities are those the pool page
// shows, the ships beside the rate-up ones are 自拟 (notes/自拟数值登记.md).

const abActivity = 1000147

func abFund(t *testing.T, game *Game, commander uint32, gold, cubes uint32) {
	t.Helper()
	if _, _, err := game.commit(context.Background(), commander, func(tx *Tx) error {
		if gold > 0 {
			if err := tx.AddResource(ResourceGold, gold); err != nil {
				return err
			}
		}
		if cubes > 0 {
			return tx.AddItem(20001, cubes)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func abGold(t *testing.T, game *Game, commander uint32) uint32 {
	t.Helper()
	rows, err := game.DB.ListResources(context.Background(), commander)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ResourceID == ResourceGold {
			return row.Amount
		}
	}
	return 0
}

func abCubes(t *testing.T, game *Game, commander uint32) uint32 {
	t.Helper()
	list, err := bag(context.Background(), game.DB.Queries, commander)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range list.GetItemList() {
		if item.GetId() == 20001 {
			return item.GetCount()
		}
	}
	return 0
}

// abRolls makes the draws take the given uniform values in turn (they repeat).
func abRolls(t *testing.T, values ...float64) {
	t.Helper()
	original, i := activityBuildRoll, 0
	activityBuildRoll = func() float64 { v := values[i%len(values)]; i++; return v }
	t.Cleanup(func() { activityBuildRoll = original })
	originalChoose := activityBuildChoose
	activityBuildChoose = func(n int) int { return 0 }
	t.Cleanup(func() { activityBuildChoose = originalChoose })
}

func abBuild(game *Game, client *connection.Client, count, payment uint32) error {
	return game.handleActivityOperation(client, ops(abActivity, 1, count, payment))
}

func abBuilds(t *testing.T, game *Game, commander uint32) []db.Build {
	t.Helper()
	builds, err := game.DB.ListBuilds(context.Background(), commander)
	if err != nil {
		t.Fatal(err)
	}
	return builds
}

func TestActivityBuildSetupMatchesThePoolPage(t *testing.T) {
	fullManualFixture(t)
	draw := activityBuildSetup(activityConfigs[abActivity])
	if draw == nil {
		t.Fatal("pool 16 of activity 1000147 can't be drawn")
	}
	if draw.pool.Gold != 1500 || draw.pool.Item != 20001 || draw.pool.ItemCount != 2 || draw.pool.ExchangeCount != 0 {
		t.Fatalf("pool 16 costs: %+v", draw.pool)
	}
	want := map[uint32]float64{6: 1.2, 5: 7, 4: 12, 3: 51, 2: 28.8}
	for _, r := range draw.rates {
		if want[r.rarity] != r.rate {
			t.Fatalf("rarity %d share %v, the page shows %v", r.rarity, r.rate, want[r.rarity])
		}
		delete(want, r.rarity)
	}
	if len(want) != 0 || draw.total < 99.99 || draw.total > 100.01 {
		t.Fatalf("shares missing %v, total %v", want, draw.total)
	}
	// 1.2% Lexington II (all of the ultra rare share), 2% Cobbes, 0.5% Cleveland META, 2.5% Pasadena
	check := func(rarity, template uint32, percent float64) {
		t.Helper()
		var share float64
		for _, up := range draw.ups[rarity] {
			if up.template == template {
				share = up.share * want2(draw, rarity)
			}
		}
		if share < percent-1e-9 || share > percent+1e-9 {
			t.Fatalf("ship %d: %v%% of a build, the page shows %v%%", template, share, percent)
		}
	}
	check(6, 107161, 1.2)
	check(5, 107251, 2)
	check(5, 9702091, 0.5)
	check(4, 102351, 2.5)
	for rarity, ships := range draw.others {
		for _, template := range ships {
			if template == 107251 || template == 9702091 || template == 102351 || template == 107161 {
				t.Fatalf("rate-up ship %d among the others of rarity %d", template, rarity)
			}
			if buildTimes[template] == 0 {
				t.Fatalf("ship %d without a build time", template)
			}
		}
	}
	for _, rarity := range []uint32{5, 4, 3, 2} {
		if len(draw.others[rarity]) == 0 {
			t.Fatalf("no ships beside the rate-up ones for rarity %d", rarity)
		}
	}
}

// want2 is a rarity's share of 100 builds, in percent.
func want2(draw *activityBuildDraw, rarity uint32) float64 {
	return tipShare(draw, rarity) * 100
}

func TestActivityBuildRollFollowsTheShares(t *testing.T) {
	fullManualFixture(t)
	draw := activityBuildSetup(activityConfigs[abActivity])
	if draw == nil {
		t.Fatal("no draw")
	}
	for _, c := range []struct {
		class, within float64
		template      uint32
		rarity        uint32
	}{
		{0.005, 0.5, 107161, 6},
		{0.05, 0.1, 107251, 5},
		{0.05, 0.3, 9702091, 5},
		{0.15, 0.1, 102351, 4},
	} {
		abRolls(t, c.class, c.within)
		template, duration := draw.roll()
		if template != c.template || duration != buildTimes[c.template] {
			t.Fatalf("class %v within %v: ship %d in %ds, want %d", c.class, c.within, template, duration, c.template)
		}
	}
	for _, c := range []struct {
		class, within float64
		rarity        uint32
	}{{0.05, 0.9, 5}, {0.15, 0.5, 4}, {0.5, 0.5, 3}, {0.99, 0.5, 2}} {
		abRolls(t, c.class, c.within)
		template, duration := draw.roll()
		if ship := shipTemplates[template]; ship.Rarity != c.rarity || duration == 0 || slices.Contains([]uint32{107251, 9702091, 102351, 107161}, template) {
			t.Fatalf("class %v: ship %d (rarity %d) in %ds, want an ordinary rarity %d ship", c.class, template, ship.Rarity, duration, c.rarity)
		}
	}
}

func TestActivityBuildIsRefusedWhileClosed(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	abFund(t, game, player.ID, 10000, 10)
	abRolls(t, 0.005, 0.5)
	if err := abBuild(game, client, 1, 0); err != nil {
		t.Fatal(err)
	}
	if n := len(abBuilds(t, game, player.ID)); n != 0 || abGold(t, game, player.ID) < 10000 || abCubes(t, game, player.ID) != 10 {
		t.Fatalf("a closed pool built %d ships and took gold %d / cubes %d", n, abGold(t, game, player.ID), abCubes(t, game, player.ID))
	}
}

func TestActivityBuildQueuesPaysAndCounts(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	openForTest(t, abActivity)
	abFund(t, game, player.ID, 100000, 100)
	gold, cubes := abGold(t, game, player.ID), abCubes(t, game, player.ID)
	abRolls(t, 0.005, 0.5)
	before := time.Now().Unix()
	if err := abBuild(game, client, 1, 0); err != nil {
		t.Fatal(err)
	}
	builds := abBuilds(t, game, player.ID)
	if len(builds) != 1 {
		t.Fatalf("%d builds", len(builds))
	}
	b := builds[0]
	if b.PoolID != 16 || b.TemplateID != 107161 || b.Duration != 15900 || b.FinishTime < before+15900 || b.FinishTime > time.Now().Unix()+15900 {
		t.Fatalf("build %+v", b)
	}
	if got := abGold(t, game, player.ID); got != gold-1500 {
		t.Fatalf("gold %d, was %d", got, gold)
	}
	if got := abCubes(t, game, player.ID); got != cubes-2 {
		t.Fatalf("cubes %d, was %d", got, cubes)
	}
	if st := state(t, game, player.ID, abActivity); st.Data1 != 1 || st.Data2 != 0 {
		t.Fatalf("activity state %+v", st)
	}
	if info := activityPTInfo(t, game, player, abActivity); info.GetData1() != 1 {
		t.Fatalf("SC_11200 data1 %d", info.GetData1())
	}
	// ten at once: nine more fill the queue (10), an eleventh is refused and costs nothing
	if err := abBuild(game, client, 9, 0); err != nil {
		t.Fatal(err)
	}
	if n := len(abBuilds(t, game, player.ID)); n != 10 {
		t.Fatalf("%d builds, want 10", n)
	}
	gold, cubes = abGold(t, game, player.ID), abCubes(t, game, player.ID)
	if err := abBuild(game, client, 1, 0); err != nil {
		t.Fatal(err)
	}
	if n := len(abBuilds(t, game, player.ID)); n != 10 || abGold(t, game, player.ID) != gold || abCubes(t, game, player.ID) != cubes || state(t, game, player.ID, abActivity).Data1 != 10 {
		t.Fatalf("the full queue took another build or payment: %d builds", n)
	}
}

func TestActivityBuildRefusesWhatItCannotPay(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	openForTest(t, abActivity)
	abRolls(t, 0.005, 0.5)
	abFund(t, game, player.ID, 100000, 1) // one cube is not the 2 a build takes
	for _, c := range [][2]uint32{{1, 0}, {0, 0}, {11, 0}, {1, 1}} {
		if err := abBuild(game, client, c[0], c[1]); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(abBuilds(t, game, player.ID)); n != 0 || abCubes(t, game, player.ID) != 1 || state(t, game, player.ID, abActivity).Data1 != 0 {
		t.Fatalf("refused requests left %d builds, cubes %d", n, abCubes(t, game, player.ID))
	}
}

func TestActivityBuildExchangeEveryTwoHundred(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: player.ID}
	openForTest(t, abActivity)
	if row := activityBuildExchanges[abActivity]; row.Request != 200 || row.Times != 4 || !slices.Equal(row.Ships, []uint32{107161}) {
		t.Fatalf("exchange row %+v", row)
	}
	exchange := func() { t.Helper(); _ = game.handleActivityOperation(client, ops(abActivity, 2, 0, 0)) }
	owned := func() int {
		t.Helper()
		ships, err := game.DB.ListShipsByCommander(ctx, player.ID)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, ship := range ships {
			if ship.TemplateID == 107161 {
				n++
			}
		}
		return n
	}
	set := func(data1, data2 uint32) {
		t.Helper()
		st := state(t, game, player.ID, abActivity)
		st.CommanderID, st.ActivityID, st.Data1, st.Data2 = player.ID, abActivity, data1, data2
		if err := game.DB.SaveActivity(ctx, db.SaveActivityParams(st)); err != nil {
			t.Fatal(err)
		}
	}
	set(199, 0)
	exchange()
	if owned() != 0 || state(t, game, player.ID, abActivity).Data2 != 0 {
		t.Fatal("exchanged at 199 builds")
	}
	set(200, 0)
	exchange()
	if owned() != 1 || state(t, game, player.ID, abActivity).Data2 != 1 {
		t.Fatalf("exchange at 200: %d ships, state %+v", owned(), state(t, game, player.ID, abActivity))
	}
	exchange() // the second one wants 400
	if owned() != 1 {
		t.Fatal("a second exchange at 200 builds")
	}
	set(1000, 3)
	exchange()
	if owned() != 2 || state(t, game, player.ID, abActivity).Data2 != 4 {
		t.Fatalf("fourth exchange: %d ships, state %+v", owned(), state(t, game, player.ID, abActivity))
	}
	exchange() // at most 4
	if owned() != 2 || state(t, game, player.ID, abActivity).Data2 != 4 {
		t.Fatal("a fifth exchange")
	}
}
