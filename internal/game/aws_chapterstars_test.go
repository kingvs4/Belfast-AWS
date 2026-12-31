package game

import (
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

func TestChapterFullClearWaves(t *testing.T) {
	fullManualFixture(t)
	for _, tc := range []struct {
		chapter uint32
		count   int
	}{{102, 2}, {201, 6}, {701, 8}} {
		template := chapterTemplates[tc.chapter]
		if template == nil || template.fullClearTarget != 1 {
			t.Fatalf("chapter %d: expected all-enemies third star", tc.chapter)
		}
		session := &chapterSession{template: template, info: newChapter(template, nil, uint32(time.Now().Unix()))}
		defeated := 0
		for defeated < tc.count {
			if session.allEnemiesDefeated() || len(session.spawnWave()) != 0 {
				t.Fatalf("chapter %d: live enemies ignored", tc.chapter)
			}
			before := defeated
			for _, cell := range session.info.CellList {
				if cell.GetItemType() == attachEnemy && cell.GetItemFlag() == cellFlagActive {
					cell.ItemFlag = proto.Uint32(cellFlagDisabled)
					defeated++
				}
			}
			if defeated == before || defeated > tc.count {
				t.Fatalf("chapter %d: unexpected wave after %d kills", tc.chapter, before)
			}
			finished := defeated == tc.count
			if session.allEnemiesDefeated() != finished || (len(session.spawnWave()) == 0) != finished {
				t.Fatalf("chapter %d: wrong reinforcement decision at %d kills", tc.chapter, defeated)
			}
		}
	}
}

func TestChapterFullClearRetreat(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	ctx, id := t.Context(), player.ID
	client := &connection.Client{CommanderID: id}
	const chapter = 101
	ship := addManualFixtureShip(t, g, id, 30)
	manualSQL(t, g, "INSERT INTO commander_resources VALUES(?,?,?)", id, ResourceOil, 1000)
	manualSQL(t, g, "INSERT INTO chapter_progress(commander_id,chapter_id,kill_boss_count,kill_enemy_count) VALUES(?,?,1,3)", id, chapter)
	fleet := &protobuf.FLEET_INFO{Id: proto.Uint32(0), MainTeam: []*protobuf.TEAM_INFO{
		{Id: proto.Uint32(1), ShipList: []uint32{ship.ID}},
	}}
	start := func(won, clear bool) *chapterSession {
		t.Helper()
		must(t, g.handleTracking13101(client, &protobuf.CS_13101{Id: proto.Uint32(chapter), Fleet: fleet}))
		session := lifecycleChapter(t, g, id)
		for _, cell := range session.info.CellList {
			if clear && cell.GetItemType() == attachEnemy {
				cell.ItemFlag = proto.Uint32(cellFlagDisabled)
			}
		}
		if won {
			for _, grid := range session.template.grids {
				if grid.kind == gridBoss {
					setCell(session.cell(grid.row, grid.column), attachBoss, session.template.bosses[0], cellFlagDisabled)
				}
			}
		}
		must(t, session.save(ctx, g.DB.Queries, id))
		return session
	}
	check := func(clears, star uint32) {
		t.Helper()
		row, err := chapterProgress(ctx, g.DB.Queries, id, chapter)
		must(t, err)
		if row.KillBossCount != 1 || row.KillEnemyCount != 3 || row.DefeatCount != clears || row.TakeBoxCount != star {
			t.Fatalf("after %d wins: %+v", clears, row)
		}
	}
	start(false, true)
	lifecycleOp(t, g, client, opRetreat, 0, 0)
	check(0, 0)
	start(true, false)
	lifecycleOp(t, g, client, opRetreat, 0, 0)
	check(1, 0)
	session := start(true, true)
	// These probes only edit the local snapshot. The saved map is clear.
	probe := &protobuf.CHAPTERCELLINFO_P13{}
	session.info.CellList = append(session.info.CellList, probe)
	for _, tc := range []struct {
		kind, item uint32
		clear      bool
	}{{attachElite, 1, false}, {attachBox, 4001, false}, {attachBox, 0, false}, {attachBox, 1, true}} {
		setCell(probe, tc.kind, tc.item, cellFlagActive)
		if session.allEnemiesDefeated() != tc.clear {
			t.Fatalf("wrong decision for attachment %+v", tc)
		}
	}
	session.info.AiList = []*protobuf.CHAPTERCELLINFO_P13{probe}
	if session.allEnemiesDefeated() {
		t.Fatal("live roaming fleet counted as cleared")
	}
	probe.ItemFlag = proto.Uint32(cellFlagDisabled)
	if !session.allEnemiesDefeated() {
		t.Fatal("disabled roaming fleet blocked the star")
	}
	manualSQL(t, g, "CREATE TRIGGER fail_clear BEFORE UPDATE ON chapter_progress WHEN NEW.take_box_count=1 BEGIN SELECT RAISE(ABORT,'star rollback'); END")
	err := g.handleChapterOp(client, &protobuf.CS_13103{Act: proto.Uint32(opRetreat)})
	manualSQL(t, g, "DROP TRIGGER fail_clear")
	if err == nil || !strings.Contains(err.Error(), "star rollback") {
		t.Fatalf("retreat rollback: %v", err)
	}
	check(1, 0)
	lifecycleChapter(t, g, id)
	lifecycleOp(t, g, client, opRetreat, 0, 0)
	lifecycleOp(t, g, client, opRetreat, 0, 0)
	check(2, 1)
	start(true, true)
	lifecycleOp(t, g, client, opRetreat, 0, 0)
	check(3, 1)
	msg, err := chapterList(ctx, g.DB.Queries, id, []db.Ship{ship})
	must(t, err)
	cfg, err := handbookChapters()
	must(t, err)
	for _, row := range msg.GetChapterList() {
		if row.GetId() == chapter && handbookStars(cfg[chapter], row.GetKillBossCount(), row.GetKillEnemyCount(), row.GetTakeBoxCount()) == 3 {
			return
		}
	}
	t.Fatal("SC_13001 and handbook did not see three stars")
}
