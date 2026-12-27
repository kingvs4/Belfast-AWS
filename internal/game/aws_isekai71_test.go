package game

import (
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 71 (2026-12-10): the Otherworld's coins (player_resource 625) and
// adventure exp (626): the tasks pay their [2, icon] awards as the resource,
// a commission pays its task, every event counts for sub_type 418.

const (
	isekaiEvents = uint32(50375) // the rerun's map events (type 112)
	isekaiTasks  = uint32(50372) // the rerun's task page (type 89)
)

func TestTaskAwardsPayResourceIconsAsTheResource(t *testing.T) {
	fullManualFixture(t)
	if got := taskConfigs[25168].awards; !slices.EqualFunc(got, [][]uint32{{1, 625, 200}, {1, 626, 50}}, slices.Equal) {
		t.Fatalf("25168 (a commission's task): %v", got)
	}
	// the story task: the coins become the resource, the furniture and the gear stay
	if got := taskConfigs[25167].awards; !slices.EqualFunc(got, [][]uint32{{5, 273, 1}, {1, 625, 3000}, {3, 150280, 1}}, slices.Equal) {
		t.Fatalf("25167: %v", got)
	}
	// the icons: one resource, not a bag item; shared or bag ones are kept
	icons := resourceIcons(map[uint32]taskResourceRow{1: {59001}, 16: {59001}, 625: {65816}, 462: {68025}, 7: {0}},
		map[uint32]struct{}{68025: {}})
	if len(icons) != 1 || icons[65816] != 625 {
		t.Fatalf("icons %v, want only 65816 -> 625", icons)
	}
	got := resourceIconAwards([][]uint32{{2, 65816, 5}, {2, 59001, 7}, {2, 68025, 1}, {8, 65816, 3}, {2, 65816}}, icons)
	want := [][]uint32{{1, 625, 5}, {2, 59001, 7}, {2, 68025, 1}, {8, 65816, 3}, {2, 65816}}
	if !slices.EqualFunc(got, want, slices.Equal) {
		t.Fatalf("awards %v, want %v", got, want)
	}
	// every task row: no award left as an item that is the only icon of a resource
	for id, config := range taskConfigs {
		for _, award := range config.awards {
			if len(award) >= 3 && award[0] == dropTypeItem && (award[1] == 65816 || award[1] == 65817) {
				t.Fatalf("task %d still pays the item %d", id, award[1])
			}
		}
	}
}

func TestSingleEventCommissionPaysItsTaskAndEventsCountForTasks(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	openForTest(t, isekaiEvents)
	llTaskActivity(t, isekaiTasks)
	client := &connection.Client{CommanderID: player.ID}
	coins := func() uint32 { return resourceAmount(t, game, player.ID, singleEventCoin) }
	exp := func() uint32 { return resourceAmount(t, game, player.ID, singleEventExp) }
	op := func(cmd, event uint32) {
		t.Helper()
		if err := game.handleActivityOperation(client, ops(isekaiEvents, cmd, event, 0)); err != nil {
			t.Fatal(err)
		}
	}
	// the day's three commissions: each pays its task, 200 coins and 50 exp
	op(2, 0)
	daily := activityPTInfo(t, game, player, isekaiEvents).GetData2List()
	if len(daily) != singleEventDaily {
		t.Fatalf("commissions %v", daily)
	}
	for i, event := range daily {
		if got := singleEventReward(singleEvents[event]); len(got) != 2 {
			t.Fatalf("commission %d pays %v", event, got)
		}
		op(1, event)
		if coins() != uint32(i+1)*200 || exp() != uint32(i+1)*50 {
			t.Fatalf("after %d commissions: coins %d exp %d", i+1, coins(), exp())
		}
	}
	// 25164 "完成9次每日随机委托" counts them
	if progress, ok := llTaskProgress(t, game, player.ID, isekaiTasks, 25164); !ok || progress != 3 {
		t.Fatalf("25164: progress %d listed %v, want 3", progress, ok)
	}
	// the main chain: no coins of its own; 1025 done counts 25167 ("完成「剧情模式」")
	before := coins()
	var main []uint32
	for _, id := range singleEventsOf(activityConfigs[isekaiEvents]) {
		if singleEvents[id].Type == 1 {
			main = append(main, id)
		}
	}
	for done := map[uint32]bool{}; len(done) < len(main); {
		progressed := false
		for _, id := range main {
			if pre := singleEvents[id].PreEvent; !done[id] && (pre == 0 || done[pre]) {
				op(1, id)
				done[id], progressed = true, true
			}
		}
		if !progressed {
			t.Fatal("the main chain cannot be finished")
		}
	}
	if coins() != before {
		t.Fatalf("the main events paid %d coins", coins()-before)
	}
	if progress, ok := llTaskProgress(t, game, player.ID, isekaiTasks, 25167); !ok || progress != 1 {
		t.Fatalf("25167: progress %d listed %v, want 1", progress, ok)
	}
	// claimed: the 3000 coins arrive as the resource the lottery spends
	if err := game.handleSubmitActivityTasks(client, &protobuf.CS_20205{ActId: proto.Uint32(isekaiTasks), TaskIds: []uint32{25167}}); err != nil {
		t.Fatal(err)
	}
	if coins() != before+3000 {
		t.Fatalf("after claiming 25167: %d coins, want %d", coins(), before+3000)
	}
}
