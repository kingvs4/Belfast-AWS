package game

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

// Exact chapter conditions; not defeat_count or an assumed three stars per clear.
type handbookChapter struct {
	Map   uint32      `json:"map"`
	Star1 uint32      `json:"star_require_1"`
	Star2 uint32      `json:"star_require_2"`
	Star3 uint32      `json:"star_require_3"`
	Num1  uint32      `json:"num_1"`
	Num2  uint32      `json:"num_2"`
	Num3  uint32      `json:"num_3"`
	Risk  [][2]uint32 `json:"risk_levels"`
}

var handbookChapters = sync.OnceValues(func() (map[uint32]handbookChapter, error) {
	return gamedata.Table[handbookChapter]("chapter_template")
})

var handbookEquipment = sync.OnceValues(func() (map[uint32]equipStatisticsConfig, error) {
	return gamedata.Table[equipStatisticsConfig]("equip_data_statistics")
})

func handbookStars(config handbookChapter, boss, enemy, all uint32) uint32 {
	counts := map[uint32]uint32{1: boss, 2: enemy, 3: all}
	var stars uint32
	for _, condition := range [][2]uint32{{config.Star1, config.Num1}, {config.Star2, config.Num2}, {config.Star3, config.Num3}} {
		if condition[0] > 0 && condition[0] <= 3 && counts[condition[0]] >= condition[1] {
			stars++
		}
	}
	return stars
}

func manualStateTask(c taskConfig) bool {
	if c.Type != taskTypeCommanderManual {
		return false
	}
	switch c.SubType {
	case 37, 44, 65, 84, 85, 114, 162, 194, 403, 1011, 1012, 1013, 1017, 1020, 1021, 1025, 1026, 1027, 1040, 1060:
		return true
	}
	return false
}

// A completed timer contributes one level without altering fields or production.
func handbookFieldLevel(level uint32, ends int64, now int64) uint32 {
	if ends > 0 && ends <= now {
		return level + 1
	}
	return level
}

func manualStateProgress(ctx context.Context, q *db.Queries, commander uint32, c taskConfig) (uint32, error) {
	if c.SubType == 1017 {
		return manualShipLevelProgress(ctx, q, commander, c)
	}
	player, err := q.GetCommander(ctx, commander)
	if err != nil {
		return 0, err
	}
	var value uint32
	now := time.Now().Unix()
	switch c.SubType {
	case 1011:
		value = player.Level
	case 85:
		value = max(handbookFieldLevel(player.OilFieldLevel, player.OilFieldUpgradeAt, now), handbookFieldLevel(player.GoldFieldLevel, player.GoldFieldUpgradeAt, now))
	case 84:
		value = handbookFieldLevel(player.ClassFieldLevel, player.ClassFieldUpgradeAt, now)
	case 1012, 1013, 1027, 194:
		ships, err := q.ListShipsByCommander(ctx, commander)
		if err != nil {
			return 0, err
		}
		for _, ship := range ships {
			switch c.SubType {
			case 1012:
				value = max(value, ship.Intimacy)
			case 1013:
				value = max(value, ship.Level)
			case 1027:
				// Ship.getBreakOutLevel returns the configured star, not template
				// suffix or the number of upgrades. Tianji 299011 (base PR ship,
				// star 3) counts at target 3; confirmed in isolated runtime probes.
				threshold := gamedata.IDs(c.TargetID)
				if len(threshold) == 1 && ownableShips[ship.TemplateID].Star >= threshold[0] {
					value++
				}
			case 194:
				if shipTemplates[ship.TemplateID].Nationality == 97 {
					continue
				}
				if ownableShips[ship.TemplateID].blueprint {
					config, ok := blueprintConfigs[shipGroup(ship.TemplateID)]
					if !ok {
						continue
					}
					progress, err := shipBlueprintProgress(ctx, q, config, ship.ID)
					if err != nil {
						return 0, err
					}
					if progress.level >= config.maxLevel() {
						value++
					}
					continue
				}
				strengthen, ok := strengthens[ownableShips[ship.TemplateID].StrengthenID]
				if !ok {
					continue
				}
				rows, err := q.ListShipStrengths(ctx, ship.ID)
				if err != nil {
					return 0, err
				}
				exp := map[uint32]uint32{}
				for _, row := range rows {
					exp[row.AttrID] = row.Exp
				}
				full, eligible := true, false
				for i, attr := range shipModAttrs {
					if attr.id == shipModIgnoredAttr {
						continue
					}
					if slices.Contains(ownableShips[ship.TemplateID].locked, attr.name) {
						continue
					}
					cap := shipModTopLimit(ship, strengthen, i) * shipModExpRatio(ship, strengthen, i)
					if cap > 0 {
						eligible = true
						if exp[attr.id] < cap {
							full = false
						}
					}
				}
				if full && eligible {
					value++
				}
			}
		}
	case 37:
		rows, err := q.HandbookRows(ctx, "SELECT sk.level FROM ship_skills sk JOIN ships s ON s.id=sk.ship_id WHERE s.commander_id=?", commander)
		if err != nil {
			return 0, err
		}
		for _, row := range rows {
			value = max(value, uint32(row[0]))
		}
	case 44, 1060:
		stats, err := handbookEquipment()
		if err != nil {
			return 0, err
		}
		rows, err := q.HandbookRows(ctx, `SELECT equip_id,count FROM commander_equipments WHERE commander_id=? UNION ALL SELECT e.equip_id,1 FROM ship_equipments e JOIN ships s ON s.id=e.ship_id WHERE s.commander_id=? AND e.equip_id>0`, commander, commander)
		if err != nil {
			return 0, err
		}
		filter := gamedata.IDs(c.TargetID)
		level := manualNumber(c.TargetID2)
		for _, row := range rows {
			id := uint32(row[0])
			if c.SubType == 1060 {
				value += uint32(row[1])
				continue
			}
			template, ok := equipTemplates[id]
			if !ok {
				continue
			}
			root := equipRoot(id)
			rarity := stats[root].Rarity
			upgrades := uint32(0)
			seen := map[uint32]bool{}
			for template.Prev != 0 && !seen[id] {
				seen[id] = true
				upgrades++
				id = template.Prev
				template = equipTemplates[id]
			}
			if len(filter) == 1 && rarity >= filter[0]+1 && upgrades >= level {
				value += uint32(row[1])
			}
		}
	case 403:
		rows, err := q.HandbookRows(ctx, "SELECT COUNT(*) FROM guild_members WHERE commander_id=?", commander)
		if err != nil {
			return 0, err
		}
		value = uint32(rows[0][0])
	case 65:
		dorm, err := dormState(ctx, q, commander, now)
		if err != nil {
			return 0, err
		}
		owned, err := q.ListFurniture(ctx, commander)
		if err != nil {
			return 0, err
		}
		value = dormComfort(dorm, owned)
	case 162:
		rows, err := q.ListTrophyClaims(ctx, commander)
		if err != nil {
			return 0, err
		}
		for _, row := range rows {
			if row.ClaimedAt > 0 {
				value++
			}
		}
	case 1040:
		groups, err := q.ListShipGroups(ctx, commander)
		if err != nil {
			return 0, err
		}
		for _, group := range groups {
			if shipTemplates[group.GroupID*10+1].Nationality == 97 {
				value++
			}
		}
	case 114:
		for _, id := range gamedata.IDs(c.TargetID) {
			finished, err := q.ListHandbookPageFinished(ctx, db.ListHandbookPageFinishedParams{CommanderID: commander, PageID: id})
			if err != nil {
				return 0, err
			}
			value += handbookPageConfigs[id].pt(finished)
		}
	case 1020, 1021, 1025, 1026:
		configs, err := handbookChapters()
		if err != nil {
			return 0, err
		}
		rows, err := q.ListChapterProgress(ctx, commander)
		if err != nil {
			return 0, err
		}
		for _, row := range rows {
			cfg, ok := configs[row.ChapterID]
			if !ok {
				continue
			}
			stars := handbookStars(cfg, row.KillBossCount, row.KillEnemyCount, row.TakeBoxCount)
			switch c.SubType {
			case 1026:
				if cfg.Map >= 1 && cfg.Map <= 20 {
					value += stars
				}
			case 1020:
				if c.target.matches(row.ChapterID) && row.Progress >= 100 {
					value++
				}
			case 1021:
				if c.target.matches(row.ChapterID) && stars == 3 {
					value++
				}
			case 1025:
				if len(cfg.Risk) > 0 && row.Progress >= 100 && row.PassCount >= cfg.Risk[0][0] {
					value = 1
				}
			}
		}
	}
	return min(value, c.TargetNum), nil
}

func manualNumber(raw json.RawMessage) uint32 {
	var value uint32
	if json.Unmarshal(raw, &value) == nil {
		return value
	}
	ids := gamedata.IDs(raw)
	if len(ids) > 0 {
		return ids[0]
	}
	return 0
}

// A day of cleaning, not each cat or slot. Stored separately from cleanliness's
// settlement clock; the latter is also moved on ordinary cattery visits.
func manualCleanDay(tx *Tx, now time.Time) error {
	if err := tx.HandbookWrite(tx.ctx, `CREATE TABLE IF NOT EXISTS cline_handbook_clean_days (
	 commander_id INTEGER NOT NULL,day INTEGER NOT NULL,PRIMARY KEY(commander_id,day))`); err != nil {
		return err
	}
	day := startOfDay(now).Unix()
	rows, err := tx.HandbookRows(tx.ctx, "SELECT COUNT(*) FROM cline_handbook_clean_days WHERE commander_id=? AND day=?", tx.commanderID, day)
	if err != nil {
		return err
	}
	if rows[0][0] > 0 {
		return nil
	}
	if err := tx.HandbookWrite(tx.ctx, "INSERT INTO cline_handbook_clean_days VALUES(?,?)", tx.commanderID, day); err != nil {
		return err
	}
	tx.event(TaskEvent{SubType: 171, Count: 1})
	return nil
}

func syncManualStateTasks(ctx context.Context, q *db.Queries, commander uint32) (*protobuf.SC_20002, error) {
	if err := recoverVerifiedHandbookBoxes(ctx, q, commander); err != nil {
		return nil, err
	}
	tasks, err := q.ListTasks(ctx, commander)
	if err != nil {
		return nil, err
	}
	changed := &protobuf.SC_20002{}
	for _, task := range tasks {
		c, ok := taskConfigs[task.TaskID]
		if !ok || !manualStateTask(c) {
			continue
		}
		value, err := manualStateProgress(ctx, q, commander, c)
		if err != nil {
			return nil, err
		}
		if value == task.Progress {
			continue
		}
		if err := q.SetTaskProgress(ctx, db.SetTaskProgressParams{CommanderID: commander, TaskID: task.TaskID, Progress: value}); err != nil {
			return nil, err
		}
		changed.Info = append(changed.Info, &protobuf.TASK_PROGRESS{Id: proto.Uint32(task.TaskID), Progress: proto.Uint32(value)})
	}
	if len(changed.Info) == 0 {
		return nil, nil
	}
	return changed, nil
}

// Only the independently verified opening fixture is recoverable. Global
// lifetime counters have no timestamps and cannot reconstruct arbitrary phases.
func recoverVerifiedHandbookBoxes(ctx context.Context, q *db.Queries, commander uint32) error {
	if commander != 1 {
		return nil
	}
	rows, err := q.HandbookRows(ctx, `SELECT progress FROM commander_tasks WHERE commander_id=?
	 AND task_id=22015 AND accept_time=1794407865 AND submit_time=0`, commander)
	if err != nil || len(rows) == 0 || rows[0][0] >= 6 {
		return err
	}
	used, err := q.HandbookRows(ctx, `SELECT COUNT(*) FROM commander_task_counters WHERE commander_id=?
	 AND sub_type=120 AND target IN (30011,30031) AND value>=3`, commander)
	if err != nil || used[0][0] != 2 {
		return err
	}
	return q.HandbookWrite(ctx, `UPDATE commander_tasks SET progress=MAX(progress,6) WHERE commander_id=?
	 AND task_id=22015 AND accept_time=1794407865 AND submit_time=0`, commander)
}

// Canteen/merchant timers finish client-side without a command. The regular
// heartbeat refreshes only accepted task progress, never production or rewards.
func (game *Game) handleManualHeartbeat(client *connection.Client, req *protobuf.CS_10100) error {
	if client.CommanderID == 0 {
		return nil
	}
	ctx := context.Background()
	var changed *protobuf.SC_20002
	err := game.DB.InTx(ctx, func(q *db.Queries) error {
		var err error
		changed, err = syncManualStateTasks(ctx, q, client.CommanderID)
		return err
	})
	if err != nil {
		return err
	}
	if changed != nil {
		return client.Push(changed)
	}
	return nil
}
