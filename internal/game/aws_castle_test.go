package game

import (
	"context"
	"slices"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 46 (2026-12-08): the castle dice board, activitycastle.go.

const castleAct = 5055

func TestCastleStoriesLayout(t *testing.T) {
	fullManualFixture(t)
	first, stories, ok := castleStories(activityConfigs[castleAct])
	if !ok || first != 4561 || len(stories) != 24 {
		t.Fatalf("first %d, %d stories ok=%v", first, len(stories), ok)
	}
	// the client lists main, [2][2] (the bad end), [2][1] (the good end)
	if !slices.Equal(stories[:6], []uint32{4564, 4565, 4566, 4567, 4568, 4569}) || stories[23] != 4587 {
		t.Fatalf("stories %v", stories)
	}
	if _, _, ok := castleStories(activityConfigs[1]); ok {
		t.Fatal("another activity has stories")
	}
}

func TestCastleFlow(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	config := activityConfigs[castleAct]
	rolls := []uint32{}
	was := castleRoll
	castleRoll = func() uint32 { r := rolls[0]; rolls = rolls[1:]; return r }
	t.Cleanup(func() { castleRoll = was })
	run := func(cmd, arg uint32) ([]uint32, error) {
		var numbers []uint32
		err := game.tx(context.Background(), client, func(tx *Tx) error {
			var err error
			numbers, err = tx.castleApply(config, ops(castleAct, cmd, arg, 0))
			return err
		})
		return numbers, err
	}
	dice := func() uint32 {
		n, _, err := castleDiceHeld(context.Background(), game.DB.Queries, player.ID, config)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	must := func(want []uint32, cmd, arg uint32) {
		t.Helper()
		got, err := run(cmd, arg)
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("cmd %d arg %d: %v err=%v, want %v", cmd, arg, got, err, want)
		}
	}
	deny := func(cmd, arg uint32) {
		t.Helper()
		if got, err := run(cmd, arg); !refused(err) {
			t.Fatalf("cmd %d arg %d went through: %v err=%v", cmd, arg, got, err)
		}
	}
	deny(1, 0) // not started
	deny(3, 4999)
	must(nil, 3, 4561)
	if dice() != 1 {
		t.Fatalf("%d dice after the first story, want the one it shows", dice())
	}
	deny(3, 4561) // once
	deny(2, 4566) // not the one to explore
	must([]uint32{4564}, 2, 4564)
	rolls = []uint32{10}
	must([]uint32{10, 4566}, 1, 0) // a success: the act's good end
	if dice() != 0 {
		t.Fatalf("a roll left %d dice", dice())
	}
	deny(1, 0)                    // none left, and the good end is not rolled from
	must(nil, 2, 0)               // the page's refresh
	must([]uint32{4567}, 2, 4566) // the good end leads to the next act
	if err := game.tx(context.Background(), client, func(tx *Tx) error {
		return tx.grantDrops([]*protobuf.DROPINFO{dropInfo(dropTypeVItem, castleDice, 5)})
	}); err != nil {
		t.Fatal(err)
	}
	rolls = []uint32{80, 90, 50}
	must([]uint32{80, 4568}, 1, 0) // a failure: the bad end
	must([]uint32{4568}, 2, 4568)  // played, rolled again
	must([]uint32{90, 4568}, 1, 0) // another failure
	must([]uint32{50, 4569}, 1, 0) // 50 is a success
	if dice() != 2 {
		t.Fatalf("%d dice, want 2", dice())
	}
	must([]uint32{4570}, 2, 4569)
	state, _ := activityState(context.Background(), game.DB.Queries, player.ID, config)
	if state.Data1 != 4570 {
		t.Fatalf("data1 %d", state.Data1)
	}
}

// the last act's good end leads nowhere
func TestCastleEnds(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	config := activityConfigs[castleAct]
	_, stories, _ := castleStories(config)
	last := stories[23]
	if err := game.tx(context.Background(), client, func(tx *Tx) error {
		return tx.SaveActivity(tx.ctx, db.SaveActivityParams{CommanderID: player.ID, ActivityID: castleAct, Data1: last})
	}); err != nil {
		t.Fatal(err)
	}
	var numbers []uint32
	err := game.tx(context.Background(), client, func(tx *Tx) error {
		var err error
		numbers, err = tx.castleApply(config, ops(castleAct, 2, last, 0))
		return err
	})
	if err != nil || !slices.Equal(numbers, []uint32{last}) {
		t.Fatalf("after the last good end: %v err=%v", numbers, err)
	}
}
