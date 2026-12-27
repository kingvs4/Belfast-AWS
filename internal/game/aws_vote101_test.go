package game

import (
	"context"
	"slices"
	"testing"
)

// 补丁 101 (2026-12-12): the votes cast are stored server-wide
// (vote_tallies_v1) and the rankings (SC_17204, the later stages' candidates)
// are built from them. Stage 40's places 1, 8, 9... go on to 41, 2, 7, 10...
// to 42 (rank_to_next).

func voteRankKeys(t *testing.T, game *Game, stage uint32) []uint32 {
	t.Helper()
	ranking, err := liveVoteRanking(context.Background(), game.DB.Queries, stage)
	if err != nil {
		t.Fatal(err)
	}
	keys := make([]uint32, len(ranking))
	for i, entry := range ranking {
		keys[i] = entry.candidate
	}
	return keys
}

func voteTally(t *testing.T, game *Game, stage uint32) map[uint32]uint32 {
	t.Helper()
	tallies, err := game.DB.VoteTallies(context.Background(), stage)
	if err != nil {
		t.Fatal(err)
	}
	return tallies
}

// With no vote the rankings are the data order, as before 补丁 101.
func TestVoteTallyNoVotesKeepsDataOrder(t *testing.T) {
	game, _, _ := voteFixture(t)
	for _, stage := range voteStageIDs {
		if got := voteRankKeys(t, game, stage); !slices.Equal(got, voteRankings[stage]) {
			t.Fatalf("stage %d: live ranking %d entries differs from the data order %d", stage, len(got), len(voteRankings[stage]))
		}
	}
	reply, err := voteRankReply(context.Background(), game.DB.Queries, voteStage)
	if err != nil {
		t.Fatal(err)
	}
	if len(reply.GetList()) != len(voteRankings[voteStage]) {
		t.Fatalf("SC_17204 %d entries, want %d", len(reply.GetList()), len(voteRankings[voteStage]))
	}
	for _, entry := range reply.GetList() {
		if entry.GetValue1() != 0 || entry.GetValue2() != 0 || entry.GetValue3() != 0 {
			t.Fatalf("no vote yet, entry %v", entry)
		}
	}
	if unknown, err := voteRankReply(context.Background(), game.DB.Queries, 999999); err != nil || len(unknown.GetList()) != 0 {
		t.Fatalf("unknown stage: %v %v", unknown, err)
	}
}

// A vote taken adds to its candidate server-wide; refused ones don't.
// SC_17204 is most votes first, ties in data order, value1 = value2 = votes.
func TestVoteTallyRankingAndReply(t *testing.T) {
	game, _, client := voteFixture(t)
	static := slices.Clone(voteRankings[voteStage])
	if len(static) < 5 {
		t.Fatalf("stage 40 has %d candidates", len(static))
	}
	second := static[1]
	voteGive(t, game, client, 100)

	voteCast(t, game, client, voteStage, 999999999, 10)
	voteCast(t, game, client, voteStage, second, 101)
	voteCast(t, game, client, voteStage, second, 0)
	if got := voteTally(t, game, voteStage); len(got) != 0 {
		t.Fatalf("refused votes were tallied: %v", got)
	}

	voteCast(t, game, client, voteStage, second, 15)
	voteCast(t, game, client, voteStage, second, 5)
	if got := voteTally(t, game, voteStage)[second]; got != 20 {
		t.Fatalf("tally of %d: %d, want 20", second, got)
	}
	// a tie: cast for the 4th first, the 3rd still ranks ahead
	voteCast(t, game, client, voteStage, static[3], 5)
	voteCast(t, game, client, voteStage, static[2], 5)

	want := append([]uint32{second, static[2], static[3], static[0]}, static[4:]...)
	if got := voteRankKeys(t, game, voteStage); !slices.Equal(got, want) {
		t.Fatalf("stage 40 ranking starts %v, want %v", got[:5], want[:5])
	}
	reply, err := voteRankReply(context.Background(), game.DB.Queries, voteStage)
	if err != nil {
		t.Fatal(err)
	}
	list := reply.GetList()
	for i, votes := range []uint32{20, 5, 5, 0} {
		e := list[i]
		if e.GetKey() != want[i] || e.GetValue1() != votes || e.GetValue2() != votes || e.GetValue3() != 0 {
			t.Fatalf("SC_17204 entry %d: %v, want key %d votes %d", i, e, want[i], votes)
		}
	}
	if len(list) != len(static) {
		t.Fatalf("SC_17204 %d entries, want %d", len(list), len(static))
	}
}

// The later stages' candidates are the earlier stage's places as the votes
// rank them: the 2nd of the data order goes on to 42, once it is 1st to 41.
func TestVoteTallyAdvancesByVotes(t *testing.T) {
	game, _, client := voteFixture(t)
	static := slices.Clone(voteRankings[voteStage])
	second := static[1]
	if keys := voteRankKeys(t, game, 41); slices.Contains(keys, second) || keys[0] != static[0] {
		t.Fatalf("before: stage 41 starts %v, %d should be in 42", keys[:3], second)
	}
	if keys := voteRankKeys(t, game, 42); keys[0] != second {
		t.Fatalf("before: stage 42 starts %v, want %d", keys[:3], second)
	}
	voteGive(t, game, client, 10)
	voteCast(t, game, client, voteStage, second, 10)
	keys41 := voteRankKeys(t, game, 41)
	if keys41[0] != second || len(keys41) != len(voteRankings[41]) {
		t.Fatalf("after: stage 41 starts %v (%d entries), want %d first", keys41[:3], len(keys41), second)
	}
	keys42 := voteRankKeys(t, game, 42)
	if slices.Contains(keys42, second) || keys42[0] != static[0] {
		t.Fatalf("after: stage 42 starts %v, want %d first and no %d", keys42[:3], static[0], second)
	}
	// the final (46) reaches back through 41-45 without a loop or a duplicate
	keys46 := voteRankKeys(t, game, 46)
	seen := map[uint32]bool{}
	for _, key := range keys46 {
		if seen[key] {
			t.Fatalf("stage 46 lists %d twice", key)
		}
		seen[key] = true
	}
	if !seen[second] || len(keys46) != len(voteRankings[46]) {
		t.Fatalf("stage 46: %d entries (want %d), has %d: %v", len(keys46), len(voteRankings[46]), second, seen[second])
	}
}
