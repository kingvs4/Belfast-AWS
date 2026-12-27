package game

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"github.com/ggmolly/belfast/internal/region"
	"google.golang.org/protobuf/proto"
)

func TestAGTwoFleetAlternationAndRetreat(t *testing.T) {
	g, player, client, first, second := twoFleetCampaignBattle(t)
	ctx := context.Background()
	turns := []struct {
		group, other uint32
		start        *protobuf.CS_40001
		score        uint32
	}{
		{2, 1, second, scoreC},
		{1, 2, first, scoreC},
		{2, 1, second, scoreC},
	}
	for _, turn := range turns {
		before := lifecycleChapter(t, g, player.ID)
		beginStandingCampaignBattle(t, g, player, client, turn.start)
		if err := g.handleFinishStage(client, twoFleetFinishRequest(turn.start, turn.score)); err != nil {
			t.Fatal(err)
		}
		after := lifecycleChapter(t, g, player.ID)
		if !proto.Equal(after.group(turn.other), before.group(turn.other)) ||
			after.group(turn.group).GetBullet()+1 != before.group(turn.group).GetBullet() {
			t.Fatalf("fleet %d settlement changed the wrong group", turn.group)
		}
	}
	lifecycleOp(t, g, client, opRetreat, 1, 0)
	if after := lifecycleChapter(t, g, player.ID); len(after.info.MainGroupList) != 1 || after.group(2) == nil {
		t.Fatal("partial retreat did not leave fleet 2 on the map")
	}
	beginStandingCampaignBattle(t, g, player, client, second)
	if err := g.handleFinishStage(client, twoFleetFinishRequest(second, scoreS)); err != nil {
		t.Fatal(err)
	}
	if _, err := g.DB.CampaignBattleBeginning(ctx, player.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("fleet 2 settlement after fleet 1 retreat: %v", err)
	}
	after := lifecycleChapter(t, g, player.ID)
	pos := after.group(2).GetPos()
	if isEnemyCell(after.cell(pos.GetRow(), pos.GetColumn())) {
		t.Fatal("fleet 2 did not clear its enemy")
	}
}

func TestAGLoopSurfaceOilCap(t *testing.T) {
	g, player, client, _, start := twoFleetCampaignBattle(t)
	ctx := context.Background()
	session := lifecycleChapter(t, g, player.ID)
	template := *session.template
	original := session.template
	chapterTemplates[template.id] = &template
	t.Cleanup(func() { chapterTemplates[template.id] = original })

	ships, err := shipsByID(ctx, g.DB.Queries, player.ID, start.GetShipIdList())
	if err != nil {
		t.Fatal(err)
	}
	startOil, endOil := battleStartOil(ships), battleEndOil(ships)
	capOil := max(startOil, 1)
	if startOil+endOil <= capOil {
		t.Fatalf("fixture total oil = %d, need a battle that exceeds cap %d", startOil+endOil, capOil)
	}
	limit := int64(capOil)
	template.oilLimits = []*int64{&limit, &limit}
	// Assert through the two actual handlers. The inactive fleet is present
	// and must not contribute to the oil charge.
	tx := newTx(ctx, g.DB.Queries, player.ID)
	oil, err := tx.resourceAmount(ResourceOil)
	if err != nil {
		t.Fatal(err)
	}
	beginStandingCampaignBattle(t, g, player, client, start)
	if err := g.handleFinishStage(client, twoFleetFinishRequest(start, scoreS)); err != nil {
		t.Fatal(err)
	}
	got, err := tx.resourceAmount(ResourceOil)
	if want := oil - capOil; err != nil || want != got {
		t.Fatalf("loop oil after settlement = %d, want %d", got, want)
	}
}

func TestAGTwoFleetQuitAndBeginAgain(t *testing.T) {
	g, player, client, _, start := twoFleetCampaignBattle(t)
	ctx := context.Background()
	beginStandingCampaignBattle(t, g, player, client, start)
	mapBeforeCancel := lifecycleChapter(t, g, player.ID)
	oil := dutyOil(t, g, player)
	shipKey := db.GetShipParams{CommanderID: player.ID, ID: start.GetShipIdList()[0]}
	ship, err := g.DB.GetShip(ctx, shipKey)
	if err != nil {
		t.Fatal(err)
	}
	quit := &protobuf.CS_40005{System: start.System}
	for range 2 {
		if err := g.handleQuitBattle(client, quit); err != nil {
			t.Fatal(err)
		}
	}
	if err := g.handleFinishStage(client, twoFleetFinishRequest(start, scoreS)); err != nil {
		t.Fatal(err)
	}
	if _, err := g.DB.CampaignBattleBeginning(ctx, player.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("battle receipt after quit: %v", err)
	}
	after, err := g.DB.GetShip(ctx, shipKey)
	if err != nil || after.Energy != ship.Energy || after.Exp != ship.Exp ||
		oil != dutyOil(t, g, player) || !proto.Equal(mapBeforeCancel.info, lifecycleChapter(t, g, player.ID).info) {
		t.Fatalf("quit or stale finish changed the sortie: %v", err)
	}
	beginStandingCampaignBattle(t, g, player, client, start)
	if err := g.handleFinishStage(client, twoFleetFinishRequest(start, scoreS)); err != nil {
		t.Fatal(err)
	}
	settled := lifecycleChapter(t, g, player.ID)
	if !proto.Equal(settled.group(1), mapBeforeCancel.group(1)) || settled.group(2).GetBullet()+1 != mapBeforeCancel.group(2).GetBullet() {
		t.Fatal("restarted battle did not settle for fleet 2 alone")
	}
}

func TestAGDailyQuickBattle(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: player.ID}
	const stageID, dailyID uint32 = 990001, 990002
	level := &dailyLevel{id: dailyID, limit: 2}
	stage := &dailyStage{id: stageID, level: level, awards: []dailyAward{
		{kind: dropTypeResource, id: ResourceGold, min: 3, max: 3},
	}}
	dailyLevels[dailyID], dailyStages[stageID] = level, stage
	t.Cleanup(func() {
		delete(dailyLevels, dailyID)
		delete(dailyStages, stageID)
	})
	tx := newTx(ctx, g.DB.Queries, player.ID)
	amount := func(resource uint32) uint32 {
		t.Helper()
		value, err := tx.resourceAmount(resource)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	check := func(system, count, wantCount, wantGold uint32) {
		t.Helper()
		if err := g.handleDailyQuickBattle(client,
			&protobuf.CS_40007{System: proto.Uint32(system), Id: proto.Uint32(stageID), Cnt: proto.Uint32(count)}); err != nil {
			t.Fatal(err)
		}
		counts, err := dailyCounts(ctx, g.DB.Queries, player.ID, time.Now())
		if err != nil || counts[dailyID] != wantCount || amount(ResourceGold) != wantGold || amount(ResourceOil) != 0 {
			t.Fatalf("quick battle state: count=%d gold=%d oil=%d err=%v",
				counts[dailyID], amount(ResourceGold), amount(ResourceOil), err)
		}
	}
	gold := amount(ResourceGold)
	check(systemRoutine, 1, 0, gold)
	if err := g.DB.AddDailyQuickStage(ctx, db.AddDailyQuickStageParams{CommanderID: player.ID, StageID: stageID}); err != nil {
		t.Fatal(err)
	}
	check(systemScenario, 1, 0, gold)
	check(systemRoutine, 0, 0, gold)
	check(systemRoutine, 3, 0, gold)
	check(systemRoutine, 2, 2, gold+6)
	check(systemRoutine, 1, 2, gold+6)

	// A legacy count outside the current limit must stay refused even
	// when adding the requested attempt cannot be represented.
	const legacyCount = ^uint32(0)
	if err := saveDailyAttempts(ctx, g.DB.Queries, player.ID, level, legacyCount, time.Now()); err != nil {
		t.Fatal(err)
	}
	check(systemRoutine, 1, legacyCount, gold+6)
}

func TestAGChapterDataLoadsEmptyLuaLists(t *testing.T) {
	previous := region.Current()
	t.Cleanup(func() {
		if err := region.Set(previous); err != nil {
			t.Error(err)
		}
	})
	if err := region.Set("CN"); err != nil {
		t.Fatal(err)
	}
	if err := loadChapterData(); err != nil {
		t.Fatal(err)
	}
	for _, id := range []uint32{2200201, 2200202, 2200203} {
		chapter := chapterTemplates[id]
		if chapter == nil || len(chapter.grids) == 0 || len(chapter.ambushRatios) != 0 || len(chapter.limitation) != 0 {
			t.Errorf("chapter %d did not load its map and empty config lists", id)
		}
	}
}
