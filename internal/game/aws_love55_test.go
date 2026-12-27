package game

import (
	"context"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 55 (2026-12-09): the Valentine's 2026 activities' task page 50401 and
// the medal level rewards, checked end to end.

const llTasks = 50401

// llTaskActivity runs a task activity (50401) for the test.
func llTaskActivity(t *testing.T, id uint32) {
	t.Helper()
	original := taskActivities
	open := openForTest(t, id)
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
	t.Cleanup(func() { taskActivities = original })
}

func llTaskProgress(t *testing.T, g *Game, commander, act, id uint32) (uint32, bool) {
	t.Helper()
	lists, err := g.activityTaskLists(context.Background(), g.DB.Queries, commander, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, activity := range lists {
		if activity.id != act {
			continue
		}
		for _, task := range activity.tasks {
			if task.taskID == id {
				return task.progress, true
			}
		}
	}
	return 0, false
}

// the page's three "login" tasks are listed, are already done by a commander
// above level 1 (sub_type 1011 is the commander level), and pay the sweet
// memories (the second item, no daily cap) into the invited medal
func TestLoveTaskPageIsClaimable(t *testing.T) {
	game, player, now := fullManualFixture(t)
	llOpen(t, llInvite, now)
	llTaskActivity(t, llTasks)
	client := &connection.Client{CommanderID: player.ID}
	ids := []uint32{90309, 90310, 90311}
	for _, id := range ids {
		config, ok := taskConfigs[id]
		if !ok || config.SubType != TaskSubLevel || config.TargetNum != 1 {
			t.Fatalf("task %d: %+v", id, config)
		}
		got, listed := llTaskProgress(t, game, player.ID, llTasks, id)
		if !listed {
			t.Fatalf("task %d is not on the page", id)
		}
		if got < config.TargetNum {
			t.Fatalf("task %d is at %d of %d: a commander of level %d can't claim it", id, got, config.TargetNum, player.Level)
		}
	}
	group := llGroup(0)
	if group == 0 {
		t.Fatal("no lover character with room for exp")
	}
	if _, _, err := game.commit(context.Background(), player.ID, func(tx *Tx) error {
		state, err := loveInviteState(tx.ctx, tx.Queries, player, activityConfigs[llInvite])
		if err != nil {
			return err
		}
		state.Data1 = group
		return tx.SaveActivity(tx.ctx, db.SaveActivityParams(state))
	}); err != nil {
		t.Fatal(err)
	}
	before, _ := llMedal(t, game, player.ID, group)
	req := &protobuf.CS_20205{ActId: proto.Uint32(llTasks), TaskIds: ids}
	if err := game.handleSubmitActivityTasks(client, req); err != nil {
		t.Fatal(err)
	}
	// 补丁 74: the three sign-in days pay the wiki's 500/800/1500, not
	// award_display's 100 each
	if after, _ := llMedal(t, game, player.ID, group); after != before+2800 {
		t.Fatalf("medal exp %d -> %d, want +2800 (500+800+1500)", before, after)
	}
}

// a "login" task with a target above 1 is a count, not a login: it stays where
// the events put it
func TestLoveTaskPageKeepsCounts(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	const page, task = 1111, 90305 // "登录游戏", 25
	config, ok := taskConfigs[task]
	if !ok || config.SubType != TaskSubLevel || config.TargetNum != 25 || !slices.Contains(activityConfigs[page].tasks, task) {
		t.Fatalf("task %d / page %d: %+v", task, page, config)
	}
	original := taskActivities
	open := openForTest(t, page)
	next := slices.Clone(original)
	for i := range next {
		if next[i].ID == page {
			next[i] = open
		}
	}
	taskActivities = next
	t.Cleanup(func() { taskActivities = original })
	got, listed := llTaskProgress(t, game, player.ID, page, task)
	if !listed || got != 0 {
		t.Fatalf("task %d at %d (listed %v), want 0", task, got, listed)
	}
}

// the medals' total level rewards (lover_reward) are claimed once each and
// only when the levels add up (handleLoveLetterLevelReward)
func TestLoveLevelRewardsNeedTheTotalLevel(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	group := llGroup(0)
	if group == 0 {
		t.Fatal("no lover character")
	}
	claim := func(ids ...uint32) *protobuf.SC_12403 {
		t.Helper()
		reply := &protobuf.SC_12403{}
		got := make(chan struct{})
		_ = got
		if err := game.handleLoveLetterLevelReward(client, &protobuf.CS_12402{IdList: ids}); err != nil {
			t.Fatal(err)
		}
		return reply
	}
	_ = claim
	items := func(id uint32) uint32 {
		rows, err := game.DB.ListItems(context.Background(), player.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.ItemID == id {
				return row.Count
			}
		}
		return 0
	}
	reward := loverRewards[101]
	if reward.TotalLevel != 5 || len(reward.ShowReward) != 1 {
		t.Fatalf("lover_reward 101: %+v", reward)
	}
	item, count := reward.ShowReward[0][1], reward.ShowReward[0][2]
	before := items(item)
	_ = claim(101) // total level 0: refused
	if items(item) != before {
		t.Fatal("a reward was paid with no level")
	}
	if _, _, err := game.commit(context.Background(), player.ID, func(tx *Tx) error {
		return tx.SetLoveLetterMedal(tx.ctx, db.SetLoveLetterMedalParams{CommanderID: player.ID, GroupID: group, Exp: 0, Level: 5})
	}); err != nil {
		t.Fatal(err)
	}
	_ = claim(101)
	if got := items(item); got != before+count {
		t.Fatalf("item %d: %d -> %d, want +%d", item, before, got, count)
	}
	_ = claim(101) // once
	if got := items(item); got != before+count {
		t.Fatalf("a second claim paid: %d", got)
	}
	_ = claim(102) // total 10: not yet
	if got := items(item); got != before+count && loverRewards[102].ShowReward[0][1] == item {
		t.Fatalf("102 paid at level 5: %d", got)
	}
}
