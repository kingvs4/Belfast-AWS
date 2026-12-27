package game

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// The boss battle event's own stages (ActivityBossActivity, type 52; the
// client's SYSTEM_ACT_BOSS battles, BattleGateActBoss). activitybosses.go
// shows the server-wide boss HP, which falls with the contribution PT
// (damage_resource) the commanders hold; these battles are where the PT
// come from.
//
// From the Lua (BattleGateActBoss, ActivityBossNormalUpdateCommand,
// ActivityBossExchangeTicketCommand, ZeroHourCommand, ActivityBossActivity):
//   - data1KeyValueList[1][stage] is the day's bonus drops left: every day
//     normal_expedition_drop_num (15 a stage); data1KeyValueList[2][stage]
//     the bonus bought with tickets. A win (score above C) takes one, the
//     bought ones first, from every stage of the stage's pool.
//   - CS_11202 cmd 1 arg1 stage trades one ticket (the config's ticket) for
//     one bought bonus of that stage.
//   - data1_list are the stages won once: their oil is capped
//     (IsOilLimit, use_oil_limit).
//   - battle_cost_template 8: oil, morale, ship and commander exp, no morale
//     loss on sinking.
//
// From the wiki (13 boss battle pages, e.g. 碧蓝海事局2024东煌春节活动专题):
// 简单 / 普通 / 困难 give a fixed 30 / 70 / 120 contribution PT a win
// (actBossStagePT), the 15 daily bonus raise the material drops only and
// "不影响贡献值的掉落". Not done: the bonus material drops (no table has
// them, the bonus is only counted), EX (its PT grow with the damage, a
// formula no source gives; refused as boss rush EX is), the SP stage
// (system 15) and the advanced challenge scores.

// systemActBoss is const.lua SYSTEM_ACT_BOSS
const systemActBoss = 8

// actBossStagePT is the contribution PT a won normal stage gives, by its
// place in normal_expedition (wiki: 简单 30、普通 70、困难 120).
var actBossStagePT = []uint32{30, 70, 120}

// actBossState is what a commander keeps of a boss battle in str_data1: the
// day's bonus used and the bonus bought, by stage.
type actBossState struct {
	Day     uint32            `json:"day"`
	Used    map[uint32]uint32 `json:"used,omitempty"`
	Tickets map[uint32]uint32 `json:"tickets,omitempty"`
}

func readActBossState(state db.CommanderActivity, now time.Time) actBossState {
	var kept actBossState
	if state.StrData1 != "" {
		_ = json.Unmarshal([]byte(state.StrData1), &kept)
	}
	if kept.Day != bossRushDay(now) {
		kept.Day, kept.Used = bossRushDay(now), nil // ZeroHourCommand refills the day's bonus
	}
	if kept.Used == nil {
		kept.Used = map[uint32]uint32{}
	}
	if kept.Tickets == nil {
		kept.Tickets = map[uint32]uint32{}
	}
	return kept
}

func (kept actBossState) store(state *db.CommanderActivity) {
	raw, _ := json.Marshal(kept)
	state.StrData1 = string(raw)
}

// actBossPool is a normal_expedition_drop_num entry: stages sharing a daily
// bonus count.
type actBossPool struct {
	stages []uint32
	count  uint32
}

func actBossPools(boss activityWorldBossConfig) []actBossPool {
	var raw [][]json.RawMessage
	if json.Unmarshal(boss.DropNum, &raw) != nil {
		return nil
	}
	var pools []actBossPool
	for _, entry := range raw {
		var pool actBossPool
		if len(entry) < 1 || json.Unmarshal(entry[0], &pool.stages) != nil {
			continue
		}
		if len(entry) > 1 {
			_ = json.Unmarshal(entry[1], &pool.count)
		}
		pools = append(pools, pool)
	}
	return pools
}

// actBossPoolOf is the pool stage is in (ActivityBossNormalUpdateCommand).
func actBossPoolOf(boss activityWorldBossConfig, stage uint32) (actBossPool, bool) {
	for _, pool := range actBossPools(boss) {
		if slices.Contains(pool.stages, stage) {
			return pool, true
		}
	}
	return actBossPool{}, false
}

// takeBonus takes one bonus of stage's pool, a bought one first
// (ActivityBossNormalUpdateCommand with num -1).
func (kept actBossState) takeBonus(boss activityWorldBossConfig, stage uint32) {
	pool, ok := actBossPoolOf(boss, stage)
	if !ok {
		return
	}
	for _, id := range pool.stages {
		if kept.Tickets[id] > 0 {
			kept.Tickets[id]--
		} else if kept.Used[id] < pool.count {
			kept.Used[id]++
		}
	}
}

// actBossOf is the running boss battle (for the commander) stage is a normal
// stage of, and its place in normal_expedition.
func (game *Game) actBossOf(ctx context.Context, commanderID, stage uint32, now time.Time) (activityConfig, activityWorldBossConfig, int, bool, error) {
	configs := activitySnapshot().configs
	for _, id := range slices.Sorted(maps.Keys(configs)) {
		config := configs[id]
		if config.Type != activityTypeBossBattleMark2 {
			continue
		}
		boss := activityWorldBossConfigs[config.ConfigID]
		index := slices.Index(boss.NormalExpedition, stage)
		if index < 0 || index >= len(actBossStagePT) {
			continue
		}
		config, open, err := game.commanderActivity(ctx, commanderID, id, now)
		if err != nil {
			return activityConfig{}, activityWorldBossConfig{}, 0, false, err
		}
		if open {
			return config, boss, index, true, nil
		}
	}
	return activityConfig{}, activityWorldBossConfig{}, 0, false, nil
}

// checkActBossBegin refuses a SYSTEM_ACT_BOSS battle that isn't a normal
// stage of a running boss battle (EX and the rest are not implemented).
func (game *Game) checkActBossBegin(ctx context.Context, commanderID, stage uint32, now time.Time) error {
	_, _, _, found, err := game.actBossOf(ctx, commanderID, stage, now)
	if err != nil {
		return err
	}
	if !found {
		return errRefused
	}
	return nil
}

// actBossInfo fills a boss battle's data1KeyValueList in SC_11200: list 1 the
// day's bonus left, list 2 the bought bonus, every normal stage present
// (ActivityBossNormalUpdateCommand adds to them unchecked). The raw state
// stays off the wire.
func actBossInfo(info *protobuf.ACTIVITYINFO, config activityConfig, state db.CommanderActivity, now time.Time) {
	if config.Type != activityTypeBossBattleMark2 {
		return
	}
	info.StrData1 = nil
	boss := activityWorldBossConfigs[config.ConfigID]
	kept := readActBossState(state, now)
	daily := &protobuf.KEYVALUELIST_P11{Key: proto.Uint32(1)}
	bought := &protobuf.KEYVALUELIST_P11{Key: proto.Uint32(2)}
	for _, pool := range actBossPools(boss) {
		for _, stage := range pool.stages {
			left := pool.count - min(kept.Used[stage], pool.count)
			daily.ValueList = append(daily.ValueList, &protobuf.KEYVALUE_P11{Key: proto.Uint32(stage), Value: proto.Uint32(left)})
			bought.ValueList = append(bought.ValueList, &protobuf.KEYVALUE_P11{Key: proto.Uint32(stage), Value: proto.Uint32(kept.Tickets[stage])})
		}
	}
	info.Date1KeyValueList = []*protobuf.KEYVALUELIST_P11{daily, bought}
}

// actBossOperation is CS_11202 on a boss battle: cmd 1 arg1 stage trades one
// ticket for one bonus of the stage (ActivityBossExchangeTicketCommand).
func (game *Game) actBossOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	boss := activityWorldBossConfigs[config.ConfigID]
	pool, ok := actBossPoolOf(boss, req.GetArg1())
	if req.GetCmd() != 1 || !ok || boss.Ticket == 0 {
		return client.Send(&protobuf.SC_11203{Result: result(errRefused)})
	}
	now := time.Now()
	err := game.tx(context.Background(), client, func(tx *Tx) error {
		state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
		if err != nil {
			return err
		}
		if err := tx.SpendResource(boss.Ticket, 1); err != nil {
			return err
		}
		kept := readActBossState(state, now)
		for _, stage := range pool.stages {
			kept.Tickets[stage]++
		}
		kept.store(&state)
		return tx.SaveActivity(tx.ctx, db.SaveActivityParams(state))
	})
	if refused(err) || err == ErrNotEnough {
		return client.Send(&protobuf.SC_11203{Result: result(errRefused)})
	}
	if err != nil {
		return err
	}
	return client.Send(&protobuf.SC_11203{Result: result(nil)})
}

// actBossEndOil is the end oil of a won battle: once the stage was won its
// oil is capped (BattleGateActBoss.Exit: the cap less the start oil). GUESS:
// use_oil_limit is taken by the stage's place (easy / normal none, hard 25,
// as the wiki says), and the surface cap stands for the whole fleet.
func actBossEndOil(boss activityWorldBossConfig, index int, limited bool, start, end uint32) uint32 {
	if !limited || index >= len(boss.UseOilLimit) || len(boss.UseOilLimit[index]) == 0 || boss.UseOilLimit[index][0] == 0 {
		return end
	}
	limit := boss.UseOilLimit[index][0]
	if limit <= start {
		return 0
	}
	return min(end, limit-start)
}

// finishActBoss settles a SYSTEM_ACT_BOSS battle (BattleGateActBoss.Exit). A
// loss gives nothing. A win gives the ships exp as a daily challenge does,
// spends the end oil, takes a bonus, marks the stage won (data1_list),
// counts for the stage's task (sub_type 20, target the stage) and drops the
// stage's contribution PT.
func (game *Game) finishActBoss(client *connection.Client, req *protobuf.CS_40003) error {
	ctx, now := context.Background(), time.Now()
	stage := req.GetData()
	config, boss, index, found, err := game.actBossOf(ctx, client.CommanderID, stage, now)
	if err != nil {
		return err
	}
	expedition, known := expeditionTemplates[stage]
	if !found || !known {
		return client.Send(&protobuf.SC_40004{Result: result(errRefused)})
	}
	score := min(req.GetScore(), scoreS)
	reply := &protobuf.SC_40004{Result: result(nil)}
	if score <= scoreC {
		return client.Send(reply)
	}
	stats := req.GetStatistics()
	statShips := make([]uint32, len(stats))
	for i, stat := range stats {
		statShips[i] = stat.GetShipId()
	}
	byID, err := shipsByID(ctx, game.DB.Queries, client.CommanderID, statShips)
	if err != nil {
		return err
	}
	startOil, endOil := battleStartOil(byID), battleEndOil(byID)
	mvp := battleMVP(stats, byID)
	reply.Mvp = proto.Uint32(mvp)
	flagship := uint32(0)
	if len(stats) > 0 {
		flagship = stats[0].GetShipId()
	}
	ships := settleBattleShips(stats, byID, func(ship db.Ship) uint32 {
		return shipBattleExp(expedition, 1, score, ship, ship.ID == flagship, ship.ID == mvp)
	}, true, flagship, mvp)
	reply.ShipExpList = ships.exps
	err = game.tx(ctx, client, func(tx *Tx) error {
		state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
		if err != nil {
			return err
		}
		tx.event(ships.events...)
		tx.event(TaskEvent{SubType: TaskSubWin, Target: stage, Count: 1})
		if kills := uint32(len(req.GetKillIdList())); kills > 0 {
			tx.event(TaskEvent{SubType: TaskSubDefeatEnemy, Count: kills})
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
		limited := slices.Contains(state.Data1List, stage)
		// the client checked the oil before the battle
		if err := tx.SpendResource(ResourceOil, actBossEndOil(boss, index, limited, startOil, endOil)); err != nil && err != ErrNotEnough {
			return err
		}
		kept := readActBossState(state, now)
		kept.takeBonus(boss, stage)
		kept.store(&state)
		if !limited {
			state.Data1List = append(state.Data1List, stage)
		}
		if err := tx.SaveActivity(tx.ctx, db.SaveActivityParams(state)); err != nil {
			return err
		}
		if boss.DamageResource != 0 {
			reply.DropInfo = []*protobuf.DROPINFO{dropInfo(dropTypeResource, boss.DamageResource, actBossStagePT[index])}
		}
		// the 飞彩之星 of the 2024 fireworks (activityfirework.go, 补丁 82)
		if reply.DropInfo, err = tx.fireworkActBossDrops(reply.DropInfo, index, now); err != nil {
			return err
		}
		return tx.grantDrops(reply.DropInfo)
	})
	if err != nil {
		return err
	}
	return client.Send(reply)
}
