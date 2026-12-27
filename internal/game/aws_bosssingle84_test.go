package game

import (
	"context"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 84 (2026-12-11): the single boss pages, type 111 (activitybosssingle.go).

const (
	bossSingleRerun       = uint32(50371) // the Otherworld rerun's 作战模式
	bossSingleCollab      = uint32(5989)  // 幻影迷途者
	bossSingleCollabTasks = uint32(5991)  // its task page (type 13)
)

type bossSingleFixture struct {
	g       *Game
	client  *connection.Client
	player  db.Commander
	surface uint32
	sub     uint32
	act     uint32
}

func newBossSingleFixture(t *testing.T, act uint32) bossSingleFixture {
	t.Helper()
	g, p, surface, sub, _ := submarineFixture(t)
	openForTest(t, act)
	f := bossSingleFixture{g: g, client: &connection.Client{CommanderID: p.ID}, player: p, surface: surface.ID, sub: sub.ID, act: act}
	groups := []*protobuf.GROUPINFO_P11{
		{Id: proto.Uint32(1), ShipList: []uint32{f.surface}},
		{Id: proto.Uint32(11), ShipList: []uint32{f.sub}},
	}
	if err := g.handleEditActivityFleet(f.client, &protobuf.CS_11204{ActivityId: proto.Uint32(act), GroupList: groups}); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f bossSingleFixture) beginReq(expedition uint32, ships ...uint32) *protobuf.CS_40001 {
	return &protobuf.CS_40001{System: proto.Uint32(systemBossSingle), Data: proto.Uint32(expedition), ShipIdList: ships}
}

// canBegin is whether the server lets the stage begin with the surface ship.
func (f bossSingleFixture) canBegin(t *testing.T, expedition uint32, ships ...uint32) bool {
	t.Helper()
	if len(ships) == 0 {
		ships = []uint32{f.surface}
	}
	err := f.g.checkBossSingleBegin(context.Background(), f.player.ID, f.beginReq(expedition, ships...), time.Now())
	if err != nil && !refused(err) {
		t.Fatal(err)
	}
	return err == nil
}

func (f bossSingleFixture) begin(t *testing.T, expedition uint32) {
	t.Helper()
	if err := f.g.handleBeginStage(f.client, f.beginReq(expedition, f.surface)); err != nil {
		t.Fatal(err)
	}
}

// fight is a battle of the stage the way the client sends it.
func (f bossSingleFixture) fight(t *testing.T, expedition, score uint32) {
	t.Helper()
	f.begin(t, expedition)
	f.finish(t, expedition, score)
}

func (f bossSingleFixture) finish(t *testing.T, expedition, score uint32) {
	t.Helper()
	var stats []*protobuf.STATISTICSINFO
	for _, id := range []uint32{f.surface, f.sub} {
		stats = append(stats, &protobuf.STATISTICSINFO{ShipId: proto.Uint32(id), HpRest: proto.Uint32(9000), DamageCause: proto.Uint32(100)})
	}
	req := &protobuf.CS_40003{
		System: proto.Uint32(systemBossSingle), Data: proto.Uint32(expedition), Score: proto.Uint32(score),
		Statistics: stats, KillIdList: []uint32{1},
	}
	if err := f.g.handleFinishStage(f.client, req); err != nil {
		t.Fatal(err)
	}
}

func (f bossSingleFixture) kept(t *testing.T) bossSingleState {
	t.Helper()
	return readBossSingleState(state(t, f.g, f.player.ID, f.act), time.Now())
}

func (f bossSingleFixture) resource(t *testing.T, id uint32) uint32 {
	t.Helper()
	return resourceAmount(t, f.g, f.player.ID, id)
}

// every type 111 page has its stages in activity_single_enemy, and the clue
// map still reads only its own rows
func TestBossSingleDataIsWhole(t *testing.T) {
	fullManualFixture(t)
	pages := 0
	for id, config := range activityConfigs {
		if config.Type != activityTypeBossSingle {
			continue
		}
		pages++
		enemies := gamedata.IDs(config.ConfigData)
		if len(enemies) == 0 {
			t.Errorf("page %d has no stages", id)
		}
		for _, enemyID := range enemies {
			enemy, ok := bossSingleEnemies[enemyID]
			if !ok || enemy.ID != enemyID || enemy.ActivityType != bossSingleEnemyType {
				t.Errorf("page %d: stage %d is %+v (found %v)", id, enemyID, enemy, ok)
				continue
			}
			if enemy.PreChapter != 0 && !slices.Contains(enemies, enemy.PreChapter) {
				t.Errorf("page %d: stage %d's pre_chapter %d is not on the page", id, enemyID, enemy.PreChapter)
			}
			if _, known := expeditionTemplates[enemy.Expedition]; enemy.Expedition != 0 && !known {
				t.Errorf("page %d: stage %d's expedition %d is not in the table", id, enemyID, enemy.Expedition)
			}
		}
	}
	if pages != 5 {
		t.Fatalf("%d type 111 pages, want 5", pages)
	}
	for id, stage := range clueStages {
		if stage.ActivityType != clueStageActivityType {
			t.Errorf("the clue map reads stage %d of activity_type %d", id, stage.ActivityType)
		}
	}
}

// the rerun's 作战模式: stages unlock in order, a win is kept and pays the
// adventure exp (626) and, on 魔王城, the coins (625); 魔王城 once a day; a loss
// keeps and pays nothing
func TestBossSingleOtherworldRerun(t *testing.T) {
	f := newBossSingleFixture(t, bossSingleRerun)
	if f.canBegin(t, 1799002) {
		t.Fatal("中部据点 began before 西方据点 was won")
	}
	if f.canBegin(t, 1799001, 99999999) {
		t.Fatal("a ship outside the page's fleets began a stage")
	}
	if f.canBegin(t, 1929001) {
		t.Fatal("a stage of a closed page began")
	}
	oil := f.resource(t, uint32(ResourceOil))
	f.begin(t, 1799002) // refused through the request too: nothing spent
	if got := f.resource(t, uint32(ResourceOil)); got != oil {
		t.Fatalf("a refused 中部据点 spent oil %d -> %d", oil, got)
	}
	f.begin(t, 1799001)
	if got := f.resource(t, uint32(ResourceOil)); got >= oil {
		t.Fatalf("oil %d -> %d, the start cost nothing", oil, got)
	}
	f.finish(t, 1799001, scoreS)
	if !slices.Contains(f.kept(t).Pass, 1799001) {
		t.Fatalf("西方据点 not kept as won: %+v", f.kept(t))
	}
	if exp, coins := f.resource(t, singleEventExp), f.resource(t, singleEventCoin); exp != 30 || coins != 0 {
		t.Fatalf("西方据点 paid exp %d coins %d, want 30 and 0", exp, coins)
	}
	f.fight(t, 1799002, scoreS)
	f.fight(t, 1799003, scoreS)
	if exp := f.resource(t, singleEventExp); exp != 30+70+120 {
		t.Fatalf("exp %d after three strongholds, want 220", exp)
	}
	if !f.canBegin(t, 1799004) || !f.canBegin(t, 1799005) {
		t.Fatal("魔王城 / 巨龙巢穴 locked after 东方据点")
	}
	f.fight(t, 1799004, scoreS)
	if exp, coins := f.resource(t, singleEventExp), f.resource(t, singleEventCoin); exp != 220+450 || coins != 300 {
		t.Fatalf("魔王城 paid: exp %d coins %d, want 670 and 300", exp, coins)
	}
	if f.canBegin(t, 1799004) {
		t.Fatal("魔王城 began twice in a day")
	}
	info := activityPTInfo(t, f.g, f.player, bossSingleRerun)
	if got := info.GetData1List(); !slices.Equal(got, []uint32{0, 0, 0, 1, 0}) {
		t.Fatalf("data1_list %v, want [0 0 0 1 0]", got)
	}
	if got := info.GetData2List(); !slices.Equal(got, []uint32{1799001, 1799002, 1799003, 1799004}) {
		t.Fatalf("data2_list %v", got)
	}
	if info.StrData1 != nil {
		t.Fatalf("the raw state is on the wire: %q", info.GetStrData1())
	}
	// a lost battle keeps and pays nothing
	f.fight(t, 1799005, scoreC)
	if slices.Contains(f.kept(t).Pass, 1799005) || f.resource(t, singleEventExp) != 670 {
		t.Fatalf("a lost 巨龙巢穴 counted: %+v exp %d", f.kept(t), f.resource(t, singleEventExp))
	}
	// the next day 魔王城 can be won again
	row := state(t, f.g, f.player.ID, bossSingleRerun)
	kept := f.kept(t)
	kept.Day--
	kept.store(&row)
	if err := f.g.DB.SaveActivity(context.Background(), db.SaveActivityParams(row)); err != nil {
		t.Fatal(err)
	}
	if !f.canBegin(t, 1799004) {
		t.Fatal("魔王城 still spent on the next day")
	}
	if got := f.kept(t).Pass; len(got) != 4 {
		t.Fatalf("the won stages were lost with the day: %v", got)
	}
}

// a collab page: its stages unlock in order and pay nothing themselves, a win
// counts for its task page's task of the stage (sub_type 20, target the stage)
func TestBossSingleCollabTasks(t *testing.T) {
	f := newBossSingleFixture(t, bossSingleCollab)
	llTaskActivity(t, bossSingleCollabTasks) // after the fixture: it publishes the tables again
	if f.canBegin(t, 1929003) {
		t.Fatal("ABRS-3 began before ABRS-2 was won")
	}
	f.fight(t, 1929001, scoreS)
	if progress, ok := llTaskProgress(t, f.g, f.player.ID, bossSingleCollabTasks, 23841); !ok || progress != 1 {
		t.Fatalf("task 23841 progress %d (listed %v), want 1", progress, ok)
	}
	if progress, _ := llTaskProgress(t, f.g, f.player.ID, bossSingleCollabTasks, 23842); progress != 0 {
		t.Fatalf("task 23842 counted ABRS-1: %d", progress)
	}
	if f.resource(t, singleEventExp) != 0 || f.resource(t, singleEventCoin) != 0 {
		t.Fatal("a collab stage paid the Otherworld's resources")
	}
	if !f.canBegin(t, 1929002) || f.canBegin(t, 1929003) {
		t.Fatal("ABRS-2 should be open and ABRS-3 still locked")
	}
}
