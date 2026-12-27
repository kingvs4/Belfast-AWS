package game

import (
	"context"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// A rerun task list's claimed task must come back in SC_20001 after a
// relogin: CoreLoginTemplatePage.UpdateTask asserts each day's task is in
// TaskProxy's data or finishData.
func TestRerunTaskListReloginKeepsClaimedTask(t *testing.T) {
	gmFixture(t)
	game, players := plainFixture(t, 41605)
	player, ctx := players[0], context.Background()
	data := activitySnapshot()
	config := data.configs[helenaLoginActivityID]
	data.configs = map[uint32]activityConfig{config.ID: config}
	publishActivities(data)
	const rerunID = 9
	day := taskListDays(config)[0]
	client := &connection.Client{CommanderID: player.ID}
	if err := game.handleRerunActivate(client, &protobuf.CS_11214{ActivityReId: proto.Uint32(rerunID)}); err != nil {
		t.Fatal(err)
	}
	seedTaskListTasks(t, game, player.ID, day[1:], day[:1])

	for login := 1; login <= 2; login++ {
		msg, err := taskList(ctx, game.DB.Queries, player.ID)
		if err != nil {
			t.Fatal(err)
		}
		got := map[uint32]*protobuf.TASKINFO{}
		for _, info := range msg.GetInfo() {
			got[info.GetId()] = info
		}
		if info := got[day[0]]; info == nil || info.GetSubmitTime() == 0 {
			t.Errorf("login %d SC_20001 claimed task %d = %v, want it with submit_time", login, day[0], info)
		}
		if info := got[day[1]]; info == nil || info.GetSubmitTime() != 0 {
			t.Errorf("login %d SC_20001 unclaimed task %d = %v, want it unclaimed", login, day[1], info)
		}
		reply, err := game.activityList(ctx, player)
		if err != nil {
			t.Fatal(err)
		}
		if got := activityListEntry(reply, config.ID).GetData3(); got != 1 {
			t.Errorf("login %d SC_11200 data3 = %d, want 1", login, got)
		}
	}
}
