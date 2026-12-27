package game

import (
	"context"
	"encoding/json"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 73 (2026-12-10): ACTIVITY_TYPE_MONOPOLY (51), the racing boards of
// version 4: 5460 (2024, MonopolyCar2024Game, 32 cells 6001-6032, events
// 6xx) and 51111 (2026, MonopolyCar2026Game, its subclass, 11 cells
// 7001-7011, events 7xx). The tables are the client's own
// (activity_event_monopoly / _map / _event, copied into the server's data).
//
// Client (MonopolyOPCommand, MonopolyCar2024Game / Mediator / Page,
// RapidSeasideMonopolyPage; static), CS_11202:
//   cmd 1 throw: number[1] the dice (the client goes on when it is above 0);
//         data3 = it, data1_list[2]++. The throws a commander has are
//         ceil((now - data1) / 86400) * daily_time + data1_list[1]
//   cmd 2 move: number = {steps left, the event to trigger, the cells moved
//         through...}: data3, data4, data2 = the last cell (cells are the
//         map's positions 1..n in map id order). A path through cell 1 is a
//         lap: data1_list[3]++ and data1_list[4] (the picked ship) = 0, the
//         client then asks for a ship again (cmd 6) before moving on
//   cmd 3 trigger data4's event: the same number, award_list the event's
//   cmd 6 arg1 a ship of ship_reward: data1_list[4], data3_list += it
//   cmd 7 arg1 auto: data1_list[5]; cmd 8 arg1 a dialogue read: data4_list
//   cmd 9 arg1 a lap reward (the claimed ones + 1): data1_list[6] = arg1;
//         sum_lap_reward_show[arg1], once its laps are done (gameset
//         MONOPOLY_AWARD_LIST: 3 6 9; laps done = data1_list[3] - 1, which
//         starts at 1)
// number[2] is the event id the move or trigger stops on (data4, the
// client's effectId): read from the command, which stores it as data4.
//
// The events' rewards are their story texts' (gamecfg/story/saichedafuweng
// eventv2-*: "获得了奖励【物资*100】"...: the drop ids 902792... have no content
// anywhere, see notes\掉落编号-到底有没有-20261210.md); 强化部件T3 is read as
// 通用部件T3 (17003), 五星 / 四星装备设计图纸 as the mystery designs 52003 /
// 52004 drawn when given. SELF-MADE (notes\自拟数值登记.md): which events a
// cell's icon draws (no table says: monopolyIconEvents) and their weights,
// that a move stops on cell 1 when it laps (the client resets the ship
// there), that the start cell has no event, and that picking a ship gives
// nothing (ship_reward's drops 902817... have no content).

const (
	activityTypeMonopoly   = 51
	monopolyVersionRacing  = 4
	monopolyEventsPerBoard = 25

	monopolyCmdThrow    = 1
	monopolyCmdMove     = 2
	monopolyCmdTrigger  = 3
	monopolyCmdPick     = 6
	monopolyCmdAuto     = 7
	monopolyCmdDialogue = 8
	monopolyCmdLapAward = 9

	itemCognitiveChips      = 15008 // 心智单元
	itemQuickFinisher       = 15003 // 快速完成工具
	itemGeneralPartT3       = 17003 // 通用部件T3 (the texts' 强化部件T3)
	itemMeowBoxSR           = 20012
	itemMeowBoxSSR          = 20013
	vitemMysterySRDesign    = 52003 // 未知超稀有设计图 (五星装备设计图纸)
	vitemMysteryEliteDesign = 52004 // 未知精锐设计图 (四星装备设计图纸)
)

type monopolyRow struct {
	ID         uint32     `json:"id"`
	Version    uint32     `json:"version"`
	DailyTime  uint32     `json:"daily_time"`
	Map        []uint32   `json:"map"`
	ShipReward [][]uint32 `json:"ship_reward"`
	LapRewards [][]uint32 `json:"sum_lap_reward_show"`
}

type monopolyCell struct {
	ID   uint32 `json:"id"`
	Type uint32 `json:"type"`
	Icon string `json:"icon"`
}

type monopolyEvent struct {
	ID     uint32          `json:"id"`
	Effect json.RawMessage `json:"effect"`
}

var (
	monopolyRows    map[uint32]monopolyRow
	monopolyCells   map[uint32]monopolyCell
	monopolyEvents  map[uint32]monopolyEvent
	monopolyLapLaps []uint32
	monopolyOn      bool
)

func loadMonopolyData() error {
	on, err := gamedata.Feature(
		gamedata.Load("activity_event_monopoly", &monopolyRows),
		gamedata.Load("activity_event_monopoly_map", &monopolyCells),
		gamedata.Load("activity_event_monopoly_event", &monopolyEvents),
	)
	monopolyOn = on && err == nil
	monopolyLapLaps = nil
	if gamedata.GamesetDescription("MONOPOLY_AWARD_LIST", &monopolyLapLaps) != nil || len(monopolyLapLaps) == 0 {
		monopolyLapLaps = []uint32{3, 6, 9} // the client's own default
	}
	return err
}

type monopolyDrop struct{ kind, id, number uint32 }

// monopolyEventDrops are the rewards of a board's events by their number on
// the board (event id - the board's base): the story texts'.
var monopolyEventDrops = map[uint32]monopolyDrop{
	1: {dropTypeResource, ResourceGold, 100}, 2: {dropTypeResource, ResourceGold, 1000}, 3: {dropTypeResource, ResourceGold, 2000},
	4: {dropTypeResource, ResourceOil, 10}, 5: {dropTypeResource, ResourceOil, 50}, 6: {dropTypeResource, ResourceOil, 100},
	7: {dropTypeItem, itemCognitiveChips, 10}, 8: {dropTypeItem, itemCognitiveChips, 50}, 9: {dropTypeItem, itemCognitiveChips, 150},
	10: {dropTypeItem, itemGeneralPartT3, 2}, 11: {dropTypeItem, itemGeneralPartT3, 8}, 12: {dropTypeItem, itemGeneralPartT3, 20},
	13: {dropTypeItem, vitemMysterySRDesign, 2}, 14: {dropTypeItem, vitemMysterySRDesign, 4}, 15: {dropTypeItem, vitemMysterySRDesign, 6},
	16: {dropTypeItem, vitemMysteryEliteDesign, 3}, 17: {dropTypeItem, vitemMysteryEliteDesign, 6}, 18: {dropTypeItem, vitemMysteryEliteDesign, 10},
	19: {dropTypeItem, itemQuickFinisher, 1},
	20: {dropTypeItem, itemMeowBoxSR, 1}, 21: {dropTypeItem, itemMeowBoxSR, 5}, 22: {dropTypeItem, itemMeowBoxSSR, 1},
}

// monopolyIconEvents are the events a cell's icon draws, with their weights
// (SELF-MADE: no table maps an icon to events).
var monopolyIconEvents = map[string][][2]uint32{
	"icon_3": {{1, 6}, {2, 3}, {3, 1}, {4, 6}, {5, 3}, {6, 1}, {7, 6}, {8, 3}, {9, 1}}, // 物资 石油 心智单元
	"icon_4": {{10, 6}, {11, 3}, {12, 1}, {19, 6}},                                     // 强化部件 快速完成工具
	"icon_5": {{13, 3}, {14, 2}, {15, 1}, {16, 6}, {17, 3}, {18, 1}},                   // 五星 四星设计图
	"icon_1": {{20, 6}, {21, 3}, {22, 1}},                                              // 喵箱
	"icon_2": {{23, 6}, {24, 3}, {25, 1}},                                              // 前进 1 2 3 格
}

// monopolySetup is a type 51 activity this implements: a racing board of
// version 4 whose cells and events are all known.
type monopolySetup struct {
	row   monopolyRow
	cells []monopolyCell // positions 1..n
	base  uint32         // the board's events are base+1 .. base+25
}

func monopolyOf(config activityConfig) (monopolySetup, bool) {
	var setup monopolySetup
	if !monopolyOn || config.Type != activityTypeMonopoly {
		return setup, false
	}
	row, ok := monopolyRows[config.ConfigID]
	if !ok || row.Version != monopolyVersionRacing || len(row.Map) < 2 || row.DailyTime == 0 {
		return setup, false
	}
	ids := slices.Sorted(slices.Values(row.Map))
	for _, id := range ids {
		cell, ok := monopolyCells[id]
		if !ok {
			return setup, false
		}
		if cell.Type != 1 && monopolyIconEvents[cell.Icon] == nil {
			return setup, false
		}
		setup.cells = append(setup.cells, cell)
	}
	setup.base = ids[0] / 10
	for i := uint32(1); i <= monopolyEventsPerBoard; i++ {
		if _, ok := monopolyEvents[setup.base+i]; !ok {
			return setup, false
		}
	}
	setup.row = row
	return setup, true
}

// forward is how many cells an event moves on (its effect {"go_forward", n}).
func (event monopolyEvent) forward() uint32 {
	var effect []json.RawMessage
	var kind string
	var n uint32
	if json.Unmarshal(event.Effect, &effect) != nil || len(effect) != 2 ||
		json.Unmarshal(effect[0], &kind) != nil || kind != "go_forward" || json.Unmarshal(effect[1], &n) != nil {
		return 0
	}
	return n
}

// eventAt draws the event of position pos (none on the start cell).
func (setup monopolySetup) eventAt(pos uint32) uint32 {
	if pos == 0 || int(pos) > len(setup.cells) || setup.cells[pos-1].Type == 1 {
		return 0
	}
	choices := monopolyIconEvents[setup.cells[pos-1].Icon]
	total := uint32(0)
	for _, choice := range choices {
		total += choice[1]
	}
	roll := rand.Uint32N(total)
	for _, choice := range choices {
		if roll < choice[1] {
			return setup.base + choice[0]
		}
		roll -= choice[1]
	}
	return 0
}

// drops are what event pays.
func (setup monopolySetup) drops(event uint32) []*protobuf.DROPINFO {
	drop, ok := monopolyEventDrops[event-setup.base]
	if !ok || event <= setup.base {
		return nil
	}
	switch drop.id {
	case vitemMysterySRDesign:
		return resolveContent(nil, dropTypeItem, drop.id, drop.number)
	case vitemMysteryEliteDesign:
		// drawn among the Elite designs, as a research project's (technology.go)
		var drops []*protobuf.DROPINFO
		for range drop.number {
			if len(researchT2Designs) > 0 {
				drops = mergeDrop(drops, dropTypeItem, researchT2Designs[rand.IntN(len(researchT2Designs))], 1)
			}
		}
		return drops
	}
	return []*protobuf.DROPINFO{dropInfo(drop.kind, drop.id, drop.number)}
}

// monopolyLists are what the activity row keeps besides data1_list (in
// str_data1): the ships picked (data3_list) and the dialogues read (data4_list).
type monopolyLists struct {
	Ships []uint32 `json:"s,omitempty"`
	Read  []uint32 `json:"r,omitempty"`
}

func monopolyListsOf(state db.CommanderActivity) monopolyLists {
	var lists monopolyLists
	if state.StrData1 != "" {
		_ = json.Unmarshal([]byte(state.StrData1), &lists)
	}
	return lists
}

// monopolyState fills a new row: data1 the start (the activity's own, or
// today), data1_list {extra throws, throws used, lap (from 1), ship, auto,
// lap rewards claimed}.
func monopolyState(config activityConfig, state db.CommanderActivity, now time.Time) db.CommanderActivity {
	if state.Data1 == 0 {
		start := config.Time.Start
		if start.IsZero() || start.After(now) {
			start = startOfDay(now)
		}
		state.Data1 = uint32(start.Unix())
	}
	if len(state.Data1List) < 6 {
		list := []uint32{0, 0, 1, 0, 0, 0}
		copy(list, state.Data1List)
		if len(state.Data1List) < 3 {
			list[2] = 1
		}
		state.Data1List = list
	}
	return state
}

// throws is how many throws the commander has had by now.
func (setup monopolySetup) throws(state db.CommanderActivity, now time.Time) uint32 {
	elapsed := now.Unix() - int64(state.Data1)
	if elapsed <= 0 {
		return state.Data1List[0]
	}
	return uint32((elapsed+86399)/86400)*setup.row.DailyTime + state.Data1List[0]
}

// move moves the car up to steps cells on, stopping on cell 1 when it laps
// there; it returns the cells moved through and the steps left.
func (setup monopolySetup) move(state *db.CommanderActivity, steps uint32) ([]uint32, uint32) {
	n := uint32(len(setup.cells))
	pos := max(state.Data2, 1)
	var path []uint32
	for steps > 0 {
		pos = pos%n + 1
		path = append(path, pos)
		steps--
		if pos == 1 {
			state.Data1List[2]++
			state.Data1List[3] = 0
			break
		}
	}
	state.Data2 = pos
	if steps == 0 {
		state.Data4 = setup.eventAt(pos)
	} else {
		state.Data4 = 0
	}
	state.Data3 = steps
	return path, steps
}

// monopolyInfo shows the row as the page reads it.
func monopolyInfo(info *protobuf.ACTIVITYINFO, config activityConfig, state db.CommanderActivity, now time.Time) {
	if _, ok := monopolyOf(config); !ok {
		return
	}
	state = monopolyState(config, state, now)
	lists := monopolyListsOf(state)
	info.Data1 = &state.Data1
	info.Data1List = state.Data1List
	info.Data2List = []uint32{0, 0, 0} // no red packets on these boards (reward_time 0)
	info.Data3List, info.Data4List = lists.Ships, lists.Read
	info.StrData1 = nil
}

// monopolyOperation answers CS_11202 of a type 51 activity.
func (game *Game) monopolyOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	setup, ok := monopolyOf(config)
	reply := &protobuf.SC_11203{Result: result(nil)}
	err := errRefused
	if ok {
		now := time.Now()
		err = game.tx(context.Background(), client, func(tx *Tx) error {
			state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
			if err != nil {
				return err
			}
			state = monopolyState(config, state, now)
			lists := monopolyListsOf(state)
			switch req.GetCmd() {
			case monopolyCmdThrow:
				if state.Data3 != 0 || state.Data4 != 0 || state.Data1List[1] >= setup.throws(state, now) {
					return errRefused
				}
				dice := rand.Uint32N(6) + 1
				state.Data3 = dice
				state.Data1List[1]++
				reply.Number = []uint32{dice}
			case monopolyCmdMove:
				if state.Data3 == 0 || state.Data4 != 0 || state.Data1List[3] == 0 {
					return errRefused
				}
				path, _ := setup.move(&state, state.Data3)
				reply.Number = append([]uint32{state.Data3, state.Data4}, path...)
			case monopolyCmdTrigger:
				if state.Data4 == 0 {
					return errRefused
				}
				event := monopolyEvents[state.Data4]
				reply.AwardList = setup.drops(state.Data4)
				var path []uint32
				if n := event.forward(); n > 0 {
					path, _ = setup.move(&state, n)
				} else {
					state.Data3, state.Data4 = 0, 0
				}
				reply.Number = append([]uint32{state.Data3, state.Data4}, path...)
			case monopolyCmdPick:
				ship := req.GetArg1()
				if state.Data1List[3] != 0 || !slices.ContainsFunc(setup.row.ShipReward, func(r []uint32) bool { return len(r) > 0 && r[0] == ship }) {
					return errRefused
				}
				state.Data1List[3] = ship
				if !slices.Contains(lists.Ships, ship) {
					lists.Ships = append(lists.Ships, ship)
				}
				reply.Number = []uint32{state.Data3, state.Data4}
			case monopolyCmdAuto:
				state.Data1List[4] = min(req.GetArg1(), 1)
			case monopolyCmdDialogue:
				if req.GetArg1() == 0 {
					return errRefused
				}
				if !slices.Contains(lists.Read, req.GetArg1()) {
					lists.Read = append(lists.Read, req.GetArg1())
				}
			case monopolyCmdLapAward:
				index := req.GetArg1()
				laps := state.Data1List[2] - 1
				if index != state.Data1List[5]+1 || int(index) > len(setup.row.LapRewards) || int(index) > len(monopolyLapLaps) ||
					laps < monopolyLapLaps[index-1] || len(setup.row.LapRewards[index-1]) < 3 {
					return errRefused
				}
				award := setup.row.LapRewards[index-1]
				reply.AwardList = []*protobuf.DROPINFO{dropInfo(award[0], award[1], award[2])}
				state.Data1List[5] = index
			default:
				return errRefused
			}
			if err := tx.grantDrops(reply.AwardList); err != nil {
				return err
			}
			raw, _ := json.Marshal(lists)
			state.StrData1 = string(raw)
			return tx.SaveActivity(tx.ctx, db.SaveActivityParams(state))
		})
	}
	if refused(err) {
		return client.Send(&protobuf.SC_11203{Result: result(errRefused)})
	}
	if err != nil {
		return err
	}
	return client.Send(reply)
}
