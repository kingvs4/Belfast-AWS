package game

import (
	"context"
	"encoding/json"
	"math"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 97 (2026-12-11): ActivityConst.ACTIVITY_TYPE_TOWN (116), 荒野假日开拓记
// 5523 (小镇开拓) and its task page 5534.
//
// Client, static (TownActivity, TownWorkplace, TownBubbleSlot,
// ActivityTownOPCommand, Drop virtual_type 27 / 28):
//   - data1 is the town's exp (小镇繁荣度, 65010), data2 its level
//     (activity_town_level, from 1).
//   - date1_key_value_list 1: the workplaces, key an activity_town_work_level
//     id, value when its gold started to pile up; 2: the bubble slots in
//     order (the index is the slot), key the ship, value when the slot
//     started; 3: the settled gold, key 1 the units, 2 the millions, 3 the
//     billions.
//   - gold: a type 1 workplace piles gold_gain a second; type 2 ones add
//     gold_gain/10000 to every workplace's pile (floored per workplace); the
//     total is capped by the level's gold_max. 拓荒金币 (65011) is that total.
//   - CS_11202 cmd 1 upgrades the town (number[1] the time), 2 a workplace
//     (arg1 its id, number[1] the time), 3 changes the slots' ships (kvargs1:
//     slot -> ship), 4 takes the slots' bubbles (arg_list, number the new start
//     of each), 5 settles the gold (number[2] the time).
//
// What the server decides (推断, D: 自拟数值登记 补丁 97):
//   - a level's gold / exp are what leaving it needs (CanUpgradeTown, the max
//     level's are 0); OnUpgradeTown as decompiled takes the new level's gold,
//     taken as the decompiler's reordering.
//   - a workplace's upgrade costs its gold, needs its town_level and gives its
//     exp_display as 65010 (the info page shows the current one's "+exp").
//   - 65011 from a drop counts x1000 (IsOverGold, task 20460 "提交1000000个"
//     asks for 1e9); the client's own AddGold adds the bare count until the
//     next SC_11200.
//   - a bubble gives nothing (待核: no client or wiki source for its award).
//   - 补丁 100: upgrading the town also needs the level's story count of
//     storyActID's stories played (CanUpgradeTown / GetUnlockStoryCnt).

const (
	activityTypeTown    = 116
	virtualTypeTownExp  = 27 // item_virtual_data_statistics: 小镇繁荣度 65010
	virtualTypeTownGold = 28 // 拓荒金币 65011
	townGoldUnit        = 1000

	taskSubTownLevel  = 9002 // 小镇等级达至LV.N (absolute)
	taskSubTownPlace  = 9003 // a workplace group's level, target: the group (absolute)
	townTypeNumber    = 1
	townTypeRatio     = 2
	townBubbleSeconds = 5400 // gameset activity_town_bubble description[1][1]
	townBubbleMax     = 3    // description[2][1]

	// where the server keeps the town (the client's lists are built from them)
	townPlaceList    = 101 // work id -> start
	townSlotTimeList = 102 // slot -> start
	townGoldList     = 103 // 1, 2, 3: the settled gold's units, millions, billions
	townSlotShipList = 104 // slot -> ship
)

// activity_town_level row: what leaving the level needs and what it opens
type townLevelConfig struct {
	Gold        uint64     `json:"gold"`
	Exp         uint32     `json:"exp"`
	GoldMax     uint64     `json:"gold_max"`
	UnlockChara uint32     `json:"unlock_chara"`
	Story       uint32     `json:"story"`
	UnlockWork  [][]uint32 `json:"unlock_work"`
}

// activity_town_work_level row: one level of a workplace (group)
type townWorkConfig struct {
	Type       uint32 `json:"type"`
	Group      uint32 `json:"group"`
	Level      uint32 `json:"level"`
	Gold       uint64 `json:"gold"`
	GoldGain   uint64 `json:"gold_gain"`
	ExpDisplay uint32 `json:"exp_display"`
	TownLevel  uint32 `json:"town_level"`
}

var (
	townLevels map[uint32]townLevelConfig
	townWorks  map[uint32]townWorkConfig
	townNext   map[uint32]uint32 // work id -> the group's next level's
)

// loadTownData loads activity_town_level / _work_level (补丁 97, from the
// client's sharecfg); a region without them refuses every town operation.
func loadTownData() error {
	townLevels, townWorks = nil, nil
	_, err := gamedata.Feature(
		gamedata.Load("activity_town_level", &townLevels),
		gamedata.Load("activity_town_work_level", &townWorks),
	)
	byLevel := map[[2]uint32]uint32{}
	for id, work := range townWorks {
		byLevel[[2]uint32{work.Group, work.Level}] = id
	}
	townNext = map[uint32]uint32{}
	for id, work := range townWorks {
		if next, ok := byLevel[[2]uint32{work.Group, work.Level + 1}]; ok {
			townNext[id] = next
		}
	}
	return err
}

type townSlot struct{ ship, start uint32 }

// townState is a commander's town as the server keeps it.
type townState struct {
	row    db.CommanderActivity
	places map[uint32]uint32 // work id -> start
	slots  map[uint32]townSlot
	gold   uint64 // settled
}

func loadTown(ctx context.Context, queries *db.Queries, commanderID uint32, config activityConfig, now uint32) (townState, error) {
	row, err := activityState(ctx, queries, commanderID, config)
	if err != nil {
		return townState{}, err
	}
	lists, err := activityKeyValues(ctx, queries, commanderID)
	if err != nil {
		return townState{}, err
	}
	return townFrom(row, lists[config.ID], now), nil
}

func townFrom(row db.CommanderActivity, lists map[uint32][]*protobuf.KEYVALUE_P11, now uint32) townState {
	st := townState{row: row, places: map[uint32]uint32{}, slots: map[uint32]townSlot{}}
	if st.row.Data2 == 0 {
		st.row.Data2 = 1
	}
	for _, kv := range lists[townPlaceList] {
		if _, known := townWorks[kv.GetKey()]; known {
			st.places[kv.GetKey()] = kv.GetValue()
		}
	}
	if len(st.places) == 0 {
		// a new town: level 1's workplaces (the ranch at LV.0)
		if first := townLevels[1].UnlockWork; len(first) > 0 {
			for _, id := range first[0] {
				st.places[id] = now
			}
		}
	}
	for _, kv := range lists[townSlotTimeList] {
		slot := st.slots[kv.GetKey()]
		slot.start = kv.GetValue()
		st.slots[kv.GetKey()] = slot
	}
	for _, kv := range lists[townSlotShipList] {
		slot := st.slots[kv.GetKey()]
		slot.ship = kv.GetValue()
		st.slots[kv.GetKey()] = slot
	}
	for _, kv := range lists[townGoldList] {
		switch kv.GetKey() {
		case 1:
			st.gold += uint64(kv.GetValue())
		case 2:
			st.gold += uint64(kv.GetValue()) * 1_000_000
		case 3:
			st.gold += uint64(kv.GetValue()) * 1_000_000_000
		}
	}
	return st
}

func (st *townState) level() uint32 { return st.row.Data2 }

func (st *townState) limit() uint64 { return townLevels[st.level()].GoldMax }

// ratio is the type 2 workplaces' bonus, in 1/10000 (UpdateGoldBuff).
func (st *townState) ratio() uint64 {
	var ratio uint64
	for id := range st.places {
		if work := townWorks[id]; work.Type == townTypeRatio {
			ratio += work.GoldGain
		}
	}
	return ratio
}

// total is the gold the town has at now: the settled gold and every
// workplace's pile, capped (UpdateTotalGold).
func (st *townState) total(now uint32) uint64 {
	ratio, gold := st.ratio(), st.gold
	for id, start := range st.places {
		work := townWorks[id]
		if work.Type != townTypeNumber || now <= start {
			continue
		}
		gold += work.GoldGain * uint64(now-start) * (10000 + ratio) / 10000
	}
	return min(gold, st.limit())
}

// settle moves the piles into the settled gold (ResetAllPlace).
func (st *townState) settle(now uint32) {
	st.gold = st.total(now)
	for id := range st.places {
		st.places[id] = now
	}
}

// placeIn is the town's workplace of a group, 0 when there is none.
func (st *townState) placeIn(group uint32) uint32 {
	for id := range st.places {
		if townWorks[id].Group == group {
			return id
		}
	}
	return 0
}

func (tx *Tx) saveTown(st townState) error {
	if err := tx.SaveActivity(tx.ctx, db.SaveActivityParams(st.row)); err != nil {
		return err
	}
	if err := tx.LifeDeleteCommanderActivityKeyValues(tx.ctx, db.LifeDeleteCommanderActivityKeyValuesParams{CommanderID: tx.commanderID, ActivityID: st.row.ActivityID}); err != nil {
		return err
	}
	add := func(list, key, value uint32) error {
		return tx.AddActivityKeyValue(tx.ctx, db.AddActivityKeyValueParams{
			CommanderID: tx.commanderID, ActivityID: st.row.ActivityID, ListKey: list, ItemKey: key, Value: value,
		})
	}
	for id, start := range st.places {
		if err := add(townPlaceList, id, start); err != nil {
			return err
		}
	}
	for pos, slot := range st.slots {
		if err := add(townSlotTimeList, pos, slot.start); err != nil {
			return err
		}
		if err := add(townSlotShipList, pos, slot.ship); err != nil {
			return err
		}
	}
	for i, part := range townGoldParts(st.gold) {
		if part != 0 {
			if err := add(townGoldList, uint32(i+1), part); err != nil {
				return err
			}
		}
	}
	return nil
}

// townGoldParts splits the settled gold as list 3 has it.
func townGoldParts(gold uint64) [3]uint32 {
	return [3]uint32{uint32(gold % 1_000_000), uint32(gold / 1_000_000 % 1000), uint32(min(gold/1_000_000_000, math.MaxUint32))}
}

// townLists are the town's date1_key_value_list as TownActivity.Ctor reads it.
func townLists(st townState) []*protobuf.KEYVALUELIST_P11 {
	kv := func(k, v uint32) *protobuf.KEYVALUE_P11 {
		return &protobuf.KEYVALUE_P11{Key: proto.Uint32(k), Value: proto.Uint32(v)}
	}
	places := &protobuf.KEYVALUELIST_P11{Key: proto.Uint32(1)}
	for _, id := range slices.Sorted(mapKeys(st.places)) {
		places.ValueList = append(places.ValueList, kv(id, st.places[id]))
	}
	// the slot is the index: every slot up to the last one stored is sent
	slots := &protobuf.KEYVALUELIST_P11{Key: proto.Uint32(2)}
	var last uint32
	for pos := range st.slots {
		last = max(last, pos)
	}
	for pos := uint32(1); pos <= last; pos++ {
		slots.ValueList = append(slots.ValueList, kv(st.slots[pos].ship, st.slots[pos].start))
	}
	gold := &protobuf.KEYVALUELIST_P11{Key: proto.Uint32(3)}
	for i, part := range townGoldParts(st.gold) {
		gold.ValueList = append(gold.ValueList, kv(uint32(i+1), part))
	}
	return []*protobuf.KEYVALUELIST_P11{places, slots, gold}
}

func mapKeys(m map[uint32]uint32) func(func(uint32) bool) {
	return func(yield func(uint32) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// townInfo fills a town's data1, data2 and lists in SC_11200.
func townInfo(info *protobuf.ACTIVITYINFO, config activityConfig, row db.CommanderActivity, lists map[uint32][]*protobuf.KEYVALUE_P11, now time.Time) {
	if config.Type != activityTypeTown {
		return
	}
	st := townFrom(row, lists, uint32(now.Unix()))
	info.Data1, info.Data2 = proto.Uint32(st.row.Data1), proto.Uint32(st.row.Data2)
	info.Date1KeyValueList = townLists(st)
}

// townOperation answers CS_11202 of a type 116 activity.
func (game *Game) townOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202, now time.Time) error {
	reply := &protobuf.SC_11203{Result: result(nil)}
	err := game.tx(context.Background(), client, func(tx *Tx) error {
		return tx.townApply(config, req, uint32(now.Unix()), reply)
	})
	if refused(err) {
		return client.Send(&protobuf.SC_11203{Result: result(err)})
	}
	if err != nil {
		return err
	}
	return client.Send(reply)
}

func (tx *Tx) townApply(config activityConfig, req *protobuf.CS_11202, now uint32, reply *protobuf.SC_11203) error {
	if config.Type != activityTypeTown || len(townLevels) == 0 {
		return errRefused
	}
	st, err := loadTown(tx.ctx, tx.Queries, tx.commanderID, config, now)
	if err != nil {
		return err
	}
	switch req.GetCmd() {
	case 1: // UPGRADE_TOWN
		level, ok := townLevels[st.level()]
		if _, next := townLevels[st.level()+1]; !ok || !next {
			return errRefused
		}
		if st.total(now) < level.Gold || st.row.Data1 < level.Exp {
			return errRefused
		}
		// 补丁 100: the level's story count, as CanUpgradeTown checks it
		if level.Story > 0 {
			seen, err := tx.townStoriesSeen(config)
			if err != nil {
				return err
			}
			if seen < level.Story {
				return errRefused
			}
		}
		st.settle(now)
		st.gold -= level.Gold
		st.row.Data2++
		if opened := townLevels[st.level()].UnlockWork; len(opened) > 0 {
			for _, id := range opened[0] {
				if _, known := townWorks[id]; known && st.placeIn(townWorks[id].Group) == 0 {
					st.places[id] = now
				}
			}
		}
		reply.Number = []uint32{now}
	case 2: // UPGRADE_PLACE
		id := req.GetArg1()
		work := townWorks[id]
		next := townNext[id]
		if _, held := st.places[id]; !held || next == 0 {
			return errRefused
		}
		if st.level() < work.TownLevel || st.total(now) < work.Gold {
			return errRefused
		}
		st.settle(now)
		st.gold -= work.Gold
		delete(st.places, id)
		st.places[next] = now
		if work.ExpDisplay > 0 {
			// the client adds it itself (addTranDrop: virtual_type 27, AddExp)
			st.row.Data1 += work.ExpDisplay
			reply.AwardList = []*protobuf.DROPINFO{dropInfo(dropTypeVItem, townExpItem(config.ID), work.ExpDisplay)}
		}
		reply.Number = []uint32{now}
	case 3: // CHANGE_SHIPS
		unlocked := townLevels[st.level()].UnlockChara
		for _, change := range req.GetKvargs1() {
			pos := change.GetKey()
			if pos == 0 || pos > unlocked {
				return errRefused
			}
			slot := st.slots[pos]
			slot.ship = change.GetValue()
			if slot.start == 0 {
				slot.start = now
			}
			st.slots[pos] = slot
		}
		var ships []uint32
		for _, slot := range st.slots {
			if slot.ship == 0 {
				continue
			}
			if slices.Contains(ships, slot.ship) {
				return errRefused
			}
			ships = append(ships, slot.ship)
		}
		if owned, err := ownsShips(tx.ctx, tx.Queries, tx.commanderID, ships); err != nil {
			return err
		} else if !owned {
			return errRefused
		}
	case 4: // CLICK_BUBBLE
		positions := req.GetArgList()
		if len(positions) == 0 {
			return errRefused
		}
		for i, pos := range positions {
			slot, ok := st.slots[pos]
			if !ok || slot.ship == 0 || slot.start == 0 || now < slot.start+townBubbleSeconds || slices.Contains(positions[:i], pos) {
				return errRefused
			}
			slot.start = now
			st.slots[pos] = slot
			reply.Number = append(reply.Number, now)
		}
	case 5: // SETTLE_GOLD
		st.settle(now)
		reply.Number = []uint32{now, now}
	default:
		return errRefused
	}
	return tx.saveTown(st)
}

// townExpItem is the 65010 of a town (the virtual_type 27 item linked to it).
// errNoTownStories is a town whose story list can't be read (no storyActID,
// no such activity or no story index): a level that needs stories refuses.
var errNoTownStories error = refusal{"town story list unreadable", resultFailed}

// townStoriesSeen counts the stories of the town's story activity the
// commander has played, as TownActivity:GetUnlockStoryCnt does: the
// config_client.story of activity config_client.storyActID, flattened, each
// name played or not (NewStoryMgr:IsPlayed, a name not in the index never).
func (tx *Tx) townStoriesSeen(config activityConfig) (uint32, error) {
	var client struct {
		StoryActID uint32 `json:"storyActID"`
	}
	if json.Unmarshal(config.ConfigClient, &client) != nil || client.StoryActID == 0 {
		return 0, errNoTownStories
	}
	holder, ok := activitySnapshot().configs[client.StoryActID]
	if !ok {
		return 0, errNoTownStories
	}
	var stories struct {
		Story [][]string `json:"story"`
	}
	if json.Unmarshal(holder.ConfigClient, &stories) != nil {
		return 0, errNoTownStories
	}
	data, err := loadMemories()
	if err != nil {
		return 0, errNoTownStories
	}
	played, err := playedStories(tx.ctx, tx.Queries, tx.commanderID)
	if err != nil {
		return 0, err
	}
	var seen uint32
	for _, group := range stories.Story {
		for _, name := range group {
			if id, ok := data.stories[name]; ok && played[id] {
				seen++
			}
		}
	}
	return seen, nil
}

func townExpItem(activityID uint32) uint32 {
	for id, link := range vitemLinks {
		if link.VirtualType == virtualTypeTownExp && link.LinkID == activityID {
			return id
		}
	}
	return 0
}

// townItemActivity is the town a 65010 / 65011 drop goes to, 0 for any other
// item.
func townItemActivity(id uint32) uint32 {
	link, ok := vitemLinks[id]
	if !ok || (link.VirtualType != virtualTypeTownExp && link.VirtualType != virtualTypeTownGold) {
		return 0
	}
	if activitySnapshot().configs[link.LinkID].Type != activityTypeTown {
		return 0
	}
	return link.LinkID
}

// addTownItem keeps a 65010 (exp) or 65011 (gold, x1000) drop with its town.
func (tx *Tx) addTownItem(id, count uint32) error {
	config := activitySnapshot().configs[townItemActivity(id)]
	now := uint32(time.Now().Unix())
	st, err := loadTown(tx.ctx, tx.Queries, tx.commanderID, config, now)
	if err != nil {
		return err
	}
	if vitemLinks[id].VirtualType == virtualTypeTownExp {
		st.row.Data1 += count
	} else {
		st.gold = min(st.gold+uint64(count)*townGoldUnit, max(st.limit(), st.gold))
	}
	return tx.saveTown(st)
}

// townGoldHeld is a 1006 task's progress on a town's gold, ok false when the
// activity isn't a town.
func townGoldHeld(ctx context.Context, queries *db.Queries, commanderID, activityID uint32) (uint32, bool, error) {
	config := activitySnapshot().configs[activityID]
	if config.Type != activityTypeTown {
		return 0, false, nil
	}
	st, err := loadTown(ctx, queries, commanderID, config, uint32(time.Now().Unix()))
	if err != nil {
		return 0, true, err
	}
	return uint32(min(st.total(uint32(time.Now().Unix())), math.MaxUint32)), true, nil
}

// spendTownGold takes a claimed 1006 task's gold: the piles are settled first.
func (tx *Tx) spendTownGold(activityID, count uint32) (bool, error) {
	config := activitySnapshot().configs[activityID]
	if config.Type != activityTypeTown {
		return false, nil
	}
	now := uint32(time.Now().Unix())
	st, err := loadTown(tx.ctx, tx.Queries, tx.commanderID, config, now)
	if err != nil {
		return true, err
	}
	st.settle(now)
	if st.gold < uint64(count) {
		return true, ErrNotEnough
	}
	st.gold -= uint64(count)
	return true, tx.saveTown(st)
}

// townActivity is the town the 9002 / 9003 tasks are about: the type 116
// activity, the lowest id if the data has more.
func townActivity() (activityConfig, bool) {
	var found activityConfig
	for id, config := range activitySnapshot().configs {
		if config.Type == activityTypeTown && (found.ID == 0 || id < found.ID) {
			found = config
		}
	}
	return found, found.ID != 0
}

// townTaskProgress is a 9002 / 9003 task's progress, ok false for any other.
func townTaskProgress(ctx context.Context, queries *db.Queries, commanderID uint32, config taskConfig) (uint32, bool, error) {
	if config.SubType != taskSubTownLevel && config.SubType != taskSubTownPlace {
		return 0, false, nil
	}
	town, ok := townActivity()
	if !ok {
		return 0, true, nil
	}
	st, err := loadTown(ctx, queries, commanderID, town, uint32(time.Now().Unix()))
	if err != nil {
		return 0, true, err
	}
	if config.SubType == taskSubTownLevel {
		return st.level(), true, nil
	}
	groups := gamedata.IDs(config.TargetID)
	if len(groups) != 1 {
		return 0, true, nil
	}
	if id := st.placeIn(groups[0]); id != 0 {
		return townWorks[id].Level, true, nil
	}
	return 0, true, nil
}
