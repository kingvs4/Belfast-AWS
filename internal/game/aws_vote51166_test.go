package game

import (
	"context"
	"slices"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
)

// 补丁 51 (2026-12-09): 51166 (the 2025 popularity vote's reward page, type 86,
// config_id 3, tasks 27621-27623) end to end in the copy: opened, the login
// sync puts the three tasks in the commander's task table (the main source has
// no task pool code, so there the page finds no task: AR's report), claiming
// gives the gear skins 3096-3098 (补丁 50 put them in the server's table).

var voteTasks = []uint32{27621, 27622, 27623}

func voteList(t *testing.T, game *Game, commander uint32) map[uint32]uint32 {
	t.Helper()
	list, err := taskList(context.Background(), game.DB.Queries, commander)
	if err != nil {
		t.Fatal(err)
	}
	out := map[uint32]uint32{}
	for _, info := range list.GetInfo() {
		if slices.Contains(voteTasks, info.GetId()) {
			out[info.GetId()] = info.GetSubmitTime()
		}
	}
	return out
}

func TestPopularityVote51166TasksReachTheCommander(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	const id = 51166
	config, ok := activityConfigs[id]
	if !ok || !config.Time.Always || config.Type != activityTypeTaskPool || !slices.Equal(taskPoolTasks(config), voteTasks) {
		t.Fatalf("51166: %+v ok=%v", config, ok)
	}
	// Close the pool only for the negative case, even when the table opens it.
	t.Cleanup(func() { activityConfigs[id] = config })
	activityConfigs[id] = originalClosed(t, id)
	tpSync(t, game, player.ID)
	if got := voteList(t, game, player.ID); len(got) != 0 {
		t.Fatalf("a closed 51166 handed out %v", got)
	}
	// opened: the three tasks are in the task table after the login sync, none claimed
	activityConfigs[id] = config
	tpSync(t, game, player.ID)
	tpSync(t, game, player.ID) // twice: nothing new
	got := voteList(t, game, player.ID)
	if len(got) != 3 {
		t.Fatalf("after the login sync: %v", got)
	}
	for task, submitted := range got {
		if submitted != 0 {
			t.Fatalf("task %d already claimed: %v", task, got)
		}
	}
	// claim the three: the gear skins arrive, and a claimed task stays claimed after a relog
	for _, task := range voteTasks {
		tpClaim(game, client, task)
	}
	tpSync(t, game, player.ID)
	after := voteList(t, game, player.ID)
	for _, task := range voteTasks {
		if after[task] == 0 {
			t.Fatalf("task %d was not claimed: %v", task, after)
		}
	}
	rows, err := game.DB.ListEquipSkins(context.Background(), player.ID)
	if err != nil {
		t.Fatal(err)
	}
	box := map[uint32]uint32{}
	for _, row := range rows {
		box[row.SkinID] = row.Count
	}
	for _, skin := range []uint32{3096, 3097, 3098} {
		if box[skin] != 1 {
			t.Fatalf("skin %d count %d, want 1 (box %v)", skin, box[skin], box)
		}
	}
}
