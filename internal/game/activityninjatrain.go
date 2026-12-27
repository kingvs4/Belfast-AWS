package game

import (
	"context"
	"database/sql"
	"errors"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 47 (2026-12-08): ACTIVITY_TYPE_TRAIN (107, 5099), the 2023
// "苍闪忍法帖" 忍术指导场: five attributes, each trained twice with the PT
// "忍指南" (59507), a reward at every level.
//
// Client, static (SenrankaguraTrainScene, SenrankaguraTrainCommand,
// activity_event_pt_consume row 1): data1 the PT held, data1_list the level
// (0..2) of each of the five attributes, data2_list the phases' rewards
// taken. CS_11202 cmd 2 arg1 = the attribute, arg_list = {the phase, one
// more than the levels trained so far}: the cost (target[attribute][level+1]:
// 300 then 500) comes off data1, the attribute's level goes up, the phase is
// added to data2_list and award_list (the reply) is shown. The reward of a
// phase is activity_event_pt_consume.reward_display[phase] (the 10 phases are
// what the five attributes' two levels add up to); reward_drop names a drop
// table the client has no content for, so the displayed reward is what is
// given. The PT itself comes from the task activity of the series (5094,
// whose tasks give 59507) into the wallet, which is data1.
// Logged in notes\自拟数值登记.md: nothing, every number is the client's;
// that the reward given is reward_display (not reward_drop's table) is read.

const (
	activityTypeTrain = 107
	ninjaAttributes   = 5
)

// activity_event_pt_consume row
type ninjaRow struct {
	Pt            uint32     `json:"pt"`
	Target        [][]uint32 `json:"target"`
	RewardDisplay [][]uint32 `json:"reward_display"`
}

var ninjaRows map[uint32]ninjaRow

func loadNinjaTrainData() error {
	return gamedata.Load("activity_event_pt_consume", &ninjaRows)()
}

// ninjaRowOf is the row the client reads for every type 107 activity (row 1),
// when it is whole.
func ninjaRowOf(config activityConfig) (ninjaRow, bool) {
	row, ok := ninjaRows[1]
	if !ok || config.Type != activityTypeTrain || row.Pt == 0 || len(row.Target) != ninjaAttributes || len(row.RewardDisplay) == 0 {
		return ninjaRow{}, false
	}
	for _, costs := range row.Target {
		if len(costs) == 0 {
			return ninjaRow{}, false
		}
	}
	return row, true
}

// ninjaLevels is data1_list padded to the five attributes
func ninjaLevels(state db.CommanderActivity) []uint32 {
	levels := make([]uint32, ninjaAttributes)
	copy(levels, state.Data1List)
	return levels
}

func ninjaTotal(levels []uint32) uint32 {
	total := uint32(0)
	for _, level := range levels {
		total += level
	}
	return total
}

// ninjaProject sets a train page's data1 (the PT held) and data1_list, and
// returns data2_list: the phases taken, 1 to the levels trained.
func ninjaProject(ctx context.Context, queries *db.Queries, commanderID uint32, config activityConfig, state *db.CommanderActivity) ([]uint32, bool, error) {
	row, ok := ninjaRowOf(config)
	if !ok {
		return nil, false, nil
	}
	amount, err := queries.GetVirtualItem(ctx, db.GetVirtualItemParams{CommanderID: commanderID, ItemID: row.Pt})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, false, err
	}
	state.Data1 = amount
	levels := ninjaLevels(*state)
	state.Data1List = levels
	phases := make([]uint32, 0, ninjaTotal(levels))
	for phase := uint32(1); phase <= ninjaTotal(levels); phase++ {
		phases = append(phases, phase)
	}
	return phases, true, nil
}

func (game *Game) ninjaTrainOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	reply := &protobuf.SC_11203{Result: result(nil)}
	err := game.tx(context.Background(), client, func(tx *Tx) error {
		awards, err := tx.ninjaTrain(config, req)
		reply.AwardList = awards
		return err
	})
	if refused(err) || errors.Is(err, ErrNotEnough) {
		return client.Send(&protobuf.SC_11203{Result: result(errRefused)})
	}
	if err != nil {
		return err
	}
	return client.Send(reply)
}

// ninjaTrain trains an attribute once (cmd 2) and returns the reward.
func (tx *Tx) ninjaTrain(config activityConfig, req *protobuf.CS_11202) ([]*protobuf.DROPINFO, error) {
	row, ok := ninjaRowOf(config)
	if !ok || req.GetCmd() != 2 {
		return nil, errRefused
	}
	state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
	if err != nil {
		return nil, err
	}
	levels := ninjaLevels(state)
	attribute := int(req.GetArg1())
	if attribute < 1 || attribute > ninjaAttributes {
		return nil, errRefused
	}
	level := int(levels[attribute-1])
	costs := row.Target[attribute-1]
	if level >= len(costs) {
		return nil, errRefused // trained as far as it goes
	}
	phase := ninjaTotal(levels) + 1
	if list := req.GetArgList(); len(list) != 1 || list[0] != phase || int(phase) > len(row.RewardDisplay) {
		return nil, errRefused
	}
	if err := tx.SpendVirtualCounter(row.Pt, costs[level]); err != nil {
		return nil, err
	}
	levels[attribute-1]++
	state.Data1List = levels
	if err := tx.SaveActivity(tx.ctx, db.SaveActivityParams(state)); err != nil {
		return nil, err
	}
	var drops []*protobuf.DROPINFO
	if reward := row.RewardDisplay[phase-1]; len(reward) == 3 {
		drops = resolveContent(drops, reward[0], reward[1], reward[2])
	}
	drops = filterStorable(drops)
	return drops, tx.grantDrops(drops)
}

// filterStorable keeps the drops grantDrops can store
func filterStorable(drops []*protobuf.DROPINFO) []*protobuf.DROPINFO {
	kept := drops[:0:0]
	for _, drop := range drops {
		if storableDrop(drop.GetType(), drop.GetId()) {
			kept = append(kept, drop)
		}
	}
	return kept
}
