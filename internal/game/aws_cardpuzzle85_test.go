package game

import (
	"slices"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
)

// 补丁 85 (2026-12-11): ACTIVITY_TYPE_CARD_PUZZLE (102), activity 4887. An S
// score sends cmd 1 arg1 = the stage; the won stages come back as data2_list.
// cmd 2 (the tier award, 900262 without a source) stays refused.

const cpActivity = uint32(4887)

func TestCardPuzzleIsServed(t *testing.T) {
	fullManualFixture(t)
	stages := cardPuzzleStages(activityConfigs[cpActivity])
	if !slices.Equal(stages, []uint32{100, 103, 104, 105, 106}) {
		t.Fatalf("stages %v", stages)
	}
	if cardPuzzleStages(activityConfigs[pcActivity]) != nil {
		t.Fatal("another type read as a card puzzle")
	}
}

func TestCardPuzzleRecordsWonStages(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	config := activityConfigs[cpActivity]
	// closed: the operation is not stored
	if err := game.handleActivityOperation(client, ops(cpActivity, 1, 100, 0)); err != nil {
		t.Fatal(err)
	}
	openForTest(t, cpActivity)
	if info := activityPTInfo(t, game, player, cpActivity); len(info.GetData2List()) != 0 {
		t.Fatalf("stored while closed: %v", info.GetData2List())
	}
	apply := func(cmd, arg1 uint32) error {
		t.Helper()
		err := game.cardPuzzleApply(client, config, ops(cpActivity, cmd, arg1, 0))
		if err != nil && !refused(err) {
			t.Fatal(err)
		}
		return err
	}
	if err := apply(1, 103); err != nil {
		t.Fatalf("stage 103: %v", err)
	}
	if err := apply(1, 103); err != nil { // won again: answered 0, nothing new
		t.Fatalf("stage 103 again: %v", err)
	}
	if err := apply(1, 101); !refused(err) {
		t.Fatalf("unknown stage 101: %v", err)
	}
	if err := apply(2, 5); !refused(err) {
		t.Fatalf("cmd 2 (no award source): %v", err)
	}
	if err := apply(3, 100); !refused(err) {
		t.Fatalf("cmd 3: %v", err)
	}
	if err := apply(1, 100); err != nil {
		t.Fatalf("stage 100: %v", err)
	}
	// through the dispatch too
	if err := game.handleActivityOperation(client, ops(cpActivity, 1, 106, 0)); err != nil {
		t.Fatal(err)
	}
	info := activityPTInfo(t, game, player, cpActivity)
	if !slices.Equal(info.GetData2List(), []uint32{103, 100, 106}) || info.StrData1 != nil || len(info.GetData1List()) != 0 {
		t.Fatalf("data2 %v data1 %v str %v", info.GetData2List(), info.GetData1List(), info.StrData1)
	}
}
