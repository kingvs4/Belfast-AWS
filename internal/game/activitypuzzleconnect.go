package game

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 60 (2026-12-09): ACTIVITY_TYPE_PUZZLE_CONNECT (1001), the ToLove
// collaboration's "帮帮我吧，菈菈小姐！" order pages (5691): seven orders
// (config_data 1..7, activity_tolove_jigsaw rows).
//
// Client (PuzzleConnectMediator / Layer / Game, static): CS_11202 with
//   cmd 1 arg1 order: pay the row's need ({1, resource, count}: 200 of resource
//         441, the energy crumb item 65048); data1_list += order. The page
//         sends it itself once the previous order is done (data3_list) and
//         the commander has enough
//   cmd 2 arg1 order: the jigsaw is solved (the page ran it): needs the order
//         in data1_list; data2_list += order
//   cmd 3 arg1 order: the circuit is drawn: needs the order in data2_list;
//         data3_list += order and the row's reward is given
// The page locks an order until the previous one is in data3_list (menu
// setActivity) and by day (Activity:getDayIndex, the client's own clock; the
// server doesn't gate days). Both puzzles run in the client and never talk to
// the server, so nothing else can be checked. data2_list and data3_list live in
// str_data1 (the client page doesn't read that field), shown on the wire as
// data2_list / data3_list.

const activityTypePuzzleConnect = 1001

type puzzleConnectRow struct {
	ID     uint32   `json:"id"`
	Need   []uint32 `json:"need"`
	Reward []uint32 `json:"reward"`
}

var (
	puzzleConnectRows map[uint32]puzzleConnectRow
	puzzleConnectOn   bool
)

func loadPuzzleConnectData() error {
	on, err := gamedata.Feature(gamedata.Load("activity_tolove_jigsaw", &puzzleConnectRows))
	puzzleConnectOn = on && err == nil
	return err
}

// puzzleConnectOrders is the orders of a type 1001 activity this implements,
// in config_data order.
func puzzleConnectOrders(config activityConfig) []uint32 {
	if !puzzleConnectOn || config.Type != activityTypePuzzleConnect {
		return nil
	}
	ids := gamedata.IDs(config.ConfigData)
	for _, id := range ids {
		row, ok := puzzleConnectRows[id]
		if !ok || len(row.Need) != 3 || row.Need[0] != 1 || len(row.Reward) != 3 {
			return nil
		}
	}
	return ids
}

type puzzleConnectLists struct {
	Solved []uint32 `json:"s,omitempty"` // data2_list
	Done   []uint32 `json:"d,omitempty"` // data3_list
}

func puzzleConnectListsOf(state db.CommanderActivity) puzzleConnectLists {
	var lists puzzleConnectLists
	if state.StrData1 != "" {
		_ = json.Unmarshal([]byte(state.StrData1), &lists)
	}
	return lists
}

func (lists puzzleConnectLists) store(state *db.CommanderActivity) {
	raw, _ := json.Marshal(lists)
	state.StrData1 = string(raw)
}

// puzzleConnectInfo shows the lists on the wire instead of the str_data1
// they are kept in.
func puzzleConnectInfo(info *protobuf.ACTIVITYINFO, config activityConfig, state db.CommanderActivity) {
	if puzzleConnectOrders(config) == nil {
		return
	}
	lists := puzzleConnectListsOf(state)
	info.StrData1 = nil
	info.Data2List, info.Data3List = lists.Solved, lists.Done
}

// puzzleConnectOperation answers CS_11202 of a type 1001 activity.
func (game *Game) puzzleConnectOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	orders := puzzleConnectOrders(config)
	reply := &protobuf.SC_11203{Result: result(nil)}
	err := errRefused
	if orders != nil {
		err = game.tx(context.Background(), client, func(tx *Tx) error {
			state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
			if err != nil {
				return err
			}
			lists := puzzleConnectListsOf(state)
			order := req.GetArg1()
			at := slices.Index(orders, order)
			if at < 0 {
				return errRefused
			}
			switch req.GetCmd() {
			case 1: // pay for the order, once, after the previous one is done
				if slices.Contains(state.Data1List, order) || (at > 0 && !slices.Contains(lists.Done, orders[at-1])) {
					return errRefused
				}
				// need is {drop type 1 (a player_resource), id, count}: the client
				// reads and shows it as the player's resource (441, whose item 65048 is
				// only its icon), not as a virtual bag item
				need := puzzleConnectRows[order].Need
				if err := tx.SpendResource(need[1], need[2]); err != nil {
					return err
				}
				state.Data1List = append(state.Data1List, order)
			case 2: // the jigsaw is solved
				if !slices.Contains(state.Data1List, order) || slices.Contains(lists.Solved, order) {
					return errRefused
				}
				lists.Solved = append(lists.Solved, order)
			case 3: // the circuit is drawn: the reward
				if !slices.Contains(lists.Solved, order) || slices.Contains(lists.Done, order) {
					return errRefused
				}
				lists.Done = append(lists.Done, order)
				reward := puzzleConnectRows[order].Reward
				reply.AwardList = []*protobuf.DROPINFO{dropInfo(reward[0], reward[1], reward[2])}
				if err := tx.grantDrops(reply.AwardList); err != nil {
					return err
				}
			default:
				return errRefused
			}
			lists.store(&state)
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

// 补丁 61 (2026-12-09) gave puzzleConnectCrumbs (20, self-made) per boss of any
// event stage or main line chapter from the third. 补丁 72 (2026-12-10): the
// wiki (碧蓝海事局危险发明迫近中！活动专题, each stage's 地图掉落, read from the
// page's HTML) gives the event's own stages (5679's chapters): T1 40, T2 50,
// T3 60, T4 70, T5 80, SP 100; the TTL stages "关卡内无其它掉落" and the EX one
// list none, so they give none, nor does another event's stage. The crumbs'
// text says "通过通关活动及第三章及以后关卡可获得": the main line chapters from the
// third (normal and hard) still give puzzleConnectCrumbs, the page naming no
// number. The server uses a provisional amount of 20.
const puzzleConnectCrumbs = 20

// puzzleConnectStageCrumbs are the wiki's crumbs of the event's stages.
var puzzleConnectStageCrumbs = map[uint32]uint32{
	1870001: 40, 1870002: 50, 1870003: 60, 1870004: 70, 1870005: 80, // T1-T5
	1870041: 100, // SP
}

// puzzleConnectMainChapter is whether chapter is a main line one from the
// third: 301... normal, 10301... hard.
func puzzleConnectMainChapter(chapter uint32) bool {
	switch {
	case chapter < 10000:
		return chapter/100 >= 3
	case chapter < 20000:
		return (chapter%10000)/100 >= 3
	}
	return false
}

// puzzleConnectChapterCrumbs is what a beaten boss of chapter gives.
func puzzleConnectChapterCrumbs(chapter uint32) uint32 {
	if crumbs, ok := puzzleConnectStageCrumbs[chapter]; ok {
		return crumbs
	}
	if puzzleConnectMainChapter(chapter) {
		return puzzleConnectCrumbs
	}
	return 0
}

// puzzleConnectDrops adds the crumbs of a beaten chapter boss to the
// settlement's drops, once per running connect puzzle.
func (tx *Tx) puzzleConnectDrops(drops []*protobuf.DROPINFO, chapter uint32, now time.Time) ([]*protobuf.DROPINFO, error) {
	crumbs := puzzleConnectChapterCrumbs(chapter)
	if !puzzleConnectOn || crumbs == 0 {
		return drops, nil
	}
	for _, config := range activitySnapshot().configs {
		orders := puzzleConnectOrders(config)
		if orders == nil {
			continue
		}
		running, err := activityRunning(tx.ctx, tx.Queries, tx.commanderID, config.ID, now)
		if err != nil {
			return drops, err
		}
		if !running {
			continue
		}
		drops = mergeDrop(drops, dropTypeResource, puzzleConnectRows[orders[0]].Need[1], crumbs)
	}
	return drops, nil
}
