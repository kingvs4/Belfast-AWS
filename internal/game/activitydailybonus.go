package game

import (
	"encoding/json"
	"maps"
	"slices"
	"time"

	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 37 (2026-12-07, 下一窗): ACTIVITY_TYPE_DAILY_STAGE_BONUS (126, 50030),
// the daily challenge "限时up奖励".
//
// Client, static (DailyLevelScene, DailyLevelMediator, DailyLevelPage,
// gametip dailyLevel_bonus_activity = "限时up奖励"):
//   config_data = {{daily challenge id (expedition_daily_template), {type, id,
//   count}}, ...}; while the activity runs the challenge's entry in the daily
//   list shows that drop with the text "限时up奖励"; the activity page only
//   has a "go" button (SCENE.DAILYLEVEL). The client sends nothing for it:
//   what a clear gives comes in the settlement reply (SC_40004 drop_info,
//   SC_40008 reward_list), so the server adds the drop to each clear.
// What the text does not say is how often (each clear, once a day...): this
// gives it with every clear that gives rewards (a win, and each attempt of a
// quick battle), the plainest reading of an extra reward shown on the
// challenge. Logged in notes\自拟数值登记.md. A box that the client shows as
// "unknown part / book / box" (54016, 54006, 54034) is drawn like the stage's
// own drops (resolveContent).

const activityTypeDailyStageBonus = 126

type dailyBonusRow struct {
	level uint32
	drop  [3]uint32
}

// dailyBonusRows reads a type 126 row's config_data; rows that are not
// {id, {type, id, count}} are left out.
func dailyBonusRows(config activityConfig) []dailyBonusRow {
	if config.Type != activityTypeDailyStageBonus {
		return nil
	}
	var rows [][]json.RawMessage
	if json.Unmarshal(config.ConfigData, &rows) != nil {
		return nil
	}
	var out []dailyBonusRow
	for _, row := range rows {
		var level uint32
		var drop []uint32
		if len(row) != 2 || json.Unmarshal(row[0], &level) != nil || json.Unmarshal(row[1], &drop) != nil ||
			len(drop) != 3 || level == 0 || drop[0] == 0 || drop[1] == 0 || drop[2] == 0 {
			continue
		}
		out = append(out, dailyBonusRow{level: level, drop: [3]uint32{drop[0], drop[1], drop[2]}})
	}
	return out
}

// dailyBonusDrops is what the running type 126 activities add to times clears
// of the daily challenge level: the drop of its row, times as many, resolved
// like the stage's own drops and kept to what grantDrops can store.
func (tx *Tx) dailyBonusDrops(level *dailyLevel, times uint32, now time.Time) ([]*protobuf.DROPINFO, error) {
	if level == nil || times == 0 {
		return nil, nil
	}
	own, err := commanderActivities(tx.ctx, tx.Queries, tx.commanderID, now)
	if err != nil {
		return nil, err
	}
	configs := activitySnapshot().configs
	var drops []*protobuf.DROPINFO
	for _, id := range slices.Sorted(maps.Keys(configs)) {
		config := configs[id]
		if config.Type != activityTypeDailyStageBonus {
			continue
		}
		if _, open := openActivity(id, now); !open {
			if _, mine := own[id]; !mine {
				continue
			}
		}
		for _, row := range dailyBonusRows(config) {
			if row.level == level.id {
				drops = resolveContent(drops, row.drop[0], row.drop[1], row.drop[2]*times)
			}
		}
	}
	return slices.DeleteFunc(drops, func(drop *protobuf.DROPINFO) bool { return !storableDrop(drop.GetType(), drop.GetId()) }), nil
}

// the daily bonus of one clear, added to its drops
func (tx *Tx) addDailyBonus(drops []*protobuf.DROPINFO, level *dailyLevel, times uint32, now time.Time) ([]*protobuf.DROPINFO, error) {
	bonus, err := tx.dailyBonusDrops(level, times, now)
	if err != nil {
		return nil, err
	}
	for _, drop := range bonus {
		drops = mergeDrop(drops, drop.GetType(), drop.GetId(), drop.GetNumber())
	}
	return drops, nil
}
