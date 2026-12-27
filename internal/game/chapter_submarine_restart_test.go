package game

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

func standingCampaignBattle(t *testing.T) (*Game, db.Commander, *connection.Client, *protobuf.CS_40001) {
	t.Helper()
	g, p, client, fleet := dutyFixture(t)
	session := dutySortie(t, g, p, client, fleet, 1, dutyPairs(1, fleetDutyKillAll, 2, fleetDutyIdle))
	if session == nil {
		t.Fatal("sortie refused")
	}
	group := session.group(1)
	cell := session.cell(group.GetPos().GetRow(), group.GetPos().GetColumn())
	enemy := session.template.enemies[0].id
	setCell(cell, attachEnemy, enemy, cellFlagActive)
	if err := session.save(context.Background(), g.DB.Queries, p.ID); err != nil {
		t.Fatal(err)
	}
	return g, p, client, &protobuf.CS_40001{
		System: proto.Uint32(systemScenario), Data: proto.Uint32(enemy), ShipIdList: fleet.MainTeam[0].GetShipList(),
	}
}

func beginStandingCampaignBattle(t *testing.T, g *Game, p db.Commander, client *connection.Client, req *protobuf.CS_40001) db.CampaignBattleBeginning {
	t.Helper()
	if err := g.handleBeginStage(client, req); err != nil {
		t.Fatal(err)
	}
	receipt, err := g.DB.CampaignBattleBeginning(context.Background(), p.ID)
	if err != nil || receipt.ExpeditionID != req.GetData() {
		t.Fatalf("first battle did not start: %+v, %v", receipt, err)
	}
	// Keep the receipt recent and make a replacement observable without waiting
	// for the wall clock to advance to the next second.
	receipt.StartedAt = time.Now().Add(-time.Minute).Unix()
	if err := g.DB.SaveCampaignBattleBeginning(context.Background(), p.ID, receipt); err != nil {
		t.Fatal(err)
	}
	return receipt
}

func TestCampaignBattleRestartOnEnemyCell(t *testing.T) {
	g, p, client, req := standingCampaignBattle(t)
	ctx := context.Background()
	previous := beginStandingCampaignBattle(t, g, p, client, req)
	before := lifecycleChapter(t, g, p.ID)

	// The pause-menu exit sends no CS_40003. Start again without a map action.
	if err := g.handleBeginStage(client, req); err != nil {
		t.Fatal(err)
	}
	current, err := g.DB.CampaignBattleBeginning(ctx, p.ID)
	if err != nil || current.StartedAt <= previous.StartedAt ||
		current.ChapterID != previous.ChapterID || current.ExpeditionID != previous.ExpeditionID ||
		!bytes.Equal(current.ShipIDs, previous.ShipIDs) {
		t.Fatalf("same-cell restart did not replace the receipt: previous %+v, current %+v, err %v", previous, current, err)
	}
	if !proto.Equal(before.info, lifecycleChapter(t, g, p.ID).info) {
		t.Fatal("same-cell restart changed the map or fleet duties")
	}

	if err := g.handleFinishStage(client, &protobuf.CS_40003{
		System: req.System, Data: req.Data, Score: proto.Uint32(scoreS),
		Statistics: []*protobuf.STATISTICSINFO{{ShipId: proto.Uint32(req.ShipIdList[0]), HpRest: proto.Uint32(fullHP), DamageCause: proto.Uint32(100)}},
	}); err != nil {
		t.Fatal(err)
	}
	after := lifecycleChapter(t, g, p.ID)
	pos := before.group(1).GetPos()
	if after.cell(pos.GetRow(), pos.GetColumn()).GetItemFlag() != cellFlagDisabled {
		t.Fatal("restarted battle did not settle")
	}
	if _, err := g.DB.CampaignBattleBeginning(ctx, p.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("settlement did not consume the replacement receipt: %v", err)
	}
}

func TestCampaignBattleRestartKeepsUnmatchedReceipt(t *testing.T) {
	for _, name := range []string{"different expedition", "different fleet", "empty ship list"} {
		t.Run(name, func(t *testing.T) {
			g, p, client, req := standingCampaignBattle(t)
			ctx := context.Background()
			previous := beginStandingCampaignBattle(t, g, p, client, req)
			switch name {
			case "different expedition":
				previous.ExpeditionID++
			case "different fleet":
				shipID := lifecycleChapter(t, g, p.ID).group(2).GetShipList()[0].GetId()
				var err error
				previous.ShipIDs, err = json.Marshal([]uint32{shipID})
				if err != nil {
					t.Fatal(err)
				}
			case "empty ship list":
				previous.ShipIDs = []byte("[]")
			}
			if err := g.DB.SaveCampaignBattleBeginning(ctx, p.ID, previous); err != nil {
				t.Fatal(err)
			}
			oil := dutyOil(t, g, p)
			if err := g.handleBeginStage(client, req); err != nil {
				t.Fatal(err)
			}
			current, err := g.DB.CampaignBattleBeginning(ctx, p.ID)
			if err != nil || current.StartedAt != previous.StartedAt ||
				current.ChapterID != previous.ChapterID || current.ExpeditionID != previous.ExpeditionID ||
				!bytes.Equal(current.ShipIDs, previous.ShipIDs) || dutyOil(t, g, p) != oil {
				t.Fatalf("refused start changed the receipt or oil: previous %+v, current %+v, err %v", previous, current, err)
			}
		})
	}
}

func TestCampaignBattleRestartRollsBackReceipt(t *testing.T) {
	g, p, client, req := standingCampaignBattle(t)
	ctx := context.Background()
	previous := beginStandingCampaignBattle(t, g, p, client, req)
	oil := dutyOil(t, g, p)
	manualSQL(t, g, "CREATE TRIGGER restart_fail BEFORE UPDATE OF energy ON ships BEGIN SELECT RAISE(ABORT, 'restart test ship update'); END")
	if err := g.handleBeginStage(client, req); err == nil || !strings.Contains(err.Error(), "restart test ship update") {
		t.Fatalf("expected ship update failure after receipt replacement, got %v", err)
	}
	current, err := g.DB.CampaignBattleBeginning(ctx, p.ID)
	if err != nil || current.StartedAt != previous.StartedAt ||
		current.ChapterID != previous.ChapterID || current.ExpeditionID != previous.ExpeditionID ||
		!bytes.Equal(current.ShipIDs, previous.ShipIDs) || dutyOil(t, g, p) != oil {
		t.Fatalf("failed start changed the receipt or oil: previous %+v, current %+v, err %v", previous, current, err)
	}
}
