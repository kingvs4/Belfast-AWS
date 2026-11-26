package game

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"slices"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

var worldBossAssistMax uint32
var worldBossFighterMax uint32

func loadWorldBossAssistData() error {
	settings, err := gamedata.Gameset()
	if err != nil {
		return err
	}
	worldBossAssistMax = settings["joint_boss_ap_max"]
	if worldBossAssistMax == 0 {
		return gamedata.Missing("gameset", "joint_boss_ap_max")
	}
	worldBossFighterMax = settings["joint_boss_fighter_max"]
	if worldBossFighterMax == 0 {
		return gamedata.Missing("gameset", "joint_boss_fighter_max")
	}
	return nil
}

// Published BWIKI table: META资讯同步, levels 1..15, six damage bands.
// https://wiki.biligame.com/blhx/META资讯同步 (saved local source reference).
// This is a discrete table, not an invented continuous damage formula.
var worldBossAssistPoints = [15][6]uint32{
	{14, 18, 22, 26, 28, 30}, {17, 21, 25, 29, 31, 33}, {20, 24, 28, 32, 34, 36},
	{23, 27, 31, 35, 37, 39}, {26, 30, 34, 38, 40, 42}, {29, 33, 37, 41, 43, 45},
	{32, 36, 40, 44, 46, 48}, {35, 39, 43, 47, 49, 51}, {38, 42, 46, 50, 52, 54},
	{41, 45, 49, 53, 55, 57}, {44, 48, 52, 56, 58, 60}, {47, 51, 55, 59, 61, 63},
	{50, 54, 58, 62, 64, 66}, {53, 57, 61, 65, 67, 69}, {59, 63, 67, 71, 73, 75},
}

func worldBossAssistPt(level, damage, hp uint32) uint32 {
	band := 0
	if damage > 0 && hp > 0 {
		band = 5
		for i, pct := range []uint64{10, 25, 45, 70} {
			if uint64(damage)*100 <= uint64(hp)*pct {
				band = i + 1
				break
			}
		}
	}
	return worldBossAssistPoints[min(max(level, 1), 15)-1][band]
}

func (game *Game) beginOtherWorldBoss(client *connection.Client, req *protobuf.CS_40001) error {
	now := serverNow()
	var key uint32
	err := game.tx(context.Background(), client, func(tx *Tx) error {
		boss, err := visibleWorldBoss(tx.ctx, tx.Queries, tx.commanderID, req.GetData(), now)
		if err != nil {
			return err
		}
		if boss == nil || req.GetData() == tx.commanderID || boss.AutoFightFinishTime != 0 {
			return worldBossNone
		}
		if len(req.GetShipIdList()) == 0 {
			return errRefused
		}
		ships, err := shipsByID(tx.ctx, tx.Queries, tx.commanderID, req.GetShipIdList())
		if err != nil {
			return err
		}
		seen := map[uint32]bool{}
		counts := map[string]int{}
		for _, id := range req.GetShipIdList() {
			ship, ok := ships[id]
			team := shipTeam(ship)
			if !ok || seen[id] || ship.State != 0 || team == teamSubmarine || team == "" {
				return errRefused
			}
			seen[id] = true
			counts[team]++
		}
		if counts[teamMain] < 1 || counts[teamMain] > teamShipMax || counts[teamVanguard] < 1 || counts[teamVanguard] > teamShipMax {
			return errRefused
		}
		if pending, err := tx.PendingWorldBossAssist(tx.ctx, tx.commanderID); err == nil && pending.Generation != 0 && pending.BattleKey != 0 && pending.PendingAt >= now.Unix()-1800 {
			return errRefused
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		generation, err := tx.EnsureWorldBossAssistGeneration(tx.ctx, boss.WorldBoss, false)
		if err != nil {
			return err
		}
		assists, err := tx.WorldBossAssists(tx.ctx, boss.CommanderID, boss.BossLastTime)
		if err != nil {
			return err
		}
		entry := db.WorldBossAssist{Owner: boss.CommanderID, Commander: tx.commanderID, ExpiresAt: boss.BossLastTime, Template: boss.BossTemplateID, Level: boss.BossLv, Generation: generation}
		found := false
		for _, a := range assists {
			if a.Commander == tx.commanderID {
				entry = a
				found = true
				break
			}
		}
		// A stored participant must not carry an old archive/template snapshot
		// into a newly begun current-season battle, even if expiry IDs coincide.
		if entry.Template != boss.BossTemplateID || entry.Level != boss.BossLv {
			entry.Damage = 0
		}
		entry.Template, entry.Level = boss.BossTemplateID, boss.BossLv
		if !found && uint32(len(assists)) >= worldBossFighterMax {
			return refusal{"maximum participants", 6}
		}
		if !archivedWorldBoss(boss.BossTemplateID) {
			count, err := tx.WorldBossAssistAttempts(tx.ctx, tx.commanderID, startOfDay(now).Unix())
			if err != nil {
				return err
			}
			if count >= worldBossAssistMax {
				return refusal{"no assist attempts", 6}
			}
			if err := tx.SpendWorldBossAssistAttempt(tx.ctx, tx.commanderID, startOfDay(now).Unix()); err != nil {
				return err
			}
		}
		if err := tx.ClearPendingWorldBossAssists(tx.ctx, tx.commanderID); err != nil {
			return err
		}
		entry.PendingAt = now.Unix()
		// Bind the actual SC_40002 key to the committed receipt. Keep the old
		// wire range, avoid zero/last key, and do not treat this as anti-cheat.
		lastKey, err := tx.LastWorldBossAssistKey(tx.ctx, tx.commanderID)
		if err != nil {
			return err
		}
		for key == 0 || key == entry.BattleKey || key == lastKey {
			key = 1 + rand.Uint32N(9999)
		}
		entry.BattleKey = key
		if err := tx.SaveLastWorldBossAssistKey(tx.ctx, tx.commanderID, key); err != nil {
			return err
		}
		entry.Ships, err = json.Marshal(req.GetShipIdList())
		if err != nil {
			return err
		}
		if err := tx.SaveWorldBossAssist(tx.ctx, entry); err != nil {
			return err
		}
		if !archivedWorldBoss(entry.Template) {
			tx.event(TaskEvent{SubType: 309, Count: 1})
		}
		return nil
	})
	if err != nil && !refused(err) {
		return err
	}
	if err != nil {
		return client.Send(&protobuf.SC_40002{Result: result(err)})
	}
	return client.Send(&protobuf.SC_40002{Result: result(nil), Key: proto.Uint32(key)})
}

func (game *Game) finishOtherWorldBoss(client *connection.Client, req *protobuf.CS_40003) error {
	now := serverNow()
	reply := &protobuf.SC_40004{Result: result(nil)}
	var hp uint32
	current := false
	var settledGeneration int64
	err := game.tx(context.Background(), client, func(tx *Tx) error {
		entry, err := tx.PendingWorldBossAssist(tx.ctx, tx.commanderID)
		if errors.Is(err, sql.ErrNoRows) {
			return errRefused
		}
		if err != nil {
			return err
		}
		if entry.Owner != req.GetData() || entry.PendingAt < now.Unix()-1800 ||
			entry.BattleKey == 0 || req.Key == nil || req.GetKey() != entry.BattleKey {
			return errRefused
		}
		row, err := tx.GetWorldBoss(tx.ctx, entry.Owner)
		if err != nil {
			return err
		}
		boss := &worldBoss{row}
		if entry.Generation == 0 {
			return worldBossNone
		}
		generation, err := tx.WorldBossAssistGeneration(tx.ctx, entry.Generation)
		if err != nil {
			return err
		}
		if generation.Owner != entry.Owner || generation.ExpiresAt != entry.ExpiresAt || generation.Template != entry.Template || generation.Level != entry.Level {
			return worldBossNone
		}
		current = !generation.Retired
		settledGeneration = entry.Generation
		if current && (boss.BossLastTime != entry.ExpiresAt || boss.BossTemplateID != entry.Template || boss.BossLv != entry.Level) {
			return worldBossNone
		}
		// Owner claiming a defeated boss cannot erase a helper's already-paid
		// battle. Settle its saved receipt once, never damage a replacement boss.
		if !current && !generation.Defeated {
			return worldBossNone
		}
		var fleet []uint32
		if err := json.Unmarshal(entry.Ships, &fleet); err != nil {
			return err
		}
		if len(req.GetStatistics()) == 0 || len(req.GetEnemyInfo()) == 0 {
			return errRefused
		}
		seen := map[uint32]bool{}
		for _, stat := range req.GetStatistics() {
			if stat == nil || !slices.Contains(fleet, stat.GetShipId()) || seen[stat.GetShipId()] || stat.GetHpRest() > fullHP {
				return errRefused
			}
			seen[stat.GetShipId()] = true
		}
		cfg := worldBossLevel(entry.Template, entry.Level)
		damage := uint32(0)
		found := false
		for _, enemy := range req.GetEnemyInfo() {
			if enemy == nil {
				return errRefused
			}
			if enemy.GetEnemyId() == cfg.EnemyID {
				if found {
					return errRefused
				}
				found = true
				damage = enemy.GetDamageTaken()
			}
		}
		if !found {
			return errRefused
		}
		damage = min(damage, cfg.HP)
		actual := uint32(0)
		if current {
			actual = min(damage, boss.BossHp)
			ownDamage := boss.BossDamage
			boss.damage(actual)
			boss.BossDamage = ownDamage // assists must not be attributed to owner
			if boss.BossHp == 0 {
				if boss.BossKillTime == 0 {
					boss.BossKillTime = now.Unix()
				}
				if err := tx.MarkWorldBossAssistDefeated(tx.ctx, entry.Generation); err != nil {
					return err
				}
			}
			hp = boss.BossHp
			if err := boss.save(tx.ctx, tx.Queries); err != nil {
				return err
			}
		}
		entry.Damage = uint32(min(uint64(entry.Damage)+uint64(actual), uint64(^uint32(0))))
		entry.PendingAt = 0
		if err := tx.SaveWorldBossAssist(tx.ctx, entry); err != nil {
			return err
		}
		if !archivedWorldBoss(entry.Template) {
			reply.DropInfo = []*protobuf.DROPINFO{dropInfo(dropTypeMetaPt, worldBossTemplates[entry.Template].MetaID, worldBossAssistPt(entry.Level, damage, cfg.HP))}
			if err := tx.grantDrops(reply.DropInfo); err != nil {
				return err
			}
		}
		return nil
	})
	if refused(err) {
		return client.Send(&protobuf.SC_40004{Result: result(err)})
	}
	if err != nil {
		return err
	}
	if err := client.Send(reply); err != nil {
		return err
	}
	if !current {
		return nil
	}
	game.announceWorldBossHP(client, req.GetData(), settledGeneration)
	return client.PushAfterReply(&protobuf.SC_34508{BossId: proto.Uint32(req.GetData()), Hp: proto.Uint32(hp)})
}
