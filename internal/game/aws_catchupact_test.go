package game

import (
	"context"
	"testing"

	"github.com/ggmolly/belfast/internal/protobuf"
)

// 25 (夜班修复窗口 2026-12-07): the technology catch-up pages (type 69).

const catchupActivity = 4950 // itemid 42034 (a blueprint), config_id 22

func catchupClaim(t *testing.T, game *Game, commander, seconds uint32) []*protobuf.DROPINFO {
	t.Helper()
	var drops []*protobuf.DROPINFO
	if _, _, err := game.commit(context.Background(), commander, func(tx *Tx) error {
		drop, err := tx.claimResearch(researchConfig{Version: 1, Time: seconds})
		if err != nil {
			return err
		}
		drops = drop.GetCatchupactList()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return drops
}

func TestBlueprintCatchupRowsAreHealthy(t *testing.T) {
	fullManualFixture(t)
	count := 0
	for id, config := range activityConfigs {
		if config.Type != activityTypeBlueprintCatchup {
			continue
		}
		count++
		if item, limit, ok := blueprintCatchupOf(config); !ok || item == 0 || limit != 30 {
			t.Errorf("activity %d: item %d limit %d ok=%v", id, item, limit, ok)
		}
	}
	if count != 17 {
		t.Fatalf("%d type 69 activities, want 17", count)
	}
}

func TestResearchExtraBlueprintsAreOneToThree(t *testing.T) {
	// every project time of the research table, in seconds
	want := map[uint32]uint32{1800: 1, 3600: 1, 5400: 1, 7200: 1, 9000: 2, 10800: 2, 14400: 2, 18000: 2, 21600: 3, 28800: 3, 43200: 3}
	seen := map[uint32]bool{}
	for _, project := range researchProjects {
		seen[project.Time] = true
		if got := researchExtraBlueprints(project.Time); got < 1 || got > 3 {
			t.Errorf("a %d s project gives %d, want 1 to 3", project.Time, got)
		}
	}
	for seconds, n := range want {
		if got := researchExtraBlueprints(seconds); got != n {
			t.Errorf("%d s gives %d, want %d", seconds, got, n)
		}
		if !seen[seconds] {
			t.Errorf("no research project lasts %d s any more: update the tiers", seconds)
		}
	}
}

func TestResearchClaimDropsCatchupBlueprintsWhileTheActivityRuns(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	item, limit, ok := blueprintCatchupOf(activityConfigs[catchupActivity])
	if !ok || item != 42034 || limit != 30 {
		t.Fatalf("activity %d: item %d limit %d ok=%v", catchupActivity, item, limit, ok)
	}
	if drops := catchupClaim(t, game, player.ID, 14400); len(drops) != 0 {
		t.Fatalf("a closed activity dropped %v", drops)
	}
	openForTest(t, catchupActivity)
	if drops := catchupClaim(t, game, player.ID, 14400); len(drops) != 1 || drops[0].GetId() != item || drops[0].GetNumber() != 2 {
		t.Fatalf("a 4h project dropped %v", drops)
	}
	if drops := catchupClaim(t, game, player.ID, 1800); len(drops) != 1 || drops[0].GetNumber() != 1 {
		t.Fatalf("a 30min project dropped %v", drops)
	}
	if got := state(t, game, player.ID, catchupActivity).Data1; got != 3 {
		t.Fatalf("data1 %d, want 3", got)
	}
	if info := activityPTInfo(t, game, player, catchupActivity); info.GetData1() != 3 {
		t.Fatalf("SC_11200 data1 %d", info.GetData1())
	}
	// 12 h projects give 3 each: 3 + 8*3 = 27
	for range 8 {
		if drops := catchupClaim(t, game, player.ID, 43200); len(drops) != 1 || drops[0].GetNumber() != 3 {
			t.Fatalf("a 12h project dropped %v", drops)
		}
	}
	// the cap: 27 + 2 = 29, then the next 3 is cut to the 1 left, then nothing
	if drops := catchupClaim(t, game, player.ID, 14400); len(drops) != 1 || drops[0].GetNumber() != 2 {
		t.Fatalf("a 4h project dropped %v", drops)
	}
	if drops := catchupClaim(t, game, player.ID, 43200); len(drops) != 1 || drops[0].GetNumber() != 1 {
		t.Fatalf("the last drop %v, want the 1 left", drops)
	}
	if drops := catchupClaim(t, game, player.ID, 14400); len(drops) != 0 {
		t.Fatalf("a full page dropped %v", drops)
	}
	if got := state(t, game, player.ID, catchupActivity).Data1; got != limit {
		t.Fatalf("data1 %d, want %d", got, limit)
	}
	// the blueprints are in the bag: exactly the 30 dropped
	if _, _, err := game.commit(context.Background(), player.ID, func(tx *Tx) error { return tx.SpendItem(item, limit) }); err != nil {
		t.Fatalf("the bag has fewer than %d: %v", limit, err)
	}
	if _, _, err := game.commit(context.Background(), player.ID, func(tx *Tx) error { return tx.SpendItem(item, 1) }); err == nil {
		t.Fatal("the bag has more than were dropped")
	}
	// another activity of the type that is not running counts nothing
	if got := state(t, game, player.ID, 4975).Data1; got != 0 {
		t.Fatalf("a closed catch-up page counted %d", got)
	}
}
