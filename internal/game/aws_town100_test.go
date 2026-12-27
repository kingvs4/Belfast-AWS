package game

import (
	"context"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 100 (2026-12-12): the story count CanUpgradeTown asks for. 5523's
// config_client.storyActID is 5535, whose config_client.story lists
// HUANGYEJIARIKAITUOJI7..12; activity_town_level 3 / 5 / 7 need 2 / 4 / 6.

const townStoryAct100 = uint32(5535)

func TestTownStoriesSeen(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	ctx := context.Background()
	open := openForTest(t, townActivity97)
	data, err := loadMemories()
	if err != nil {
		t.Fatalf("story index: %v", err)
	}
	if _, ok := activitySnapshot().configs[townStoryAct100]; !ok {
		t.Fatal("5535 not in the snapshot")
	}
	storyID := func(name string) uint32 {
		t.Helper()
		id, ok := data.stories[name]
		if !ok {
			t.Fatalf("%s not in the story index", name)
		}
		return id
	}
	play := func(name string) {
		t.Helper()
		if err := game.DB.AddStory(ctx, db.AddStoryParams{CommanderID: player.ID, StoryID: storyID(name)}); err != nil {
			t.Fatal(err)
		}
	}
	seen := func(config activityConfig) (uint32, error) {
		t.Helper()
		var n uint32
		err := game.tx(ctx, client, func(tx *Tx) error {
			var err error
			n, err = tx.townStoriesSeen(config)
			return err
		})
		return n, err
	}

	if n, err := seen(open); err != nil || n != 0 {
		t.Fatalf("none played: %d %v", n, err)
	}
	// 5523's own config_client.story (HUANGYEJIARIKAITUOJI6) isn't 5535's
	play("HUANGYEJIARIKAITUOJI6")
	if n, err := seen(open); err != nil || n != 0 {
		t.Fatalf("5523's own story counted: %d %v", n, err)
	}
	play("HUANGYEJIARIKAITUOJI7")
	play("HUANGYEJIARIKAITUOJI12")
	if n, err := seen(open); err != nil || n != 2 {
		t.Fatalf("two played: %d %v", n, err)
	}

	// no storyActID: unreadable, refused
	bare := open
	bare.ConfigClient = []byte(`{}`)
	if _, err := seen(bare); err != errNoTownStories {
		t.Fatalf("no storyActID: %v", err)
	}
	// a storyActID that isn't an activity
	bare.ConfigClient = []byte(`{"storyActID":999999}`)
	if _, err := seen(bare); err != errNoTownStories {
		t.Fatalf("unknown storyActID: %v", err)
	}
}

func TestTownStoryGate(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	ctx := context.Background()
	open := openForTest(t, townActivity97)
	llTaskActivity(t, townTasks97)
	data, err := loadMemories()
	if err != nil {
		t.Fatalf("story index: %v", err)
	}
	if townLevels[1].Story != 0 || townLevels[2].Story != 0 || townLevels[3].Story != 2 || townLevels[5].Story != 4 || townLevels[7].Story != 6 {
		t.Fatalf("story counts %d %d %d %d %d", townLevels[1].Story, townLevels[2].Story, townLevels[3].Story, townLevels[5].Story, townLevels[7].Story)
	}
	now := uint32(time.Now().Unix())

	upgrade := func() error {
		t.Helper()
		reply := &protobuf.SC_11203{}
		err := game.tx(ctx, client, func(tx *Tx) error { return tx.townApply(open, ops(townActivity97, 1, 0, 0), now, reply) })
		if err != nil && !refused(err) {
			t.Fatal(err)
		}
		return err
	}
	give := func(item, n uint32) {
		t.Helper()
		if err := game.tx(ctx, client, func(tx *Tx) error {
			return tx.grantDrops([]*protobuf.DROPINFO{dropInfo(dropTypeVItem, item, n)})
		}); err != nil {
			t.Fatal(err)
		}
	}
	level := func() uint32 {
		t.Helper()
		st, err := loadTown(ctx, game.DB.Queries, player.ID, open, now)
		if err != nil {
			t.Fatal(err)
		}
		return st.level()
	}
	play := func(name string) {
		t.Helper()
		id, ok := data.stories[name]
		if !ok {
			t.Fatalf("%s not in the story index", name)
		}
		if err := game.DB.AddStory(ctx, db.AddStoryParams{CommanderID: player.ID, StoryID: id}); err != nil {
			t.Fatal(err)
		}
	}

	// exp isn't spent: 100 covers LV.1, 2 and 3
	give(65010, 100)
	// LV.1 -> LV.2 and LV.2 -> LV.3 need no story
	give(65011, 50) // 50000
	if err := upgrade(); err != nil || level() != 2 {
		t.Fatalf("LV.2: %v level %d", err, level())
	}
	give(65011, 200) // 200000
	if err := upgrade(); err != nil || level() != 3 {
		t.Fatalf("LV.3: %v level %d", err, level())
	}
	// LV.3 -> LV.4: gold and exp enough, 2 stories asked
	give(65011, 500) // 500000
	if err := upgrade(); !refused(err) || level() != 3 {
		t.Fatalf("LV.4 with no story: %v level %d", err, level())
	}
	play("HUANGYEJIARIKAITUOJI6") // 5523's own, not 5535's
	play("HUANGYEJIARIKAITUOJI8")
	if err := upgrade(); !refused(err) || level() != 3 {
		t.Fatalf("LV.4 with one story: %v level %d", err, level())
	}
	play("HUANGYEJIARIKAITUOJI9")
	if err := upgrade(); err != nil || level() != 4 {
		t.Fatalf("LV.4 with two stories: %v level %d", err, level())
	}
}
