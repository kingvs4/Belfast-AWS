package game

import (
	"slices"
	"strings"
	"time"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// Card D, P4 and P5 (decisions of 2026-12-06).

// TaskSubShipDefeatBoss is task_data_template sub_type 16, "defeat boss X
// with ship Y": target_id the boss expedition ids (two, the A/B and C/D
// versions of it), target_id_2 the ship's templates (its four forms). Official
// rule, as the user states it: the ship only has to be in the fleet that wins
// the battle, nobody has to land the last hit. A task whose desc reads
// "且存活" (35 of the 70) also needs the ship to be alive at the end.
const TaskSubShipDefeatBoss = 16

// shipBossAlive is how the 35 "and survives" tasks say so in their desc.
const shipBossAlive = "且存活"

// shipBossEvents are the events of a won boss battle: one per ship template
// of the fleet (a template once, however many of its ships are in), Target
// the boss expedition, TargetType the ship template, Survived whether one of
// them had hp left. ships are the commander's ships by id.
func shipBossEvents(boss uint32, statistics []*protobuf.STATISTICSINFO, ships map[uint32]db.Ship) []TaskEvent {
	alive := map[uint32]bool{}
	var order []uint32
	for _, stat := range statistics {
		ship, ok := ships[stat.GetShipId()]
		if !ok {
			continue
		}
		if _, seen := alive[ship.TemplateID]; !seen {
			order = append(order, ship.TemplateID)
		}
		alive[ship.TemplateID] = alive[ship.TemplateID] || stat.GetHpRest() > 0
	}
	events := make([]TaskEvent, 0, len(order))
	for _, template := range order {
		events = append(events, TaskEvent{SubType: TaskSubShipDefeatBoss, Target: boss, TargetType: template, Count: 1, Survived: alive[template]})
	}
	return events
}

// shipBossTaskMatches is whether a sub_type 16 event counts for the task:
// the ship is one of the task's, and alive when the task asks for it. The boss
// is matched by the caller (target_id).
func shipBossTaskMatches(taskID uint32, event TaskEvent) bool {
	config := taskConfigs[taskID]
	if !slices.Contains(gamedata.IDs(config.TargetID2), event.TargetType) {
		return false
	}
	return event.Survived || !strings.Contains(config.Desc, shipBossAlive)
}

// newServerTaskResources are the player resources the new server tasks still
// pay in: task_data_template of the November 2026 event gives [1, 660, n]
// (player_resource 660, "newserver_pt_260417"), cloned from the previous
// period, while its shop (activity 8133) is priced in the virtual item 66132.
// Every earlier period paid the tasks and priced the shop in the same
// currency (594 / 594, 660 / 660), so a task of this period pays the shop's.
var newServerTaskResources = map[uint32]bool{660: true}

// newServerShopCurrency is the virtual item the open new server shop is
// priced in, false when it is priced in a player resource (the tasks of such
// a period already pay that) or no shop is open.
func newServerShopCurrency(now time.Time) (uint32, bool) {
	var shop activityConfig
	for _, config := range activitySnapshot().configs {
		if config.Type == activityTypeNewServerShop && config.Time.Open(now) && config.ID > shop.ID {
			shop = config
		}
	}
	for _, id := range gamedata.IDs(shop.ConfigData) {
		goods, ok := newServerShopGoods[activityTypeNewServerShop][id]
		if !ok {
			continue
		}
		return goods.ResourceType, goods.ResourceCategory == dropTypeVItem
	}
	return 0, false
}

// newServerTaskDrops are the drops a claimed task gives: a new server task's
// [1, 660, n] becomes [8, <shop currency>, n] while the shop is priced in a
// virtual item. Nothing else changes, and drops is not modified.
func newServerTaskDrops(taskID uint32, drops [][]uint32, now time.Time) [][]uint32 {
	if len(drops) == 0 || !isNewServerTask(taskID) {
		return drops
	}
	currency, ok := newServerShopCurrency(now)
	if !ok {
		return drops
	}
	out := make([][]uint32, len(drops))
	for i, drop := range drops {
		out[i] = drop
		if len(drop) >= 3 && drop[0] == dropTypeResource && newServerTaskResources[drop[1]] {
			out[i] = []uint32{dropTypeVItem, currency, drop[2]}
		}
	}
	return out
}
