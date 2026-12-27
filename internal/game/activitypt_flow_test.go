package game

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

func activityPTFixture(t *testing.T) (*Game, db.Commander) {
	t.Helper()
	game, player := awardFixture(t)
	for _, load := range []func() error{loadPermanentData, loadActivityPTData, loadRerunData} {
		if err := load(); err != nil {
			t.Fatal(err)
		}
	}
	return game, player
}

func activityPTInfo(t *testing.T, game *Game, player db.Commander, id uint32) *protobuf.ACTIVITYINFO {
	t.Helper()
	list, err := game.activityList(context.Background(), player)
	if err != nil {
		t.Fatal(err)
	}
	for _, info := range list.GetActivityList() {
		if info.GetId() == id {
			return info
		}
	}
	t.Fatalf("SC_11200 contains no activity %d", id)
	return nil
}

func walletPT(t *testing.T, game *Game, commander, item uint32) uint32 {
	t.Helper()
	count, err := game.DB.GetVirtualItem(context.Background(), db.GetVirtualItemParams{CommanderID: commander, ItemID: item})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	return count
}

func TestActivityPTRealTasksAndCruiseClaim(t *testing.T) {
	game, player := activityPTFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: player.ID}
	// Start from an existing 7032 counter. Its first free level is reached
	// only after the actual week-one auto-submit adds its configured 60 PT.
	threshold := cruisePass[7032].Target[0]
	fixtureCounter(t, game, player.ID, TaskSubCruisePt, 0, threshold-60)
	for _, tc := range []struct {
		activity, task, item, amount uint32
		event                        TaskEvent
	}{
		{7032, 43701, 59599, 60, TaskEvent{SubType: TaskSubWinA, Count: 60}},
		{1000145, 10000515, 221017, 300, TaskEvent{SubType: TaskSubBuild, Count: 3}},
		{1000145, 10000535, 221018, 30, TaskEvent{SubType: TaskSubDefeatBoss, Target: 1990001, Count: 3}},
	} {
		if awards := taskConfigs[tc.task].awards; !slices.ContainsFunc(awards, func(d []uint32) bool {
			return slices.Equal(d, []uint32{8, tc.item, tc.amount})
		}) {
			t.Fatalf("task %d lacks its expected configured drop: %v", tc.task, awards)
		}
		if _, _, err := game.commit(ctx, player.ID, func(tx *Tx) error { tx.event(tc.event); return nil }); err != nil {
			t.Fatal(err)
		}
		if a, err := taskCounter(ctx, game.DB.Queries, player.ID, TaskSubCruisePt, 0); err != nil || a != threshold-60 && tc.task == 43701 {
			t.Fatalf("progress changed the cruise counter before submitting: %d %v", a, err)
		}
		if got := walletPT(t, game, player.ID, tc.item); got != 0 {
			t.Fatalf("wallet %d paid before submission: %d", tc.item, got)
		}
		req := &protobuf.CS_20205{ActId: proto.Uint32(tc.activity), TaskIds: []uint32{tc.task}}
		for range 2 {
			if err := game.handleSubmitActivityTasks(client, req); err != nil {
				t.Fatal(err)
			}
		}
	}
	if got := activityPTInfo(t, game, player, 7032).GetData1(); got != threshold {
		t.Fatalf("cruise relog PT %d, want %d", got, threshold)
	}
	if got := walletPT(t, game, player.ID, VirtualItemCruisePt); got != 0 {
		t.Fatalf("cruise PT appeared in the wallet: %d", got)
	}
	if err := game.handleActivityOperation(client, awardReq(7032, 4, 0)); err != nil {
		t.Fatal(err)
	}
	if got := activityPTInfo(t, game, player, 7032).GetData1List(); !slices.Equal(got, []uint32{threshold}) {
		t.Fatalf("cruise free claim after authentic task: %v", got)
	}
	if council := activityPTInfo(t, game, player, 1000141); council.GetData1() != 300 || council.GetData4() != 300 {
		t.Fatalf("council PT should be granted once: %v", council)
	}
	if ur := activityPTInfo(t, game, player, 1000157); ur.GetData1() != 30 || ur.GetData4() != 30 {
		t.Fatalf("UR exchange PT should be granted once: %v", ur)
	}
}

func TestActivityPTMark2SingleAllAndSpend(t *testing.T) {
	game, player := activityPTFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: player.ID}
	config := activityConfigs[1000141]
	claimPT := func(cmd, target uint32) ([]*protobuf.DROPINFO, error) {
		return claim(t, game, player.ID, func(tx *Tx) ([]*protobuf.DROPINFO, error) {
			return tx.activityPTClaim(config, awardReq(config.ID, cmd, target), time.Now())
		})
	}
	if _, err := claimPT(1, 100); !errors.Is(err, errRefused) {
		t.Fatalf("single below threshold: %v", err)
	}
	if err := game.DB.AddVirtualItem(ctx, db.AddVirtualItemParams{CommanderID: player.ID, ItemID: 221017, Amount: 500}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := game.commit(ctx, player.ID, func(tx *Tx) error {
		return tx.SpendVirtualCounter(221017, 480)
	}); err != nil {
		t.Fatal(err)
	}
	info := activityPTInfo(t, game, player, config.ID)
	if info.GetData1() != 500 || info.GetData4() != 20 {
		t.Fatalf("relog after spending the legacy wallet: %v", info)
	}
	for _, req := range [][2]uint32{{4, 700}, {4, 490}, {3, 100}} {
		if _, err := claimPT(req[0], req[1]); !errors.Is(err, errRefused) {
			t.Fatalf("unexpected request accepted: %v %v", req, err)
		}
	}
	if err := game.handleActivityOperation(client, awardReq(config.ID, 1, 100)); err != nil {
		t.Fatal(err)
	}
	if got := walletPT(t, game, player.ID, 220008); got != 1 {
		t.Fatalf("real 100 PT milestone reward: %d", got)
	}
	if _, err := claimPT(1, 100); !errors.Is(err, errRefused) {
		t.Fatalf("repeat single: %v", err)
	}
	drops, err := claimPT(4, 500)
	pt := eventPtConfigs[config.ConfigID]
	want := configDrops(pt.DropClient[1:3])
	if err != nil || !slices.Equal(dropsOf(drops), dropsOf(want)) {
		t.Fatalf("remaining real milestones: %v %v", dropsOf(drops), err)
	}
	if _, err := claimPT(4, 500); !errors.Is(err, errRefused) {
		t.Fatalf("repeat all: %v", err)
	}
	info = activityPTInfo(t, game, player, config.ID)
	if !slices.Equal(info.GetData1List(), []uint32{100, 300, 500}) || info.GetData1() != 500 || info.GetData4() != 20 {
		t.Fatalf("relog after claiming: %v", info)
	}
}

func TestActivityPTMark2ClaimRollsBackOnGrantFailure(t *testing.T) {
	game, player := activityPTFixture(t)
	ctx := context.Background()
	for item, amount := range map[uint32]uint32{221017: 300, 221018: ^uint32(0)} {
		if err := game.DB.AddVirtualItem(ctx, db.AddVirtualItemParams{CommanderID: player.ID, ItemID: item, Amount: amount}); err != nil {
			t.Fatal(err)
		}
	}
	config := activityConfigs[1000141]
	catalog := eventPtConfigs[config.ConfigID]
	t.Cleanup(func() { eventPtConfigs[config.ConfigID] = catalog })
	broken := catalog
	broken.DropClient = slices.Clone(broken.DropClient)
	broken.DropClient[1] = []uint32{dropTypeVItem, 221018, 1}
	eventPtConfigs[config.ConfigID] = broken
	_, err := claim(t, game, player.ID, func(tx *Tx) ([]*protobuf.DROPINFO, error) {
		return tx.activityPTClaim(config, awardReq(config.ID, 4, 300), time.Now())
	})
	if !errors.Is(err, errRefused) || walletPT(t, game, player.ID, 220008) != 0 ||
		len(activityPTInfo(t, game, player, config.ID).GetData1List()) != 0 {
		t.Fatalf("the claim or its first reward survived the failed grant: %v", err)
	}
}

func TestActivityPTCruiseWeekBonusAndSeasonIsolation(t *testing.T) {
	game, player := activityPTFixture(t)
	ctx := context.Background()
	now := time.Now()
	cfg := activityConfigs[7032]
	start := cruiseScheduleStart(cfg)
	if ids := activityTaskIDs(cfg, start.Add(time.Hour)); !slices.Contains(ids, uint32(43707)) || slices.Contains(ids, uint32(43708)) {
		t.Fatalf("first week's available cruise tasks: %v", ids)
	}
	if ids := activityTaskIDs(cfg, start.AddDate(0, 0, 7)); !slices.Contains(ids, uint32(43708)) {
		t.Fatalf("week two did not unlock: %v", ids)
	}
	bonus := taskConfigs[43707]
	if bonus.AutoCommit != 1 || bonus.TargetNum != 6 || !slices.Equal(dropsOf(configDrops(bonus.awards)), [][3]uint32{{8, 59599, 240}}) {
		t.Fatalf("unexpected cruise bonus config: %v", bonus)
	}
	if _, _, err := game.commit(ctx, player.ID, func(tx *Tx) error {
		var completed []activityTask
		for _, id := range bonus.target.ids {
			completed = append(completed, activityTask{taskID: id, progress: taskConfigs[id].TargetNum})
		}
		_, _, err := tx.finishActivityTasks(cfg.ID, completed)
		if err != nil {
			return err
		}
		for _, push := range tx.pushes {
			if update, ok := push.(*protobuf.SC_20202); ok && len(update.Info) == 1 {
				for _, task := range update.Info[0].Tasks {
					if task.GetId() == 43707 && task.GetProgress() == 6 {
						return nil
					}
				}
			}
		}
		t.Fatal("no immediate six-of-six bonus task progress")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	client := &connection.Client{CommanderID: player.ID}
	before := activityPTInfo(t, game, player, 7032).GetData1()
	if err := game.handleSubmitActivityTasks(client, &protobuf.CS_20205{ActId: proto.Uint32(7032), TaskIds: []uint32{43707}}); err != nil {
		t.Fatal(err)
	}
	if after := activityPTInfo(t, game, player, 7032).GetData1(); after != before+240 {
		t.Fatalf("bonus PT %d, want %d", after, before+240)
	}

	next := cfg
	next.ID++
	next.Time.Start = now.Add(-time.Hour)
	next.Time.End = now.Add(time.Hour)
	next.Time.Always = false
	original := taskActivities
	t.Cleanup(func() {
		taskActivities = original
		delete(activityConfigs, next.ID)
	})
	taskActivities = append(slices.Clone(original), next)
	activityConfigs[next.ID] = next
	if currentCruiseID(now) != next.ID || activityPTInfo(t, game, player, next.ID).GetData1() != 0 {
		t.Fatal("the next season inherited the balance from 7032")
	}
	if _, _, err := game.commit(ctx, player.ID, func(tx *Tx) error { return tx.addCruisePT(60) }); err != nil {
		t.Fatal(err)
	}
	if got := activityPTInfo(t, game, player, next.ID).GetData1(); got != 60 {
		t.Fatalf("next season PT %d, want 60", got)
	}
}

func TestActivityPTCumulativeTaskProgressSurvivesSpending(t *testing.T) {
	game, player := activityPTFixture(t)
	ctx := context.Background()
	if err := game.DB.AddVirtualItem(ctx, db.AddVirtualItemParams{CommanderID: player.ID, ItemID: 221017, Amount: 10000}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := game.commit(ctx, player.ID, func(tx *Tx) error { return tx.SpendVirtualCounter(221017, 9900) }); err != nil {
		t.Fatal(err)
	}
	task, ok, err := game.openActivityTask(ctx, player.ID, 1000158, 10000459, time.Now())
	if err != nil || !ok || task.progress != 10000 || task.finished {
		t.Fatalf("progress of council PT collection task: %+v, %v, %v", task, ok, err)
	}
	client := &connection.Client{CommanderID: player.ID}
	if err := game.handleSubmitActivityTasks(client, &protobuf.CS_20205{ActId: proto.Uint32(1000158), TaskIds: []uint32{10000459}}); err != nil {
		t.Fatal(err)
	}
	task, ok, err = game.openActivityTask(ctx, player.ID, 1000158, 10000459, time.Now())
	if err != nil || !ok || !task.finished {
		t.Fatalf("collection task remained unfinished: %+v, %v, %v", task, ok, err)
	}
}
