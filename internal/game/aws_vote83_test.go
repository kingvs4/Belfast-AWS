package game

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// 补丁 83 (2026-12-11): the popularity vote stages (type 19), activityvote.go.
// Stage 1093 (activity_vote 40): tickets 65756, ticket_period 480,
// task_period 90201-90275, period_reward 30/50/75/100/150.

const (
	voteAct    = 1093
	voteStage  = 40
	voteTicket = 65756
)

func voteFixture(t *testing.T) (*Game, db.Commander, *connection.Client) {
	t.Helper()
	game, player, _ := fullManualFixture(t)
	if len(voteStageConfigs) == 0 {
		if err := loadVoteData(); err != nil {
			t.Fatal(err)
		}
	}
	openForTest(t, voteAct)
	// the ticket tasks open at level 25
	manualSQL(t, game, "UPDATE commanders SET level=30 WHERE id=?", player.ID)
	return game, player, &connection.Client{CommanderID: player.ID}
}

func voteGive(t *testing.T, game *Game, client *connection.Client, amount uint32) {
	t.Helper()
	if err := game.tx(context.Background(), client, func(tx *Tx) error {
		return tx.grantDrops([]*protobuf.DROPINFO{dropInfo(dropTypeVItem, voteTicket, amount)})
	}); err != nil {
		t.Fatal(err)
	}
}

func voteCast(t *testing.T, game *Game, client *connection.Client, stage, candidate, count uint32) {
	t.Helper()
	req := &protobuf.CS_11202{
		ActivityId: proto.Uint32(voteAct), Cmd: proto.Uint32(1),
		Arg1: proto.Uint32(stage), Arg2: proto.Uint32(candidate), Arg3: proto.Uint32(count),
	}
	if err := game.handleActivityOperation(client, req); err != nil {
		t.Fatal(err)
	}
}

func voteResource(t *testing.T, game *Game, commander, id uint32) uint32 {
	t.Helper()
	rows, err := game.DB.ListResources(context.Background(), commander)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ResourceID == id {
			return row.Amount
		}
	}
	return 0
}

func TestVoteStageData(t *testing.T) {
	voteFixture(t)
	config := activityConfigs[voteAct]
	if config.Type != activityTypeVote || config.ConfigID != voteStage {
		t.Fatalf("activity %d: type %d config_id %d", voteAct, config.Type, config.ConfigID)
	}
	stage := voteStageConfigs[voteStage]
	if stage.IsInGame != 1 || stage.TicketIDPeriod != voteTicket || stage.TicketPeriod != 480 {
		t.Fatalf("stage %+v", stage)
	}
	if ids := voteTaskPeriod(stage); len(ids) != 75 || ids[0] != 90201 || ids[74] != 90275 {
		t.Fatalf("task_period %v", ids)
	}
	if targets, drops := voteStageRewards(stage); !slices.Equal(targets, []uint32{30, 50, 75, 100, 150}) || len(drops) != 5 {
		t.Fatalf("period_reward %v %v", targets, drops)
	}
	if vitemLinks[voteTicket].VirtualType != virtualTypeVoteTicket {
		t.Fatalf("item %d virtual_type %d", voteTicket, vitemLinks[voteTicket].VirtualType)
	}
	if len(voteRankings[voteStage]) == 0 {
		t.Fatal("stage 40 has no candidate")
	}
}

// A ticket task pays into the wallet and the stage's data3, SC_11200's data1
// shows the wallet; once the stage is over its tasks can't be claimed, once
// data3 reached ticket_period they are claimed without tickets (补丁 117).
func TestVoteTicketTasks(t *testing.T) {
	game, player, client := voteFixture(t)
	ctx := context.Background()
	if _, err := syncVoteTasks(ctx, game.DB.Queries, player.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	finish := func(id uint32) {
		t.Helper()
		fixtureTask(t, game, player.ID, id) // handed out by the sync
		manualSQL(t, game, "UPDATE commander_tasks SET progress=? WHERE commander_id=? AND task_id=?", 1000000, player.ID, id)
	}
	claim := func(id uint32) {
		t.Helper()
		if err := game.handleSubmitTask(client, &protobuf.CS_20005{Id: proto.Uint32(id)}); err != nil {
			t.Fatal(err)
		}
	}
	finish(90201)
	claim(90201)
	if got := walletPT(t, game, player.ID, voteTicket); got != 10 {
		t.Fatalf("tickets after 90201: %d, want 10", got)
	}
	if fixtureTask(t, game, player.ID, 90201).SubmitTime == 0 {
		t.Fatal("90201 was not claimed")
	}
	if got := state(t, game, player.ID, voteAct).Data3; got != 10 {
		t.Fatalf("data3 after 90201: %d, want 10", got)
	}
	if got := activityPTInfo(t, game, player, voteAct).GetData1(); got != 10 {
		t.Fatalf("SC_11200 data1: %d, want 10", got)
	}

	// the stage is full
	row := state(t, game, player.ID, voteAct)
	row.Data3 = 480
	if err := game.DB.SaveActivity(ctx, db.SaveActivityParams(row)); err != nil {
		t.Fatal(err)
	}
	// 补丁 117: claimed (the client drops it) without the tickets
	finish(90202)
	claim(90202)
	if got := walletPT(t, game, player.ID, voteTicket); got != 10 {
		t.Fatalf("a full stage still paid: %d", got)
	}
	if got := state(t, game, player.ID, voteAct).Data3; got != 480 {
		t.Fatalf("a full stage's data3: %d, want 480", got)
	}
	if fixtureTask(t, game, player.ID, 90202).SubmitTime == 0 {
		t.Fatal("a full stage's task was refused")
	}

	// the stage is over
	row.Data3 = 0
	if err := game.DB.SaveActivity(ctx, db.SaveActivityParams(row)); err != nil {
		t.Fatal(err)
	}
	closed := activityConfigs[voteAct]
	closed.Time = gamedata.Window{}
	activityConfigs[voteAct] = closed
	if _, open := openActivity(voteAct, time.Now()); open {
		t.Fatal("the zero window is still open, the premise of the check")
	}
	finish(90203)
	claim(90203)
	if got := walletPT(t, game, player.ID, voteTicket); got != 10 {
		t.Fatalf("a closed stage still paid: %d", got)
	}
	if fixtureTask(t, game, player.ID, 90203).SubmitTime != 0 {
		t.Fatal("a closed stage's task was claimed")
	}
}

// CS_11202 cmd 1 moves tickets from data1 (the wallet) to data2 and pays each
// period_reward target it crosses, once.
func TestVoteCastAndStageRewards(t *testing.T) {
	game, player, client := voteFixture(t)
	candidate := voteRankings[voteStage][0]
	voteGive(t, game, client, 100)
	if got := walletPT(t, game, player.ID, voteTicket); got != 100 {
		t.Fatalf("tickets given: %d", got)
	}
	if got := state(t, game, player.ID, voteAct).Data3; got != 100 {
		t.Fatalf("data3 after 100 tickets: %d", got)
	}
	unchanged := func(why string) {
		t.Helper()
		if got := walletPT(t, game, player.ID, voteTicket); got != 100 {
			t.Fatalf("%s: tickets %d, want 100", why, got)
		}
		if got := state(t, game, player.ID, voteAct).Data2; got != 0 {
			t.Fatalf("%s: data2 %d, want 0", why, got)
		}
	}
	voteCast(t, game, client, voteStage, candidate, 0)
	unchanged("no tickets")
	voteCast(t, game, client, 41, candidate, 10)
	unchanged("another stage")
	voteCast(t, game, client, voteStage, 999999999, 10)
	unchanged("not a candidate")
	voteCast(t, game, client, voteStage, candidate, 101)
	unchanged("more than held")

	gold, oil := voteResource(t, game, player.ID, 1), voteResource(t, game, player.ID, 2)
	voteCast(t, game, client, voteStage, candidate, 30)
	if got := walletPT(t, game, player.ID, voteTicket); got != 70 {
		t.Fatalf("tickets after 30 votes: %d", got)
	}
	if got := state(t, game, player.ID, voteAct).Data2; got != 30 {
		t.Fatalf("data2 after 30 votes: %d", got)
	}
	if got := voteResource(t, game, player.ID, 1); got != gold+1000 {
		t.Fatalf("gold after reaching 30: %d, want %d", got, gold+1000)
	}
	voteCast(t, game, client, voteStage, candidate, 19)
	if got := voteResource(t, game, player.ID, 2); got != oil {
		t.Fatalf("49 votes paid the 50 target: oil %d", got)
	}
	voteCast(t, game, client, voteStage, candidate, 1)
	if got := voteResource(t, game, player.ID, 2); got != oil+200 {
		t.Fatalf("oil after reaching 50: %d, want %d", got, oil+200)
	}
	voteCast(t, game, client, voteStage, candidate, 50)
	if got := state(t, game, player.ID, voteAct).Data2; got != 100 {
		t.Fatalf("data2 after 100 votes: %d", got)
	}
	if got := voteResource(t, game, player.ID, 1); got != gold+1000 {
		t.Fatalf("the 30 target paid twice: gold %d", got)
	}
	if got := activityPTInfo(t, game, player, voteAct).GetData1(); got != 0 {
		t.Fatalf("SC_11200 data1 after spending all: %d", got)
	}
}
