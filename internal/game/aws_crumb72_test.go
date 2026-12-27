package game

import (
	"context"
	"testing"

	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 72 (2026-12-10): sub_type 1001, "gain target_id of a player_resource":
// the crumbs' collection tasks of 5682 (20880-20886) and the other 62 rows.

const crumbTasks = uint32(5682)

func TestGainResourceTasksCountTheResourceGained(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	for _, id := range []uint32{20880, 20886, 25182} {
		config := taskConfigs[id]
		if config.SubType != taskSubGainResource || len(config.target.ids) != 1 || !taskResourceGains[config.target.ids[0]] {
			t.Fatalf("task %d: sub_type %d target %v", id, config.SubType, config.target.ids)
		}
	}
	if taskResourceGains[1] || taskResourceGains[2] {
		t.Fatal("coins or oil are counted: no 1001 task asks for them")
	}
	llTaskActivity(t, crumbTasks)
	give := func(kind, id, n uint32) {
		t.Helper()
		if _, _, err := g.commit(context.Background(), p.ID, func(tx *Tx) error {
			return tx.grantDrops([]*protobuf.DROPINFO{dropInfo(kind, id, n)})
		}); err != nil {
			t.Fatal(err)
		}
	}
	give(dropTypeResource, pcCrumb, 70)
	give(dropTypeResource, 1, 500) // coins: not a crumb
	give(dropTypeResource, pcCrumb, 80)
	if progress, ok := llTaskProgress(t, g, p.ID, crumbTasks, 20880); !ok || progress != 150 {
		t.Fatalf("20880 (200 crumbs): progress %d listed %v, want 150", progress, ok)
	}
	// only the resources a 1001 task asks for are counted: not the coins
	counters, err := listTaskCounters(context.Background(), g.DB.Queries, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := counters[taskCounterKey{taskSubGainResource, 1}]; got != 0 {
		t.Fatalf("coins counted for 1001: %d", got)
	}
	// spending does not take progress back
	if _, _, err := g.commit(context.Background(), p.ID, func(tx *Tx) error { return tx.SpendResource(pcCrumb, 100) }); err != nil {
		t.Fatal(err)
	}
	give(dropTypeResource, pcCrumb, 60)
	if progress, _ := llTaskProgress(t, g, p.ID, crumbTasks, 20880); progress != 210 {
		t.Fatalf("20880 after spending and gaining 60: %d, want 210", progress)
	}
}

// a main line boss gives 20 crumbs while 5691 runs, and they count for 20880
func TestPuzzleConnectBossCrumbsCountForTheCollectionTask(t *testing.T) {
	g, p, surface, boss, fleet := shipBossFixture(t, 805031)
	openForTest(t, pcActivity)
	llTaskActivity(t, crumbTasks)
	finishBossBattle(t, g, p, surface, boss, fleet, 100)
	if got := resourceAmount(t, g, p.ID, pcCrumb); got != puzzleConnectCrumbs {
		t.Fatalf("crumbs %d, want %d", got, puzzleConnectCrumbs)
	}
	if progress, _ := llTaskProgress(t, g, p.ID, crumbTasks, 20880); progress != puzzleConnectCrumbs {
		t.Fatalf("20880: %d, want %d", progress, puzzleConnectCrumbs)
	}
}
