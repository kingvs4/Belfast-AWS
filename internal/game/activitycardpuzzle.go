package game

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 85 (2026-12-11): ACTIVITY_TYPE_CARD_PUZZLE (102), 4887's card puzzle
// (信息对抗模拟测试) page: config_data = [[stages], [[count, award], ...]], the
// stages being puzzle_combat_template ids (100, 103, 104, 105, 106).
//
// Client (static):
//   - battlegatecardpuzzle.lua Exit: the battle runs in the client; on an S
//     score it sends CS_11202 cmd 1 arg1 = the stage (puzzleCombatID) through
//     ActivityCardPuzzleCombatCommand, which on result 0 adds arg1 to
//     data2_list if it isn't there yet, and otherwise shows the error tip. A
//     stage won again sends cmd 1 again, so a known stage is answered 0 and
//     changes nothing.
//   - cardpuzzlepage.lua: data2_list = the won stages (finishList, progress
//     #data2_list / #stages; any stage can be picked, no order); data1_list =
//     the claimed tiers (gotList). The get button sends cmd 2 arg1 = the first
//     unclaimed tier count <= #data2_list; ActivityOperationCommand adds arg1
//     to data1_list on success.
//
// cmd 2 is NOT done: the only tier's award is [5, 900262], and 900262 is the
// ship table's King George V NPC copy (the 9002xx range), with no drop content
// anywhere — no source for what the tier gives (待核). It stays refused.
// The won stages live in str_data1 (the page doesn't read it), shown on the
// wire as data2_list.

const activityTypeCardPuzzle = 102

// cardPuzzleStages is config_data[1] of a type 102 activity, nil when it isn't
// one or the row doesn't have that shape.
func cardPuzzleStages(config activityConfig) []uint32 {
	if config.Type != activityTypeCardPuzzle {
		return nil
	}
	var data []json.RawMessage
	if json.Unmarshal(config.ConfigData, &data) != nil || len(data) < 1 {
		return nil
	}
	var stages []uint32
	if json.Unmarshal(data[0], &stages) != nil || len(stages) == 0 {
		return nil
	}
	return stages
}

type cardPuzzleLists struct {
	Won []uint32 `json:"w,omitempty"` // data2_list
}

func cardPuzzleListsOf(state db.CommanderActivity) cardPuzzleLists {
	var lists cardPuzzleLists
	if state.StrData1 != "" {
		_ = json.Unmarshal([]byte(state.StrData1), &lists)
	}
	return lists
}

func (lists cardPuzzleLists) store(state *db.CommanderActivity) {
	raw, _ := json.Marshal(lists)
	state.StrData1 = string(raw)
}

// cardPuzzleInfo shows the won stages on the wire instead of the str_data1
// they are kept in.
func cardPuzzleInfo(info *protobuf.ACTIVITYINFO, config activityConfig, state db.CommanderActivity) {
	if cardPuzzleStages(config) == nil {
		return
	}
	info.StrData1 = nil
	info.Data2List = cardPuzzleListsOf(state).Won
}

// cardPuzzleOperation answers CS_11202 of a type 102 activity: cmd 1 records a
// won stage; anything else is refused.
func (game *Game) cardPuzzleOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	err := game.cardPuzzleApply(client, config, req)
	if refused(err) {
		return client.Send(&protobuf.SC_11203{Result: result(errRefused)})
	}
	if err != nil {
		return err
	}
	return client.Send(&protobuf.SC_11203{Result: result(nil)})
}

// cardPuzzleApply is cardPuzzleOperation without the reply: nil (result 0),
// errRefused (result 1) or a failure.
func (game *Game) cardPuzzleApply(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	stages := cardPuzzleStages(config)
	err := errRefused
	if stages != nil && req.GetCmd() == 1 && slices.Contains(stages, req.GetArg1()) {
		err = game.tx(context.Background(), client, func(tx *Tx) error {
			state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
			if err != nil {
				return err
			}
			lists := cardPuzzleListsOf(state)
			if slices.Contains(lists.Won, req.GetArg1()) {
				return nil // won again: nothing to store
			}
			lists.Won = append(lists.Won, req.GetArg1())
			lists.store(&state)
			return tx.SaveActivity(tx.ctx, db.SaveActivityParams(state))
		})
	}
	return err
}
