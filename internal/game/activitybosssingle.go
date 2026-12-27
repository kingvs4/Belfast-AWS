package game

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/logger"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 84 (2026-12-11): ACTIVITY_TYPE_BOSSSINGLE (111), the single boss
// stages: the Otherworld's 作战模式 (5260, its rerun 50371) and the one-page
// collab challenges (5989 幻影迷途者, 50845, 51304). The client fights them as
// SYSTEM_BOSS_SINGLE (16, BattleGateBossSingle): CS_40001 data is the stage's
// expedition_id, CS_40003 data the same.
//
// The activity's config_data are activity_single_enemy rows (activity_type
// 1; the clue map of 补丁 54 reads activity_type 2 only), the i-th the stage
// of fleet i+1 (BossSingleActivity.Ctor). A stage is unlocked when its
// pre_chapter's stage was won (IsUnlockByEnemyId); a stage with count > 0 can
// be won count times a day (IsCountLimit / GetCounts), the day's wins kept in
// data1_list by fleet index, which ZeroHourCommand sets to 0 and GetCounts
// reads unchecked (every index must be on the wire); data2_list is the won
// expeditions (AddPassStage). battle_cost_template 16: start oil and morale at
// the start, end oil on a win (held to use_oil_limit like a boss rush), ship
// and commander exp.
//
// Awards: only the Otherworld stages show something to pay (award_display
// 59543 冒险经验值, and on 魔王城 59542 王国金币); the wiki's 作战模式 table
// gives the numbers (西方 30 / 中部 70 / 东方 120 / 魔王城 450 and 300 coins /
// 巨龙巢穴 150). They are paid as the rerun's resources 626 / 625 (the pages of
// 50374 / 50376 read those), not as 402 / 401 the icons belong to: self-made,
// logged in notes\自拟数值登记.md. The other items award_display shows have no
// count anywhere and are not paid. The collab stages pay nothing themselves:
// their tasks (type 13 pages 5991 / 50847 / 51306, sub_type 20 target the
// stage) do, counted by the win event below. The 巨龙巢穴's guardian buffs
// (guardian_limit stages) the client adds itself from the lottery 50374's
// data2_list (BossSingleActivity.GetBuffIdsByStageId); 补丁 95 keeps that list
// (activitylottery.go, cmd 3).

const (
	systemBossSingle    = 16
	bossSingleEnemyType = 1     // activity_single_enemy.activity_type of these pages
	bossSingleExpIcon   = 59543 // 冒险经验值 as award_display lists it
	bossSingleCoinIcon  = 59542 // 王国金币 as award_display lists it
)

// bossSingleExpByType / bossSingleCoinByType are the wiki's 作战模式 numbers by
// the stage's type (1 west, 2 middle, 3 east, 4 魔王城, 5 巨龙巢穴).
var (
	bossSingleExpByType  = map[uint32]uint32{1: 30, 2: 70, 3: 120, 4: 450, 5: 150}
	bossSingleCoinByType = map[uint32]uint32{4: 300}
)

// activity_single_enemy row as these pages read it
type bossSingleEnemy struct {
	ID           uint32   `json:"id"`
	Type         uint32   `json:"type"`
	Expedition   uint32   `json:"expedition_id"`
	PreChapter   uint32   `json:"pre_chapter"`
	Count        uint32   `json:"count"`
	UseOilLimit  []uint32 `json:"use_oil_limit"`
	ActivityType uint32   `json:"activity_type"`
}

var bossSingleEnemies map[uint32]bossSingleEnemy

func loadBossSingleData() error {
	return gamedata.LoadAll(gamedata.Load("activity_single_enemy", &bossSingleEnemies))
}

// bossSingleState is what the activity row keeps (str_data1): the day of the
// counts, the day's wins by fleet index, the won expeditions.
type bossSingleState struct {
	Day    uint32            `json:"day"`
	Counts map[uint32]uint32 `json:"counts,omitempty"`
	Pass   []uint32          `json:"pass,omitempty"`
}

func readBossSingleState(state db.CommanderActivity, now time.Time) bossSingleState {
	var kept bossSingleState
	if state.StrData1 != "" {
		_ = json.Unmarshal([]byte(state.StrData1), &kept)
	}
	if kept.Day != bossRushDay(now) {
		kept.Day, kept.Counts = bossRushDay(now), nil // ZeroHourCommand zeroes data1_list
	}
	if kept.Counts == nil {
		kept.Counts = map[uint32]uint32{}
	}
	return kept
}

func (kept bossSingleState) store(state *db.CommanderActivity) {
	raw, _ := json.Marshal(kept)
	state.StrData1 = string(raw)
}

// bossSingleInfo projects the state into SC_11200: data1_list the day's wins
// for every fleet index, data2_list the won expeditions; the raw state stays
// off the wire.
func bossSingleInfo(info *protobuf.ACTIVITYINFO, config activityConfig, state db.CommanderActivity, now time.Time) {
	if config.Type != activityTypeBossSingle {
		return
	}
	info.StrData1 = nil
	kept := readBossSingleState(state, now)
	counts := make([]uint32, len(gamedata.IDs(config.ConfigData)))
	for i := range counts {
		counts[i] = kept.Counts[uint32(i+1)]
	}
	info.Data1List = counts
	pass := slices.Clone(kept.Pass)
	slices.Sort(pass)
	info.Data2List = pass
}

// bossSingleOf is the running type 111 activity (for the commander) with the
// stage fought with expedition, the stage and its fleet index.
func (game *Game) bossSingleOf(ctx context.Context, commanderID, expedition uint32, now time.Time) (activityConfig, bossSingleEnemy, uint32, bool, error) {
	if expedition == 0 {
		return activityConfig{}, bossSingleEnemy{}, 0, false, nil
	}
	configs := activitySnapshot().configs
	for _, id := range slices.Sorted(maps.Keys(configs)) {
		if configs[id].Type != activityTypeBossSingle {
			continue
		}
		for i, enemyID := range gamedata.IDs(configs[id].ConfigData) {
			enemy, has := bossSingleEnemies[enemyID]
			if !has || enemy.ActivityType != bossSingleEnemyType || enemy.Expedition != expedition {
				continue
			}
			config, open, err := game.commanderActivity(ctx, commanderID, id, now)
			if err != nil {
				return activityConfig{}, bossSingleEnemy{}, 0, false, err
			}
			if open {
				return config, enemy, uint32(i + 1), true, nil
			}
		}
	}
	return activityConfig{}, bossSingleEnemy{}, 0, false, nil
}

// checkBossSingleBegin refuses a SYSTEM_BOSS_SINGLE battle that is no stage of
// a running type 111 activity, a stage still locked or out of the day's wins,
// or a fleet with ships outside the activity's fleets.
func (game *Game) checkBossSingleBegin(ctx context.Context, commanderID uint32, req *protobuf.CS_40001, now time.Time) error {
	config, enemy, index, found, err := game.bossSingleOf(ctx, commanderID, req.GetData(), now)
	if err != nil {
		return err
	}
	ships := req.GetShipIdList()
	if !found || len(ships) == 0 {
		return errRefused
	}
	state, err := activityState(ctx, game.DB.Queries, commanderID, config)
	if err != nil {
		return err
	}
	kept := readBossSingleState(state, now)
	if enemy.PreChapter != 0 {
		if pre, known := bossSingleEnemies[enemy.PreChapter]; !known || !slices.Contains(kept.Pass, pre.Expedition) {
			return errRefused
		}
	}
	if enemy.Count > 0 && kept.Counts[index] >= enemy.Count {
		return errRefused
	}
	allowed, err := clueFleetShips(ctx, game.DB.Queries, commanderID, config.ID)
	if err != nil {
		return err
	}
	for _, id := range ships {
		if !allowed[id] {
			return errRefused
		}
	}
	return nil
}

// bossSingleAwards is what a won stage pays (see the note on the file).
func bossSingleAwards(enemy bossSingleEnemy, expedition expeditionTemplate) []*protobuf.DROPINFO {
	var shown [][]uint32
	if json.Unmarshal(expedition.AwardDisplay, &shown) != nil {
		return nil
	}
	var awards []*protobuf.DROPINFO
	for _, drop := range shown {
		if len(drop) < 2 {
			continue
		}
		switch drop[1] {
		case bossSingleExpIcon:
			if n := bossSingleExpByType[enemy.Type]; n > 0 {
				awards = append(awards, dropInfo(dropTypeResource, singleEventExp, n))
			}
		case bossSingleCoinIcon:
			if n := bossSingleCoinByType[enemy.Type]; n > 0 {
				awards = append(awards, dropInfo(dropTypeResource, singleEventCoin, n))
			}
		}
	}
	return awards
}

// finishBossSingle is CS_40003 system 16 (BattleGateBossSingle.Exit): the
// battle's ships get exp (and, on a win, affinity) and the commander exp; a win
// spends the end oil, counts for the tasks of battles won (sub_type 20 target
// the stage), takes one of the day's wins of a limited stage, keeps the stage
// as won and pays it.
func (game *Game) finishBossSingle(client *connection.Client, req *protobuf.CS_40003) error {
	ctx, now := context.Background(), time.Now()
	deny := func(err error) error { return client.Send(&protobuf.SC_40004{Result: result(err)}) }
	stage := req.GetData()
	config, enemy, index, found, err := game.bossSingleOf(ctx, client.CommanderID, stage, now)
	if err != nil {
		return err
	}
	expedition, known := expeditionTemplates[stage]
	stats := req.GetStatistics()
	if !found || !known || len(stats) == 0 {
		return deny(errRefused)
	}
	allowed, err := clueFleetShips(ctx, game.DB.Queries, client.CommanderID, config.ID)
	if err != nil {
		return err
	}
	statShips := make([]uint32, len(stats))
	for i, stat := range stats {
		statShips[i] = stat.GetShipId()
		if !allowed[statShips[i]] {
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
	mvp := battleMVP(stats, byID)
	flagship := statShips[0]
	ships := settleBattleShips(stats, byID, func(ship db.Ship) uint32 {
		return shipBattleExp(expedition, 1, score, ship, ship.ID == flagship, ship.ID == mvp)
	}, win, flagship, mvp)
	reply := &protobuf.SC_40004{
		Result:      result(nil),
		Mvp:         proto.Uint32(mvp),
		ShipExpList: ships.exps,
		PlayerExp:   proto.Uint32(playerBattleExp(expedition, score, uint32(len(ships.updated)), commander.Level)),
	}
	err = game.tx(ctx, client, func(tx *Tx) error {
		tx.event(ships.events...)
		if win {
			tx.event(TaskEvent{SubType: TaskSubWin, Target: stage, Count: 1})
			if score >= scoreA {
				tx.event(TaskEvent{SubType: TaskSubWinA, Count: 1})
			}
			if score >= scoreS {
				tx.event(TaskEvent{SubType: TaskSubWinS, Count: 1})
			}
			if kills := uint32(len(req.GetKillIdList())); kills > 0 {
				tx.event(TaskEvent{SubType: TaskSubDefeatEnemy, Count: kills})
				// 击破魔物数量 (sub_type 14, target the stages; 补丁 96)
				tx.event(TaskEvent{SubType: TaskSubDefeatMonster, Target: stage, Count: kills})
			}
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
		return tx.bossSingleWon(config, enemy, index, expedition, byID, now, reply)
	})
	if refused(err) {
		return deny(err)
	}
	if err != nil {
		return err
	}
	return client.Send(reply)
}

// bossSingleWon spends a won stage's end oil, keeps the win and pays it.
func (tx *Tx) bossSingleWon(config activityConfig, enemy bossSingleEnemy, index uint32, expedition expeditionTemplate, byID map[uint32]db.Ship, now time.Time, reply *protobuf.SC_40004) error {
	surface, submarine := map[uint32]db.Ship{}, map[uint32]db.Ship{}
	for id, ship := range byID {
		if shipTeam(ship) == teamSubmarine {
			submarine[id] = ship
		} else {
			surface[id] = ship
		}
	}
	endOil := bossRushEndOil(enemy.UseOilLimit, battleStartOil(surface), battleEndOil(surface), battleEndOil(submarine))
	if err := tx.SpendResource(ResourceOil, endOil); errors.Is(err, ErrNotEnough) {
		logger.WithFields("BossSingle", logger.FieldValue("oil", endOil)).Warn("not enough oil left for the end of a single boss stage")
	} else if err != nil {
		return err
	}
	state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
	if err != nil {
		return err
	}
	kept := readBossSingleState(state, now)
	if enemy.Count > 0 {
		kept.Counts[index]++
	}
	if !slices.Contains(kept.Pass, enemy.Expedition) {
		kept.Pass = append(kept.Pass, enemy.Expedition)
		slices.Sort(kept.Pass)
	}
	kept.store(&state)
	if err := tx.SaveActivity(tx.ctx, db.SaveActivityParams(state)); err != nil {
		return err
	}
	reply.DropInfo = bossSingleAwards(enemy, expedition)
	return tx.grantDrops(reply.DropInfo)
}
