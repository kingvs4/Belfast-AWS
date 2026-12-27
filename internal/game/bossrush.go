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

// 夜班修复窗口 29 (2026-12-07): ACTIVITY_TYPE_BOSS_RUSH (93), the normal series
// of an activity (51402's 7001 简单, 7002 普通, 7003 困难, 7004 S.P), as
// 缺口修复\K-f1-spec-20261206 describes it. Not done: EX (7005, system 13), the
// commission (auto) mode.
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
// Where it deviates from the spec (决策 D033): the round is kept in memory, not
// in the activity row. The client signs in with data1 == 1
// (BossRushActivity:HasAwards) by sending cmd 2 on its own
// (MainReceiveBossRushAwardsSequence), and its settlement reads the series data
// and settlement data it only has from the battle that just ended; so data1 is
// never set, and a connection (or the server) lost between the last battle and
// cmd 2 forfeits the round's award.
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

// bossRushRun is a commander's round in progress. It lives in memory only.
type bossRushRun struct {
	activity, series uint32
	expeditions      []uint32
	multi            bool
	surface          [][]uint32 // the surface fleet of each battle
	submarine        []uint32
	limit            []uint32 // use_oil_limit
	index            int      // the battle to fight
	startOil         uint32   // paid for the battle begun
	endOil           uint32   // owed for the won battles
	begun, done, won bool
	ex               bool      // an E.X series (补丁 91): system 13, costs and gives nothing
	startedAt        time.Time // cmd 1, for the handover record (补丁 92, recordRushAuto)
	results          []*protobuf.SC_40004
}

// system is the CS_40001 / CS_40003 system of the round's battles.
func (run *bossRushRun) system() uint32 {
	if run.ex {
		return systemBossRushEX
	}
	return systemBossRush
}

var bossRushRuns = struct {
	sync.Mutex
	byCommander map[uint32]*bossRushRun
}{byCommander: map[uint32]*bossRushRun{}}

func bossRushRunOf(commander uint32) *bossRushRun {
	bossRushRuns.Lock()
	defer bossRushRuns.Unlock()
	return bossRushRuns.byCommander[commander]
}

func setBossRushRun(commander uint32, run *bossRushRun) {
	bossRushRuns.Lock()
	defer bossRushRuns.Unlock()
	if run == nil {
		delete(bossRushRuns.byCommander, commander)
		return
	}
	bossRushRuns.byCommander[commander] = run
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
	ctx := context.Background()
	switch req.GetCmd() {
	case 1:
		err := game.startBossRush(ctx, client.CommanderID, config, req)
		if refused(err) {
			return client.Send(&protobuf.SC_11203{Result: result(err)})
		}
		if err != nil {
			return err
		}
		return client.Send(&protobuf.SC_11203{Result: result(nil)})
	case 2:
		reply := &protobuf.SC_11203{Result: result(nil)}
		run := bossRushRunOf(client.CommanderID)
		if run == nil || run.activity != config.ID || !run.done {
			return client.Send(&protobuf.SC_11203{Result: result(errRefused)})
		}
		err := game.tx(ctx, client, func(tx *Tx) (err error) {
			if reply.AwardList, err = tx.claimBossRush(config, run); err != nil {
				return err
			}
			// number[1]: the round's seconds, the series' handover record (补丁 92)
			reply.Number, err = tx.recordRushAuto(run, time.Now())
			return err
		})
		if refused(err) {
			return client.Send(&protobuf.SC_11203{Result: result(err)})
		}
		if err != nil {
			return err
		}
		setBossRushRun(client.CommanderID, nil)
		return client.Send(reply)
	}
	return client.Send(&protobuf.SC_11203{Result: result(errRefused)})
}

func (game *Game) startBossRush(ctx context.Context, commanderID uint32, config activityConfig, req *protobuf.CS_11202) error {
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
	if !multi && battles > 1 && row.WhetherSingle != 1 {
		return errRefused
	}
	ex := row.Type == bossRushTypeEX
	if ex && !multi {
		return errRefused // E.X is multi-team only (BossRushSeriesData: IsSingleFight false)
	}
	submarineFleet := base + uint32(battles)
	if len(req.GetArgList2()) != 0 && !slices.Equal(req.GetArgList2(), []uint32{submarineFleet}) {
		return errRefused
	}
	// the series before it must have been cleared
	state, err := activityState(ctx, game.DB.Queries, commanderID, config)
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
	fleets, err := bossRushFleets(ctx, game.DB.Queries, commanderID, config.ID, append(slices.Clone(surfaceIDs), submarineFleet)...)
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
	owned, err := shipsByID(ctx, game.DB.Queries, commanderID, all)
	if err != nil {
		return err
	}
	if len(owned) != len(slices.Compact(slices.Sorted(slices.Values(all)))) {
		return errRefused
	}
	run := &bossRushRun{
		activity: config.ID, series: series, expeditions: row.Expedition, multi: multi,
		limit: row.UseOilLimit, ex: ex, startedAt: time.Now(),
	}
	if len(req.GetArgList2()) != 0 {
		// the client sends the submarine fleet only when it has ships
		run.submarine = fleets[len(surfaceIDs)]
	}
	for i := 0; i < battles; i++ {
		run.surface = append(run.surface, fleets[min(i, len(surfaceIDs)-1)])
	}
	// one round at a time: a new one replaces an unfinished or unclaimed one
	setBossRushRun(commanderID, run)
	return nil
}

func fleetRange(base uint32, n int) []uint32 {
	ids := make([]uint32, n)
	for i := range ids {
		ids[i] = base + uint32(i)
	}
	return ids
}

// beginBossRush is CS_40001 system 12: the next battle of the started round.
// The fleet spends its entry oil and morale as in a daily stage.
func (game *Game) beginBossRush(client *connection.Client, req *protobuf.CS_40001) error {
	ctx := context.Background()
	deny := func(err error) error { return client.Send(&protobuf.SC_40002{Result: result(err)}) }
	run := bossRushRunOf(client.CommanderID)
	ships := req.GetShipIdList()
	if run == nil || run.begun || run.done || req.GetSystem() != run.system() || req.GetData() != run.expeditions[run.index] || len(ships) == 0 ||
		len(slices.Compact(slices.Sorted(slices.Values(ships)))) != len(ships) {
		return deny(errRefused)
	}
	for _, id := range ships {
		if !slices.Contains(run.surface[run.index], id) {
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
	if run.ex {
		// battle_cost_template 13: no oil, no morale
		run.begun, run.startOil = true, 0
		return client.Send(&protobuf.SC_40002{Result: result(nil), Key: proto.Uint32(rand.Uint32N(10000))})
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
	run.begun, run.startOil = true, start
	return client.Send(&protobuf.SC_40002{Result: result(nil), Key: proto.Uint32(rand.Uint32N(10000))})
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
	ctx, now := context.Background(), time.Now()
	deny := func(err error) error { return client.Send(&protobuf.SC_40004{Result: result(err)}) }
	run := bossRushRunOf(client.CommanderID)
	if run == nil || !run.begun || run.done || req.GetSystem() != run.system() || req.GetData() != run.expeditions[run.index] || len(req.GetStatistics()) == 0 {
		return deny(errRefused)
	}
	expedition, known := expeditionTemplates[req.GetData()]
	if !known {
		return deny(errRefused)
	}
	statShips := make([]uint32, len(req.GetStatistics()))
	for i, stat := range req.GetStatistics() {
		statShips[i] = stat.GetShipId()
		if !slices.Contains(run.surface[run.index], statShips[i]) && !slices.Contains(run.submarine, statShips[i]) {
			return deny(errRefused)
		}
	}
	byID, err := shipsByID(ctx, game.DB.Queries, client.CommanderID, statShips)
	if err != nil {
		return err
	}
	if run.ex {
		return game.finishBossRushEX(client, req, run, statShips, byID)
	}
	commander, err := game.DB.GetCommander(ctx, client.CommanderID)
	if err != nil {
		return err
	}
	score := min(req.GetScore(), scoreS)
	win := score > scoreC
	mvp := battleMVP(req.GetStatistics(), byID)
	flagship := uint32(0)
	if first := statShips[0]; slices.Contains(run.surface[run.index], first) {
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
		return addCommanderExp(tx, reply.GetPlayerExp())
	})
	if refused(err) {
		return deny(err)
	}
	if err != nil {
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
		run.endOil += bossRushEndOil(run.limit, run.startOil, battleEndOil(surface), battleEndOil(submarine))
	}
	return endBossRushBattle(client, run, reply, win)
}

// endBossRushBattle keeps a finished battle's reply, moves the round on (a loss
// or the last win ends it, with the SC_40009 the client reads at cmd 2, pushed
// after the reply it takes the score from) and sends the reply.
func endBossRushBattle(client *connection.Client, run *bossRushRun, reply *protobuf.SC_40004, win bool) error {
	run.results = append(run.results, reply)
	run.begun = false
	switch {
	case !win:
		run.done, run.won = true, false
	case run.index+1 >= len(run.expeditions):
		run.done, run.won = true, true
	default:
		run.index++
	}
	if run.done {
		settlement := &protobuf.SC_40009{Re40004: run.results, System: proto.Uint32(run.system()), Arg1: proto.Uint32(run.series)}
		if err := client.PushAfterReply(settlement); err != nil {
			return err
		}
	}
	return client.Send(reply)
}

// finishBossRushEX is CS_40003 system 13 (补丁 91): battle_cost_template 13
// gives no ship or commander exp and no affinity, so the ships are listed with
// exp 0 and intimacy 10000 and nothing is saved; a win counts for the tasks,
// the sub_type 108 ones with the battle's number in the round.
func (game *Game) finishBossRushEX(client *connection.Client, req *protobuf.CS_40003, run *bossRushRun, statShips []uint32, byID map[uint32]db.Ship) error {
	ctx := context.Background()
	score := min(req.GetScore(), scoreS)
	win := score > scoreC
	mvp := battleMVP(req.GetStatistics(), byID)
	reply := &protobuf.SC_40004{Result: result(nil), Mvp: proto.Uint32(mvp), PlayerExp: proto.Uint32(0)}
	for _, id := range statShips {
		if _, ok := byID[id]; !ok {
			continue
		}
		reply.ShipExpList = append(reply.ShipExpList, &protobuf.SHIP_EXP{ShipId: proto.Uint32(id), Exp: proto.Uint32(0), Intimacy: proto.Uint32(maxIntimacy)})
	}
	if win {
		err := game.tx(ctx, client, func(tx *Tx) error {
			tx.event(TaskEvent{SubType: TaskSubWin, Count: 1})
			if score >= scoreA {
				tx.event(TaskEvent{SubType: TaskSubWinA, Count: 1})
			}
			if score >= scoreS {
				tx.event(TaskEvent{SubType: TaskSubWinS, Count: 1})
			}
			tx.event(TaskEvent{SubType: TaskSubBossRushEXWin, Target: uint32(run.index + 1), Count: 1})
			return nil
		})
		if refused(err) {
			return client.Send(&protobuf.SC_40004{Result: result(err)})
		}
		if err != nil {
			return err
		}
	}
	return endBossRushBattle(client, run, reply, win)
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
	if err := tx.SpendResource(ResourceOil, run.endOil); errors.Is(err, ErrNotEnough) {
		logger.WithFields("BossRush", logger.FieldValue("oil", run.endOil)).Warn("not enough oil left for the end of a boss rush round")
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
