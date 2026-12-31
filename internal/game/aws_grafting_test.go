package game

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
)

// 社区修复补丁 12 (2026-12-07): grafting (type 10, 1000155 for the construction
// 1000147) and the act_time hours of rerun packages 8 and 9, which the data dir
// had wrong (package 8 held package 7's entry, package 9 none).

func TestRerunPackageHoursMatchTheClient(t *testing.T) {
	fullManualFixture(t)
	data := activitySnapshot()
	timer := data.rerunTimers[1].Timer
	stops := data.rerunActivityStops(9, 1)
	for id, hours := range map[uint32]int{1000141: 156, 1000143: 0, 1000146: -12, 1000147: 0, 1000148: 156, 1000155: 156, 1000157: 156} {
		if got := stops[id]; !got.Equal(timer.End.Add(time.Duration(hours) * time.Hour)) {
			t.Fatalf("package 9 activity %d ends %v, want the period end %+d h (%v)", id, got, hours, timer.End)
		}
	}
	stops8 := data.rerunActivityStops(8, 1)
	for id, hours := range map[uint32]int{1000121: 156, 1000127: 0, 1000128: 156, 1000126: -12} {
		if got := stops8[id]; !got.Equal(timer.End.Add(time.Duration(hours) * time.Hour)) {
			t.Fatalf("package 8 activity %d ends %v, want the period end %+d h", id, got, hours)
		}
	}
}

func TestGraftingShowsAndHandsOutTheConstructionsDraws(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: player.ID}
	link, exchange, ok := graftingLink(activityConfigs[1000155])
	if !ok || link.ID != 1000147 || exchange.Request != 200 || exchange.Times != 4 || !slices.Equal(exchange.Ships, []uint32{107161}) {
		t.Fatalf("grafting link %+v exchange %+v ok=%v", link, exchange, ok)
	}
	openForTest(t, 1000155) // the construction 1000147 stays closed: it is over
	set := func(data1, data2 uint32) {
		t.Helper()
		st := state(t, game, player.ID, 1000147)
		st.CommanderID, st.ActivityID, st.Data1, st.Data2 = player.ID, 1000147, data1, data2
		if err := game.DB.SaveActivity(ctx, db.SaveActivityParams(st)); err != nil {
			t.Fatal(err)
		}
	}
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
	graft := func() {
		t.Helper()
		if err := game.handleActivityOperation(client, ops(1000155, 2, 0, 0)); err != nil {
			t.Fatal(err)
		}
	}

	set(450, 1)
	if info := activityPTInfo(t, game, player, 1000155); info.GetData1() != 450 || info.GetData2() != 1 {
		t.Fatalf("grafting page shows data1 %d data2 %d, the construction has 450 / 1", info.GetData1(), info.GetData2())
	}
	graft() // one exchange done, the second asks for 400 <= 450
	if owned() != 1 || state(t, game, player.ID, 1000147).Data2 != 2 {
		t.Fatalf("second exchange: %d ships, construction state %+v", owned(), state(t, game, player.ID, 1000147))
	}
	graft() // the third needs 600
	if owned() != 1 || state(t, game, player.ID, 1000147).Data2 != 2 {
		t.Fatal("a third exchange at 450 draws")
	}
	set(5000, 3)
	graft()
	graft() // at most 4
	if owned() != 2 || state(t, game, player.ID, 1000147).Data2 != 4 {
		t.Fatalf("fourth and fifth: %d ships, state %+v", owned(), state(t, game, player.ID, 1000147))
	}
	if err := game.handleActivityOperation(client, ops(1000155, 1, 0, 0)); err != nil {
		t.Fatal(err)
	}
	if owned() != 2 {
		t.Fatal("cmd 1 gave a ship")
	}
}

func TestGraftingWaitsForTheConstructionToEnd(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: player.ID}
	openForTest(t, 1000155)
	openForTest(t, 1000147) // still running
	st := state(t, game, player.ID, 1000147)
	st.CommanderID, st.ActivityID, st.Data1 = player.ID, 1000147, 1000
	if err := game.DB.SaveActivity(ctx, db.SaveActivityParams(st)); err != nil {
		t.Fatal(err)
	}
	if err := game.handleActivityOperation(client, ops(1000155, 2, 0, 0)); err != nil {
		t.Fatal(err)
	}
	if got := state(t, game, player.ID, 1000147); got.Data2 != 0 {
		t.Fatalf("grafted while the construction runs: %+v", got)
	}
}
