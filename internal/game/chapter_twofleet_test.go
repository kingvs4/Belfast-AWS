package game

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

func twoFleetCampaignBattle(t *testing.T) (*Game, db.Commander, *connection.Client, *protobuf.CS_40001, *protobuf.CS_40001) {
	t.Helper()
	g, p, client, first := standingCampaignBattle(t)
	session := lifecycleChapter(t, g, p.ID)
	second := session.group(2)
	pos := second.GetPos()
	cell := session.cell(pos.GetRow(), pos.GetColumn())
	if cell == session.cell(session.group(1).GetPos().GetRow(), session.group(1).GetPos().GetColumn()) {
		t.Fatal("fleets must occupy distinct cells")
	}
	enemy := session.template.enemies[1].id
	setCell(cell, attachEnemy, enemy, cellFlagActive)
	if err := session.save(context.Background(), g.DB.Queries, p.ID); err != nil {
		t.Fatal(err)
	}
	return g, p, client, first, &protobuf.CS_40001{
		System: first.System, Data: proto.Uint32(enemy), ShipIdList: []uint32{second.GetShipList()[0].GetId()},
	}
}

func twoFleetFinishRequest(start *protobuf.CS_40001, score uint32) *protobuf.CS_40003 {
	return &protobuf.CS_40003{
		System: start.System, Data: start.Data, Score: proto.Uint32(score),
		Statistics: []*protobuf.STATISTICSINFO{{ShipId: proto.Uint32(start.ShipIdList[0]), HpRest: proto.Uint32(8500), DamageCause: proto.Uint32(100)}},
	}
}

func TestCampaignTwoFleetBeginSecond(t *testing.T) {
	g, p, client, _, second := twoFleetCampaignBattle(t)
	if err := g.handleBeginStage(client, second); err != nil {
		t.Fatal(err)
	}
	begun, err := g.DB.CampaignBattleBeginning(context.Background(), p.ID)
	var ids []uint32
	if err != nil || begun.ExpeditionID != second.GetData() ||
		json.Unmarshal(begun.ShipIDs, &ids) != nil || !slices.Equal(ids, second.ShipIdList) {
		t.Fatalf("second fleet did not start on its enemy cell: receipt %+v, err %v", begun, err)
	}
}

func TestCampaignTwoFleetFinishSecond(t *testing.T) {
	g, p, client, first, second := twoFleetCampaignBattle(t)
	ctx := context.Background()
	ids, err := json.Marshal(second.ShipIdList)
	if err != nil {
		t.Fatal(err)
	}
	// Seed an otherwise valid receipt so this reproduces the finish bug
	// independently of the begin bug.
	receipt := db.CampaignBattleBeginning{
		ChapterID: dutyChapter, ExpeditionID: second.GetData(), StartedAt: time.Now().Unix(), ShipIDs: ids,
	}
	if err := g.DB.SaveCampaignBattleBeginning(ctx, p.ID, receipt); err != nil {
		t.Fatal(err)
	}
	before := lifecycleChapter(t, g, p.ID)
	beforeShip, err := g.DB.GetShip(ctx, db.GetShipParams{CommanderID: p.ID, ID: second.ShipIdList[0]})
	if err != nil {
		t.Fatal(err)
	}
	goldBefore, err := newTx(ctx, g.DB.Queries, p.ID).resourceAmount(ResourceGold)
	if err != nil {
		t.Fatal(err)
	}
	finish := twoFleetFinishRequest(second, scoreS)
	mixed := proto.Clone(finish).(*protobuf.CS_40003)
	mixed.Statistics = append(mixed.Statistics, twoFleetFinishRequest(first, scoreS).Statistics[0])
	if err := g.handleFinishStage(client, mixed); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(before.info, lifecycleChapter(t, g, p.ID).info) {
		t.Fatal("mixed statistics changed the map")
	}
	if still, err := g.DB.CampaignBattleBeginning(ctx, p.ID); err != nil || !bytes.Equal(still.ShipIDs, ids) {
		t.Fatalf("mixed statistics consumed or changed the receipt: %+v, %v", still, err)
	}
	if gold, err := newTx(ctx, g.DB.Queries, p.ID).resourceAmount(ResourceGold); err != nil || gold != goldBefore {
		t.Fatalf("mixed statistics changed gold: %d, %v", gold, err)
	}
	if err := g.handleFinishStage(client, finish); err != nil {
		t.Fatal(err)
	}
	after := lifecycleChapter(t, g, p.ID)
	pos := after.group(2).GetPos()
	if !proto.Equal(before.group(1), after.group(1)) ||
		after.group(2).GetBullet()+1 != before.group(2).GetBullet() ||
		after.group(2).GetKillCount() != before.group(2).GetKillCount()+1 ||
		after.group(2).GetShipList()[0].GetHpRant() != 8500 ||
		after.cell(pos.GetRow(), pos.GetColumn()).GetItemFlag() != cellFlagDisabled {
		t.Fatal("second fleet did not settle on its enemy cell")
	}
	firstPos := after.group(1).GetPos()
	if !isEnemyCell(after.cell(firstPos.GetRow(), firstPos.GetColumn())) {
		t.Fatal("settlement disabled the first fleet's enemy")
	}
	for i, start := range []*protobuf.CS_40001{first, second} {
		ship, err := g.DB.GetShip(ctx, db.GetShipParams{CommanderID: p.ID, ID: start.ShipIdList[0]})
		if err != nil || (ship.Exp > 0) != (i == 1) {
			t.Fatalf("unexpected fleet %d ship EXP: %d, %v", i+1, ship.Exp, err)
		}
	}
	wantShip := beforeShip
	addShipExp(&wantShip, shipBattleExp(expeditionTemplates[second.GetData()], scenarioExpRate, scoreS, beforeShip, true, true))
	gotShip, err := g.DB.GetShip(ctx, db.GetShipParams{CommanderID: p.ID, ID: second.ShipIdList[0]})
	if err != nil || gotShip.Exp != wantShip.Exp || gotShip.Level != wantShip.Level {
		t.Fatalf("second fleet flagship EXP: got level %d exp %d, want level %d exp %d: %v", gotShip.Level, gotShip.Exp, wantShip.Level, wantShip.Exp, err)
	}
	if gold, err := newTx(ctx, g.DB.Queries, p.ID).resourceAmount(ResourceGold); err != nil || gold != goldBefore+scenarioGold {
		t.Fatalf("second fleet gold: got %d, want %d: %v", gold, goldBefore+scenarioGold, err)
	}
	if _, err := g.DB.CampaignBattleBeginning(ctx, p.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("settlement did not consume receipt: %v", err)
	}
}

func TestCampaignTwoFleetSwitchAfterSettlement(t *testing.T) {
	for _, tc := range []struct {
		name       string
		firstScore uint32
	}{{"first wins", scoreS}, {"first loses", scoreC}} {
		t.Run(tc.name, func(t *testing.T) {
			g, p, client, first, second := twoFleetCampaignBattle(t)
			ctx := context.Background()
			for i, start := range []*protobuf.CS_40001{first, second} {
				before := lifecycleChapter(t, g, p.ID)
				if err := g.handleBeginStage(client, start); err != nil {
					t.Fatal(err)
				}
				if _, err := g.DB.CampaignBattleBeginning(ctx, p.ID); err != nil {
					t.Fatalf("fleet %d did not begin: %v", i+1, err)
				}
				// A loss still settles and leaves the enemy below fleet 1 active.
				score := tc.firstScore
				if i == 1 {
					score = scoreS
				}
				if err := g.handleFinishStage(client, twoFleetFinishRequest(start, score)); err != nil {
					t.Fatal(err)
				}
				if _, err := g.DB.CampaignBattleBeginning(ctx, p.ID); !errors.Is(err, sql.ErrNoRows) {
					t.Fatalf("fleet %d did not settle: %v", i+1, err)
				}
				after := lifecycleChapter(t, g, p.ID)
				if after.group(uint32(i+1)).GetBullet()+1 != before.group(uint32(i+1)).GetBullet() ||
					!proto.Equal(before.group(uint32(2-i)), after.group(uint32(2-i))) {
					t.Fatalf("fleet %d did not settle independently", i+1)
				}
			}
		})
	}
}

func TestCampaignTwoFleetSameExpeditionRetry(t *testing.T) {
	g, p, client, first, second := twoFleetCampaignBattle(t)
	ctx := context.Background()
	before := lifecycleChapter(t, g, p.ID)
	pos := before.group(2).GetPos()
	setCell(before.cell(pos.GetRow(), pos.GetColumn()), attachEnemy, first.GetData(), cellFlagActive)
	second.Data = first.Data
	if err := before.save(ctx, g.DB.Queries, p.ID); err != nil {
		t.Fatal(err)
	}
	previous := beginStandingCampaignBattle(t, g, p, client, second)
	if err := g.handleBeginStage(client, second); err != nil {
		t.Fatal(err)
	}
	current, err := g.DB.CampaignBattleBeginning(ctx, p.ID)
	if err != nil || current.StartedAt <= previous.StartedAt || !bytes.Equal(current.ShipIDs, previous.ShipIDs) {
		t.Fatalf("second fleet retry failed: %+v, %v", current, err)
	}
	if err := g.handleFinishStage(client, twoFleetFinishRequest(second, scoreS)); err != nil {
		t.Fatal(err)
	}
	after := lifecycleChapter(t, g, p.ID)
	firstPos := after.group(1).GetPos()
	if !isEnemyCell(after.cell(firstPos.GetRow(), firstPos.GetColumn())) ||
		after.cell(pos.GetRow(), pos.GetColumn()).GetItemFlag() != cellFlagDisabled ||
		!proto.Equal(before.group(1), after.group(1)) {
		t.Fatal("same expedition ID caused settlement on the wrong fleet or cell")
	}
}

func TestCampaignTwoFleetRejectInvalidStart(t *testing.T) {
	g, p, client, first, second := twoFleetCampaignBattle(t)
	ctx := context.Background()
	oil := dutyOil(t, g, p)
	for _, tc := range []struct {
		name string
		ids  []uint32
	}{
		{"empty", nil},
		{"unmatched", []uint32{^uint32(0)}},
		{"cross-fleet", []uint32{first.ShipIdList[0], second.ShipIdList[0]}},
		{"wrong enemy cell", first.ShipIdList},
		{"duplicate", []uint32{second.ShipIdList[0], second.ShipIdList[0]}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := proto.Clone(second).(*protobuf.CS_40001)
			req.ShipIdList = tc.ids
			if err := g.handleBeginStage(client, req); err != nil {
				t.Fatal(err)
			}
			if _, err := g.DB.CampaignBattleBeginning(ctx, p.ID); !errors.Is(err, sql.ErrNoRows) || dutyOil(t, g, p) != oil {
				t.Fatalf("refused start wrote a receipt or spent oil: %v", err)
			}
		})
	}
}

func TestCampaignTwoFleetPriorReceipt(t *testing.T) {
	g, p, client, first, second := twoFleetCampaignBattle(t)
	ctx := context.Background()
	firstIDs, err := json.Marshal(first.ShipIdList)
	if err != nil {
		t.Fatal(err)
	}
	secondIDs, err := json.Marshal(second.ShipIdList)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, tc := range []struct {
		name      string
		chapter   uint32
		age       time.Duration
		ids       []byte
		wantStart bool
	}{
		{"damaged", dutyChapter, time.Minute, []byte("{"), false},
		{"empty", dutyChapter, time.Minute, []byte("[]"), false},
		{"different fleet", dutyChapter, time.Minute, firstIDs, false},
		{"expired", dutyChapter, time.Hour, firstIDs, true},
		{"other chapter", dutyChapter + 1, time.Minute, firstIDs, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old := db.CampaignBattleBeginning{
				ChapterID: tc.chapter, ExpeditionID: second.GetData(), StartedAt: now.Add(-tc.age).Unix(), ShipIDs: tc.ids,
			}
			if err := g.DB.SaveCampaignBattleBeginning(ctx, p.ID, old); err != nil {
				t.Fatal(err)
			}
			if err := g.handleFinishStage(client, twoFleetFinishRequest(second, scoreS)); err != nil {
				t.Fatal(err)
			}
			still, err := g.DB.CampaignBattleBeginning(ctx, p.ID)
			if err != nil || still.StartedAt != old.StartedAt || still.ChapterID != old.ChapterID || !bytes.Equal(still.ShipIDs, old.ShipIDs) {
				t.Fatalf("refused finish changed the receipt: %+v, %v", still, err)
			}
			if err := g.handleBeginStage(client, second); err != nil {
				t.Fatal(err)
			}
			want := old
			if tc.wantStart {
				want.ChapterID = dutyChapter
				want.ShipIDs = secondIDs
			}
			begun, err := g.DB.CampaignBattleBeginning(ctx, p.ID)
			if err != nil || begun.ChapterID != want.ChapterID || begun.ExpeditionID != want.ExpeditionID ||
				!bytes.Equal(begun.ShipIDs, want.ShipIDs) || (begun.StartedAt > old.StartedAt) != tc.wantStart {
				t.Fatalf("unexpected start receipt: %+v, %v", begun, err)
			}
		})
	}
}
