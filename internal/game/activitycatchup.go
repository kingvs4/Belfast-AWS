package game

import (
	"encoding/json"
	"slices"
	"time"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 夜班修复窗口 25 (2026-12-07): ACTIVITY_TYPE_BLUEPRINT_CATCHUP (69), the
// "technology catch-up" pages (17 activities, one per research series).
//
// The page itself sends nothing (TecCatchupTemplatePage: a bar of data1 over
// activity_event_blueprint_catchup.obtain_max, the blueprint item
// config_client.itemid, and a button to the technology scene). The count comes
// from the research: FinishTechnologyCommand / FinishQueueTechnologyCommand add
// the count of every catchupact_list drop of a claimed project to the data1 of
// the running type 69 activity. So the server adds that drop to a claimed
// project (technology.go claimResearch), and keeps data1 as the sum.
//
// How many per project: the wiki (军部研究室, 定向追赶) says 1 to 3, fixed per
// kind of project and tied to the project's time; the activity gives the same
// extra blueprints. The wiki gives no table, so researchExtraBlueprints below
// splits the project times into three tiers (SELF-MADE tiers, registered in
// notes\自拟数值登记.md); the page's limit is obtain_max.

const activityTypeBlueprintCatchup = 69

// researchExtraBlueprints is the extra catch-up blueprints one claimed research
// project gives, 1 to 3 (wiki). The project times in technology_data_template
// are 0.5, 1, 1.5, 2, 2.5, 3, 4, 5, 6, 8 and 12 hours: up to 2 h gives 1, up to
// 5 h gives 2, longer gives 3.
func researchExtraBlueprints(seconds uint32) uint32 {
	switch {
	case seconds <= 2*3600:
		return 1
	case seconds <= 5*3600:
		return 2
	}
	return 3
}

// blueprintCatchupConfig is an activity_event_blueprint_catchup row.
type blueprintCatchupConfig struct {
	ObtainMax uint32 `json:"obtain_max"`
}

var blueprintCatchups map[uint32]blueprintCatchupConfig

func loadBlueprintCatchups() error {
	return gamedata.LoadAll(gamedata.Load("activity_event_blueprint_catchup", &blueprintCatchups))
}

// blueprintCatchupOf is the blueprint item a type 69 activity drops (its
// config_client itemid) and how many it takes at most.
func blueprintCatchupOf(config activityConfig) (item, limit uint32, ok bool) {
	if config.Type != activityTypeBlueprintCatchup {
		return 0, 0, false
	}
	var client struct {
		ItemID uint32 `json:"itemid"`
	}
	row, found := blueprintCatchups[config.ConfigID]
	if !found || json.Unmarshal(config.ConfigClient, &client) != nil || client.ItemID == 0 || row.ObtainMax == 0 {
		return 0, 0, false
	}
	return client.ItemID, row.ObtainMax, true
}

// researchActivityDrop is the extra blueprints a claimed project of config
// gives while a type 69 activity runs for the commander (catchupact_list):
// they go to the bag and to the activity's data1.
func (tx *Tx) researchActivityDrop(config researchConfig) ([]*protobuf.DROPINFO, error) {
	var ids []uint32
	for id, activity := range activitySnapshot().configs {
		if _, _, ok := blueprintCatchupOf(activity); ok {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	now := time.Now()
	var drops []*protobuf.DROPINFO
	for _, id := range ids {
		running, err := activityRunning(tx.ctx, tx.Queries, tx.commanderID, id, now)
		if err != nil {
			return nil, err
		}
		if !running {
			continue
		}
		activity := activitySnapshot().configs[id]
		item, limit, _ := blueprintCatchupOf(activity)
		state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, activity)
		if err != nil {
			return nil, err
		}
		if state.Data1 >= limit {
			continue
		}
		count := min(researchExtraBlueprints(config.Time), limit-state.Data1)
		state.Data1 += count
		if err := tx.SaveActivity(tx.ctx, db.SaveActivityParams(state)); err != nil {
			return nil, err
		}
		drops = append(drops, dropInfo(dropTypeItem, item, count))
	}
	return drops, tx.grantDrops(drops)
}
