package game

import (
	"slices"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
)

// 补丁 48 (2026-12-08): the April Fool puzzles (5267, 5879, 50493): a puzzle row
// with a chapter, whose battle is the client's own simulation.

func TestAprilFoolPuzzleFlow(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	const act = 5267
	openForTest(t, act)
	row, ok := puzzleOf(activityConfigs[act])
	if !ok || row.Chapter != 1360005 || len(row.Pickup) != 7 || len(row.Drop) != 4 {
		t.Fatalf("row %+v ok=%v", row, ok)
	}
	pzOp(t, game, client, act, 1, 0) // nothing activated
	pzOp(t, game, client, act, 4, 0) // not completed
	if st := state(t, game, player.ID, act); st.Data1 != 0 {
		t.Fatalf("state %+v", st)
	}
	for _, piece := range row.Drop { // dropped by stages, then activated
		pzGive(t, game, player.ID, piece)
	}
	for _, piece := range row.pieces() {
		pzOp(t, game, client, act, 2, piece)
	}
	if info := activityPTInfo(t, game, player, act); !slices.Equal(info.GetData2List(), row.pieces()) {
		t.Fatalf("activated %v", info.GetData2List())
	}
	pzOp(t, game, client, act, 1, 0) // the client sends it after its simulation battle
	if st := state(t, game, player.ID, act); st.Data1 != 1 {
		t.Fatalf("not completed: %+v", st)
	}
	pzOp(t, game, client, act, 4, 0)
	if st := state(t, game, player.ID, act); st.Data1 != 2 {
		t.Fatalf("the extra did not go through: %+v", st)
	}
	if info := activityPTInfo(t, game, player, act); info.GetData1() != 2 {
		t.Fatalf("after relog %v", info)
	}
}
