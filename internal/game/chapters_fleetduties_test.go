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
	"google.golang.org/protobuf/proto"
)

// N11: CS_13101.fleet_duties / SC_13102.current_chapter.fleet_duties, and the
// receipt of a battle the client left without settling.

// dutyChapter is a stage that takes two fleets (chapter_template.group_num 2).
const dutyChapter = 304

func dutyFixture(t *testing.T) (*Game, db.Commander, *connection.Client, *protobuf.FLEET_INFO) {
	t.Helper()
	g, p, _ := fullManualFixture(t)
	first := addManualFixtureShip(t, g, p.ID, 30)
	second := addManualFixtureShip(t, g, p.ID, 30)
	manualSQL(t, g, "INSERT INTO commander_resources VALUES(?,?,100000)", p.ID, ResourceOil)
	manualSQL(t, g, "INSERT INTO chapter_progress(commander_id,chapter_id,progress) VALUES(?,?,100)", p.ID, dutyChapter)
	fleet := &protobuf.FLEET_INFO{Id: proto.Uint32(0), MainTeam: []*protobuf.TEAM_INFO{
		{Id: proto.Uint32(1), ShipList: []uint32{first.ID}},
		{Id: proto.Uint32(2), ShipList: []uint32{second.ID}},
	}}
	return g, p, &connection.Client{CommanderID: p.ID}, fleet
}

func dutyPairs(kv ...uint32) []*protobuf.FLEETDUTYKEYVALUEPAIR {
	var pairs []*protobuf.FLEETDUTYKEYVALUEPAIR
	for i := 0; i+1 < len(kv); i += 2 {
		pairs = append(pairs, &protobuf.FLEETDUTYKEYVALUEPAIR{Key: proto.Uint32(kv[i]), Value: proto.Uint32(kv[i+1])})
	}
	return pairs
}

// dutySortie sends CS_13101 for dutyChapter and returns the stored sortie, nil
// when it was refused.
func dutySortie(t *testing.T, g *Game, p db.Commander, client *connection.Client, fleet *protobuf.FLEET_INFO, loop uint32, duties []*protobuf.FLEETDUTYKEYVALUEPAIR) *chapterSession {
	t.Helper()
	req := &protobuf.CS_13101{Id: proto.Uint32(dutyChapter), Fleet: fleet, LoopFlag: proto.Uint32(loop), FleetDuties: duties}
	if err := g.handleTracking13101(client, req); err != nil {
		t.Fatal(err)
	}
	session, err := loadChapter(context.Background(), g.DB.Queries, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	return session
}

func wantDuties(t *testing.T, what string, got []*protobuf.FLEETDUTYKEYVALUEPAIR, kv ...uint32) {
	t.Helper()
	want := dutyPairs(kv...)
	if len(got) != len(want) {
		t.Fatalf("%s: got %v, want %v", what, got, want)
	}
	for i := range want {
		if !proto.Equal(got[i], want[i]) {
			t.Fatalf("%s: got %v, want %v", what, got, want)
		}
	}
}

func dutyOil(t *testing.T, g *Game, p db.Commander) any {
	t.Helper()
	rows, err := g.DB.HandbookRows(context.Background(), "SELECT amount FROM commander_resources WHERE commander_id=? AND resource_id=?", p.ID, ResourceOil)
	if err != nil || len(rows) != 1 {
		t.Fatal("no oil row", err)
	}
	return rows[0][0]
}

// The reported case: Auto-Repeat, fleet 1 on all battles, fleet 2 on standby.
func TestFleetDutiesSavedAndSentBack(t *testing.T) {
	g, p, client, fleet := dutyFixture(t)
	ctx := context.Background()
	// the request order is not the key order, the stored one is
	session := dutySortie(t, g, p, client, fleet, 1, dutyPairs(2, fleetDutyIdle, 1, fleetDutyKillAll))
	if session == nil {
		t.Fatal("sortie refused")
	}
	wantDuties(t, "SC_13102 / saved state", session.info.GetFleetDuties(), 1, 3, 2, 4)
	if err := proto.CheckInitialized(session.info); err != nil {
		t.Fatal(err)
	}
	// SC_13000 (the login resumes the sortie) carries the same duties
	login, err := currentChapter(ctx, g.DB.Queries, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantDuties(t, "SC_13000", login.GetCurrentChapter().GetFleetDuties(), 1, 3, 2, 4)
	// and a map action that saves the sortie again keeps them
	if err := g.handleChapterOp(client, &protobuf.CS_13103{Act: proto.Uint32(opEnemyRound)}); err != nil {
		t.Fatal(err)
	}
	again := lifecycleChapter(t, g, p.ID)
	wantDuties(t, "after a map action", again.info.GetFleetDuties(), 1, 3, 2, 4)
	if again.info.GetLoopFlag() != 1 {
		t.Fatal("loop flag lost")
	}
	// the fleet cells are the ones keyed
	var ids []uint32
	for _, group := range again.info.MainGroupList {
		ids = append(ids, group.GetId())
	}
	if len(ids) != 2 || ids[0] != 1 || ids[1] != 2 {
		t.Fatalf("fleet ids %v", ids)
	}
}

func TestFleetDutiesOtherDutyPairs(t *testing.T) {
	for _, pair := range [][4]uint32{{1, 1, 2, 2}, {1, 2, 2, 1}, {1, 4, 2, 3}, {1, 3, 2, 3}} {
		g, p, client, fleet := dutyFixture(t)
		session := dutySortie(t, g, p, client, fleet, 1, dutyPairs(pair[0], pair[1], pair[2], pair[3]))
		if session == nil {
			t.Fatalf("%v refused", pair)
		}
		wantDuties(t, "duties", session.info.GetFleetDuties(), pair[0], pair[1], pair[2], pair[3])
	}
}

func TestFleetDutiesEmptyWhenNotSent(t *testing.T) {
	cases := []struct {
		name   string
		loop   uint32
		duties []*protobuf.FLEETDUTYKEYVALUEPAIR
	}{
		{"loop without duties", 1, nil},
		{"no loop, no duties", 0, nil},
		// the client sends none outside the loop mode: ignored, not refused
		{"no loop, with duties", 0, dutyPairs(1, 3, 2, 4)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g, p, client, fleet := dutyFixture(t)
			session := dutySortie(t, g, p, client, fleet, c.loop, c.duties)
			if session == nil {
				t.Fatal("sortie refused")
			}
			wantDuties(t, "duties", session.info.GetFleetDuties())
			login, err := currentChapter(context.Background(), g.DB.Queries, p.ID)
			if err != nil || len(login.GetCurrentChapter().GetFleetDuties()) != 0 {
				t.Fatal("SC_13000 invented duties", err)
			}
		})
	}
}

// One fleet: the duty means nothing, the sortie must go on.
func TestFleetDutiesSingleFleetNotRefused(t *testing.T) {
	g, p, client, fleet := dutyFixture(t)
	single := &protobuf.FLEET_INFO{Id: proto.Uint32(0), MainTeam: fleet.MainTeam[:1]}
	// the client numbers the duty list from 1 whatever fleet it is
	session := dutySortie(t, g, p, client, single, 1, dutyPairs(1, fleetDutyKillAll))
	if session == nil {
		t.Fatal("single fleet sortie refused")
	}
	wantDuties(t, "single fleet", session.info.GetFleetDuties())
	if session.info.GetLoopFlag() != 1 || len(session.info.MainGroupList) != 1 {
		t.Fatal("single fleet sortie not started as asked")
	}
}

// An empty team next to the real one is not a second fleet.
func TestFleetDutiesEmptyTeamNotAFleet(t *testing.T) {
	g, p, client, fleet := dutyFixture(t)
	padded := &protobuf.FLEET_INFO{Id: proto.Uint32(0), MainTeam: []*protobuf.TEAM_INFO{
		fleet.MainTeam[0], {Id: proto.Uint32(2)},
	}}
	session := dutySortie(t, g, p, client, padded, 1, dutyPairs(1, fleetDutyKillAll))
	if session == nil {
		t.Fatal("sortie with an empty second team refused")
	}
	wantDuties(t, "empty second team", session.info.GetFleetDuties())
}

func TestFleetDutiesInvalidRefusedWithoutSideEffects(t *testing.T) {
	bad := map[string][]*protobuf.FLEETDUTYKEYVALUEPAIR{
		"unknown fleet":   dutyPairs(1, 3, 3, 4),
		"fleet 0":         dutyPairs(0, 3, 2, 4),
		"value 0":         dutyPairs(1, 0, 2, 4),
		"value 5":         dutyPairs(1, 3, 2, 5),
		"repeated fleet":  dutyPairs(1, 3, 1, 4),
		"one bad of many": dutyPairs(1, 3, 2, 4, 9, 1),
	}
	for name, duties := range bad {
		t.Run(name, func(t *testing.T) {
			g, p, client, fleet := dutyFixture(t)
			oil := dutyOil(t, g, p)
			if session := dutySortie(t, g, p, client, fleet, 1, duties); session != nil {
				t.Fatalf("sortie started with %v", duties)
			}
			if dutyOil(t, g, p) != oil {
				t.Fatal("refused sortie spent oil")
			}
			// the refusal leaves the way free for a good one
			if session := dutySortie(t, g, p, client, fleet, 1, dutyPairs(1, 3, 2, 4)); session == nil {
				t.Fatal("valid sortie refused after a refused one")
			}
		})
	}
}

// ---- a battle left without settlement --------------------------------------

func abandonedBattle(t *testing.T, g *Game, p db.Commander) {
	t.Helper()
	if err := g.DB.SaveCampaignBattleBeginning(context.Background(), p.ID, db.CampaignBattleBeginning{
		ChapterID: dutyChapter, ExpeditionID: 100, StartedAt: time.Now().Unix(), ShipIDs: []byte("[]")}); err != nil {
		t.Fatal(err)
	}
}

func hasReceipt(t *testing.T, g *Game, p db.Commander) bool {
	t.Helper()
	_, err := g.DB.CampaignBattleBeginning(context.Background(), p.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	return err == nil
}

// The reported lock: CS_40001 went through, the player left the battle (no
// CS_40003 ever comes) and every move was refused.
func TestAbandonedBattleDoesNotLockTheMap(t *testing.T) {
	g, p, client, fleet := dutyFixture(t)
	session := dutySortie(t, g, p, client, fleet, 1, dutyPairs(1, 3, 2, 4))
	if session == nil {
		t.Fatal("sortie refused")
	}
	abandonedBattle(t, g, p)

	group := session.info.MainGroupList[0]
	here := [2]uint32{group.GetPos().GetRow(), group.GetPos().GetColumn()}
	var target [2]uint32
	for _, grid := range session.template.grids {
		if grid.walkable && session.findPath(here[0], here[1], grid.row, grid.column) != nil {
			target = [2]uint32{grid.row, grid.column}
			break
		}
	}
	if target == [2]uint32{} {
		t.Fatal("no cell to move to")
	}

	// a refused move (to cell 0,0, which is no walkable cell) keeps the
	// receipt: the release is part of the action and rolls back with it
	lifecycleOp(t, g, client, opMove, group.GetId(), 0)
	if !hasReceipt(t, g, p) {
		t.Fatal("a refused move dropped the receipt")
	}
	// other actions still see a battle in progress
	before := lifecycleChapter(t, g, p.ID)
	lifecycleOp(t, g, client, opEnemyRound, 0, 0)
	if !proto.Equal(before.info, lifecycleChapter(t, g, p.ID).info) || !hasReceipt(t, g, p) {
		t.Fatal("a non-move action went through a pending battle")
	}
	// the resync is never refused and does not touch it
	lifecycleOp(t, g, client, opRequest, group.GetId(), 0)
	if !hasReceipt(t, g, p) {
		t.Fatal("resync dropped the receipt")
	}

	// the move itself: accepted, receipt gone
	if err := g.handleChapterOp(client, &protobuf.CS_13103{
		Act: proto.Uint32(opMove), GroupId: proto.Uint32(group.GetId()),
		ActArg_1: proto.Uint32(target[0]), ActArg_2: proto.Uint32(target[1]),
	}); err != nil {
		t.Fatal(err)
	}
	if hasReceipt(t, g, p) {
		t.Fatal("receipt of the abandoned battle still there after the move")
	}
	after := lifecycleChapter(t, g, p.ID)
	// an ambush may stop the walk short of the target, it still moved
	moved := after.group(group.GetId())
	if moved == nil || [2]uint32{moved.GetPos().GetRow(), moved.GetPos().GetColumn()} == here {
		t.Fatalf("fleet did not leave %v for %v", here, target)
	}
	wantDuties(t, "duties after the move", after.info.GetFleetDuties(), 1, 3, 2, 4)
	// and it can fight again: a new receipt is accepted where the old one was
	abandonedBattle(t, g, p)
	if !hasReceipt(t, g, p) {
		t.Fatal("no receipt after beginning again")
	}
}

func TestGateCampaignBattleByAction(t *testing.T) {
	g, p, _, _ := dutyFixture(t)
	ctx := context.Background()
	for _, act := range []uint32{opMove, opAmbush} {
		abandonedBattle(t, g, p)
		if err := gateCampaignBattle(ctx, g.DB.Queries, p.ID, act); err != nil {
			t.Fatalf("act %d refused: %v", act, err)
		}
		if hasReceipt(t, g, p) {
			t.Fatalf("act %d kept the receipt", act)
		}
	}
	for _, act := range []uint32{opEnemyRound, opSubState, opRetreat} {
		abandonedBattle(t, g, p)
		if err := gateCampaignBattle(ctx, g.DB.Queries, p.ID, act); !refused(err) {
			t.Fatalf("act %d went through a pending battle: %v", act, err)
		}
		if !hasReceipt(t, g, p) {
			t.Fatalf("act %d dropped the receipt", act)
		}
	}
	// no receipt: nothing to refuse, nothing to drop
	if err := g.DB.DeleteCampaignBattleBeginning(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	for _, act := range []uint32{opMove, opAmbush, opEnemyRound} {
		if err := gateCampaignBattle(ctx, g.DB.Queries, p.ID, act); err != nil {
			t.Fatalf("act %d refused without a receipt: %v", act, err)
		}
	}
}
