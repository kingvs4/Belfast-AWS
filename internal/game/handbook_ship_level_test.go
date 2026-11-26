package game

import (
	"context"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// Temporary synthetic saves only. Eligibility is checked without claiming rewards.
func TestHandbookShipLevelEligibilityBoundaries(t *testing.T) {
	for _, level := range []uint32{9, 10, 100} {
		t.Run(stringLevel(level), func(t *testing.T) {
			game, player, now := newServerFixture(t)
			ctx := context.Background()
			ship, err := game.DB.CreateShip(ctx, db.CreateShipParams{
				CommanderID: player.ID, TemplateID: 101171, Level: level,
				Energy: 150, Intimacy: 5000, MaxLevel: 100, CreatedAt: now.Unix(),
			})
			if err != nil {
				t.Fatal(err)
			}
			config := taskConfigs[22012]
			if config.SubType != TaskSubShipLevel || config.TargetNum != 1 {
				t.Fatal("Unexpected handbook task definition")
			}
			added, err := acceptTasks(ctx, game.DB.Queries, player.ID, []uint32{22012}, uint32(now.Unix()))
			if err != nil || added == nil || len(added.Info) != 1 {
				t.Fatalf("Accept failed: %v %v", added, err)
			}
			_, eligible, err := game.taskClaim(ctx, player.ID, 22012)
			if err != nil {
				t.Fatal(err)
			}
			task := fixtureTask(t, game, player.ID, 22012)
			want := uint32(0)
			if level >= 10 {
				want = 1
			}
			if eligible != (level >= 10) || task.Progress != want || task.SubmitTime != 0 {
				t.Fatalf("level=%d eligible=%v task=%+v want=%d", level, eligible, task, want)
			}
			resources, err := game.DB.ListResources(ctx, player.ID)
			if err != nil || len(resources) != 0 {
				t.Fatalf("Eligibility check changed resources: %v %v", resources, err)
			}
			t.Logf("ship=%d level=%d condition_satisfied=%v task_progress=%d eligible=%v rewards_claimed=false",
				ship.ID, level, level >= 10, task.Progress, eligible)
		})
	}
}

func addManualFixtureShip(t *testing.T, game *Game, commander, level uint32) db.Ship {
	t.Helper()
	ship, err := game.DB.CreateShip(context.Background(), db.CreateShipParams{
		CommanderID: commander, TemplateID: 101171, Level: level, Energy: 150,
		Intimacy: 5000, MaxLevel: 100, CreatedAt: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	return ship
}

func TestHandbookShipLevelAllConfiguredThresholds(t *testing.T) {
	game, player, now := newServerFixture(t)
	ctx := context.Background()
	levels := []uint32{10, 40, 40, 60, 70, 80}
	for _, level := range levels {
		addManualFixtureShip(t, game, player.ID, level)
	}
	var count int
	wanted := map[uint32]uint32{22012: 1, 22034: 1, 22043: 3, 22054: 3,
		22073: 3, 22081: 2, 22092: 1, 23029: 1}
	for id, config := range taskConfigs {
		if !manualShipLevelTask(config) {
			continue
		}
		count++
		if _, err := acceptTasks(ctx, game.DB.Queries, player.ID, []uint32{id}, uint32(now.Unix())); err != nil {
			t.Fatal(err)
		}
		want, reviewed := wanted[id]
		if !reviewed || fixtureTask(t, game, player.ID, id).Progress != want {
			t.Fatalf("task %d: unexpected threshold count, want=%d", id, want)
		}
	}
	if count != 8 {
		t.Fatalf("reviewed manual task count=%d, want 8", count)
	}
	if update, err := syncManualShipLevelTasks(ctx, game.DB.Queries, player.ID); err != nil || update != nil {
		t.Fatalf("sync not idempotent: %v %v", update, err)
	}
}

func TestHandbookShipLevelSyncDoesNotSeedFutureTasks(t *testing.T) {
	game, player, _ := newServerFixture(t)
	addManualFixtureShip(t, game, player.ID, 100)
	ctx := context.Background()
	update, err := syncManualShipLevelTasks(ctx, game.DB.Queries, player.ID)
	if err != nil || update != nil {
		t.Fatalf("empty manual sync: %v %v", update, err)
	}
	tasks, err := game.DB.ListTasks(ctx, player.ID)
	if err != nil || len(tasks) != 0 {
		t.Fatalf("unaccepted tasks seeded: %v %v", tasks, err)
	}
}

func TestHandbookShipLevelSyncPreservesClaimsAndUpdatesAfterDockChange(t *testing.T) {
	game, player, now := newServerFixture(t)
	ctx := context.Background()
	if _, err := acceptTasks(ctx, game.DB.Queries, player.ID, []uint32{22012, 22034}, uint32(now.Unix())); err != nil {
		t.Fatal(err)
	}
	if _, err := game.DB.SubmitTask(ctx, db.SubmitTaskParams{CommanderID: player.ID, TaskID: 22034, SubmitTime: 456}); err != nil {
		t.Fatal(err)
	}
	claimed := fixtureTask(t, game, player.ID, 22034)
	addManualFixtureShip(t, game, player.ID, 100)
	update, err := syncManualShipLevelTasks(ctx, game.DB.Queries, player.ID)
	if err != nil || update == nil || len(update.Info) != 1 || update.Info[0].GetId() != 22012 || update.Info[0].GetProgress() != 1 {
		t.Fatalf("manual update: %v %v", update, err)
	}
	if fixtureTask(t, game, player.ID, 22034) != claimed {
		t.Fatal("already claimed manual task changed")
	}
	if fixtureTask(t, game, player.ID, 22012).AcceptTime != uint32(now.Unix()) {
		t.Fatal("accept timestamp changed")
	}
}

func TestHandbookShipLevelEligibilityIgnoresStaleCounterAndOtherOwners(t *testing.T) {
	game, player, now := newServerFixture(t)
	ctx := context.Background()
	other, err := game.DB.CreateCommander(ctx, db.CreateCommanderParams{AccountID: 54321, Name: "Other", StarterShip: 101171, RegisteredAt: now.Unix()})
	if err != nil {
		t.Fatal(err)
	}
	addManualFixtureShip(t, game, other.ID, 100)
	if _, err := acceptTasks(ctx, game.DB.Queries, player.ID, []uint32{22012}, uint32(now.Unix())); err != nil {
		t.Fatal(err)
	}
	if err := game.DB.SetTaskProgress(ctx, db.SetTaskProgressParams{CommanderID: player.ID, TaskID: 22012, Progress: 1}); err != nil {
		t.Fatal(err)
	}
	if _, eligible, err := game.taskClaim(ctx, player.ID, 22012); err != nil || eligible {
		t.Fatalf("other owner's ship or stale count accepted: %v %v", eligible, err)
	}
	update, err := syncManualShipLevelTasks(ctx, game.DB.Queries, player.ID)
	if err != nil || update == nil || fixtureTask(t, game, player.ID, 22012).Progress != 0 {
		t.Fatalf("stale progress not cleared: %v %v", update, err)
	}
}

func TestHandbookShipLevelTransactionRechecksRemovedShip(t *testing.T) {
	game, player, now := newServerFixture(t)
	ctx := context.Background()
	ship := addManualFixtureShip(t, game, player.ID, 10)
	if _, err := acceptTasks(ctx, game.DB.Queries, player.ID, []uint32{22012}, uint32(now.Unix())); err != nil {
		t.Fatal(err)
	}
	claim, eligible, err := game.taskClaim(ctx, player.ID, 22012)
	if err != nil || !eligible {
		t.Fatalf("initial eligibility: %v %v", eligible, err)
	}
	if err := game.DB.DeleteShip(ctx, db.DeleteShipParams{ID: ship.ID, CommanderID: player.ID}); err != nil {
		t.Fatal(err)
	}
	awards, err := game.claimTasks(ctx, &connection.Client{CommanderID: player.ID}, []taskClaimed{claim}, nil)
	if !refused(err) || len(awards) != 0 || fixtureTask(t, game, player.ID, 22012).SubmitTime != 0 {
		t.Fatalf("stale eligible task accepted: %v %v", awards, err)
	}
}

func TestHandbookShipLevelCommitPushesUpdatedCount(t *testing.T) {
	game, player, now := newServerFixture(t)
	ctx := context.Background()
	if _, err := acceptTasks(ctx, game.DB.Queries, player.ID, []uint32{22012}, uint32(now.Unix())); err != nil {
		t.Fatal(err)
	}
	addManualFixtureShip(t, game, player.ID, 10)
	tx, _, err := game.commit(ctx, player.ID, func(tx *Tx) error { return nil })
	if err != nil || fixtureTask(t, game, player.ID, 22012).Progress != 1 {
		t.Fatalf("post-action manual sync: %v", err)
	}
	found := false
	for _, push := range tx.pushes {
		if update, ok := push.(*protobuf.SC_20002); ok {
			for _, entry := range update.Info {
				found = found || entry.GetId() == 22012 && entry.GetProgress() == 1
			}
		}
	}
	if !found {
		t.Fatal("manual progress push missing")
	}
}

func stringLevel(level uint32) string {
	switch level {
	case 9:
		return "below-threshold-9"
	case 10:
		return "at-threshold-10"
	default:
		return "above-threshold-100"
	}
}
