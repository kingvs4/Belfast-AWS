package game

import (
	"context"
	"testing"
)

// 22 (夜班修复窗口 2026-12-07): PT ranking (type 16) and boss ranking (type 46).

func rankActivities(t *testing.T) (pt, boss uint32) {
	t.Helper()
	for id, config := range activityConfigs {
		if _, ok := rankResource(config); !ok {
			continue
		}
		switch config.Type {
		case activityTypePTRank:
			if pt == 0 || id < pt {
				pt = id
			}
		case activityTypeBossRank:
			if boss == 0 || id < boss {
				boss = id
			}
		}
	}
	if pt == 0 || boss == 0 {
		t.Fatalf("no rankings found: pt %d boss %d", pt, boss)
	}
	return pt, boss
}

func TestRankingActivitiesCountTheirResource(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ptID, bossID := rankActivities(t)
	for _, id := range []uint32{ptID, bossID} {
		config := activityConfigs[id]
		res, _ := rankResource(config)
		ptbGain(t, game, player.ID, res, 5) // closed: nothing counts
		if got := state(t, game, player.ID, id).Data1; got != 0 {
			t.Fatalf("closed activity %d counted %d", id, got)
		}
		openForTest(t, id)
		ptbGain(t, game, player.ID, res, 7)
		ptbGain(t, game, player.ID, res, 3)
		ptbSpend(t, game, player.ID, res, 2) // spending doesn't lower it
		if got := state(t, game, player.ID, id).Data1; got != 10 {
			t.Fatalf("activity %d (type %d, resource %d): data1 %d, want 10", id, config.Type, res, got)
		}
		list, ranked, err := game.activityRankPoints(context.Background(), id)
		if err != nil || !ranked || len(list) != 1 || list[0].GetUserId() != player.ID || list[0].GetPoint() != 10 {
			t.Fatalf("activity %d board: %v ranked=%v err=%v", id, list, ranked, err)
		}
		// the PT and boss boards ask with the activity id
		kind := uint32(rankTypePT)
		if config.Type == activityTypeBossRank {
			kind = rankTypeActBoss
		}
		list, ranked, err = game.rankPointsFor(context.Background(), kind, id)
		if err != nil || !ranked || len(list) != 1 {
			t.Fatalf("rankPointsFor(%d, %d): %v ranked=%v err=%v", kind, id, list, ranked, err)
		}
	}
	// an activity that isn't a ranking has no board
	if _, ranked, _ := game.activityRankPoints(context.Background(), 802); ranked {
		t.Fatal("a PT page is not a ranking")
	}
	// the collection board keeps working
	if _, ranked, err := game.rankPointsFor(context.Background(), rankCollection, 0); err != nil || !ranked {
		t.Fatalf("collection board: ranked=%v err=%v", ranked, err)
	}
}

func TestRankingActivitiesFound(t *testing.T) {
	fullManualFixture(t)
	pt, boss := 0, 0
	for _, config := range activityConfigs {
		if _, ok := rankResource(config); ok {
			switch config.Type {
			case activityTypePTRank:
				pt++
			case activityTypeBossRank:
				boss++
			}
		}
	}
	t.Logf("%d PT rankings and %d boss rankings count a resource", pt, boss)
	if pt < 60 || boss < 5 {
		t.Fatalf("%d PT rankings, %d boss rankings", pt, boss)
	}
}
