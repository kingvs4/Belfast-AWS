package game

import (
	"context"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// 补丁 117 (2026-12-12): a full vote stage's ticket task (data3 at
// ticket_period) is claimed without its tickets instead of refused:
// TaskProgressUpdateCommand submits it again at every task progress update
// while it stays unclaimed, and SubmitTaskCommand shows errorTip on each
// refusal. The stage's tasks come back with the next stage (syncVoteTasks).

func voteSetData3(t *testing.T, game *Game, commander, data3 uint32) {
	t.Helper()
	// activityState, not state: the row may not exist yet (a new one carries
	// the commander, which the foreign key needs)
	row, err := activityState(context.Background(), game.DB.Queries, commander, activityConfigs[voteAct])
	if err != nil {
		t.Fatal(err)
	}
	row.Data3 = data3
	if err := game.DB.SaveActivity(context.Background(), db.SaveActivityParams(row)); err != nil {
		t.Fatal(err)
	}
}

func voteFinish(t *testing.T, game *Game, commander, id uint32) {
	t.Helper()
	fixtureTask(t, game, commander, id) // handed out by the sync
	manualSQL(t, game, "UPDATE commander_tasks SET progress=? WHERE commander_id=? AND task_id=?", 1000000, commander, id)
}

// The missions' claim all (CS_20011) takes a full stage's tasks too, without
// tickets.
func TestVoteFullStageClaimAll(t *testing.T) {
	game, player, client := voteFixture(t)
	ctx := context.Background()
	if _, err := syncVoteTasks(ctx, game.DB.Queries, player.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	voteFinish(t, game, player.ID, 90204)
	voteFinish(t, game, player.ID, 90205)
	voteSetData3(t, game, player.ID, 480)
	if err := game.handleSubmitTasks(client, &protobuf.CS_20011{IdList: []uint32{90204, 90205}}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []uint32{90204, 90205} {
		if fixtureTask(t, game, player.ID, id).SubmitTime == 0 {
			t.Fatalf("%d of a full stage was refused", id)
		}
	}
	if got := walletPT(t, game, player.ID, voteTicket); got != 0 {
		t.Fatalf("a full stage paid %d tickets", got)
	}
	if got := state(t, game, player.ID, voteAct).Data3; got != 480 {
		t.Fatalf("data3 %d, want 480", got)
	}
}

// A task claimed while the stage was full is handed out again once the next
// stage started (accepted before it: syncVoteTasks deletes and accepts it
// anew), and pays then.
func TestVoteFullStageNextStage(t *testing.T) {
	game, player, client := voteFixture(t)
	ctx := context.Background()
	now := time.Now()
	windowed := activityConfigs[voteAct]
	windowed.Time = gamedata.Window{Start: now.Add(-time.Hour), End: now.Add(time.Hour)}
	activityConfigs[voteAct] = windowed // voteFixture's Cleanup restores it
	if _, open := openActivity(voteAct, now); !open {
		t.Fatal("the stage's window isn't open, the premise of the check")
	}
	if _, err := syncVoteTasks(ctx, game.DB.Queries, player.ID, now); err != nil {
		t.Fatal(err)
	}
	claim := func(id uint32) {
		t.Helper()
		if err := game.handleSubmitTask(client, &protobuf.CS_20005{Id: proto.Uint32(id)}); err != nil {
			t.Fatal(err)
		}
	}

	// full: claimed without tickets
	voteSetData3(t, game, player.ID, 480)
	voteFinish(t, game, player.ID, 90201)
	claim(90201)
	if fixtureTask(t, game, player.ID, 90201).SubmitTime == 0 || walletPT(t, game, player.ID, voteTicket) != 0 {
		t.Fatal("a full stage: refused, or paid")
	}

	// the next stage: the task was accepted before it started
	before := uint32(windowed.Time.Start.Unix()) - 60
	manualSQL(t, game, "UPDATE commander_tasks SET accept_time=? WHERE commander_id=? AND task_id=?", before, player.ID, 90201)
	voteSetData3(t, game, player.ID, 0)
	if _, err := syncVoteTasks(ctx, game.DB.Queries, player.ID, now); err != nil {
		t.Fatal(err)
	}
	task := fixtureTask(t, game, player.ID, 90201)
	if task.SubmitTime != 0 || task.AcceptTime < uint32(windowed.Time.Start.Unix()) {
		t.Fatalf("not handed out again: submit %d accept %d", task.SubmitTime, task.AcceptTime)
	}
	voteFinish(t, game, player.ID, 90201)
	claim(90201)
	if got := walletPT(t, game, player.ID, voteTicket); got != 10 {
		t.Fatalf("the next stage paid %d, want 10", got)
	}
	if got := state(t, game, player.ID, voteAct).Data3; got != 10 {
		t.Fatalf("the next stage's data3 %d, want 10", got)
	}
}

// withoutVoteTickets drops the vote tickets only and leaves its argument as
// it was.
func TestWithoutVoteTickets(t *testing.T) {
	voteFixture(t)
	drops := []*protobuf.DROPINFO{
		dropInfo(dropTypeVItem, voteTicket, 10),
		dropInfo(dropTypeResource, 1, 100),
		dropInfo(dropTypeItem, voteTicket, 1), // an item of the same id, not a vitem
	}
	kept := withoutVoteTickets(drops)
	if len(kept) != 2 || kept[0].GetType() != dropTypeResource || kept[1].GetType() != dropTypeItem {
		t.Fatalf("kept %v", kept)
	}
	if len(drops) != 3 || drops[0].GetType() != dropTypeVItem || drops[1].GetType() != dropTypeResource {
		t.Fatalf("the argument changed: %v", drops)
	}
}
