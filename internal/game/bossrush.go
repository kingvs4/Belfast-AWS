package game

import (
	"context"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/logger"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 夜班修复窗口 29 (2026-12-07): ACTIVITY_TYPE_BOSS_RUSH (93), the normal series
// of an activity (51402's 7001 简单, 7002 普通, 7003 困难, 7004 S.P).
// See below for E.X and chapterautorush.go for handovers.
//
// A series with a daily count (S.P: count 1) can be won that many times a server
// day: the wins are kept in the activity's data1_list, one slot per config_data
// series, with the day in data2 (BossRushActivity:AddUsedBonus on the client
// keeps the same list).
//
// The client's way (BossRushTracingCommand, BattleGateBossRush,
// BossRushSettlementCommand, ActivityProxy:on(40009)):
//
//	CS_11202 cmd 1 {arg1 series, arg_list surface fleet ids, arg_list2 submarine fleet ids}
//	CS_40001 system 12 {data expedition, ship_id_list}      -> SC_40002 {key}
//	CS_40003 system 12 {data expedition, score, statistics} -> SC_40004
//	  ... one pair per battle of the series; a lost battle or the last won one
//	  ends the round with
//	SC_40009 {re40004 [every battle's SC_40004], system 12, arg1 series}
//	CS_11202 cmd 2                                           -> SC_11203 {award_list}
//
// The client reads the win from the last statistics it kept (PassStage) when
// SC_40009 comes, so the push goes after the last SC_40004 reply (PushAfterReply).
// A lost round sends SC_40009 and cmd 2 as well (the result page does), with
// nothing to award.
//
// Fleets (BossRushSeriesData.StaticCalculateFleetIds, GetModeFleetIDs): a series
// of N battles has the fleet ids series*10 .. series*10+N. Single-team mode
// sends [series*10] as the surface fleet (all battles), multi-team mode sends
// series*10 .. series*10+N-1 (one per battle) and, in both, series*10+N as the
// submarine fleet when it has ships.
//
// Keep data1 at zero. The client's login auto-claim assumes it has the
// settlement UI from the last battle. A pending cmd 2 survives a reconnect
// in commander_boss_rush, separate from the activity's cleared series.
//
// Awards: the series' pass_awards_display entries with a count, plus
// additional_awards_display in multi-team mode, paid by cmd 2 (the wiki's table:
// 简单 40, 普通 140 (+25 multi), 困难 360 (+60 multi) PT of the 51404 item
// 66133, which matches the data). A battle drops nothing. Ships and the
// commander get the battle exp the daily stages use; the entry oil is the
// fleet's start oil, the end oil of the won battles is paid with the award,
// capped by use_oil_limit as the client's settlement does.

const (
	systemBossRush   = 12
	systemBossRushEX = 13

	bossRushTypeEX = 3 // activity_series_enemy.type of an E.X series (BossRushSeriesData.TYPE.EXTRA)
)

// 补丁 91 (2026-12-11): the E.X series (7005 of 51402, type 3), system 13. The
// client's way (BossRushTracingCommand, NewBattleResultBackSceneHandler,
// BossRushSettlementCommand) is the normal series' one: cmd 1 (multi-team
// only, whether_singlefight 0), a CS_40001 / CS_40003 pair per battle, SC_40009
// system 13 when the round ends, cmd 2 after the last battle won (a lost
// battle shows BattleFailTipLayer and goes back without cmd 2). It costs and
// gives nothing (battle_cost_template 13: no oil, morale, ship or commander
// exp; ConcludeEXP adds the ship exp without accumulating) and pays nothing
// (pass_awards_display ""); a won battle counts for the tasks, with the
// sub_type 108 ones ("取得EX关卡的第一场战斗胜利", target 1). Not done: the
// SC_24100 {score, act_id} a won battle pushes for the rank activity (type 94,
// 51403): the score formula is server-side (ex_count [8000,20,0.2,1000,0.8],
// which no Lua reads) and no source says it (notes\待用户查-奖励缺数据.md 4).

// activity_series_enemy row
type bossRushSeriesConfig struct {
	Type            uint32          `json:"type"`
	Expedition      []uint32        `json:"expedition_id"`
	PreChapter      uint32          `json:"pre_chapter"`
	Oil             uint32          `json:"oil"`
	Count           uint32          `json:"count"`
	WhetherSingle   uint32          `json:"whether_singlefight"`
	UseOilLimit     []uint32        `json:"use_oil_limit"`
	PassAwards      json.RawMessage `json:"pass_awards_display"`
	AdditionalAward json.RawMessage `json:"additional_awards_display"`
}

var bossRushSeries map[uint32]bossRushSeriesConfig

func loadBossRushData() error {
	return gamedata.LoadAll(gamedata.Load("activity_series_enemy", &bossRushSeries))
}

// bossRushServed is the series of a type 93 activity this implements: a normal,
// S.P or (补丁 91) E.X series (type 1, 2, 3) with no entry oil, its expeditions
// known.
func bossRushServed(config activityConfig, series uint32) (bossRushSeriesConfig, bool) {
	if config.Type != activityTypeBossRush || !slices.Contains(gamedata.IDs(config.ConfigData), series) {
		return bossRushSeriesConfig{}, false
	}
	row, ok := bossRushSeries[series]
	if !ok || row.Type > bossRushTypeEX || row.Type == 0 || row.Oil != 0 || len(row.Expedition) == 0 || len(row.Expedition) > 9 {
		return bossRushSeriesConfig{}, false
	}
	for _, id := range row.Expedition {
		if _, ok := expeditionTemplates[id]; !ok {
			return bossRushSeriesConfig{}, false
		}
	}
	return row, true
}

// positiveDrops is the entries of a display list that have a count.
func positiveDrops(raw json.RawMessage) []*protobuf.DROPINFO {
	var shown [][]uint32
	if json.Unmarshal(raw, &shown) != nil {
		return nil
	}
	var paid [][]uint32
	for _, drop := range shown {
		if len(drop) == 3 && drop[0] != 0 && drop[1] != 0 && drop[2] > 0 {
			paid = append(paid, drop)
		}
	}
	return configDrops(paid)
}

// bossRushAwards is what a cleared round pays: the series' pass awards, and in
// multi-team mode the additional ones.
func bossRushAwards(row bossRushSeriesConfig, multi bool) []*protobuf.DROPINFO {
	awards := positiveDrops(row.PassAwards)
	if multi {
		awards = append(awards, positiveDrops(row.AdditionalAward)...)
	}
	return awards
}

// bossRushState is what the activity row keeps (str_data1): the series cleared
// with one team (wire data2_list) and with several (data3_list).
type bossRushState struct {
	Pass  []uint32 `json:"pass"`
	Multi []uint32 `json:"multi"`
}

func (s bossRushState) cleared(series uint32) bool {
	return series == 0 || slices.Contains(s.Pass, series) || slices.Contains(s.Multi, series)
}

// bossRushDay is a server day as the activity row keeps it (data2): YYYYMMDD.
func bossRushDay(now time.Time) uint32 {
	local := now.In(gamedata.Zone())
	return uint32(local.Year()*10000 + int(local.Month())*100 + local.Day())
}

// bossRushUsed is how many wins of series count today (data1_list, reset by the
// day).
func bossRushUsed(config activityConfig, state db.CommanderActivity, series uint32, now time.Time) uint32 {
	slot := slices.Index(gamedata.IDs(config.ConfigData), series)
	if slot < 0 || slot >= len(state.Data1List) || state.Data2 != bossRushDay(now) {
		return 0
	}
	return state.Data1List[slot]
}

func readBossRushState(state db.CommanderActivity) bossRushState {
	var kept bossRushState
	if state.StrData1 != "" {
		_ = json.Unmarshal([]byte(state.StrData1), &kept)
	}
	return kept
}

// bossRushInfo projects the cleared series into SC_11200, and keeps the raw
// state off the wire.
func bossRushInfo(info *protobuf.ACTIVITYINFO, config activityConfig, state db.CommanderActivity) {
	if config.Type != activityTypeBossRush {
		return
	}
	info.StrData1 = nil
	// the wins counted today, one slot per series; the day marker stays off the wire
	ids := gamedata.IDs(config.ConfigData)
	used := make([]uint32, len(ids))
	for i, id := range ids {
		used[i] = bossRushUsed(config, state, id, time.Now())
	}
	info.Data1List, info.Data2 = used, proto.Uint32(0)
	kept := readBossRushState(state)
	pass, multi := slices.Clone(kept.Pass), slices.Clone(kept.Multi)
	slices.Sort(pass)
	slices.Sort(multi)
	info.Data2List, info.Data3List = pass, multi
}

// The next battle is the one immediately following the saved replies.
type bossRushRun struct {
	bossRushProgress
	activity, series uint32
	multi, ex, won   bool
	limit            []uint32
	startedAt        time.Time
}

func (run *bossRushRun) done() bool {
	return run.Lost || len(run.Results) == len(run.Expeditions)
}

func (run *bossRushRun) matches(system, expedition uint32) bool {
	return !run.done() && run.system() == system && run.Expeditions[len(run.Results)] == expedition
}

// system is the CS_40001 / CS_40003 system of the round's battles.
func (run *bossRushRun) system() uint32 {
	if run.ex {
		return systemBossRushEX
	}
	return systemBossRush
}

// bossRushFleets is the ships of the activity's saved fleets fleetIDs, in order.
func bossRushFleets(ctx context.Context, queries *db.Queries, commanderID, activity uint32, fleetIDs ...uint32) ([][]uint32, error) {
	rows, err := queries.ListActivityFleetShips(ctx, commanderID)
	if err != nil {
		return nil, err
	}
	out := make([][]uint32, len(fleetIDs))
	positions := make([][]uint32, len(fleetIDs))
	for _, row := range rows {
		if row.ActivityID != activity {
			continue
		}
		for i, id := range fleetIDs {
			if row.FleetID == id {
				out[i] = append(out[i], row.ShipID)
				positions[i] = append(positions[i], row.Pos)
			}
		}
	}
	for i := range out {
		order := make([]int, len(out[i]))
		for j := range order {
			order[j] = j
		}
		slices.SortFunc(order, func(a, b int) int { return int(positions[i][a]) - int(positions[i][b]) })
		sorted := make([]uint32, len(order))
		for j, k := range order {
			sorted[j] = out[i][k]
		}
		out[i] = sorted
	}
	return out, nil
}

// bossRushOperation is CS_11202 of a type 93 activity: cmd 1 starts a round,
// cmd 2 claims it. Anything else (and any series this does not implement) gets
// result 1, as before.
func (game *Game) bossRushOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	reply := &protobuf.SC_11203{Result: result(nil)}
	err := game.tx(context.Background(), client, func(tx *Tx) error {
		switch req.GetCmd() {
		case 1:
			return tx.startBossRush(config, req)
		case 2:
			run, err := tx.bossRush()
			if err != nil {
				return err
			}
			if run.activity != config.ID || !run.done() {
				return errRefused
			}
			if reply.AwardList, err = tx.claimBossRush(config, run); err != nil {
				return err
			}
			if reply.Number, err = tx.recordRushAuto(run, time.Now()); err != nil {
				return err
			}
			run.Settled = true
			return tx.saveBossRush(run)
		default:
			return errRefused
		}
	})
	if refused(err) {
		return client.Send(&protobuf.SC_11203{Result: result(err)})
	}
	if err != nil {
		return err
	}
	return client.Send(reply)
}

func validBossRushMode(row bossRushSeriesConfig, multi bool) bool {
	if multi {
		return len(row.Expedition) > 1
	}
	return row.Type != bossRushTypeEX && (len(row.Expedition) == 1 || row.WhetherSingle == 1)
}

func (tx *Tx) startBossRush(config activityConfig, req *protobuf.CS_11202) error {
	series := req.GetArg1()
	row, ok := bossRushServed(config, series)
	if !ok {
		return errRefused
	}
	battles := len(row.Expedition)
	base := series * 10
	// single-team: [series*10]; multi-team: one fleet per battle
	multi := false
	switch {
	case slices.Equal(req.GetArgList(), []uint32{base}):
	case battles > 1 && slices.Equal(req.GetArgList(), fleetRange(base, battles)):
		multi = true
	default:
		return errRefused
	}
	if !validBossRushMode(row, multi) {
		return errRefused
	}
	submarineFleet := base + uint32(battles)
	if len(req.GetArgList2()) != 0 && !slices.Equal(req.GetArgList2(), []uint32{submarineFleet}) {
		return errRefused
	}
	// the series before it must have been cleared
	state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
	if err != nil {
		return err
	}
	if !readBossRushState(state).cleared(row.PreChapter) {
		return errRefused
	}
	if row.Count > 0 && bossRushUsed(config, state, series, time.Now()) >= row.Count {
		return errRefused // today's wins of an S.P series are used up
	}
	surfaceIDs := req.GetArgList()
	fleets, err := bossRushFleets(tx.ctx, tx.Queries, tx.commanderID, config.ID, append(slices.Clone(surfaceIDs), submarineFleet)...)
	if err != nil {
		return err
	}
	var all []uint32
	for _, ships := range fleets {
		all = append(all, ships...)
	}
	for _, ships := range fleets[:len(surfaceIDs)] {
		if len(ships) == 0 {
			return errRefused
		}
	}
	owned, err := shipsByID(tx.ctx, tx.Queries, tx.commanderID, all)
	if err != nil {
		return err
	}
	if len(owned) != len(slices.Compact(slices.Sorted(slices.Values(all)))) {
		return errRefused
	}
	run := &bossRushRun{
		activity: config.ID, series: series, multi: multi, startedAt: time.Now(),
		bossRushProgress: bossRushProgress{Expeditions: row.Expedition},
	}
	if len(req.GetArgList2()) != 0 {
		// the client sends the submarine fleet only when it has ships
		run.Submarine = fleets[len(surfaceIDs)]
	}
	for i := 0; i < battles; i++ {
		run.Surface = append(run.Surface, fleets[min(i, len(surfaceIDs)-1)])
	}
	price, err := rushTicketCost(config.ID, series)
	if err != nil {
		return err
	}
	if price > 0 {
		// The commander may have switched archives since the handler's lookup.
		open, err := tx.rushActivityRunning(config.ID, run.startedAt)
		if err != nil {
			return err
		}
		if !open {
			return errRefused
		}
		if err := tx.payRemasterTickets(price, 1); err != nil {
			return err
		}
	}
	// one round at a time: a new one replaces an unfinished or unclaimed one
	if err := tx.ClearBossRushBeginning(tx.ctx, tx.commanderID); err != nil {
		return err
	}
	return tx.saveBossRush(run)
}

func fleetRange(base uint32, n int) []uint32 {
	ids := make([]uint32, n)
	for i := range ids {
		ids[i] = base + uint32(i)
	}
	return ids
}

// CS_40001. Only a successful start spends oil and morale, once per battle.
func (game *Game) beginBossRush(client *connection.Client, req *protobuf.CS_40001) error {
	err := game.tx(context.Background(), client, func(tx *Tx) error {
		run, err := tx.bossRush()
		if err != nil {
			return err
		}
		ships := req.GetShipIdList()
		if run.PendingID != 0 || !run.matches(req.GetSystem(), req.GetData()) || !run.validSurface(ships) {
			return errRefused
		}
		byID, err := shipsByID(tx.ctx, tx.Queries, tx.commanderID, ships)
		if err != nil {
			return err
		}
		if len(byID) != len(ships) {
			return errRefused
		}
		var start uint32
		if !run.ex {
			start = battleStartOil(byID)
			if err := tx.SpendResource(ResourceOil, start); err != nil {
				return err
			}
			for _, ship := range byID {
				ship.Energy -= min(ship.Energy, battleConsumeEnergy)
				if err := saveShipBattleState(tx.ctx, tx.Queries, ship); err != nil {
					return err
				}
			}
		}
		data, err := json.Marshal(ships)
		if err != nil {
			return err
		}
		run.PendingID, err = tx.CreateBossRushBeginning(tx.ctx, db.CreateBossRushBeginningParams{
			CommanderID: tx.commanderID, System: req.GetSystem(), Target: req.GetData(),
			Ships: string(data), StartOil: start,
		})
		if err != nil {
			return err
		}
		return tx.saveBossRush(run)
	})
	if errors.Is(err, ErrNotEnough) || refused(err) {
		return client.Send(&protobuf.SC_40002{Result: result(errRefused)})
	}
	if err != nil {
		return err
	}
	return client.Send(&protobuf.SC_40002{Result: result(nil), Key: proto.Uint32(rand.Uint32N(10000))})
}

func (run *bossRushRun) validSurface(ships []uint32) bool {
	team := run.Surface[len(run.Results)]
	if len(ships) == 0 || len(ships) > len(team) {
		return false
	}
	for i, id := range ships {
		if !slices.Contains(team, id) || slices.Contains(ships[:i], id) {
			return false
		}
	}
	return true
}

// bossRushEndOil is the end oil a won battle owes (ConcludeEXP): each team's
// end oil, held to its use_oil_limit minus what it paid at the start when the
// series has a limit.
func bossRushEndOil(limit []uint32, start uint32, surface, submarine uint32) uint32 {
	if len(limit) < 2 || limit[0] == 0 {
		return surface + submarine
	}
	return min(surface, limit[0]-min(limit[0], start)) + min(submarine, limit[1])
}

// finishBossRush is CS_40003 system 12: the battle's ships get exp (and, on a
// win, affinity and the commander exp), a win counts as a battle won for the
// tasks. A lost battle, or the last won one, ends the round; the round's award
// waits for cmd 2.
func (game *Game) finishBossRush(client *connection.Client, req *protobuf.CS_40003) error {
	var reply *protobuf.SC_40004
	var settlement *protobuf.SC_40009
	err := game.tx(context.Background(), client, func(tx *Tx) error {
		run, err := tx.bossRush()
		if err != nil {
			return err
		}
		if run.PendingID == 0 || !run.matches(req.GetSystem(), req.GetData()) {
			return errRefused
		}
		start, err := tx.consumeBossRushStart(run, req.GetSystem(), req.GetData())
		if err != nil {
			return err
		}
		ids, err := run.battleShips(start.Ships, req.GetStatistics())
		if err != nil {
			return err
		}
		byID, err := shipsByID(tx.ctx, tx.Queries, tx.commanderID, ids)
		if err != nil {
			return err
		}
		if len(byID) != len(ids) {
			return errRefused
		}
		score := min(req.GetScore(), scoreS)
		win := score > scoreC
		mvp := battleMVP(req.GetStatistics(), byID)
		reply = &protobuf.SC_40004{Result: result(nil), Mvp: proto.Uint32(mvp), PlayerExp: proto.Uint32(0)}
		if run.ex {
			for _, id := range ids {
				reply.ShipExpList = append(reply.ShipExpList, &protobuf.SHIP_EXP{
					ShipId: proto.Uint32(id), Exp: proto.Uint32(0), Intimacy: proto.Uint32(maxIntimacy),
				})
			}
		} else if err := tx.settleRushShips(run, req, reply, byID, score, start.StartOil); err != nil {
			return err
		}
		if win {
			tx.event(TaskEvent{SubType: TaskSubWin, Count: 1})
			if score >= scoreA {
				tx.event(TaskEvent{SubType: TaskSubWinA, Count: 1})
			}
			if score >= scoreS {
				tx.event(TaskEvent{SubType: TaskSubWinS, Count: 1})
			}
			if run.ex {
				tx.event(TaskEvent{SubType: TaskSubBossRushEXWin, Target: uint32(len(run.Results) + 1), Count: 1})
			}
		}
		run.Lost = !win
		run.Results = append(run.Results, reply)
		if run.done() {
			settlement = &protobuf.SC_40009{Re40004: run.Results, System: proto.Uint32(run.system()), Arg1: proto.Uint32(run.series)}
		}
		return tx.saveBossRush(run)
	})
	if refused(err) {
		return client.Send(&protobuf.SC_40004{Result: result(err)})
	}
	if err != nil {
		return err
	}
	if settlement != nil {
		if err := client.PushAfterReply(settlement); err != nil {
			return err
		}
	}
	return client.Send(reply)
}

// The start lists the deployed surface ships. Only the round's submarines
// may join them, and each participant must appear exactly once.
func (run *bossRushRun) battleShips(saved string, stats []*protobuf.STATISTICSINFO) ([]uint32, error) {
	var surface []uint32
	if json.Unmarshal([]byte(saved), &surface) != nil || !run.validSurface(surface) {
		return nil, errRefused
	}
	if len(stats) < len(surface) || len(stats) > len(surface)+len(run.Submarine) {
		return nil, errRefused
	}
	ids := make([]uint32, len(stats))
	for i, stat := range stats {
		id := stat.GetShipId()
		if slices.Contains(ids[:i], id) || (!slices.Contains(surface, id) && !slices.Contains(run.Submarine, id)) {
			return nil, errRefused
		}
		ids[i] = id
	}
	for _, id := range surface {
		if !slices.Contains(ids, id) {
			return nil, errRefused
		}
	}
	return ids, nil
}

func (tx *Tx) settleRushShips(run *bossRushRun, req *protobuf.CS_40003, reply *protobuf.SC_40004, byID map[uint32]db.Ship, score, startOil uint32) error {
	commander, err := tx.GetCommander(tx.ctx, tx.commanderID)
	if err != nil {
		return err
	}
	expedition := expeditionTemplates[req.GetData()]
	win, mvp := score > scoreC, reply.GetMvp()
	flagship := uint32(0)
	if first := req.GetStatistics()[0].GetShipId(); slices.Contains(run.Surface[len(run.Results)], first) {
		flagship = first
	}
	ships := settleBattleShips(req.GetStatistics(), byID, expedition, 1, score, flagship, mvp, time.Now())
	reply.ShipExpList = ships.exps
	reply.PlayerExp = proto.Uint32(playerBattleExp(expedition, score, uint32(len(ships.updated)), commander.Level))
	tx.event(ships.events...)
	if ships.techLevel {
		tx.techPointsChanged()
	}
	for _, ship := range ships.updated {
		if err := saveShipBattleState(tx.ctx, tx.Queries, ship); err != nil {
			return err
		}
	}
	if err := tx.addClassProficiency(ships.proficiency, time.Now()); err != nil {
		return err
	}
	if err := addCommanderExp(tx, reply.GetPlayerExp()); err != nil {
		return err
	}
	if win {
		surface, submarine := map[uint32]db.Ship{}, map[uint32]db.Ship{}
		for id, ship := range byID {
			if shipTeam(ship) == teamSubmarine {
				submarine[id] = ship
			} else {
				surface[id] = ship
			}
		}
		run.EndOil += bossRushEndOil(run.limit, startOil, battleEndOil(surface), battleEndOil(submarine))
	}
	return nil
}

// claimBossRush is cmd 2: a cleared round pays its awards and the end oil of its
// battles and marks the series cleared; a lost one pays nothing.
func (tx *Tx) claimBossRush(config activityConfig, run *bossRushRun) ([]*protobuf.DROPINFO, error) {
	if !run.won {
		return nil, nil
	}
	row, ok := bossRushServed(config, run.series)
	if !ok {
		return nil, errRefused
	}
	if err := tx.SpendResource(ResourceOil, run.EndOil); errors.Is(err, ErrNotEnough) {
		logger.WithFields("BossRush", logger.FieldValue("oil", run.EndOil)).Warn("not enough oil left for the end of a boss rush round")
	} else if err != nil {
		return nil, err
	}
	awards := bossRushAwards(row, run.multi)
	if err := tx.grantDrops(awards); err != nil {
		return nil, err
	}
	state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
	if err != nil {
		return nil, err
	}
	kept := readBossRushState(state)
	cleared := &kept.Pass
	if run.multi {
		cleared = &kept.Multi
	}
	changed := false
	if !slices.Contains(*cleared, run.series) {
		*cleared = append(*cleared, run.series)
		slices.Sort(*cleared)
		data, err := json.Marshal(kept)
		if err != nil {
			return nil, err
		}
		state.StrData1, changed = string(data), true
	}
	if row.Count > 0 {
		// one more win of the series today
		ids := gamedata.IDs(config.ConfigData)
		slot := slices.Index(ids, run.series)
		today := bossRushDay(time.Now())
		if state.Data2 != today || len(state.Data1List) != len(ids) {
			state.Data1List = make([]uint32, len(ids))
			state.Data2 = today
		}
		state.Data1List[slot]++
		changed = true
	}
	if changed {
		if err := tx.SaveActivity(tx.ctx, db.SaveActivityParams(state)); err != nil {
			return nil, err
		}
	}
	return awards, nil
}
