package game

import (
	"slices"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// 补丁 102 (2026-12-12): 1110 (type 74, activity_event_pt type 7, pt 0) counts
// the votes cast in the popularity vote; targets 60, 80 ... 1500.

const votePTAct = 1110

func votePTClaim(t *testing.T, game *Game, client *connection.Client, target uint32) {
	t.Helper()
	req := &protobuf.CS_11202{ActivityId: proto.Uint32(votePTAct), Cmd: proto.Uint32(1), Arg1: proto.Uint32(target)}
	if err := game.handleActivityOperation(client, req); err != nil {
		t.Fatal(err)
	}
}

func TestVotePTCountsVotesCast(t *testing.T) {
	game, player, client := voteFixture(t)
	openForTest(t, votePTAct)
	pt, ok := ptBuffEligible(activityConfigs[votePTAct])
	if !ok || pt.Type != ptKindVotes || pt.PT != 0 || len(pt.Target) != 20 || pt.Target[0] != 60 || pt.Target[1] != 80 {
		t.Fatalf("1110 eligible %v: %+v", ok, pt)
	}
	candidate := voteRankings[voteStage][0]
	voteGive(t, game, client, 100)

	// refused votes don't count
	voteCast(t, game, client, voteStage, 999999999, 10)
	voteCast(t, game, client, voteStage, candidate, 101)
	if got := state(t, game, player.ID, votePTAct).Data1; got != 0 {
		t.Fatalf("1110 data1 after refused votes: %d", got)
	}

	voteCast(t, game, client, voteStage, candidate, 40)
	voteCast(t, game, client, voteStage, voteRankings[voteStage][1], 20)
	if got := state(t, game, player.ID, votePTAct).Data1; got != 60 {
		t.Fatalf("1110 data1 after 60 votes: %d, want 60", got)
	}
	if got := activityPTInfo(t, game, player, votePTAct).GetData1(); got != 60 {
		t.Fatalf("SC_11200 1110 data1: %d, want 60", got)
	}

	// 80 isn't reached, 60 is
	votePTClaim(t, game, client, 80)
	if got := state(t, game, player.ID, votePTAct).Data1List; len(got) != 0 {
		t.Fatalf("80 claimed with 60 points: %v", got)
	}
	votePTClaim(t, game, client, 60)
	if got := state(t, game, player.ID, votePTAct).Data1List; !slices.Equal(got, []uint32{60}) {
		t.Fatalf("1110 data1_list after claiming 60: %v", got)
	}
	votePTClaim(t, game, client, 60)
	if got := state(t, game, player.ID, votePTAct).Data1List; !slices.Equal(got, []uint32{60}) {
		t.Fatalf("60 claimed twice: %v", got)
	}

	// 1110 over: votes no longer count
	closed := activityConfigs[votePTAct]
	closed.Time = gamedata.Window{}
	activityConfigs[votePTAct] = closed
	voteCast(t, game, client, voteStage, candidate, 10)
	if got := state(t, game, player.ID, voteAct).Data2; got != 70 {
		t.Fatalf("the vote itself wasn't taken: data2 %d, want 70", got)
	}
	if got := state(t, game, player.ID, votePTAct).Data1; got != 60 {
		t.Fatalf("a closed 1110 still counted: %d, want 60", got)
	}
}
