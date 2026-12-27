package game

import (
	"slices"
	"testing"
	"time"
)

// 补丁 43 (2026-12-08): activityTaskIDs leaves out the tasks the task table
// has no row for (activitytaskskip.go).

// the five pages and the ids their lists name that no table has
var skipPages = map[uint32][]uint32{
	5344:  {20107},
	5406:  {20307},
	5714:  {20991},
	5751:  {211006},
	50603: {21964, 21965, 21966, 21967},
}

func TestActivityTasksSkipMissing(t *testing.T) {
	fullManualFixture(t)
	now := time.Now()
	for id, gone := range skipPages {
		config, ok := activityConfigs[id]
		if !ok {
			t.Fatalf("activity %d is not in the table", id)
		}
		got := activityTaskIDs(config, now)
		for _, task := range gone {
			if !slices.Contains(config.tasks, task) {
				t.Fatalf("%d: the page no longer names %d, the test is stale", id, task)
			}
			if slices.Contains(got, task) {
				t.Fatalf("%d: task %d has no row and was handed out", id, task)
			}
		}
		if len(got) != len(config.tasks)-len(gone) || len(got) == 0 {
			t.Fatalf("%d: %d tasks handed out of %d (%d missing)", id, len(got), len(config.tasks), len(gone))
		}
		for _, task := range got {
			if _, ok := taskConfigs[task]; !ok {
				t.Fatalf("%d: task %d has no row", id, task)
			}
		}
	}
}

// a page whose tasks all exist hands out its own list, untouched
func TestActivityTasksKeepKnown(t *testing.T) {
	fullManualFixture(t)
	for id, config := range activityConfigs {
		if _, skipped := skipPages[id]; skipped || config.Type != 13 || len(config.tasks) == 0 {
			continue
		}
		whole := true
		for _, task := range config.tasks {
			if _, ok := taskConfigs[task]; !ok {
				whole = false
			}
		}
		if whole && !slices.Equal(activityTaskIDs(config, time.Now()), config.tasks) {
			t.Fatalf("%d: a page with every task known lost some", id)
		}
	}
	if got := knownTasks([]uint32{}); len(got) != 0 {
		t.Fatalf("empty list became %v", got)
	}
}
