package game

import (
	"context"
	"slices"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
)

// 15 (夜班修复窗口 2026-12-07): picture puzzle activities (type 21).
// 51413: four pickup pieces 68771..68774, no awards. 4889: twelve dropped pieces.

func pzOp(t *testing.T, game *Game, client *connection.Client, act, cmd, piece uint32) {
	t.Helper()
	if err := game.handleActivityOperation(client, ops(act, cmd, piece, 0)); err != nil {
		t.Fatal(err)
	}
}

func pzGive(t *testing.T, game *Game, commander, item uint32) {
	t.Helper()
	if _, _, err := game.commit(context.Background(), commander, func(tx *Tx) error { return tx.AddVirtualItem(item, 1) }); err != nil {
		t.Fatal(err)
	}
}

func TestPuzzleRowsThatAreImplemented(t *testing.T) {
	fullManualFixture(t)
	var got []uint32
	for id, config := range activityConfigs {
		if config.Type != activityTypePuzzle {
			continue
		}
		if row, ok := puzzleOf(config); ok {
			got = append(got, id)
			for _, piece := range row.pieces() {
				if vitemLinks[piece].VirtualType != 1 {
					t.Errorf("activity %d: piece %d is not a virtual_type 1 item", id, piece)
				}
			}
		}
	}
	slices.Sort(got)
	want := []uint32{4889, 4935, 5093, 5267, 5309, 5689, 5788, 5879, 50422, 50493, 50810, 51413}
	if !slices.Equal(got, want) {
		t.Fatalf("implemented puzzles %v, want %v", got, want)
	}
	// the April Fool puzzles (5267 5879 50493) have a chapter, a simulation battle the
	// client runs alone (补丁 48): implemented
	for _, id := range []uint32{5267, 5879, 50493} {
		if row, ok := puzzleOf(activityConfigs[id]); !ok || row.Chapter == 0 {
			t.Fatalf("%d (a simulation battle row) is not implemented", id)
		}
	}
}

func TestPuzzlePickupPiecesActivateAndComplete(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	openForTest(t, 51413)
	pieces := []uint32{68771, 68772, 68773, 68774}
	pzOp(t, game, client, 51413, 2, 99999) // not a piece of it
	pzOp(t, game, client, 51413, 1, 0)     // nothing activated yet
	if state(t, game, player.ID, 51413).Data1 != 0 {
		t.Fatal("completed with no piece activated")
	}
	for _, piece := range pieces[:3] {
		pzOp(t, game, client, 51413, 2, piece)
	}
	pzOp(t, game, client, 51413, 2, pieces[0]) // twice
	pzOp(t, game, client, 51413, 1, 0)         // one piece missing
	if state(t, game, player.ID, 51413).Data1 != 0 {
		t.Fatal("completed with a piece missing")
	}
	info := activityPTInfo(t, game, player, 51413)
	if !slices.Equal(info.GetData2List(), pieces[:3]) || info.StrData1 != nil {
		t.Fatalf("SC_11200: data2_list %v str_data1 %v", info.GetData2List(), info.StrData1)
	}
	pzOp(t, game, client, 51413, 2, pieces[3])
	pzOp(t, game, client, 51413, 1, 0)
	if state(t, game, player.ID, 51413).Data1 != 1 {
		t.Fatal("did not complete with all four activated")
	}
	pzOp(t, game, client, 51413, 1, 0) // once
	pzOp(t, game, client, 51413, 4, 0) // the extra: data1 1 -> 2 (no reward is known)
	if st := state(t, game, player.ID, 51413); st.Data1 != 2 {
		t.Fatalf("state %+v", st)
	}
	pzOp(t, game, client, 51413, 4, 0) // once
	pzOp(t, game, client, 51413, 1, 0) // and complete is over
	if st := state(t, game, player.ID, 51413); st.Data1 != 2 {
		t.Fatalf("state %+v", st)
	}
	if info := activityPTInfo(t, game, player, 51413); info.GetData1() != 2 || len(info.GetData2List()) != 4 {
		t.Fatalf("after relog: %v", info)
	}
}

func TestPuzzleDroppedPiecesAreCollectedThenActivated(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	row, _ := puzzleOf(activityConfigs[4889])
	piece := row.Drop[0]
	pzGive(t, game, player.ID, piece) // closed: not recorded
	if len(state(t, game, player.ID, 4889).Data1List) != 0 {
		t.Fatal("a closed puzzle collected a piece")
	}
	openForTest(t, 4889)
	pzOp(t, game, client, 4889, 2, piece) // not owned yet
	if len(puzzleListsOf(state(t, game, player.ID, 4889)).Activated) != 0 {
		t.Fatal("activated a piece not owned")
	}
	pzGive(t, game, player.ID, piece)
	pzGive(t, game, player.ID, piece) // twice: listed once
	if got := state(t, game, player.ID, 4889).Data1List; !slices.Equal(got, []uint32{piece}) {
		t.Fatalf("data1_list %v", got)
	}
	pzGive(t, game, player.ID, 1) // some other virtual item
	pzOp(t, game, client, 4889, 2, piece)
	if got := puzzleListsOf(state(t, game, player.ID, 4889)).Activated; !slices.Equal(got, []uint32{piece}) {
		t.Fatalf("activated %v", got)
	}
	pzOp(t, game, client, 4889, 1, 0) // 11 pieces still missing
	if state(t, game, player.ID, 4889).Data1 != 0 {
		t.Fatal("completed with 11 pieces missing")
	}
	// hint: allowed once its cooldown is over, then waits cd
	other := row.Drop[1]
	pzOp(t, game, client, 4889, 3, other)
	if got := puzzleListsOf(state(t, game, player.ID, 4889)).Hinted; !slices.Equal(got, []uint32{other}) {
		t.Fatalf("hinted %v", got)
	}
	pzOp(t, game, client, 4889, 3, row.Drop[2]) // cd = 0 for this puzzle: allowed at once
	if got := puzzleListsOf(state(t, game, player.ID, 4889)).Hinted; len(got) != 2 {
		t.Fatalf("hinted %v", got)
	}
}
