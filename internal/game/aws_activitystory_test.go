package game

import (
	"context"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 32 (接手窗 2026-12-07): the story task 29207 of activity 51405 (BossRush
// Veritas Academy): "finish the story mode", 20 stories 8181-8200, reward
// equip skin 4492.

func readStory(t *testing.T, game *Game, client *connection.Client, id uint32) {
	t.Helper()
	if err := game.handleStoryRead(client, &protobuf.CS_11017{StoryId: proto.Uint32(id)}); err != nil {
		t.Fatal(err)
	}
}

func storyProgress(t *testing.T, game *Game, commander uint32) uint32 {
	t.Helper()
	p, ok := afProgress(afInit(t, game, commander, 51405), 29207)
	if !ok {
		t.Fatal("29207 is not in 51405's task list")
	}
	return p
}

func TestStoryTaskCountsEachNewStoryOfTheTaskOnce(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	if got := storyProgress(t, game, player.ID); got != 0 {
		t.Fatalf("a new commander has %d", got)
	}
	readStory(t, game, client, 8181)
	if got := storyProgress(t, game, player.ID); got != 1 {
		t.Fatalf("after one story: %d", got)
	}
	readStory(t, game, client, 8181) // sent again: not a new story
	readStory(t, game, client, 90000001)
	readStory(t, game, client, 1)
	if got := storyProgress(t, game, player.ID); got != 1 {
		t.Fatalf("a story read twice or one the task doesn't name counted: %d", got)
	}
	readStory(t, game, client, 8182)
	if got := storyProgress(t, game, player.ID); got != 2 {
		t.Fatalf("after two stories: %d", got)
	}
}

func TestStoryTaskOfAClosedActivityIsNotCounted(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	// 5406 is a stopped task activity whose task 20308 names story 6101
	if activityStoryCounts(6101, time.Now()) {
		t.Fatal("a closed activity's story counts")
	}
	readStory(t, game, client, 6101)
	rows, err := game.DB.Queries.ListActivityTasks(context.Background(), player.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ActID == 5406 {
			t.Fatalf("a closed activity got a row: %+v", row)
		}
	}
}

func TestStoryTaskClaimsAfterTheTwentyStoriesAndGivesTheGearSkin(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: player.ID}
	for id := uint32(8181); id <= 8199; id++ {
		readStory(t, game, client, id)
	}
	afSubmit(t, game, client, 51405, 29207) // 19 of 20: refused
	if info := afInit(t, game, player.ID, 51405); slices.Contains(info.GetFinishIds(), 29207) {
		t.Fatal("29207 claimed at 19 of 20")
	}
	readStory(t, game, client, 8200)
	if got := storyProgress(t, game, player.ID); got != 20 {
		t.Fatalf("progress %d, want 20", got)
	}
	afSubmit(t, game, client, 51405, 29207)
	if info := afInit(t, game, player.ID, 51405); !slices.Contains(info.GetFinishIds(), 29207) {
		t.Fatalf("29207 not claimed: %v", info.GetFinishIds())
	}
	skins, err := game.DB.Queries.ListEquipSkins(ctx, player.ID)
	if err != nil {
		t.Fatal(err)
	}
	var got uint32
	for _, skin := range skins {
		if skin.SkinID == 4492 {
			got = skin.Count
		}
	}
	if got != 1 {
		t.Fatalf("gear skin 4492 x%d, want 1", got)
	}
	if skin, ok := equipSkins[4492]; !ok || !slices.Equal(skin.EquipType, []uint32{10}) {
		t.Fatalf("equip_skin_template 4492 = %+v ok=%v, want equip type [10]", skin, ok)
	}
}

func TestStoryEducateStoriesStillCountWheneverSent(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	// the two educate stories keep their old path: no activity names them,
	// the event is recorded each time and the story list holds one row
	readStory(t, game, client, 2000000)
	readStory(t, game, client, 2000000)
	stories, err := game.DB.Queries.ListStories(context.Background(), player.ID)
	if err != nil {
		t.Fatal(err)
	}
	if n := slices.Index(stories, 2000000); n < 0 || slices.Index(stories[n+1:], 2000000) >= 0 {
		t.Fatalf("story list %v", stories)
	}
}
