package game

import (
	"context"
	"slices"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

func TestIslandEntryAndTaskProgressSurviveReentry(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: player.ID}
	const taskID = 10001000
	const targetID = 100010001

	enter := func() {
		t.Helper()
		reply, err := game.enterIsland(ctx, client, player.ID, "")
		if err != nil || reply.GetResult() != 0 {
			t.Fatalf("enter own island: reply %v, error %v", reply, err)
		}
	}
	read := func() *islandState {
		t.Helper()
		state, err := readIsland(ctx, game.DB.Queries, player.ID)
		if err != nil || state == nil {
			t.Fatalf("read persisted island: %v", err)
		}
		return state
	}
	submit := func() {
		t.Helper()
		if err := game.handleIslandTaskSubmit(client, &protobuf.CS_21038{TaskId: proto.Uint32(taskID)}); err != nil {
			t.Fatal(err)
		}
	}
	enter()
	if err := game.handleIslandTaskAccept(client, &protobuf.CS_21032{TaskIdList: []uint32{taskID}}); err != nil {
		t.Fatal(err)
	}
	submit()
	state := read()
	if islandTask(state, taskID) == nil || slices.Contains(state.public().TaskInfo.TaskIdListFinish, uint32(taskID)) {
		t.Fatal("incomplete task did not stay active")
	}
	if err := game.handleIslandTaskUpdate(client, &protobuf.CS_21036{
		TaskId: proto.Uint32(taskID), TargetId: proto.Uint32(targetID), TargetCount: proto.Uint32(1),
	}); err != nil {
		t.Fatal(err)
	}
	if err := game.handleIslandExit(client, &protobuf.CS_21204{}); err != nil {
		t.Fatal(err)
	}
	if _, here := game.islandOf(client); here {
		t.Fatal("exit left the client registered in the island")
	}
	client = &connection.Client{CommanderID: player.ID}
	enter()
	state = read()
	running := islandTask(state, taskID)
	if running == nil || islandTaskProgress(running, targetID).GetTargetCount() != 1 {
		t.Fatal("reentry did not retain task progress")
	}
	submit()
	state = read()
	if islandTask(state, taskID) != nil || !slices.Contains(state.public().TaskInfo.TaskIdListFinish, uint32(taskID)) {
		t.Fatal("completed task was not marked claimed")
	}
	submit()
	if !proto.Equal(state.island, read().island) {
		t.Fatal("duplicate claim changed the persisted island")
	}
}
