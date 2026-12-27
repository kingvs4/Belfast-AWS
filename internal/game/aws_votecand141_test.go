package game

import (
	"errors"
	"maps"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/protobuf"
)

// Patch 141: the candidates of a vote stage (votes.go voteCandidates) on a
// stage table of the test's own, and CS_17203 (handleFetchVoteRank), which no
// test called by name before. No change to the game code. Patch 101's tests
// reach voteCandidates through the real data (stages 40-46); these take the
// edges the data doesn't have: places out of range, a candidate sent by two
// stages, the stages' order, an error of the ranking.

// vc141Stages publishes configs and advances as the vote stages until the
// test ends.
func vc141Stages(t *testing.T, configs map[uint32]voteStageConfig, advances map[uint32][]voteAdvance) {
	t.Helper()
	oc, oa, oi := voteStageConfigs, voteAdvances, voteStageIDs
	voteStageConfigs, voteAdvances, voteStageIDs = configs, advances, slices.Sorted(maps.Keys(configs))
	t.Cleanup(func() { voteStageConfigs, voteAdvances, voteStageIDs = oc, oa, oi })
}

// vc141Rank ranks the stages as rankings has them and records what it was
// asked; fail makes it fail for that stage.
func vc141Rank(rankings map[uint32][]uint32, fail uint32, asked *[]uint32) func(uint32) ([]uint32, error) {
	return func(from uint32) ([]uint32, error) {
		*asked = append(*asked, from)
		if from == fail {
			return nil, errors.New("vc141 rank")
		}
		return rankings[from], nil
	}
}

func TestVC141Candidates(t *testing.T) {
	vc141Stages(t, map[uint32]voteStageConfig{
		10: {ID: 10, GroupData: []uint32{101, 102, 103}},
		20: {ID: 20, GroupData: []uint32{201, 202}},
		30: {ID: 30},
		40: {ID: 40},
	}, map[uint32][]voteAdvance{
		// 30 takes 10's 3rd and 1st (0 and 4 are no place of 3), then 20's
		// 1st and 2nd; 40 takes 10's 2nd; 10 has its own group_data, so
		// what 20 sends it is not taken
		10: {{30, []uint32{3, 1, 0, 4}}, {40, []uint32{2}}},
		20: {{30, []uint32{1, 2}}, {10, []uint32{1}}},
	})
	rankings := map[uint32][]uint32{10: {101, 102, 103}, 20: {201, 101}}

	// group_data: as it is, a copy, the ranking not asked
	var asked []uint32
	got, err := voteCandidates(10, vc141Rank(rankings, 0, &asked))
	must(t, err)
	if !slices.Equal(got, []uint32{101, 102, 103}) || len(asked) != 0 {
		t.Fatalf("stage 10: %v, asked %v", got, asked)
	}
	got[0] = 999
	if voteStageConfigs[10].GroupData[0] != 101 {
		t.Fatalf("stage 10's group_data changed: %v", voteStageConfigs[10].GroupData)
	}

	// rank_to_next: the stages in id order, each in its ranks' order; out
	// of range places left out, 101 once although 20 sends it too
	asked = nil
	got, err = voteCandidates(30, vc141Rank(rankings, 0, &asked))
	must(t, err)
	if !slices.Equal(got, []uint32{103, 101, 201}) {
		t.Fatalf("stage 30: %v", got)
	}
	if !slices.Equal(asked, []uint32{10, 20}) {
		t.Fatalf("stage 30 asked %v", asked)
	}
	// what goes elsewhere doesn't come here
	asked = nil
	got, err = voteCandidates(40, vc141Rank(rankings, 0, &asked))
	must(t, err)
	if !slices.Equal(got, []uint32{102}) || !slices.Equal(asked, []uint32{10}) {
		t.Fatalf("stage 40: %v, asked %v", got, asked)
	}

	// the ranking failing: the error, no candidates
	asked = nil
	got, err = voteCandidates(30, vc141Rank(rankings, 20, &asked))
	if err == nil || got != nil {
		t.Fatalf("stage 30, 20 failing: %v %v", got, err)
	}

	// an unknown stage: none
	asked = nil
	got, err = voteCandidates(99, vc141Rank(rankings, 0, &asked))
	must(t, err)
	if len(got) != 0 || len(asked) != 0 {
		t.Fatalf("stage 99: %v, asked %v", got, asked)
	}
}

func TestVC141Handler(t *testing.T) {
	g, _, c := voteFixture(t)
	req := func(stage uint32) *protobuf.CS_17203 { return &protobuf.CS_17203{Type: proto.Uint32(stage)} }
	// a stage, the final, an unknown one: answered without failing
	for _, stage := range []uint32{voteStage, 46, 999999} {
		must(t, g.handleFetchVoteRank(c, req(stage)))
	}
}
