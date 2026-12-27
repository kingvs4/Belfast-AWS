package game

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 夜班修复窗口 22 (2026-12-07): the PT ranking (ACTIVITY_TYPE_PT_RANK, 16) and
// boss ranking (ACTIVITY_TYPE_BOSS_RANK, 46) activities.
//
// Client, static: PlayerResChangeCommand adds every gain of the activity's
// resource (PTRankActivity:GetPTDrop: config_id, a player_resource when
// config_data is not a drop list) to its data1 while it runs; the ranking page
// asks CS_18201/CS_18203 with PowerRank.TYPE_PT (3) or TYPE_ACT_BOSS_BATTLE
// (7) and the activity's id, and shows data1 as the commander's own points
// (GetPowerRankCommand). So the server keeps data1 and ranks the commanders
// by it.

const (
	activityTypePTRank   = 16
	activityTypeBossRank = 46

	rankTypePT      = 3 // PowerRank.TYPE_PT
	rankTypeActBoss = 7 // PowerRank.TYPE_ACT_BOSS_BATTLE
)

// rankResource is the player_resource a ranking activity counts, false for a
// ranking whose config_data is a drop list (items and the like are not counted
// here).
func rankResource(config activityConfig) (uint32, bool) {
	if config.Type != activityTypePTRank && config.Type != activityTypeBossRank {
		return 0, false
	}
	raw := strings.TrimSpace(string(config.ConfigData))
	if strings.HasPrefix(raw, "[") {
		var list []json.RawMessage
		if json.Unmarshal(config.ConfigData, &list) != nil || len(list) == 0 {
			return 0, false
		}
		// [drop type, ...]: only a resource drop (DROP_TYPE_RESOURCE) counts
		if gamedata.IDs(list[0]) == nil || gamedata.IDs(list[0])[0] != dropTypeResource {
			return 0, false
		}
	}
	return config.ConfigID, config.ConfigID != 0
}

// activityRankPoints is every commander's data1 of a ranking activity, best
// first (by id among equals), those with none left out.
func (game *Game) activityRankPoints(ctx context.Context, actID uint32) ([]*protobuf.RANK_INFO_P18, bool, error) {
	config, ok := activitySnapshot().configs[actID]
	if _, counted := rankResource(config); !ok || !counted {
		return nil, false, nil
	}
	commanders, err := game.DB.ListCommanders(ctx)
	if err != nil {
		return nil, false, err
	}
	var list []*protobuf.RANK_INFO_P18
	for _, row := range commanders {
		state, err := game.DB.GetActivity(ctx, db.GetActivityParams{CommanderID: row.ID, ActivityID: actID})
		if err != nil || state.Data1 == 0 {
			continue
		}
		commander, err := game.DB.GetCommander(ctx, row.ID)
		if err != nil {
			return nil, false, err
		}
		list = append(list, &protobuf.RANK_INFO_P18{
			UserId:    proto.Uint32(row.ID),
			Point:     proto.Uint32(state.Data1),
			Name:      proto.String(row.Name),
			Lv:        proto.Uint32(row.Level),
			ArenaRank: proto.Uint32(0),
			Display:   game.displayInfo(commander),
		})
	}
	slices.SortStableFunc(list, func(a, b *protobuf.RANK_INFO_P18) int {
		if a.GetPoint() != b.GetPoint() {
			return int(b.GetPoint()) - int(a.GetPoint())
		}
		return int(a.GetUserId()) - int(b.GetUserId())
	})
	return list, true, nil
}

// rankPointsFor is rankPoints, and the ranking of an activity for the PT and
// boss boards.
func (game *Game) rankPointsFor(ctx context.Context, kind, actID uint32) ([]*protobuf.RANK_INFO_P18, bool, error) {
	if (kind == rankTypePT || kind == rankTypeActBoss) && actID != 0 {
		return game.activityRankPoints(ctx, actID)
	}
	return game.rankPoints(ctx, kind)
}
