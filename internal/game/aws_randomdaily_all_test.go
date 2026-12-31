package game

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
)

// 社区修复补丁 11 (2026-12-07): the random daily task draw is generic in config_id.
// Every type 110 activity in activity_template must have a turning row whose tasks
// exist, and a draw of any of them must work end to end (矩阵 v2 marks all 14 可开).

func TestRandomDailyEveryType110ActivityIsDrawable(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	var ids []uint32
	for id, config := range activityConfigs {
		if config.Type == activityTypeRandomDailyTask {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	if len(ids) < 14 {
		t.Fatalf("%d type 110 activities, expected at least 14", len(ids))
	}
	for _, id := range ids {
		config := activityConfigs[id]
		all := randomDailyTaskIDs(config)
		if len(all) == 0 {
			t.Fatalf("activity %d (config %d): no turning row or no tasks", id, config.ConfigID)
		}
		for _, task := range all {
			if _, ok := taskConfigs[task]; !ok {
				t.Fatalf("activity %d: task %d is not in task_data_template", id, task)
			}
		}
		candidates := randomDailyCandidates(config)
		if len(candidates) == 0 {
			t.Fatalf("activity %d has no drawable task (all unprogressable?)", id)
		}
	}
	// one draw for each, each on a fresh commander state: the first candidate is taken
	for _, id := range ids {
		config := openForTest(t, id)
		client := &connection.Client{CommanderID: player.ID}
		original := randomDailyPick
		randomDailyPick = func(n int) int { return 0 }
		err := game.handleActivityOperation(client, ops(id, 1, 0, 0))
		randomDailyPick = original
		if err != nil {
			t.Fatal(err)
		}
		st := state(t, game, player.ID, id)
		want := randomDailyCandidates(config)[0]
		if !slices.Equal(st.Data1List, []uint32{want}) || !sameServerDay(time.Unix(int64(st.Data1), 0), time.Now()) {
			t.Fatalf("activity %d: state after the draw %+v, want task %d", id, st, want)
		}
		if _, ok := rdTask(t, game, player.ID, want); !ok {
			t.Fatalf("activity %d: task %d was not given", id, want)
		}
	}
	_ = ctx
}
