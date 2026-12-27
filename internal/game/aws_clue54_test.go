package game

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 54 (2026-12-09): 5871 深谷来信, the clue map (activityclue.go).

const clueActivity = 5871
const clueTaskActivity = 5877

type clueFixture struct {
	g       *Game
	client  *connection.Client
	player  db.Commander
	surface uint32
	sub     uint32
}

func newClueFixture(t *testing.T) clueFixture {
	t.Helper()
	g, p, surface, sub, _ := submarineFixture(t)
	openForTest(t, clueActivity)
	setClueRun(p.ID, nil)
	t.Cleanup(func() { setClueRun(p.ID, nil) })
	f := clueFixture{g: g, client: &connection.Client{CommanderID: p.ID}, player: p, surface: surface.ID, sub: sub.ID}
	groups := []*protobuf.GROUPINFO_P11{
		{Id: proto.Uint32(1), ShipList: []uint32{f.surface}},
		{Id: proto.Uint32(101), ShipList: []uint32{f.sub}},
	}
	if err := g.handleEditActivityFleet(f.client, &protobuf.CS_11204{ActivityId: proto.Uint32(clueActivity), GroupList: groups}); err != nil {
		t.Fatal(err)
	}
	return f
}

// openClueTasks runs the clue task activity (5877) for the test.
func openClueTasks(t *testing.T) {
	t.Helper()
	original := taskActivities
	open := openForTest(t, clueTaskActivity)
	next := slices.Clone(original)
	found := false
	for i := range next {
		if next[i].ID == clueTaskActivity {
			next[i], found = open, true
		}
	}
	if !found {
		t.Fatal("5877 is not a task activity")
	}
	taskActivities = next
	t.Cleanup(func() { taskActivities = original })
}

func (f clueFixture) begin(t *testing.T, expedition uint32, strategies []uint32, ships ...uint32) {
	t.Helper()
	req := &protobuf.CS_40001{System: proto.Uint32(systemBossSingleVariable), Data: proto.Uint32(expedition), Data2: strategies, ShipIdList: ships}
	if err := f.g.handleBeginStage(f.client, req); err != nil {
		t.Fatal(err)
	}
}

func (f clueFixture) finish(t *testing.T, expedition, score, extra uint32, ships ...uint32) {
	t.Helper()
	var stats []*protobuf.STATISTICSINFO
	for _, id := range ships {
		stats = append(stats, &protobuf.STATISTICSINFO{ShipId: proto.Uint32(id), HpRest: proto.Uint32(9000), DamageCause: proto.Uint32(100)})
	}
	req := &protobuf.CS_40003{
		System: proto.Uint32(systemBossSingleVariable), Data: proto.Uint32(expedition), Score: proto.Uint32(score),
		Statistics: stats, KillIdList: []uint32{1}, ExtraParam: proto.Uint32(extra),
	}
	if err := f.g.handleFinishStage(f.client, req); err != nil {
		t.Fatal(err)
	}
}

// fight is a won (or lost) battle of the stage, the way the client sends it.
func (f clueFixture) fight(t *testing.T, stage clueStage, strategies []uint32, score, extra uint32) {
	t.Helper()
	f.begin(t, stage.Expedition, strategies, f.surface)
	if run := clueRunOf(f.player.ID); run == nil || !run.begun {
		t.Fatalf("the battle of stage %d did not begin", stage.ID)
	}
	f.finish(t, stage.Expedition, score, extra, f.surface, f.sub)
}

func (f clueFixture) item(t *testing.T, id uint32) uint32 {
	t.Helper()
	rows, err := f.g.DB.ListItems(context.Background(), f.player.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ItemID == id {
			return row.Count
		}
	}
	return 0
}

// archive is the 病院档案 the player holds: the resource 481 (not the item
// 65562 the stage's award_display shows)
func (f clueFixture) archive(t *testing.T) uint32 {
	t.Helper()
	return resourceAmount(t, f.g, f.player.ID, clueArchiveResource)
}

func (f clueFixture) giveBadges(t *testing.T, n uint32) {
	t.Helper()
	if _, _, err := f.g.commit(context.Background(), f.player.ID, func(tx *Tx) error {
		return tx.grantDrops([]*protobuf.DROPINFO{dropInfo(dropTypeVItem, clueTicket, n)})
	}); err != nil {
		t.Fatal(err)
	}
}

func (f clueFixture) passed(t *testing.T) []uint32 {
	t.Helper()
	return readClueState(state(t, f.g, f.player.ID, clueActivity)).Pass
}

// the data the page stands on is there, whole
func TestClueDataIsWhole(t *testing.T) {
	fullManualFixture(t)
	if len(clueStages) != 13 {
		t.Fatalf("%d clue stages, want 13", len(clueStages))
	}
	// Other activities also use strategy_data_template. Count the strategies
	// referenced by the clue stages, including ones shared across stages once.
	used := make(map[uint32]bool)
	for id, stage := range clueStages {
		if stage.ID != id || stage.ActivityType != clueStageActivityType || stage.StrategyNum == 0 || len(stage.Strategies) < int(stage.StrategyNum) {
			t.Errorf("stage %d: %+v", id, stage)
		}
		if _, ok := expeditionTemplates[stage.Expedition]; !ok {
			t.Errorf("stage %d: expedition %d is not in the table", id, stage.Expedition)
		}
		if len(clueAwards(stage, 0)) == 0 {
			t.Errorf("stage %d pays nothing", id)
		}
		for _, s := range stage.Strategies {
			used[s] = true
			if _, ok := clueStrategies[s]; !ok {
				t.Errorf("stage %d: strategy %d is not in the table", id, s)
			}
		}
	}
	if len(used) != 20 {
		t.Fatalf("clue stages reference %d strategies, want 20", len(used))
	}
	// the activity lists exactly these stages, and its tasks are all known
	config := activityConfigs[clueActivity]
	if config.Type != activityTypeBossSingleVariable {
		t.Fatalf("5871 is type %d", config.Type)
	}
	if got := slicesIDs(config); len(got) != 13 {
		t.Fatalf("5871 lists %d stages", len(got))
	}
	stages9006, chains := 0, 0
	for _, id := range activityConfigs[clueTaskActivity].tasks {
		task, ok := taskConfigs[id]
		if !ok {
			t.Fatalf("clue task %d has no row", id)
		}
		switch task.SubType {
		case taskSubClueStage:
			stages9006++
			for _, stageID := range task.target.ids {
				if _, ok := clueStages[stageID]; !ok {
					t.Errorf("task %d names stage %d", id, stageID)
				}
			}
		case taskSubCruiseWeek:
			chains++
		default:
			t.Errorf("task %d has sub_type %d", id, task.SubType)
		}
	}
	if stages9006 != 105 || chains != 49 {
		t.Fatalf("clue tasks: %d of 9006 and %d of 90, want 105 and 49", stages9006, chains)
	}
}

func TestClueStageRoundPaysAndKeepsTheWin(t *testing.T) {
	f := newClueFixture(t)
	stage := clueStages[2001]
	picked := []uint32{201301, 201302}
	// refused: too many strategies, one the stage lacks, a ship that is not in the fleet, no ships
	f.begin(t, stage.Expedition, []uint32{201301, 201302, 201303}, f.surface)
	f.begin(t, stage.Expedition, []uint32{201308}, f.surface)
	f.begin(t, stage.Expedition, []uint32{201301, 201301}, f.surface)
	f.begin(t, stage.Expedition, picked, addManualFixtureShip(t, f.g, f.player.ID, 30).ID)
	f.begin(t, stage.Expedition, picked)
	f.begin(t, 12345, picked, f.surface)
	if run := clueRunOf(f.player.ID); run != nil {
		t.Fatalf("a refused request began a battle: %+v", run)
	}
	// a stage of an activity that is not running is refused too
	original := activityConfigs[clueActivity]
	closed := original
	closed.Time.Always = false
	activityConfigs[clueActivity] = closed
	f.begin(t, stage.Expedition, picked, f.surface)
	activityConfigs[clueActivity] = original
	if run := clueRunOf(f.player.ID); run != nil {
		t.Fatalf("a closed activity's stage began: %+v", run)
	}

	f.fight(t, stage, picked, scoreS, 0)
	if run := clueRunOf(f.player.ID); run != nil {
		t.Fatalf("the round is still there after 40003: %+v", run)
	}
	if got := f.passed(t); !slices.Equal(got, []uint32{stage.Expedition}) {
		t.Fatalf("stages won %v, want [%d]", got, stage.Expedition)
	}
	// 病院档案: the wiki's 30 of a noon stage + 5% of it per picked strategy (2 picked: 33), 补丁 69
	if got := f.archive(t); got != 33 {
		t.Fatalf("病院档案 %d, want 33", got)
	}
	if got := f.item(t, clueArchive); got != 0 {
		t.Fatalf("the item 65562 was paid (%d): the archive is the resource 481", got)
	}
	info := activityPTInfo(t, f.g, f.player, clueActivity)
	if !slices.Equal(info.GetData2List(), []uint32{stage.Expedition}) || info.StrData1 != nil {
		t.Fatalf("SC_11200: data2_list %v str_data1 %v", info.GetData2List(), info.StrData1)
	}
	// the same stage again pays again and is listed once
	f.fight(t, stage, nil, scoreS, 0)
	if got := f.archive(t); got != 33+30 {
		t.Fatalf("病院档案 %d after the second win, want 63", got)
	}
	if got := f.passed(t); len(got) != 1 {
		t.Fatalf("stages won %v", got)
	}
	// a lost battle pays and records nothing
	other := clueStages[2002]
	f.fight(t, other, nil, scoreC, 0)
	if f.archive(t) != 63 || len(f.passed(t)) != 1 {
		t.Fatalf("a lost battle paid or was kept: 病院档案 %d, won %v", f.archive(t), f.passed(t))
	}
	// a finish with no battle begun is refused (nothing changes)
	f.finish(t, other.Expedition, scoreS, 0, f.surface)
	if f.archive(t) != 63 {
		t.Fatal("a finish without a begin paid")
	}
}

func TestClueBadgeIsTakenButDoesNotDoubleTheESPStage(t *testing.T) {
	f := newClueFixture(t)
	stage := clueStages[2013]
	if stage.Type != clueStageSP || stage.EnterCost != clueTicket {
		t.Fatalf("2013: %+v", stage)
	}
	if got := activityPTInfo(t, f.g, f.player, clueActivity).GetData1(); got != 0 {
		t.Fatalf("data1 %d with no badge", got)
	}
	// asking for a badge with none held: fought without one
	f.fight(t, stage, []uint32{201301}, scoreS, 1)
	if got := f.archive(t); got != 157 { // the wiki's 150 + 5% of it for the one strategy, truncated
		t.Fatalf("no badge held: 病院档案 %d, want 157", got)
	}
	f.giveBadges(t, 2)
	if got := activityPTInfo(t, f.g, f.player, clueActivity).GetData1(); got != 2 {
		t.Fatalf("data1 %d with 2 badges", got)
	}
	f.fight(t, stage, []uint32{201301}, scoreS, 1)
	if got := f.archive(t); got != 157+157 { // the badge pays the same, not twice
		t.Fatalf("with a badge: 病院档案 %d, want 314", got)
	}
	if got := state(t, f.g, f.player.ID, clueActivity).Data1; got != 1 {
		t.Fatalf("%d badges left, want 1", got)
	}
	// not asked for: kept
	f.fight(t, stage, nil, scoreS, 0)
	if got := state(t, f.g, f.player.ID, clueActivity).Data1; got != 1 {
		t.Fatalf("a battle without the badge took it: %d left", got)
	}
	// a lost battle does not take it
	f.fight(t, stage, nil, scoreC, 1)
	if got := state(t, f.g, f.player.ID, clueActivity).Data1; got != 1 {
		t.Fatalf("a lost battle took the badge: %d left", got)
	}
	// a normal stage never takes one
	f.fight(t, clueStages[2001], nil, scoreS, 1)
	if got := state(t, f.g, f.player.ID, clueActivity).Data1; got != 1 {
		t.Fatalf("a normal stage took the badge: %d left", got)
	}
}

// 补丁 69: the wiki's 病院档案获取表: 30 / 70 / 120 for noon / dusk / night, 150
// for the ESP stage, +5% of it per picked strategy
func TestClueArchivePaysTheWikiTable(t *testing.T) {
	fullManualFixture(t)
	archive := func(stage clueStage, strategies int) (total uint32, others int) {
		for _, drop := range clueAwards(stage, strategies) {
			if drop.GetType() == dropTypeResource && drop.GetId() == clueArchiveResource {
				total += drop.GetNumber()
			} else {
				others++
			}
		}
		return total, others
	}
	want := map[uint32]uint32{1: 30, 2: 70, 3: 120, 4: 150}
	seen := map[uint32]int{}
	for _, stage := range clueStages {
		got, _ := archive(stage, 0)
		if got == 0 {
			continue
		}
		if got != want[stage.Type] {
			t.Fatalf("stage %d (type %d) pays %d, want %d", stage.ID, stage.Type, got, want[stage.Type])
		}
		seen[stage.Type]++
		// 2 picked: +10% (the whole number below), 1 picked: +5%
		if two, _ := archive(stage, 2); two != want[stage.Type]*110/100 {
			t.Fatalf("stage %d with 2 strategies pays %d, want %d", stage.ID, two, want[stage.Type]*110/100)
		}
	}
	// 12 stages of the four buildings (4 of each type 1-3) and the one ESP stage
	if seen[1] != 4 || seen[2] != 4 || seen[3] != 4 || seen[4] != 1 {
		t.Fatalf("stages that pay the archive, by type: %v, want 4 4 4 1", seen)
	}
	if one, _ := archive(clueStages[2013], 1); one != 157 {
		t.Fatalf("ESP with 1 strategy pays %d, want 157", one)
	}
	if two, _ := archive(clueStages[2010], 2); two != 132 {
		t.Fatalf("a night stage with 2 strategies pays %d, want 132", two)
	}
	// a type the table lacks pays no archive, and nothing else changes
	stage := clueStages[2001]
	_, others := archive(stage, 0)
	stage.Type = 9
	if got, rest := archive(stage, 0); got != 0 || rest != others {
		t.Fatalf("a type 9 stage pays %d archive and %d other items, want 0 and %d", got, rest, others)
	}
	for _, drop := range clueAwards(stage, 0) {
		if drop.GetId() == clueArchiveResource {
			t.Fatalf("a type 9 stage has an archive entry: %v", drop)
		}
	}
}

func clueTaskProgress(t *testing.T, f clueFixture, id uint32) (uint32, bool) {
	t.Helper()
	lists, err := f.g.activityTaskLists(context.Background(), f.g.DB.Queries, f.player.ID, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, activity := range lists {
		if activity.id != clueTaskActivity {
			continue
		}
		for _, task := range activity.tasks {
			if task.taskID == id {
				return task.progress, true
			}
		}
	}
	return 0, false
}

// a 9006 task counts the battles won at its stages with its strategies picked
func TestClueTaskCountsTheStageWithItsStrategies(t *testing.T) {
	f := newClueFixture(t)
	openClueTasks(t)
	var task taskConfig
	var taskID uint32
	var stage clueStage
	for _, id := range activityConfigs[clueTaskActivity].tasks {
		config := taskConfigs[id]
		if config.SubType != taskSubClueStage {
			continue
		}
		need := slicesIDsRaw(config.TargetID2)
		if len(need) == 0 || (taskID != 0 && config.TargetNum >= task.TargetNum) {
			continue
		}
		for _, stageID := range config.target.ids {
			row := clueStages[stageID]
			if int(row.StrategyNum) >= len(need) && containsAll(row.Strategies, need) {
				task, taskID, stage = config, id, row
				break
			}
		}
	}
	if taskID == 0 {
		t.Fatal("no 9006 task with strategies a stage allows")
	}
	need := slicesIDsRaw(task.TargetID2)
	t.Logf("task %d: stage %d with %v, %d times", taskID, stage.ID, need, task.TargetNum)
	if got, ok := clueTaskProgress(t, f, taskID); !ok || got != 0 {
		t.Fatalf("task %d starts at %d (listed %v)", taskID, got, ok)
	}
	// the right stage without the strategies, and a lost battle with them: nothing
	f.fight(t, stage, nil, scoreS, 0)
	f.fight(t, stage, need, scoreC, 0)
	if got, _ := clueTaskProgress(t, f, taskID); got != 0 {
		t.Fatalf("progress %d after battles that do not count", got)
	}
	f.fight(t, stage, need, scoreS, 0)
	if got, _ := clueTaskProgress(t, f, taskID); got != 1 {
		t.Fatalf("progress %d after a counting win, want 1", got)
	}
	// a stage the task does not name does not count
	for id, other := range clueStages {
		if !slices.Contains(task.target.ids, id) && containsAll(other.Strategies, need) && int(other.StrategyNum) >= len(need) {
			f.fight(t, other, need, scoreS, 0)
			if got, _ := clueTaskProgress(t, f, taskID); got != 1 {
				t.Fatalf("a battle at stage %d counted: %d", id, got)
			}
			break
		}
	}
}

func containsAll(have, need []uint32) bool {
	for _, id := range need {
		if !slices.Contains(have, id) {
			return false
		}
	}
	return true
}

func slicesIDsRaw(raw json.RawMessage) []uint32 {
	return gamedata.IDs(raw)
}

// a sub_type 90 task counts the tasks of its list that were claimed, and the
// claim pushes the new count (the cruise pass's weeks work the same way)
func TestClueChainTaskCountsClaimedTasks(t *testing.T) {
	f := newClueFixture(t)
	openClueTasks(t)
	const chain = 21641 // target_id 21573, 21574, 21575; 3 of them
	config := taskConfigs[chain]
	if config.SubType != taskSubCruiseWeek || !slices.Equal(config.target.ids, []uint32{21573, 21574, 21575}) || config.TargetNum != 3 {
		t.Fatalf("21641 is not what the test expects: %+v", config)
	}
	if got, ok := clueTaskProgress(t, f, chain); !ok || got != 0 {
		t.Fatalf("21641 starts at %d (listed %v)", got, ok)
	}
	ctx := context.Background()
	for i, id := range config.target.ids {
		target := taskConfigs[id]
		if _, _, err := f.g.commit(ctx, f.player.ID, func(tx *Tx) error {
			return tx.SetActivityTaskProgress(ctx, db.SetActivityTaskProgressParams{CommanderID: f.player.ID, ActID: clueTaskActivity, TaskID: id, Progress: target.TargetNum})
		}); err != nil {
			t.Fatal(err)
		}
		req := &protobuf.CS_20205{ActId: proto.Uint32(clueTaskActivity), TaskIds: []uint32{id}}
		if err := f.g.handleSubmitActivityTasks(f.client, req); err != nil {
			t.Fatal(err)
		}
		if got, _ := clueTaskProgress(t, f, chain); got != uint32(i+1) {
			t.Fatalf("after claiming %d tasks 21641 is at %d", i+1, got)
		}
	}
	// claiming one twice does not count twice
	req := &protobuf.CS_20205{ActId: proto.Uint32(clueTaskActivity), TaskIds: []uint32{config.target.ids[0]}}
	if err := f.g.handleSubmitActivityTasks(f.client, req); err != nil {
		t.Fatal(err)
	}
	if got, _ := clueTaskProgress(t, f, chain); got != 3 {
		t.Fatalf("21641 at %d after a second claim", got)
	}
}
