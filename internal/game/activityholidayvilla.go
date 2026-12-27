package game

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 94 (2026-12-11): ACTIVITY_TYPE_HOLIDAY_VILLA (125), 5951 (海岛别墅 /
// 夏日重建), its task page 5952 (type 13) and shop 5967 (type 14).
//
// Client (static):
//   - Activity.lua makes a type 125 activity a VirtualBagActivity: its items
//     are in date1_key_value_list[1]. The materials 木料 / 石料 / 钢材 / 电子元件
//     (66001-66004), 重建币 66005 and 码头运力 66006 are virtual_type 0,
//     link_id 5951: Drop.AddItemCase DROP_TYPE_VITEM virtual_type 0 calls
//     ActivityProxy:addVitemById, which adds them to the running VIRTUAL_BAG /
//     HOLIDAY_VILLA / CITY_REBUILD activity's list 1. The shop spends 66005 as
//     drop type 1005 (activity_drop_type 1005 -> 5951), the same list.
//   - The wharf (HolidayVillaWharfLayer): a fleet of activity_holiday_trans
//     submits its cost_task_id (23727-23730, task type 16, sub_type 1007,
//     target_id 1005, target_id_2 {{66006, n}}) through CS_20205;
//     SubmitActiveTaskCommand.updateTaskBagData takes every target_id_2 item
//     from list 1, and the layer shows the reply's award_list. The tasks'
//     award_display is empty: what a fleet brings is the row's award.
//   - Task:isCircle: an activity task of type 16 with sub_type 1006, 20, 1007
//     or 122 is repeatable; ActivityTaskProxy:removeActList puts it back at
//     progress 0 instead of finishing it.
//   - CS_11202 cmd 2 arg1 = an activity_holiday_site id: the clicked site is
//     added to data1_list (getData1List). cmd 1 is the final exchange: data1 = 1,
//     66001-66004 set to 0, number[1] of 66005 added.
//
// Server rules: 1007 is served for the HOLIDAY_VILLA tasks only (its other
// tasks, type 6, are the BUFF pages', D142); its progress is target_num once
// every target_id_2 item is held, else 0 (推断: the client never computes it).
// cmd 1 is refused: how many 重建币 the materials make has no source
// (config_data[5] = {100, 100, 0, 0} is read by no Lua; 待核).

const (
	activityTypeHolidayVilla = 125
	taskSubMaterialSet       = 1007 // target_id_2 = {{item, count}, ...} of target_id's bag
	taskTypeActivityCircle   = 16
	taskSubConsumeOil        = 122
)

type holidayTransConfig struct {
	CostTaskID uint32     `json:"cost_task_id"`
	Award      [][]uint32 `json:"award"`
}

type holidaySiteConfig struct {
	Type uint32 `json:"type"`
}

var (
	holidayTrans       map[uint32]holidayTransConfig
	holidayTransByTask map[uint32][][]uint32
	holidaySites       map[uint32]holidaySiteConfig
)

// loadHolidayVillaData loads activity_holiday_trans / _site (补丁 94, from the
// client's sharecfg); a region without them gives no fleet drop and refuses
// every site.
func loadHolidayVillaData() error {
	holidayTrans, holidaySites = nil, nil
	_, err := gamedata.Feature(
		gamedata.Load("activity_holiday_trans", &holidayTrans),
		gamedata.Load("activity_holiday_site", &holidaySites),
	)
	holidayTransByTask = map[uint32][][]uint32{}
	for _, row := range holidayTrans {
		if row.CostTaskID != 0 {
			holidayTransByTask[row.CostTaskID] = row.Award
		}
	}
	return err
}

// holidayVillaItemActivity is the HOLIDAY_VILLA activity whose list 1 keeps
// virtual item id (virtual_type 0 linked to one), 0 for any other item.
func holidayVillaItemActivity(id uint32) uint32 {
	link, ok := vitemLinks[id]
	if !ok || link.VirtualType != 0 || link.LinkID == 0 {
		return 0
	}
	if activitySnapshot().configs[link.LinkID].Type != activityTypeHolidayVilla {
		return 0
	}
	return link.LinkID
}

// activityTaskCircle is Task:isCircle for an activity task: claimed, it goes
// back to progress 0 instead of being finished.
func activityTaskCircle(config taskConfig) bool {
	if config.Type != taskTypeActivityCircle {
		return false
	}
	switch config.SubType {
	case taskSubVirtualItem, TaskSubWin, taskSubMaterialSet, taskSubConsumeOil:
		return true
	}
	return false
}

// materialSetTask is the bag and items a 1007 task of a HOLIDAY_VILLA
// activity asks for.
func materialSetTask(config taskConfig) (uint32, [][2]uint32, bool) {
	if config.SubType != taskSubMaterialSet || config.TargetNum == 0 {
		return 0, nil, false
	}
	kinds := gamedata.IDs(config.TargetID)
	if len(kinds) != 1 {
		return 0, nil, false
	}
	activity, bag := activityItemDrop(kinds[0])
	if !bag || activitySnapshot().configs[activity].Type != activityTypeHolidayVilla {
		return 0, nil, false
	}
	var raw [][]uint32
	if json.Unmarshal(config.TargetID2, &raw) != nil || len(raw) == 0 {
		return 0, nil, false
	}
	items := make([][2]uint32, 0, len(raw))
	for _, r := range raw {
		if len(r) != 2 || r[0] == 0 || r[1] == 0 {
			return 0, nil, false
		}
		items = append(items, [2]uint32{r[0], r[1]})
	}
	return activity, items, true
}

// materialSetProgress is a 1007 task's progress: target_num when every item
// is held, else 0; ok false when it isn't such a task.
func materialSetProgress(ctx context.Context, queries *db.Queries, commanderID uint32, config taskConfig) (uint32, bool, error) {
	activity, items, ok := materialSetTask(config)
	if !ok {
		return 0, false, nil
	}
	lists, err := activityKeyValues(ctx, queries, commanderID)
	if err != nil {
		return 0, true, err
	}
	held := map[uint32]uint32{}
	for _, entry := range lists[activity][virtualBagList] {
		held[entry.GetKey()] = entry.GetValue()
	}
	for _, item := range items {
		if held[item[0]] < item[1] {
			return 0, true, nil
		}
	}
	return config.TargetNum, true, nil
}

// spendMaterialSet takes a 1007 task's items when it is claimed.
func (tx *Tx) spendMaterialSet(config taskConfig) (bool, error) {
	activity, items, ok := materialSetTask(config)
	if !ok {
		return false, nil
	}
	for _, item := range items {
		if err := tx.spendActivityItem(activity, item[0], item[1]); err != nil {
			return true, err
		}
	}
	return true, nil
}

// holidayVillaOperation answers CS_11202 of a type 125 activity: cmd 2 adds a
// clicked site to data1_list; cmd 1 (the exchange) and anything else are
// refused.
func (game *Game) holidayVillaOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	err := game.holidayVillaApply(client, config, req)
	if refused(err) {
		return client.Send(&protobuf.SC_11203{Result: result(err)})
	}
	if err != nil {
		return err
	}
	return client.Send(&protobuf.SC_11203{Result: result(nil)})
}

func (game *Game) holidayVillaApply(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	if config.Type != activityTypeHolidayVilla || req.GetCmd() != 2 {
		return errRefused
	}
	site := req.GetArg1()
	if _, known := holidaySites[site]; !known {
		return errRefused
	}
	return game.tx(context.Background(), client, func(tx *Tx) error {
		state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
		if err != nil {
			return err
		}
		if slices.Contains(state.Data1List, site) {
			return nil
		}
		state.Data1List = append(state.Data1List, site)
		return tx.SaveActivity(tx.ctx, db.SaveActivityParams(state))
	})
}
