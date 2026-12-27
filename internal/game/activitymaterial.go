package game

import (
	"context"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
)

// 补丁 56 (2026-12-09): the activity tasks that ask for material, sub_type
// 1006 (Task.TASK_SUB_TYPE_VITEM, types 6 and 16): "需求素材: 闪电矿 5 个".
//
// Client, static (Task:getProgress, SubmitActiveTaskCommand.updateTaskBagData):
// target_id is an activity_drop_type id, target_id_2 an item of that
// activity's bag, target_num how many. The progress the client shows is the
// number of that item held (activity:getVitemNumber), and the claim takes
// target_num of it. Nothing counts these tasks as events, so the server read
// them as 0 and refused the claim (50044 炼金 21 tasks, 50057 5, 5534, 50442).
//
// Where the item is kept: drop type 1001 (dropTypeRyza) is the Atelier's
// materials (commander_atelier_items); any other type is its activity's
// virtual bag (the activity's date1_key_value_list, virtualBagList).
// What the client does not say: the 1007 sibling (50065, items listed in
// target_id_2) is not done, it belongs to the BUFF pages.

const taskSubVirtualItem = 1006

// materialTask is the item and count a 1006 task asks for.
func materialTask(config taskConfig) (kind, item, count uint32, ok bool) {
	if config.SubType != taskSubVirtualItem {
		return 0, 0, 0, false
	}
	kinds, items := gamedata.IDs(config.TargetID), gamedata.IDs(config.TargetID2)
	if len(kinds) != 1 || len(items) != 1 || config.TargetNum == 0 {
		return 0, 0, 0, false
	}
	return kinds[0], items[0], config.TargetNum, true
}

// materialHeld is how many of the item the commander holds.
func materialHeld(ctx context.Context, queries *db.Queries, commanderID, kind, item uint32) (uint32, error) {
	if kind == dropTypeRyza {
		rows, err := queries.ListAtelierItems(ctx, commanderID)
		if err != nil {
			return 0, err
		}
		for _, row := range rows {
			if row.ItemID == item {
				return row.Count, nil
			}
		}
		return 0, nil
	}
	activity, ok := activityItemDrop(kind)
	if !ok {
		return 0, nil
	}
	// 补丁 98: a TOWN2's 金币 / 元宝 are kept with it, not in the bag (activitytown2.go)
	if held, town, err := town2Held(ctx, queries, commanderID, activity, item); town {
		return held, err
	}
	// 补丁 97: a town's 拓荒金币 is its gold, not a bag item (activitytown.go)
	if held, town, err := townGoldHeld(ctx, queries, commanderID, activity); town {
		return held, err
	}
	lists, err := activityKeyValues(ctx, queries, commanderID)
	if err != nil {
		return 0, err
	}
	for _, entry := range lists[activity][virtualBagList] {
		if entry.GetKey() == item {
			return entry.GetValue(), nil
		}
	}
	return 0, nil
}

// spendMaterial takes a 1006 task's material when it is claimed,
// ErrNotEnough when the commander holds less.
func (tx *Tx) spendMaterial(config taskConfig) error {
	// 补丁 94: a holiday villa's 1007 task takes every item it lists (activityholidayvilla.go)
	if handled, err := tx.spendMaterialSet(config); handled {
		return err
	}
	kind, item, count, ok := materialTask(config)
	if !ok {
		return nil
	}
	if kind == dropTypeRyza {
		n, err := tx.SpendAtelierItem(tx.ctx, db.SpendAtelierItemParams{CommanderID: tx.commanderID, ItemID: item, Count: count})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotEnough
		}
		return nil
	}
	activity, ok := activityItemDrop(kind)
	if !ok {
		return errRefused
	}
	// 补丁 98: a TOWN2's 金币 / 元宝 (activitytown2.go)
	if town, err := tx.spendTown2Item(activity, item, count); town {
		return err
	}
	// 补丁 97: a town's gold, its piles settled first (activitytown.go)
	if town, err := tx.spendTownGold(activity, count); town {
		return err
	}
	return tx.spendActivityItem(activity, item, count)
}
