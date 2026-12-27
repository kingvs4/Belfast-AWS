package game

import (
	"context"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/logger"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 54 (2026-12-09): ACTIVITY_TYPE_BOSSSINGLE_VARIABLE (123, 5871 深谷来信),
// the clue map of the 2025 hospital event: 13 stages (T1-T4 in three tiers and
// the ESP one) fought with up to strategy_num of the stage's strategies picked
// ("buffs", the player's own handicaps), and 154 clue tasks (5877) counting
// them.
//
// Client, static (ClueMapScene, ClueBuffSelectLayer/Mediator,
// BattleGateBossSingleVariable, BossSingleVariableActivity, activity_single_enemy
// rows of activity_type 2): the stage is the row's expedition_id, the fleet one
// of the activity's saved fleets (CS_11204, ids 1..13, the submarine one +100).
//
//	CS_40001 system 17 {data expedition, ship_id_list, data2 [strategy ids]} -> SC_40002 {key}
//	CS_40003 system 17 {data expedition, score, statistics, extra_param 1 when
//	  the ESP stage was fought with a badge} -> SC_40004
//
// On a win the client adds the expedition to data2_list (BossSingleVariableActivity
// :AddPassStage) and, with a badge used, takes one from data1. The badge (item
// 65561) is a virtual item of virtual_type 101 with link_id 5871: Drop's case
// 101 adds it to the data1 of its link activity (island_draw.go does the same
// for the island's tickets), so data1 of 5871 is the one place it is kept; a
// badge a reward gives lands there through grantDrops. The task page 5872 and the PT page 5873 are other
// activities; the clue tasks 5877 are task_data_template type 26: sub_type 9006
// (win a stage of target_id, with every strategy of target_id_2 picked,
// target_num times) and sub_type 90 (finish target_num of the tasks in
// target_id, the cruise pass's week tasks count the same way: cruisept.go).
//
// 补丁 69 (2026-12-10): what a won stage pays of the 病院档案 (65562) is the
// wiki's own table (page 碧蓝海事局深谷来信活动专题, 病院档案获取表, read from the
// page's HTML): every defeated flagship pays 30 / 70 / 120 at noon / dusk /
// night in the four buildings (住院大楼 疗养中心 后勤中心 研究中心; stage type 1 /
// 2 / 3) and 150 in the 诊疗中心 (the ESP stage, type 4: "三档都150"). The page
// says nothing of a doubled prize for the badge: it is the key to the ESP stage
// ("通过每日活动任务获取天狐集团徽章以挑战诊疗中心"), so the badge no longer
// doubles what is paid (补丁 54 had it do so, self-made). The "+5% per picked
// strategy" is the client's own text (ClueBuffSelectLayer); the page agrees that
// using the investigation contents pays extra and gives no number: kept,
// truncated to a whole number.
//
// The 病院档案 is the player's resource 481 (player_resource "fulankelin_pt",
// whose itemid 65562 is only its icon; the page 5872's daily tasks pay [1, 481,
// 100/150], the same way the crumbs of 5691 are resource 441, 补丁 63). 补丁 54
// paid the item 65562 into the bag; it is paid as the resource now. award_display
// lists it as the item 65562, which is how the stage's rows are recognised.
//
// Still self-made, logged in notes\自拟数值登记.md: the counts of the other items
// award_display shows (the page names none of them): each is paid "type" times.
// 9006's meaning is read from the task fields and the page's texts.

const (
	systemBossSingleVariable = 17
	clueTicket               = 65561 // 天狐集团徽章 (virtual, link_id 5871)
	clueArchive              = 65562 // 病院档案 as award_display lists it (the icon of the resource)
	clueArchiveResource      = 481   // player_resource fulankelin_pt: the 病院档案 itself
	clueBoostPercent         = 5     // per picked strategy (ClueBuffSelectLayer: "+5%")
	clueStageActivityType    = 2     // activity_single_enemy.activity_type of this page
	clueStageSP              = 4     // the ESP stage's type
	taskSubClueStage         = 9006
)

// activity_single_enemy row (activity_type 2)
type clueStage struct {
	ID           uint32   `json:"id"`
	Type         uint32   `json:"type"`
	Expedition   uint32   `json:"expedition_id"`
	Strategies   []uint32 `json:"strategy_id"`
	StrategyNum  uint32   `json:"strategy_num"`
	PreChapter   uint32   `json:"pre_chapter"`
	EnterCost    uint32   `json:"enter_cost"`
	UseOilLimit  []uint32 `json:"use_oil_limit"`
	ActivityType uint32   `json:"activity_type"`
}

// strategy_data_template row
type clueStrategy struct {
	ID     uint32 `json:"id"`
	BuffID uint32 `json:"buff_id"`
}

var (
	clueStages     map[uint32]clueStage
	clueStrategies map[uint32]clueStrategy
)

func loadClueData() error {
	if err := gamedata.LoadAll(
		gamedata.Load("activity_single_enemy", &clueStages),
		gamedata.Load("strategy_data_template", &clueStrategies),
	); err != nil {
		return err
	}
	// 补丁 84: the table also holds the single boss pages' rows (activity_type
	// 1, activitybosssingle.go); the clue map keeps its own
	for id, stage := range clueStages {
		if stage.ActivityType != clueStageActivityType {
			delete(clueStages, id)
		}
	}
	return nil
}

// clueState is what the activity row keeps (str_data1): the expeditions won
// (wire data2_list).
type clueState struct {
	Pass []uint32 `json:"pass"`
}

func readClueState(state db.CommanderActivity) clueState {
	var kept clueState
	if state.StrData1 != "" {
		_ = json.Unmarshal([]byte(state.StrData1), &kept)
	}
	return kept
}

func (s clueState) cleared(expedition uint32) bool {
	return slices.Contains(s.Pass, expedition)
}

// clueInfo projects the won stages into SC_11200 and keeps the raw state off
// the wire.
func clueInfo(info *protobuf.ACTIVITYINFO, config activityConfig, state db.CommanderActivity) {
	if config.Type != activityTypeBossSingleVariable {
		return
	}
	info.StrData1 = nil
	pass := slices.Clone(readClueState(state).Pass)
	slices.Sort(pass)
	info.Data2List = pass
}

// clueActivityOf is the running type 123 activity that has the stage fought
// with expedition, and the stage.
func clueActivityOf(expedition uint32, now time.Time) (activityConfig, clueStage, bool) {
	var found activityConfig
	var stage clueStage
	var ok bool
	for _, config := range activitySnapshot().configs {
		if config.Type != activityTypeBossSingleVariable || !config.Time.Open(now) {
			continue
		}
		for _, id := range gamedata.IDs(config.ConfigData) {
			row, has := clueStages[id]
			if has && row.ActivityType == clueStageActivityType && row.Expedition == expedition && (!ok || config.ID < found.ID) {
				found, stage, ok = config, row, true
			}
		}
	}
	return found, stage, ok
}

// clueRun is a commander's battle in progress. It lives in memory only.
type clueRun struct {
	activity   uint32
	stage      clueStage
	strategies []uint32
	allowed    map[uint32]bool // the ships of the activity's saved fleets
	ships      []uint32        // the surface ships that began the battle
	startOil   uint32
	begun      bool
}

var clueRuns = struct {
	sync.Mutex
	byCommander map[uint32]*clueRun
}{byCommander: map[uint32]*clueRun{}}

func clueRunOf(commander uint32) *clueRun {
	clueRuns.Lock()
	defer clueRuns.Unlock()
	return clueRuns.byCommander[commander]
}

func setClueRun(commander uint32, run *clueRun) {
	clueRuns.Lock()
	defer clueRuns.Unlock()
	if run == nil {
		delete(clueRuns.byCommander, commander)
		return
	}
	clueRuns.byCommander[commander] = run
}

// clueFleetShips are the ships of the activity's saved fleets.
func clueFleetShips(ctx context.Context, queries *db.Queries, commanderID, activity uint32) (map[uint32]bool, error) {
	rows, err := queries.ListActivityFleetShips(ctx, commanderID)
	if err != nil {
		return nil, err
	}
	ships := map[uint32]bool{}
	for _, row := range rows {
		if row.ActivityID == activity {
			ships[row.ShipID] = true
		}
	}
	return ships, nil
}

// validStrategies is whether picked is at most strategy_num distinct strategies
// of the stage.
func (stage clueStage) validStrategies(picked []uint32) bool {
	if uint32(len(picked)) > stage.StrategyNum {
		return false
	}
	seen := map[uint32]bool{}
	for _, id := range picked {
		if seen[id] || !slices.Contains(stage.Strategies, id) {
			return false
		}
		if _, known := clueStrategies[id]; !known {
			return false
		}
		seen[id] = true
	}
	return true
}

// clueArchiveByType is the wiki's 病院档案获取表, what a defeated flagship pays
// by the stage's type: noon 30, dusk 70, night 120, the 诊疗中心 (ESP) 150.
var clueArchiveByType = map[uint32]uint32{1: 30, 2: 70, 3: 120, clueStageSP: 150}

// clueAwards is what a won stage pays: the items award_display shows, as the
// client shows them (type 2): storableDrop, the narrow filter of the task
// lines, does not know them, and is not used. The 病院档案 among them is paid as
// the resource 481: the wiki's number (clueArchiveByType) plus 5% of it per
// picked strategy; a stage whose type the table lacks pays no archive. The
// badge changes nothing here. The counts of the other items are self-made (see the
// note on the file).
func clueAwards(stage clueStage, strategies int) []*protobuf.DROPINFO {
	var shown [][]uint32
	if json.Unmarshal(expeditionTemplates[stage.Expedition].AwardDisplay, &shown) != nil {
		return nil
	}
	var awards []*protobuf.DROPINFO
	for _, drop := range shown {
		if len(drop) < 2 || drop[0] == 0 || drop[1] == 0 {
			continue
		}
		if drop[1] == clueArchive {
			if base, known := clueArchiveByType[stage.Type]; known {
				awards = append(awards, dropInfo(dropTypeResource, clueArchiveResource, base*(100+clueBoostPercent*uint32(strategies))/100))
			}
			continue
		}
		awards = append(awards, dropInfo(drop[0], drop[1], stage.Type))
	}
	return awards
}

// beginClue is CS_40001 system 17: a stage of the clue map. The fleet spends
// its start oil and morale as in a daily stage.
func (game *Game) beginClue(client *connection.Client, req *protobuf.CS_40001) error {
	ctx := context.Background()
	deny := func(err error) error { return client.Send(&protobuf.SC_40002{Result: result(err)}) }
	config, stage, ok := clueActivityOf(req.GetData(), time.Now())
	ships := req.GetShipIdList()
	if !ok || len(ships) == 0 || len(slices.Compact(slices.Sorted(slices.Values(ships)))) != len(ships) || !stage.validStrategies(req.GetData2()) {
		return deny(errRefused)
	}
	state, err := activityState(ctx, game.DB.Queries, client.CommanderID, config)
	if err != nil {
		return err
	}
	if stage.PreChapter != 0 {
		if pre, known := clueStages[stage.PreChapter]; !known || !readClueState(state).cleared(pre.Expedition) {
			return deny(errRefused)
		}
	}
	allowed, err := clueFleetShips(ctx, game.DB.Queries, client.CommanderID, config.ID)
	if err != nil {
		return err
	}
	for _, id := range ships {
		if !allowed[id] {
			return deny(errRefused)
		}
	}
	byID, err := shipsByID(ctx, game.DB.Queries, client.CommanderID, ships)
	if err != nil {
		return err
	}
	if len(byID) != len(ships) {
		return deny(errRefused)
	}
	start := battleStartOil(byID)
	err = game.tx(ctx, client, func(tx *Tx) error {
		if err := tx.SpendResource(ResourceOil, start); err != nil {
			return err
		}
		for _, ship := range byID {
			ship.Energy -= min(ship.Energy, battleConsumeEnergy)
			if err := saveShipBattleState(ctx, tx.Queries, ship); err != nil {
				return err
			}
		}
		return nil
	})
	if errors.Is(err, ErrNotEnough) || refused(err) {
		return deny(errRefused)
	}
	if err != nil {
		return err
	}
	setClueRun(client.CommanderID, &clueRun{
		activity: config.ID, stage: stage, strategies: slices.Clone(req.GetData2()), allowed: allowed,
		ships: slices.Clone(ships), startOil: start, begun: true,
	})
	return client.Send(&protobuf.SC_40002{Result: result(nil), Key: proto.Uint32(rand.Uint32N(10000))})
}

// finishClue is CS_40003 system 17: the battle's ships get exp (and, on a win,
// affinity and the commander exp), a win pays the stage, records it and counts
// for the clue tasks and the tasks of battles won.
func (game *Game) finishClue(client *connection.Client, req *protobuf.CS_40003) error {
	ctx, now := context.Background(), time.Now()
	deny := func(err error) error { return client.Send(&protobuf.SC_40004{Result: result(err)}) }
	run := clueRunOf(client.CommanderID)
	if run == nil || !run.begun || req.GetData() != run.stage.Expedition || len(req.GetStatistics()) == 0 {
		return deny(errRefused)
	}
	expedition, known := expeditionTemplates[req.GetData()]
	if !known {
		return deny(errRefused)
	}
	statShips := make([]uint32, len(req.GetStatistics()))
	for i, stat := range req.GetStatistics() {
		statShips[i] = stat.GetShipId()
		if !run.allowed[statShips[i]] {
			return deny(errRefused)
		}
	}
	byID, err := shipsByID(ctx, game.DB.Queries, client.CommanderID, statShips)
	if err != nil {
		return err
	}
	commander, err := game.DB.GetCommander(ctx, client.CommanderID)
	if err != nil {
		return err
	}
	score := min(req.GetScore(), scoreS)
	win := score > scoreC
	mvp := battleMVP(req.GetStatistics(), byID)
	flagship := uint32(0)
	if first := statShips[0]; slices.Contains(run.ships, first) {
		flagship = first
	}
	ships := settleBattleShips(req.GetStatistics(), byID, func(ship db.Ship) uint32 {
		return shipBattleExp(expedition, 1, score, ship, ship.ID == flagship, ship.ID == mvp)
	}, win, flagship, mvp)
	reply := &protobuf.SC_40004{
		Result:      result(nil),
		Mvp:         proto.Uint32(mvp),
		ShipExpList: ships.exps,
		PlayerExp:   proto.Uint32(playerBattleExp(expedition, score, uint32(len(ships.updated)), commander.Level)),
	}
	badge := req.GetExtraParam() == 1 && run.stage.Type >= clueStageSP
	err = game.tx(ctx, client, func(tx *Tx) error {
		tx.event(ships.events...)
		if win {
			tx.event(TaskEvent{SubType: TaskSubWin, Count: 1})
			if score >= scoreA {
				tx.event(TaskEvent{SubType: TaskSubWinA, Count: 1})
			}
			if score >= scoreS {
				tx.event(TaskEvent{SubType: TaskSubWinS, Count: 1})
			}
			tx.event(TaskEvent{SubType: taskSubClueStage, Target: run.stage.ID, Count: 1, Strategies: run.strategies})
		}
		if ships.techLevel {
			tx.techPointsChanged()
		}
		for _, ship := range ships.updated {
			if err := saveShipBattleState(ctx, tx.Queries, ship); err != nil {
				return err
			}
		}
		if err := tx.addClassProficiency(ships.proficiency, now); err != nil {
			return err
		}
		if err := addCommanderExp(tx, reply.GetPlayerExp()); err != nil {
			return err
		}
		if !win {
			return nil
		}
		return tx.clueWon(run, byID, badge, reply)
	})
	if refused(err) {
		return deny(err)
	}
	if err != nil {
		return err
	}
	setClueRun(client.CommanderID, nil)
	return client.Send(reply)
}

// clueWon pays a won stage: the end oil of the fleet (held to use_oil_limit as
// the client's settlement does), the awards, the badge when used and held (one
// off data1), and keeps the stage as won.
func (tx *Tx) clueWon(run *clueRun, byID map[uint32]db.Ship, badge bool, reply *protobuf.SC_40004) error {
	surface, submarine := map[uint32]db.Ship{}, map[uint32]db.Ship{}
	for id, ship := range byID {
		if shipTeam(ship) == teamSubmarine {
			submarine[id] = ship
		} else {
			surface[id] = ship
		}
	}
	endOil := bossRushEndOil(run.stage.UseOilLimit, run.startOil, battleEndOil(surface), battleEndOil(submarine))
	if err := tx.SpendResource(ResourceOil, endOil); errors.Is(err, ErrNotEnough) {
		logger.WithFields("Clue", logger.FieldValue("oil", endOil)).Warn("not enough oil left for the end of a clue stage")
	} else if err != nil {
		return err
	}
	config, ok := activitySnapshot().configs[run.activity]
	if !ok {
		return errRefused
	}
	state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
	if err != nil {
		return err
	}
	badge = badge && state.Data1 > 0 // none held: fought without one
	reply.DropInfo = clueAwards(run.stage, len(run.strategies))
	if err := tx.grantDrops(reply.DropInfo); err != nil {
		return err
	}
	// read again: a reward may have changed the row (a badge among the drops)
	if state, err = activityState(tx.ctx, tx.Queries, tx.commanderID, config); err != nil {
		return err
	}
	changed := false
	if badge && state.Data1 > 0 {
		state.Data1--
		changed = true
	}
	if kept := readClueState(state); !kept.cleared(run.stage.Expedition) {
		kept.Pass = append(kept.Pass, run.stage.Expedition)
		slices.Sort(kept.Pass)
		data, err := json.Marshal(kept)
		if err != nil {
			return err
		}
		state.StrData1, changed = string(data), true
	}
	if !changed {
		return nil
	}
	return tx.SaveActivity(tx.ctx, db.SaveActivityParams(state))
}

// clueStrategiesMatch is whether a battle's picked strategies hold every one a
// 9006 task asks for (target_id_2; none asked: any battle counts).
func clueStrategiesMatch(taskID uint32, picked []uint32) bool {
	for _, id := range gamedata.IDs(taskConfigs[taskID].TargetID2) {
		if !slices.Contains(picked, id) {
			return false
		}
	}
	return true
}
