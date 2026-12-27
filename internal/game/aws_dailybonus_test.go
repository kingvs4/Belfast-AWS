package game

import (
	"context"
	"testing"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// 补丁 37 (2026-12-07): the daily challenge bonus, type 126 (50030, closed in
// activity_template; each test opens it). Rows: challenge 201 -> [2,54016,5],
// 301 -> [2,54006,2], 401 -> [2,54034,2], 601 -> [2,15008,50] (the mind unit).

const dsbActivity = 50030

func dsbStage(t *testing.T, level uint32) uint32 {
	t.Helper()
	stage := uint32(0)
	for id, s := range dailyStages {
		if s.level.id != level {
			continue
		}
		if _, ok := expeditionTemplates[id]; ok && (stage == 0 || id < stage) {
			stage = id
		}
	}
	if stage == 0 {
		t.Fatalf("daily challenge %d has no stage", level)
	}
	return stage
}

func dsbFinish(t *testing.T, g *Game, client *connection.Client, shipID, stage, score uint32) {
	t.Helper()
	req := &protobuf.CS_40003{System: proto.Uint32(systemRoutine), Data: proto.Uint32(stage), Score: proto.Uint32(score),
		Statistics: []*protobuf.STATISTICSINFO{{ShipId: proto.Uint32(shipID), HpRest: proto.Uint32(9000), DamageCause: proto.Uint32(100)}}}
	if err := g.finishDaily(client, req); err != nil {
		t.Fatal(err)
	}
}

// the most and least of an item the stage's own drops can give
func dsbOwnRange(stage *dailyStage, item uint32) (uint32, uint32) {
	lo, hi := uint32(0), uint32(0)
	for _, award := range stage.awards {
		if award.kind == dropTypeItem && award.id == item && award.chance == 0 {
			lo, hi = lo+award.min, hi+award.max
		}
	}
	for _, ranks := range stage.rankCounts[item] {
		hi = max(hi, ranks)
	}
	return lo, hi
}

func dsbDrops(t *testing.T, g *Game, commander uint32, level, times uint32) []*protobuf.DROPINFO {
	t.Helper()
	var out []*protobuf.DROPINFO
	if _, _, err := g.commit(context.Background(), commander, func(tx *Tx) error {
		var err error
		out, err = tx.dailyBonusDrops(dailyLevels[level], times, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestDailyBonusRows(t *testing.T) {
	fullManualFixture(t)
	rows := dailyBonusRows(activityConfigs[dsbActivity])
	want := map[uint32][3]uint32{201: {2, 54016, 5}, 301: {2, 54006, 2}, 401: {2, 54034, 2}, 601: {2, 15008, 50}}
	if len(rows) != len(want) {
		t.Fatalf("%d rows: %+v", len(rows), rows)
	}
	for _, row := range rows {
		if want[row.level] != row.drop {
			t.Fatalf("row %+v, want %v", row, want[row.level])
		}
		if dailyLevels[row.level] == nil {
			t.Fatalf("challenge %d is not in expedition_daily_template", row.level)
		}
	}
	if dailyBonusRows(activityConfigs[1]) != nil {
		t.Fatal("a non bonus activity has rows")
	}
}

// what the activity adds: nothing while it is closed, the row's drop times the
// clears while it runs, nothing for a challenge with no row
func TestDailyBonusDrops(t *testing.T) {
	g, p, _, _, _ := shipBossFixture(t, 805031)
	if got := dsbDrops(t, g, p.ID, 601, 1); len(got) != 0 {
		t.Fatalf("closed activity: %v", got)
	}
	openForTest(t, dsbActivity)
	for _, times := range []uint32{1, 3} {
		got := dsbDrops(t, g, p.ID, 601, times)
		if len(got) != 1 || got[0].GetType() != dropTypeItem || got[0].GetId() != 15008 || got[0].GetNumber() != 50*times {
			t.Fatalf("601 x%d: %v", times, got)
		}
	}
	// the "unknown part / book" rows come out as something that can be stored
	// (a random one of the item's display_icon list, as the stage's own drops)
	for _, level := range []uint32{201, 301} {
		got := dsbDrops(t, g, p.ID, level, 2)
		if len(got) == 0 {
			t.Fatalf("challenge %d gave nothing", level)
		}
		for _, drop := range got {
			if !storableDrop(drop.GetType(), drop.GetId()) {
				t.Fatalf("challenge %d: %v cannot be stored", level, drop)
			}
		}
	}
	// 401's "unknown tech box T4" (54034) has no content list in the data (the
	// stages' own drops of it are left out the same way): nothing to give
	if got := dsbDrops(t, g, p.ID, 401, 1); len(got) != 0 {
		t.Fatalf("challenge 401 gave %v", got)
	}
	for id := range dailyLevels {
		if id != 201 && id != 301 && id != 401 && id != 601 {
			if got := dsbDrops(t, g, p.ID, id, 1); len(got) != 0 {
				t.Fatalf("challenge %d has no row but got %v", id, got)
			}
		}
	}
}

// in a real battle: a win brings the bonus on top of the stage's own drops, a loss nothing
func TestDailyBonusOnAWin(t *testing.T) {
	g, p, surface, _, _ := shipBossFixture(t, 805031)
	client := &connection.Client{CommanderID: p.ID}
	stage := dsbStage(t, 601)
	lo, hi := dsbOwnRange(dailyStages[stage], 15008)
	units := func() uint32 { return msItem(t, g, p.ID, 15008) }

	dsbFinish(t, g, client, surface.ID, stage, scoreS) // closed: the stage's own drops only
	if got := units(); got < lo || got > hi {
		t.Fatalf("closed: %d units, the stage gives %d to %d", got, lo, hi)
	}
	openForTest(t, dsbActivity)
	before := units()
	dsbFinish(t, g, client, surface.ID, stage, scoreC) // a loss: nothing
	if units() != before {
		t.Fatalf("a lost battle gave %d units", units()-before)
	}
	dsbFinish(t, g, client, surface.ID, stage, scoreS)
	if got := units() - before; got < lo+50 || got > hi+50 {
		t.Fatalf("a win gave %d units, want %d to %d", got, lo+50, hi+50)
	}
}

// each attempt of a quick battle brings it
func TestDailyBonusOnQuickBattle(t *testing.T) {
	g, p, surface, _, _ := shipBossFixture(t, 805031)
	client := &connection.Client{CommanderID: p.ID}
	if err := g.DB.SetCommanderExp(context.Background(), db.SetCommanderExpParams{Level: 120, ID: p.ID}); err != nil {
		t.Fatal(err)
	}
	stage := dsbStage(t, 601)
	lo, hi := dsbOwnRange(dailyStages[stage], 15008)
	dsbFinish(t, g, client, surface.ID, stage, scoreS) // makes the stage quick battle ready
	openForTest(t, dsbActivity)
	before := msItem(t, g, p.ID, 15008)
	if err := g.handleDailyQuickBattle(client, &protobuf.CS_40007{System: proto.Uint32(systemRoutine), Id: proto.Uint32(stage), Cnt: proto.Uint32(2)}); err != nil {
		t.Fatal(err)
	}
	if got := msItem(t, g, p.ID, 15008) - before; got < 2*lo+100 || got > 2*hi+100 {
		t.Fatalf("2 quick attempts gave %d units, want %d to %d", got, 2*lo+100, 2*hi+100)
	}
}
