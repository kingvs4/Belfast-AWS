package game

import (
	"context"
	"slices"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
)

// 补丁 80: a roll's success goes straight to the act's good end, but the
// client still lists the skipped bad end as explorable (every story up to
// data1 not played yet, CastleMainScene) and PlayStory sends cmd 2 for it;
// CastleActivityCommand then sets data1 = number[1]. Each act's 5054 task
// (19368-19375, sub 1005, the act's 3 stories) needs the bad end too.

const castleTaskAct = 5054

func castle80(t *testing.T) (*Game, *connection.Client, func(cmd, arg uint32) ([]uint32, error), func(rolls ...uint32)) {
	t.Helper()
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	config := activityConfigs[castleAct]
	var rolls []uint32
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
	return game, client, run, func(r ...uint32) { rolls = append(rolls, r...) }
}

func TestCastleReplaysASkippedBadEnd(t *testing.T) {
	game, client, run, roll := castle80(t)
	must := func(want []uint32, cmd, arg uint32) {
		t.Helper()
		if got, err := run(cmd, arg); err != nil || !slices.Equal(got, want) {
			t.Fatalf("cmd %d arg %d: %v err=%v, want %v", cmd, arg, got, err, want)
		}
	}
	deny := func(cmd, arg uint32) {
		t.Helper()
		if got, err := run(cmd, arg); !refused(err) {
			t.Fatalf("cmd %d arg %d went through: %v err=%v", cmd, arg, got, err)
		}
	}
	must(nil, 3, 4561)
	deny(2, 4565) // the bad end is after the main story to explore: not yet
	must([]uint32{4564}, 2, 4564)
	roll(10)
	must([]uint32{10, 4566}, 1, 0) // a success: the good end, the bad end skipped
	must([]uint32{4566}, 2, 4565)  // the skipped bad end, played after: data1 stays
	state, _ := activityState(context.Background(), game.DB.Queries, client.CommanderID, activityConfigs[castleAct])
	if state.Data1 != 4566 {
		t.Fatalf("data1 %d after the bad end was played, want the good end 4566", state.Data1)
	}
	deny(2, 4567)      // the next act is still ahead
	deny(2, 999999999) // not a castle story
	must([]uint32{4567}, 2, 4566)
	must([]uint32{4567}, 2, 4564) // an earlier story again changes nothing
}

// openTaskActivityForTest is openForTest for a task activity: the task
// lists read taskActivities, a copy of the rows, not activityConfigs.
func openTaskActivityForTest(t *testing.T, id uint32) {
	t.Helper()
	open := openForTest(t, id)
	original := taskActivities
	t.Cleanup(func() { taskActivities = original })
	next := slices.Clone(original)
	found := false
	for i := range next {
		if next[i].ID == id {
			next[i], found = open, true
		}
	}
	if !found {
		t.Fatalf("%d is not a task activity", id)
	}
	taskActivities = next
}

func TestCastleActTaskNeedsTheSkippedBadEnd(t *testing.T) {
	game, client, run, roll := castle80(t)
	openTaskActivityForTest(t, castleTaskAct)
	progress := func() uint32 {
		t.Helper()
		info := afInit(t, game, client.CommanderID, castleTaskAct)
		p, ok := afProgress(info, 19368)
		if !ok {
			t.Fatal("19368 is not in 5054's task list")
		}
		return p
	}
	play := func(story uint32) {
		t.Helper()
		if _, err := run(2, story); err != nil {
			t.Fatalf("cmd 2 %d: %v", story, err)
		}
		readStory(t, game, client, story)
	}
	if _, err := run(3, 4561); err != nil {
		t.Fatal(err)
	}
	play(4564)
	roll(10)
	if _, err := run(1, 0); err != nil {
		t.Fatal(err)
	}
	play(4566)
	if got := progress(); got != 2 {
		t.Fatalf("main story and good end: progress %d, want 2", got)
	}
	play(4565)
	if got := progress(); got != 3 {
		t.Fatalf("with the skipped bad end: progress %d, want 3 (the task done)", got)
	}
}
