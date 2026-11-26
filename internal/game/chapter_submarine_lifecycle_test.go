package game

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"sync"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

func lifecycleSortie(t *testing.T, chapter uint32) (*Game, db.Commander, *connection.Client, *chapterSession, *protobuf.FLEET_INFO) {
	t.Helper()
	g, p, _, _, fleet := submarineFixture(t)
	client := &connection.Client{CommanderID: p.ID}
	if err := g.handleTracking13101(client, &protobuf.CS_13101{Id: proto.Uint32(chapter), Fleet: fleet}); err != nil {
		t.Fatal(err)
	}
	return g, p, client, lifecycleChapter(t, g, p.ID), fleet
}

func lifecycleChapter(t *testing.T, g *Game, commander uint32) *chapterSession {
	t.Helper()
	s, err := loadChapter(context.Background(), g.DB.Queries, commander)
	if err != nil || s == nil {
		t.Fatalf("chapter unexpectedly missing: %v", err)
	}
	return s
}

func lifecycleOp(t *testing.T, g *Game, client *connection.Client, act, group, arg uint32) {
	t.Helper()
	if err := g.handleChapterOp(client, &protobuf.CS_13103{Act: proto.Uint32(act), GroupId: proto.Uint32(group), ActArg_1: proto.Uint32(arg)}); err != nil {
		t.Fatal(err)
	}
}

func TestCampaignSubmarineRetreatKeepsSurfaceAndRejectsReplay(t *testing.T) {
	for _, chapter := range []uint32{304, 504} {
		t.Run(strconv.FormatUint(uint64(chapter), 10), func(t *testing.T) {
			g, p, client, before, _ := lifecycleSortie(t, chapter)
			lifecycleOp(t, g, client, opRetreat, 9999, 0)
			if !proto.Equal(before.info, lifecycleChapter(t, g, p.ID).info) {
				t.Fatal("unknown fleet retreat changed chapter")
			}
			lifecycleOp(t, g, client, opRetreat, 11, 0)
			after := lifecycleChapter(t, g, p.ID)
			if len(after.info.SubmarineGroupList) != 0 || len(after.info.MainGroupList) != 1 ||
				!proto.Equal(before.info.MainGroupList[0], after.info.MainGroupList[0]) {
				t.Fatal("submarine retreat changed surface fleet or kept submarine")
			}
			lifecycleOp(t, g, client, opRetreat, 11, 0)
			lifecycleOp(t, g, client, opSubState, 0, 1)
			if !proto.Equal(after.info, lifecycleChapter(t, g, p.ID).info) {
				t.Fatal("replayed retreat or submarine mode without a fleet changed state")
			}
			lifecycleOp(t, g, client, opRetreat, 1, 0)
			if s, err := loadChapter(context.Background(), g.DB.Queries, p.ID); err != nil || s != nil {
				t.Fatal("last surface fleet did not end sortie", err)
			}
		})
	}
}

func TestCampaignSubmarineMapLifecycleDuringBattleAndCancel(t *testing.T) {
	g, p, client, before, _ := lifecycleSortie(t, 304)
	ctx := context.Background()
	// A valid in-progress receipt prevents changing the geometry/fleets that
	// settlement validates. Cancellation of the whole sortie remains possible.
	if err := g.DB.SaveCampaignBattleBeginning(ctx, p.ID, db.CampaignBattleBeginning{
		ChapterID: 304, ExpeditionID: 100, StartedAt: 1, ShipIDs: []byte("[]")}); err != nil {
		t.Fatal(err)
	}
	for _, op := range [][3]uint32{{opRetreat, 11, 0}, {opSubState, 0, 0}, {opEnemyRound, 0, 0}, {opMove, 1, 0}} {
		lifecycleOp(t, g, client, op[0], op[1], op[2])
		if !proto.Equal(before.info, lifecycleChapter(t, g, p.ID).info) {
			t.Fatalf("map changed with outstanding battle receipt: %v", op)
		}
	}
	lifecycleOp(t, g, client, opRequest, 11, 0)
	if err := g.handleChapterBattleResult(client, &protobuf.CS_13106{}); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(before.info, lifecycleChapter(t, g, p.ID).info) {
		t.Fatal("pre-settlement wave update changed pinned map")
	}
	if _, err := g.DB.CampaignBattleBeginning(ctx, p.ID); err != nil {
		t.Fatal("resync lost receipt", err)
	}
	lifecycleOp(t, g, client, opRetreat, 0, 0)
	if s, err := loadChapter(ctx, g.DB.Queries, p.ID); err != nil || s != nil {
		t.Fatal("full cancel retained chapter", err)
	}
	if _, err := g.DB.CampaignBattleBeginning(ctx, p.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("cancel retained receipt", err)
	}
	lifecycleOp(t, g, client, opSubState, 0, 1)
	if s, err := loadChapter(ctx, g.DB.Queries, p.ID); err != nil || s != nil {
		t.Fatal("late action resurrected cancelled chapter", err)
	}
}

func TestCampaignSubmarineDuplicateSortieKeepsResourcesAndReceipt(t *testing.T) {
	g, p, client, before, fleet := lifecycleSortie(t, 304)
	ctx := context.Background()
	row := db.CampaignBattleBeginning{ChapterID: 304, ExpeditionID: 100, StartedAt: 1, ShipIDs: []byte("[]")}
	if err := g.DB.SaveCampaignBattleBeginning(ctx, p.ID, row); err != nil {
		t.Fatal(err)
	}
	oil, err := g.DB.HandbookRows(ctx, "SELECT amount FROM commander_resources WHERE commander_id=? AND resource_id=2", p.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, chapter := range []uint32{304, 504} {
		if err := g.handleTracking13101(client, &protobuf.CS_13101{Id: proto.Uint32(chapter), Fleet: fleet}); err != nil {
			t.Fatal(err)
		}
		if !proto.Equal(before.info, lifecycleChapter(t, g, p.ID).info) {
			t.Fatal("duplicate sortie replaced active map")
		}
		got, err := g.DB.CampaignBattleBeginning(ctx, p.ID)
		if err != nil || got.ExpeditionID != row.ExpeditionID {
			t.Fatal("duplicate sortie erased receipt", err)
		}
		current, err := g.DB.HandbookRows(ctx, "SELECT amount FROM commander_resources WHERE commander_id=? AND resource_id=2", p.ID)
		if err != nil || current[0][0] != oil[0][0] {
			t.Fatal("duplicate sortie spent oil", err)
		}
	}
}

func TestCampaignSubmarineModeRollbackAndUnknownAction(t *testing.T) {
	g, p, client, before, _ := lifecycleSortie(t, 304)
	lifecycleOp(t, g, client, opSubState, 0, 2)
	lifecycleOp(t, g, client, 999, 0, 0)
	if !proto.Equal(before.info, lifecycleChapter(t, g, p.ID).info) {
		t.Fatal("invalid action changed state")
	}
	manualSQL(t, g, "CREATE TRIGGER lifecycle_fail BEFORE UPDATE ON chapter_states BEGIN SELECT RAISE(ABORT, 'test-only'); END")
	err := g.handleChapterOp(client, &protobuf.CS_13103{Act: proto.Uint32(opSubState), ActArg_1: proto.Uint32(0)})
	if err == nil {
		t.Fatal("injected save error was hidden")
	}
	if !proto.Equal(before.info, lifecycleChapter(t, g, p.ID).info) {
		t.Fatal("failed action was saved")
	}
	manualSQL(t, g, "DROP TRIGGER lifecycle_fail")
	lifecycleOp(t, g, client, opSubState, 0, 0)
	lifecycleOp(t, g, client, opSubState, 0, 0)
	if lifecycleChapter(t, g, p.ID).info.GetIsSubmarineAutoAttack() != 0 {
		t.Fatal("mode not persisted")
	}
	lifecycleOp(t, g, client, opSubState, 0, 1)
	if lifecycleChapter(t, g, p.ID).info.GetIsSubmarineAutoAttack() != 1 {
		t.Fatal("mode restore failed")
	}
}

func TestCampaignSubmarineConcurrentRetreatNoResurrection(t *testing.T) {
	g, p, _, before, _ := lifecycleSortie(t, 304)
	// Independent client dispatchers share this save. Each action must load
	// fresh state after obtaining the SQLite write lock, not before it.
	start := make(chan struct{})
	errors := make(chan error, 2)
	var workers sync.WaitGroup
	for _, act := range []uint32{opSubState, opRetreat} {
		workers.Add(1)
		go func(act uint32) {
			defer workers.Done()
			<-start
			group := uint32(0)
			if act == opRetreat {
				group = 11
			}
			errors <- g.handleChapterOp(&connection.Client{CommanderID: p.ID}, &protobuf.CS_13103{
				Act: proto.Uint32(act), GroupId: proto.Uint32(group), ActArg_1: proto.Uint32(0)})
		}(act)
	}
	close(start)
	workers.Wait()
	close(errors)
	for err := range errors {
		if err != nil {
			t.Fatal(err)
		}
	}
	after := lifecycleChapter(t, g, p.ID)
	if len(after.info.SubmarineGroupList) != 0 || !proto.Equal(before.info.MainGroupList[0], after.info.MainGroupList[0]) {
		t.Fatal("concurrent mode update resurrected submarine or lost surface fleet")
	}
}

func TestCampaignSubmarineTwoSurfaceFleetsRetreatIndependently(t *testing.T) {
	g, p, client, before, _ := lifecycleSortie(t, 304)
	second := proto.CloneOf(before.info.MainGroupList[0])
	second.Id = proto.Uint32(2)
	before.info.MainGroupList = append(before.info.MainGroupList, second)
	if err := before.save(context.Background(), g.DB.Queries, p.ID); err != nil {
		t.Fatal(err)
	}
	lifecycleOp(t, g, client, opRetreat, 11, 0)
	if len(lifecycleChapter(t, g, p.ID).info.MainGroupList) != 2 {
		t.Fatal("submarine retreat removed surface fleet")
	}
	lifecycleOp(t, g, client, opRetreat, 1, 0)
	after := lifecycleChapter(t, g, p.ID)
	if len(after.info.MainGroupList) != 1 || !proto.Equal(after.info.MainGroupList[0], second) {
		t.Fatal("surface retreat did not preserve the other fleet")
	}
}
