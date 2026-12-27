package game

import (
	"context"
	"math"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 98 (2026-12-11): ActivityConst.ACTIVITY_TYPE_TOWN2 (135), 春满客栈Online
// 50434 (LiquorFloor_ACT_ID) and its task page 50442.
//
// Client, static (TownActivity2, TownWorkplace2, TownBubbleSlot2,
// ActivityTownOPCommand, LiquorFloorMapScene, Drop virtual_type 103):
//   - date1_key_value_list 1: the workplaces, one per group, key an
//     activity_town_work_level_2 id, value when its gold started to pile up;
//     2: the bubble slots in order (the index is the slot), key the ship,
//     value the start; 3: the settled gold, key 1 the units, 2 the millions,
//     3 the billions; 4: 元宝 (66012), the first entry's value; 5: the gold
//     ever got, split as list 3.
//   - the town's level is not kept: it is how many of level_up_gold's running
//     sums the gold ever got reaches, from 1 (TownLevel).
//   - a type 1 workplace piles type_param a second, at most gold_time_limit
//     seconds' worth (OnStartTime); the type 2 one's type_param caps the
//     settled gold (GetLimitGold); the type 3 one's is the slot count. No
//     bonus: GetGoldRatio asks for a TYPE.UPPER the client doesn't have.
//   - a workplace's upgrade is its own row's upgrade, [gold] or [gold, 元宝],
//     shown while its town_level <= the town's level.
//   - CS_11202 cmd 2 upgrades a workplace (arg1, number[1] the time), 3
//     changes the slots' ships (kvargs1: slot -> ship), 4 takes the slots'
//     bubbles (arg_list, number the new start of each), 5 takes one
//     workplace's pile (arg1, number[2] the time), 6 takes every pile
//     (number: id, time, id, time ...). The gold comes as 66011 in
//     award_list: the client adds it to the settled gold and to the gold ever
//     got (drop.lua, virtual_type 103); any other 103 item of the town is
//     元宝. Cmd 1 does nothing on the client.
//
// What the server decides (推断, D: 自拟数值登记 补丁 98):
//   - a pile taken is capped by what the warehouse still holds, the rest is
//     lost (the page refuses to send once it is full).
//   - an upgrade loses the workplace's pile (OnUpgradePlace only restarts it).
//   - cmd 1 is refused.
//   - a bubble gives nothing (待核: LiquorFloor_tip says the guests give gold,
//     bubble / bubble_drop's other numbers have no known formula).

const (
	activityTypeTown2 = 135

	taskSubTown2Level = 9008 // 客栈等级达到N级 (absolute)
	taskSubTown2Place = 9009 // a workplace group's level, target: the group (absolute)

	town2TypeNumber = 1
	town2TypeLimit  = 2
	town2TypeRole   = 3

	// where the server keeps the town (the client's lists are built from them)
	town2PlaceList    = 101 // work id -> start
	town2SlotTimeList = 102 // slot -> start
	town2GoldList     = 103 // 1, 2, 3: the settled gold's units, millions, billions
	town2SlotShipList = 104 // slot -> ship
	town2Gold2List    = 105 // 1: 元宝
	town2AllList      = 106 // 1, 2, 3: the gold ever got
)

// activity_town_2 row (补丁 98 json: the fields the server reads)
type town2Config struct {
	GoldTimeLimit  uint32   `json:"gold_time_limit"`
	LevelUpGold    []uint64 `json:"level_up_gold"`
	BubbleInterval uint32   `json:"bubble_interval"`
	BubbleMax      uint32   `json:"bubble_max"`
	GoldItem       uint32   `json:"gold_item"`
}

// activity_town_work_level_2 row: one level of a workplace (group)
type town2WorkConfig struct {
	ActID     uint32     `json:"act_id"`
	Type      uint32     `json:"type"`
	Group     uint32     `json:"group"`
	Level     uint32     `json:"level"`
	TypeParam uint64     `json:"type_param"`
	TownLevel uint32     `json:"town_level"`
	Upgrade   [][]uint32 `json:"upgrade"`
}

var (
	town2Configs map[uint32]town2Config
	town2Works   map[uint32]town2WorkConfig
	town2Next    map[uint32]uint32    // work id -> the group's next level's
	town2First   map[[2]uint32]uint32 // (activity, group) -> the lowest level's work id
)

// loadTown2Data loads activity_town_2 / _work_level_2 (补丁 98, from the
// client's sharecfg); a region without them refuses every TOWN2 operation.
func loadTown2Data() error {
	town2Configs, town2Works = nil, nil
	_, err := gamedata.Feature(
		gamedata.Load("activity_town_2", &town2Configs),
		gamedata.Load("activity_town_work_level_2", &town2Works),
	)
	byLevel := map[[3]uint32]uint32{}
	town2First = map[[2]uint32]uint32{}
	for id, work := range town2Works {
		byLevel[[3]uint32{work.ActID, work.Group, work.Level}] = id
		key := [2]uint32{work.ActID, work.Group}
		if first, ok := town2First[key]; !ok || work.Level < town2Works[first].Level {
			town2First[key] = id
		}
	}
	town2Next = map[uint32]uint32{}
	for id, work := range town2Works {
		if next, ok := byLevel[[3]uint32{work.ActID, work.Group, work.Level + 1}]; ok {
			town2Next[id] = next
		}
	}
	return err
}

// town2State is a commander's TOWN2 as the server keeps it.
type town2State struct {
	cfg    town2Config
	row    db.CommanderActivity
	places map[uint32]uint32 // work id -> start
	slots  map[uint32]townSlot
	gold   uint64 // settled
	gold2  uint64 // 元宝
	all    uint64 // the gold ever got
}

func loadTown2(ctx context.Context, queries *db.Queries, commanderID uint32, config activityConfig, now uint32) (town2State, error) {
	row, err := activityState(ctx, queries, commanderID, config)
	if err != nil {
		return town2State{}, err
	}
	lists, err := activityKeyValues(ctx, queries, commanderID)
	if err != nil {
		return town2State{}, err
	}
	return town2From(config, row, lists[config.ID], now), nil
}

func town2Sum(list []*protobuf.KEYVALUE_P11) uint64 {
	var gold uint64
	for _, kv := range list {
		switch kv.GetKey() {
		case 1:
			gold += uint64(kv.GetValue())
		case 2:
			gold += uint64(kv.GetValue()) * 1_000_000
		case 3:
			gold += uint64(kv.GetValue()) * 1_000_000_000
		}
	}
	return gold
}

func town2From(config activityConfig, row db.CommanderActivity, lists map[uint32][]*protobuf.KEYVALUE_P11, now uint32) town2State {
	st := town2State{cfg: town2Configs[config.ID], row: row, places: map[uint32]uint32{}, slots: map[uint32]townSlot{}}
	for _, kv := range lists[town2PlaceList] {
		if work, known := town2Works[kv.GetKey()]; known && work.ActID == config.ID && st.placeIn(work.Group) == 0 {
			st.places[kv.GetKey()] = kv.GetValue()
		}
	}
	// a new town, or a group it lacks: the group's lowest level (the client
	// needs the warehouse and the inn from the start)
	for key, id := range town2First {
		if key[0] == config.ID && st.placeIn(key[1]) == 0 {
			st.places[id] = now
		}
	}
	for _, kv := range lists[town2SlotTimeList] {
		slot := st.slots[kv.GetKey()]
		slot.start = kv.GetValue()
		st.slots[kv.GetKey()] = slot
	}
	for _, kv := range lists[town2SlotShipList] {
		slot := st.slots[kv.GetKey()]
		slot.ship = kv.GetValue()
		st.slots[kv.GetKey()] = slot
	}
	st.gold = town2Sum(lists[town2GoldList])
	st.all = town2Sum(lists[town2AllList])
	for _, kv := range lists[town2Gold2List] {
		if kv.GetKey() == 1 {
			st.gold2 = uint64(kv.GetValue())
		}
	}
	return st
}

// placeIn is the town's workplace of a group, 0 when there is none.
func (st *town2State) placeIn(group uint32) uint32 {
	for id := range st.places {
		if town2Works[id].Group == group {
			return id
		}
	}
	return 0
}

// param is the type_param of the town's workplace of a type, 0 without one.
func (st *town2State) param(kind uint32) uint64 {
	for id := range st.places {
		if work := town2Works[id]; work.Type == kind {
			return work.TypeParam
		}
	}
	return 0
}

func (st *town2State) limit() uint64 { return st.param(town2TypeLimit) }

func (st *town2State) slotCount() uint32 { return uint32(min(st.param(town2TypeRole), math.MaxUint32)) }

// held is the gold the client counts (GetTotalGold): the settled gold, capped.
func (st *town2State) held() uint64 { return min(st.gold, st.limit()) }

// level is the town's level from the gold ever got (TownLevel).
func (st *town2State) level() uint32 {
	level, sum := uint32(1), uint64(0)
	for _, gold := range st.cfg.LevelUpGold {
		sum += gold
		if st.all < sum {
			break
		}
		level++
	}
	return level
}

// pile is a type 1 workplace's gold at now, gold_time_limit seconds at most.
func (st *town2State) pile(id, now uint32) uint64 {
	work, start := town2Works[id], st.places[id]
	if work.Type != town2TypeNumber || now <= start {
		return 0
	}
	return work.TypeParam * uint64(min(now-start, st.cfg.GoldTimeLimit))
}

// take moves a workplace's pile into the settled gold, as much as the
// warehouse still holds, and restarts it; what it took.
func (st *town2State) take(id, now uint32) uint64 {
	pile := st.pile(id, now)
	if pile == 0 {
		return 0
	}
	var room uint64
	if limit := st.limit(); st.gold < limit {
		room = limit - st.gold
	}
	got := min(pile, room)
	st.gold += got
	st.all += got
	st.places[id] = now
	return got
}

func (tx *Tx) saveTown2(st town2State) error {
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
		if err := add(town2PlaceList, id, start); err != nil {
			return err
		}
	}
	for pos, slot := range st.slots {
		if err := add(town2SlotTimeList, pos, slot.start); err != nil {
			return err
		}
		if err := add(town2SlotShipList, pos, slot.ship); err != nil {
			return err
		}
	}
	for list, gold := range map[uint32]uint64{town2GoldList: st.gold, town2AllList: st.all} {
		for i, part := range townGoldParts(gold) {
			if part != 0 {
				if err := add(list, uint32(i+1), part); err != nil {
					return err
				}
			}
		}
	}
	if st.gold2 != 0 {
		return add(town2Gold2List, 1, uint32(min(st.gold2, math.MaxUint32)))
	}
	return nil
}

// town2Lists are the town's date1_key_value_list as TownActivity2.Ctor reads it.
func town2Lists(st town2State) []*protobuf.KEYVALUELIST_P11 {
	kv := func(k, v uint32) *protobuf.KEYVALUE_P11 {
		return &protobuf.KEYVALUE_P11{Key: proto.Uint32(k), Value: proto.Uint32(v)}
	}
	split := func(key uint32, gold uint64) *protobuf.KEYVALUELIST_P11 {
		list := &protobuf.KEYVALUELIST_P11{Key: proto.Uint32(key)}
		for i, part := range townGoldParts(gold) {
			list.ValueList = append(list.ValueList, kv(uint32(i+1), part))
		}
		return list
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
	gold2 := &protobuf.KEYVALUELIST_P11{Key: proto.Uint32(4), ValueList: []*protobuf.KEYVALUE_P11{kv(1, uint32(min(st.gold2, math.MaxUint32)))}}
	return []*protobuf.KEYVALUELIST_P11{places, slots, split(3, st.gold), gold2, split(5, st.all)}
}

// town2Info fills a TOWN2's lists in SC_11200.
func town2Info(info *protobuf.ACTIVITYINFO, config activityConfig, row db.CommanderActivity, lists map[uint32][]*protobuf.KEYVALUE_P11, now time.Time) {
	if config.Type != activityTypeTown2 {
		return
	}
	st := town2From(config, row, lists, uint32(now.Unix()))
	info.Date1KeyValueList = town2Lists(st)
}

// town2Operation answers CS_11202 of a type 135 activity.
func (game *Game) town2Operation(client *connection.Client, config activityConfig, req *protobuf.CS_11202, now time.Time) error {
	reply := &protobuf.SC_11203{Result: result(nil)}
	err := game.tx(context.Background(), client, func(tx *Tx) error {
		return tx.town2Apply(config, req, uint32(now.Unix()), reply)
	})
	if refused(err) {
		return client.Send(&protobuf.SC_11203{Result: result(err)})
	}
	if err != nil {
		return err
	}
	return client.Send(reply)
}

func (tx *Tx) town2Apply(config activityConfig, req *protobuf.CS_11202, now uint32, reply *protobuf.SC_11203) error {
	cfg, ok := town2Configs[config.ID]
	if config.Type != activityTypeTown2 || !ok || cfg.GoldItem == 0 {
		return errRefused
	}
	st, err := loadTown2(tx.ctx, tx.Queries, tx.commanderID, config, now)
	if err != nil {
		return err
	}
	switch req.GetCmd() {
	case 2: // UPGRADE_PLACE
		id := req.GetArg1()
		work := town2Works[id]
		next := town2Next[id]
		if _, held := st.places[id]; !held || next == 0 || len(work.Upgrade) == 0 || len(work.Upgrade) > 2 || st.level() < work.TownLevel {
			return errRefused
		}
		// OnUpgradePlace takes upgrade[1] from the settled gold, upgrade[2] from 元宝
		for i, cost := range work.Upgrade {
			if len(cost) != 3 || cost[0] != dropTypeVItem {
				return errRefused
			}
			switch {
			case i == 0 && cost[1] == cfg.GoldItem:
				if st.held() < uint64(cost[2]) {
					return errRefused
				}
			case i == 1 && cost[1] != cfg.GoldItem && town2ItemActivity(cost[1]) == config.ID:
				if st.gold2 < uint64(cost[2]) {
					return errRefused
				}
			default:
				return errRefused
			}
		}
		st.gold -= uint64(work.Upgrade[0][2])
		if len(work.Upgrade) == 2 {
			st.gold2 -= uint64(work.Upgrade[1][2])
		}
		delete(st.places, id)
		st.places[next] = now
		reply.Number = []uint32{now}
	case 3: // CHANGE_SHIPS
		unlocked := st.slotCount()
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
		if len(positions) == 0 || cfg.BubbleInterval == 0 {
			return errRefused
		}
		for i, pos := range positions {
			slot, ok := st.slots[pos]
			if !ok || slot.ship == 0 || slot.start == 0 || now < slot.start+cfg.BubbleInterval || slices.Contains(positions[:i], pos) {
				return errRefused
			}
			slot.start = now
			st.slots[pos] = slot
			reply.Number = append(reply.Number, now)
		}
	case 5: // SETTLE_GOLD: one workplace
		id := req.GetArg1()
		if _, held := st.places[id]; !held || town2Works[id].Type != town2TypeNumber {
			return errRefused
		}
		got := st.take(id, now)
		if got == 0 {
			return errRefused
		}
		reply.Number = []uint32{now, now}
		reply.AwardList = []*protobuf.DROPINFO{dropInfo(dropTypeVItem, cfg.GoldItem, uint32(min(got, math.MaxUint32)))}
	case 6: // ALL_GOLD
		var total uint64
		for _, id := range slices.Sorted(mapKeys(st.places)) {
			if st.gold >= st.limit() {
				break
			}
			if got := st.take(id, now); got != 0 {
				total += got
				reply.Number = append(reply.Number, id, now)
			}
		}
		if total == 0 {
			return errRefused
		}
		reply.AwardList = []*protobuf.DROPINFO{dropInfo(dropTypeVItem, cfg.GoldItem, uint32(min(total, math.MaxUint32)))}
	default: // 1 (UPGRADE_TOWN) does nothing on the client
		return errRefused
	}
	return tx.saveTown2(st)
}

// town2ItemActivity is the TOWN2 a 66011 / 66012 drop goes to (virtual_type
// 103 linked to a type 135 activity), 0 for any other item.
func town2ItemActivity(id uint32) uint32 {
	link, ok := vitemLinks[id]
	if !ok || link.VirtualType != virtualTypeActivityPT || link.LinkID == 0 {
		return 0
	}
	if activitySnapshot().configs[link.LinkID].Type != activityTypeTown2 {
		return 0
	}
	return link.LinkID
}

// addTown2Item keeps a TOWN2 drop with its town: the gold item adds to the
// settled gold and the gold ever got, any other to 元宝 (drop.lua, 103).
func (tx *Tx) addTown2Item(id, count uint32) error {
	config := activitySnapshot().configs[town2ItemActivity(id)]
	st, err := loadTown2(tx.ctx, tx.Queries, tx.commanderID, config, uint32(time.Now().Unix()))
	if err != nil {
		return err
	}
	if id == st.cfg.GoldItem {
		st.gold += uint64(count)
		st.all += uint64(count)
	} else {
		st.gold2 += uint64(count)
	}
	return tx.saveTown2(st)
}

// town2Held is a 1006 task's progress on a TOWN2's item (the gold as
// getVitemNumber counts it, or 元宝), ok false when the activity isn't one.
func town2Held(ctx context.Context, queries *db.Queries, commanderID, activityID, item uint32) (uint32, bool, error) {
	config := activitySnapshot().configs[activityID]
	if config.Type != activityTypeTown2 {
		return 0, false, nil
	}
	st, err := loadTown2(ctx, queries, commanderID, config, uint32(time.Now().Unix()))
	if err != nil {
		return 0, true, err
	}
	if item == st.cfg.GoldItem {
		return uint32(min(st.held(), math.MaxUint32)), true, nil
	}
	return uint32(min(st.gold2, math.MaxUint32)), true, nil
}

// spendTown2Item takes a claimed 1006 task's gold / 元宝 (subVitemNumber).
func (tx *Tx) spendTown2Item(activityID, item, count uint32) (bool, error) {
	config := activitySnapshot().configs[activityID]
	if config.Type != activityTypeTown2 {
		return false, nil
	}
	st, err := loadTown2(tx.ctx, tx.Queries, tx.commanderID, config, uint32(time.Now().Unix()))
	if err != nil {
		return true, err
	}
	if item == st.cfg.GoldItem {
		if st.held() < uint64(count) {
			return true, ErrNotEnough
		}
		st.gold -= uint64(count)
	} else {
		if st.gold2 < uint64(count) {
			return true, ErrNotEnough
		}
		st.gold2 -= uint64(count)
	}
	return true, tx.saveTown2(st)
}

// town2Activity is the TOWN2 the 9008 / 9009 tasks are about: the type 135
// activity, the lowest id if the data has more.
func town2Activity() (activityConfig, bool) {
	var found activityConfig
	for id, config := range activitySnapshot().configs {
		if config.Type == activityTypeTown2 && (found.ID == 0 || id < found.ID) {
			found = config
		}
	}
	return found, found.ID != 0
}

// town2TaskProgress is a 9008 / 9009 task's progress, ok false for any other.
func town2TaskProgress(ctx context.Context, queries *db.Queries, commanderID uint32, config taskConfig) (uint32, bool, error) {
	if config.SubType != taskSubTown2Level && config.SubType != taskSubTown2Place {
		return 0, false, nil
	}
	town, ok := town2Activity()
	if !ok {
		return 0, true, nil
	}
	st, err := loadTown2(ctx, queries, commanderID, town, uint32(time.Now().Unix()))
	if err != nil {
		return 0, true, err
	}
	if config.SubType == taskSubTown2Level {
		return st.level(), true, nil
	}
	groups := gamedata.IDs(config.TargetID)
	if len(groups) != 1 {
		return 0, true, nil
	}
	if id := st.placeIn(groups[0]); id != 0 {
		return town2Works[id].Level, true, nil
	}
	return 0, true, nil
}
