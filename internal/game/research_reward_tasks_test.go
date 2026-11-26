package game

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/ggmolly/belfast/internal/db"
)

func TestResearchRewardStateLevelBoundaries(t *testing.T) {
	for _, level := range []uint32{99, 100, 104, 105, 109, 110, 114, 115} {
		game, player, now := newServerFixture(t)
		addManualFixtureShip(t, game, player.ID, level)
		for series := uint32(0); series < 7; series++ {
			for _, offset := range []uint32{15, 16} {
				id := 51100 + series*20 + offset
				if _, err := acceptTasks(context.Background(), game.DB.Queries, player.ID, []uint32{id}, uint32(now.Unix())); err != nil {
					t.Fatal(err)
				}
				want := min(level, taskConfigs[id].TargetNum)
				if got := fixtureTask(t, game, player.ID, id); got.Progress != want || got.SubmitTime != 0 {
					t.Fatalf("level=%d task=%d got=%+v want=%d", level, id, got, want)
				}
			}
		}
	}
}

func TestResearchRewardStateOathAndShipRecovery(t *testing.T) {
	game, player, now := newServerFixture(t)
	ctx := context.Background()
	if _, err := acceptTasks(ctx, game.DB.Queries, player.ID, []uint32{51114, 51120, 51140}, uint32(now.Unix())); err != nil {
		t.Fatal(err)
	}
	ship, err := game.DB.CreateShip(ctx, db.CreateShipParams{CommanderID: player.ID, TemplateID: 299011, Level: 1, Energy: 150, MaxLevel: 125, CreatedAt: now.Unix()})
	if err != nil {
		t.Fatal(err)
	}
	if err := game.DB.ProposeShip(ctx, db.ProposeShipParams{CommanderID: player.ID, ID: ship.ID, Propose: 456}); err != nil {
		t.Fatal(err)
	}
	if _, err := syncResearchRewardStateTasks(ctx, game.DB.Queries, player.ID); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[uint32]uint32{51114: 1, 51120: 1, 51140: 0} {
		if task := fixtureTask(t, game, player.ID, id); task.Progress != want || task.SubmitTime != 0 || task.AcceptTime != uint32(now.Unix()) {
			t.Fatalf("state task=%+v want=%d", task, want)
		}
	}
	if msg, err := syncResearchRewardStateTasks(ctx, game.DB.Queries, player.ID); err != nil || msg != nil {
		t.Fatalf("sync not idempotent: %v %v", msg, err)
	}
	resources, err := game.DB.ListResources(ctx, player.ID)
	if err != nil || len(resources) != 0 {
		t.Fatalf("state recovery granted resources: %v %v", resources, err)
	}
}

func TestResearchRewardStateNoSeedingOrClaimedModification(t *testing.T) {
	game, player, now := newServerFixture(t)
	ctx := context.Background()
	addManualFixtureShip(t, game, player.ID, 115)
	if msg, err := syncResearchRewardStateTasks(ctx, game.DB.Queries, player.ID); err != nil || msg != nil {
		t.Fatalf("unaccepted state seeded: %v %v", msg, err)
	}
	if _, err := acceptTasks(ctx, game.DB.Queries, player.ID, []uint32{51115}, uint32(now.Unix())); err != nil {
		t.Fatal(err)
	}
	if _, err := game.DB.SubmitTask(ctx, db.SubmitTaskParams{CommanderID: player.ID, TaskID: 51115, SubmitTime: 456}); err != nil {
		t.Fatal(err)
	}
	before := fixtureTask(t, game, player.ID, 51115)
	if _, err := syncResearchRewardStateTasks(ctx, game.DB.Queries, player.ID); err != nil {
		t.Fatal(err)
	}
	if after := fixtureTask(t, game, player.ID, 51115); before != after {
		t.Fatal("claimed state task changed")
	}
}

func TestResearchRewardStateOtherOwnersIgnored(t *testing.T) {
	game, player, now := newServerFixture(t)
	ctx := context.Background()
	other, err := game.DB.CreateCommander(ctx, db.CreateCommanderParams{AccountID: 54321, Name: "Other", StarterShip: 101171, RegisteredAt: now.Unix()})
	if err != nil {
		t.Fatal(err)
	}
	addManualFixtureShip(t, game, other.ID, 115)
	if _, err := acceptTasks(ctx, game.DB.Queries, player.ID, []uint32{51115}, uint32(now.Unix())); err != nil {
		t.Fatal(err)
	}
	if fixtureTask(t, game, player.ID, 51115).Progress != 0 {
		t.Fatal("other commander's ship counted")
	}
}

func TestDailyAwardChineseProbabilityEqualsEnglish(t *testing.T) {
	for _, percent := range []string{"20", "80", "100"} {
		parse := func(text string) dailyAward {
			raw, _ := json.Marshal(text)
			award, ok := parseDailyAward([]json.RawMessage{json.RawMessage("2"), json.RawMessage("54103"), raw})
			if !ok {
				t.Fatalf("percentage refused: %s", text)
			}
			return award
		}
		if parse(percent+"%概率") != parse(percent+"%chance") {
			t.Fatal("CN/EN probability semantics differ")
		}
	}
	for _, text := range []string{"少量", "较少", "101%概率", "0%概率", "大概率"} {
		raw, _ := json.Marshal(text)
		if _, ok := parseDailyAward([]json.RawMessage{json.RawMessage("2"), json.RawMessage("59001"), raw}); ok {
			t.Fatalf("unsupported amount guessed: %s", text)
		}
	}
}
