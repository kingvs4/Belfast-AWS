package game

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

func checkCommanderRecords(t *testing.T, g *Game, want db.CommanderRecord) {
	t.Helper()
	got, err := commanderRecords(t.Context(), g.DB.Queries, want.CommanderID)
	must(t, err)
	if got != want {
		t.Fatalf("records %+v, want %+v", got, want)
	}
}

func TestCommanderRecordsLogin(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	ctx := t.Context()
	login := func() *protobuf.SC_11003 {
		t.Helper()
		info, err := g.playerInfo(ctx, p, nil)
		must(t, err)
		return info
	}
	if info := login(); info.GetMaxRank() != 1 || info.GetAttackCount() != 0 || info.GetCollectAttackCount() != 0 {
		t.Fatalf("new player rank=%d attacks=%d commissions=%d", info.GetMaxRank(), info.GetAttackCount(), info.GetCollectAttackCount())
	}
	if _, err := g.DB.GetRecords(ctx, p.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("login created a record or could not read it: %v", err)
	}
	must(t, g.DB.AddRecords(ctx, db.AddRecordsParams{
		CommanderID: p.ID, Attacks: 23, Wins: 15, Exercises: 12, ExerciseWins: 8, Commissions: 41, BestRank: 5,
	}))
	info := login()
	if info.GetAttackCount() != 23 || info.GetWinCount() != 15 || info.GetPvpAttackCount() != 12 ||
		info.GetPvpWinCount() != 8 || info.GetCollectAttackCount() != 41 || info.GetMaxRank() != 5 || info.GetRank() != p.Rank {
		t.Fatalf("SC_11003 counts %d/%d %d/%d %d, ranks %d/%d", info.GetAttackCount(), info.GetWinCount(),
			info.GetPvpAttackCount(), info.GetPvpWinCount(), info.GetCollectAttackCount(), info.GetMaxRank(), info.GetRank())
	}
	manualSQL(t, g, "ALTER TABLE commander_records RENAME TO unavailable_records")
	if _, err := g.playerInfo(ctx, p, nil); err == nil || !strings.Contains(err.Error(), "commander_records") {
		t.Fatalf("records read failure hidden at login: %v", err)
	}
}

func TestCommanderRecordsCampaign(t *testing.T) {
	g, p, client, start := standingCampaignBattle(t)
	want := db.CommanderRecord{CommanderID: p.ID, BestRank: 1}
	finish := twoFleetFinishRequest(start, scoreS)
	beginStandingCampaignBattle(t, g, p, client, start)
	must(t, g.handleQuitBattle(client, &protobuf.CS_40005{System: start.System}))
	must(t, g.handleFinishStage(client, finish))
	checkCommanderRecords(t, g, want)

	beginStandingCampaignBattle(t, g, p, client, start)
	must(t, g.handleFinishStage(client, twoFleetFinishRequest(start, scoreC)))
	want.Attacks = 1
	checkCommanderRecords(t, g, want)
	beginStandingCampaignBattle(t, g, p, client, start)
	manualSQL(t, g, "CREATE TRIGGER fail_records AFTER UPDATE ON commander_records BEGIN SELECT RAISE(ABORT,'record rollback'); END")
	err := g.handleFinishStage(client, finish)
	manualSQL(t, g, "DROP TRIGGER fail_records")
	if err == nil || !strings.Contains(err.Error(), "record rollback") {
		t.Fatalf("failed settlement: %v", err)
	}
	checkCommanderRecords(t, g, want)
	if _, err := g.DB.CampaignBattleBeginning(t.Context(), p.ID); err != nil {
		t.Fatal(err)
	}
	must(t, g.handleFinishStage(client, finish))
	must(t, g.handleFinishStage(client, finish))
	want.Attacks, want.Wins = 2, 1
	checkCommanderRecords(t, g, want)
}

func TestCommanderRecordsDuel(t *testing.T) {
	g, p, _ := fullManualFixture(t)
	ctx, now := t.Context(), time.Now()
	client := &connection.Client{CommanderID: p.ID}
	rival := gmCommander(t, g, 70109, "Opponent")
	defense, err := loadExercise(ctx, g.DB.Queries, rival.ID, now)
	must(t, err)
	defense.Vanguard = db.IDList{ll79Ship(t, g, rival.ID, 101171)}
	must(t, saveExercise(ctx, g.DB.Queries, defense))
	state, err := loadExercise(ctx, g.DB.Queries, p.ID, now)
	must(t, err)
	state.Rivals = db.IDList{rival.ID}
	state.Score = arenaRanks[1].Point
	must(t, saveExercise(ctx, g.DB.Queries, state))
	finish := func(id, score uint32) error {
		return g.handleFinishStage(client, &protobuf.CS_40003{
			System: proto.Uint32(systemDuel), Data: proto.Uint32(id), Score: proto.Uint32(score),
		})
	}
	want := db.CommanderRecord{CommanderID: p.ID, BestRank: 1}
	must(t, finish(p.ID, scoreS))
	checkCommanderRecords(t, g, want)
	manualSQL(t, g, "CREATE TRIGGER fail_duel AFTER INSERT ON commander_records BEGIN SELECT RAISE(ABORT,'duel rollback'); END")
	err = finish(rival.ID, scoreS)
	manualSQL(t, g, "DROP TRIGGER fail_duel")
	if err == nil || !strings.Contains(err.Error(), "duel rollback") {
		t.Fatalf("failed duel: %v", err)
	}
	stored, err := g.DB.GetExercise(ctx, p.ID)
	must(t, err)
	if stored.Score != state.Score || stored.FightCount != state.FightCount {
		t.Fatal("failed duel spent an attempt or granted score")
	}
	checkCommanderRecords(t, g, want)
	must(t, finish(rival.ID, scoreS))
	stored, err = g.DB.GetExercise(ctx, p.ID)
	must(t, err)
	if stored.BestRank <= 1 {
		t.Fatal("fixture did not reach a higher rank")
	}
	want.Exercises, want.ExerciseWins, want.BestRank = 1, 1, stored.BestRank
	checkCommanderRecords(t, g, want)
	// A lower rank in a new season must not erase the lifetime best.
	stored.Score, stored.BestRank = 0, 1
	stored.Rivals = db.IDList{rival.ID}
	must(t, saveExercise(ctx, g.DB.Queries, stored))
	must(t, finish(rival.ID, scoreC))
	want.Exercises++
	checkCommanderRecords(t, g, want)
	checkCommanderRecords(t, g, db.CommanderRecord{CommanderID: rival.ID, BestRank: 1})
}

func TestCommanderRecordsCommissions(t *testing.T) {
	g, client := cmFixture(t)
	id := client.CommanderID
	now := time.Now()
	want := db.CommanderRecord{CommanderID: id, BestRank: 1}
	cmOffer(t, g, id, cmMain, 0)
	cmSetFinish(t, g, id, cmMain, uint32(now.Unix())+600)
	cmFinish(t, g, client, cmMain)
	cmGiveUp(t, g, client, cmMain)
	checkCommanderRecords(t, g, want)
	cmSetFinish(t, g, id, cmMain, uint32(now.Unix())-1)
	gold := voteResource(t, g, id, ResourceGold)
	manualSQL(t, g, "CREATE TRIGGER fail_commission AFTER DELETE ON commander_commissions BEGIN SELECT RAISE(ABORT,'commission rollback'); END")
	err := g.handleFinishCommission(client, &protobuf.CS_13005{Id: proto.Uint32(cmMain)})
	manualSQL(t, g, "DROP TRIGGER fail_commission")
	if err == nil || !strings.Contains(err.Error(), "commission rollback") || voteResource(t, g, id, ResourceGold) != gold {
		t.Fatalf("commission rewards not rolled back: %v", err)
	}
	checkCommanderRecords(t, g, want)
	cmFinish(t, g, client, cmMain)
	cmFinish(t, g, client, cmMain)
	want.Commissions = 1
	checkCommanderRecords(t, g, want)

	config := activityConfigs[ceActivity87]
	config.Time.Start = now
	cmOffer(t, g, id, cmActivity, 0)
	cmSetFinish(t, g, id, cmActivity, uint32(now.Unix())-1)
	cmFinish(t, g, client, cmActivity)
	checkCommanderRecords(t, g, want)
	req := ops(ceActivity87, collectionEventSubmit, cmActivity, 0)
	_, err = g.collectionEventApply(client, config, req, now)
	must(t, err)
	if _, err = g.collectionEventApply(client, config, req, now); !refused(err) {
		t.Fatalf("repeated activity commission: %v", err)
	}
	want.Commissions++
	checkCommanderRecords(t, g, want)
	count, err := taskCounter(t.Context(), g.DB.Queries, id, TaskSubCommission, 0)
	must(t, err)
	if count != want.Commissions {
		t.Fatalf("commission task counter %d, want %d", count, want.Commissions)
	}
}
