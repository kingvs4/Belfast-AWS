package game

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/logger"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// const.lua SYSTEM_*: what a battle is
const (
	systemScenario = 1 // a battle on a campaign map
	systemDuel     = 3 // an exercise
)

// ys.Battle.BattleConst.BattleScore: above C is a win (Chapter:writeBack)
const (
	scoreC = 1
	scoreA = 3
	scoreS = 4
)

// The client never computes battle exp: BattleGateScenario adds the reply's
// ship_exp_list and player_exp (FinishStageCommand.addShipsExp,
// GeneralPlayerCosume) and no table has the rates, which are server-side
// (battleExp, server/battle_exp.json).
const (
	// scenarioExpRate: the capture's ship exp is expedition exp x rank x morale
	// x 2 (x flagship / mvp), its commander exp the wiki's A-rank exp x rank
	// x 2 ("2x" rows); the client data doesn't say where the 2 comes from.
	scenarioExpRate = 2
	maxIntimacy     = 10000
	// scenarioPlayerExp is the commander exp of a won campaign battle in the
	// capture (3 ships, a level 1 and a level 2 stage), what a win gives
	// without server/battle_exp.json.
	scenarioPlayerExp = 65
	// scenarioGold / scenarioBossGold are the coins (Coins, 59001 in the
	// award lists) a won normal / boss battle dropped in the capture; the
	// amount isn't in the client data.
	scenarioGold     = 9
	scenarioBossGold = 44
	// a boss battle's draws from the chapter's award pools (capture: one tech
	// pack, three gear parts, one ship)
	bossTechPacks = 1
	bossGearParts = 3
	bossShips     = 1
)

// handleBeginStage starts a battle (BeginStageCommand.SendRequest, CS_40001).
// key is the token the client mixes into its CS_40003 check value; ships
// lose battle_consume_energy morale (the client does the same on result 0).
// On a campaign map the fleet must stand on the enemy being fought; a daily
// challenge must be playable and costs the fleet's start oil
// (battleStartOil, refused without enough).
func (game *Game) handleBeginStage(client *connection.Client, req *protobuf.CS_40001) error {
	ctx := context.Background()
	if req.GetSystem() == systemBossRush {
		return game.beginBossRush(client, req)
	}
	if req.GetSystem() == systemBossSingleVariable {
		return game.beginClue(client, req)
	}
	if req.GetSystem() == systemBossRushEX {
		return game.beginBossRush(client, req) // 补丁 91: E.X, the round's system is checked there
	}
	if req.GetSystem() == systemDuel {
		return game.beginDuel(client, req)
	}
	if req.GetSystem() == systemGuild {
		return game.beginGuildBoss(client, req)
	}
	if req.GetSystem() == systemChallenge {
		return game.beginChallenge(client, req)
	}
	if req.GetSystem() == systemLimitChallenge {
		return game.beginLimitChallenge(client, req)
	}
	if req.GetSystem() == systemWorldBoss {
		return game.beginWorldBoss(client, req)
	}
	if req.GetSystem() == systemWorld {
		return game.beginWorld(client, req)
	}
	var scenario *chapterSession
	if req.GetSystem() == systemScenario {
		var err error
		scenario, err = loadChapter(ctx, game.DB.Queries, client.CommanderID)
		if err != nil {
			return err
		}
		if scenario == nil {
			return client.Send(&protobuf.SC_40002{Result: result(errRefused)})
		}
		group := scenario.groupForShips(req.GetShipIdList())
		if scenario.cellForGroup(group, req.GetData()) == nil {
			return client.Send(&protobuf.SC_40002{Result: result(errRefused)})
		}
	}
	if req.GetSystem() == systemActBoss {
		// a normal stage of a running boss battle (activityboss52.go)
		err := game.checkActBossBegin(ctx, client.CommanderID, req.GetData(), time.Now())
		if refused(err) {
			return client.Send(&protobuf.SC_40002{Result: result(err)})
		}
		if err != nil {
			return err
		}
	}
	if req.GetSystem() == systemBossSingle {
		// a stage of a running single boss page (activitybosssingle.go)
		err := game.checkBossSingleBegin(ctx, client.CommanderID, req, time.Now())
		if refused(err) {
			return client.Send(&protobuf.SC_40002{Result: result(err)})
		}
		if err != nil {
			return err
		}
	}
	if req.GetSystem() == systemRoutine || req.GetSystem() == systemSubRoutine {
		err := checkDailyBegin(ctx, game.DB.Queries, client.CommanderID, req.GetData(), time.Now())
		if refused(err) {
			return client.Send(&protobuf.SC_40002{Result: result(err)})
		}
		if err != nil {
			return err
		}
	}
	byID, err := shipsByID(ctx, game.DB.Queries, client.CommanderID, req.GetShipIdList())
	if err != nil {
		return err
	}
	err = game.tx(ctx, client, func(tx *Tx) error {
		if req.GetSystem() == systemScenario {
			if err := tx.beginCampaignBattle(req, byID); err != nil {
				return err
			}
			// Campaign entry oil is separate from per-battle oil. For the
			// existing paid campaign templates, the client consumes the
			// surface fleet's start cost after CS_40002 succeeds.
			if scenario.template.oil > 0 {
				if err := tx.SpendResource(ResourceOil, battleStartOil(byID)); err != nil {
					return err
				}
			}
		}
		// a daily challenge costs its start oil now (BattleGateRoutine /
		// BattleGateSubRoutine.Entrance), its end oil on a win (finishDaily)
		// so does a boss battle's stage (BattleGateActBoss.Entrance, finishActBoss)
		// and a single boss stage (BattleGateBossSingle.Entrance, finishBossSingle)
		if req.GetSystem() == systemRoutine || req.GetSystem() == systemSubRoutine || req.GetSystem() == systemActBoss || req.GetSystem() == systemBossSingle {
			if err := tx.SpendResource(ResourceOil, battleStartOil(byID)); err != nil {
				return err
			}
		}
		for _, id := range req.GetShipIdList() {
			ship, ok := byID[id]
			if !ok {
				continue
			}
			ship.Energy -= min(ship.Energy, battleConsumeEnergy)
			if err := saveShipBattleState(ctx, tx.Queries, ship); err != nil {
				return err
			}
		}
		return nil
	})
	if refused(err) {
		return client.Send(&protobuf.SC_40002{Result: result(err)})
	}
	if err != nil {
		return err
	}
	return client.Send(&protobuf.SC_40002{Result: result(nil), Key: proto.Uint32(rand.Uint32N(10000))})
}

// battleCell is the cell the active fleet fights on, if it holds expedition id.
func (session *chapterSession) battleCell(id uint32) *protobuf.CHAPTERCELLINFO_P13 {
	return session.cellForGroup(session.activeGroup(), id)
}

// cellForGroup checks the enemy directly beneath the selected fleet.
func (session *chapterSession) cellForGroup(group *protobuf.GROUPINCHAPTER_P13, id uint32) *protobuf.CHAPTERCELLINFO_P13 {
	if group == nil {
		return nil
	}
	cell := session.cell(group.GetPos().GetRow(), group.GetPos().GetColumn())
	if !isEnemyCell(cell) || cell.GetItemId() != id {
		return nil
	}
	return cell
}

// handleFinishStage settles a battle (FinishStageCommand.SendRequest,
// CS_40003). On a campaign map a win (score above C) disables the enemy's
// cell (an ambush's is cleared), the fleet spends one ammo and keeps its hp.
// The reply's ship_exp_list is exp gained (the client levels ships itself),
// intimacy is 10000 + affinity gained, energy extra morale spent;
// commander_exp the EXP of the fleet's meowfficers (grantBattleMeowfficerExp);
// drop_info is added by the client through PlayerConst.addTranDrop, new
// ships come in SC_12042 right after, then the mailbox counts (SC_30001).
func (game *Game) handleFinishStage(client *connection.Client, req *protobuf.CS_40003) error {
	ctx := context.Background()
	if req.GetSystem() == systemBossRush {
		return game.finishBossRush(client, req)
	}
	if req.GetSystem() == systemBossSingleVariable {
		return game.finishClue(client, req)
	}
	if req.GetSystem() == systemBossRushEX {
		return game.finishBossRush(client, req)
	}
	if req.GetSystem() == systemDuel {
		return game.finishDuel(client, req)
	}
	if req.GetSystem() == systemGuild {
		return game.finishGuildBoss(client, req)
	}
	if req.GetSystem() == systemChallenge {
		return game.finishChallenge(client, req)
	}
	if req.GetSystem() == systemLimitChallenge {
		return game.finishLimitChallenge(client, req)
	}
	if req.GetSystem() == systemWorldBoss {
		return game.finishWorldBoss(client, req)
	}
	if req.GetSystem() == systemWorld {
		return game.finishWorld(client, req)
	}
	if req.GetSystem() == systemRoutine || req.GetSystem() == systemSubRoutine {
		return game.finishDaily(client, req)
	}
	if req.GetSystem() == systemActBoss {
		return game.finishActBoss(client, req)
	}
	if req.GetSystem() == systemBossSingle {
		return game.finishBossSingle(client, req)
	}
	if req.GetSystem() != systemScenario {
		return client.Send(&protobuf.SC_40004{Result: result(nil)})
	}
	reply := &protobuf.SC_40004{Result: result(nil)}
	// capture: task progress and archive updates (SC_17002) before the
	// result, the new ships (SC_12042) after it
	err := game.tx(ctx, client, func(tx *Tx) error {
		queries := tx.Queries
		begun, err := queries.CampaignBattleBeginning(ctx, client.CommanderID)
		if errors.Is(err, sql.ErrNoRows) {
			return errRefused
		}
		if err != nil {
			return err
		}
		var ids []uint32
		if err := json.Unmarshal(begun.ShipIDs, &ids); err != nil {
			return errRefused
		}
		session, err := loadChapter(ctx, queries, client.CommanderID)
		if err != nil {
			return err
		}
		if session == nil {
			return errRefused
		}
		group := session.groupForShips(ids)
		if err := validateCampaignFinish(session, group, begun, ids, req); err != nil {
			return err
		}
		cell := session.cellForGroup(group, req.GetData())
		expedition, known := expeditionTemplates[req.GetData()]
		if cell == nil || !known {
			return errRefused
		}
		score := min(req.GetScore(), scoreS)
		win := score > scoreC
		if _, known := battleExp.ship[score]; !known {
			logger.WithFields("Battle", logger.FieldValue("score", score)).Warn("no ship exp rate for this score, ships get no exp")
		}

		statShips := make([]uint32, len(req.GetStatistics()))
		for i, stat := range req.GetStatistics() {
			statShips[i] = stat.GetShipId()
		}
		byID, err := shipsByID(ctx, queries, client.CommanderID, append(statShips, ids...))
		if err != nil {
			return err
		}
		// Fetch the whole deployed submarine group, including its flagship, to
		// validate its hunting range even if only another sub appears in stats.
		var deployedIDs []uint32
		for _, sub := range session.info.SubmarineGroupList {
			for _, ship := range sub.ShipList {
				deployedIDs = append(deployedIDs, ship.GetId())
			}
		}
		deployed, err := shipsByID(ctx, queries, client.CommanderID, deployedIDs)
		if err != nil {
			return err
		}
		for id, ship := range deployed {
			byID[id] = ship
		}
		bonuses, err := chapterSubmarineEquipment(ctx, queries, client.CommanderID, deployed)
		if err != nil {
			return err
		}
		subGroups, subShips, err := session.scenarioStatGroups(group, req.GetStatistics(), byID, bonuses)
		if err != nil {
			return err
		}
		surfaceShips := make(map[uint32]db.Ship)
		for _, id := range statShips {
			if ship := byID[id]; shipTeam(ship) != teamSubmarine {
				surfaceShips[id] = ship
			}
		}
		commander, err := queries.GetCommander(ctx, client.CommanderID)
		if err != nil {
			return err
		}

		var events []TaskEvent
		var bossShips []TaskEvent
		if win {
			events = append(events, TaskEvent{SubType: TaskSubWin, Count: 1})
			// Count one win per matching task, even for two forms of a ship
			// or two eligible groups. Only the validated participants count.
			groups := make([]uint32, len(statShips))
			for i, id := range statShips {
				groups[i] = shipGroup(byID[id].TemplateID)
			}
			events = append(events, TaskEvent{SubType: TaskSubShipWin, ShipGroups: groups, Count: 1})
			tx.metaEvents = append(tx.metaEvents, TaskEvent{SubType: metaShipWin, Target: expedition.Level, ShipGroups: groups, Count: 1})
			if score >= scoreA {
				events = append(events, TaskEvent{SubType: TaskSubWinA, Count: 1})
			}
			if score >= scoreS {
				events = append(events, TaskEvent{SubType: TaskSubWinS, Count: 1})
			}
			if expedition.isBoss() {
				// task_data_template sub_type 21 names the chapter whose boss is
				// defeated in target_id (a list of chapter ids, or 0 for any): an
				// event with no Target only counts for the "any" ones
				events = append(events, TaskEvent{SubType: TaskSubDefeatBoss, Target: session.template.id, Count: 1})
				// "defeat the boss with ship X": the ships of the fleet that won it
				// (taskshipboss.go), the boss being the cell's expedition
				bossShips = shipBossEvents(req.GetData(), req.GetStatistics(), byID)
				events = append(events, bossShips...)
			}
			if kills := uint32(len(req.GetKillIdList())); kills > 0 {
				events = append(events, TaskEvent{SubType: TaskSubDefeatEnemy, Count: kills})
			}
		}
		mvp := battleMVP(req.GetStatistics(), byID)
		reply.Mvp = proto.Uint32(mvp)
		flagship := uint32(0)
		if len(group.ShipList) > 0 {
			flagship = group.ShipList[0].GetId()
		}
		for _, stat := range req.GetStatistics() {
			for _, deployed := range append([]*protobuf.GROUPINCHAPTER_P13{group}, subGroups...) {
				for _, inChapter := range deployed.ShipList {
					if _, ok := byID[stat.GetShipId()]; ok && inChapter.GetId() == stat.GetShipId() {
						inChapter.HpRant = proto.Uint32(min(stat.GetHpRest(), fullHP))
					}
				}
			}
		}
		// The card modifies ship EXP only for chapter battles. Apply it
		// before the normal rounding, once for all validated participants.
		now := time.Now()
		grants, err := winterCardHistory(ctx, queries, client.CommanderID, now)
		if err != nil {
			return err
		}
		rate := float64(scenarioExpRate)
		if winterBenefits[activeWinterGrant(grants, now.Unix()).id].Kind == "ship_battle_exp" {
			rate *= 1.03
		}
		ships := settleBattleShips(req.GetStatistics(), byID, expedition, rate, score, flagship, mvp, now)
		events = append(events, ships.events...)
		reply.ShipExpList = ships.exps
		updated, proficiency, techLevel := ships.updated, ships.proficiency, ships.techLevel
		group.Bullet = proto.Uint32(group.GetBullet() - min(group.GetBullet(), 1))
		reply.PlayerExp = proto.Uint32(playerBattleExp(expedition, score, uint32(len(updated)), commander.Level))

		if win {
			if cell.GetItemType() == attachAmbush {
				setCell(cell, attachNone, 0, 0)
			} else {
				cell.ItemFlag = proto.Uint32(cellFlagDisabled)
			}
			group.KillCount = proto.Uint32(group.GetKillCount() + 1)
			session.info.KillCount = proto.Uint32(session.info.GetKillCount() + 1)
			session.info.ContinuousKillCount = proto.Uint32(session.info.GetContinuousKillCount() + 1)
			reply.DropInfo = scenarioDrops(session.template, expedition)
		} else {
			session.info.ContinuousKillCount = proto.Uint32(0)
		}

		if err := queries.DeleteCampaignBattleBeginning(ctx, client.CommanderID); err != nil {
			return err
		}
		if err := tx.addRecords(db.AddRecordsParams{Attacks: 1, Wins: boolFlag(win)}); err != nil {
			return err
		}
		endOil := uint32(0)
		if win && len(subShips) > 0 {
			endOil += session.limitBattleEndOil(2, 0, battleEndOil(subShips))
		}
		if win && session.template.oil > 0 && len(surfaceShips) > 0 {
			limitIndex := 0
			if expedition.isBoss() {
				limitIndex = 1
			}
			startedShips := make(map[uint32]db.Ship, len(ids))
			for _, id := range ids {
				if ship, owned := byID[id]; owned {
					startedShips[id] = ship
				}
			}
			endOil += session.limitBattleEndOil(limitIndex, battleStartOil(startedShips), battleEndOil(surfaceShips))
		}
		if err := tx.SpendResource(ResourceOil, endOil); err != nil {
			return err
		}
		for _, sub := range subGroups {
			sub.Bullet = proto.Uint32(sub.GetBullet() - 1)
		}
		if len(subGroups) > 0 {
			tx.event(TaskEvent{SubType: 184, Count: 1})
		}
		tx.newShipsAfterReply = true
		if remasterChapters[session.template.id] {
			tx.event(TaskEvent{SubType: 142, Count: 1})
		}
		tx.event(events...)
		if err := tx.recordAvatarFrameBoss(session.template.id, bossShips); err != nil {
			return err
		}
		if win {
			if err := tx.recordPTBattle(uint32(len(req.GetKillIdList()))); err != nil {
				return err
			}
		}
		if techLevel {
			tx.techPointsChanged()
		}
		// scenarioStatGroups already checked ownership and uniqueness. Count
		// only participants, in the transaction consuming this battle's start.
		for _, ship := range updated {
			if win && ownableShips[ship.TemplateID].blueprint {
				if err := tx.AddShipVictory(ctx, ship.ID); err != nil {
					return err
				}
			}
			if err := saveShipBattleState(ctx, queries, ship); err != nil {
				return err
			}
		}
		if win {
			progress, err := chapterProgress(ctx, queries, client.CommanderID, session.template.id)
			if err != nil {
				return err
			}
			if expedition.isBoss() {
				progress.KillBossCount++
				if progress.KillBossCount == 1 {
					reply.DropInfo = addChapterClearDrops(reply.DropInfo, session.template.id)
				}
				if reply.DropInfo, err = tx.loveLetterBattleDrops(reply.DropInfo, session.template.id, updated, time.Now()); err != nil {
					return err
				}
				if reply.DropInfo, err = tx.puzzleConnectDrops(reply.DropInfo, session.template.id, time.Now()); err != nil {
					return err
				}
				if reply.DropInfo, err = tx.fireworkDrops(reply.DropInfo, session.template.id, time.Now()); err != nil {
					return err
				}
			} else {
				progress.KillEnemyCount++
			}
			if err := queries.SaveChapterProgress(ctx, db.SaveChapterProgressParams(progress)); err != nil {
				return err
			}
		}
		if err := addCommanderExp(tx, reply.GetPlayerExp()); err != nil {
			return err
		}
		if win {
			var err error
			if reply.CommanderExp, err = tx.grantBattleMeowfficerExp(session.template, expedition, group, updated); err != nil {
				return err
			}
		}
		if reply.DropInfo, err = tx.grantDropsForReply(reply.DropInfo, time.Now()); err != nil {
			return err
		}
		if err := tx.recordChapterDrops(session.template.id, reply.DropInfo); err != nil {
			return err
		}
		if err := tx.addClassProficiency(proficiency, time.Now()); err != nil {
			return err
		}
		return session.save(ctx, queries, client.CommanderID)
	})
	if refused(err) {
		return client.Send(&protobuf.SC_40004{Result: result(err)})
	}
	if err != nil {
		return err
	}
	// capture: the mailbox counts follow the result (mail arrived meanwhile)
	counts, err := mailCounts(ctx, game.DB.Queries, client.CommanderID)
	if err != nil {
		return err
	}
	if err := client.PushAfterReply(counts); err != nil {
		return err
	}
	return client.Send(reply)
}

// limitBattleEndOil applies ChapterLevelData:getFleetCost's loop cap after
// subtracting what was spent at the start of the battle.
func (session *chapterSession) limitBattleEndOil(index int, start, end uint32) uint32 {
	limits := session.template.oilLimits
	if session.info.GetLoopFlag() != 1 || index >= len(limits) || limits[index] == nil || *limits[index] < 0 {
		return end
	}
	remaining := max(*limits[index]-int64(start), 0)
	return uint32(min(remaining, int64(end)))
}

// feedsClass tells whether a ship's battle exp, once added (addShipExp),
// gives the lecture hall proficiency (FinishStageCommand.addShipsExp with
// accumulate, as BattleGateScenario passes): a ship that can_get_proficency
// above gameset level_get_proficency, or at its max level with exp left.
func feedsClass(ship db.Ship) bool {
	return shipLevelings[ship.TemplateID].accumulate &&
		(ship.Level > levelGetProficency || ship.Level == ship.MaxLevel && ship.Exp > 0)
}

// battleMVP is the ship of the statistics that dealt the most damage (the
// first one on a tie), among byID's.
func battleMVP(stats []*protobuf.STATISTICSINFO, byID map[uint32]db.Ship) uint32 {
	mvp, best := uint32(0), uint32(0)
	for _, stat := range stats {
		if _, ok := byID[stat.GetShipId()]; ok && (mvp == 0 || stat.GetDamageCause() > best) {
			mvp, best = stat.GetShipId(), stat.GetDamageCause()
		}
	}
	return mvp
}

// battleShips is what a battle's ships get (settleBattleShips).
type battleShips struct {
	exps        []*protobuf.SHIP_EXP // SC_40004 ship_exp_list
	updated     []db.Ship            // to save (saveShipBattleState)
	proficiency []uint32             // exps the lecture hall takes a share of
	techLevel   bool                 // a ship reached level 120: pt_level
	events      []TaskEvent          // the exp earned (TaskSubSortieExp)
}

// settleBattleShips gives the ships of a battle's statistics (the ones of
// byID) their exp (FinishStageCommand.addShipsExp: exp of each, added by
// the client with accumulate) and, on a win, affinity (intimacy 10000 +
// affinity gained).
func settleBattleShips(stats []*protobuf.STATISTICSINFO, byID map[uint32]db.Ship, expedition expeditionTemplate, systemRate float64, score, flagship, mvp uint32, now time.Time) battleShips {
	var result battleShips
	bonus := activeBlackSunExp(now)
	for _, stat := range stats {
		ship, ok := byID[stat.GetShipId()]
		if !ok {
			continue
		}
		// Like group 30 (sitelasibao_expup_desc), 2000 means +20%.
		// Use the real group even for event variants. Unknown templates
		// must not qualify through shipGroup's numeric fallback.
		rate := systemRate
		if bonus[ownableShips[ship.TemplateID].GroupType] {
			rate *= 1.2
		}
		gained := shipBattleExp(expedition, rate, score, ship, ship.ID == flagship, ship.ID == mvp)
		result.events = append(result.events, TaskEvent{SubType: TaskSubSortieExp, Count: gained})
		affinity := uint32(0)
		if score > scoreC {
			affinity = battleAffinity(ship.ID == flagship, ship.ID == mvp)
		}
		result.exps = append(result.exps, &protobuf.SHIP_EXP{
			ShipId:   proto.Uint32(ship.ID),
			Exp:      proto.Uint32(gained),
			Intimacy: proto.Uint32(maxIntimacy + affinity),
		})
		before := ship.Level
		addShipExp(&ship, gained)
		result.techLevel = result.techLevel || (before < techShipLevel && ship.Level >= techShipLevel)
		if feedsClass(ship) {
			result.proficiency = append(result.proficiency, gained)
		}
		ship.Intimacy = min(ship.Intimacy+affinity, maxIntimacy)
		result.updated = append(result.updated, ship)
	}
	return result
}

// battleAffinity is the affinity (intimacy, 1/100) a win gives. It is random
// server-side; the ranges cover what the capture's two battles gave (4-5 for
// any ship, 4-9 for the flagship, 8-14 for the MVP).
func battleAffinity(flagship, mvp bool) uint32 {
	gain := 4 + rand.Uint32N(2)
	if flagship {
		gain += rand.Uint32N(6)
	}
	if mvp {
		gain += 4 + rand.Uint32N(6)
	}
	return gain
}

func saveShipBattleState(ctx context.Context, queries *db.Queries, ship db.Ship) error {
	return queries.UpdateShipBattleState(ctx, db.UpdateShipBattleStateParams{
		Level:       ship.Level,
		Exp:         ship.Exp,
		Intimacy:    ship.Intimacy,
		Energy:      ship.Energy,
		ID:          ship.ID,
		CommanderID: ship.CommanderID,
	})
}

// scenarioDrops rolls a won battle's loot. Drop tables live server-side; this
// follows the capture: coins for every battle, and for a boss a Specialized
// Core plus draws from the chapter's award pools (tech pack, gear parts, a
// ship), in the capture's order.
func scenarioDrops(template *chapterTemplate, expedition expeditionTemplate) []*protobuf.DROPINFO {
	if !expedition.isBoss() {
		return []*protobuf.DROPINFO{dropInfo(dropTypeResource, ResourceGold, scenarioGold)}
	}
	drops := []*protobuf.DROPINFO{
		dropInfo(dropTypeVItem, vitemSpecializedCore, 1),
		dropInfo(dropTypeResource, ResourceGold, scenarioBossGold),
	}
	var techPacks, parts, ships []dropRef
	for _, award := range template.awards {
		pool := dropPools[award]
		if len(pool) == 0 {
			continue
		}
		switch {
		case pool[0].kind == dropTypeShip:
			ships = pool
		case pool[0].id >= 30000:
			techPacks = pool
		default:
			parts = pool
		}
	}
	drops = appendDraws(drops, techPacks, bossTechPacks)
	drops = appendDraws(drops, parts, bossGearParts)
	return appendDraws(drops, ships, bossShips)
}

// appendDraws draws count times from pool, merging repeats (the capture's
// "17041 x2").
func appendDraws(drops []*protobuf.DROPINFO, pool []dropRef, count int) []*protobuf.DROPINFO {
	if len(pool) == 0 {
		return drops
	}
	start := len(drops)
	for range count {
		ref := pool[rand.IntN(len(pool))]
		merged := false
		for _, existing := range drops[start:] {
			if ref.kind != dropTypeShip && existing.GetType() == ref.kind && existing.GetId() == ref.id {
				existing.Number = proto.Uint32(existing.GetNumber() + 1)
				merged = true
			}
		}
		if !merged {
			drops = append(drops, dropInfo(ref.kind, ref.id, 1))
		}
	}
	return drops
}
